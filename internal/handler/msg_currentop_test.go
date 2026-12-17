// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package handler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestCurrentOperationsIsolation(t *testing.T) {
	ctx := conninfo.Ctx(context.Background(), conninfo.New())
	conninfo.Get(ctx).SetAuth("reader", "password", nil, "one")
	h := &Handler{commands: map[string]*command{"find": {}}}
	operationCtx, finish := h.BeginOperation(ctx, must.NotFail(types.NewDocument(
		"find", "items", "$db", "one", "filter", must.NotFail(types.NewDocument("secret", "value")),
	)))

	require.Empty(t, h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "two"}, currentOpOptions{}))
	require.Empty(t, h.currentOperations(conninfo.Principal{Username: "someoneElse", AuthDB: "one"}, currentOpOptions{}))
	own := h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "one"}, currentOpOptions{})
	require.Len(t, own, 1)
	require.Equal(t, "one.items", must.NotFail(own[0].Get("ns")))
	command := must.NotFail(own[0].Get("command")).(*types.Document)
	require.Equal(t, []string{"find", "$db"}, command.Keys())

	id := must.NotFail(own[0].Get("opid")).(int64)
	require.Error(t, h.interruptOperation(ctx, conninfo.Principal{Username: "reader", AuthDB: "two"}, id))
	replacement := conninfo.Principal{Username: "reader", AuthDB: "one", UserID: "replacement"}
	require.Empty(t, h.currentOperations(replacement, currentOpOptions{}))
	require.Error(t, h.interruptOperation(ctx, replacement, id))
	require.NoError(t, operationCtx.Err())
	require.NoError(t, h.interruptOperation(ctx, conninfo.Principal{Username: "reader", AuthDB: "one"}, id))
	require.ErrorIs(t, operationCtx.Err(), context.Canceled)
	require.Error(t, InterruptedOperation(operationCtx))

	finish()
	require.Empty(t, h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "one"}, currentOpOptions{}))
}

func TestDiagnosticConnectionLifecycle(t *testing.T) {
	info := conninfo.New()
	ctx := conninfo.Ctx(context.Background(), info)
	h := &Handler{commands: map[string]*command{"find": {}}}
	closeConnection := h.RegisterDiagnosticConnection(ctx)
	end := h.BeginDiagnosticRequest(ctx)
	info.SetAuth("reader", "password", nil, "one")
	end()

	require.Empty(t, h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "two"}, currentOpOptions{idleConnections: true}))
	require.Empty(t, h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "one"}, currentOpOptions{}))
	idle := h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "one"}, currentOpOptions{idleConnections: true})
	require.Len(t, idle, 1)
	require.Len(t, h.currentOperations(conninfo.Principal{Username: "observer"}, currentOpOptions{allUsers: true, idleConnections: true}), 1)
	require.Equal(t, "idleConnection", must.NotFail(idle[0].Get("type")))
	require.Equal(t, info.ID, must.NotFail(idle[0].Get("connectionId")))

	end = h.BeginDiagnosticRequest(ctx)
	_, finish := h.BeginOperation(ctx, must.NotFail(types.NewDocument("find", "items", "$db", "one")))
	active := h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "one"}, currentOpOptions{idleConnections: true})
	require.Len(t, active, 1)
	require.Equal(t, true, must.NotFail(active[0].Get("active")))
	require.Equal(t, info.ID, must.NotFail(active[0].Get("connectionId")))
	finish()
	end()

	closeConnection()
	require.Empty(t, h.currentOperations(conninfo.Principal{Username: "reader", AuthDB: "one"}, currentOpOptions{idleConnections: true}))
}

func TestCursorAuthenticationDatabase(t *testing.T) {
	t.Parallel()
	owner := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	other := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	conninfo.Get(owner).SetAuth("reader", "", nil, "one")
	conninfo.Get(other).SetAuth("reader", "", nil, "two")
	h := &Handler{cursors: cursor.NewRegistry(testutil.Logger(t))}
	defer h.cursors.Close()
	iter := iterator.Values(iterator.ForSlice([]*types.Document{}))
	c := h.cursors.NewCursor(owner, iter, &cursor.NewParams{Owner: cursorOwner(owner), DB: "shared", Collection: "items", Type: cursor.Normal})
	defer c.Close()
	get := must.NotFail(documentOpMsg(must.NotFail(types.NewDocument("getMore", c.ID, "collection", "items", "$db", "shared", "maxTimeMS", int32(1)))))
	_, err := h.MsgGetMore(other, get)
	var ce *handlererrors.CommandError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, handlererrors.ErrCursorNotFound, ce.Code())
	kill := must.NotFail(documentOpMsg(must.NotFail(types.NewDocument("killCursors", "items", "cursors", must.NotFail(types.NewArray(c.ID)), "$db", "shared"))))
	reply, err := h.MsgKillCursors(other, kill)
	require.NoError(t, err)
	result := must.NotFail(opMsgDocument(reply))
	require.Equal(t, 1, must.NotFail(result.Get("cursorsNotFound")).(*types.Array).Len())
	require.Same(t, c, h.cursors.Get(c.ID))
	conninfo.Get(other).SetAuth("reader", "", nil, "one")
	conninfo.Get(other).SetUserID("replacement")
	_, err = h.MsgGetMore(other, get)
	require.ErrorAs(t, err, &ce)
	require.Equal(t, handlererrors.ErrCursorNotFound, ce.Code())
	require.Empty(t, h.currentOperations(cursorOwner(other), currentOpOptions{idleCursors: true}))
	_, err = h.MsgKillCursors(other, kill)
	require.NoError(t, err)
	require.Same(t, c, h.cursors.Get(c.ID))
	_, err = h.MsgKillCursors(owner, kill)
	require.NoError(t, err)
	require.Nil(t, h.cursors.Get(c.ID))
}
