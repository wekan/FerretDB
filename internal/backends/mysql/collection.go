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

package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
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
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs),
		}, nil
	}

	meta, err := c.r.ReadIndexCatalog(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil, params.OnlyRecordIDs),
		}, nil
	}

	query, fallback, err := c.selectQuery(meta, params)
	if err != nil {
		return nil, err
	}
	read := p.QueryContext
	var tx *fsql.Tx
	measurePlan := params.PlanStats != nil && c.r.ExplainFormat() == "JSON"
	if query.hashedIndex.Index != "" || len(query.unionIndexes) > 0 || measurePlan {
		// Keep planning and execution on one connection. Hashed reads also
		// hold a shared catalog lock to guard their generated columns.
		tx, err = p.BeginTransaction(ctx)
		if err != nil {
			return nil, err
		}
		read = tx.QueryContext
	}
	if query.hashedIndex.Index != "" || len(query.unionIndexes) > 0 {
		current, err := metadata.LockCollectionIndexes(ctx, tx, c.dbName, meta.TableName, false)
		if err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		planned := query.unionIndexes
		if query.hashedIndex.Index != "" {
			planned = metadata.Indexes{query.hashedIndex}
		}
		available := current.Indexes
		for _, expected := range planned {
			if !slices.ContainsFunc(available, func(index metadata.IndexInfo) bool {
				return index.Index == expected.Index && !index.Hidden && slices.Equal(index.Key, expected.Key)
			}) {
				if params.IndexHint != nil {
					_ = tx.Rollback()
					return nil, backends.ErrIndexHintNotFound
				}
				query, fallback = fallback, selectStatement{}
				break
			}
		}
	}

	execute := func(query selectStatement) (*fsql.Rows, error) {
		if measurePlan {
			params.PlanStats.IndexesUsed = readPlanIndexes(ctx, read, query, meta, params)
			params.PlanStats.KeyPerCandidate = params.PlanStats.KeyPerCandidate && (query.bounds == nil || query.hashedIndex.Index != "")
		}
		return read(ctx, query.sql, query.args...)
	}
	rows, err := execute(query)
	if fallback.sql != "" && unknownColumn(err) {
		query = fallback
		rows, err = execute(query)
	}
	if err != nil {
		if tx != nil {
			_ = tx.Rollback()
		}
		return nil, lazyerrors.Error(mysqlIndexHintError(err, params.IndexHint))
	}

	iter := newQueryIterator(ctx, rows, params.OnlyRecordIDs)
	iter.tx = tx
	return &backends.QueryResult{Iter: query.bounds.Wrap(ctx, common.FilterHashPrefix(ctx, iter, params.PlanStats), params.OrderByIndex), CollectionScanned: params.MeasureCollectionScan}, nil
}

type selectStatement struct {
	sql            string
	args           []any
	filterPushdown bool
	sortPushdown   bool
	limitPushdown  bool
	hashedIndex    metadata.IndexInfo
	unionIndexes   metadata.Indexes
	hashEquality   bool
	bounds         *indexbounds.Bounds
}

