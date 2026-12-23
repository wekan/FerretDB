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
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// collection implements backends.Collection interface.
type collection struct {
	r      *metadata.Registry
	dbName string
	name   string
}

// newCollection creates a new Collection.
func newCollection(r *metadata.Registry, dbName, name string) backends.Collection {
	return backends.CollectionContract(&collection{
		r:      r,
		dbName: dbName,
		name:   name,
	})
}

// Query implements backends.Collection interface.
func (c *collection) Query(ctx context.Context, params *backends.QueryParams) (*backends.QueryResult, error) {
	if params.PlanStats != nil {
		*params.PlanStats = backends.QueryPlanStats{}
	}
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs),
		}, nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if meta == nil {
		if source, ok := strings.CutPrefix(c.name, "system.buckets."); ok && source != "" {
			return c.queryTimeSeriesBuckets(ctx, source, params.MeasureCollectionScan)
		}
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs),
		}, nil
	}

	var tracker func([]string)
	if backends.IndexAccessTracking(ctx) {
		tracker = c.r.IndexUsageTracker(meta.Settings.UUID)
	}

	distinctPushdown := params.DistinctField != "" && len(params.DecodeFields) != 0 &&
		!params.OnlyRecordIDs && !meta.HasRecordIDs()
	index, membership, bounds, err := resolveIndexHint(meta, params.IndexHint, params.Min, params.Max, params.OrderByIndex || params.IndexKeyFilter != nil)
	if err != nil {
		return nil, err
	}
	bounds.SetKeyFilter(params.IndexKeyFilter)
	if index == "" {
		if numericIndex, field := preferredNumericRangeIndex(meta.TableName, meta.Settings.Indexes, params.Filter); field != "" {
			q := fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %q ON %q (%s)`, numericIndex, meta.TableName,
				fmt.Sprintf(`%s->>%s`, metadata.DefaultColumn, quoteJSONLabel(field)))
			if _, err := db.ExecContext(ctx, q); err == nil {
				index = numericIndex
			}
		}
	}
	// An array membership filter: candidates by _id from the multikey side
	// table (query_multikey.go), read through the unique _id index.
	var multikey multikeySelection
	if index == "" && !meta.TimeSeries() {
		multikey = multikeyCandidates(meta, params.Filter)
		index = multikey.index
	}
	filter := params.Filter
	var hashCond string
	var hashArgs []any
	if (index == "" || params.IndexHint != nil) && params.Limit == 0 && !params.OnlyRecordIDs {
		var indexedFields []string
		var candidateIndex string
		hashCond, hashArgs, candidateIndex, indexedFields = hashedCandidates(meta, filter, index)
		if hashCond != "" {
			index = candidateIndex
			filter = backends.WithoutHashedIndexFields(filter, indexedFields)
		}
	}
	if hashCond == "" && index == "" {
		index = preferredCompoundIndex(meta.TableName, meta.Settings.Indexes, params.Filter)
	}
	if hashCond == "" && index == "" && distinctPushdown {
		index = preferredDistinctIndex(meta.TableName, meta.Settings.Indexes, params.DistinctField, params.DecodeFields)
	}
	if hashCond == "" && index == "" {
		index, membership = preferredSparseIndex(meta, params.Filter)
	}
	if hashCond == "" && index == "" {
		index, membership = preferredPartialIndex(meta, params.Filter)
	}
	indexClause := plannerIndexClause(meta, index)

	// Push the filter's top-level equality conditions down to
	// SQLite (superset semantics; the Go filter stays authoritative). Previously
	// only a bare {_id: X} filter was pushed down, so every other query decoded
	// the WHOLE collection in Go on every Meteor poll.
	whereClause, args := prepareWhereClause(filter)
	whereClause, args = narrowByIndexBounds(whereClause, args, bounds, meta, index)
	whereClause = addIndexPredicate(whereClause, membership)
	if hashCond != "" {
		if whereClause == "" {
			whereClause = " WHERE " + hashCond
		} else {
			whereClause += " AND " + hashCond
		}
		args = append(args, hashArgs...)
	}
	if multikey.where != "" {
		if tracker != nil && !multikey.selectsID && !strings.Contains(whereClause, jsonPathExpr("_id")) {
			record := tracker
			tracker = func(indexes []string) {
				indexes = slices.DeleteFunc(slices.Clone(indexes), func(name string) bool {
					return name == backends.DefaultIndexName
				})
				record(indexes)
			}
		}
		if whereClause == "" {
			whereClause = " WHERE " + multikey.where
		} else {
			whereClause += " AND " + multikey.where
		}
		args = append(args, multikey.args...)
	}

	if params.MatchCollectionUUID != "" {
		if whereClause == "" {
			whereClause = " WHERE "
		} else {
			whereClause += " AND "
		}
		whereClause += metadata.MatchCollectionUUIDPredicate
		args = append(args, c.name, meta.TableName, params.MatchCollectionUUID)
	}
	if meta.Capped() && params.StartRecordID != 0 {
		if whereClause == "" {
			whereClause = " WHERE "
		} else {
			whereClause += " AND "
		}
		whereClause += metadata.RecordIDColumn + " >= ?"
		args = append(args, params.StartRecordID)
	}
	if distinctPushdown {
		exists := `json_type(` + jsonPathExpr(params.DistinctField) + `) IS NOT NULL`
		if whereClause == "" {
			whereClause = ` WHERE ` + exists
		} else {
			whereClause += ` AND ` + exists
		}
	}

	// The client's sort, applied by SQLite when it can be (query_ordered.go).
	if bounds == nil && params.OrderBy.Len() > 0 && params.Sort.Len() == 0 && params.Limit == 0 &&
		!meta.HasRecordIDs() && !params.OnlyRecordIDs && !distinctPushdown {
		if orderBy := orderByClause(params.OrderBy); orderBy != "" {
			suffix := indexClause + whereClause + orderBy
			var indexes []string
			if tracker != nil || params.PlanStats != nil {
				indexes = sqlitePlanIndexes(ctx, db, meta, orderedRowIDQuery(meta.TableName, suffix), args, params)
			}
			iter, err := queryOrdered(ctx, db, meta.TableName, suffix, args, planDecodeFields(params))
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			if tracker != nil && len(indexes) != 0 {
				tracker(indexes)
			}
			if params.PlanStats != nil {
				params.PlanStats.IndexesUsed = indexes
				params.PlanStats.KeyPerCandidate = params.PlanStats.KeyPerCandidate && len(indexes) == 1 && (hashCond != "" || params.SingleIDEquality())
			}

			return &backends.QueryResult{Iter: common.FilterHashPrefix(ctx, iter, params.PlanStats), Ordered: true}, nil
		}
	}

	suffix := indexClause + whereClause + prepareOrderByClause(params.Sort, meta.HasRecordIDs())

	if params.Limit != 0 {
		suffix += ` LIMIT ?`
		args = append(args, params.Limit)
	}

	q := ""
	if distinctPushdown {
		q = prepareDistinctSelectClause(meta.TableName, params.Comment, params.DecodeFields, suffix)
	} else {
		q = prepareSelectClause(meta.TableName, params.Comment, meta.HasRecordIDs(), params.OnlyRecordIDs) + suffix
	}

	var indexes []string
	if tracker != nil || params.PlanStats != nil {
		indexes = sqlitePlanIndexes(ctx, db, meta, q, args, params)
	}

	queryStarted := time.Now()
	rows, err := db.QueryContext(ctx, q, args...)
	queryDuration := time.Since(queryStarted)
	if err != nil {
		if params.IndexHint != nil && strings.Contains(err.Error(), "no such index:") {
			return nil, backends.ErrIndexHintNotFound
		}
		if params.MatchCollectionUUID != "" && strings.Contains(err.Error(), "no such table:") {
			return &backends.QueryResult{Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs)}, nil
		}
		return nil, lazyerrors.Error(err)
	}

	iter := newQueryIterator(ctx, rows, params.OnlyRecordIDs, planDecodeFields(params))
	if os.Getenv("DEBUGSPEED") == "true" {
		iter = newSpeedQueryIterator(iter, &querySpeed{
			logger:       c.r.Logger(),
			database:     c.dbName,
			collection:   c.name,
			operation:    params.Operation,
			filterFields: queryFieldNames(params.Filter),
			sortFields:   queryFieldNames(params.Sort),
			index:        index,
			// The statement text holds only `?` placeholders, never a filter
			// value, so it is as shareable as the field names above - and it
			// is what tells which WHERE / ORDER BY SQLite actually ran.
			sql:           q,
			limit:         params.Limit,
			queryDuration: queryDuration,
		})
	}

	if stats := params.PlanStats; stats != nil {
		stats.KeyPerCandidate = stats.KeyPerCandidate && len(indexes) == 1 && (hashCond != "" || bounds == nil && params.SingleIDEquality()) && !distinctPushdown
	}
	var result types.DocumentsIterator = iter
	if indexes != nil && (params.PlanStats != nil || len(indexes) != 0 && tracker != nil) {
		stats := params.PlanStats
		result = &indexUsageIterator{DocumentsIterator: iter, record: func() {
			if stats != nil {
				stats.IndexesUsed = indexes
			}
			if tracker != nil && len(indexes) != 0 {
				tracker(indexes)
			}
		}}
	}

	result = bounds.Wrap(ctx, common.FilterHashPrefix(ctx, result, params.PlanStats), params.OrderByIndex)
	res := &backends.QueryResult{ExclusiveConnection: c.r.InMemory(), Iter: result, CollectionScanned: params.MeasureCollectionScan}
	if meta.TimeSeries() {
		res.TimeSeries = &meta.Settings.TimeSeries
	}
	return res, nil
}

func queryFieldNames(doc *types.Document) string {
	if doc == nil {
		return ""
	}
	return strings.Join(doc.Keys(), ",")
}

// InsertAll implements backends.Collection interface.
func (c *collection) InsertAll(ctx context.Context, params *backends.InsertAllParams) (result *backends.InsertAllResult, writeErr error) {
	defer classifyWriteError(ctx, &writeErr)
	// Only take the registry's GLOBAL write lock when the collection
	// does not exist yet. CollectionCreate write-locks the whole registry even
	// when it is a no-op, so previously EVERY insert (sessions, activities, login
	// tokens, ...) stalled all concurrent readers' RLocks — a steady stream of
	// small Meteor writes kept every polling query futex-waiting. CollectionCreate
	// is idempotent, so two racing first inserts are still safe.
	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if meta == nil && params.ProfileUUID == "" {
		if _, err := c.r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: c.dbName, Name: c.name}); err != nil {
			return nil, lazyerrors.Error(err)
		}
		meta, err = c.r.CollectionGet(ctx, c.dbName, c.name)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
	}
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil || meta == nil {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}

	// Validate the full batch before writing any measurement. The insert handler
	// can then retry individual documents to report their original write indexes.
	if meta.TimeSeries() {
		opts := meta.Settings.TimeSeries
		for _, doc := range params.Docs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value, _ := doc.Get(opts.TimeField)
			if _, ok := value.(time.Time); !ok {
				return nil, &backends.InvalidTimeSeriesMeasurementError{TimeField: opts.TimeField}
			}
		}
	}

	err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if params.ProfileUUID != "" {
			var matches bool
			if err := tx.QueryRowContext(ctx, "SELECT "+metadata.MatchCollectionUUIDPredicate, c.name, meta.TableName, params.ProfileUUID).Scan(&matches); err != nil {
				return err
			}
			if !matches {
				return fmt.Errorf("profile collection changed")
			}
		}
		if err := meta.RecheckValidation(ctx, tx, params.Recheck, params.Docs); err != nil {
			return err
		}
		if c.name == backends.SearchIndexCatalogName {
			for _, doc := range params.Docs {
				if err := ctx.Err(); err != nil {
					return err
				}
				value, _ := doc.Get("owner")
				owner, ok := value.(string)
				if !ok || owner == "" {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Search index record requires a collection owner")
				}
				exists, err := metadata.SearchIndexOwnerExists(ctx, tx, owner)
				if err != nil {
					return err
				}
				if !exists {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "Search index collection no longer exists")
				}
			}
		}

		if c.name == backends.ProfileCollectionName && meta.Capped() {
			// Process-local timestamp counters can overlap in the same second.
			// Read the tail in the insert transaction so a new profile cannot
			// sort before existing records and be evicted immediately.
			var tail int64
			q := fmt.Sprintf("SELECT COALESCE(MAX(%s),0) FROM %q", metadata.RecordIDColumn, meta.TableName)
			if err := tx.QueryRowContext(ctx, q).Scan(&tail); err != nil {
				return err
			}
			if err := backends.OrderProfileRecords(params.Docs, tail); err != nil {
				return err
			}
		}
		var watermark int64
		if meta.TimeSeries() {
			if err := metadata.EnsureTimeSeriesBucketAssignment(ctx, tx, meta.TableName, meta.Settings.TimeSeries); err != nil {
				return err
			}
			var err error
			watermark, err = metadata.TimeSeriesInsertWatermark(ctx, tx, meta.TableName)
			if err != nil {
				return err
			}
		}
		batchSize := c.r.BatchSize
		if batchSize < 1 {
			panic("batch-size should be greater or equal to 1")
		}

		var batch []*types.Document
		docs := params.Docs

		for len(docs) > 0 {
			i := min(batchSize, len(docs))
			batch, docs = docs[:i], docs[i:]

			q, args, err := prepareInsertStatement(ctx, meta.TableName, meta.HasRecordIDs(), meta.JSONB(), batch)
			if err != nil {
				return lazyerrors.Error(err)
			}

			if _, err = tx.ExecContext(ctx, q, args...); err != nil {
				if pool.IsUniqueConstraint(err) {
					return backends.NewError(backends.ErrorCodeInsertDuplicateID, err)
				}

				return lazyerrors.Error(pool.MapIndexKeyError(err))
			}
		}

		if meta.TimeSeries() {
			return metadata.RecordTimeSeriesInserts(ctx, tx, meta.TableName, meta.Settings.TimeSeries, watermark)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return new(backends.InsertAllResult), nil
}

const searchRevisionPredicate = " AND COALESCE(json_extract(" + metadata.DefaultColumn + ", '$.revision'), json_extract(" + metadata.DefaultColumn + ", '$.id')) = ?"

// UpdateAll implements backends.Collection interface.
func (c *collection) UpdateAll(ctx context.Context, params *backends.UpdateAllParams) (result *backends.UpdateAllResult, writeErr error) {
	defer classifyWriteError(ctx, &writeErr)
	var res backends.UpdateAllResult
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return &res, nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if meta == nil {
		return &res, nil
	}

	value := "?"
	if meta.JSONB() {
		value = "jsonb(?)"
	}

	idColumn := metadata.IDColumn
	if meta.TimeSeries() {
		idColumn = metadata.RecordIDColumn
	}
	q := fmt.Sprintf(`UPDATE %q SET %s = %s WHERE %s = ?`, meta.TableName, metadata.DefaultColumn, value, idColumn)

	guard := c.name == backends.SearchIndexCatalogName && params.SearchIndexRevision != ""
	if guard {
		q += searchRevisionPredicate
	}

	err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if err := meta.RecheckValidation(ctx, tx, params.Recheck, params.Docs); err != nil {
			return err
		}
		var position, databasePosition int64
		var databaseJournal string
		var recording bool
		var operation string
		switch {
		case params.Replacement:
			operation = "replace"
		case !params.UpdatePaths.Empty():
			var err error
			operation, err = params.UpdatePaths.JournalOperation()
			if err != nil {
				return err
			}
		}
		if operation != "" {
			var err error
			position, recording, err = meta.JournalPosition(ctx, tx)
			if err != nil {
				return err
			}
			databaseJournal, databasePosition, err = metadata.DatabaseJournalPosition(ctx, tx)
			if err != nil {
				return err
			}
		}

		for i, doc := range params.Docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			b, err := sjson.Marshal(doc)
			if err != nil {
				return lazyerrors.Error(err)
			}

			var arg any
			if meta.TimeSeries() {
				if doc.RecordID() == 0 {
					return fmt.Errorf("time-series update requires a record ID")
				}
				arg = doc.RecordID()
			} else {
				id := params.LookupID(i)
				must.NotBeZero(id)
				arg = string(must.NotFail(sjson.MarshalSingleValue(id)))
			}

			args := []any{string(b), arg}
			if guard {
				args = append(args, params.SearchIndexRevision)
			}
			r, err := tx.ExecContext(ctx, q, args...)
			if err != nil {
				if pool.IsUniqueConstraint(err) {
					return backends.NewError(backends.ErrorCodeInsertDuplicateID, err)
				}
				return lazyerrors.Error(pool.MapIndexKeyError(err))
			}

			ra, err := r.RowsAffected()
			if err != nil {
				return lazyerrors.Error(err)
			}

			res.Updated += int32(ra)
		}

		if recording {
			if err := meta.MarkJournalUpdates(ctx, tx, position, operation); err != nil {
				return err
			}
		}
		if databaseJournal != "" {
			return metadata.MarkDatabaseJournalUpdates(ctx, tx, databaseJournal, c.name, databasePosition, operation)
		}

		return nil
	})
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &res, nil
}

// DeleteAll implements backends.Collection interface.
func (c *collection) DeleteAll(ctx context.Context, params *backends.DeleteAllParams) (result *backends.DeleteAllResult, writeErr error) {
	defer classifyWriteError(ctx, &writeErr)
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return &backends.DeleteAllResult{Deleted: 0}, nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if meta == nil {
		if err := c.rejectTimeSeriesBucketWrite(ctx); err != nil {
			return nil, err
		}
		return &backends.DeleteAllResult{Deleted: 0}, nil
	}

	// TODO https://github.com/FerretDB/FerretDB/issues/3888

	var column string
	var placeholders []string
	var args []any

	if params.RecordIDs == nil {
		if meta.TimeSeries() {
			return nil, fmt.Errorf("time-series delete requires record IDs")
		}
		placeholders = make([]string, len(params.IDs))
		args = make([]any, len(params.IDs))

		for i, id := range params.IDs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			placeholders[i] = "?"
			args[i] = string(must.NotFail(sjson.MarshalSingleValue(id)))
		}

		column = metadata.IDColumn
	} else {
		placeholders = make([]string, len(params.RecordIDs))
		args = make([]any, len(params.RecordIDs))

		for i, id := range params.RecordIDs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			placeholders[i] = "?"
			args[i] = id
		}

		column = metadata.RecordIDColumn
	}

	where := fmt.Sprintf("%s IN (%s)", column, strings.Join(placeholders, ", "))
	if c.name == backends.SearchIndexCatalogName && params.SearchIndexRevision != "" {
		where += searchRevisionPredicate
		args = append(args, params.SearchIndexRevision)
	}
	if params.ProfileUUID != "" {
		where += " AND " + metadata.MatchCollectionUUIDPredicate
		args = append(args, c.name, meta.TableName, params.ProfileUUID)
	}
	if ttl := params.TTLIndex; ttl != nil {
		var filter any
		if ttl.PartialFilterExpression != nil {
			encoded, err := sjson.Marshal(ttl.PartialFilterExpression)
			if err != nil {
				return nil, err
			}
			// Match the JSON encoding used when the SQLite catalog embeds sjson.
			filter = string(must.NotFail(json.Marshal(json.RawMessage(encoded))))
		}
		where += " AND " + metadata.MatchTTLIndexPredicate
		args = append(args, meta.TableName, meta.Settings.UUID, ttl.Name, *ttl.ExpireAfterSeconds, ttl.Key[0].Field, filter)
		if params.TTLMatch != nil {
			return deleteExpiredDocuments(ctx, db, meta.TableName, where, args, params.TTLMatch)
		}
	}

	q := fmt.Sprintf("DELETE FROM %q WHERE %s", meta.TableName, where)

	var res sql.Result
	err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
		var execErr error
		res, execErr = tx.ExecContext(ctx, q, args...)
		return execErr
	})
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	ra, err := res.RowsAffected()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &backends.DeleteAllResult{
		Deleted: int32(ra),
	}, nil
}

// Explain implements backends.Collection interface.
func (c *collection) Explain(ctx context.Context, params *backends.ExplainParams) (*backends.ExplainResult, error) {
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if meta == nil {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	selectClause := prepareSelectClause(meta.TableName, "", meta.HasRecordIDs(), false)
	var multikey multikeySelection
	index, membership, bounds, err := resolveIndexHint(meta, params.IndexHint, params.Min, params.Max, false)
	if err != nil {
		return nil, err
	}
	if index == "" && !meta.TimeSeries() {
		multikey = multikeyCandidates(meta, params.Filter)
		index = multikey.index
	}
	filter := params.Filter
	var hashCond string
	var hashArgs []any
	if (params.IndexHint != nil && index != "") || (index == "" && params.Limit == 0) {
		var indexedFields []string
		var candidate string
		hashCond, hashArgs, candidate, indexedFields = hashedCandidates(meta, filter, index)
		if candidate != "" {
			index = candidate
		}
		filter = backends.WithoutHashedIndexFields(filter, indexedFields)
	}

	if hashCond == "" && index == "" {
		index = preferredCompoundIndex(meta.TableName, meta.Settings.Indexes, params.Filter)
	}
	if hashCond == "" && index == "" {
		index, membership = preferredSparseIndex(meta, params.Filter)
	}
	if hashCond == "" && index == "" {
		index, membership = preferredPartialIndex(meta, params.Filter)
	}
	selectClause += plannerIndexClause(meta, index)

	// Same pushdown as Query — top-level equality conditions
	// (superset semantics; the Go filter stays authoritative).
	whereClause, args := prepareWhereClause(filter)
	whereClause, args = narrowByIndexBounds(whereClause, args, bounds, meta, index)
	whereClause = addIndexPredicate(whereClause, membership)
	if hashCond != "" {
		whereClause = addIndexPredicate(whereClause, hashCond)
		args = append(args, hashArgs...)
	}
	if multikey.where != "" {
		if whereClause == "" {
			whereClause = ` WHERE ` + multikey.where
		} else {
			whereClause += ` AND ` + multikey.where
		}
		args = append(args, multikey.args...)
	}
	filterPushdown := whereClause != ""

	orderByClause := prepareOrderByClause(params.Sort, meta.HasRecordIDs())
	sortPushdown := orderByClause != ""

	q := `EXPLAIN QUERY PLAN ` + selectClause + whereClause + orderByClause

	var limitPushdown bool

	if params.Limit != 0 {
		q += ` LIMIT ?`
		args = append(args, params.Limit)
		limitPushdown = true
	}

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		if params.IndexHint != nil && strings.Contains(err.Error(), "no such index:") {
			return nil, backends.ErrIndexHintNotFound
		}
		return nil, lazyerrors.Error(err)
	}

	defer rows.Close()

	queryPlan, err := types.NewArray()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	for rows.Next() {
		var id int32
		var parent int32
		var notused int32
		var detail string

		// SQLite query plan can be interpreted as a tree.
		// Each row of query plan represents a node of this tree,
		// it contains node id, parent id, auxiliary integer field, and a description.
		// See https://www.sqlite.org/eqp.html for further details.
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			return nil, lazyerrors.Error(err)
		}

		queryPlan.Append(fmt.Sprintf("id=%d parent=%d notused=%d detail=%s", id, parent, notused, detail))
	}

	return &backends.ExplainResult{
		QueryPlanner:   must.NotFail(types.NewDocument("Plan", queryPlan)),
		FilterPushdown: filterPushdown,
		SortPushdown:   sortPushdown,
		LimitPushdown:  limitPushdown,
	}, nil
}

// Stats implements backends.Collection interface.
func (c *collection) Stats(ctx context.Context, params *backends.CollectionStatsParams) (*backends.CollectionStatsResult, error) {
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	coll, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if coll == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}
	stats, err := collectionsStats(ctx, db, []*metadata.Collection{coll}, params.Refresh)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var bucketStats *backends.TimeSeriesBucketStats
	if coll.TimeSeries() {
		bucketStats, err = c.r.TimeSeriesStats(ctx, c.dbName, c.name)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
	}

	placeholders := make([]string, 0, len(coll.Settings.Indexes))
	args := make([]any, 0, len(coll.Settings.Indexes))
	indexMap := map[string]string{}

	for _, index := range coll.Settings.Indexes {
		placeholders = append(placeholders, "?")
		args = append(args, coll.TableName+"_"+index.Name)
		indexMap[coll.TableName+"_"+index.Name] = index.Name
	}

	q := fmt.Sprintf(`
		SELECT
			name,
			pgsize
		FROM dbstat
		WHERE name IN (%s) AND aggregate = TRUE`,
		strings.Join(placeholders, ", "),
	)

	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	defer rows.Close()

	indexSizes := make([]backends.IndexSize, len(indexMap))
	var i int

	for rows.Next() {
		var name string
		var size int64

		if err = rows.Scan(&name, &size); err != nil {
			return nil, lazyerrors.Error(err)
		}

		indexName, ok := indexMap[name]
		if !ok {
			// new index have been created since fetching metadata
			continue
		}

		indexSizes[i] = backends.IndexSize{
			Name: indexName,
			Size: size,
		}
		i++
	}

	if rows.Err() != nil {
		return nil, lazyerrors.Error(rows.Err())
	}

	return &backends.CollectionStatsResult{
		CountDocuments:  stats.countDocuments,
		SizeTotal:       stats.sizeTables + stats.sizeIndexes,
		SizeIndexes:     stats.sizeIndexes,
		SizeCollection:  stats.sizeTables,
		IndexSizes:      indexSizes,
		SizeFreeStorage: stats.sizeFreeStorage,
		TimeSeries:      bucketStats,
	}, nil
}

// CountAll implements backends.Collection interface.
func (c *collection) CountAll(ctx context.Context, params *backends.CountAllParams) (*backends.CountAllResult, error) {
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return new(backends.CountAllResult), nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if meta == nil {
		if source, ok := strings.CutPrefix(c.name, "system.buckets."); ok && source != "" {
			count, err := c.r.CountTimeSeriesBuckets(ctx, c.dbName, source)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}
			return &backends.CountAllResult{Count: count}, nil
		}
		return new(backends.CountAllResult), nil
	}

	var res backends.CountAllResult
	if err := db.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM %q`, meta.TableName)).Scan(&res.Count); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &res, nil
}

