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

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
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

// OpenChangeJournal implements backends.ChangeJournalCollection.
func (c *collection) OpenChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	return c.r.OpenChangeJournal(ctx, c.dbName, c.name)
}

// OpenArchivedChangeJournal implements backends.ChangeJournalArchive.
func (c *collection) OpenArchivedChangeJournal(ctx context.Context, id string) (backends.ChangeJournal, string, error) {
	return c.r.OpenArchivedJournal(ctx, c.dbName, c.name, id)
}

// Query implements backends.Collection interface.
func (c *collection) Query(ctx context.Context, params *backends.QueryParams) (*backends.QueryResult, error) {
	if params.PlanStats != nil {
		*params.PlanStats = backends.QueryPlanStats{}
	}
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs),
		}, nil
	}

	meta, err := c.readCatalog(ctx, p)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs),
		}, nil
	}

	opts := &selectParams{
		Schema:        c.dbName,
		Table:         meta.TableName,
		Indexes:       meta.Indexes,
		Comment:       params.Comment,
		Capped:        meta.Capped(),
		OnlyRecordIDs: params.OnlyRecordIDs,
	}

	var placeholder metadata.Placeholder

	where, args, filter, bounds, err := c.prepareIndexedRead(&placeholder, meta, params.Filter, params.IndexHint,
		params.Min, params.Max, params.OrderByIndex || params.IndexKeyFilter != nil, params.Limit == 0 && !params.OnlyRecordIDs)
	if err != nil {
		return nil, err
	}

	bounds.SetKeyFilter(params.IndexKeyFilter)
	// Membership tests through the arrays' GIN indexes (query_multikey.go).
	if mk, mkArgs := multikeyWhere(&placeholder, meta, filter); mk != "" {
		if where == "" {
			where = ` WHERE ` + mk
		} else {
			where += ` AND ` + mk
		}

		args = append(args, mkArgs...)
	}

	if params.MatchCollectionUUID != "" {
		if where == "" {
			where = " WHERE "
		} else {
			where += " AND "
		}
		where += metadata.MatchCollectionUUIDPredicate(c.dbName, &placeholder)
		args = append(args, c.name, meta.TableName, params.MatchCollectionUUID)
	}
	q, args, err := c.indexedSelect(opts, &placeholder, params.Filter, args, params.Limit == 0 && !params.OnlyRecordIDs)
	if err != nil {
		return nil, err
	}
	q += where

	sort, sortArgs := prepareOrderByClause(params.Sort, meta.Capped())

	q += sort
	args = append(args, sortArgs...)

	if params.Limit != 0 && bounds == nil {
		q += fmt.Sprintf(` LIMIT %s`, placeholder.Next())
		args = append(args, params.Limit)
	}

	if tx := boundTransaction(ctx); tx != nil {
		if tx.pool != p || tx.db != c.dbName {
			return nil, backends.ErrTransactionsUnsupported
		}
		iter, err := tx.query(ctx, q, args, params.OnlyRecordIDs)
		if err != nil {
			return nil, err
		}
		return &backends.QueryResult{
			Iter:              bounds.Wrap(ctx, iter, params.OrderByIndex),
			Ordered:           bounds != nil && params.OrderByIndex,
			CollectionScanned: params.MeasureCollectionScan,
		}, nil
	}

	if params.PlanStats != nil {
		conn, err := p.Acquire(ctx)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
		// Use a single session and unnamed statements for planning and execution.
		// A cached generic plan could otherwise differ from EXPLAIN's custom plan.
		args = append([]any{pgx.QueryExecModeDescribeExec}, args...)
		var plan []byte
		if err := conn.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+q, args...).Scan(&plan); err == nil {
			params.PlanStats.IndexesUsed = queryPlanIndexes(plan, meta.Indexes, meta.TableName, params)
			consumed := backends.ProfileKeyFilter(filter).Len() == 0
			if lookup := params.PlanStats.LookupFilter; params.PlanStats.KeyPerCandidate && lookup != nil && filter.Len() > 0 {
				// A hash lookup must have consumed every indexed field, even when
				// additional handler-only predicates remain in the filter.
				consumed = true
				for _, field := range lookup.Keys() {
					if filter.Has(field) || len(backends.HashedEqualityValues(filter, field)) > 0 {
						consumed = false
						break
					}
				}
			}
			params.PlanStats.KeyPerCandidate = params.PlanStats.KeyPerCandidate && (consumed || bounds == nil && params.SingleIDEquality())
		}
		rows, err := conn.Query(ctx, q, args...)
		if err != nil {
			conn.Release()
			return nil, lazyerrors.Error(err)
		}
		source := newQueryIterator(ctx, rows, params.OnlyRecordIDs)
		iter := iterator.WithClose(source, func() {
			source.Close()
			conn.Release()
		})
		return &backends.QueryResult{
			Iter:              bounds.Wrap(ctx, common.FilterHashPrefix(ctx, iter, params.PlanStats), params.OrderByIndex),
			Ordered:           bounds != nil && params.OrderByIndex,
			CollectionScanned: params.MeasureCollectionScan,
		}, nil
	}

	rows, err := p.Query(ctx, q, args...)
	if err != nil {
		if params.MatchCollectionUUID != "" && changeLookupNamespaceGone(err) {
			return &backends.QueryResult{Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs)}, nil
		}
		return nil, lazyerrors.Error(err)
	}

	iter := newQueryIterator(ctx, rows, params.OnlyRecordIDs)
	if params.MatchCollectionUUID != "" {
		source := iter
		iter = iterator.WithClose(iterator.ForFunc(func() (struct{}, *types.Document, error) {
			key, document, err := source.Next()
			if changeLookupNamespaceGone(err) {
				err = iterator.ErrIteratorDone
			}
			return key, document, err
		}), source.Close)
	}

	return &backends.QueryResult{
		Iter:              bounds.Wrap(ctx, iter, params.OrderByIndex),
		Ordered:           bounds != nil && params.OrderByIndex,
		CollectionScanned: params.MeasureCollectionScan,
	}, nil
}

