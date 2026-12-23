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

package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
)

type backend struct {
	db      *sql.DB
	dialect Dialect
	metrics prometheus.Collector
}

// NewBackend initializes the storage schema and implements the FerretDB backend contract.
func NewBackend(ctx context.Context, dialect Dialect, uri string) (backends.Backend, error) {
	db, err := dialect.Open(ctx, uri)
	if err != nil {
		return nil, err
	}
	return backends.BackendContract(&backend{
		db: db, dialect: dialect, metrics: collectors.NewDBStatsCollector(db, "ferretdb"),
	}), nil
}

func (b *backend) Close() {
	b.db.Close()
}

func (b *backend) Describe(ch chan<- *prometheus.Desc) {
	b.metrics.Describe(ch)
}

func (b *backend) Collect(ch chan<- prometheus.Metric) {
	b.metrics.Collect(ch)
}

func (b *backend) Status(ctx context.Context, _ *backends.StatusParams) (*backends.StatusResult, error) {
	rows, err := b.db.QueryContext(ctx, "SELECT options FROM ferret_collections")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := new(backends.StatusResult)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var options collectionOptions
		if err := json.Unmarshal(raw, &options); err != nil {
			return nil, err
		}
		result.CountCollections++
		if options.CappedSize > 0 {
			result.CountCappedCollections++
		}
	}
	return result, rows.Err()
}

func (b *backend) Database(name string) (backends.Database, error) {
	return backends.DatabaseContract(&database{b: b, name: name}), nil
}

func (b *backend) ListDatabases(ctx context.Context, params *backends.ListDatabasesParams) (*backends.ListDatabasesResult, error) {
	var name string
	if params != nil {
		name = params.Name
	}
	c := catalog{db: b.db, dialect: b.dialect}
	databases, err := c.databases(ctx, name)
	if err != nil {
		return nil, err
	}
	return &backends.ListDatabasesResult{Databases: databases}, nil
}

func (b *backend) DropDatabase(ctx context.Context, params *backends.DropDatabaseParams) error {
	return b.updateCatalog(ctx, func(c catalog) error { return c.dropDatabase(ctx, params.Name) })
}

func (b *backend) updateCatalog(ctx context.Context, update func(catalog) error) error {
	return updateCatalog(ctx, b.db, b.dialect, update)
}

func updateCatalog(ctx context.Context, db *sql.DB, dialect Dialect, update func(catalog) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := update(catalog{db: tx, dialect: dialect}); err != nil {
		return err
	}
	return tx.Commit()
}

type database struct {
	b    *backend
	name string
}

func (d *database) Collection(name string) (backends.Collection, error) {
	return backends.CollectionContract(&collection{
		db: d.b.db, dialect: d.b.dialect, database: d.name, name: name,
	}), nil
}

func (d *database) ListCollections(ctx context.Context, params *backends.ListCollectionsParams) (*backends.ListCollectionsResult, error) {
	var name string
	if params != nil {
		name = params.Name
	}
	c := catalog{db: d.b.db, dialect: d.b.dialect}
	collections, err := c.collections(ctx, d.name, name)
	if err != nil {
		return nil, err
	}
	return &backends.ListCollectionsResult{Collections: collections}, nil
}

func (d *database) CreateCollection(ctx context.Context, params *backends.CreateCollectionParams) error {
	tx, err := d.b.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	c := catalog{db: tx, dialect: d.b.dialect}
	if err = c.createCollection(ctx, d.name, params); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *database) DropCollection(ctx context.Context, params *backends.DropCollectionParams) error {
	return d.b.updateCatalog(ctx, func(c catalog) error { return c.dropCollection(ctx, d.name, params.Name) })
}

// SupportsRenameDropTarget reports that logical collections can be replaced transactionally.
func (d *database) SupportsRenameDropTarget() bool { return true }

// SupportsCheckedRename reports that the target snapshot is checked in the rename transaction.
func (d *database) SupportsCheckedRename() bool { return true }

