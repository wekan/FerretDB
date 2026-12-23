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
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/testbackend"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestOracleDDLVersion(t *testing.T) {
	const statement = "CREATE TABLE IF NOT EXISTS example (id NUMBER)"
	for _, version := range []string{"19.0.0.0.0", "21.0.0.0.0"} {
		got, err := oracleDDL(statement, version)
		require.NoError(t, err)
		require.Equal(t, "CREATE TABLE example (id NUMBER)", got)
	}
	for _, version := range []string{"23.0.0.0.0", "26.0.0.0.0"} {
		got, err := oracleDDL(statement, version)
		require.NoError(t, err)
		require.Equal(t, statement, got)
	}
	_, err := oracleDDL(statement, "unknown")
	require.ErrorContains(t, err, "unrecognized Oracle version")
}

func TestHANA(t *testing.T) {
	testSchema(t, HANA, "FERRETDB_HANA_SQL_URL")
}

func TestTurso(t *testing.T) {
	if !slices.Contains(sql.Drivers(), "turso") {
		t.Skip("build with ferretdb_turso")
	}
	t.Setenv("FERRETDB_TURSO_URL", filepath.Join(t.TempDir(), "turso.db"))
	testSchema(t, Turso, "FERRETDB_TURSO_URL")
}

func TestDuckDB(t *testing.T) {
	if !slices.Contains(sql.Drivers(), "duckdb") {
		t.Skip("build with ferretdb_duckdb")
	}
	t.Setenv("FERRETDB_DUCKDB_URL", filepath.Join(t.TempDir(), "duckdb.db"))
	testSchema(t, DuckDB, "FERRETDB_DUCKDB_URL")
}

func TestLibSQL(t *testing.T) {
	testSchema(t, LibSQL, "FERRETDB_LIBSQL_URL")
}

func TestTursoCloud(t *testing.T) {
	testSchema(t, TursoCloud, "FERRETDB_TURSO_CLOUD_URL")
}

func TestOracle(t *testing.T) {
	testSchema(t, Oracle, "FERRETDB_ORACLE_URL")
}

func TestFirebird(t *testing.T) {
	testSchema(t, Firebird, "FERRETDB_FIREBIRD_URL")
}

func TestSQLServer(t *testing.T) {
	testSchema(t, SQLServer, "FERRETDB_SQLSERVER_URL")
}