func changeLookupNamespaceGone(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == pgerrcode.UndefinedTable || pgErr.Code == pgerrcode.InvalidSchemaName)
}

// prepareReadWhere keeps the JSONB filter and adds the index predicate for
// string IDs on YugabyteDB. Other values still use native JSONB comparisons.
func (c *collection) prepareReadWhere(p *metadata.Placeholder, filter *types.Document) (string, []any, error) {
	where, args, err := prepareWhereClause(p, filter)
	if err != nil || !c.r.YugabyteDB() {
		return where, args, err
	}
	return yugabyteIDFilter(p, filter, where, args)
}

func yugabyteIDFilter(p *metadata.Placeholder, filter *types.Document, where string, args []any) (string, []any, error) {
	id, _ := filter.Get("_id")
	if equal, ok := id.(*types.Document); ok {
		id, _ = equal.Get("$eq")
	}
	value, ok := id.(string)
	if !ok {
		return where, args, nil
	}
	encoded, err := sjson.MarshalJSONBValue(value)
	if err != nil {
		return "", nil, err
	}
	condition := metadata.YugabyteIndexExpression(metadata.IDColumn) + " = " + p.Next()
	if where == "" {
		where = " WHERE " + condition
	} else {
		where += " AND " + condition
	}
	return where, append(args, string(encoded)), nil
}

