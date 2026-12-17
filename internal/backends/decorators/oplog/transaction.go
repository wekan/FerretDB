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

package oplog

import (
	"context"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type journalKey struct{}

// Session checkout serializes statements, commit and rollback. Each statement
// retains its own database binding while appends use the local schema.
type journalTransaction struct {
	backends.Transaction
	multi    backends.MultiDatabaseTransaction
	notify   func()
	appended bool
	failed   error
}

func (tx *journalTransaction) Context(ctx context.Context) context.Context {
	return context.WithValue(tx.Transaction.Context(ctx), journalKey{}, tx)
}

func (tx *journalTransaction) ContextForDatabase(ctx context.Context, name string) (context.Context, error) {
	bound, err := tx.multi.ContextForDatabase(ctx, name)
	if err != nil {
		return nil, err
	}
	return context.WithValue(bound, journalKey{}, tx), nil
}

func (tx *journalTransaction) RequireDurableCommit(ctx context.Context) error {
	d, ok := tx.Transaction.(backends.DurableTransaction)
	if !ok {
		return backends.ErrDurableCommitUnsupported
	}
	return d.RequireDurableCommit(ctx)
}

func (tx *journalTransaction) PrepareWrite(ctx context.Context) error {
	if lazy, ok := tx.Transaction.(backends.WriteTransaction); ok {
		return lazy.PrepareWrite(ctx)
	}
	return nil
}

func (tx *journalTransaction) Commit() error {
	// Even a handler that recovered an individual write error must not
	// publish a transaction with an incomplete oplog.
	if tx.failed != nil {
		_ = tx.Rollback()
		return tx.failed
	}
	err := tx.Transaction.Commit()
	if err == nil && tx.appended {
		tx.notify()
	}
	return err
}