func testSchema(t *testing.T, dialect Dialect, environment string) {
	t.Helper()

	url := os.Getenv(environment)
	if url == "" {
		t.Skipf("set %s to a dedicated test database", environment)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	db, err := dialect.Open(ctx, url)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, dialect.Initialize(ctx, db))

	c := catalog{db: db, dialect: dialect}
	database := "ferret_test_" + uuid.NewString()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = c.dropDatabase(cleanup, database)
	}()

	if dialect == DuckDB || dialect == Turso {
		t.Run("CompoundHashBackfill", func(t *testing.T) {
			testCompoundHashBackfill(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "compound_upgrade"})
		})
	}

	t.Run("PeerIndexUsage", func(t *testing.T) {
		testPeerIndexUsage(t, ctx, db, dialect, database)
	})
	t.Run("WriteValidationSnapshot", func(t *testing.T) {
		// Another client creates the collection after preflight but before the insert.
		const name = "validated"
		var stale common.IndexChecks
		rule, err := common.ParseValidation(must.NotFail(types.NewDocument("validator", must.NotFail(types.NewDocument("active", true)))))
		require.NoError(t, err)
		require.NoError(t, c.createCollection(ctx, database, &backends.CreateCollectionParams{Name: name, Validation: rule}))
		defer func() { require.NoError(t, c.dropCollection(ctx, database, name)) }()
		coll := collection{db: db, dialect: dialect, database: database, name: name}
		doc := must.NotFail(types.NewDocument("_id", int32(1)))
		check := func(err error) {
			t.Helper()
			var ce *handlererrors.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, handlererrors.ErrDocumentValidationFailure, ce.Code())
		}
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}, Recheck: stale.RecheckValidation(nil)})
		check(err)
		valid := doc.DeepCopy()
		valid.Set("active", true)
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{valid}, Recheck: stale.RecheckValidation(nil)})
		require.NoError(t, err)
		_, err = coll.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc}, Recheck: stale.RecheckValidation(valid)})
		check(err)
	})

	t.Run("CheckedRename", func(t *testing.T) {
		const source, target = "staged_rename", "rename_target"
		for _, name := range []string{source, target} {
			require.NoError(t, c.createCollection(ctx, database, &backends.CreateCollectionParams{Name: name}))
		}
		before, err := c.collections(ctx, database, target)
		require.NoError(t, err)
		require.Len(t, before, 1)
		targetCollection := collection{db: db, dialect: dialect, database: database, name: target}
		indexes, err := targetCollection.ListIndexes(ctx, nil)
		require.NoError(t, err)
		params := &backends.RenameCollectionParams{
			OldName: source, NewName: target, DropTarget: true,
			ExpectedTarget: &backends.RenameTargetSnapshot{Collection: before[0], Indexes: indexes.Indexes},
		}

		_, err = targetCollection.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "value_1", Key: []backends.IndexKeyPair{{Field: "value"}},
		}}})
		require.NoError(t, err)
		require.ErrorIs(t, updateCatalog(ctx, db, dialect, func(tx catalog) error {
			return tx.renameCollection(ctx, database, params)
		}), backends.ErrRenameTargetChanged)
		after, err := c.collections(ctx, database, target)
		require.NoError(t, err)
		require.Equal(t, before, after)
		indexes, err = targetCollection.ListIndexes(ctx, nil)
		require.NoError(t, err)
		require.Len(t, indexes.Indexes, len(params.ExpectedTarget.Indexes)+1)
		for _, name := range []string{source, target} {
			require.NoError(t, updateCatalog(ctx, db, dialect, func(tx catalog) error {
				return tx.dropCollection(ctx, database, name)
			}))
		}
	})

	t.Run("DocumentRange", func(t *testing.T) {
		const name = "document_range"
		coll := collection{db: db, dialect: dialect, database: database, name: name}
		bound := func(n int32) *types.Document {
			return must.NotFail(types.NewDocument("v", must.NotFail(types.NewDocument("k", n))))
		}
		var docs []*types.Document
		for n := int32(1); n <= 10; n++ {
			doc := bound(n)
			doc.Set("_id", n)
			docs = append(docs, doc)
		}
		_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
		require.NoError(t, err)
		_, err = coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{Name: "v_1", Key: []backends.IndexKeyPair{{Field: "v"}}}}})
		require.NoError(t, err)
		id := must.NotFail(c.collectionID(ctx, database, name))
		index, bounds, err := coll.readIndex(ctx, nil, "v_1", nil, nil, bound(4), bound(6), true)
		require.NoError(t, err)
		q, args, ok := coll.hintedOrdinaryRange("SELECT COUNT(*) FROM ferret_documents d WHERE d.collection_id = "+dialect.bind(1), []any{id}, index, bounds)
		require.True(t, ok)
		var candidates int
		require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&candidates))
		require.Equal(t, 3, candidates, "inclusive candidate buckets include the exclusive endpoint")
		require.NoError(t, updateCatalog(ctx, db, dialect, func(tx catalog) error { return tx.dropCollection(ctx, database, name) }))
	})

	t.Run("LegacySymbolEqualityKeys", func(t *testing.T) {
		const name = "symbol_equality"
		coll := collection{db: db, dialect: dialect, database: database, name: name}
		_, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "tenant_1", Key: []backends.IndexKeyPair{{Field: "tenant"}},
		}}})
		require.NoError(t, err)
		doc := func(id string, tenant any) *types.Document {
			return must.NotFail(types.NewDocument("_id", id, "tenant", tenant))
		}
		legacy := doc("legacy", types.Symbol("shared"))
		modern := doc("modern", types.Symbol("shared"))
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{
			Docs: []*types.Document{legacy, modern, doc("nonmatch", "private")},
		})
		require.NoError(t, err)
		id, err := c.collectionID(ctx, database, name)
		require.NoError(t, err)
		key, err := documentKey("legacy")
		require.NoError(t, err)
		// Old writers recorded neither a Symbol equality key nor coverage.
		p := dialect.bind
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id = "+p(1)+" AND document_key = "+p(2), id, key)
		require.NoError(t, err)
		for _, term := range []any{"shared", types.Symbol("shared")} {
			response, err := coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("tenant", term))})
			require.NoError(t, err)
			docs, err := iterator.ConsumeValues(response.Iter)
			require.NoError(t, err)
			require.Len(t, docs, 2)
			require.Equal(t, "legacy", must.NotFail(docs[0].Get("_id")))
			require.Equal(t, "modern", must.NotFail(docs[1].Get("_id")))
		}
		// A covered out-of-range key can be excluded. Older rows without
		// ordered keys must still reach the exact BSON comparison.
		min := must.NotFail(types.NewDocument("tenant", types.Symbol("shared")))
		max := must.NotFail(types.NewDocument("tenant", "t"))
		index, bounds, err := coll.readIndex(ctx, nil, "tenant_1", nil, nil, min, max, true)
		require.NoError(t, err)
		q, args, ok := coll.hintedOrdinaryRange("SELECT COUNT(*) FROM ferret_documents d WHERE d.collection_id = "+p(1), []any{id}, index, bounds)
		require.True(t, ok)
		var candidates int
		require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&candidates))
		require.Equal(t, 2, candidates)
		// A one-sided seek uses the cross-type keys. The legacy row has
		// no coverage marker and must remain eligible alongside the modern one.
		index, bounds, err = coll.readIndex(ctx, nil, "tenant_1", nil, nil, min, nil, true)
		require.NoError(t, err)
		q, args, ok = coll.hintedOrdinaryRange("SELECT COUNT(*) FROM ferret_documents d WHERE d.collection_id = "+p(1), []any{id}, index, bounds)
		require.True(t, ok)
		require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&candidates))
		require.Equal(t, 2, candidates)
		response, err := coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("tenant", must.NotFail(types.NewDocument("$gte", "shared", "$lt", "t"))))})
		require.NoError(t, err)
		docs, err := iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		require.Len(t, docs, 2)
		require.NoError(t, updateCatalog(ctx, db, dialect, func(tx catalog) error {
			return tx.dropCollection(ctx, database, name)
		}))
	})

	t.Run("NumericEqualityKeys", func(t *testing.T) {
		const name = "numeric_equality"
		coll := collection{db: db, dialect: dialect, database: database, name: name}
		_, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "priority_1", Key: []backends.IndexKeyPair{{Field: "priority"}},
		}}})
		require.NoError(t, err)
		doc := func(id string, priority any) *types.Document {
			return must.NotFail(types.NewDocument("_id", id, "priority", priority))
		}
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
			doc("int32", int32(7)), doc("int64", int64(7)), doc("double", float64(7)),
			doc("fraction", 7.5), doc("legacy", int64(7)),
		}})
		require.NoError(t, err)
		id := must.NotFail(c.collectionID(ctx, database, name))
		key := must.NotFail(documentKey("legacy"))
		p := dialect.bind
		// A writer with Symbol coverage did not record numeric keys or coverage.
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id = "+p(1)+
			" AND document_key = "+p(2)+" AND value_key <> "+p(3), id, key, equalityCoverageKey[:])
		require.NoError(t, err)
		response, err := coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("priority", int32(7)))})
		require.NoError(t, err)
		docs, err := iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		var ids []any
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		require.ElementsMatch(t, []any{"int32", "int64", "double", "legacy"}, ids)
		require.NoError(t, updateCatalog(ctx, db, dialect, func(tx catalog) error {
			return tx.dropCollection(ctx, database, name)
		}))
	})

	t.Run("WideNumericEqualityKeys", func(t *testing.T) {
		const name = "wide_numeric_equality"
		const exact = int64(9007199254740993)
		coll := collection{db: db, dialect: dialect, database: database, name: name}
		_, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "priority_1", Key: []backends.IndexKeyPair{{Field: "priority"}},
		}}})
		require.NoError(t, err)
		doc := func(id string, priority any) *types.Document {
			return must.NotFail(types.NewDocument("_id", id, "priority", priority))
		}
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
			doc("exact", exact), doc("rounded", float64(exact-1)), doc("legacy", exact), doc("small", int32(7)),
		}})
		require.NoError(t, err)
		id := must.NotFail(c.collectionID(ctx, database, name))
		key := must.NotFail(documentKey("legacy"))
		p := dialect.bind
		// Earlier writers covered int32 comparisons only.
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id = "+p(1)+
			" AND document_key = "+p(2)+" AND value_key <> "+p(3), id, key, numericEqualityCoverageKey[:])
		require.NoError(t, err)
		response, err := coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("priority", exact))})
		require.NoError(t, err)
		docs, err := iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		var ids []any
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		require.ElementsMatch(t, []any{"exact", "legacy"}, ids)
		response, err = coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument(
			"priority", must.NotFail(types.NewDocument("$gt", exact-1)),
		))})
		require.NoError(t, err)
		docs, err = iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		ids = ids[:0]
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		// The narrow BSON matcher can reject the boundary bucket's extra row.
		require.ElementsMatch(t, []any{"exact", "rounded", "legacy"}, ids)
		// The SQL interval must discard the small key, retain uncovered rows
		// and allow the rounded bucket through for exact BSON filtering.
		min := must.NotFail(types.NewDocument("priority", exact))
		max := must.NotFail(types.NewDocument("priority", exact+1))
		index, bounds, err := coll.readIndex(ctx, nil, "priority_1", nil, nil, min, max, true)
		require.NoError(t, err)
		q, args, ok := coll.hintedOrdinaryRange("SELECT COUNT(*) FROM ferret_documents d WHERE d.collection_id = "+p(1), []any{id}, index, bounds)
		require.True(t, ok)
		var candidates int
		require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&candidates))
		require.Equal(t, 3, candidates)
		response, err = coll.Query(ctx, &backends.QueryParams{IndexHint: "priority_1", Min: min, Max: max, OrderByIndex: true})
		require.NoError(t, err)
		docs, err = iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		ids = ids[:0]
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		require.ElementsMatch(t, []any{"exact", "legacy"}, ids)
		require.NoError(t, updateCatalog(ctx, db, dialect, func(tx catalog) error {
			return tx.dropCollection(ctx, database, name)
		}))
	})

	t.Run("DateEqualityKeys", func(t *testing.T) {
		const name = "date_equality"
		date := time.UnixMilli(-1234).UTC()
		coll := collection{db: db, dialect: dialect, database: database, name: name}
		_, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "published_1", Key: []backends.IndexKeyPair{{Field: "published"}},
		}}})
		require.NoError(t, err)
		doc := func(id string, published any) *types.Document {
			return must.NotFail(types.NewDocument("_id", id, "published", published))
		}
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
			doc("exact", date), doc("other", date.Add(time.Millisecond)), doc("legacy", date), doc("equality-only", date),
		}})
		require.NoError(t, err)
		id := must.NotFail(c.collectionID(ctx, database, name))
		key := must.NotFail(documentKey("legacy"))
		p := dialect.bind
		// Simulate a row written before date coverage was available.
		dateKey := must.NotFail(equalityValueKey(date))
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id = "+p(1)+
			" AND document_key = "+p(2)+" AND value_key IN ("+p(3)+", "+p(4)+")", id, key, dateKey, dateEqualityCoverageKey[:])
		require.NoError(t, err)
		response, err := coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("published", date))})
		require.NoError(t, err)
		docs, err := iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		var ids []any
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		require.ElementsMatch(t, []any{"exact", "legacy", "equality-only"}, ids)
		// Neither the oldest writer nor the equality-only writer stored ordered date keys.
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id = "+p(1)+
			" AND document_key IN ("+p(2)+", "+p(3)+") AND value_key IN ("+p(4)+", "+p(5)+")",
			id, key, must.NotFail(documentKey("equality-only")), dateRangeKey(date.UnixMilli()), dateRangeCoverageKey[:])
		require.NoError(t, err)
		response, err = coll.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument(
			"published", must.NotFail(types.NewDocument("$lte", date)),
		))})
		require.NoError(t, err)
		docs, err = iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		ids = ids[:0]
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		require.ElementsMatch(t, []any{"exact", "legacy", "equality-only"}, ids)
		require.NoError(t, updateCatalog(ctx, db, dialect, func(tx catalog) error {
			return tx.dropCollection(ctx, database, name)
		}))
	})

	// A maximal character-count collection name can exceed 900 UTF-8 bytes.
	original := strings.Repeat("😀", 234) + " "
	params := &backends.CreateCollectionParams{Name: original, CappedSize: 4096, CappedDocuments: 10}
	require.NoError(t, c.createCollection(ctx, database, params))
	require.ErrorContains(t, c.createCollection(ctx, database, params), backends.ErrorCodeCollectionAlreadyExists.String())
	databases, err := c.databases(ctx, database)
	require.NoError(t, err)
	require.Equal(t, []backends.DatabaseInfo{{Name: database}}, databases)

	collections, err := c.collections(ctx, database, original)
	require.NoError(t, err)
	require.Len(t, collections, 1)
	require.Equal(t, original, collections[0].Name)
	require.EqualValues(t, 4096, collections[0].CappedSize)
	require.EqualValues(t, 10, collections[0].CappedDocuments)

	for _, name := range []string{original, "missing"} {
		source := collection{db: db, dialect: dialect, database: database, name: name}
		result, err := source.Query(ctx, &backends.QueryParams{MeasureCollectionScan: true})
		require.NoError(t, err)
		documents, err := iterator.ConsumeValues(result.Iter)
		require.NoError(t, err)
		require.Empty(t, documents)
		require.Equal(t, name == original, result.CollectionScanned)
	}

	p1, p2, p3 := dialect.bind(1), dialect.bind(2), dialect.bind(3)
	var collectionID int64
	err = db.QueryRowContext(ctx,
		"SELECT collection_id FROM ferret_collections WHERE database_name = "+p1+" AND collection_name = "+p2,
		[]byte(database), []byte(original),
	).Scan(&collectionID)
	require.NoError(t, err)

	payload := bytes.Repeat([]byte{0, 0xff, 0x7f, 0x10}, 4096)
	key := sha256.Sum256([]byte("document key"))
	_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO ferret_documents (collection_id, document_key, document) VALUES (%s, %s, %s)", p1, p2, p3),
		collectionID, key[:], dialect.binaryValue(payload))
	require.NoError(t, err)

	source := collection{db: db, dialect: dialect, database: database, name: original}
	measured, err := source.Query(ctx, &backends.QueryParams{MeasureCollectionScan: true, OnlyRecordIDs: true})
	require.NoError(t, err)
	require.True(t, measured.CollectionScanned)
	records, err := iterator.ConsumeValues(measured.Iter)
	require.NoError(t, err)
	require.Len(t, records, 1)

	rename := &backends.RenameCollectionParams{OldName: original, NewName: "renamed"}
	require.NoError(t, c.renameCollection(ctx, database, rename))
	renamed, err := c.collections(ctx, database, rename.NewName)
	require.NoError(t, err)
	require.Len(t, renamed, 1)
	require.Equal(t, collections[0].UUID, renamed[0].UUID)

	var recordID int64
	var stored []byte
	err = db.QueryRowContext(ctx, "SELECT record_id, document FROM ferret_documents WHERE collection_id = "+p1, collectionID).
		Scan(&recordID, &stored)
	require.NoError(t, err)
	require.Positive(t, recordID)
	require.Equal(t, payload, stored)
	if dialect == HANA {
		testHANAIndexPlan(t, ctx, db, database, rename.NewName, key[:])
	}

	require.NoError(t, c.dropCollection(ctx, database, rename.NewName))
	var documents int
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ferret_documents WHERE collection_id = "+p1, collectionID).Scan(&documents)
	require.NoError(t, err)
	require.Zero(t, documents)
	require.ErrorContains(t, c.dropCollection(ctx, database, rename.NewName), backends.ErrorCodeCollectionDoesNotExist.String())

	databases, err = c.databases(ctx, database)
	require.NoError(t, err)
	require.Equal(t, []backends.DatabaseInfo{{Name: database}}, databases)

	require.NoError(t, c.createCollection(ctx, database, params))
	require.NoError(t, c.dropDatabase(ctx, database))
	databases, err = c.databases(ctx, database)
	require.NoError(t, err)
	require.Empty(t, databases)

	testDocuments(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "documents"})
	t.Run("PartialMembership", func(t *testing.T) {
		coll := &collection{db: db, dialect: dialect, database: database, name: "partial_membership"}
		index := backends.IndexInfo{Name: "active", Key: []backends.IndexKeyPair{{Field: "rank"}}, PartialFilterExpression: must.NotFail(types.NewDocument("active", true))}
		_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
			must.NotFail(types.NewDocument("_id", "outside", "rank", int32(1))),
			must.NotFail(types.NewDocument("_id", "inside", "rank", int32(2), "active", true)),
		}})
		require.NoError(t, err)
		_, err = coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
		require.NoError(t, err)
		check := func(stage string) {
			t.Helper()
			plan, err := coll.Explain(ctx, &backends.ExplainParams{IndexHint: index.Name})
			require.NoError(t, err)
			require.Equal(t, stage, must.NotFail(plan.QueryPlanner.Get("stage")))
			response, err := coll.Query(ctx, &backends.QueryParams{IndexHint: index.Name, Limit: 1, OrderByIndex: true})
			require.NoError(t, err)
			docs, err := iterator.ConsumeValues(response.Iter)
			require.NoError(t, err)
			require.Len(t, docs, 1)
			require.Equal(t, "inside", must.NotFail(docs[0].Get("_id")))
		}
		check("IXSCAN")
		// Reproduce a legacy catalog with a predicate but no membership tuples.
		id := must.NotFail(c.collectionID(ctx, database, coll.name))
		key := sha256.Sum256([]byte(index.Name))
		p := dialect.bind
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key[:])
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "UPDATE ferret_indexes SET definition="+p(1)+" WHERE collection_id="+p(2)+" AND index_key="+p(3), dialect.binaryValue(must.NotFail(marshalIndex(index))), id, key[:])
		require.NoError(t, err)
		check("COLLSCAN")
	})
	t.Run("TTL", func(t *testing.T) {
		testTTL(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "ttl_documents"})
	})
	t.Run("ExpressionRange", func(t *testing.T) {
		coll := &collection{db: db, dialect: dialect, database: database, name: "expression_range"}
		doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
		row := func(value any) *types.Document { return doc("_id", "one", "v", value) }
		_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{row(int32(1))}})
		require.NoError(t, err)
		index := backends.IndexInfo{Name: "by_v", Key: []backends.IndexKeyPair{{Field: "v"}}}
		_, err = coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
		require.NoError(t, err)
		check := func(want int) {
			t.Helper()
			filter := doc("$expr", doc("$gt", must.NotFail(types.NewArray("$v", int32(9)))))
			result, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
			require.NoError(t, err)
			rows, err := iterator.ConsumeValues(result.Iter)
			require.NoError(t, err)
			require.Len(t, rows, want)
		}
		check(0)
		// Simulate an index written before whole-value coverage was recorded.
		id := must.NotFail(c.collectionID(ctx, database, coll.name))
		p := dialect.bind
		_, err = db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+p(1)+" AND value_key="+p(2), id, expressionRangeCoverageKey[:])
		require.NoError(t, err)
		check(1)
		for _, value := range []any{int64(1), must.NotFail(types.NewArray(int32(1))), int32(1)} {
			_, err = coll.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{row(value)}})
			require.NoError(t, err)
			if _, array := value.(*types.Array); array {
				check(1)
			} else {
				check(0)
			}
		}
	})
	t.Run("IndexVisibility", func(t *testing.T) {
		testIndexVisibility(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "visibility"})
	})
	t.Run("ScalarUniqueUpgrade", func(t *testing.T) {
		for _, mode := range []string{"ordinary", "partial", "collated"} {
			t.Run(mode, func(t *testing.T) {
				coll := &collection{db: db, dialect: dialect, database: database, name: "upgrade_" + mode}
				doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
				idx := backends.IndexInfo{Name: "candidate", Key: []backends.IndexKeyPair{{Field: "value"}}, Unique: true}
				first, second := any(must.NotFail(types.NewArray(int32(1), int32(2)))), any(float64(2))
				switch mode {
				case "partial":
					idx.PartialFilterExpression = doc("active", true)
				case "collated":
					idx.Collation = doc("locale", "en", "strength", int32(2))
					first, second = "Alice", "alice"
				}
				_, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{idx}})
				require.NoError(t, err)
				// Install the legacy definition before writing any rows. Subsequent
				// writes use the original scalar constraint and lookup key format.
				id := must.NotFail(c.collectionID(ctx, database, coll.name))
				key := sha256.Sum256([]byte(idx.Name))
				p := dialect.bind
				_, err = db.ExecContext(ctx, "UPDATE ferret_indexes SET definition="+p(1)+", equality_field="+p(2)+" WHERE collection_id="+p(3)+" AND index_key="+p(4), dialect.binaryValue(must.NotFail(marshalIndex(idx))), plannerField(idx), id, key[:])
				require.NoError(t, err)
				add := func(id string, v any, active bool) error {
					_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("_id", id, "value", v, "active", active)}})
					return err
				}
				remove := func(id string) {
					_, err := coll.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{id}})
					require.NoError(t, err)
				}
				check := func(dry, converted bool, want ...any) {
					t.Helper()
					old, err := coll.ModifyUniqueIndex(ctx, backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: idx.Name}, Unique: true, DryRun: dry})
					require.NoError(t, err)
					require.False(t, old.Unique)
					if len(want) == 0 {
						require.Zero(t, old.Violations.Len())
					} else {
						require.Equal(t, 1, old.Violations.Len())
						group := must.NotFail(old.Violations.Get(0)).(*types.Document)
						require.Equal(t, must.NotFail(types.NewArray(want...)), must.NotFail(group.Get("ids")))
					}
					list, err := coll.ListIndexes(ctx, nil)
					require.NoError(t, err)
					require.Equal(t, converted, list.Indexes[1].ConvertedUnique)
					var n int
					require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ferret_unique_keys WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key[:]).Scan(&n))
					if converted {
						require.Zero(t, n)
					} else {
						require.Positive(t, n)
					}
				}
				require.NoError(t, add("a", first, true))
				check(true, false)
				require.NoError(t, add("b", second, true))
				check(true, false, "a", "b")
				check(false, false, "a", "b")
				require.Error(t, add("c", first, true))
				remove("b")
				if mode == "partial" {
					require.NoError(t, add("inactive", second, false))
				}
				if mode == "ordinary" {
					_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("_id", "missing"), doc("_id", "null", "value", types.Null)}})
					require.NoError(t, err)
					check(true, false, "missing", "null")
					remove("null")
				}
				check(true, false)
				check(false, true)
				check(false, true)
				require.Error(t, add("c", second, true))
				if mode == "partial" {
					require.NoError(t, add("outside", first, false))
				}
			})
		}
	})
	t.Run("CollationUpgrade", func(t *testing.T) {
		coll := &collection{db: db, dialect: dialect, database: database, name: "collation_upgrade"}
		doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
		idx := backends.IndexInfo{Name: "names", Key: []backends.IndexKeyPair{{Field: "name"}}, Unique: true, Collation: doc("locale", "en", "strength", int32(3))}
		_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("_id", "a", "name", "alice"), doc("_id", "b", "name", "Alice")}})
		require.NoError(t, err)
		_, err = coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{idx}})
		require.NoError(t, err)
		list := func() backends.IndexInfo {
			result, err := coll.ListIndexes(ctx, nil)
			require.NoError(t, err)
			return result.Indexes[1]
		}
		idx = list()
		version := idx.CollationKeyVersion
		require.NotEmpty(t, version)
		// Simulate a change in comparison weights that makes two existing keys equal.
		idx.CollationKeyVersion = "older"
		idx.Collation.Set("strength", int32(2))
		id := must.NotFail(c.collectionID(ctx, database, coll.name))
		key := sha256.Sum256([]byte(idx.Name))
		p := dialect.bind
		_, err = db.ExecContext(ctx, "UPDATE ferret_indexes SET definition="+p(1)+" WHERE collection_id="+p(2)+" AND index_key="+p(3), dialect.binaryValue(must.NotFail(marshalIndex(idx))), id, key[:])
		require.NoError(t, err)
		require.Error(t, dialect.backfillIndexes(ctx, db))
		require.Equal(t, "older", list().CollationKeyVersion)
		var count int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ferret_equality_keys WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key[:]).Scan(&count))
		require.Equal(t, 2, count)
		_, err = coll.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{"b"}})
		require.NoError(t, err)
		require.NoError(t, dialect.backfillIndexes(ctx, db))
		require.Equal(t, version, list().CollationKeyVersion)
		_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("_id", "c", "name", "ALICE")}})
		require.Error(t, err)
	})
	t.Run("PartialPlanning", func(t *testing.T) {
		coll := &collection{db: db, dialect: dialect, database: database, name: "partial_planning"}
		doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
		_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("_id", "a", "rank", int32(1), "score", int32(6)), doc("_id", "b", "rank", int32(2), "score", int32(1))}})
		require.NoError(t, err)
		create := func(op string) {
			t.Helper()
			idx := backends.IndexInfo{Name: "qualified", Key: []backends.IndexKeyPair{{Field: "rank"}}, PartialFilterExpression: doc("score", doc(op, int32(5)))}
			_, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{idx}})
			require.NoError(t, err)
		}
		create("$gte")
		filter := doc("rank", int32(1), "score", doc("$gte", int32(6)))
		for _, query := range []*types.Document{doc("rank", int32(1)), doc("score", int32(8)), doc("rank", int32(1), "score", doc("$gte", int32(0)))} {
			idx, err := coll.preferredReadIndex(ctx, nil, query, nil)
			require.NoError(t, err)
			require.Empty(t, idx.Name)
		}
		id := must.NotFail(c.collectionID(ctx, database, coll.name))
		p := dialect.bind
		_, err = db.ExecContext(ctx, "UPDATE ferret_indexes SET equality_field=NULL WHERE collection_id="+p(1), id)
		require.NoError(t, err)
		require.NoError(t, dialect.backfillIndexes(ctx, db))
		idx, err := coll.preferredReadIndex(ctx, nil, filter, nil)
		require.NoError(t, err)
		require.Equal(t, "qualified", idx.Name)
		response, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)
		docs, err := iterator.ConsumeValues(response.Iter)
		require.NoError(t, err)
		require.Len(t, docs, 1)
		require.Equal(t, "a", must.NotFail(docs[0].Get("_id")))
		q, args := coll.autoMembershipCandidates("SELECT COUNT(*) FROM ferret_documents d WHERE d.collection_id="+p(1), []any{id}, idx)
		check := func(want int) {
			t.Helper()
			var n int
			require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&n))
			require.Equal(t, want, n)
		}
		check(1)
		_, err = coll.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{idx.Name}})
		require.NoError(t, err)
		check(2)
		create("$lt")
		check(2)
	})
	t.Run("SparsePlanning", func(t *testing.T) {
		testSparsePlanning(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "sparse_planning"})
	})
	t.Run("GeoHistory", func(t *testing.T) {
		testGeoHistory(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "geo_history"})
	})
	t.Run("CompoundIndexValidation", func(t *testing.T) {
		testCompoundIndexValidation(t, ctx, &collection{db: db, dialect: dialect, database: database, name: "compound_arrays"})
	})
	t.Run("SearchIndexCatalogDrop", func(t *testing.T) {
		testSearchIndexCatalogDrop(t, ctx, &backend{db: db, dialect: dialect}, database)
	})
	t.Run("ProfileRecreation", func(t *testing.T) {
		profileDB := must.NotFail((&backend{db: db, dialect: dialect}).Database(database))
		name := backends.ProfileCollectionName
		create := func() {
			require.NoError(t, profileDB.CreateCollection(ctx, &backends.CreateCollectionParams{Name: name, CappedSize: 1 << 20}))
		}
		create()
		testbackend.ProfileRecreation(t, ctx, must.NotFail(profileDB.Collection(name)), func() string {
			result := must.NotFail(profileDB.ListCollections(ctx, &backends.ListCollectionsParams{Name: name}))
			require.Len(t, result.Collections, 1)
			return result.Collections[0].UUID
		}, func() { require.NoError(t, profileDB.DropCollection(ctx, &backends.DropCollectionParams{Name: name})) }, create)
		require.NoError(t, profileDB.DropCollection(ctx, &backends.DropCollectionParams{Name: name}))
	})
}