// InsertAll implements backends.Collection interface.
func (c *collection) InsertAll(ctx context.Context, params *backends.InsertAllParams) (*backends.InsertAllResult, error) {
	if params.ProfileUUID == "" {
		if _, err := c.r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
			DBName: c.dbName,
			Name:   c.name,
		}); err != nil {
			if boundTransaction(ctx) != nil {
				err = transactionConflict(err)
			}
			return nil, lazyerrors.Error(err)
		}
	}

	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		if boundTransaction(ctx) != nil {
			return nil, backends.ErrTransactionsUnsupported
		}
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	validateIndexes := c.r.NativePostgreSQL()

	txOptions := pgx.TxOptions{}
	if validateIndexes {
		txOptions.IsoLevel = pgx.ReadCommitted
	}
	err = c.withTransaction(ctx, p, txOptions, func(tx pgx.Tx) error {
		// Acquire the writer lock before ordinary index maintenance to avoid
		// lock upgrades. READ COMMITTED sees the preceding writer's new tail.
		if validateIndexes && c.name == backends.ProfileCollectionName && meta.Capped() {
			table := pgx.Identifier{c.dbName, meta.TableName}.Sanitize()
			if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
			var tail int64
			if err := tx.QueryRow(ctx, "SELECT COALESCE(MAX("+metadata.RecordIDColumn+"),0) FROM "+table).Scan(&tail); err != nil {
				return err
			}
			if err := backends.OrderProfileRecords(params.Docs, tail); err != nil {
				return err
			}
		}
		if params.ProfileUUID != "" {
			var placeholder metadata.Placeholder
			var matches bool
			q := "SELECT " + metadata.MatchCollectionUUIDPredicate(c.dbName, &placeholder)
			if err := tx.QueryRow(ctx, q, c.name, meta.TableName, params.ProfileUUID).Scan(&matches); err != nil {
				return err
			}
			if !matches {
				return fmt.Errorf("profile collection changed")
			}
		}
		var work *metadata.WriteIndexes
		if validateIndexes {
			var err error
			work, err = metadata.PrepareWriteIndexKeys(ctx, tx, c.dbName, meta, params.Docs)
			if err != nil {
				return err
			}
			if params.Recheck != nil {
				if err := params.Recheck(ctx, work.Validation, params.Docs); err != nil {
					return err
				}
			}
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
				exists, err := metadata.LockSearchIndexOwner(ctx, tx, c.dbName, owner)
				if err != nil {
					return err
				}
				if !exists {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "Search index collection no longer exists")
				}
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

			var q string
			var args []any

			q, args, err = prepareInsertStatement(ctx, c.dbName, meta.TableName, meta.Capped(), batch)
			if err != nil {
				return lazyerrors.Error(err)
			}

			if _, err = tx.Exec(ctx, q, args...); err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && (pgErr.Code == pgerrcode.UniqueViolation || pgErr.Code == pgerrcode.ExclusionViolation) {
					return backends.NewError(backends.ErrorCodeInsertDuplicateID, err)
				}

				return lazyerrors.Error(metadata.MapHashedIndexError(err))
			}
		}

		for _, doc := range params.Docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := work.Record(ctx, tx, c.dbName, doc); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return new(backends.InsertAllResult), nil
}

const searchRevisionPredicate = " AND COALESCE(" + metadata.DefaultColumn + "->>'revision', " + metadata.DefaultColumn + "->>'id') = "

// UpdateAll implements backends.Collection interface.
func (c *collection) UpdateAll(ctx context.Context, params *backends.UpdateAllParams) (*backends.UpdateAllResult, error) {
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var res backends.UpdateAllResult
	if p == nil {
		return &res, nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		return &res, nil
	}

	q := fmt.Sprintf(
		`UPDATE %s SET %s = $1 WHERE %s = $2`,
		pgx.Identifier{c.dbName, meta.TableName}.Sanitize(),
		metadata.DefaultColumn,
		metadata.IDColumn,
	)

	guard := c.name == backends.SearchIndexCatalogName && params.SearchIndexRevision != ""
	if guard {
		q += searchRevisionPredicate + "$3"
	}
	yugabyte := c.r.YugabyteDB()
	validateIndexes := c.r.NativePostgreSQL()
	txOptions := pgx.TxOptions{}
	if validateIndexes {
		txOptions.IsoLevel = pgx.ReadCommitted
	}
	err = c.withTransaction(ctx, p, txOptions, func(tx pgx.Tx) error {
		var work *metadata.WriteIndexes
		if validateIndexes {
			var err error
			work, err = metadata.PrepareWriteIndexKeys(ctx, tx, c.dbName, meta, params.Docs)
			if err != nil {
				return err
			}
			if params.Recheck != nil {
				if err := params.Recheck(ctx, work.Validation, params.Docs); err != nil {
					return err
				}
			}
		}
		if params.Replacement {
			if _, err := tx.Exec(ctx, "SELECT set_config('ferretdb.change_replacement', 'on', true)"); err != nil {
				return lazyerrors.Error(err)
			}
		}

		for i, doc := range params.Docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			var b []byte
			if b, err = sjson.MarshalJSONB(doc); err != nil {
				return lazyerrors.Error(err)
			}

			id := params.LookupID(i)
			must.NotBeZero(id)

			arg := must.NotFail(sjson.MarshalJSONBValue(id))

			if err := work.BeforeUpdate(ctx, tx, c.dbName, arg); err != nil {
				return err
			}
			var tag pgconn.CommandTag
			args := []any{b, arg}
			if guard {
				args = append(args, params.SearchIndexRevision)
			}
			if tag, err = tx.Exec(ctx, q, args...); err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && (pgErr.Code == pgerrcode.UniqueViolation || pgErr.Code == pgerrcode.ExclusionViolation) {
					return backends.NewError(backends.ErrorCodeInsertDuplicateID, err)
				}
				return lazyerrors.Error(metadata.MapHashedIndexError(err))
			}

			if tag.RowsAffected() != 0 {
				if err := work.Record(ctx, tx, c.dbName, doc); err != nil {
					return err
				}
			}
			res.Updated += int32(tag.RowsAffected())
		}

		if params.Replacement && boundTransaction(ctx) != nil {
			if _, err := tx.Exec(ctx, "SELECT set_config('ferretdb.change_replacement', 'off', true)"); err != nil {
				return lazyerrors.Error(err)
			}
		}

		if !params.UpdatePaths.Empty() && res.Updated != 0 && !params.Replacement && !yugabyte {
			return meta.MarkJournalUpdate(ctx, tx, c.dbName, params.UpdatePaths, res.Updated)
		}
		return nil
	})
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &res, nil
}

