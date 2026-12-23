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
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"

	"sync"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/sijms/go-ora/v2/network"
)

type collection struct {
	usage          *indexUsage
	db             *sql.DB
	dialect        Dialect
	database, name string
}

const documentsByDatabase = " FROM ferret_documents d JOIN ferret_collections c ON d.collection_id = c.collection_id WHERE c.database_name = "

func (c *collection) Query(ctx context.Context, params *backends.QueryParams) (*backends.QueryResult, error) {
	tracking := backends.IndexAccessTracking(ctx)
	generation := c.usageGeneration()
	var planInfo readPlan
	index, bounds, err := c.readIndex(ctx, &planInfo, params.IndexHint, params.Filter, params.SparseFilter, params.Min, params.Max, params.OrderByIndex || params.IndexKeyFilter != nil)
	union := planInfo.union
	if err != nil {
		return nil, queryError(ctx, err)
	}
	bounds.SetKeyFilter(params.IndexKeyFilter)
	p := c.dialect.bind
	query := "SELECT d.record_id"
	onlyIDs := params.OnlyRecordIDs && bounds == nil
	if !onlyIDs {
		query += ", d.document"
	}
	var args []any
	if params.MeasureCollectionScan {
		catalog := catalog{db: c.db, dialect: c.dialect}
		id, err := catalog.collectionID(ctx, c.database, c.name)
		if errors.Is(err, sql.ErrNoRows) {
			return &backends.QueryResult{Iter: iterator.Values(iterator.ForSlice([]*types.Document(nil)))}, nil
		}
		if err != nil {
			return nil, queryError(ctx, err)
		}
		query += " FROM ferret_documents d WHERE d.collection_id = " + p(1)
		args = []any{id}
	} else {
		query += documentsByDatabase + p(1) + " AND c.collection_name = " + p(2)
		args = []any{[]byte(c.database), []byte(c.name)}
	}
	var ordinaryRange, byID, hashLookup, unionLookup bool
	_, hashed := hashedEqualityIndex(nil, index)
	if storedMembership(index) && params.IndexHint != nil {
		query, args = c.membershipCandidates(query, args, index)
	} else if ids := exactDocumentIDs(params.Filter); len(ids) != 0 {
		byID = true
		markers := make([]string, 0, len(ids))
		for _, id := range ids {
			key, err := documentKey(id)
			if err != nil {
				return nil, err
			}
			markers = append(markers, p(len(args)+1))
			args = append(args, key)
		}
		query += " AND d.document_key IN (" + strings.Join(markers, ", ") + ")"
	} else if hashed {
		before := len(args)
		query, args = c.hashLookupCandidates(query, args, index, params.Filter)
		hashLookup = len(args) > before
	} else {
		if len(union) > 0 {
			before := len(args)
			query, args = c.hashUnionSQL(query, args, union)
			unionLookup = len(args) > before
		}
		if storedMembership(index) {
			query, args = c.autoMembershipCandidates(query, args, index)
		}
		query, args, ordinaryRange = c.hintedOrdinaryRange(query, args, index, bounds)
		if !unionLookup {
			query, args, err = c.filterCandidates(query, args, params.Filter, &planInfo)
			if err != nil {
				return nil, err
			}
		}
	}
	beforeRange := len(args)
	query, args = c.hintedHashRange(query, args, index, bounds)
	hashRange := len(args) > beforeRange
	if params.StartRecordID != 0 {
		query += " AND d.record_id >= " + p(len(args)+1)
		args = append(args, params.StartRecordID)
	}
	query += " ORDER BY d.record_id"
	if naturalDirection(params.Sort) == -1 {
		query += " DESC"
	}
	// The handler rechecks the filter. With a filter we must leave limiting to
	// the handler because an early limit could hide valid matches.
	if params.Limit > 0 && params.Filter.Len() == 0 && bounds == nil {
		query += c.dialect.limitRows(p(len(args) + 1))
		args = append(args, params.Limit)
	}
	if tracking {
		switch {
		case unionLookup:
			for _, branch := range union {
				planInfo.add(branch.index.Name)
			}
		case byID:
			planInfo.add(backends.DefaultIndexName)
		case params.IndexHint != nil || storedMembership(index) || ordinaryRange || hashLookup || hashRange:
			planInfo.add(index.Name)
		}
		generation = c.prepareUsage(ctx, &planInfo, generation)
	}
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, queryError(ctx, err)
	}
	if tracking {
		c.recordUsage(generation, planInfo)
	}
	// Shared hash entries store the hashed component. Restrict its bucket
	// to the requested compound prefix before counting candidates, retaining
	// collisions for the handler's final equality check.
	var prefix *types.Document
	var countHashKeys bool
	if hashLookup && !onlyIDs && (len(index.Key) > 1 || params.PlanStats != nil) {
		// A named hash lookup bypasses ordinary SQL filter pushdown.
		lookup := params.ProfileLookup(index, func(*types.Document) bool { return true })
		prefix, countHashKeys = lookup.HashBucketPrefix(index)
		if !countHashKeys && params.Min.Len() == 0 && params.Max.Len() == 0 && params.StartRecordID == 0 {
			prefix, countHashKeys = hashCandidatePrefix(index, params.Filter)
		}
	}
	if params.PlanStats != nil {
		*params.PlanStats = backends.QueryPlanStats{}
		// Describe the logical document access path. SQL catalogs and
		// internal equality tables are not user-visible MongoDB indexes.
		switch {
		case unionLookup:
			describeHashUnion(params.PlanStats, union)
		case byID:
			params.PlanStats.KeyPerCandidate = params.SingleIDEquality() && bounds == nil && index.PartialFilterExpression == nil
			params.PlanStats.IndexesUsed = []string{backends.DefaultIndexName}
			params.PlanStats.AddIndex(backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "_id"}}})
		case storedMembership(index) || ordinaryRange || hashLookup || hashRange || index.Collation != nil && bounds != nil:
			params.PlanStats.KeyPerCandidate = countHashKeys
			params.PlanStats.IndexesUsed = []string{index.Name}
			params.PlanStats.AddIndex(index)
			if storedMembership(index) {
				params.ProfileLookup(index, func(extra *types.Document) bool {
					if params.IndexHint != nil {
						return true
					}
					// Automatic membership scans still run filterCandidates. Starting
					// with no bindings gives every condition room to be pushed down.
					sql, _, err := c.filterCandidates("", nil, extra, nil)
					return err == nil && sql == ""
				})
			}
		case params.Filter.Len() == 0 && bounds == nil:
			params.PlanStats.Summary = "COLLSCAN"
		}
	}
	source := &documentRows{ctx: ctx, rows: rows, onlyIDs: onlyIDs}
	// Collated partial membership is checked on expanded scans by indexcollation.Bounds.
	if !storedMembership(index) && index.Collation == nil {
		source.predicate = index.PartialFilterExpression
	}
	if prefix != nil {
		source.predicate = prefix
	}
	return &backends.QueryResult{
		Iter:              bounds.Wrap(ctx, source, params.OrderByIndex),
		CollectionScanned: params.MeasureCollectionScan,
	}, nil
}