// Compact implements backends.Collection interface.
func (c *collection) Compact(ctx context.Context, params *backends.CompactParams) (*backends.CompactResult, error) {
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return nil, backends.NewError(
			backends.ErrorCodeDatabaseDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	coll, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if coll == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	q := `PRAGMA incremental_vacuum`
	if params != nil && params.Full {
		q = `VACUUM`
	}

	if _, err := db.ExecContext(ctx, q); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return new(backends.CompactResult), nil
}

// SupportsHashedIndexes reports that hashed indexes are stored in SQLite.
func (c *collection) SupportsHashedIndexes() bool { return true }

// SupportsSparseIndexes reports that ordinary sparse indexes are supported.
func (c *collection) SupportsSparseIndexes() bool { return true }

// SupportsCollatedSparseIndexes reports that collated sparse indexes are supported.
func (c *collection) SupportsCollatedSparseIndexes() bool { return true }

// SupportsPlanarIndexes reports that 2d index metadata is persisted.
func (c *collection) SupportsPlanarIndexes() bool { return true }

// SetIndexExpiration updates the collection's stored TTL metadata.
func (c *collection) SetIndexExpiration(ctx context.Context, expiration backends.IndexExpiration) (*int32, error) {
	old, err := c.ModifyIndex(ctx, backends.IndexModification{IndexExpiration: expiration, SetExpiration: true})
	if err != nil {
		return nil, err
	}
	return old.Expiration, nil
}

// ModifyUniqueIndex uses the same transaction as the other index options.
func (c *collection) ModifyUniqueIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	return c.ModifyIndex(ctx, change)
}