// testHANAIndexPlan checks the HANA optimizer for the real lookup query.
func testHANAIndexPlan(t *testing.T, ctx context.Context, db *sql.DB, database, collection string, key []byte) {
	t.Helper()

	conn, err := db.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()

	const statement = "FERRET_HANA_LOOKUP"
	query := fmt.Sprintf(
		"SELECT d.record_id, d.document"+documentsByDatabase+
			"X'%X' AND c.collection_name = X'%X' AND d.document_key = X'%X' ORDER BY d.record_id",
		[]byte(database), []byte(collection), key,
	)
	_, err = conn.ExecContext(ctx, "EXPLAIN PLAN SET STATEMENT_NAME = '"+statement+"' FOR "+query)
	require.NoError(t, err)
	defer func() {
		_, err := conn.ExecContext(ctx, "DELETE FROM EXPLAIN_PLAN_TABLE WHERE STATEMENT_NAME = ?", statement)
		require.NoError(t, err)
	}()

	rows, err := conn.QueryContext(ctx, "SELECT OPERATOR_NAME, COALESCE(TO_NVARCHAR(OPERATOR_DETAILS), '') FROM EXPLAIN_PLAN_TABLE WHERE STATEMENT_NAME = ? AND TABLE_NAME = 'FERRET_DOCUMENTS'", statement)
	require.NoError(t, err)
	defer rows.Close()

	var operators []string
	var documentKeyIndex bool
	for rows.Next() {
		var name, details string
		require.NoError(t, rows.Scan(&name, &details))
		name = strings.TrimSpace(name)
		operators = append(operators, name+": "+details)
		if (name == "CPBTREE INDEX SEARCH" || name == "CPBTREE INDEX JOIN") && strings.Contains(details, "DOCUMENT_KEY") {
			documentKeyIndex = true
		}
	}
	require.NoError(t, rows.Err())
	require.True(t, documentKeyIndex, "HANA lookup plan: %v", operators)
}