func naturalDirection(sort *types.Document) int64 {
	if sort.Len() == 0 {
		return 0
	}
	value, _ := sort.Get("$natural")
	direction, _ := value.(int64)
	return direction
}

// Drivers can return a server cancellation error instead of the context error.
// Preserve the latter so the handler can report maxTimeMS expiration.
func queryError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var oracleErr *network.OracleError
	if errors.As(err, &oracleErr) && oracleErr.ErrCode == 1013 {
		return context.Canceled
	}
	return err
}

type documentRows struct {
	ctx       context.Context
	mu        sync.Mutex
	rows      *sql.Rows
	onlyIDs   bool
	predicate *types.Document
}

func (it *documentRows) Next() (struct{}, *types.Document, error) {
	it.mu.Lock()
	defer it.mu.Unlock()

	for {
		key, doc, err := it.next()
		if err != nil || it.predicate == nil {
			return key, doc, err
		}
		matched, err := common.FilterDocument(doc, it.predicate)
		if err != nil {
			it.close()
			return key, nil, err
		}
		if matched {
			return key, doc, nil
		}
	}
}

func (it *documentRows) next() (struct{}, *types.Document, error) {
	var key struct{}
	if it.rows == nil {
		return key, nil, iterator.ErrIteratorDone
	}
	if !it.rows.Next() {
		err := queryError(it.ctx, it.rows.Err())
		it.close()
		if err == nil {
			err = iterator.ErrIteratorDone
		}
		return key, nil, err
	}

	var recordID int64
	var data []byte
	destinations := []any{&recordID}
	if !it.onlyIDs {
		destinations = append(destinations, &data)
	}
	if err := it.rows.Scan(destinations...); err != nil {
		it.close()
		return key, nil, queryError(it.ctx, err)
	}

	var doc *types.Document
	var err error
	if it.onlyIDs {
		doc, err = types.NewDocument()
	} else {
		doc, err = sjson.Unmarshal(data)
	}
	if err != nil {
		it.close()
		return key, nil, err
	}
	doc.SetRecordID(recordID)
	return key, doc, nil
}

