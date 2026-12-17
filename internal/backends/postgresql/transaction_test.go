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

package postgresql

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

type failedCommitTx struct {
	pgx.Tx
	err error
}

func (tx failedCommitTx) Commit(context.Context) error { return fmt.Errorf("commit: %w", tx.err) }
func (failedCommitTx) Rollback(context.Context) error  { return pgx.ErrTxClosed }

type unsentCommit struct{}

func (unsentCommit) Error() string     { return "not sent" }
func (unsentCommit) SafeToRetry() bool { return true }

func TestTransactionCommitOutcome(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"40001", "40P01"} {
		require.ErrorIs(t, transactionConflict(&pgconn.PgError{Code: code}), backends.ErrTransactionConflict)
	}
	require.NotErrorIs(t, transactionConflict(&pgconn.PgError{Code: "23505"}), backends.ErrTransactionConflict)
	for _, tc := range []struct {
		cause   error
		unknown bool
	}{
		{io.EOF, true},
		{io.ErrUnexpectedEOF, true},
		{&pgconn.PgError{Code: "40003"}, true},
		{&pgconn.PgError{Code: "08007"}, true},
		{&pgconn.PgError{Severity: "FATAL"}, true},
		{&pgconn.PgError{Severity: "FATAL", Code: "23505"}, true},
		{unsentCommit{}, false},
		{pgx.ErrTxCommitRollback, false},
		{pgx.ErrTxClosed, false},
		{&pgconn.PgError{Code: "23505"}, false},
		{&pgconn.PgError{Code: "40001"}, false},
	} {
		tx := transaction{lifetime: context.Background(), tx: failedCommitTx{err: tc.cause}}
		err := tx.Commit()
		require.ErrorIs(t, err, tc.cause)
		server, _ := tc.cause.(*pgconn.PgError)
		if tc.cause == pgx.ErrTxCommitRollback || (!tc.unknown && server != nil && server.Code == "23505") {
			require.ErrorIs(t, err, backends.ErrCommitRejected)
		} else {
			require.NotErrorIs(t, err, backends.ErrCommitRejected)
		}
		if tc.unknown {
			require.ErrorIs(t, err, backends.ErrCommitResultUnknown)
		} else {
			require.NotErrorIs(t, err, backends.ErrCommitResultUnknown)
		}
	}
}

// lostReplyConn discards the next reply after the server sends it.
type lostReplyConn struct {
	net.Conn
	armed atomic.Bool
}

func (c *lostReplyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 && c.armed.Swap(false) {
		_ = c.Conn.Close()
		return 0, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestLiveTransactionOutcome(t *testing.T) {
	base := os.Getenv("TEST_POSTGRESQL_URL")
	if base == "" {
		t.Skip("requires a PostgreSQL test server")
	}
	ctx := testutil.Ctx(t)
	uri := testutil.TestPostgreSQLURI(t, ctx, base)
	observer, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer observer.Close(ctx)
	_, err = observer.Exec(ctx, "CREATE TABLE public.commit_probe(id int PRIMARY KEY)")
	require.NoError(t, err)

	cfg, err := pgx.ParseConfig(uri)
	require.NoError(t, err)
	dial := cfg.DialFunc
	var stream *lostReplyConn
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		stream = &lostReplyConn{Conn: conn}
		return stream, nil
	}
	writer, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer writer.Close(ctx)
	raw, err := writer.Begin(ctx)
	require.NoError(t, err)
	_, err = raw.Exec(ctx, "INSERT INTO public.commit_probe VALUES (1)")
	require.NoError(t, err)
	key := backends.CommitIdentity{ID: [16]byte{1}, User: [32]byte{2}, Number: 17}
	pool, err := pgxpool.New(ctx, uri)
	require.NoError(t, err)
	require.NoError(t, metadata.EnsureCommitTable(ctx, pool))
	pool.Close()
	require.NoError(t, metadata.ReserveCommit(ctx, raw, key))
	tx := transaction{tx: raw, lifetime: backends.WithCommitIdentity(ctx, key)}
	// Lose the reply only after requesting a durable commit. Keep the
	// original lost-reply coverage on servers configured without fsync.
	var fsync string
	require.NoError(t, raw.QueryRow(ctx, "SHOW fsync").Scan(&fsync))
	if fsync == "on" {
		_, err = raw.Exec(ctx, "SET LOCAL synchronous_commit = off")
		require.NoError(t, err)
		require.NoError(t, tx.RequireDurableCommit(ctx))
		var mode string
		require.NoError(t, raw.QueryRow(ctx, "SHOW synchronous_commit").Scan(&mode))
		require.Equal(t, "local", mode)
		t.Log("durable commit prepared")
	}
	stream.armed.Store(true)
	require.ErrorIs(t, tx.Commit(), backends.ErrCommitResultUnknown)
	require.False(t, stream.armed.Load())
	var n int
	require.NoError(t, observer.QueryRow(ctx, "SELECT count(*) FROM public.commit_probe").Scan(&n))
	require.Equal(t, 1, n)

	// Resolve the outcome through a fresh registry with no writer state.
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	registry, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	defer registry.Close()
	readCtx := conninfo.Ctx(ctx, conninfo.New())
	number, durable, found, err := registry.LastCommit(readCtx, key)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, key.Number, number)
	require.Equal(t, fsync == "on", durable)
	otherKey := key
	otherKey.User[0]++
	_, _, found, err = registry.LastCommit(readCtx, otherKey)
	require.NoError(t, err)
	require.False(t, found)
	require.NoError(t, registry.RefreshSessions(readCtx, nil, time.Now().Add(time.Hour)))
	_, _, found, err = registry.LastCommit(readCtx, key)
	require.NoError(t, err)
	require.False(t, found)

	// The insert succeeds. Only COMMIT checks the deferred reference.
	_, err = observer.Exec(ctx, "CREATE TABLE public.commit_child(parent int REFERENCES public.commit_probe(id) DEFERRABLE INITIALLY DEFERRED)")
	require.NoError(t, err)
	deferred, err := observer.Begin(ctx)
	require.NoError(t, err)
	_, err = deferred.Exec(ctx, "INSERT INTO public.commit_child VALUES (99)")
	require.NoError(t, err)
	rejected := transaction{tx: deferred, lifetime: ctx}
	require.ErrorIs(t, rejected.Commit(), backends.ErrCommitRejected)
	require.NoError(t, observer.QueryRow(ctx, "SELECT count(*) FROM public.commit_child").Scan(&n))
	require.Zero(t, n)

	// Both serializable transactions observe the same predicate before either
	// inserts. Committing one forces PostgreSQL to reject the other at commit.
	other, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer other.Close(ctx)
	start := func(conn *pgx.Conn) pgx.Tx {
		raw, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		require.NoError(t, err)
		require.NoError(t, raw.QueryRow(ctx, "SELECT count(*) FROM public.commit_probe").Scan(&n))
		require.Equal(t, 1, n)
		return raw
	}
	first, second := start(observer), start(other)
	_, err = first.Exec(ctx, "INSERT INTO public.commit_probe VALUES (2)")
	require.NoError(t, err)
	_, err = second.Exec(ctx, "INSERT INTO public.commit_probe VALUES (3)")
	require.NoError(t, err)
	require.NoError(t, first.Commit(ctx))
	victim := transaction{tx: second, lifetime: ctx}
	require.ErrorIs(t, victim.Commit(), backends.ErrTransactionConflict)
	require.NoError(t, observer.QueryRow(ctx, "SELECT count(*) FROM public.commit_probe WHERE id=3").Scan(&n))
	require.Zero(t, n)
}
