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

package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

type sqliteTransaction struct {
	*fsql.Tx
	registry       *metadata.Registry
	unlock         func()
	lifetime       context.Context
	key            backends.CommitIdentity
	initialChanges int64
	durable        bool
}

func transactionConflict(err error) error {
	if err != nil && pool.IsFull(err) {
		return fmt.Errorf("%w: %w", backends.ErrOutOfDiskSpace, err)
	}
	if err != nil && pool.IsBusy(err) {
		return fmt.Errorf("%w: %w", backends.ErrTransactionConflict, err)
	}
	return err
}

// Only explicit multi-command transactions can be retried by the client.
func classifyWriteError(ctx context.Context, err *error) {
	if *err != nil && fsql.HasTransaction(ctx) {
		*err = transactionConflict(*err)
	}
}

// Both SQLite drivers roll back an outstanding transaction after a failed
// COMMIT. A busy commit did not publish its writes.
func (tx *sqliteTransaction) Commit() error {
	var prepare func() error
	if tx.lifetime != nil {
		defer func() {
			if tx.unlock != nil {
				tx.unlock()
			}
		}()
		prepare = tx.recordCommit
	}
	submitted, err := tx.Tx.CommitWithStatus(prepare)
	return commitError(submitted, err)
}

func commitError(submitted bool, err error) error {
	if err == nil {
		return nil
	}
	if submitted && (pool.IsIOError(err) || pool.IsFull(err)) {
		return fmt.Errorf("%w: %w", backends.ErrCommitResultUnknown, err)
	}
	if pool.IsConstraint(err) || pool.IsIOError(err) {
		return fmt.Errorf("%w: %w", backends.ErrCommitRejected, err)
	}
	return transactionConflict(err)
}

func (tx *sqliteTransaction) RequireDurableCommit(ctx context.Context) error {
	var mode, path string
	var syncLevel int
	if err := tx.QueryRowContext(ctx, "PRAGMA main.journal_mode").Scan(&mode); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "PRAGMA main.synchronous").Scan(&syncLevel); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		return err
	}
	if path != "" && ((mode == "wal" && syncLevel >= 2) || (mode == "delete" && syncLevel == 3)) {
		tx.durable = true
		return nil
	}
	return backends.ErrDurableCommitUnsupported
}

// SQLite locks synchronous at BEGIN, but the client sends writeConcern at
// commit. Prepare explicit transactions only, preserving ordinary write policy.
func beginSQLiteTransaction(ctx context.Context, db *fsql.DB, r *metadata.Registry) (backends.Transaction, error) {
	tx, err := db.BeginConfiguredTransaction(ctx, func(conn *sql.Conn) (func(error), error) {
		var original int
		if err := conn.QueryRowContext(ctx, "PRAGMA main.synchronous").Scan(&original); err != nil {
			return nil, err
		}
		restore := func(cause error) {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if cause != nil && (pool.IsIOError(cause) || pool.IsFull(cause)) {
				// Closing the last connection to an in-memory database destroys it.
				var path string
				err := conn.QueryRowContext(cleanup, "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path)
				if err != nil || path != "" {
					_ = conn.Raw(func(any) error { return driver.ErrBadConn })
					return
				}
			}
			if original == 3 {
				return
			}
			if _, err := conn.ExecContext(cleanup, fmt.Sprintf("PRAGMA main.synchronous = %d", original)); err != nil {
				// Never return a connection with uncertain settings to the pool.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}
		if original == 3 {
			return restore, nil
		}
		_, err := conn.ExecContext(ctx, "PRAGMA main.synchronous = EXTRA")
		return restore, err
	})
	if err != nil {
		return nil, transactionConflict(err)
	}
	storage := &sqliteTransaction{Tx: tx, registry: r}
	if key, ok := backends.TransactionIdentity(ctx); ok {
		var path string
		if err := tx.QueryRowContext(ctx, "SELECT file,total_changes() FROM pragma_database_list WHERE name='main'").Scan(&path, &storage.initialChanges); err != nil {
			_ = tx.Rollback()
			return nil, transactionConflict(err)
		}
		if path != "" {
			storage.lifetime, storage.key = ctx, key
		}
	}
	return storage, nil
}

func (tx *sqliteTransaction) Context(ctx context.Context) context.Context {
	return backends.WithTransactionalDDL(tx.Tx.Context(ctx))
}

// Session serialization protects the transition from an empty snapshot to SQL.
type pendingTransaction struct {
	backends.Transaction
	db       *database
	lifetime context.Context
}

func (tx *pendingTransaction) PrepareWrite(ctx context.Context) error {
	if tx.db == nil {
		return nil
	}
	storage, err := tx.db.r.PrepareTransactionDatabase(ctx, tx.db.name)
	if err != nil {
		return transactionConflict(err)
	}
	active, err := beginSQLiteTransaction(tx.lifetime, storage, tx.db.r)
	if err != nil {
		return err
	}
	tx.Transaction = active
	tx.db = nil
	return nil
}

func (tx *pendingTransaction) RequireDurableCommit(ctx context.Context) error {
	if tx.db != nil {
		return backends.ErrDurableCommitUnsupported
	}
	return tx.Transaction.(backends.DurableTransaction).RequireDurableCommit(ctx)
}