// DeleteAll implements backends.Collection interface.
func (c *collection) DeleteAll(ctx context.Context, params *backends.DeleteAllParams) (*backends.DeleteAllResult, error) {
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
		return &backends.DeleteAllResult{Deleted: 0}, nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		return &backends.DeleteAllResult{Deleted: 0}, nil
	}

	if c.r.NativePostgreSQL() && params.TTLIndex != nil && params.TTLMatch != nil {
		return deleteExpiredDocuments(ctx, p, c.dbName, meta, params)
	}

	// TODO https://github.com/FerretDB/FerretDB/issues/3888

	var column string
	var placeholders []string
	var args []any

	var placeholder metadata.Placeholder
	if params.RecordIDs == nil {
		placeholders = make([]string, len(params.IDs))
		args = make([]any, len(params.IDs))

		for i, id := range params.IDs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			placeholders[i] = placeholder.Next()
			args[i] = string(must.NotFail(sjson.MarshalJSONBValue(id)))
		}

		column = metadata.IDColumn
	} else {
		placeholders = make([]string, len(params.RecordIDs))
		args = make([]any, len(params.RecordIDs))

		for i, id := range params.RecordIDs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			placeholders[i] = placeholder.Next()
			args[i] = id
		}

		column = metadata.RecordIDColumn
	}

	table := pgx.Identifier{c.dbName, meta.TableName}.Sanitize()
	where := fmt.Sprintf("%s IN (%s)", column, strings.Join(placeholders, ", "))
	if c.name == backends.SearchIndexCatalogName && params.SearchIndexRevision != "" {
		where += searchRevisionPredicate + placeholder.Next()
		args = append(args, params.SearchIndexRevision)
	}
	if params.ProfileUUID != "" {
		where += " AND " + metadata.MatchCollectionUUIDPredicate(c.dbName, &placeholder)
		args = append(args, c.name, meta.TableName, params.ProfileUUID)
	}
	q := fmt.Sprintf("DELETE FROM %s WHERE %s", table, where)

	exec := p.Exec
	if tx := boundTransaction(ctx); tx != nil {
		if tx.pool != p || tx.db != c.dbName {
			return nil, backends.ErrTransactionsUnsupported
		}
		tx.mu.Lock()
		defer tx.mu.Unlock()
		exec = tx.tx.Exec
	}
	res, err := exec(ctx, q, args...)
	if err != nil {
		if boundTransaction(ctx) != nil {
			err = transactionConflict(err)
		}
		return nil, lazyerrors.Error(err)
	}

	return &backends.DeleteAllResult{
		Deleted: int32(res.RowsAffected()),
	}, nil
}

