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
	// A missing continuation cannot replace the active transaction.
	require.ErrorIs(t, r.RunTransaction(ctx, request, 2, "db", nil, run), ErrTransactionNotStarted)
	other := connection()
	conninfo.Get(other).SetAuth("other", "", nil, "admin")
	require.Empty(t, r.IdleTransactions(other))
	require.Equal(t, idle[0].User, r.VisibleIdleTransactions(other, true)[0].User)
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
	continuation := r.RunTransaction(ctx, request, number, "db", nil, run)
	require.ErrorIs(t, continuation, ErrNoSuchTransaction)
	require.NotErrorIs(t, continuation, ErrTransactionNotStarted)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, false), ErrNoSuchTransaction)
	require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), backends.ErrCommitResultUnknown)
	number++
	for _, failure := range []error{backends.ErrCommitRejected, backends.ErrOutOfDiskSpace} {
		require.NoError(t, r.RunTransaction(ctx, request, number, "db", begin, run))
		tx.commitErr = errors.Join(fail, failure)
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number, true), failure)
		require.Equal(t, "commit", <-tx.ended)
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number, false), ErrNoSuchTransaction)
		require.Equal(t, failure, r.FinishTransaction(ctx, request, number, true))
		require.Empty(t, tx.ended)
		number++
	}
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
	lsid, err := request.Get("lsid")
	require.NoError(t, err)
	bound, done, err := r.BeginWrite(ctx, lsid)
	require.NoError(t, err)
	require.ErrorIs(t, r.PrepareRetryableWrite(ctx, context.Background(), lsid, number+1), context.Canceled)
	require.ErrorIs(t, r.PrepareRetryableWrite(ctx, bound, lsid, number), ErrTransactionTooOld)
	require.Empty(t, tx.ended)
	require.NoError(t, r.PrepareRetryableWrite(ctx, bound, lsid, number+1))
	done()
	_, err = r.RetryableWrite(ctx, request, number+1)
	require.NoError(t, err)
	require.Equal(t, "rollback", <-tx.ended)
	for _, commit := range []bool{false, true} {
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number, commit), ErrTransactionTooOld)
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number+1, commit), ErrTransactionTooOld)
		require.ErrorIs(t, r.FinishTransaction(ctx, request, number+2, commit), ErrTransactionNotStarted)
	}
	number += 2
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

type durableProbe struct {
	*testStorageTransaction
	prepare  func(context.Context) error
	onCommit func()
}

func (p *durableProbe) RequireDurableCommit(ctx context.Context) error {
	return p.prepare(ctx)
}

func (p *durableProbe) Commit() error {
	if p.onCommit != nil {
		p.onCommit()
	}
	return p.testStorageTransaction.Commit()
}

func TestDurableCommitCancellation(t *testing.T) {
	for _, mode := range []string{"request", "end", "kill", "timeout", "unsupported", "committed", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
			r := NewRegistry(time.Minute, testutil.Logger(t))
			t.Cleanup(r.Stop)
			id := uuid.New()
			request := must.NotFail(types.NewDocument("lsid",
				must.NotFail(types.NewDocument("id", types.Binary{Subtype: types.BinaryUUID, B: id[:]}))))
			probe := &durableProbe{testStorageTransaction: &testStorageTransaction{ended: make(chan string, 4)}}
			var lifetime context.Context
			begin := func(c context.Context) (backends.Transaction, error) {
				lifetime = c
				return probe, nil
			}
			require.NoError(t, r.RunTransaction(ctx, request, 1, "db", begin, func(context.Context) error { return nil }))
			request.Set("writeConcern", must.NotFail(types.NewDocument("j", true)))
			commitCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			probes := 0
			probe.prepare = func(c context.Context) error {
				probes++
				switch mode {
				case "request":
					cancel()
				case "end":
					r.EndSessions(ctx, []uuid.UUID{id})
				case "kill":
					r.DeleteSessionsByIDs(getUserID(ctx), []uuid.UUID{id})
				case "timeout":
					s, err := r.transactionSession(ctx, request)
					require.NoError(t, err)
					s.txn.cancel()
				case "unsupported":
					return backends.ErrDurableCommitUnsupported
				case "committed", "unknown":
					// Cancellation during storage commit cannot prove rollback.
					probe.onCommit = cancel
					if mode == "unknown" {
						probe.commitErr = backends.ErrCommitResultUnknown
					}
					return nil
				}
				select {
				case <-c.Done():
				case <-time.After(time.Second):
					t.Error("durability probe outlived cancellation")
				}
				// A buffered backend result can still report success.
				return nil
			}
			err := r.FinishTransaction(commitCtx, request, 1, true)
			switch mode {
			case "unsupported":
				require.ErrorIs(t, err, backends.ErrDurableCommitUnsupported)
				require.NoError(t, lifetime.Err())
				require.Empty(t, probe.ended)
				request.Set("writeConcern", types.MakeDocument(0))
				require.NoError(t, r.FinishTransaction(ctx, request, 1, true))
				require.Len(t, probe.ended, 1)
				require.Equal(t, "commit", <-probe.ended)
			case "committed":
				require.ErrorIs(t, commitCtx.Err(), context.Canceled)
				require.NoError(t, err)
				require.NoError(t, r.FinishTransaction(ctx, request, 1, true))
				require.Len(t, probe.ended, 1)
				require.Equal(t, "commit", <-probe.ended)
			case "unknown":
				require.ErrorIs(t, commitCtx.Err(), context.Canceled)
				require.ErrorIs(t, err, backends.ErrCommitResultUnknown)
				require.ErrorIs(t, r.FinishTransaction(ctx, request, 1, true), backends.ErrCommitResultUnknown)
				require.Len(t, probe.ended, 1)
				require.Equal(t, "commit", <-probe.ended)
			default:
				require.Error(t, err)
				require.Len(t, probe.ended, 1)
				require.Equal(t, "rollback", <-probe.ended)
				retry := r.FinishTransaction(ctx, request, 1, true)
				if mode == "request" || mode == "timeout" {
					require.ErrorIs(t, retry, ErrTransactionRolledBack)
				} else {
					require.ErrorIs(t, retry, ErrNoSuchTransaction)
					require.NotErrorIs(t, retry, ErrTransactionRolledBack)
				}
			}
			require.Equal(t, 1, probes)
			require.Empty(t, probe.ended)
		})
	}
}
