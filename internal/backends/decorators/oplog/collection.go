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
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/logging"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// fixed OpLog database and collection names.
const (
	oplogDatabase   = "local"
	oplogCollection = "oplog.rs"
)

// collection implements backends.Collection interface by adding OpLog functionality to the wrapped collection.
type collection struct {
	origC  backends.Collection
	name   string
	dbName string
	origB  backends.Backend
	l      *slog.Logger
	notify func()
}

// newCollection creates a new Collection that wraps the given collection.
func newCollection(origC backends.Collection, name, dbName string, origB backends.Backend, notify func(), l *slog.Logger) backends.Collection {
	return &collection{
		origC:  origC,
		name:   name,
		dbName: dbName,
		origB:  origB,
		l:      l,
		notify: notify,
	}
}

// OpenChangeJournal preserves the underlying backend's transactional journal capability.
func (c *collection) OpenChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	collection, ok := c.origC.(backends.ChangeJournalCollection)
	if !ok {
		return nil, backends.ErrChangeJournalUnsupported
	}
	return collection.OpenChangeJournal(ctx)
}

// OpenArchivedChangeJournal preserves access to the underlying journal history.
func (c *collection) OpenArchivedChangeJournal(ctx context.Context, id string) (backends.ChangeJournal, string, error) {
	source, ok := c.origC.(backends.ChangeJournalArchive)
	if !ok {
		return nil, "", nil
	}
	return source.OpenArchivedChangeJournal(ctx, id)
}

func (c *collection) VectorIndexReady(ctx context.Context, spec backends.VectorIndexSpec) (bool, error) {
	source, ok := c.origC.(backends.VectorIndexCollection)
	if !ok {
		return false, nil
	}
	return source.VectorIndexReady(ctx, spec)
}

func (c *collection) CreateVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) error {
	source, ok := c.origC.(backends.VectorIndexCollection)
	if !ok {
		return backends.ErrVectorIndexUnsupported
	}
	return source.CreateVectorIndex(ctx, spec)
}

func (c *collection) DropVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) error {
	source, ok := c.origC.(backends.VectorIndexCollection)
	if !ok {
		return backends.ErrVectorIndexUnsupported
	}
	return source.DropVectorIndex(ctx, spec)
}

func (c *collection) VectorCandidates(ctx context.Context, spec backends.VectorIndexSpec, query []float64, count int, filter backends.VectorCandidateFilter, visit func(*types.Document) error) error {
	source, ok := c.origC.(backends.VectorIndexCollection)
	if !ok {
		return backends.ErrVectorIndexUnsupported
	}
	return source.VectorCandidates(ctx, spec, query, count, filter, visit)
}

// Query implements backends.Collection interface.
func (c *collection) Query(ctx context.Context, params *backends.QueryParams) (*backends.QueryResult, error) {
	return c.origC.Query(ctx, params)
}

// InsertAll implements backends.Collection interface.
func (c *collection) InsertAll(ctx context.Context, params *backends.InsertAllParams) (*backends.InsertAllResult, error) {
	res, err := c.origC.InsertAll(ctx, params)
	if err != nil {
		return nil, err
	}

	err = c.recordBatch(ctx, "i", len(params.Docs), func(i int) *types.Document { return params.Docs[i] })
	if err != nil {
		return nil, err
	}
	return res, nil
}