// Explain implements backends.Collection interface.
func (c *collection) Explain(ctx context.Context, params *backends.ExplainParams) (*backends.ExplainResult, error) {
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	if p == nil {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	meta, err := c.readCatalog(ctx, p)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	res := new(backends.ExplainResult)

	opts := &selectParams{
		Schema:  c.dbName,
		Table:   meta.TableName,
		Indexes: meta.Indexes,
		Capped:  meta.Capped(),
	}

	var placeholder metadata.Placeholder

	where, args, filter, _, err := c.prepareIndexedRead(&placeholder, meta, params.Filter, params.IndexHint,
		params.Min, params.Max, false, params.Limit == 0)
	if err != nil {
		return nil, err
	}

	// The same membership narrowing as Query.
	if mk, mkArgs := multikeyWhere(&placeholder, meta, filter); mk != "" {
		if where == "" {
			where = ` WHERE ` + mk
		} else {
			where += ` AND ` + mk
		}

		args = append(args, mkArgs...)
	}

	res.FilterPushdown = where != ""
	selectSQL, args, err := c.indexedSelect(opts, &placeholder, params.Filter, args, params.Limit == 0)
	if err != nil {
		return nil, err
	}
	q := `EXPLAIN (VERBOSE true, FORMAT JSON) ` + selectSQL + where

	sort, sortArgs := prepareOrderByClause(params.Sort, meta.Capped())
	res.SortPushdown = sort != ""

	q += sort
	args = append(args, sortArgs...)

	if params.Limit != 0 {
		q += fmt.Sprintf(` LIMIT %s`, placeholder.Next())
		args = append(args, params.Limit)
		res.LimitPushdown = true
	}

	var b []byte
	if err = p.QueryRow(ctx, q, args...).Scan(&b); err != nil {
		return nil, lazyerrors.Error(err)
	}

	queryPlan, err := unmarshalExplain(b)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	res.QueryPlanner = queryPlan

	return res, nil
}

// Stats implements backends.Collection interface.
func (c *collection) Stats(ctx context.Context, params *backends.CollectionStatsParams) (*backends.CollectionStatsResult, error) {
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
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

	stats, err := collectionsStats(ctx, p, c.dbName, []*metadata.Collection{coll}, params.Refresh)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	indexMap := map[string]string{}
	for _, index := range coll.Indexes {
		indexMap[index.PgIndex] = index.Name
	}

	q := `
		SELECT
			indexname,
			pg_relation_size(quote_ident(schemaname)|| '.' || quote_ident(indexname), 'main')
		FROM pg_indexes
		WHERE schemaname = $1 AND tablename IN ($2)
		`

	rows, err := p.Query(ctx, q, c.dbName, coll.TableName)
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
		SizeFreeStorage: stats.sizeFreeStorage,
		IndexSizes:      indexSizes,
	}, nil
}

// CountAll implements backends.Collection interface.
func (c *collection) CountAll(ctx context.Context, params *backends.CountAllParams) (*backends.CountAllResult, error) {
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
		return new(backends.CountAllResult), nil
	}

	coll, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if coll == nil {
		return new(backends.CountAllResult), nil
	}

	var res backends.CountAllResult
	q := `SELECT COUNT(*) FROM ` + pgx.Identifier{c.dbName, coll.TableName}.Sanitize()
	queryRow := p.QueryRow
	if tx := boundTransaction(ctx); tx != nil {
		if tx.pool != p || tx.db != c.dbName {
			return nil, backends.ErrTransactionsUnsupported
		}
		tx.mu.Lock()
		defer tx.mu.Unlock()
		queryRow = tx.tx.QueryRow
	}
	if err = queryRow(ctx, q).Scan(&res.Count); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &res, nil
}

// Compact implements backends.Collection interface.
func (c *collection) Compact(ctx context.Context, params *backends.CompactParams) (*backends.CompactResult, error) {
	db, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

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

	q := "VACUUM ANALYZE "
	if params != nil && params.Full {
		q = "VACUUM FULL ANALYZE "
	}
	q += pgx.Identifier{c.dbName, coll.TableName}.Sanitize()

	if _, err = db.Exec(ctx, q); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return new(backends.CompactResult), nil
}

// SupportsCollatedSparseIndexes enables locale-aware sparse uniqueness.
func (c *collection) SupportsCollatedSparseIndexes() bool { return c.r.NativePostgreSQL() }

// SupportsSparseIndexes reports support for sparse indexes on native PostgreSQL.
func (c *collection) SupportsSparseIndexes() bool { return c.r.NativePostgreSQL() }

// SupportsHashedIndexes reports whether PostgreSQL can maintain an expression index.
func (c *collection) SupportsHashedIndexes() bool { return !c.r.YugabyteDB() }

// SupportsPlanarIndexes reports that 2d index metadata is persisted.
func (c *collection) SupportsPlanarIndexes() bool { return true }