func testDocuments(t *testing.T, ctx context.Context, c *collection) {
	t.Helper()

	makeDoc := func(id, text string) *types.Document {
		t.Helper()
		doc, err := types.NewDocument("_id", id, "text", text)
		require.NoError(t, err)
		return doc
	}

	// Creating the collection and batch insertion share a transaction.
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{makeDoc("a", "1"), makeDoc("a", "2")}})
	require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)
	catalog := catalog{db: c.db, dialect: c.dialect}
	_, err = catalog.collectionID(ctx, c.database, c.name)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		makeDoc("a", "first"),
		makeDoc("b", "second"),
	}})
	require.NoError(t, err)
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		makeDoc("c", "rollback"),
		makeDoc("b", "duplicate"),
	}})
	require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)

	unique := backends.IndexInfo{Name: "unique_text", Unique: true, Key: []backends.IndexKeyPair{{Field: "text"}}}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{unique}})
	require.NoError(t, err)
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{makeDoc("c", "first")}})
	require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)

	// Verify physical lookup coverage without the handler's final filter.
	checkLookup := func(text, id string) {
		t.Helper()
		res, err := c.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("text", text))})
		require.NoError(t, err)
		rows, err := iterator.ConsumeValues(res.Iter)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, id, must.NotFail(rows[0].Get("_id")))
	}
	checkLookup("first", "a")

	count, err := c.CountAll(ctx, nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, count.Count)
	stats, err := c.Stats(ctx, nil)
	require.NoError(t, err)
	require.EqualValues(t, count.Count, stats.CountDocuments)
	require.Positive(t, stats.SizeCollection)

	updated, err := c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{makeDoc("b", "edited")}})
	require.NoError(t, err)
	require.EqualValues(t, 1, updated.Updated)

	checkLookup("edited", "b")
	idFilter, err := types.NewDocument("_id", "b")
	require.NoError(t, err)
	point, err := c.Query(ctx, &backends.QueryParams{Filter: idFilter})
	require.NoError(t, err)
	_, matched, err := point.Iter.Next()
	require.NoError(t, err)
	id, err := matched.Get("_id")
	require.NoError(t, err)
	require.Equal(t, "b", id)
	_, _, err = point.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
	point.Iter.Close()

	plan, err := c.Explain(ctx, &backends.ExplainParams{Filter: idFilter})
	require.NoError(t, err)
	require.True(t, plan.FilterPushdown)

	reverse, err := types.NewDocument("$natural", int64(-1))
	require.NoError(t, err)
	res, err := c.Query(ctx, &backends.QueryParams{Sort: reverse, Limit: 1})
	require.NoError(t, err)
	_, doc, err := res.Iter.Next()
	require.NoError(t, err)
	value, err := doc.Get("text")
	require.NoError(t, err)
	require.Equal(t, "edited", value)
	bRecord := doc.RecordID()

	_, _, err = res.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
	res.Iter.Close()

	collections, err := catalog.collections(ctx, c.database, c.name)
	require.NoError(t, err)
	require.Len(t, collections, 1)
	require.True(t, collections[0].NaturalOrder)
	reversePlan, err := c.Explain(ctx, &backends.ExplainParams{Sort: reverse})
	require.NoError(t, err)
	require.True(t, reversePlan.SortPushdown)
	direction, err := reversePlan.QueryPlanner.Get("direction")
	require.NoError(t, err)
	require.Equal(t, "backward", direction)

	res, err = c.Query(ctx, &backends.QueryParams{OnlyRecordIDs: true, StartRecordID: bRecord})
	require.NoError(t, err)
	_, doc, err = res.Iter.Next()
	require.NoError(t, err)
	require.Equal(t, bRecord, doc.RecordID())
	require.Zero(t, doc.Len())
	_, _, err = res.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
	res.Iter.Close()

	deleted, err := c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{"a", "a", "missing"}})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.Deleted)
	deleted, err = c.DeleteAll(ctx, &backends.DeleteAllParams{RecordIDs: []int64{bRecord}})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.Deleted)

	res, err = c.Query(ctx, &backends.QueryParams{})
	require.NoError(t, err)
	defer res.Iter.Close()
	_, _, err = res.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)

	// The equality fixture contains several documents without a text field.
	// Those would share the null key of the preceding unique index.
	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{unique.Name}})
	require.NoError(t, err)
	testEqualityIndex(t, ctx, c)
	testHashedIndex(t, ctx, &collection{db: c.db, dialect: c.dialect, database: c.database, name: "hashed_documents"})
}

