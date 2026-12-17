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
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

type transactionKey struct{}

type transaction struct {
	catalog  *metadata.TransactionCatalog
	lifetime context.Context
	db       string
	pool     *pgxpool.Pool
	tx       pgx.Tx

	// Cursor closure can run outside the logical session's command lock.
	mu         sync.Mutex
	nextCursor uint64
	finished   bool
}

// BeginTransaction starts a transaction on native PostgreSQL.
func (db *database) BeginTransaction(ctx context.Context) (backends.Transaction, error) {
	p, err := db.r.TransactionPool(ctx)
	if err != nil {
		return nil, err
	}
	if !db.r.NativePostgreSQL() {
		return nil, backends.ErrTransactionsUnsupported
	}
	key, tracked := backends.TransactionIdentity(ctx)
	if tracked {
		if err = metadata.EnsureCommitTable(ctx, p); err != nil {
			return nil, err
		}
	}
	tx, err := p.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return nil, err
	}
	storage := &transaction{lifetime: ctx, db: db.name, pool: p, tx: tx}
	if tracked {
		if err = metadata.ReserveCommit(ctx, tx, key); err != nil {
			_ = storage.rollback()
			return nil, transactionConflict(err)
		}
	}
	storage.catalog = db.r.NewTransactionCatalog(db.name, p, tx, &storage.mu)
	return storage, nil
}

func (tx *transaction) Context(ctx context.Context) context.Context {
	return tx.catalog.Context(context.WithValue(ctx, transactionKey{}, &transactionBinding{transaction: tx, db: tx.db}))
}

type transactionBinding struct {
	*transaction
	db string
}

// ContextForDatabase scopes this command without retargeting any open cursor.
func (tx *transaction) ContextForDatabase(ctx context.Context, db string) (context.Context, error) {
	catalog, err := tx.catalog.ForDatabase(ctx, db)
	if err != nil {
		return nil, err
	}
	return catalog.Context(context.WithValue(ctx, transactionKey{}, &transactionBinding{transaction: tx, db: db})), nil
}

// RequireDurableCommit upgrades asynchronous commits only for this transaction.
// Preserve stronger cluster settings such as remote_apply.
func (tx *transaction) RequireDurableCommit(ctx context.Context) error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	var fsync, mode string
	if err := tx.tx.QueryRow(ctx, "SELECT current_setting('fsync'), current_setting('synchronous_commit')").Scan(&fsync, &mode); err != nil {
		return err
	}
	if fsync != "on" {
		return backends.ErrDurableCommitUnsupported
	}
	if mode == "off" {
		if _, err := tx.tx.Exec(ctx, "SET LOCAL synchronous_commit = 'local'"); err != nil {
			return err
		}
	}
	if key, ok := backends.TransactionIdentity(tx.lifetime); ok {
		return metadata.MarkDurable(ctx, tx.tx, key)
	}
	return nil
}

func (tx *transaction) Commit() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	ctx, cancel := context.WithTimeout(tx.lifetime, 5*time.Second)
	defer cancel()
	tx.finished = true
	err := tx.tx.Commit(ctx)
	if err != nil {
		_ = tx.rollback()
		if unknownCommitResult(err) {
			return fmt.Errorf("%w: %w", backends.ErrCommitResultUnknown, err)
		}
		// Class 23 is a server-reported integrity violation. Classify
		// transport and fatal errors above before inferring rejection.
		var server *pgconn.PgError
		if errors.Is(err, pgx.ErrTxCommitRollback) || (errors.As(err, &server) && strings.HasPrefix(server.Code, "23")) {
			return fmt.Errorf("%w: %w", backends.ErrCommitRejected, err)
		}
		return transactionConflict(err)
	} else {
		tx.catalog.Publish()
	}
	return err
}

// Only explicit serialization failures and deadlock victims warrant replay.
func transactionConflict(err error) error {
	var server *pgconn.PgError
	if errors.As(err, &server) && (server.Code == "40001" || server.Code == "40P01") {
		return fmt.Errorf("%w: %w", backends.ErrTransactionConflict, err)
	}
	return err
}