func (it *documentRows) Close() {
	it.mu.Lock()
	defer it.mu.Unlock()
	it.close()
}

func (it *documentRows) close() {
	if it.rows != nil {
		it.rows.Close()
		it.rows = nil
	}
}

// exactDocumentIDs recognizes equality and small membership predicates on
// ID types with a stable SQL key. Arrays cannot be stored as document IDs.
func exactDocumentIDs(filter *types.Document) []any {
	if filter.Len() == 0 {
		return nil
	}
	id, err := filter.Get("_id")
	if err != nil {
		return nil
	}
	terms := equalityTerms(id)
	for _, term := range terms {
		switch term.(type) {
		case string, types.ObjectID:
		default:
			return nil
		}
	}
	return terms
}

func documentKey(id any) ([]byte, error) {
	encoded, err := sjson.MarshalSingleValue(id)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(encoded)
	return sum[:], nil
}

func encodeDocument(doc *types.Document) (key, data []byte, err error) {
	id, err := doc.Get("_id")
	if err != nil {
		return nil, nil, err
	}
	key, err = documentKey(id)
	if err != nil {
		return nil, nil, err
	}
	data, err = sjson.Marshal(doc)
	return key, data, err
}

func (c *collection) InsertAll(ctx context.Context, params *backends.InsertAllParams) (*backends.InsertAllResult, error) {
	if len(params.Docs) == 0 {
		return &backends.InsertAllResult{}, nil
	}
	err := c.insert(ctx, params)
	if ctx.Err() == nil && backends.ErrorCodeIs(err, backends.ErrorCodeCollectionAlreadyExists) {
		// A concurrent first insert created the collection. Retry in a fresh
		// transaction, since a duplicate may have invalidated the first one.
		err = c.insert(ctx, params)
	}
	if err != nil {
		return nil, err
	}
	return &backends.InsertAllResult{}, nil
}

func (c *collection) recheckValidation(ctx context.Context, tx *sql.Tx, id int64, check backends.ValidationRecheck, docs []*types.Document) error {
	if check == nil {
		return nil
	}
	catalog := catalog{db: tx, dialect: c.dialect}
	options, err := catalog.optionsByCollectionID(ctx, id)
	if err != nil {
		return err
	}
	return check(ctx, options.Validation, docs)
}