func testEqualityIndex(t *testing.T, ctx context.Context, c *collection) {
	t.Helper()

	tags, err := types.NewArray("active", "active", "review")
	require.NoError(t, err)
	id := types.NewObjectID()
	member, err := types.NewDocument("_id", id, "tags", tags)
	require.NoError(t, err)
	other, err := types.NewDocument("_id", "other", "tags", "done")
	require.NoError(t, err)
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{member, other}})
	require.NoError(t, err)

	index := backends.IndexInfo{Name: "tags_and_rank", Key: []backends.IndexKeyPair{
		{Field: "tags"}, {Field: "rank"},
	}}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)

	terms, err := types.NewArray("active", "missing")
	require.NoError(t, err)
	in, err := types.NewDocument("$in", terms)
	require.NoError(t, err)
	filter, err := types.NewDocument("tags", in)
	require.NoError(t, err)
	query := func() types.DocumentsIterator {
		t.Helper()
		result, err := c.Query(ctx, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)
		t.Cleanup(result.Iter.Close)
		return result.Iter
	}

	rows := query()
	_, match, err := rows.Next()
	require.NoError(t, err)
	actual, err := match.Get("_id")
	require.NoError(t, err)
	require.Equal(t, id, actual)
	_, _, err = rows.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)

	changed, err := types.NewDocument("_id", id, "tags", "review")
	require.NoError(t, err)
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{changed}})
	require.NoError(t, err)
	rows = query()
	_, _, err = rows.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)

	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{index.Name}})
	require.NoError(t, err)
	rows = query()
	_, _, err = rows.Next()
	require.NoError(t, err, "without the index the handler receives candidates for residual filtering")
	rows.Close()
}

func testCompoundHashBackfill(t *testing.T, ctx context.Context, c *collection) {
	t.Helper()
	const name = "by_tenant"
	index := backends.IndexInfo{Name: name, Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "k", Hashed: true}}}
	doc := func(i int, tenant any) *types.Document {
		return must.NotFail(types.NewDocument("_id", int32(i), "tenant", tenant, "k", int32(7)))
	}
	docs := make([]*types.Document, 66)
	for i := range docs {
		docs[i] = doc(i, "org")
	}
	// A document prefix cannot be represented by the scalar tuple format.
	docs[0] = doc(0, must.NotFail(types.NewDocument("nested", true)))
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)
	id := must.NotFail((catalog{db: c.db, dialect: c.dialect}).collectionID(ctx, c.database, c.name))
	key := sha256.Sum256([]byte(name))
	p := c.dialect.bind
	where := " WHERE collection_id=" + p(1) + " AND index_key=" + p(2)
	count := func(value []byte) int {
		var n int
		require.NoError(t, c.db.QueryRowContext(ctx, "SELECT count(*) FROM ferret_equality_keys"+where+" AND value_key="+p(3), id, key[:], value).Scan(&n))
		return n
	}
	digest := sqlHashedValueKey(must.NotFail(bson.HashedIndexKey(int32(7))))
	require.Equal(t, 1, count(compoundHashFallback[:]))
	_, err = c.db.ExecContext(ctx, "DELETE FROM ferret_equality_keys"+where+" AND value_key<>"+p(3), id, key[:], digest)
	require.NoError(t, err)
	// Keep the range keys so the failure occurs on the second compound page.
	replaceLast := func(row *types.Document) {
		owner, data, err := encodeDocument(row)
		require.NoError(t, err)
		_, err = c.db.ExecContext(ctx, "UPDATE ferret_documents SET document="+p(1)+" WHERE collection_id="+p(2)+" AND document_key="+p(3), data, id, owner)
		require.NoError(t, err)
	}
	replaceLast(doc(65, types.MakeArray(0)))
	require.ErrorContains(t, c.dialect.Initialize(ctx, c.db), backends.HashedIndexArrayMessage)
	require.Zero(t, count(compoundHashCoverage[:]))
	require.Zero(t, count(compoundHashFallback[:]))
	replaceLast(docs[65])
	// Older catalogs can lack both key types. Repair them in one transaction.
	_, err = c.db.ExecContext(ctx, "DELETE FROM ferret_hash_ranges"+where, id, key[:])
	require.NoError(t, err)

	for range 2 {
		require.NoError(t, c.dialect.Initialize(ctx, c.db))
		require.Equal(t, len(docs), count(digest))
		require.Equal(t, len(docs)-1, count(compoundHashCoverage[:]))
		require.Equal(t, 1, count(compoundHashFallback[:]))
		for _, compound := range []bool{false, true} {
			missing, err := c.dialect.missingHashRows(ctx, c.db, id, key[:], compound)
			require.NoError(t, err)
			require.False(t, missing)
		}
	}
}

