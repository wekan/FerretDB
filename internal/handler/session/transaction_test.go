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

package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

type testStorageTransaction struct {
	ended                  chan string
	commitErr, rollbackErr error
}

func (tx *testStorageTransaction) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, testTransactionKey{}, tx)
}

func (tx *testStorageTransaction) Commit() error {
	tx.ended <- "commit"
	return tx.commitErr
}

func (tx *testStorageTransaction) Rollback() error {
	tx.ended <- "rollback"
	return tx.rollbackErr
}

type testTransactionKey struct{}

func TestTransactionLifecycle(t *testing.T) {
	t.Parallel()
	connection := func() context.Context {
		return conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	}
	ctx := connection()
	r := NewRegistry(time.Minute, testutil.Logger(t))
	t.Cleanup(r.Stop)
	id := uuid.New()
	request := must.NotFail(types.NewDocument("lsid",
		must.NotFail(types.NewDocument("id", types.Binary{Subtype: types.BinaryUUID, B: id[:]}))))
	tx := &testStorageTransaction{ended: make(chan string, 8)}
	begin := func(ctx context.Context) (backends.Transaction, error) {
		require.NoError(t, ctx.Err())
		return tx, nil
	}
	run := func(ctx context.Context) error {
		require.Same(t, tx, ctx.Value(testTransactionKey{}))
		require.Empty(t, r.IdleTransactions(ctx))
		return nil
	}

	first, cancel := context.WithCancel(ctx)
	require.NoError(t, r.RunTransaction(first, request, 1, "db", begin, run))
	cancel()
	idle := r.IdleTransactions(ctx)
	require.Len(t, idle, 1)
	require.Equal(t, id, idle[0].ID)
	require.Equal(t, int64(1), idle[0].Number)
	require.GreaterOrEqual(t, idle[0].Open, idle[0].Active)
	other := connection()
	conninfo.Get(other).SetAuth("other", "", nil, "admin")
	require.Empty(t, r.IdleTransactions(other))
	require.NoError(t, r.RunTransaction(connection(), request, 1, "db", nil, run))
	require.NoError(t, r.FinishTransaction(ctx, request, 1, true))
	require.Empty(t, r.IdleTransactions(ctx))
	require.Equal(t, "commit", <-tx.ended)
	require.NoError(t, r.FinishTransaction(connection(), request, 1, true))
	require.Empty(t, tx.ended)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, 1, false), ErrTransactionCommitted)
	for _, start := range []bool{false, true} {
		var create func(context.Context) (backends.Transaction, error)
		if start {
			create = begin
		}
		require.ErrorIs(t, r.RunTransaction(ctx, request, 1, "db", create, run), ErrTransactionCommitted)
	}
	require.NoError(t, r.FinishTransaction(ctx, request, 1, true))
	require.Empty(t, tx.ended)

	require.NoError(t, r.RunTransaction(ctx, request, 2, "db", begin, run))
	require.ErrorIs(t, r.FinishTransaction(ctx, request, 1, true), ErrTransactionTooOld)
	require.ErrorIs(t, r.RunTransaction(ctx, request, 2, "other", nil, run), ErrTransactionDatabaseMismatch)
	require.Equal(t, "rollback", <-tx.ended)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, 2, true), ErrTransactionRolledBack)

	fail := errors.New("command failed")
	require.ErrorIs(t, r.RunTransaction(ctx, request, 3, "db", begin, func(context.Context) error { return fail }), fail)
	require.Equal(t, "rollback", <-tx.ended)

	require.ErrorIs(t, r.RunTransaction(ctx, request, 3, "db", nil, run), ErrTransactionRolledBack)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, 3, true), ErrTransactionRolledBack)

	number := int64(4)
	require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
	tx.commitErr = errors.Join(fail, backends.ErrCommitResultUnknown)
	for range 2 {
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), backends.ErrCommitResultUnknown)
	}
	require.Equal(t, "commit", <-tx.ended)
	require.Empty(t, tx.ended)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, false), ErrNoSuchTransaction)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), backends.ErrCommitResultUnknown)
	number++
	require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
	tx.commitErr = backends.ErrTransactionConflict
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), backends.ErrTransactionConflict)
	require.Equal(t, "commit", <-tx.ended)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), ErrTransactionRolledBack)
	tx.commitErr = nil
	number++
	conflict := func(context.Context) (backends.Transaction, error) { return nil, backends.ErrTransactionConflict }
	require.ErrorIs(t, r.RunTransaction(ctx, request, number, "db", conflict, run), backends.ErrTransactionConflict)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), ErrTransactionRolledBack)
	require.Empty(t, tx.ended)
	number++
	for _, commit := range []bool{true, false} {
		require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
		tx.commitErr, tx.rollbackErr = fail, fail
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number, commit), fail)
		<-tx.ended
		err := r.FinishTransaction(ctx, request, number, true)
		require.ErrorIs(t, err, ErrNoSuchTransaction)
		require.NotErrorIs(t, err, ErrTransactionRolledBack)
		tx.commitErr, tx.rollbackErr = nil, nil
		number++
	}

	require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
	// A buffered batch can finish without observing cancellation itself.
	requestCtx, interrupt := context.WithCancelCause(ctx)
	killed := errors.New("operation interrupted")
	err := r.RunTransaction(requestCtx, request, number, "db", nil, func(context.Context) error {
		interrupt(killed)
		return nil
	})
	require.ErrorIs(t, err, killed)
	require.Equal(t, "rollback", <-tx.ended)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), ErrTransactionRolledBack)
	number++
	require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
	cursorSession, err := r.OpenCursorSession(ctx, request)
	require.NoError(t, err)
	r.rw.Lock()
	r.sessions[getUserID(ctx)][id].lastUsed = time.Now().Add(-2 * r.timeout)
	r.rw.Unlock()
	r.DeleteExpired()
	require.ErrorIs(t, cursorSession.Context().Err(), context.Canceled)
	select {
	case outcome := <-tx.ended:
		require.Equal(t, "rollback", outcome)
	case <-time.After(time.Second):
		t.Fatal("session expiry did not roll back its storage transaction")
	}
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), ErrNoSuchTransaction)
	// Reusing the logical ID must not reattach the expired cursor.
	require.Error(t, r.TouchCursorSession(ctx, request, cursorSession))
	number++
	require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
	r.EndSessions(ctx, []uuid.UUID{id})
	select {
	case outcome := <-tx.ended:
		require.Equal(t, "rollback", outcome)
	case <-time.After(time.Second):
		t.Fatal("ending the session did not roll back its storage transaction")
	}
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), ErrNoSuchTransaction)
}