func (c *collection) insert(ctx context.Context, params *backends.InsertAllParams) error {
	docs := params.Docs
	return c.writeDocumentsWithUUID(ctx, true, params.ProfileUUID, func(tx *sql.Tx, id int64) error {
		if err := c.recheckValidation(ctx, tx, id, params.Recheck, docs); err != nil {
			return err
		}
		if c.name == backends.SearchIndexCatalogName {
			catalog := catalog{db: tx, dialect: c.dialect}
			for _, doc := range docs {
				if err := ctx.Err(); err != nil {
					return err
				}
				value, _ := doc.Get("owner")
				owner, ok := value.(string)
				if !ok || owner == "" {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Search index record requires a collection owner")
				}
				exists, err := catalog.lockSearchIndexOwner(ctx, c.database, owner)
				if err != nil {
					return err
				}
				if !exists {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "Search index collection no longer exists")
				}
			}
		}

		indexes, err := c.loadDocumentIndexes(ctx, tx, id)
		if err != nil {
			return err
		}
		p := c.dialect.bind
		query := "INSERT INTO ferret_documents (collection_id, document_key, document) VALUES (" + p(1) + ", " + p(2) + ", " + p(3) + ")"
		for _, doc := range docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			key, data, err := encodeDocument(doc)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, query, id, key, c.dialect.binaryValue(data)); err != nil {
				return duplicateDocumentError(err)
			}
			if err := c.putDocumentIndexKeys(ctx, tx, id, key, doc, indexes); err != nil {
				return duplicateDocumentError(err)
			}
		}
		return nil
	})
}

// matchesSearchRevision runs under the collection write lock, before
// removing secondary keys or replacing a search catalog document.
func (c *collection) matchesSearchRevision(ctx context.Context, tx *sql.Tx, id int64, key []byte, expected string) (bool, error) {
	if expected == "" || c.name != backends.SearchIndexCatalogName {
		return true, nil
	}
	p := c.dialect.bind
	var data []byte
	err := tx.QueryRowContext(ctx, "SELECT document FROM ferret_documents WHERE collection_id="+p(1)+" AND document_key="+p(2), id, key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	doc, err := sjson.Unmarshal(data)
	if err != nil {
		return false, err
	}
	revision, err := doc.Get("revision")
	if err != nil {
		revision, err = doc.Get("id")
	}
	return revision == expected, err
}

// DuckDB can reject the competing lock update before we read the revision.
func (c *collection) catalogWriteError(expected string, err error) error {
	if expected != "" && c.name == backends.SearchIndexCatalogName && c.dialect == DuckDB &&
		strings.Contains(err.Error(), "TransactionContext Error: Conflict on update!") {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrWriteConflict, "Search index changed concurrently, retry the operation")
	}
	return err
}