func testHashedIndex(t *testing.T, ctx context.Context, c *collection) {
	t.Helper()
	build := func(id string, tenant, value any) *types.Document {
		t.Helper()
		doc, err := types.NewDocument("_id", id, "tenant", tenant, "value", value)
		require.NoError(t, err)
		return doc
	}
	insert := func(docs ...*types.Document) error {
		_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
		return err
	}
	require.NoError(t, insert(build("a", "org", 7.1), build("b", "org", 7.9), build("different", "org", int32(9))))
	index := backends.IndexInfo{Name: "tenant_hash", Key: []backends.IndexKeyPair{
		{Field: "tenant"}, {Field: "value", Hashed: true},
	}}
	create := func() error {
		_, err := c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
		return err
	}
	require.NoError(t, create())
	listed, err := c.ListIndexes(ctx, nil)
	require.NoError(t, err)
	require.Len(t, listed.Indexes, 2)
	require.Equal(t, index, listed.Indexes[1])

	filter := must.NotFail(types.NewDocument("tenant", "org", "value", 7.1))
	plan, err := c.Explain(ctx, &backends.ExplainParams{Filter: filter})
	require.NoError(t, err)
	require.Equal(t, index.Name, must.NotFail(plan.QueryPlanner.Get("indexName")))
	docFilter := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	branch := func(args ...any) *types.Document { return docFilter("$or", must.NotFail(types.NewArray(args...))) }
	mixed := branch(docFilter("tenant", "org", "value", docFilter("$in", must.NotFail(types.NewArray(7.1, 7.9)), "$gt", 7.5)), docFilter("tenant", "other", "value", int32(12)))
	plan, err = c.Explain(ctx, &backends.ExplainParams{Filter: mixed})
	require.NoError(t, err)
	require.Equal(t, index.Name, must.NotFail(plan.QueryPlanner.Get("indexName")))
	incomplete := branch(filter, docFilter("value", int32(9)))
	plan, err = c.Explain(ctx, &backends.ExplainParams{Filter: incomplete})
	require.NoError(t, err)
	require.Equal(t, "COLLSCAN", must.NotFail(plan.QueryPlanner.Get("stage")))
	noPrefix := must.NotFail(types.NewDocument("value", 7.1))
	plan, err = c.Explain(ctx, &backends.ExplainParams{Filter: noPrefix, SparseFilter: filter})
	require.NoError(t, err)
	require.Equal(t, "COLLSCAN", must.NotFail(plan.QueryPlanner.Get("stage")))
	terms := types.MakeArray(29)
	for i := range 28 {
		terms.Append(int32(i))
	}
	many := must.NotFail(types.NewDocument("tenant", "org", "value", must.NotFail(types.NewDocument("$in", terms))))
	plan, err = c.Explain(ctx, &backends.ExplainParams{Filter: many})
	require.NoError(t, err)
	require.Equal(t, index.Name, must.NotFail(plan.QueryPlanner.Get("indexName")))
	terms.Append(int32(28))
	plan, err = c.Explain(ctx, &backends.ExplainParams{Filter: many})
	require.NoError(t, err)
	require.Equal(t, "COLLSCAN", must.NotFail(plan.QueryPlanner.Get("stage")))

	const rangeIndex = "value_hash"
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
		Name: rangeIndex, Key: []backends.IndexKeyPair{{Field: "value", Hashed: true}},
	}}})
	require.NoError(t, err)
	// Prefer the shorter visible hash index. Execution and explain must agree.
	plan, err = c.Explain(ctx, &backends.ExplainParams{Filter: filter})
	require.NoError(t, err)
	require.Equal(t, rangeIndex, must.NotFail(plan.QueryPlanner.Get("indexName")))
	stats := new(backends.QueryPlanStats)
	result, err := c.Query(ctx, &backends.QueryParams{Filter: filter, PlanStats: stats})
	require.NoError(t, err)
	result.Iter.Close()
	require.Equal(t, []string{rangeIndex}, stats.IndexesUsed)
	require.True(t, stats.KeyPerCandidate)
	id := must.NotFail((catalog{db: c.db, dialect: c.dialect}).collectionID(ctx, c.database, c.name))
	key := sha256.Sum256([]byte(rangeIndex))
	docKey := must.NotFail(documentKey("b"))
	bind := c.dialect.bind
	var stored int64
	err = c.db.QueryRowContext(ctx, "SELECT hash_value FROM ferret_hash_ranges WHERE collection_id = "+bind(1)+
		" AND index_key = "+bind(2)+" AND document_key = "+bind(3), id, key[:], docKey).Scan(&stored)
	require.NoError(t, err)
	require.Equal(t, int64(9174449368162552349), stored)

	// A pre-upgrade row has a digest but no ordered key.
	_, err = c.db.ExecContext(ctx, "DELETE FROM ferret_hash_ranges WHERE collection_id = "+bind(1)+
		" AND index_key = "+bind(2)+" AND document_key = "+bind(3), id, key[:], docKey)
	require.NoError(t, err)
	checkRange := func(want ...string) {
		t.Helper()
		result, err := c.Query(ctx, &backends.QueryParams{
			IndexHint: rangeIndex,
			Min:       must.NotFail(types.NewDocument("value", stored)),
			Max:       must.NotFail(types.NewDocument("value", stored+1)),
		})
		require.NoError(t, err)
		defer result.Iter.Close()
		var ids []string
		for {
			_, doc, err := result.Iter.Next()
			if err == iterator.ErrIteratorDone {
				break
			}
			require.NoError(t, err)
			ids = append(ids, must.NotFail(doc.Get("_id")).(string))
		}
		require.ElementsMatch(t, want, ids)
	}
	checkRange("a", "b")
	require.NoError(t, c.dialect.Initialize(ctx, c.db))
	err = c.db.QueryRowContext(ctx, "SELECT hash_value FROM ferret_hash_ranges WHERE collection_id = "+bind(1)+
		" AND index_key = "+bind(2)+" AND document_key = "+bind(3), id, key[:], docKey).Scan(&stored)
	require.NoError(t, err)
	require.Equal(t, int64(9174449368162552349), stored)
	require.NoError(t, c.dialect.Initialize(ctx, c.db))
	checkRange("a", "b")
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{build("b", "org", int32(12))}})
	require.NoError(t, err)
	checkRange("a")
	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{rangeIndex}})
	require.NoError(t, err)
	var keys int
	err = c.db.QueryRowContext(ctx, "SELECT count(*) FROM ferret_hash_ranges WHERE collection_id = "+bind(1)+
		" AND index_key = "+bind(2), id, key[:]).Scan(&keys)
	require.NoError(t, err)
	require.Zero(t, keys)
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{build("b", "org", 7.9)}})
	require.NoError(t, err)

	fetch := func(filter *types.Document) []any {
		t.Helper()
		list, err := c.Query(ctx, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)
		defer list.Iter.Close()
		var result []any
		for {
			_, doc, err := list.Iter.Next()
			if err == iterator.ErrIteratorDone {
				return result
			}
			require.NoError(t, err)
			id, err := doc.Get("_id")
			require.NoError(t, err)
			result = append(result, id)
		}
	}
	condition := func(field string, value any) *types.Document {
		t.Helper()
		doc, err := types.NewDocument(field, value)
		require.NoError(t, err)
		return doc
	}
	logical := func(operator string, branches ...any) *types.Document {
		t.Helper()
		array, err := types.NewArray(branches...)
		require.NoError(t, err)
		return condition(operator, array)
	}
	// The ID arm uses numeric equality, preserves legacy rows without
	// coverage and resumes pruning after a rewrite.
	numericDoc := docFilter("_id", int64(42), "tenant", "org", "value", int32(111))
	require.NoError(t, insert(numericDoc))
	idUnion := branch(condition("_id", 42.0), filter)
	require.ElementsMatch(t, []any{"a", "b", int64(42)}, fetch(idUnion))
	miss := branch(condition("_id", int32(43)), filter)
	require.ElementsMatch(t, []any{"a", "b"}, fetch(miss))
	numericKey := must.NotFail(documentKey(int64(42)))
	canonical := must.NotFail(equalityValueKey(int64(42)))
	_, err = c.db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+bind(1)+" AND document_key="+bind(2)+" AND value_key IN ("+bind(3)+","+bind(4)+")", id, numericKey, numericIDCoverage[:], canonical)
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"a", "b", int64(42)}, fetch(idUnion))
	require.ElementsMatch(t, []any{"a", "b", int64(42)}, fetch(miss))
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{numericDoc}})
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"a", "b"}, fetch(miss))
	_, err = c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{int64(42)}})
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"a", "b"}, fetch(idUnion))

	// "different" has the tenant of the first branch and the hash of
	// the second. Keep true hash collisions, but prune this cross-pair.
	correlated := branch(filter, docFilter("tenant", "other", "value", int32(9)))
	require.ElementsMatch(t, []any{"a", "b"}, fetch(correlated))
	require.ElementsMatch(t, []any{"a", "b"}, fetch(branch(docFilter("tenant", "org", "value", docFilter("$in", must.NotFail(types.NewArray(7.1, 7.9)))), docFilter("tenant", "other", "value", int32(9)))))
	nested := logical("$and", correlated, condition("rank", condition("$exists", true)))
	require.ElementsMatch(t, []any{"a", "b"}, fetch(nested))
	require.Nil(t, compoundHashCandidates(index, nested, 1))
	require.Len(t, compoundHashCandidates(index, nested, 2), 2)
	require.Nil(t, compoundHashCandidates(index, incomplete, 20))
	// Simulate an older writer. Its rows must still reach the handler.
	compoundKey := sha256.Sum256([]byte(index.Name))
	legacyDoc := must.NotFail(documentKey("different"))
	_, err = c.db.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+bind(1)+" AND index_key="+bind(2)+" AND document_key="+bind(3)+" AND value_key<>"+bind(4), id, compoundKey[:], legacyDoc, sqlHashedValueKey(must.NotFail(bson.HashedIndexKey(int32(9)))))
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"a", "b", "different"}, fetch(correlated))
	// Range keys are already present. A restart must independently
	// discover the missing tuple without duplicating any existing keys.
	for range 2 {
		require.NoError(t, c.dialect.Initialize(ctx, c.db))
		require.ElementsMatch(t, []any{"a", "b"}, fetch(correlated))
		require.ElementsMatch(t, []any{"different"}, fetch(docFilter("tenant", "org", "value", int32(9))))
		missing, err := c.dialect.missingHashRows(ctx, c.db, id, compoundKey[:], true)
		require.NoError(t, err)
		require.False(t, missing)
	}
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{build("different", "org", int32(9))}})
	require.NoError(t, err)
	require.ElementsMatch(t, []any{"a", "b"}, fetch(correlated))
	candidates := func(value any) []any { return fetch(condition("value", value)) }
	// A hash collision supplies a candidate, while unrelated hash keys are pruned.
	require.ElementsMatch(t, []any{"a", "b"}, candidates(7.9))
	require.ElementsMatch(t, []any{"a", "b"}, fetch(logical("$and",
		condition("tenant", "org"), logical("$and", condition("value", 7.9)))))
	require.ElementsMatch(t, []any{"a", "b"}, fetch(logical("$or",
		condition("value", 7.9), condition("value", int32(11)))))
	require.ElementsMatch(t, []any{"a", "b", "different"}, fetch(logical("$or",
		condition("value", 7.9), condition("tenant", "org"))))
	require.ElementsMatch(t, []any{"a", "b", "different"}, fetch(logical("$nor", condition("value", 7.9))))
	var commandErr *handlererrors.CommandError
	err = insert(build("bad", types.MakeArray(0), int32(7)), build("rollback", "org", int32(7)))
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrHashedIndexArray, commandErr.Code())
	require.ElementsMatch(t, []any{"a", "b"}, candidates(7.9))

	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{build("b", "org", int32(12))}})
	require.NoError(t, err)
	require.Equal(t, []any{"a"}, candidates(7.9))
	require.Equal(t, []any{"b"}, candidates(int64(12)))
	_, err = c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{"a"}})
	require.NoError(t, err)
	require.Empty(t, candidates(7.9))

	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{index.Name}})
	require.NoError(t, err)
	require.NoError(t, insert(build("array", types.MakeArray(0), int32(12))))
	require.ErrorAs(t, create(), &commandErr)
	require.Equal(t, handlererrors.ErrHashedIndexArray, commandErr.Code())
	listed, err = c.ListIndexes(ctx, nil)
	require.NoError(t, err)
	require.Len(t, listed.Indexes, 1)
	require.ElementsMatch(t, []any{"b", "different", "array"}, candidates(int64(12)))
}

