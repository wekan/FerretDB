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

package backends

import (
	"context"
	"errors"
)

// ErrTransactionsUnsupported indicates that the database cannot start a transaction.
var ErrTransactionsUnsupported = errors.New("backend transactions are unsupported")

// ErrTransactionConflict indicates a transaction that must restart with a fresh snapshot.
var ErrTransactionConflict = errors.New("write conflict during transaction")

// ErrCommitRejected identifies a definitive storage rejection at commit.
// A rejection alone does not justify replaying a transaction.
var ErrCommitRejected = errors.New("storage rejected the transaction commit")

// ErrOutOfDiskSpace identifies a failed write before commit submission.
var ErrOutOfDiskSpace = errors.New("not enough space to complete the write")

// ErrCommitResultUnknown means storage could not confirm the outcome of COMMIT.
var ErrCommitResultUnknown = errors.New("transaction commit outcome is unknown")

// Transaction binds collection operations to a caller-owned storage transaction.
// The caller must finish the transaction and roll it back if an operation fails.
type Transaction interface {
	Context(context.Context) context.Context
	Commit() error
	Rollback() error
}

// DurableTransaction can require local journal persistence for the next commit.
// An unsupported request leaves the transaction open.
type DurableTransaction interface {
	RequireDurableCommit(context.Context) error
}

var ErrDurableCommitUnsupported = errors.New("backend cannot guarantee a durable transaction commit")

// MultiDatabaseTransaction binds another database to the same atomic transaction.
// The returned binding must remain valid for cursors between commands.
type MultiDatabaseTransaction interface {
	ContextForDatabase(context.Context, string) (context.Context, error)
}

// TransactionDatabase starts a transaction scoped to a logical database.
// The begin context owns the lifetime and must stay live between commands.
// Creation requires a storage binding marked with WithTransactionalDDL.
type TransactionDatabase interface {
	BeginTransaction(context.Context) (Transaction, error)
}

// BeginTransaction forwards the optional transaction capability.
func (dc *databaseContract) BeginTransaction(ctx context.Context) (Transaction, error) {
	db, ok := dc.db.(TransactionDatabase)
	if !ok {
		return nil, ErrTransactionsUnsupported
	}
	return db.BeginTransaction(ctx)
}

type transactionalDDLKey struct{}

// WithTransactionalDDL marks a storage binding that can roll back collection creation.
func WithTransactionalDDL(ctx context.Context) context.Context {
	return context.WithValue(ctx, transactionalDDLKey{}, true)
}

// HasTransactionalDDL reports whether collection creation participates in the transaction.
func HasTransactionalDDL(ctx context.Context) bool {
	return ctx.Value(transactionalDDLKey{}) == true
}

// WriteTransaction prepares storage lazily before binding a write command.
type WriteTransaction interface {
	Transaction
	PrepareWrite(context.Context) error
}