// SetIndexExpiration persists a change to an ordinary index's TTL.
func (c *collection) SetIndexExpiration(ctx context.Context, expiration backends.IndexExpiration) (*int32, error) {
	old, err := c.ModifyIndex(ctx, backends.IndexModification{IndexExpiration: expiration, SetExpiration: true})
	if err != nil {
		return nil, err
	}
	return old.Expiration, nil
}

// ModifyUniqueIndex uses the same locking and change journal as other edits.
func (c *collection) ModifyUniqueIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	if !c.r.NativePostgreSQL() {
		return nil, backends.ErrUniqueConversionUnsupported
	}
	return c.ModifyIndex(ctx, change)
}

// ModifyIndex applies all requested options in one catalog transaction.
func (c *collection) ModifyIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	return c.r.ModifyIndex(ctx, c.dbName, c.name, change)
}

// ListIndexes implements backends.Collection interface.
func (c *collection) ListIndexes(ctx context.Context, params *backends.ListIndexesParams) (*backends.ListIndexesResult, error) {
	db, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if db == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	var reader pgx.Tx
	if tx := boundTransaction(ctx); tx != nil {
		if tx.pool != db || tx.db != c.dbName {
			return nil, backends.ErrTransactionsUnsupported
		}
		tx.mu.Lock()
		defer tx.mu.Unlock()
		reader = tx.tx
	}
	coll, err := c.r.ReadIndexCatalog(ctx, c.dbName, c.name, reader)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if coll == nil {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.dbName, c.name),
		)
	}

	indexes := coll.Indexes.BackendIndexes()
	if params != nil && params.GeoHistory && c.r.NativePostgreSQL() {
		if reader != nil {
			err = coll.LoadGeoHistory(ctx, reader, c.dbName, indexes)
		} else {
			err = coll.LoadGeoHistory(ctx, db, c.dbName, indexes)
		}
		if err != nil {
			return nil, err
		}
	}
	if params != nil && params.CatalogOrder {
		order := make(map[string]int64, len(indexes))
		for i, index := range coll.Indexes {
			order[index.Name] = int64(i + 1)
		}
		for i := range indexes {
			indexes[i].CatalogOrder = order[indexes[i].Name]
		}
	}
	return &backends.ListIndexesResult{Validation: coll.Validation, TextIndexMetadata: true, Indexes: indexes}, nil
}

// CreateIndexes implements backends.Collection interface.
func (c *collection) CreateIndexes(ctx context.Context, params *backends.CreateIndexesParams) (*backends.CreateIndexesResult, error) { //nolint:lll // for readability
	indexes := make([]metadata.IndexInfo, len(params.Indexes))
	for i, index := range params.Indexes {
		indexes[i] = metadata.IndexInfo{
			Name:                    index.Name,
			TextOptions:             index.TextOptions,
			Hidden:                  index.Hidden,
			Collation:               index.Collation,
			PartialFilterExpression: index.PartialFilterExpression,
			Sphere2DIndexVersion:    index.Sphere2DIndexVersion,
			SphereLevels:            index.SphereLevels,
			Plane2DOptions:          index.Plane2DOptions,
			Key:                     make([]metadata.IndexKeyPair, len(index.Key)),
			Unique:                  index.Unique,
			Sparse:                  index.Sparse,
		}

		if c.r.NativePostgreSQL() {
			indexes[i].ExpireAfterSeconds = index.ExpireAfterSeconds
		}

		for j, key := range index.Key {
			indexes[i].Key[j] = metadata.IndexKeyPair{
				Field:      key.Field,
				Descending: key.Descending,
				Sphere2D:   key.Sphere2D,
				Plane2D:    key.Plane2D,
				Hashed:     key.Hashed,
				Text:       key.Text,
			}
		}
	}

	err := c.r.IndexesCreate(ctx, c.dbName, c.name, indexes)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.UniqueViolation {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert,
				"E11000 duplicate key error while building index")
		}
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

// readCatalog observes visibility changes using the caller's snapshot.
func (c *collection) readCatalog(ctx context.Context, db *pgxpool.Pool) (*metadata.Collection, error) {
	var reader pgx.Tx
	if tx := boundTransaction(ctx); tx != nil {
		if tx.pool != db || tx.db != c.dbName {
			return nil, backends.ErrTransactionsUnsupported
		}
		tx.mu.Lock()
		defer tx.mu.Unlock()
		reader = tx.tx
	}
	return c.r.ReadIndexCatalog(ctx, c.dbName, c.name, reader)
}