func (c *collection) UpdateAll(ctx context.Context, params *backends.UpdateAllParams) (*backends.UpdateAllResult, error) {
	result := new(backends.UpdateAllResult)
	err := c.writeDocuments(ctx, false, func(tx *sql.Tx, id int64) error {
		if err := c.recheckValidation(ctx, tx, id, params.Recheck, params.Docs); err != nil {
			return err
		}
		indexes, err := c.loadDocumentIndexes(ctx, tx, id)
		if err != nil {
			return err
		}
		p := c.dialect.bind
		query := "UPDATE ferret_documents SET document = " + p(1) + " WHERE collection_id = " + p(2) + " AND document_key = " + p(3)
		rekey := "UPDATE ferret_documents SET document = " + p(1) + ", document_key = " + p(2) + " WHERE collection_id = " + p(3) + " AND document_key = " + p(4)
		for i, doc := range params.Docs {
			if err := ctx.Err(); err != nil {
				return err
			}
			key, data, err := encodeDocument(doc)
			if err != nil {
				return err
			}
			oldKey := key
			var n int32
			if params.OriginalIDs != nil {
				oldKey, err = documentKey(params.LookupID(i))
				if err != nil {
					return err
				}
			}
			matches, err := c.matchesSearchRevision(ctx, tx, id, oldKey, params.SearchIndexRevision)
			if err != nil {
				return err
			}
			if !matches {
				continue
			}
			var previous *types.Document
			for j, index := range indexes.sparse {
				if !index.prepared {
					continue
				}
				if previous == nil {
					var raw []byte
					err = tx.QueryRowContext(ctx, "SELECT document FROM ferret_documents WHERE collection_id="+p(1)+" AND document_key="+p(2), id, oldKey).Scan(&raw)
					if err == sql.ErrNoRows {
						break
					}
					if err != nil {
						return err
					}
					previous, err = sjson.Unmarshal(raw)
					if err != nil {
						return err
					}
				}
				indexes.sparse[j].previous = previous
			}
			if params.OriginalIDs != nil {
				n, err = execCount(ctx, tx, rekey, c.dialect.binaryValue(data), key, id, oldKey)
				if err != nil {
					return duplicateDocumentError(err)
				}
			} else {
				n, err = execCount(ctx, tx, query, c.dialect.binaryValue(data), id, key)
				if err != nil {
					return err
				}
			}
			if n == 0 {
				continue
			}
			if indexes.hasKeys() {
				if err := c.removeDocumentIndexKeys(ctx, tx, id, oldKey); err != nil {
					return err
				}
			}
			if err := c.putDocumentIndexKeys(ctx, tx, id, key, doc, indexes); err != nil {
				return duplicateDocumentError(err)
			}
			result.Updated += n
		}
		return nil
	})
	if err != nil {
		return nil, c.catalogWriteError(params.SearchIndexRevision, err)
	}
	return result, nil
}

func (c *collection) DeleteAll(ctx context.Context, params *backends.DeleteAllParams) (*backends.DeleteAllResult, error) {
	result := new(backends.DeleteAllResult)
	recheck := params.TTLIndex != nil && params.TTLMatch != nil
	if recheck {
		result.DeletedIDs = make([]any, 0)
	}

	err := c.writeDocumentsWithUUID(ctx, false, params.ProfileUUID, func(tx *sql.Tx, id int64) error {
		if recheck {
			matches, err := c.matchesExpirationPolicy(ctx, tx, id, params.TTLIndex)
			if err != nil || !matches {
				return err
			}
		}

		p := c.dialect.bind
		query := "DELETE FROM ferret_documents WHERE collection_id = " + p(1)
		for _, record := range params.RecordIDs {
			if err := ctx.Err(); err != nil {
				return err
			}
			var key []byte
			err := tx.QueryRowContext(ctx,
				"SELECT document_key FROM ferret_documents WHERE collection_id = "+p(1)+" AND record_id = "+p(2),
				id, record,
			).Scan(&key)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if err := c.removeDocumentIndexKeys(ctx, tx, id, key); err != nil {
				return err
			}
			n, err := execCount(ctx, tx, query+" AND record_id = "+p(2), id, record)
			if err != nil {
				return err
			}
			result.Deleted += n
		}
		for _, documentID := range params.IDs {
			if err := ctx.Err(); err != nil {
				return err
			}
			key, err := documentKey(documentID)
			if err != nil {
				return err
			}
			matches, err := c.matchesSearchRevision(ctx, tx, id, key, params.SearchIndexRevision)
			if err != nil {
				return err
			}
			if !matches {
				continue
			}
			if recheck {
				expires, err := c.documentStillExpires(ctx, tx, id, key, params.TTLMatch)
				if err != nil {
					return err
				}
				if !expires {
					continue
				}
			}
			if err := c.removeDocumentIndexKeys(ctx, tx, id, key); err != nil {
				return err
			}
			n, err := execCount(ctx, tx, query+" AND document_key = "+p(2), id, key)
			if err != nil {
				return err
			}
			if recheck && n != 0 {
				result.DeletedIDs = append(result.DeletedIDs, documentID)
			}
			result.Deleted += n
		}
		return nil
	})
	if err != nil {
		return nil, c.catalogWriteError(params.SearchIndexRevision, err)
	}
	return result, nil
}