// selectQuery builds the SELECT and the retry for tables with older index columns.
// Explain uses the same SQL, including index narrowing and the legacy fallback.
func (c *collection) selectQuery(meta *metadata.Collection, params *backends.QueryParams) (
	query, fallback selectStatement, err error,
) {
	q := prepareSelectClause(&selectParams{
		Schema:        c.dbName,
		Table:         meta.TableName,
		Comment:       params.Comment,
		Capped:        meta.Capped(),
		OnlyRecordIDs: params.OnlyRecordIDs,
	})

	hint, err := resolveIndexHint(meta.Indexes, params.IndexHint)
	if err != nil {
		return query, fallback, err
	}
	var bounds *indexbounds.Bounds
	var hintedHash bool
	if hint != nil {
		if !hint.Sparse {
			q += " FORCE INDEX (" + metadata.QuoteIdent(hint.Index) + ")"
		}
		hintedHash = slices.ContainsFunc(hint.Key, func(key metadata.IndexKeyPair) bool { return key.Hashed })
		bounds, err = indexcollation.Bounds(hint.BackendInfo(), params.Min, params.Max, params.OrderByIndex || params.IndexKeyFilter != nil || hint.Sparse)
		if err != nil {
			return query, fallback, err
		}
		bounds.SetKeyFilter(params.IndexKeyFilter)
		if hint.Sparse {
			bounds.SetSparse()
		}
	} else if params.Min.Len() != 0 || params.Max.Len() != 0 {
		return query, fallback, backends.ErrIndexBoundsHintRequired
	}

	filter := params.Filter
	var hashes string
	var hashArgs []any
	var hashIndex metadata.IndexInfo
	var union metadata.Indexes
	if (hint == nil || hintedHash) && params.Limit == 0 && !params.OnlyRecordIDs {
		var indexes metadata.Indexes
		if hintedHash {
			indexes = metadata.Indexes{*hint}
		} else {
			indexes = meta.HashedIndexes()
		}
		var fields []string
		hashes, hashArgs, fields, hashIndex = hashedNarrowing(filter, indexes, hintedHash)
		if hashes == "" && !hintedHash && len(indexes) > 0 && filter.Len() > 0 {
			usedHash := false
			hashes, hashArgs, fields = backends.HashUnion(filter, func(branch *types.Document) (string, []any, []string) {
				cond, args, keys, index := hashedNarrowing(branch, indexes, false)
				if cond != "" {
					usedHash = true
					union = append(union, index)
					return cond, args, keys
				}
				for _, idx := range meta.Indexes {
					field, terms := backends.OrdinaryUnionValues(idx.BackendInfo(), branch)
					if field == "" {
						field, bounds := backends.OrdinaryUnionRange(idx.BackendInfo(), branch)
						if field != "" {
							union = append(union, idx)
							sql, args := unionRangeCondition(field, bounds)
							return sql, args, []string{field}
						}
						continue
					}
					if strings.ContainsRune(field, '.') || backends.NumericUnion(terms) {
						sql, params := hashedPrefixCondition(field, terms)
						if sql == "" {
							continue
						}
						union = append(union, idx)
						col := metadata.QuoteIdent(metadata.SafeColumnName(field))
						return backends.UnionPathCondition(field, col, "("+sql+" OR "+col+" LIKE '[%')"), params, []string{field}
					}
					in := must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray(terms...))))
					projected := must.NotFail(types.NewDocument(field, in))
					if sql, params := indexedNarrowing(projected, map[string]struct{}{field: {}}); sql != "" {
						union = append(union, idx)
						return sql, params, []string{field}
					}
				}
				return "", nil, nil
			})
			if !usedHash {
				hashes, hashArgs, fields = "", nil, nil
			}
			if hashes == "" {
				union = nil
			}
		}
		filter = backends.WithoutHashedIndexFields(filter, fields)
	}

	hashEquality := hashes != ""
	where, args, err := prepareWhereClauseWith(filter, whereOptions{textJSON: c.r.TextJSON(), vector: params.VectorPrefilter})
	if err != nil {
		return query, fallback, lazyerrors.Error(err)
	}

	orderColumn := meta.RecordOrderColumn
	if meta.Capped() {
		orderColumn = metadata.RecordIDColumn
	}
	if params.Sort.Len() != 0 && orderColumn == "" {
		return query, fallback, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "$natural order is unavailable for this collection")
	}
	sort, sortArgs := prepareOrderByClause(params.Sort, orderColumn)

	build := func(narrow string, narrowArgs []any) selectStatement {
		w, a := where, slices.Clone(args)
		if narrow != "" {
			if w == "" {
				w = ` WHERE ` + narrow
			} else {
				w += ` AND ` + narrow
			}
			a = append(a, narrowArgs...)
		}

		// FORCE INDEX already limits the optimizer to a visible index.
		// Otherwise exclude hidden physical indexes on both SQL paths.
		query := q
		if hint == nil || hint.Sparse && hint.SparseColumn == "" {
			var hidden []string
			for _, index := range meta.Indexes {
				if index.Hidden && index.Index != "" {
					hidden = append(hidden, metadata.QuoteIdent(index.Index))
				}
			}
			if len(hidden) > 0 {
				query += " IGNORE INDEX (" + strings.Join(hidden, ", ") + ")"
			}
		}
		query += w + sort
		a = append(a, sortArgs...)

		limitPushdown := params.Limit != 0 && (hint == nil || !hint.Sparse && hint.PartialFilterExpression == nil)
		if limitPushdown {
			query += ` LIMIT ?`
			a = append(a, params.Limit)
		}

		return selectStatement{hashEquality: hashEquality && narrow != "", sql: query, args: a, filterPushdown: w != "", sortPushdown: sort != "", limitPushdown: limitPushdown}
	}

	if hint == nil && hashes == "" && params.Limit == 0 {
		membership := filter
		if params.SparseFilter != nil {
			membership = params.SparseFilter
		}
		for i := range meta.Indexes {
			idx := &meta.Indexes[i]
			if !idx.Sparse || idx.SparseColumn == "" || idx.Hidden || idx.Collation != nil || idx.PartialFilterExpression != nil || hint != nil && len(hint.Key) <= len(idx.Key) {
				continue
			}
			fields := make([]string, len(idx.Key))
			for j, k := range idx.Key {
				fields[j] = k.Field
			}
			if backends.SparseFilterImpliesMembership(membership, fields) {
				hint = idx
			}
		}
	}
	if hint != nil && hint.Sparse {
		predicate := ""
		if hint.SparseColumn != "" {
			q += " FORCE INDEX (" + metadata.QuoteIdent(hint.Index) + ")"
			predicate = metadata.QuoteIdent(hint.SparseColumn) + " = 1"
		}
		query = build(predicate, nil)
		query.bounds = bounds
		return query, fallback, nil
	}

	if hintedHash {
		hashColumn := metadata.QuoteIdent(hint.HashedColumn())
		if seek, seekArgs := bounds.HashedSeek(hashColumn, func() string { return "?" }); seek != "" {
			prefix, _ := bounds.HashedSeekPrefix()
			for _, field := range prefix.Keys() {
				value := must.NotFail(prefix.Get(field))
				if condition, values := hashedPrefixCondition(field, []any{value}); condition != "" {
					if hashes != "" {
						hashes += " AND "
					}
					hashes += condition
					hashArgs = append(hashArgs, values...)
				}
			}
			if hashes != "" {
				hashes += " AND "
			}
			hashes += seek
			hashArgs = append(hashArgs, seekArgs...)
		} else if seek, seekArgs := bounds.SerializedSeek(func(field string) string {
			return metadata.QuoteIdent(metadata.SafeColumnName(field))
		}); seek != "" {
			if hashes != "" {
				hashes += " AND "
			}
			hashes += seek
			hashArgs = append(hashArgs, seekArgs...)
		}
		if hashes != "" {
			query = build(hashes, hashArgs)
		} else {
			// Give the server a range over every leading key. FORCE INDEX
			// alone may still result in a table scan for an unbounded query.
			leading := metadata.QuoteIdent(metadata.SafeColumnName(hint.Key[0].Field))
			lower := "''"
			if hint.Key[0].Hashed {
				leading = hashColumn
				lower = "-9223372036854775808"
			}
			query = build("("+leading+" IS NULL OR "+leading+" >= "+lower+")", nil)
			query.filterPushdown = where != ""
		}
		query.hashedIndex = *hint
		query.bounds = bounds
		return query, fallback, nil
	}

	if hint != nil {
		column := func(field string) string {
			return metadata.QuoteIdent(metadata.SafeColumnName(field))
		}
		seek, seekArgs := bounds.SerializedSeek(column)
		if seek != "" {
			query = build(seek, seekArgs)
		} else {
			// Without a usable predicate, FORCE INDEX can still scan the
			// table. Cover missing keys and every generated VARCHAR value.
			leading := column(hint.Key[0].Field)
			query = build("("+leading+" IS NULL OR "+leading+" >= '')", nil)
			query.filterPushdown = where != ""
		}
		query.bounds = bounds
		return query, fallback, nil
	}

	// The field indexes answer equalities through their generated columns
	// (query.go, indexedNarrowing). A table created before those columns had
	// their current names has them under another (error 1054): it is queried
	// without the narrowing, as before.
	//
	// A membership test from a multikey side table (query_multikey.go) is
	// the selective condition when there is one - a user is a member of a few
	// boards of 92,000 - and the other field indexes are then left out, all but
	// _id's: given `type = 'board'` too, which every board matches, MySQL read
	// the whole table through that index and All Boards took 1.3 s.
	indexed := indexedFields(meta.Indexes)

	mk, mkArgs := multikeyWhere(c.dbName, meta, c.r.MultikeyReady, filter)
	if mk != "" {
		indexed = map[string]struct{}{"_id": {}}
	}

	narrow, narrowArgs := indexedNarrowing(filter, indexed)
	if mk != "" {
		if narrow != "" {
			narrow += " AND "
		}

		narrow += mk
		narrowArgs = append(narrowArgs, mkArgs...)
	}

	if hashes != "" {
		if narrow != "" {
			narrow += " AND "
		}
		narrow += hashes
		narrowArgs = append(narrowArgs, hashArgs...)
	}

	query = build(narrow, narrowArgs)
	query.hashedIndex = hashIndex
	query.unionIndexes = union
	if narrow != "" {
		fallback = build("", nil)
	}
	return query, fallback, nil
}