// UpdateAll records replacement updates, preserving the original identifier.
func (c *collection) UpdateAll(ctx context.Context, params *backends.UpdateAllParams) (*backends.UpdateAllResult, error) {
	res, err := c.origC.UpdateAll(ctx, params)
	if err != nil {
		return nil, err
	}
	err = record(ctx, c.origB, c.l, c.notify, c.dbName+"."+c.name, len(params.Docs), func(i int) *document {
		return &document{op: "u", o: params.Docs[i], o2: must.NotFail(types.NewDocument("_id", params.LookupID(i)))}
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// DeleteAll implements backends.Collection interface.
func (c *collection) DeleteAll(ctx context.Context, params *backends.DeleteAllParams) (*backends.DeleteAllResult, error) {
	res, err := c.origC.DeleteAll(ctx, params)
	if err != nil {
		return nil, err
	}
	ids := params.IDs
	if res.DeletedIDs != nil {
		ids = res.DeletedIDs
	}
	err = c.recordBatch(ctx, "d", len(ids), func(i int) *types.Document { return must.NotFail(types.NewDocument("_id", ids[i])) })
	if err != nil {
		return nil, err
	}
	return res, nil
}

func collectionUUID(ctx context.Context, b backends.Backend, dbName, name string) (types.Binary, bool) {
	db, err := b.Database(dbName)
	if err != nil {
		return types.Binary{}, false
	}
	list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name})
	if err != nil || len(list.Collections) != 1 {
		return types.Binary{}, false
	}
	id, err := uuid.Parse(list.Collections[0].UUID)
	if err != nil {
		return types.Binary{}, false
	}
	return types.Binary{Subtype: types.BinaryUUID, B: id[:]}, true
}

func (c *collection) recordBatch(ctx context.Context, kind string, n int, obj func(int) *types.Document) error {
	ns := c.dbName + "." + c.name
	// Session transactions combine statements in a separate applyOps envelope.
	// A backend without stable collection UUIDs also retains individual entries.
	if n > 1 && ctx.Value(journalKey{}) == nil {
		if ui, ok := collectionUUID(ctx, c.origB, c.dbName, c.name); ok {
			entries := batchEntries(ns, ui, kind, n, obj)
			return record(ctx, c.origB, c.l, c.notify, ns, len(entries), func(i int) *document { return entries[i] })
		}
	}
	return record(ctx, c.origB, c.l, c.notify, ns, n, func(i int) *document { return &document{op: kind, o: obj(i)} })
}

// batchEntries preserves insert order. MongoDB 8 batched deletes consume
// up to ten selected documents in reverse order within each batch.
func batchEntries(ns string, ui types.Binary, kind string, count int, obj func(int) *types.Document) []*document {
	var result []*document
	for start := 0; start < count; {
		end := count
		if kind == "d" {
			end = min(start+10, end)
		}
		ops := types.MakeArray(min(end-start, 10))
		size := int64(512) // reserve the fixed BSON command envelope
		for i := start; i < end; i++ {
			value := obj(i)
			op := must.NotFail(types.NewDocument("op", kind, "ns", ns, "ui", ui, "o", value))
			if kind == "i" {
				op.Set("o2", must.NotFail(types.NewDocument("_id", must.NotFail(value.Get("_id")))))
			}
			// Include room for an optional int32 stmtId in each operation.
			size += bson.DocumentSize(op) + 12 + int64(2+len(strconv.Itoa(i-start)))
			if i > start && size > types.MaxDocumentLen {
				break
			}
			ops.Append(op)
		}
		n := ops.Len()
		if n == 1 {
			result = append(result, &document{ns: ns, op: kind, o: obj(start)})
		} else {
			if kind == "d" {
				reversed := types.MakeArray(n)
				for i := n - 1; i >= 0; i-- {
					reversed.Append(must.NotFail(ops.Get(i)))
				}
				ops = reversed
			}
			result = append(result, &document{ns: "admin.$cmd", op: "c", o: must.NotFail(types.NewDocument("applyOps", ops))})
		}
		start += n
	}
	return result
}

// record retains best-effort logging outside a session transaction. Inside
// one, an append failure invalidates the entire transaction.
func record(ctx context.Context, backend backends.Backend, l *slog.Logger, notify func(), ns string, n int, entry func(int) *document) (err error) {
	if n == 0 {
		return nil
	}
	tx, _ := ctx.Value(journalKey{}).(*journalTransaction)
	defer func() {
		if err == nil {
			return
		}
		if tx != nil {
			tx.failed = err
			return
		}
		l.ErrorContext(ctx, "Failed to append oplog entries", logging.Error(err))
		err = nil
	}()
	if tx != nil {
		if tx.failed != nil {
			return tx.failed
		}
		return tx.queue(ctx, backend, ns, n, entry)
	}
	db, err := backend.Database(oplogDatabase)
	if err != nil {
		return err
	}
	list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: oplogCollection})
	if err != nil {
		return err
	}
	if len(list.Collections) == 0 {
		return nil
	}
	dest, err := db.Collection(oplogCollection)
	if err != nil {
		return err
	}
	now := time.Now()
	docs := make([]*types.Document, n)
	for i := range docs {
		d := entry(i)
		if d.ns == "" {
			d.ns = ns
		}
		docs[i], err = d.marshal(now)
		if err != nil {
			return err
		}
	}
	retry, tracked := ctx.Value(retryKey{}).(statementBatch)
	var last types.Timestamp
	if tracked {
		dbName, name, _ := strings.Cut(ns, ".")
		ui, _ := collectionUUID(ctx, backend, dbName, name)
		last = retry.annotate(docs, ui)
	}
	if _, err = dest.InsertAll(ctx, &backends.InsertAllParams{Docs: docs}); err != nil {
		return err
	}
	if tracked {
		*retry.previous = last
	}
	notify()
	return nil
}