func (c *collection) writeDocuments(ctx context.Context, create bool, write func(*sql.Tx, int64) error) error {
	return c.writeDocumentsWithUUID(ctx, create, "", write)
}

func (c *collection) writeDocumentsWithUUID(ctx context.Context, create bool, profileUUID string, write func(*sql.Tx, int64) error) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	catalog := catalog{db: tx, dialect: c.dialect}
	id, err := catalog.lockCollection(ctx, c.database, c.name)
	created := errors.Is(err, sql.ErrNoRows)
	if created {
		if !create {
			return nil
		}
		if profileUUID != "" {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		if err = catalog.createCollection(ctx, c.database, &backends.CreateCollectionParams{Name: c.name}); err != nil {
			return err
		}
		id, err = catalog.lockCollection(ctx, c.database, c.name)
	}
	if err != nil {
		return err
	}
	if profileUUID != "" {
		options, err := catalog.optionsByCollectionID(ctx, id)
		if err != nil {
			return err
		}
		if options.UUID != profileUUID {
			if create {
				return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
			}
			return nil
		}
	}
	if err = write(tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if created {
		c.resetUsage([]string{backends.DefaultIndexName}, false)
	}
	return nil
}

func duplicateDocumentError(err error) error {
	if isUniqueViolation(err) {
		return backends.NewError(backends.ErrorCodeInsertDuplicateID, err)
	}
	return err
}

func execCount(ctx context.Context, tx *sql.Tx, query string, args ...any) (int32, error) {
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := result.RowsAffected()
	return int32(n), err
}

func (c *collection) CountAll(ctx context.Context, _ *backends.CountAllParams) (*backends.CountAllResult, error) {
	p := c.dialect.bind
	query := "SELECT " + c.dialect.countRows() + documentsByDatabase + p(1) + " AND c.collection_name = " + p(2)
	result := new(backends.CountAllResult)
	if err := c.db.QueryRowContext(ctx, query, []byte(c.database), []byte(c.name)).Scan(&result.Count); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *collection) Stats(ctx context.Context, _ *backends.CollectionStatsParams) (*backends.CollectionStatsResult, error) {
	catalog := catalog{db: c.db, dialect: c.dialect}
	id, err := catalog.collectionID(ctx, c.database, c.name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return nil, err
	}
	count, size, err := catalog.documentStats(ctx, c.database, c.name)
	if err != nil {
		return nil, err
	}
	indexes, err := c.indexSizes(ctx, id, count)
	if err != nil {
		return nil, err
	}
	var indexBytes int64
	for _, index := range indexes {
		indexBytes += index.Size
	}
	return &backends.CollectionStatsResult{
		CountDocuments: count, SizeCollection: size, SizeIndexes: indexBytes,
		SizeTotal: size + indexBytes, IndexSizes: indexes,
	}, nil
}

func (c catalog) documentStats(ctx context.Context, database, name string) (count, size int64, err error) {
	p := c.dialect.bind
	query := "SELECT " + c.dialect.countRows() + ", COALESCE(SUM(" + c.dialect.documentLength() +
		"), 0)" + documentsByDatabase + p(1)
	args := []any{[]byte(database)}
	if name != "" {
		query += " AND c.collection_name = " + p(2)
		args = append(args, []byte(name))
	}
	err = c.db.QueryRowContext(ctx, query, args...).Scan(&count, &size)
	return count, size, err
}

func (d Dialect) countRows() string {
	if d == SQLServer {
		return "COUNT_BIG(*)"
	}
	return "COUNT(*)"
}

func (d Dialect) documentLength() string {
	switch d {
	case SQLServer:
		return "DATALENGTH(d.document)"
	case Firebird, DuckDB:
		return "OCTET_LENGTH(d.document)"
	case HANA, Turso, LibSQL, TursoCloud:
		return "LENGTH(d.document)"
	}
	return "DBMS_LOB.GETLENGTH(d.document)"
}