func (d *database) RenameCollection(ctx context.Context, params *backends.RenameCollectionParams) error {
	if params.DropTarget {
		return d.b.updateCatalog(ctx, func(c catalog) error {
			return c.renameCollection(ctx, d.name, params)
		})
	}
	c := catalog{db: d.b.db, dialect: d.b.dialect}
	return c.renameCollection(ctx, d.name, params)
}

func (d *database) Stats(ctx context.Context, _ *backends.DatabaseStatsParams) (*backends.DatabaseStatsResult, error) {
	c := catalog{db: d.b.db, dialect: d.b.dialect}
	collections, err := c.collections(ctx, d.name, "")
	if err != nil {
		return nil, err
	}
	result := new(backends.DatabaseStatsResult)
	for _, info := range collections {
		collection := collection{db: d.b.db, dialect: d.b.dialect, database: d.name, name: info.Name}
		stats, err := collection.Stats(ctx, nil)
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
			continue // The collection was dropped after listing.
		}
		if err != nil {
			return nil, err
		}
		result.CountDocuments += stats.CountDocuments
		result.SizeCollections += stats.SizeCollection
		result.SizeIndexes += stats.SizeIndexes
		result.SizeTotal += stats.SizeTotal
	}
	return result, nil
}

func (c *collection) Explain(ctx context.Context, params *backends.ExplainParams) (*backends.ExplainResult, error) {
	var union []hashBranch
	index, bounds, err := c.readIndex(ctx, &union, params.IndexHint, params.Filter, params.SparseFilter, params.Min, params.Max, false)
	if err != nil {
		return nil, err
	}
	indexed := len(exactDocumentIDs(params.Filter)) != 0
	fields := []any{"stage", "COLLSCAN"}
	if storedMembership(index) {
		indexed = true
		fields = []any{"stage", "IXSCAN", "indexName", index.Name}
	} else if indexed {
		fields = []any{"stage", "IXSCAN", "indexName", backends.DefaultIndexName}
	}
	if _, _, ok := c.hintedOrdinaryRange("", nil, index, bounds); !indexed && ok {
		indexed = true
		fields = []any{"stage", "IXSCAN", "indexName", index.Name}
	}
	if !indexed && index.Name != "" {
		if hash, ok := hashedEqualityIndex(nil, index); ok && len(lookupHashes(params.Filter, hash.field, 2)) > 0 {
			indexed = true
			fields = []any{"stage", "IXSCAN", "indexName", index.Name}
		}
	}
	if _, args := c.hintedHashRange("", nil, index, bounds); len(args) != 0 && !indexed {
		indexed = true
		fields = []any{"stage", "IXSCAN", "indexName", index.Name}
	}
	if !indexed && len(union) > 0 {
		if _, args := c.hashUnionSQL("", make([]any, 2), union); len(args) > 2 {
			stages := types.MakeArray(len(union))
			for _, branch := range union {
				stage, err := types.NewDocument("stage", "IXSCAN", "indexName", branch.index.Name)
				if err != nil {
					return nil, err
				}
				stages.Append(stage)
			}
			fields = []any{"stage", "OR", "inputStages", stages}
			indexed = true
		}
	}
	direction := naturalDirection(params.Sort)
	switch direction {
	case 1:
		fields = append(fields, "direction", "forward")
	case -1:
		fields = append(fields, "direction", "backward")
	}
	plan, err := types.NewDocument(fields...)
	if err != nil {
		return nil, err
	}
	return &backends.ExplainResult{
		QueryPlanner: plan, FilterPushdown: indexed, SortPushdown: direction != 0,
		LimitPushdown: bounds == nil && params.Filter.Len() == 0 && params.Limit > 0,
	}, nil
}

// Compact leaves space reclamation to the database's normal storage management.
func (c *collection) Compact(context.Context, *backends.CompactParams) (*backends.CompactResult, error) {
	return new(backends.CompactResult), nil
}