// Explain implements backends.Collection interface.
func (c *collection) Explain(ctx context.Context, params *backends.ExplainParams) (*backends.ExplainResult, error) {
	return c.origC.Explain(ctx, params)
}

// Stats implements backends.Collection interface.
func (c *collection) Stats(ctx context.Context, params *backends.CollectionStatsParams) (*backends.CollectionStatsResult, error) {
	return c.origC.Stats(ctx, params)
}

// CountAll implements backends.Collection interface.
func (c *collection) CountAll(ctx context.Context, params *backends.CountAllParams) (*backends.CountAllResult, error) {
	return c.origC.CountAll(ctx, params)
}

// Compact implements backends.Collection interface.
func (c *collection) Compact(ctx context.Context, params *backends.CompactParams) (*backends.CompactResult, error) {
	return c.origC.Compact(ctx, params)
}

// SetIndexExpiration delegates the operation to the underlying collection.
func (c *collection) SetIndexExpiration(ctx context.Context, expiration backends.IndexExpiration) (*int32, error) {
	return backends.SetIndexExpiration(ctx, c.origC, expiration)
}

// IndexAccessStats delegates index statistics to the underlying collection.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	return backends.ReadIndexAccessStats(ctx, c.origC)
}

// SupportsSparseIndexes delegates the underlying collection capability.
func (c *collection) SupportsSparseIndexes() bool { return backends.SupportsSparseIndexes(c.origC) }

// SupportsCollatedSparseIndexes delegates the underlying collection capability.
func (c *collection) SupportsCollatedSparseIndexes() bool {
	return backends.SupportsCollatedSparseIndexes(c.origC)
}

// SupportsPlanarIndexes delegates the underlying collection capability.
func (c *collection) SupportsPlanarIndexes() bool { return backends.SupportsPlanarIndexes(c.origC) }

// ListIndexes implements backends.Collection interface.
func (c *collection) ListIndexes(ctx context.Context, params *backends.ListIndexesParams) (*backends.ListIndexesResult, error) {
	return c.origC.ListIndexes(ctx, params)
}

// CreateIndexes implements backends.Collection interface.
func (c *collection) CreateIndexes(ctx context.Context, params *backends.CreateIndexesParams) (*backends.CreateIndexesResult, error) { //nolint:lll // for readability
	return c.origC.CreateIndexes(ctx, params)
}

// DropIndexes implements backends.Collection interface.
func (c *collection) DropIndexes(ctx context.Context, params *backends.DropIndexesParams) (*backends.DropIndexesResult, error) {
	return c.origC.DropIndexes(ctx, params)
}