// InsertAll implements backends.Collection interface.
func (c *collection) InsertAll(ctx context.Context, params *backends.InsertAllParams) (*backends.InsertAllResult, error) {
	if params.ProfileUUID == "" {
		if _, err := c.r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
			DBName: c.dbName,
			Name:   c.name,
		}); err != nil {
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
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	large, err := metadata.LargeIDs(params.Docs)
	if err != nil {
		return nil, err
	}
	if len(large) > 0 {
		if err := metadata.EnsureLargeIDs(ctx, p, c.dbName, meta); err != nil {
			return nil, err
		}
	}
	// Use the exclusive catalog row lock for profile appends, including
	// the first insert where no record exists to lock yet.
	profile := c.name == backends.ProfileCollectionName && meta.Capped()
	err = metadata.InIndexWriteTransaction(ctx, p, c.dbName, meta.TableName, params.Docs, len(large) > 0 || profile, func(tx *fsql.Tx, current *metadata.Collection) error {
		if params.ProfileUUID != "" && (current == nil || current.UUID != params.ProfileUUID) {
			return fmt.Errorf("profile collection changed")
		}
		if profile {
			var tail int64
			q := fmt.Sprintf("SELECT COALESCE(MAX(%s),0) FROM %s.%s", metadata.RecordIDColumn, metadata.QuoteIdent(c.dbName), metadata.QuoteIdent(meta.TableName))
			if err := tx.QueryRowContext(ctx, q).Scan(&tail); err != nil {
				return err
			}
			if err := backends.OrderProfileRecords(params.Docs, tail); err != nil {
				return err
			}
		}
		if err := metadata.CheckLargeIDs(ctx, tx, c.dbName, meta.TableName, large); err != nil {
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
				exists, err := metadata.LockSearchIndexOwner(ctx, tx, c.dbName, owner)
				if err != nil {
					return err
				}
				if !exists {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "Search index collection no longer exists")
				}
			}
		}

		if params.Recheck != nil {
			if err := params.Recheck(ctx, current.Validation, params.Docs); err != nil {
				return err
			}
		}
		if err := metadata.ValidateWriteIndexKeys(current.Indexes, params.Docs); err != nil {
			return err
		}
		if err := metadata.ValidateManagedUniqueKeys(ctx, tx, c.dbName, meta.TableName, current.Indexes, params.Docs, nil); err != nil {
			return err
		}
		hashed := current.WriteHashIndexes()

		const batchSize = 100

		var batch []*types.Document
		docs := params.Docs

		for len(docs) > 0 {
			i := min(batchSize, len(docs))
			batch, docs = docs[:i], docs[i:]

			var q string
			var args []any

			q, args, err = prepareInsertStatement(ctx, c.dbName, meta.TableName, meta.Capped(), batch, hashed...)
			if err != nil {
				return lazyerrors.Error(err)
			}

			if _, err = tx.ExecContext(ctx, q, args...); err != nil {
				var mysqlErr *mysql.MySQLError
				if errors.As(err, &mysqlErr) && mysqlErr.Number == ErrDuplicateEntry {
					return backends.NewError(backends.ErrorCodeInsertDuplicateID, err)
				}

				return lazyerrors.Error(err)
			}
		}

		return current.RecordGeoHistory(ctx, tx, c.dbName, params.Docs)
	})
	if err != nil {
		return nil, err
	}

	return new(backends.InsertAllResult), nil
}