// ModifyIndex applies all requested options in one catalog transaction.
func (c *collection) ModifyIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	return c.r.ModifyIndex(ctx, c.dbName, c.name, change)
}

// ListIndexes implements backends.Collection interface.
func (c *collection) ListIndexes(ctx context.Context, params *backends.ListIndexesParams) (*backends.ListIndexesResult, error) {
	db := c.r.DatabaseGetExisting(ctx, c.dbName)
	if db == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	coll, err := c.r.ReadIndexCatalog(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	if coll == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	indexes, err := coll.Settings.BackendIndexes()
	if err != nil {
		return nil, err
	}
	if params != nil && params.GeoHistory {
		if err := coll.LoadGeoHistory(ctx, db, indexes); err != nil {
			return nil, err
		}
	}
	if params != nil && params.CatalogOrder {
		order := make(map[string]int64, len(indexes))
		for i, index := range coll.Settings.Indexes {
			order[index.Name] = int64(i + 1)
		}
		for i := range indexes {
			indexes[i].CatalogOrder = order[indexes[i].Name]
		}
	}
	return &backends.ListIndexesResult{Validation: coll.Settings.Validation, TextIndexMetadata: true, Indexes: indexes}, nil
}

// CreateIndexes implements backends.Collection interface.
func (c *collection) CreateIndexes(ctx context.Context, params *backends.CreateIndexesParams) (*backends.CreateIndexesResult, error) { //nolint:lll // for readability
	indexes := make([]metadata.IndexInfo, len(params.Indexes))
	for i, index := range params.Indexes {
		indexes[i] = metadata.IndexInfo{
			Name:                 index.Name,
			Key:                  make([]metadata.IndexKeyPair, len(index.Key)),
			ExpireAfterSeconds:   index.ExpireAfterSeconds,
			Unique:               index.Unique,
			Sparse:               index.Sparse,
			Hidden:               index.Hidden,
			Sphere2DIndexVersion: index.Sphere2DIndexVersion,
			SphereLevels:         index.SphereLevels,
			Plane2DOptions:       index.Plane2DOptions,
		}

		if index.TextOptions != nil {
			indexes[i].TextOptions = &metadata.TextIndexOptions{
				Weights:          index.TextOptions.Weights,
				DefaultLanguage:  index.TextOptions.DefaultLanguage,
				LanguageOverride: index.TextOptions.LanguageOverride,
				TextIndexVersion: index.TextOptions.TextIndexVersion,
			}
		}

		if index.Collation != nil {
			b, err := sjson.Marshal(index.Collation)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			indexes[i].Collation = b
		}

		if index.PartialFilterExpression != nil {
			b, err := sjson.Marshal(index.PartialFilterExpression)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			indexes[i].PartialFilterExpression = b
		}

		for j, key := range index.Key {
			indexes[i].Key[j] = metadata.IndexKeyPair{
				Field:      key.Field,
				Descending: key.Descending,
				Text:       key.Text,
				Sphere2D:   key.Sphere2D,
				Plane2D:    key.Plane2D,
				Hashed:     key.Hashed,
			}
		}
	}

	err := c.r.IndexesCreate(ctx, c.dbName, c.name, indexes)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return new(backends.CreateIndexesResult), nil
}

// DropIndexes implements backends.Collection interface.
func (c *collection) DropIndexes(ctx context.Context, params *backends.DropIndexesParams) (*backends.DropIndexesResult, error) {
	err := c.r.IndexesDrop(ctx, c.dbName, c.name, params.Indexes)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return new(backends.DropIndexesResult), nil
}

// check interfaces
var (
	_ backends.Collection = (*collection)(nil)
)

// SQLite can pick a hidden physical index on its own unless we constrain the plan.
func plannerIndexClause(meta *metadata.Collection, index string) string {
	if index != "" {
		return indexHint(index)
	}
	for _, candidate := range meta.Settings.Indexes {
		if candidate.Hidden {
			return " NOT INDEXED"
		}
	}
	return ""
}