func testSearchIndexCatalogDrop(t *testing.T, ctx context.Context, b *backend, dbName string) {
	t.Helper()
	db := must.NotFail(b.Database(dbName))
	catalog := must.NotFail(backends.SearchIndexCatalog(db))
	create := func(name string) string {
		t.Helper()
		require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: name}))
		result := must.NotFail(db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name}))
		require.Len(t, result.Collections, 1)
		return result.Collections[0].UUID
	}
	record := func(owner string) *types.Document {
		return must.NotFail(types.NewDocument("_id", owner+"/index", "owner", owner))
	}
	first, retained := create("first_vector"), create("retained_vector")
	unrelated := create("unrelated_vector")
	_, err := catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first), record(retained), record(unrelated)}})
	require.NoError(t, err)
	testbackend.SearchIndexPublication(t, ctx, retained, catalog, must.NotFail(backends.SearchIndexCatalog(db)))
	replace := &backends.RenameCollectionParams{OldName: "absent_vector", NewName: "first_vector", DropTarget: true}
	require.ErrorContains(t, db.RenameCollection(ctx, replace), backends.ErrorCodeCollectionDoesNotExist.String())
	unchanged := must.NotFail(db.ListCollections(ctx, &backends.ListCollectionsParams{Name: "first_vector"}))
	require.Len(t, unchanged.Collections, 1)
	require.Equal(t, first, unchanged.Collections[0].UUID)

	source := must.NotFail(db.Collection("retained_vector"))
	_, err = source.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "from source")),
	}})
	require.NoError(t, err)
	replace.OldName = "retained_vector"
	require.NoError(t, db.RenameCollection(ctx, replace))
	renamed := must.NotFail(db.ListCollections(ctx, &backends.ListCollectionsParams{Name: "first_vector"}))
	require.Len(t, renamed.Collections, 1)
	require.Equal(t, retained, renamed.Collections[0].UUID)
	target := must.NotFail(db.Collection("first_vector"))
	targetQuery := must.NotFail(target.Query(ctx, &backends.QueryParams{}))
	documents, err := iterator.ConsumeValues(targetQuery.Iter)
	require.NoError(t, err)
	require.Len(t, documents, 1)
	require.Equal(t, "from source", must.NotFail(documents[0].Get("_id")))

	require.NotEqual(t, retained, create("retained_vector"))

	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first)}})
	require.ErrorContains(t, err, "Search index collection no longer exists")

	query := must.NotFail(catalog.Query(ctx, &backends.QueryParams{}))
	rows, err := iterator.ConsumeValues(query.Iter)
	require.NoError(t, err)
	var owners []any
	for _, row := range rows {
		owners = append(owners, must.NotFail(row.Get("owner")))
	}
	require.ElementsMatch(t, []any{retained, unrelated}, owners)

	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "first_vector"}))
	query = must.NotFail(catalog.Query(ctx, &backends.QueryParams{}))
	rows, err = iterator.ConsumeValues(query.Iter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, unrelated, must.NotFail(rows[0].Get("owner")))
}

func testCompoundIndexValidation(t *testing.T, ctx context.Context, c *collection) {
	t.Helper()
	array := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	object := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	valid := object("_id", int32(1), "items", array(object("a", array(int32(1)), "b", int32(2))))
	invalid := object("_id", int32(2), "items", array(object("a", array(int32(1)), "b", array(int32(2)))))
	index := backends.IndexInfo{Name: "compound", Key: []backends.IndexKeyPair{{Field: "items.a"}, {Field: "items.b"}}}

	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{invalid}})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	var commandErr *handlererrors.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrCannotIndexParallelArrays, commandErr.Code())
	definitions, err := c.ListIndexes(ctx, nil)
	require.NoError(t, err)
	require.Len(t, definitions.Indexes, 1, "failed backfill must roll back the index definition")

	_, err = c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{int32(2)}})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)

	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{valid, invalid}})
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrCannotIndexParallelArrays, commandErr.Code())
	count, err := c.CountAll(ctx, nil)
	require.NoError(t, err)
	require.Zero(t, count.Count, "invalid batch must roll back the valid document")

	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{valid}})
	require.NoError(t, err)
	replacement := object("_id", int32(1), "items", must.NotFail(invalid.Get("items")))
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{replacement}})
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrCannotIndexParallelArrays, commandErr.Code())

	res, err := c.Query(ctx, &backends.QueryParams{})
	require.NoError(t, err)
	docs, err := iterator.ConsumeValues(res.Iter)
	require.NoError(t, err)
	require.Len(t, docs, 1)
	require.Equal(t, types.Equal, types.CompareForAggregation(valid, docs[0]))
}

func testGeoHistory(t *testing.T, ctx context.Context, c *collection) {
	array := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	object := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	index := backends.IndexInfo{Name: "geo_tag", Key: []backends.IndexKeyPair{{Field: "tag.child"}, {Field: "point", Sphere2D: true}}, PartialFilterExpression: object("active", true)}
	create := func() {
		t.Helper()
		_, err := c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
		require.NoError(t, err)
	}
	check := func(want bool) {
		t.Helper()
		listed, err := c.ListIndexes(ctx, &backends.ListIndexesParams{GeoHistory: true})
		require.NoError(t, err)
		require.Len(t, listed.Indexes, 2)
		require.Equal(t, want, listed.Indexes[1].GeoPrefixMultikey)
		public, err := c.ListIndexes(ctx, nil)
		require.NoError(t, err)
		require.False(t, public.Indexes[1].GeoPrefixMultikey)
	}
	create()
	doc := object("_id", "a", "active", true, "tag", array(object("child", int32(1))), "point", array(int32(1), int32(2)))
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc, doc}})
	require.Error(t, err)
	check(false)
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
	require.NoError(t, err)
	check(true)
	create()
	check(true)

	// A legacy definition contains no initialization marker. Startup must
	// recover its flag before the indexed array can disappear.
	def := must.NotFail(decodeIndex(must.NotFail(marshalIndex(index))))
	def.GeoHistory = false
	raw := must.NotFail(json.Marshal(def))
	id := must.NotFail((catalog{db: c.db, dialect: c.dialect}).collectionID(ctx, c.database, c.name))
	p := c.dialect.bind
	_, err = c.db.ExecContext(ctx, "UPDATE ferret_indexes SET definition = "+p(1)+" WHERE collection_id = "+p(2), c.dialect.binaryValue(raw), id)
	require.NoError(t, err)
	check(false)
	require.NoError(t, c.dialect.backfillIndexes(ctx, c.db))
	check(true)
	_, err = c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{"a"}})
	require.NoError(t, err)
	require.NoError(t, c.dialect.backfillIndexes(ctx, c.db))
	check(true)
}

func testSparsePlanning(t *testing.T, ctx context.Context, c *collection) {
	doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("_id", "a", "x", true), doc("_id", "b", "y", true)}})
	require.NoError(t, err)
	create := func(name string, hidden bool, fields ...string) {
		t.Helper()
		idx := backends.IndexInfo{Name: name, Sparse: true, Hidden: hidden}
		for _, f := range fields {
			idx.Key = append(idx.Key, backends.IndexKeyPair{Field: f})
		}
		_, err := c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{idx}})
		require.NoError(t, err)
	}
	create("compound", false, "x", "y")
	create("single", false, "x")
	create("hidden", true, "z")
	idx, err := c.preferredReadIndex(ctx, nil, doc("z", true), nil)
	require.NoError(t, err)
	require.Empty(t, idx.Name)
	id := must.NotFail((catalog{db: c.db, dialect: c.dialect}).collectionID(ctx, c.database, c.name))
	p := c.dialect.bind
	_, err = c.db.ExecContext(ctx, "UPDATE ferret_indexes SET equality_field=NULL WHERE collection_id="+p(1), id)
	require.NoError(t, err)
	require.NoError(t, c.dialect.backfillIndexes(ctx, c.db))
	idx, err = c.preferredReadIndex(ctx, nil, doc("x", true), nil)
	require.NoError(t, err)
	require.Equal(t, "single", idx.Name)
	q, args := c.autoMembershipCandidates("SELECT COUNT(*) FROM ferret_documents d WHERE d.collection_id="+p(1), []any{id}, idx)
	check := func(want int) {
		t.Helper()
		var n int
		require.NoError(t, c.db.QueryRowContext(ctx, q, args...).Scan(&n))
		require.Equal(t, want, n)
	}
	check(1)
	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{idx.Name}})
	require.NoError(t, err)
	check(2)
	create("single", false, "y")
	check(2)
}

func TestBSONRangeKeyOrder(t *testing.T) {
	doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	values := []any{doc(), doc("a", true), doc("a", false), doc("z", int32(1)), doc("a", ""), doc("a", "\x00"), doc("a", "a"), doc("a", "a\x00"), doc("a", types.Symbol("a")), doc("a", "a", "b", true), doc("a", arr("x", false)), doc("a", arr("x", true)), doc("a", doc("b", int64(-1))), doc("a", doc("b", float64(1))), arr(), arr(types.Null), arr("a"), arr("a", false), arr("a", true), arr("a\x00"), arr(arr("x")), arr(arr("y")), types.Binary{B: []byte{255}}, types.Binary{B: []byte{0, 1}}, types.Regex{Pattern: "a"}, types.Regex{Pattern: "a", Options: "i"}}
	for _, a := range values {
		for _, b := range values {
			order := bytes.Compare(bsonRangeKey(a, 0), bsonRangeKey(b, 0))
			if order != 0 {
				require.Equal(t, int(types.CompareForAggregation(a, b)), order, "%v vs %v", a, b)
			}
		}
	}
	// The numeric payload ties, so a later Boolean must not reverse the order.
	left := arr(int64(1<<53), true)
	right := arr(int64(1<<53+1), false)
	require.Equal(t, types.Less, types.CompareForAggregation(left, right))
	require.Equal(t, bsonRangeKey(left, 0), bsonRangeKey(right, 0))
}