// Compare the revision in the mutation itself so concurrent servers
// cannot both publish a replacement for the same catalog generation.
const searchRevisionPredicate = " AND CAST(COALESCE(JSON_UNQUOTE(JSON_EXTRACT(" + metadata.DefaultColumn + ", '$.revision')), JSON_UNQUOTE(JSON_EXTRACT(" + metadata.DefaultColumn + ", '$.id'))) AS BINARY) = CAST(? AS BINARY)"

// UpdateAll implements backend.Collection interface.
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

	err = metadata.InIndexWriteTransaction(ctx, p, c.dbName, meta.TableName, params.Docs, false, func(tx *fsql.Tx, current *metadata.Collection) error {
		if params.Recheck != nil {
			if err := params.Recheck(ctx, current.Validation, params.Docs); err != nil {
				return err
			}
		}
		if err := metadata.ValidateWriteIndexKeys(current.Indexes, params.Docs); err != nil {
			return err
		}
		if metadata.HasManagedUniqueIndex(current.Indexes) {
			ids := make([]any, len(params.Docs))
			for i := range ids {
				ids[i] = params.LookupID(i)
			}
			if err := metadata.ValidateManagedUniqueKeys(ctx, tx, c.dbName, meta.TableName, current.Indexes, params.Docs, ids); err != nil {
				if backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert, err.Error())
				}
				return err
			}
		}
		hashed := current.WriteHashIndexes()
		assignments := []string{metadata.DefaultColumn + " = ?"}
		for _, index := range hashed {
			assignments = append(assignments, metadata.QuoteIdent(index.HashedColumn())+" = ?")
		}
		base := fmt.Sprintf("UPDATE %s.%s SET %s WHERE ",
			metadata.QuoteIdent(c.dbName), metadata.QuoteIdent(meta.TableName), strings.Join(assignments, ", "))
		q := base + idEquals()

		for i, doc := range params.Docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			var b []byte

			b, err = sjson.Marshal(doc)
			if err != nil {
				return lazyerrors.Error(err)
			}

			id := params.LookupID(i)
			must.NotBeZero(id)

			arg := must.NotFail(sjson.MarshalSingleValue(id))

			keys, err := metadata.HashIndexKeys(ctx, doc, hashed)
			if err != nil {
				return err
			}
			args := append([]any{b}, keys...)
			var stats sql.Result
			statement := q
			if param := idParameter(string(arg)); param != "?" {
				statement = base + strings.ReplaceAll(idEquals(), "?", param)
			}
			bindings := append(args, string(arg), string(arg))
			guard := c.name == backends.SearchIndexCatalogName && params.SearchIndexRevision != ""
			if guard {
				statement += searchRevisionPredicate
				bindings = append(bindings, params.SearchIndexRevision)
			}
			stats, err = tx.ExecContext(ctx, statement, bindings...)
			if unknownColumn(err) {
				// A table made before the generated column had its current name.
				statement = base + metadata.IDColumn + " = JSON_EXTRACT(?, '$')"
				bindings = append(args, string(arg))
				if guard {
					statement += searchRevisionPredicate
					bindings = append(bindings, params.SearchIndexRevision)
				}
				stats, err = tx.ExecContext(ctx, statement, bindings...)
			}

			if err != nil {
				return lazyerrors.Error(err)
			}

			var ra int64

			ra, err = stats.RowsAffected()
			if err != nil {
				return lazyerrors.Error(err)
			}

			if ra > 0 {
				if err := current.RecordGeoHistory(ctx, tx, c.dbName, params.Docs[i:i+1]); err != nil {
					return err
				}
			}
			res.Updated += int32(ra)
		}

		return nil
	})
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &res, nil
}