// A failed transport cannot tell us whether PostgreSQL committed before
// disconnecting. A command rejected by the server or never sent is different.
func unknownCommitResult(err error) bool {
	if err == nil || errors.Is(err, pgx.ErrTxCommitRollback) || errors.Is(err, pgx.ErrTxClosed) || pgconn.SafeToRetry(err) {
		return false
	}
	var server *pgconn.PgError
	if errors.As(err, &server) {
		return server.Code == "40003" || server.Code == "08007" || server.Severity == "FATAL" || server.Severity == "PANIC"
	}
	return true
}

func (tx *transaction) Rollback() error {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	tx.finished = true
	return tx.rollback()
}

func (tx *transaction) rollback() error {
	// pgx requires explicit rollback even after the lifetime has expired.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(tx.lifetime), 5*time.Second)
	defer cancel()
	return tx.tx.Rollback(ctx)
}

func boundTransaction(ctx context.Context) *transactionBinding {
	tx, _ := ctx.Value(transactionKey{}).(*transactionBinding)
	return tx
}

func (c *collection) withTransaction(ctx context.Context, p *pgxpool.Pool, options pgx.TxOptions, work func(pgx.Tx) error) error {
	tx := boundTransaction(ctx)
	if tx == nil {
		return pgx.BeginTxFunc(ctx, p, options, work)
	}
	if tx.pool != p || tx.db != c.dbName {
		return backends.ErrTransactionsUnsupported
	}
	tx.mu.Lock()
	defer tx.mu.Unlock()
	// Keep operation-level rollback so the insert handler can recover the
	// original write error index by replaying failed batches one row at a time.
	return transactionConflict(pgx.BeginFunc(ctx, tx.tx, work))
}

// query opens a PostgreSQL cursor and reads its results in bounded batches.
// Holding pgx.Rows across requests would leave the transaction connection busy
// and prevent later reads, writes or commit.
func (tx *transaction) query(ctx context.Context, q string, args []any, onlyRecordIDs bool) (types.DocumentsIterator, error) {
	tx.mu.Lock()
	tx.nextCursor++
	name := fmt.Sprintf("ferretdb_tx_cursor_%d", tx.nextCursor)
	_, err := tx.tx.Exec(ctx, "DECLARE "+name+" NO SCROLL CURSOR FOR "+q, args...)
	tx.mu.Unlock()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	const fetchSize = 8
	var batch []*types.Document
	var done bool
	next := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if len(batch) == 0 && !done {
			tx.mu.Lock()
			defer tx.mu.Unlock()
			// Cursor names repeat on pooled connections. The same FETCH text
			// may now return a different set of columns (e.g. capped records).
			// Never reuse a previous cursor's cached result description.
			rows, err := tx.tx.Query(ctx, fmt.Sprintf("FETCH FORWARD %d FROM %s", fetchSize, name), pgx.QueryExecModeExec)
			if err != nil {
				return struct{}{}, nil, lazyerrors.Error(err)
			}
			batch, err = iterator.ConsumeValues(newQueryIterator(ctx, rows, onlyRecordIDs))
			if err != nil {
				return struct{}{}, nil, err
			}
			done = len(batch) < fetchSize
		}
		if len(batch) == 0 {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		doc := batch[0]
		batch[0] = nil
		batch = batch[1:]
		return struct{}{}, doc, nil
	})
	return iterator.WithClose(next, sync.OnceFunc(func() {
		next.Close()
		tx.mu.Lock()
		defer tx.mu.Unlock()
		if tx.finished || tx.lifetime.Err() != nil {
			return
		}
		closeCtx, cancel := context.WithTimeout(tx.lifetime, 5*time.Second)
		defer cancel()
		_, _ = tx.tx.Exec(closeCtx, "CLOSE "+name)
	})), nil
}

var _ backends.TransactionDatabase = (*database)(nil)
