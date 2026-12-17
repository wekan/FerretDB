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

package fsql

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/FerretDB/FerretDB/internal/util/logging"
	"github.com/FerretDB/FerretDB/internal/util/resource"
)

// Tx wraps [*database/sql.Tx] with resource tracking.
//
// It exposes the subset of *sql.Tx methods we use.
type Tx struct {
	beforeCommit func() error
	release      func(error)
	db           *DB
	sqlTx        *sql.Tx
	l            *slog.Logger
	token        *resource.Token
}

// wrapTx creates new Tx.
func wrapTx(tx *sql.Tx, db *DB) *Tx {
	if tx == nil {
		return nil
	}

	res := &Tx{
		sqlTx: tx,
		l:     db.l,
		db:    db,
		token: resource.NewToken(),
	}

	resource.Track(res, res.token)

	return res
}

type transactionContextKey struct{}

// HasTransaction reports whether ctx carries a caller-owned transaction.
func HasTransaction(ctx context.Context) bool {
	_, ok := ctx.Value(transactionContextKey{}).(*Tx)
	return ok
}

// OwnsTransaction checks the database binding before issuing transactional DDL.
func (db *DB) OwnsTransaction(ctx context.Context) bool {
	tx, ok := ctx.Value(transactionContextKey{}).(*Tx)
	return ok && tx.db == db
}

// Context routes operations on the owning DB through this transaction. The
// caller owns commit or rollback and must not use the context afterwards.
func (tx *Tx) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, transactionContextKey{}, tx)
}

// Commit calls [*sql.Tx.Commit].
func (tx *Tx) Commit() error {
	_, err := tx.CommitWithStatus(nil)
	return err
}

// CommitWithStatus reports whether database/sql Commit was invoked.
// A false result distinguishes a failed pre-commit hook from a driver
// error that could have occurred after publishing the transaction.
// prepare runs before any database-level pre-commit hook.
func (tx *Tx) CommitWithStatus(prepare func() error) (submitted bool, err error) {
	if tx.release != nil {
		release := tx.release
		defer func() { release(err) }()
		tx.release = nil
	}
	resource.Untrack(tx, tx.token)
	for _, hook := range []func() error{prepare, tx.beforeCommit} {
		if hook == nil {
			continue
		}
		if err := hook(); err != nil {
			_ = tx.sqlTx.Rollback()
			return false, err
		}
	}
	return true, tx.sqlTx.Commit()
}

// Rollback calls [*sql.Tx.Rollback].
func (tx *Tx) Rollback() (err error) {
	if tx.release != nil {
		release := tx.release
		defer func() { release(err) }()
		tx.release = nil
	}
	resource.Untrack(tx, tx.token)
	return tx.sqlTx.Rollback()
}

// QueryContext calls [*sql.Tx.QueryContext].
func (tx *Tx) QueryContext(ctx context.Context, query string, args ...any) (*Rows, error) {
	start := time.Now()

	fields := []any{slog.Any("args", args)}
	tx.l.With(fields...).DebugContext(ctx, fmt.Sprintf(">>> %s", query))

	rows, err := tx.sqlTx.QueryContext(ctx, query, args...)

	dur := time.Since(start)
	fields = append(fields, slog.Duration("time", dur), logging.Error(err))
	tx.l.With(fields...).DebugContext(ctx, fmt.Sprintf("<<< %s", query))
	logSlow(ctx, tx.l, query, dur)

	return wrapRows(rows), err
}

// QueryRowContext calls [*sql.Tx.QueryRowContext].
func (tx *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	start := time.Now()

	fields := []any{slog.Any("args", args)}
	tx.l.With(fields...).DebugContext(ctx, fmt.Sprintf(">>> %s", query))

	row := tx.sqlTx.QueryRowContext(ctx, query, args...)

	dur := time.Since(start)
	fields = append(fields, slog.Duration("time", dur), logging.Error(row.Err()))
	tx.l.With(fields...).DebugContext(ctx, fmt.Sprintf("<<< %s", query))
	logSlow(ctx, tx.l, query, dur)

	return row
}

// ExecContext calls [*sql.Tx.ExecContext].
func (tx *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	start := time.Now()

	fields := []any{slog.Any("args", args)}
	tx.l.With(fields...).DebugContext(ctx, fmt.Sprintf(">>> %s", query))

	res, err := tx.sqlTx.ExecContext(ctx, query, args...)

	if res != nil {
		ra, _ := res.RowsAffected()
		fields = append(fields, slog.Int64("rows", ra))
	}

	dur := time.Since(start)
	fields = append(fields, slog.Duration("time", dur), logging.Error(err))
	tx.l.With(fields...).DebugContext(ctx, fmt.Sprintf("<<< %s", query))
	logSlow(ctx, tx.l, query, dur)

	return res, err
}
