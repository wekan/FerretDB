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

// TransactionDatabase is an optional storage capability for ordinary collections
// that already exist in a single database. The begin context owns the transaction
// lifetime. Callers must keep it live between commands and restrict operations to
// existing ordinary collections in this database.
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
