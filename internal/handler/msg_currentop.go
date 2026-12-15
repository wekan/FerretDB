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
	"errors"
	"fmt"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

var errOperationKilled = errors.New("operation was interrupted")

type operationContextKey struct{}

type operationLifetime struct {
	cancel   context.CancelCauseFunc
	retained bool
}

type activeOperation struct {
	cancel    context.CancelCauseFunc
	user      string
	authDB    string
	database  string
	name      string
	namespace string
	target    any
	start     time.Time
}

// BeginOperation tracks the lifetime of a wire command for diagnostics.
// The snapshot retains command names and namespaces, never request bodies.
func (h *Handler) BeginOperation(ctx context.Context, request *types.Document) (context.Context, func()) {
	name := request.Command()
	if h.commands[name] == nil {
		return ctx, func() {}
	}
	switch name {
	case "hello", "ismaster", "isMaster", "saslStart", "saslContinue":
		return ctx, func() {}
	}

	info := conninfo.Get(ctx)
	user, _, conversation, authDB := info.Auth()
	if conversation != nil && !conversation.Valid() {
		return ctx, func() {}
	}
	if user == "" {
		authDB = ""
	}
	db, _ := common.GetOptionalParam(request, "$db", "")
	op := activeOperation{user: user, authDB: authDB, database: db, name: name,
		namespace: db + ".$cmd", target: int32(1), start: time.Now(),
	}
	switch name {
	case "aggregate", "count", "delete", "distinct", "find", "findAndModify", "insert", "update":
		if collection, _ := common.GetOptionalParam(request, name, ""); collection != "" {
			op.target = collection
			op.namespace = db + "." + collection
		}
	case "getMore":
		if collection, _ := common.GetOptionalParam(request, "collection", ""); collection != "" {
			op.namespace = db + "." + collection
		}
	}

	ctx, cancel := context.WithCancelCause(ctx)
	lifetime := &operationLifetime{cancel: cancel}
	ctx = context.WithValue(ctx, operationContextKey{}, lifetime)
	op.cancel = cancel

	h.operationsMu.Lock()
	if h.operations == nil {
		h.operations = make(map[int64]activeOperation)
	}
	h.nextOperationID++
	id := h.nextOperationID
	h.operations[id] = op
	h.operationsMu.Unlock()
	return ctx, func() {
		h.operationsMu.Lock()
		delete(h.operations, id)
		h.operationsMu.Unlock()
		if !lifetime.retained {
			cancel(nil)
		}
	}
}

// InterruptedOperation reports a killOp interruption after command execution.
func InterruptedOperation(ctx context.Context) error {
	if errors.Is(context.Cause(ctx), errOperationKilled) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(11601), "operation was interrupted")
	}
	return nil
}

// retainOperation transfers cleanup of a command context to a cursor that
// may continue using its backend iterator after the first command returns.
func retainOperation(ctx context.Context) context.CancelCauseFunc {
	if lifetime, ok := ctx.Value(operationContextKey{}).(*operationLifetime); ok {
		lifetime.retained = true
		return lifetime.cancel
	}
	return nil
}

// diagnosticIdentity verifies the caller before exposing identity-scoped data.
func (h *Handler) diagnosticIdentity(ctx context.Context) (string, string, error) {
	username, _, conversation, authDB := conninfo.Get(ctx).Auth()
	if conversation != nil && !conversation.Valid() {
		return "", "", handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "authentication is required for diagnostics")
	}
	if username != "" && conversation == nil {
		if _, err := h.b.Status(ctx, new(backends.StatusParams)); err != nil {
			return "", "", err
		}
	}
	if username == "" {
		authDB = ""
	}
	return username, authDB, nil
}

func (h *Handler) currentOperations(user, authDB string) []*types.Document {
	h.operationsMu.Lock()
	defer h.operationsMu.Unlock()

	now := time.Now()
	docs := make([]*types.Document, 0)
	for id, op := range h.operations {
		if op.user != user || op.authDB != authDB {
			continue
		}
		elapsed := now.Sub(op.start)
		command := must.NotFail(types.NewDocument(op.name, op.target, "$db", op.database))
		docs = append(docs, must.NotFail(types.NewDocument(
			"type", "op", "active", true, "opid", id, "op", "command", "ns", op.namespace, "command", command,
			"secs_running", int64(elapsed/time.Second), "microsecs_running", elapsed.Microseconds(),
		)))
	}
	return docs
}

func (h *Handler) currentOpDocuments(ctx context.Context, value any) ([]*types.Document, error) {
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$currentOp options must be an object")
	}
	user, authDB, err := h.diagnosticIdentity(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range spec.Keys() {
		val := must.NotFail(spec.Get(key))
		switch key {
		case "allUsers", "idleConnections", "idleCursors", "idleSessions", "localOps":
			enabled, ok := val.(bool)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
					fmt.Sprintf("BSON field '$currentOp.%s' is the wrong type '%s', expected type 'bool'", key, handlerparams.AliasFromType(val)))
			}
			if enabled && key == "allUsers" && user != "" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "$currentOp can only list operations belonging to the current user")
			}
			if enabled && key != "allUsers" && key != "localOps" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "$currentOp does not support "+key)
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40415),
				fmt.Sprintf("BSON field '$currentOp.%s' is an unknown field.", key))
		}
	}
	return h.currentOperations(user, authDB), nil
}

// MsgCurrentOp implements the legacy currentOp command.
func (h *Handler) MsgCurrentOp(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	user, authDB, err := h.diagnosticIdentity(connCtx)
	if err != nil {
		return nil, err
	}
	docs := h.currentOperations(user, authDB)
	operations := types.MakeArray(len(docs))
	for _, doc := range docs {
		operations.Append(doc)
	}
	return documentOpMsg(must.NotFail(types.NewDocument("inprog", operations, "ok", float64(1))))
}
