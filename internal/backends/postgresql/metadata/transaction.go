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

package metadata

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type catalogKey struct{}

// TransactionCatalog holds registrations private to a native PostgreSQL
// transaction. The registry lock protects created and the shared catalog.
// mu serializes DDL with cursor operations on the same pgx connection.
type TransactionCatalog struct {
	registry  *Registry
	pool      *pgxpool.Pool
	db        string
	tx        pgx.Tx
	mu        *sync.Mutex
	created   map[string]*Collection
	databases map[string]map[string]*Collection
}

// NewTransactionCatalog binds catalog writes to the caller's storage transaction.
func (r *Registry) NewTransactionCatalog(db string, p *pgxpool.Pool, tx pgx.Tx, mu *sync.Mutex) *TransactionCatalog {
	created := make(map[string]*Collection)
	return &TransactionCatalog{registry: r, pool: p, db: db, tx: tx, mu: mu, created: created, databases: map[string]map[string]*Collection{db: created}}
}

// ForDatabase returns a separate schema binding while retaining the shared
// connection, mutex and pending registrations for atomic publication.
func (c *TransactionCatalog) ForDatabase(ctx context.Context, db string) (*TransactionCatalog, error) {
	p, err := c.registry.getPool(ctx)
	if err != nil {
		return nil, err
	}
	if p != c.pool {
		return nil, backends.ErrTransactionsUnsupported
	}
	c.registry.rw.Lock()
	defer c.registry.rw.Unlock()
	if c.databases[db] == nil {
		c.databases[db] = make(map[string]*Collection)
	}
	bound := *c
	bound.db = db
	bound.created = c.databases[db]
	return &bound, nil
}

// Context exposes pending registrations to this transaction's commands.
func (c *TransactionCatalog) Context(ctx context.Context) context.Context {
	return backends.WithTransactionalDDL(context.WithValue(ctx, catalogKey{}, c))
}

func (r *Registry) pendingCatalog(ctx context.Context, db string) *TransactionCatalog {
	c, _ := ctx.Value(catalogKey{}).(*TransactionCatalog)
	if c == nil || c.registry != r || c.db != db {
		return nil
	}
	return c
}

// visibleCollection requires the registry read lock.
func (r *Registry) visibleCollection(ctx context.Context, db, name string) *Collection {
	if c := r.pendingCatalog(ctx, db); c != nil && c.created[name] != nil {
		return c.created[name].deepCopy()
	}
	return r.collectionGet(db, name)
}

// Publish registers all created collections together after a successful commit.
func (c *TransactionCatalog) Publish() {
	r := c.registry
	r.rw.Lock()
	defer r.rw.Unlock()
	for dbName, created := range c.databases {
		if len(created) == 0 {
			continue
		}
		if r.colls[dbName] == nil {
			r.colls[dbName] = make(map[string]*Collection)
		}
		db := r.colls[dbName]

		for name, coll := range created {
			db[name] = coll
		}
	}
}

// TransactionPool authenticates a transaction even before its first schema exists.
func (r *Registry) TransactionPool(ctx context.Context) (*pgxpool.Pool, error) {
	return r.getPool(ctx)
}