// DeleteAll implements backend.Collection interface.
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

	if params.TTLIndex != nil && params.TTLMatch != nil {
		return deleteExpiredDocuments(ctx, p, c.dbName, meta, params)
	}

	var column string
	var placeholders []string
	var args []any

	// Delete BY _id when that is what was asked for, and by record id otherwise -
	// the sqlite and postgresql backends both do exactly this. Here the branch was
	// inverted and crossed: on `RecordIDs == nil` (the ordinary delete-by-_id) it
	// sized the placeholders by params.IDs, filled the arguments from the nil
	// params.RecordIDs - so there were none - and pointed the WHERE at the record
	// id column; and with record ids present it produced `WHERE  IN ()`. Neither
	// could ever delete a document.
	if params.RecordIDs == nil {
		placeholders = make([]string, len(params.IDs))
		args = make([]any, len(params.IDs))

		for i, id := range params.IDs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			placeholders[i] = "?"
			// The stored value is JSON, and the comparison is against JSON_EXTRACT, so
			// the argument is the id's own sjson text parsed back the same way every
			// value comparison in this backend does it (JSON_EXTRACT(?, '$'), not
			// CAST(? AS JSON), because MariaDB has no JSON type to cast to).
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

	q := fmt.Sprintf(
		`DELETE FROM %s.%s WHERE %s IN (%s)`,
		metadata.QuoteIdent(c.dbName), metadata.QuoteIdent(meta.TableName),
		column,
		strings.Join(placeholders, ", "),
	)

	legacy := ""
	if column == metadata.IDColumn {
		legacyPlaceholders := make([]string, len(placeholders))
		for i := range placeholders {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			legacyPlaceholders[i] = "JSON_EXTRACT(?, '$')"
		}

		legacy = fmt.Sprintf(
			`DELETE FROM %s.%s WHERE %s IN (%s)`,
			metadata.QuoteIdent(c.dbName), metadata.QuoteIdent(meta.TableName),
			column, strings.Join(legacyPlaceholders, ", "),
		)
	}

	legacyArgs := args
	if column == metadata.IDColumn {
		q, args = deleteByIDs(c.dbName, meta.TableName, args)
	}

	if c.name == backends.SearchIndexCatalogName && params.SearchIndexRevision != "" {
		q += searchRevisionPredicate
		args = append(args, params.SearchIndexRevision)
		if legacy != "" {
			legacy += searchRevisionPredicate
			legacyArgs = append(legacyArgs, params.SearchIndexRevision)
		}
	}
	if params.ProfileUUID != "" {
		result := new(backends.DeleteAllResult)
		err := p.InTransaction(ctx, func(tx *fsql.Tx) error {
			current, err := metadata.LockCollectionIndexes(ctx, tx, c.dbName, meta.TableName, false)
			if err != nil || current == nil || current.UUID != params.ProfileUUID {
				return err
			}
			res, err := tx.ExecContext(ctx, q, args...)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			result.Deleted = int32(n)
			return err
		})
		if err != nil {
			return nil, err
		}
		return result, nil
	}
	res, err := p.ExecContext(ctx, q, args...)
	if legacy != "" && unknownColumn(err) {
		// A table made before the generated column had its current name.
		res, err = p.ExecContext(ctx, legacy, legacyArgs...)
	}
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

	meta, err := c.r.ReadIndexCatalog(ctx, c.dbName, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if meta == nil {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	query, fallback, err := c.selectQuery(meta, &backends.QueryParams{
		Filter:       params.Filter,
		Sort:         params.Sort,
		Limit:        params.Limit,
		IndexHint:    params.IndexHint,
		SparseFilter: params.SparseFilter,
		Min:          params.Min,
		Max:          params.Max,
	})
	if err != nil {
		return nil, err
	}

	format := c.r.ExplainFormat()
	plan, err := explainQuery(ctx, p, query, format)
	if fallback.sql != "" && unknownColumn(err) {
		query = fallback
		plan, err = explainQuery(ctx, p, query, format)
	}
	if err != nil {
		return nil, lazyerrors.Error(mysqlIndexHintError(err, params.IndexHint))
	}

	return &backends.ExplainResult{
		QueryPlanner:   plan,
		FilterPushdown: query.filterPushdown,
		SortPushdown:   query.sortPushdown,
		LimitPushdown:  query.limitPushdown,
	}, nil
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
		indexMap[index.Index] = index.Name
	}

	// Per-index sizes.
	//
	// The statement here was not valid SQL at all - a trailing comma before FROM,
	// and `t.table_name IN ?` - so collStats answered "Error 1064" on MySQL and on
	// MariaDB alike. It also read `t.index_length`, which is the TABLE's total
	// index size, and reported it as the size of every individual index.
	//
	// InnoDB does keep per-index sizes, in pages, in mysql.innodb_index_stats. That
	// table is not readable by every user, so a failure there is not fatal: the
	// index NAMES still come from information_schema.statistics (which every user
	// can read for their own tables) and the sizes are left at zero, because an
	// unknown size is better reported as unknown than as another index's size.
	//
	// information_schema.statistics has one row per index COLUMN, hence DISTINCT.
	indexSizes := make([]backends.IndexSize, 0, len(indexMap))

	sizeQ := `
		SELECT s.index_name, COALESCE(MAX(st.stat_value) * @@innodb_page_size, 0)
		FROM information_schema.statistics s
		LEFT JOIN mysql.innodb_index_stats st
			ON st.database_name = s.table_schema
			AND st.table_name = s.table_name
			AND st.index_name = s.index_name
			AND st.stat_name = 'size'
		WHERE s.table_schema = ? AND s.table_name = ?
		GROUP BY s.index_name`

	rows, err := p.QueryContext(ctx, sizeQ, c.dbName, coll.TableName)
	if err != nil {
		sizeQ = `
			SELECT DISTINCT s.index_name, 0
			FROM information_schema.statistics s
			WHERE s.table_schema = ? AND s.table_name = ?`

		if rows, err = p.QueryContext(ctx, sizeQ, c.dbName, coll.TableName); err != nil {
			return nil, lazyerrors.Error(err)
		}
	}

	defer rows.Close()

	for rows.Next() {
		var name string
		var size int64

		if err := rows.Scan(&name, &size); err != nil {
			return nil, lazyerrors.Error(err)
		}

		indexName, ok := indexMap[name]
		if !ok {
			// new indexes have been created since metadata was last fetched
			continue
		}

		indexSizes = append(indexSizes, backends.IndexSize{
			Name: indexName,
			Size: size,
		})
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
	q := fmt.Sprintf(`SELECT COUNT(*) FROM %s.%s`, metadata.QuoteIdent(c.dbName), metadata.QuoteIdent(coll.TableName))
	if err = p.QueryRowContext(ctx, q).Scan(&res.Count); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &res, nil
}

// Compact implements backends.Collection interface.
func (c *collection) Compact(ctx context.Context, params *backends.CompactParams) (*backends.CompactResult, error) {
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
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

	q := "OPTIMIZE TABLE "
	q += fmt.Sprintf("%s.%s", metadata.QuoteIdent(c.dbName), metadata.QuoteIdent(coll.TableName))

	if _, err = p.ExecContext(ctx, q); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return new(backends.CompactResult), nil
}

// SupportsHashedIndexes reports that MySQL stores hashes alongside documents.
func (c *collection) SupportsHashedIndexes() bool { return true }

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

// ModifyUniqueIndex uses the same catalog transaction as other index edits.
func (c *collection) ModifyUniqueIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	return c.ModifyIndex(ctx, change)
}

// ModifyIndex checks companion options before changing the catalog.
func (c *collection) ModifyIndex(ctx context.Context, expiration backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	if expiration.Images != nil {
		return nil, backends.ErrChangeJournalUnsupported
	}
	return c.r.ModifyIndex(ctx, c.dbName, c.name, expiration)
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

	if params != nil && params.GeoHistory {
		return &backends.ListIndexesResult{Validation: coll.Validation, TextIndexMetadata: true, Indexes: coll.Indexes.GeoPlannerIndexes()}, nil
	}
	indexes := coll.Indexes.BackendIndexes()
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

// SupportsCollatedSparseIndexes enables locale-aware sparse uniqueness.
func (c *collection) SupportsCollatedSparseIndexes() bool { return true }

// SupportsSparseIndexes reports support for ordinary sparse indexes.
func (c *collection) SupportsSparseIndexes() bool { return true }

// CreateIndexes implements backends.Collection interface.
func (c *collection) CreateIndexes(ctx context.Context, params *backends.CreateIndexesParams) (*backends.CreateIndexesResult, error) { //nolint:lll // for readability
	indexes := make([]metadata.IndexInfo, len(params.Indexes))
	for i, index := range params.Indexes {
		indexes[i] = metadata.IndexInfo{
			Name:                    index.Name,
			ExpireAfterSeconds:      index.ExpireAfterSeconds,
			Hidden:                  index.Hidden,
			Collation:               index.Collation,
			PartialFilterExpression: index.PartialFilterExpression,
			Sphere2DIndexVersion:    index.Sphere2DIndexVersion,
			SphereLevels:            index.SphereLevels,
			Plane2DOptions:          index.Plane2DOptions,
			TextOptions:             index.TextOptions,
			Key:                     make([]metadata.IndexKeyPair, len(index.Key)),
			Unique:                  index.Unique,
			Sparse: index.Sparse && !slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool {
				return key.Hashed || key.Text || key.Sphere2D || key.Plane2D
			}),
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
		var mysqlErr *mysql.MySQLError
		if errors.As(err, &mysqlErr) && mysqlErr.Number == ErrDuplicateEntry {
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

// Compare the indexed generated column with the serialized ID as text.
// The prefix narrows candidates and the full comparison selects the row.
//
// It used to be `JSON_EXTRACT(doc, '$._id') = JSON_EXTRACT(?, '$')`. MariaDB
// 12.3 answers that comparison of two equal JSON strings with FALSE, so every
// update and delete by _id matched nothing - and the handler reported the
// update as made: on MariaDB, edits were silently lost. MySQL compared them
// correctly, but could not use the _id index for that expression, so each
// update read the whole table.
//
// The generated column has the table's collation, which is case- and
// accent-insensitive by default on both, so the index finds the candidates and
// a BINARY comparison keeps only the exact _id.
func idEquals() string {
	col := metadata.QuoteIdent(metadata.SafeColumnName("_id"))

	return fmt.Sprintf(`%[1]s = ? AND CAST(%[1]s AS BINARY) = CAST(? AS BINARY)`, col)
}

// unknownColumn reports MySQL error 1054: a table created before the _id
// generated column was named by SafeColumnName has it under its old name, and
// is matched with the previous expression instead.
func unknownColumn(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1054
}

// deleteByIDs returns the DELETE of the documents with the given _ids (their
// sjson texts), matched like idEquals.
func deleteByIDs(dbName, table string, ids []any) (string, []any) {
	where, args := documentIDPredicate(ids)
	return fmt.Sprintf("DELETE FROM %s.%s WHERE %s", metadata.QuoteIdent(dbName), metadata.QuoteIdent(table), where), args
}

// Normalize escaped strings and structured IDs with the same JSON parser
// as the generated column. Compare plain text on both engines.
func idParameter(raw string) string {
	if strings.ContainsRune(raw, '\\') || strings.HasPrefix(raw, "{") {
		return "CAST(JSON_EXTRACT(?, '$') AS CHAR CHARACTER SET utf8mb4)"
	}
	return "?"
}

// documentIDPredicate matches indexed string keys and compares their exact bytes.
func documentIDPredicate(ids []any) (string, []any) {
	col := metadata.QuoteIdent(metadata.SafeColumnName("_id"))

	plain := make([]string, len(ids))
	binary := make([]string, len(ids))
	for i := range ids {
		plain[i] = idParameter(ids[i].(string))
		binary[i] = "CAST(" + plain[i] + " AS BINARY)"
	}

	where := fmt.Sprintf(
		`%[1]s IN (%[2]s) AND CAST(%[1]s AS BINARY) IN (%[3]s)`,
		col, strings.Join(plain, ", "), strings.Join(binary, ", "),
	)
	return where, append(append([]any{}, ids...), ids...)
}