func testIndexVisibility(t *testing.T, ctx context.Context, c *collection) {
	indexes := []backends.IndexInfo{
		{Name: "ordinary", Key: []backends.IndexKeyPair{{Field: "value"}}, Hidden: true},
		{Name: "sparse", Key: []backends.IndexKeyPair{{Field: "optional"}}, Sparse: true, Hidden: true},
		{Name: "hash", Key: []backends.IndexKeyPair{{Field: "tenant", Hashed: true}}, Hidden: true},
	}
	_, err := c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: indexes})
	require.NoError(t, err)
	id := must.NotFail((catalog{db: c.db, dialect: c.dialect}).collectionID(ctx, c.database, c.name))
	p := c.dialect.bind
	where := " WHERE collection_id = " + p(1) + " AND index_key = " + p(2)
	checkMarker := func(name string, visible bool) {
		t.Helper()
		key := sha256.Sum256([]byte(name))
		var field []byte
		require.NoError(t, c.db.QueryRowContext(ctx, "SELECT equality_field FROM ferret_indexes"+where, id, key[:]).Scan(&field))
		require.Equal(t, visible, len(field) > 0, name)
	}
	for _, index := range indexes {
		checkMarker(index.Name, false)
	}
	// Older catalogs exposed ordinary hidden indexes to the planner.
	key := sha256.Sum256([]byte("ordinary"))
	_, err = c.db.ExecContext(ctx, "UPDATE ferret_indexes SET equality_field = "+p(1)+" WHERE collection_id = "+p(2)+" AND index_key = "+p(3), []byte("value"), id, key[:])
	require.NoError(t, err)
	require.NoError(t, c.dialect.backfillIndexes(ctx, c.db))
	checkMarker("ordinary", false)
	doc := must.NotFail(types.NewDocument("_id", "during", "value", "data", "optional", "present", "tenant", "org"))
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
	require.NoError(t, err)
	for _, index := range indexes {
		key := sha256.Sum256([]byte(index.Name))
		var count int64
		require.NoError(t, c.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ferret_equality_keys"+where, id, key[:]).Scan(&count))
		require.Positive(t, count, index.Name)
		for _, hidden := range []bool{false, true} {
			change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: index.Name}, Hidden: &hidden}
			old, err := c.ModifyIndex(ctx, change)
			require.NoError(t, err)
			require.NotNil(t, old.Hidden)
			require.Equal(t, !hidden, *old.Hidden)
			checkMarker(index.Name, !hidden)
		}
	}
}

func TestCompoundHashCandidates(t *testing.T) {
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	index := backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "org.id"}, {Field: "zone"}, {Field: "value", Hashed: true}}}
	storage, _ := hashedEqualityIndex(nil, index)
	filter := doc("zone", types.Null, "$and", arr(
		doc("$or", arr(doc("org.id", int32(1)), doc("org.id", int32(2)))),
		doc("$or", arr(doc("value", "a"), doc("value", "b"))),
	))
	require.Nil(t, compoundHashCandidates(index, filter, 3))
	keys := compoundHashCandidates(index, filter, 4)
	require.Len(t, keys, 4)
	for _, id := range []float64{1, 2} {
		for _, value := range []string{"a", "b"} {
			// Missing zone must have the same key as an explicit null query.
			row := doc("org", doc("id", id), "value", value)
			hash, err := storage.hashedValue(row)
			require.NoError(t, err)
			tuple, err := storage.compoundHashKey(row, hash)
			require.NoError(t, err)
			require.Contains(t, keys, tuple)
		}
	}
	filter.Set("zone", doc("$in", arr("east", "west")))
	require.Nil(t, compoundHashCandidates(index, filter, 7))
	require.Len(t, compoundHashCandidates(index, filter, 8), 8)
	filter.Set("zone", doc("$ne", "west"))
	require.Nil(t, compoundHashCandidates(index, filter, 10))
}

// Two backend instances share SQL catalog rows but not counter state.
func testPeerIndexUsage(t *testing.T, ctx context.Context, db *sql.DB, dialect Dialect, database string) {
	reader := &collection{usage: &indexUsage{started: time.Now()}, db: db, dialect: dialect, database: database, name: "peer_usage"}
	writer := *reader
	writer.usage = &indexUsage{started: time.Now()}
	create := func(name string) {
		t.Helper()
		_, err := writer.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{Name: name, Key: []backends.IndexKeyPair{{Field: name}}}}})
		require.NoError(t, err)
	}
	query := func(field string, hint any) {
		t.Helper()
		res, err := reader.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument(field, "probe")), IndexHint: hint})
		require.NoError(t, err)
		res.Iter.Close()
	}
	check := func(id, a, b int64) {
		t.Helper()
		list, err := reader.IndexAccessStats(ctx)
		require.NoError(t, err)
		got := map[string]int64{}
		for _, entry := range list {
			got[entry.Index.Name] = entry.Ops
		}
		require.Equal(t, map[string]int64{"_id_": id, "a": a, "b": b}, got)
	}
	create("a")
	create("b")
	query("_id", nil)
	query("a", nil)
	query("b", "b")
	check(1, 1, 1)
	create("a")
	check(1, 1, 1)
	_, err := writer.SetIndexExpiration(ctx, backends.IndexExpiration{Name: "a", Seconds: 120})
	require.NoError(t, err)
	check(1, 0, 1)
	query("a", "a")
	check(1, 1, 1)
	_, err = writer.SetIndexExpiration(ctx, backends.IndexExpiration{Name: "a", Seconds: 120})
	require.NoError(t, err)
	query("a", nil)
	check(1, 1, 1)
	visible := false
	_, err = writer.ModifyIndex(ctx, backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "a"}, Hidden: &visible})
	require.NoError(t, err)
	check(1, 1, 1)
	// Hold a planned probe until after a peer replaces its index and the
	// reader has already counted a probe against the replacement.
	before := reader.usageGeneration()
	var delayed readPlan
	_, err = reader.listIndexesForPlan(ctx, nil, &delayed)
	require.NoError(t, err)
	delayed.add("b")
	_, err = writer.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{"b"}})
	require.NoError(t, err)
	create("b")
	query("b", nil)
	reader.recordUsage(before, delayed)
	check(1, 1, 1)

	// A statistics request can also be the first to observe the edit.
	before = reader.usageGeneration()
	delayed = readPlan{}
	_, err = reader.listIndexesForPlan(ctx, nil, &delayed)
	require.NoError(t, err)
	delayed.add("a")
	delayed.add("b")
	hidden := true
	_, err = writer.ModifyIndex(ctx, backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "a"}, Hidden: &hidden})
	require.NoError(t, err)
	check(1, 0, 1)
	reader.recordUsage(before, delayed)
	require.NotEqual(t, before, reader.usageGeneration())
	check(1, 0, 2)
	require.NoError(t, updateCatalog(ctx, db, dialect, func(cat catalog) error { return cat.dropCollection(ctx, database, writer.name) }))
	create("a")
	create("b")
	query("_id", nil)
	check(1, 0, 0)
	query("a", nil)
	rename := func(old, next string, drop bool) {
		t.Helper()
		require.NoError(t, updateCatalog(ctx, db, dialect, func(cat catalog) error {
			return cat.renameCollection(ctx, database, &backends.RenameCollectionParams{OldName: old, NewName: next, DropTarget: drop})
		}))
	}
	// The collection and secondary index must belong to the same plan
	// even when a peer reuses the namespace before accounting starts.
	var automatic, hinted readPlan
	filter := must.NotFail(types.NewDocument("a", "probe"))
	_, _, err = reader.readIndex(ctx, &automatic, nil, filter, nil, nil, nil, false)
	require.NoError(t, err)
	_, _, err = reader.readIndex(ctx, &hinted, "a", filter, nil, nil, nil, false)
	require.NoError(t, err)
	automatic.add("a")
	cold := *reader
	cold.usage = &indexUsage{started: time.Now()}
	rename(writer.name, "peer_moved", false)
	create("a")
	create("b")
	captured := cold.prepareUsage(ctx, &automatic, cold.usageGeneration())
	require.NotEmpty(t, hinted.identities["_id_"])
	require.Equal(t, hinted.identities["_id_"], automatic.identities["_id_"])
	require.Equal(t, hinted.identities["a"], automatic.identities["a"])
	cold.recordUsage(captured, automatic)
	for _, tc := range []struct {
		name string
		want int64
	}{{writer.name, 0}, {"peer_moved", 1}} {
		cold.name = tc.name
		stats, err := cold.IndexAccessStats(ctx)
		require.NoError(t, err)
		got := map[string]int64{}
		for _, entry := range stats {
			got[entry.Index.Name] = entry.Ops
		}
		require.Equal(t, map[string]int64{"_id_": 0, "a": tc.want, "b": 0}, got)
	}
	query("b", nil)
	check(0, 0, 1)
	reader.name = "peer_moved"
	query("a", nil)
	check(1, 2, 0)
	rename(reader.name, writer.name, true)
	reader.name = writer.name
	check(1, 2, 0)
	rename(writer.name, "peer_again", false)
	reader.name = "peer_again"
	query("b", nil)
	check(1, 2, 1)
}
