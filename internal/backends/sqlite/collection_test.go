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
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestCollectionDiscoveryErrors(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DatabaseName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	c := newCollection(r, dbName, "external")
	result, err := c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.Zero(t, result.Count)

	_, err = db.ExecContext(ctx, "CREATE TABLE external_table (_ferretdb_sjson BLOB NOT NULL) STRICT")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "INSERT INTO _ferretdb_collections (name, table_name, settings) VALUES (?, ?, ?)",
		"external", "external_table", "{invalid")
	require.NoError(t, err)

	_, err = c.Query(ctx, &backends.QueryParams{})
	require.Error(t, err)
	_, err = c.CountAll(ctx, &backends.CountAllParams{})
	require.Error(t, err)
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{})
	require.Error(t, err)
	dropped, err := r.CollectionDrop(ctx, dbName, "external")
	require.Error(t, err)
	require.False(t, dropped)

	_, err = db.ExecContext(ctx, "UPDATE _ferretdb_collections SET settings = ? WHERE name = ?", `{"storage":"jsonb"}`, "external")
	require.NoError(t, err)
	result, err = c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.Zero(t, result.Count)
}

func TestTimeSeriesMeasurementValidation(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 1, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)
	created, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
		DBName: dbName, Name: "measurements",
		TimeSeries: backends.TimeSeriesOptions{
			TimeField: "t", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1,
		},
	})
	require.NoError(t, err)
	require.True(t, created)

	c := newCollection(r, dbName, "measurements")
	valid := must.NotFail(types.NewDocument("_id", int32(1), "t", time.UnixMilli(-1).UTC()))
	for _, invalid := range []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(2))),
		must.NotFail(types.NewDocument("_id", int32(2), "t", int64(1700000000000))),
		must.NotFail(types.NewDocument("_id", int32(2), "t", types.Null)),
		must.NotFail(types.NewDocument("_id", int32(2), "t", must.NotFail(types.NewArray(time.UnixMilli(0).UTC())))),
	} {
		_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{valid, invalid}})
		var measurementErr *backends.InvalidTimeSeriesMeasurementError
		require.ErrorAs(t, err, &measurementErr)
		require.Equal(t, "'t' must be present and contain a valid BSON UTC datetime value", measurementErr.Error())

		count, err := c.CountAll(ctx, &backends.CountAllParams{})
		require.NoError(t, err)
		require.Zero(t, count.Count)
	}

	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		valid,
		must.NotFail(types.NewDocument("_id", int32(2), "t", time.UnixMilli(math.MinInt64).UTC())),
		must.NotFail(types.NewDocument("_id", int32(3), "t", time.UnixMilli(math.MaxInt64).UTC())),
	}})
	require.NoError(t, err)
	count, err := c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.EqualValues(t, 3, count.Count)
}

func TestTimeSeriesMeasurementRecordIDs(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)
	created, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
		DBName: dbName, Name: "measurements",
		TimeSeries: backends.TimeSeriesOptions{
			TimeField: "t", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1,
		},
	})
	require.NoError(t, err)
	require.True(t, created)

	c := newCollection(r, dbName, "measurements")
	date := time.UnixMilli(0).UTC()
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(7), "t", date, "value", "first")),
		must.NotFail(types.NewDocument("_id", int32(7), "t", date, "value", "second")),
	}})
	require.NoError(t, err)

	read := func() []*types.Document {
		t.Helper()
		q, err := c.Query(ctx, &backends.QueryParams{
			Filter: must.NotFail(types.NewDocument("_id", int32(7))),
		})
		require.NoError(t, err)
		defer q.Iter.Close()

		var docs []*types.Document
		for {
			_, doc, err := q.Iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				return docs
			}
			require.NoError(t, err)
			docs = append(docs, doc)
		}
	}

	docs := read()
	require.Len(t, docs, 2)
	require.NotZero(t, docs[0].RecordID())
	require.NotZero(t, docs[1].RecordID())
	require.NotEqual(t, docs[0].RecordID(), docs[1].RecordID())

	changed := docs[0].DeepCopy()
	changed.Set("value", "changed")
	updated, err := c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{changed}})
	require.NoError(t, err)
	require.EqualValues(t, 1, updated.Updated)
	for _, doc := range read() {
		if doc.RecordID() == changed.RecordID() {
			require.Equal(t, "changed", must.NotFail(doc.Get("value")))
		} else {
			require.Equal(t, must.NotFail(docs[1].Get("value")), must.NotFail(doc.Get("value")))
		}
	}

	deleted, err := c.DeleteAll(ctx, &backends.DeleteAllParams{RecordIDs: []int64{changed.RecordID()}})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.Deleted)
	remaining := read()
	require.Len(t, remaining, 1)
	require.Equal(t, docs[1].RecordID(), remaining[0].RecordID())
}

func TestTimeSeriesDefaultIndex(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)
	const name = "measurements"
	const metaField = `sensor"label`
	opts := backends.TimeSeriesOptions{
		TimeField: "measuredAt", MetaField: metaField, HasMetaField: true, Granularity: "seconds",
		BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1,
	}
	created, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
		DBName: dbName, Name: name, TimeSeries: opts,
	})
	require.NoError(t, err)
	require.True(t, created)

	c := newCollection(r, dbName, name)
	indexes, err := c.ListIndexes(ctx, &backends.ListIndexesParams{})
	require.NoError(t, err)
	require.Equal(t, []backends.IndexInfo{{
		Name: metaField + "_1_measuredAt_1", Key: []backends.IndexKeyPair{{Field: metaField}, {Field: "measuredAt"}},
	}}, indexes.Indexes)

	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(7), metaField, "A", "measuredAt", time.UnixMilli(-1).UTC())),
		must.NotFail(types.NewDocument("_id", int32(7), metaField, "A", "measuredAt", time.UnixMilli(10).UTC())),
		must.NotFail(types.NewDocument("_id", int32(7), metaField, "B", "measuredAt", time.UnixMilli(11).UTC())),
	}})
	require.NoError(t, err)

	filter := must.NotFail(types.NewDocument(metaField, "A", "measuredAt",
		must.NotFail(types.NewDocument("$gte", time.UnixMilli(0).UTC()))))
	query, err := c.Query(ctx, &backends.QueryParams{Filter: filter})
	require.NoError(t, err)
	docs, err := iterator.ConsumeValues[struct{}, *types.Document](query.Iter)
	require.NoError(t, err)
	require.Len(t, docs, 1)
	require.EqualValues(t, 10, must.NotFail(docs[0].Get("measuredAt")).(time.Time).UnixMilli())

	explain, err := c.Explain(ctx, &backends.ExplainParams{Filter: filter})
	require.NoError(t, err)
	plan := must.NotFail(explain.QueryPlanner.Get("Plan")).(*types.Array)
	var details []string
	for i := 0; i < plan.Len(); i++ {
		details = append(details, must.NotFail(plan.Get(i)).(string))
	}
	require.Contains(t, strings.Join(details, "\n"), metaField+"_1_measuredAt_1")

	// Check the physical compound index can seek a numeric date range within
	// an exact metadata key. Command filters may also need to include arrays.
	collection, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	db := r.DatabaseGetExisting(ctx, dbName)
	q := fmt.Sprintf("EXPLAIN QUERY PLAN SELECT %s FROM %q WHERE %s->%s = ? AND %s->>%s >= ?",
		metadata.RecordIDColumn, collection.TableName,
		metadata.DefaultColumn, metadata.JSONLabel(metaField),
		metadata.DefaultColumn, metadata.JSONLabel("measuredAt"))
	var id, parent, unused int
	var detail string
	require.NoError(t, db.QueryRowContext(ctx, q, `"A"`, int64(0)).Scan(&id, &parent, &unused, &detail))
	require.Contains(t, detail, "(<expr>=? AND <expr>>?)")

	opts.MetaField, opts.HasMetaField = "", false
	created, err = r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
		DBName: dbName, Name: "plain", TimeSeries: opts,
	})
	require.NoError(t, err)
	require.True(t, created)
	indexes, err = newCollection(r, dbName, "plain").ListIndexes(ctx, &backends.ListIndexesParams{})
	require.NoError(t, err)
	require.Empty(t, indexes.Indexes)
}

func TestCappedCollectionInsertAllQueryExplain(t *testing.T) {
	// remove this test
	// TODO https://github.com/FerretDB/FerretDB/issues/3181

	t.Parallel()

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	b, err := NewBackend(&NewBackendParams{URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100})
	require.NoError(t, err)
	t.Cleanup(b.Close)

	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)

	cName := testutil.CollectionName(t)
	err = db.CreateCollection(ctx, &backends.CreateCollectionParams{
		Name:       cName,
		CappedSize: 8192,
	})
	require.NoError(t, err)

	cappedColl, err := db.Collection(cName)
	require.NoError(t, err)

	insertDocs := []*types.Document{
		must.NotFail(types.NewDocument("_id", types.ObjectID{2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})),
		must.NotFail(types.NewDocument("_id", types.ObjectID{3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})),
		must.NotFail(types.NewDocument("_id", types.ObjectID{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})),
	}

	_, err = cappedColl.InsertAll(ctx, &backends.InsertAllParams{Docs: insertDocs})
	require.NoError(t, err)

	t.Run("CappedCollectionSort", func(t *testing.T) {
		t.Parallel()

		sort := must.NotFail(types.NewDocument("$natural", int64(1)))
		queryRes, err := cappedColl.Query(ctx, &backends.QueryParams{Sort: sort})
		require.NoError(t, err)

		docs, err := iterator.ConsumeValues[struct{}, *types.Document](queryRes.Iter)
		require.NoError(t, err)
		testutil.AssertEqualSlices(t, insertDocs, docs)
		for i, doc := range docs {
			assert.Equal(t, insertDocs[i].RecordID(), doc.RecordID())
			assert.NotZero(t, doc.RecordID())
		}

		for _, filter := range []*types.Document{nil, must.NotFail(types.NewDocument("_id", must.NotFail(insertDocs[2].Get("_id"))))} {
			res, err := cappedColl.Query(ctx, &backends.QueryParams{Sort: sort, Filter: filter, StartRecordID: docs[1].RecordID()})
			require.NoError(t, err)
			remaining, err := iterator.ConsumeValues(res.Iter)
			require.NoError(t, err)
			if filter == nil {
				testutil.AssertEqualSlices(t, insertDocs[1:], remaining)
			} else {
				testutil.AssertEqualSlices(t, insertDocs[2:], remaining)
			}
		}

		explainRes, err := cappedColl.Explain(ctx, &backends.ExplainParams{Sort: sort})
		require.NoError(t, err)
		assert.True(t, explainRes.SortPushdown)
	})
}

func TestQueryDistinctFieldPushdown(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	b, err := NewBackend(&NewBackendParams{
		URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100,
	})
	require.NoError(t, err)
	t.Cleanup(b.Close)

	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)
	coll, err := db.Collection(testutil.CollectionName(t))
	require.NoError(t, err)

	large := must.NotFail(types.NewArray())
	for i := 0; i < 100; i++ {
		large.Append(must.NotFail(types.NewDocument("unused", int64(i))))
	}
	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", "1", "swimlaneId", "s1", "archived", false, "payload", large)),
		must.NotFail(types.NewDocument("_id", "2", "swimlaneId", "s1", "archived", false, "payload", large)),
		must.NotFail(types.NewDocument("_id", "3", "swimlaneId", "s2", "archived", false, "payload", large)),
		must.NotFail(types.NewDocument("_id", "4", "swimlaneId", "s3", "archived", true, "payload", large)),
		must.NotFail(types.NewDocument("_id", "5", "archived", false, "payload", large)),
	}
	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)

	res, err := coll.Query(ctx, &backends.QueryParams{
		Filter:        must.NotFail(types.NewDocument("archived", false)),
		DecodeFields:  []string{"archived", "swimlaneId"},
		DistinctField: "swimlaneId",
	})
	require.NoError(t, err)
	actual, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
	require.NoError(t, err)
	require.Len(t, actual, 2, "SQLite must collapse duplicate keys before SJSON decoding")

	values := []string{
		must.NotFail(actual[0].Get("swimlaneId")).(string),
		must.NotFail(actual[1].Get("swimlaneId")).(string),
	}
	assert.ElementsMatch(t, []string{"s1", "s2"}, values)
	for _, doc := range actual {
		assert.False(t, doc.Has("payload"), "unconsumed fields must not cross the SQLite iterator")
		assert.Equal(t, false, must.NotFail(doc.Get("archived")))
	}
}

func TestQueryNumericTypeNorRangePushdown(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName, collectionName := testutil.DatabaseName(t), testutil.CollectionName(t)
	sqlDB, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	_, err = r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.NoError(t, r.IndexesCreate(ctx, dbName, collectionName, []metadata.IndexInfo{{
		Name: "boardId_1_sort_1",
		Key:  []metadata.IndexKeyPair{{Field: "boardId"}, {Field: "sort"}},
	}}))
	coll := newCollection(r, dbName, collectionName)

	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", "nan", "sort", math.NaN())),
		must.NotFail(types.NewDocument("_id", "finite-double", "sort", float64(1.5))),
		must.NotFail(types.NewDocument("_id", "finite-int", "sort", int32(2))),
		must.NotFail(types.NewDocument("_id", "string", "sort", "NaN")),
		must.NotFail(types.NewDocument("_id", "missing")),
		must.NotFail(types.NewDocument("_id", "array", "sort", must.NotFail(types.NewArray(int32(3))))),
	}
	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)

	max := 1.7976931348623157e308
	filter := must.NotFail(types.NewDocument(
		"sort", must.NotFail(types.NewDocument("$type", "number")),
		"$nor", must.NotFail(types.NewArray(must.NotFail(types.NewDocument(
			"sort", must.NotFail(types.NewDocument("$gte", -max, "$lte", max)),
		)))),
	))
	res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
	require.NoError(t, err)
	actual, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
	require.NoError(t, err)

	ids := make([]string, 0, len(actual))
	for _, doc := range actual {
		ids = append(ids, must.NotFail(doc.Get("_id")).(string))
	}
	assert.ElementsMatch(t, []string{"nan", "string", "array"}, ids,
		"non-finite numbers and safe string/array supersets remain; finite scalars and missing fields are pruned")
	collectionMetadata, err := r.CollectionGet(ctx, dbName, collectionName)
	require.NoError(t, err)
	indexName, _ := preferredNumericRangeIndex(collectionMetadata.TableName, collectionMetadata.Settings.Indexes, filter)
	var physicalIndex string
	require.NoError(t, sqlDB.QueryRowContext(ctx,
		"SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?", indexName).Scan(&physicalIndex))
	assert.Equal(t, indexName, physicalIndex, "the eligible query creates its private scalar access path")
}

func TestQueryExistsPushdown(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	b, err := NewBackend(&NewBackendParams{
		URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100,
	})
	require.NoError(t, err)
	t.Cleanup(b.Close)
	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)
	coll, err := db.Collection(testutil.CollectionName(t))
	require.NoError(t, err)
	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "missing")),
		must.NotFail(types.NewDocument("_id", "null", "archived", types.Null)),
		must.NotFail(types.NewDocument("_id", "false", "archived", false)),
	}})
	require.NoError(t, err)

	queryIDs := func(exists bool) []string {
		filter := must.NotFail(types.NewDocument(
			"archived", must.NotFail(types.NewDocument("$exists", exists)),
		))
		res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)
		docs, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
		require.NoError(t, err)
		ids := make([]string, 0, len(docs))
		for _, doc := range docs {
			ids = append(ids, must.NotFail(doc.Get("_id")).(string))
		}
		return ids
	}

	assert.Equal(t, []string{"missing"}, queryIDs(false), "explicit null exists and must not match $exists:false")
	assert.ElementsMatch(t, []string{"null", "false"}, queryIDs(true))
}

// TestQueryOrPushdown verifies end-to-end that a top-level $or is pushed down
// CORRECTLY, which for an OR means one thing above all: NOTHING THAT MATCHES IS
// LOST. Every other pushdown narrows, and the Go filter removes whatever extra
// the SQL let through; an OR that drops a branch removes rows the Go filter
// never sees. Query applies ONLY the pushdown WHERE, so what comes back here is
// exactly what the clause selected.
func TestQueryOrPushdown(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	b, err := NewBackend(&NewBackendParams{URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100})
	require.NoError(t, err)
	t.Cleanup(b.Close)

	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)

	cName := testutil.CollectionName(t)
	coll, err := db.Collection(cName)
	require.NoError(t, err)

	// Three documents, each matching a different branch, and one matching none.
	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", "public-board", "permission", "public", "owner", "ann")),
		must.NotFail(types.NewDocument("_id", "anns-board", "permission", "private", "owner", "ann")),
		must.NotFail(types.NewDocument("_id", "bobs-board", "permission", "private", "owner", "bob")),
	}

	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)

	// The shape this exists for: the selective terms are inside the $or.
	filter := must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
		must.NotFail(types.NewDocument("permission", "public")),
		must.NotFail(types.NewDocument("owner", "ann")),
	))))

	res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
	require.NoError(t, err)

	got := map[string]struct{}{}

	for {
		_, doc, err := res.Iter.Next()
		if err != nil {
			break
		}

		id, _ := must.NotFail(doc.Get("_id")).(string)
		got[id] = struct{}{}
	}

	res.Iter.Close()

	// BOTH branches' matches come back. If either were dropped, one of these is
	// missing and the query silently returns fewer boards than the user has.
	assert.Contains(t, got, "public-board", "the permission branch must not be lost")
	assert.Contains(t, got, "anns-board", "the owner branch must not be lost")

	// And the clause really narrowed: a document matching NEITHER branch is not
	// returned, which is what makes this worth pushing down at all.
	assert.NotContains(t, got, "bobs-board", "the clause must exclude non-matches")

	explainRes, err := coll.Explain(ctx, &backends.ExplainParams{Filter: filter})
	require.NoError(t, err)
	assert.True(t, explainRes.FilterPushdown, "the $or must be reported as pushed down")
}

func TestQueryOrWithDottedArrayPaths(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	b, err := NewBackend(&NewBackendParams{
		URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100,
	})
	require.NoError(t, err)
	t.Cleanup(b.Close)
	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)
	coll, err := db.Collection(testutil.CollectionName(t))
	require.NoError(t, err)

	tokens := must.NotFail(types.NewArray(must.NotFail(types.NewDocument("hashedToken", "wanted"))))
	resume := must.NotFail(types.NewDocument("loginTokens", tokens))
	services := must.NotFail(types.NewDocument("resume", resume))
	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "matching", "services", services)),
		must.NotFail(types.NewDocument("_id", "other")),
	}})
	require.NoError(t, err)

	filter := must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
		must.NotFail(types.NewDocument("services.resume.loginTokens.hashedToken", "wanted")),
		must.NotFail(types.NewDocument("services.resume.loginTokens.token", "missing")),
	))))
	res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
	require.NoError(t, err)
	docs, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
	require.NoError(t, err)
	require.Len(t, docs, 2, "an unpushed OR must leave every candidate for the authoritative filter")

	explainRes, err := coll.Explain(ctx, &backends.ExplainParams{Filter: filter})
	require.NoError(t, err)
	assert.False(t, explainRes.FilterPushdown)
}

// TestQueryDottedPathThroughArray verifies that a pushed-down dotted path is a
// superset of MongoDB's match: a document whose path runs through an array of
// documents is still a candidate, and one with a different value is not.
func TestQueryDottedPathThroughArray(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	b, err := NewBackend(&NewBackendParams{
		URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100,
	})
	require.NoError(t, err)
	t.Cleanup(b.Close)
	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)
	coll, err := db.Collection(testutil.CollectionName(t))
	require.NoError(t, err)

	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "object", "meta", must.NotFail(types.NewDocument("cardId", "C")))),
		must.NotFail(types.NewDocument("_id", "array", "meta", must.NotFail(types.NewArray(
			must.NotFail(types.NewDocument("cardId", "C")),
		)))),
		must.NotFail(types.NewDocument("_id", "other", "meta", must.NotFail(types.NewDocument("cardId", "D")))),
	}})
	require.NoError(t, err)

	for name, filter := range map[string]*types.Document{
		"Equality": must.NotFail(types.NewDocument("meta.cardId", "C")),
		"In": must.NotFail(types.NewDocument("meta.cardId",
			must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("C", "X")))))),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
			require.NoError(t, err)
			docs, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
			require.NoError(t, err)

			var ids []string
			for _, doc := range docs {
				ids = append(ids, must.NotFail(doc.Get("_id")).(string))
			}

			assert.ElementsMatch(t, []string{"object", "array"}, ids,
				"the array row must stay a candidate and the other value must not")

			explainRes, err := coll.Explain(ctx, &backends.ExplainParams{Filter: filter})
			require.NoError(t, err)
			assert.True(t, explainRes.FilterPushdown)
		})
	}
}

// TestQueryElemMatchPushdown verifies that all pushed predicates are applied to
// one array element. A document with the requested values split across two
// elements must not pass the SQLite WHERE clause.
func TestQueryElemMatchPushdown(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)

	b, err := NewBackend(&NewBackendParams{
		URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100,
	})
	require.NoError(t, err)
	t.Cleanup(b.Close)

	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)
	coll, err := db.Collection(testutil.CollectionName(t))
	require.NoError(t, err)

	docs := []*types.Document{
		must.NotFail(types.NewDocument(
			"_id", "same-element",
			"members", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("userId", "u1", "isActive", true)),
			)),
		)),
		must.NotFail(types.NewDocument(
			"_id", "split-elements",
			"members", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("userId", "u1", "isActive", false)),
				must.NotFail(types.NewDocument("userId", "u2", "isActive", true)),
			)),
		)),
	}

	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)

	filter := must.NotFail(types.NewDocument(
		"members", must.NotFail(types.NewDocument(
			"$elemMatch", must.NotFail(types.NewDocument("userId", "u1", "isActive", true)),
		)),
	))
	res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
	require.NoError(t, err)
	defer res.Iter.Close()

	var ids []string
	for {
		_, doc, nextErr := res.Iter.Next()
		if nextErr != nil {
			break
		}
		ids = append(ids, must.NotFail(doc.Get("_id")).(string))
	}

	assert.Equal(t, []string{"same-element"}, ids)

	explainRes, err := coll.Explain(ctx, &backends.ExplainParams{Filter: filter})
	require.NoError(t, err)
	assert.True(t, explainRes.FilterPushdown)
}

// TestQueryRangePushdownDates verifies end-to-end that a date range filter is
// pushed down to SQLite CORRECTLY: the collection's Query applies ONLY the
// pushdown WHERE (the Go filter runs later in the handler), so its result set is
// exactly what the pushed clause selects. It confirms `->>` extracts sjson's
// millis-encoded date and compares it numerically, and that the clause is a
// correct SUPERSET — a real in-range match is always returned, while
// null/missing/out-of-range dates are excluded (a "filter by date").
func TestQueryRangePushdownDates(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	b, err := NewBackend(&NewBackendParams{URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100})
	require.NoError(t, err)
	t.Cleanup(b.Close)

	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)

	cName := testutil.CollectionName(t)
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: cName}))

	coll, err := db.Collection(cName)
	require.NoError(t, err)

	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "past", "dueAt", base.Add(-time.Hour))),
		must.NotFail(types.NewDocument("_id", "future", "dueAt", base.Add(time.Hour))),
		must.NotFail(types.NewDocument("_id", "nulldate", "dueAt", types.Null)),
		must.NotFail(types.NewDocument("_id", "nodate")),
	}})
	require.NoError(t, err)

	queryIDs := func(filter *types.Document) map[string]bool {
		res, err := coll.Query(ctx, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)

		docs, err := iterator.ConsumeValues[struct{}, *types.Document](res.Iter)
		require.NoError(t, err)

		ids := map[string]bool{}
		for _, d := range docs {
			id, _ := d.Get("_id")
			ids[id.(string)] = true
		}

		return ids
	}

	t.Run("Overdue_lte", func(t *testing.T) {
		t.Parallel()

		// {dueAt: {$lte: base}} — an "overdue" filter once past is our reference.
		ids := queryIDs(must.NotFail(types.NewDocument("dueAt",
			must.NotFail(types.NewDocument("$lte", base)))))

		assert.True(t, ids["past"], "a real overdue date must be returned (superset)")
		assert.False(t, ids["future"], "a later date must be pruned")
		assert.False(t, ids["nulldate"], "a null due date must be pruned")
		assert.False(t, ids["nodate"], "a missing due date must be pruned")
	})

	t.Run("Upcoming_gte", func(t *testing.T) {
		t.Parallel()

		ids := queryIDs(must.NotFail(types.NewDocument("dueAt",
			must.NotFail(types.NewDocument("$gte", base)))))

		assert.True(t, ids["future"], "a real later date must be returned (superset)")
		assert.False(t, ids["past"], "an earlier date must be pruned")
		assert.False(t, ids["nulldate"])
		assert.False(t, ids["nodate"])
	})

	t.Run("FilterPushdownReported", func(t *testing.T) {
		t.Parallel()

		explainRes, err := coll.Explain(ctx, &backends.ExplainParams{
			Filter: must.NotFail(types.NewDocument("dueAt",
				must.NotFail(types.NewDocument("$lte", base)))),
		})
		require.NoError(t, err)
		assert.True(t, explainRes.FilterPushdown, "the date range must be pushed down")
	})
}

func TestCountAll(t *testing.T) {
	t.Parallel()

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	b, err := NewBackend(&NewBackendParams{URI: testutil.TestSQLiteURI(t, ""), L: testutil.Logger(t), P: sp, BatchSize: 100})
	require.NoError(t, err)
	t.Cleanup(b.Close)

	db, err := b.Database(testutil.DatabaseName(t))
	require.NoError(t, err)

	coll, err := db.Collection(testutil.CollectionName(t))
	require.NoError(t, err)

	// Negative: a collection (and database) that does not exist has none.
	res, err := coll.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	assert.Equal(t, int64(0), res.Count)

	docs := make([]*types.Document, 1234)
	for i := range docs {
		docs[i] = must.NotFail(types.NewDocument("_id", int32(i), "v", "x"))
	}

	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)

	res, err = coll.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	assert.Equal(t, int64(1234), res.Count, "exact, not an estimate")

	_, err = coll.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{int32(0), int32(1)}})
	require.NoError(t, err)

	res, err = coll.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	assert.Equal(t, int64(1232), res.Count, "and current after a delete")
}

func TestCompoundHashedIndexSearchPlan(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName, collectionName := testutil.DatabaseName(t), testutil.CollectionName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	require.NoError(t, r.IndexesCreate(ctx, dbName, collectionName, []metadata.IndexInfo{{
		Name: "tenant_hash", Key: []metadata.IndexKeyPair{{Field: "tenant"}, {Field: "value", Hashed: true}},
	}}))
	meta, err := r.CollectionGet(ctx, dbName, collectionName)
	require.NoError(t, err)
	tenant := must.NotFail(types.NewDocument("tenant", must.NotFail(types.NewDocument("$eq", "acme"))))
	value := must.NotFail(types.NewDocument("value", 7.9))
	filter := must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(tenant,
		must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(value))))))))
	orFilter := must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
		must.NotFail(types.NewDocument("tenant", "org", "value", 7.1)),
		must.NotFail(types.NewDocument("tenant", "other", "value", 8.9)),
	))))
	orCondition, orArgs, orIndex, orFields := hashedCandidates(meta, orFilter, "")
	require.Equal(t, []string{"tenant", "value"}, orFields)
	require.Len(t, orArgs, 4)
	q := fmt.Sprintf("EXPLAIN QUERY PLAN SELECT %s FROM %q INDEXED BY %q WHERE %s",
		metadata.DefaultColumn, meta.TableName, orIndex, orCondition)
	var id, parent, unused int
	var detail string
	require.NoError(t, db.QueryRowContext(ctx, q, orArgs...).Scan(&id, &parent, &unused, &detail))
	require.Contains(t, detail, "(<expr>=? AND <expr>=?)")
	condition, args, index, fields := hashedCandidates(meta, filter, "")
	require.Equal(t, []any{`"acme"`, int64(9174449368162552349)}, args)
	require.Equal(t, []string{"tenant", "value"}, fields)
	q = fmt.Sprintf("EXPLAIN QUERY PLAN SELECT %s FROM %q INDEXED BY %q WHERE %s",
		metadata.DefaultColumn, meta.TableName, index, condition)
	require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&id, &parent, &unused, &detail))
	require.Contains(t, detail, "SEARCH")
	require.Contains(t, detail, "(<expr>=? AND <expr>=?)")

	tenants := must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("acme", "other"))))
	condition, args, index, _ = hashedCandidates(meta, must.NotFail(types.NewDocument("tenant", tenants, "value", 7.9)), "")
	require.Equal(t, []any{`"acme"`, `"other"`, int64(9174449368162552349)}, args)
	q = fmt.Sprintf("EXPLAIN QUERY PLAN SELECT %s FROM %q INDEXED BY %q WHERE %s",
		metadata.DefaultColumn, meta.TableName, index, condition)
	require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&id, &parent, &unused, &detail))
	require.Contains(t, detail, "SEARCH")
	require.Contains(t, detail, "(<expr>=? AND <expr>=?)")

	condition, args, index, _ = hashedCandidates(meta, must.NotFail(types.NewDocument("tenant", types.Null, "value", 7.9)), "")
	require.Equal(t, []any{"null", int64(9174449368162552349)}, args)
	q = fmt.Sprintf("EXPLAIN QUERY PLAN SELECT %s FROM %q INDEXED BY %q WHERE %s",
		metadata.DefaultColumn, meta.TableName, index, condition)
	rows, err := db.QueryContext(ctx, q, args...)
	require.NoError(t, err)
	defer rows.Close()
	var searches int
	for rows.Next() {
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		if strings.Contains(detail, "SEARCH") {
			require.Contains(t, detail, "(<expr>=? AND <expr>=?)")
			searches++
		}
	}
	require.NoError(t, rows.Err())
	require.Equal(t, 2, searches)

	condition, args, index, _ = hashedCandidates(meta, must.NotFail(types.NewDocument("tenant", int64(9223372036854774784), "value", 7.9)), "")
	require.Equal(t, []any{"9223372036854774784", "9223372036854775000", int64(9174449368162552349)}, args)
	q = fmt.Sprintf("EXPLAIN QUERY PLAN SELECT %s FROM %q INDEXED BY %q WHERE %s",
		metadata.DefaultColumn, meta.TableName, index, condition)
	require.NoError(t, db.QueryRowContext(ctx, q, args...).Scan(&id, &parent, &unused, &detail))
	// The schema branch keeps equal Decimal128 prefixes in the candidate
	// set even though the ordinary prefix payload is a JSON string.
	require.Contains(t, condition, "->>'t' = 'decimal'")
	require.Contains(t, detail, "USING INDEX "+index)
}

func TestDeleteWithStaleTTLIndex(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DatabaseName(t)
	_, err = r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: dbName, Name: "events"})
	require.NoError(t, err)
	c := newCollection(r, dbName, "events")

	seconds := int32(0)
	index := backends.IndexInfo{Name: "expires", Key: []backends.IndexKeyPair{{Field: "expires"}}, ExpireAfterSeconds: &seconds}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)
	doc := must.NotFail(types.NewDocument("_id", "event", "expires", time.Now().Add(-time.Hour)))
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
	require.NoError(t, err)
	_, err = backends.SetIndexExpiration(ctx, c, backends.IndexExpiration{Name: index.Name, Seconds: 7200})
	require.NoError(t, err)

	result, err := c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{"event"}, TTLIndex: &index})
	require.NoError(t, err)
	require.Zero(t, result.Deleted)
	count, err := c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count.Count)

	_, err = backends.SetIndexExpiration(ctx, c, backends.IndexExpiration{Name: index.Name, Seconds: 0})
	require.NoError(t, err)
	past, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	expired := must.NotFail(types.NewDocument("_id", "removed", "expires", past, "policy", "short"))
	moved := must.NotFail(types.NewDocument("_id", "moved", "expires", past, "policy", "short"))
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{expired, moved}})
	require.NoError(t, err)

	doc = must.NotFail(types.NewDocument("_id", "event", "expires", future, "policy", "short"))
	moved = must.NotFail(types.NewDocument("_id", "moved", "expires", past, "policy", "long"))
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc, moved}})
	require.NoError(t, err)
	cutoff := time.Now()
	result, err = c.DeleteAll(ctx, &backends.DeleteAllParams{
		IDs: []any{"event", "removed", "moved"}, TTLIndex: &index,
		TTLMatch: func(current *types.Document) (bool, error) {
			return must.NotFail(current.Get("policy")) == "short" &&
				!must.NotFail(current.Get("expires")).(time.Time).After(cutoff), nil
		},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.Deleted)
	require.Equal(t, []any{"removed"}, result.DeletedIDs)
	count, err = c.CountAll(ctx, &backends.CountAllParams{})
	require.NoError(t, err)
	require.EqualValues(t, 2, count.Count)
}

func TestUniqueConversionRestart(t *testing.T) {
	collation := must.NotFail(types.NewDocument("locale", "en", "strength", int32(2)))
	for name, index := range map[string]backends.IndexInfo{
		"ordinary":         {},
		"partial":          {PartialFilterExpression: must.NotFail(types.NewDocument("active", true))},
		"collated":         {Collation: collation},
		"collated_sparse":  {Collation: collation, Sparse: true},
		"collated_partial": {Collation: collation, PartialFilterExpression: must.NotFail(types.NewDocument("state", "Active"))},
	} {
		t.Run(name, func(t *testing.T) { testUniqueConversionRestart(t, index) })
	}
}

func testUniqueConversionRestart(t *testing.T, index backends.IndexInfo) {
	ctx := testutil.Ctx(t)
	uri := "file:" + t.TempDir() + "/"
	dbName := testutil.DatabaseName(t)
	sp := must.NotFail(state.NewProvider(""))
	open := func() *metadata.Registry {
		t.Helper()
		r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		return r
	}
	r := open()
	defer func() { r.Close() }()
	_, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: dbName, Name: "items"})
	require.NoError(t, err)
	c := newCollection(r, dbName, "items")
	index.Name = "candidate"
	index.Key = []backends.IndexKeyPair{{Field: "value"}}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)
	insert := func(id string) error {
		value := "same"
		if index.Collation != nil && id == "second" {
			value = "SAME"
		}
		doc := must.NotFail(types.NewDocument("_id", id, "value", value, "active", true, "state", "ACTIVE"))
		_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
		return err
	}
	require.NoError(t, insert("first"))
	enabled := true
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: index.Name}, PrepareUnique: &enabled}
	for _, unique := range []bool{false, true} {
		if unique {
			change.PrepareUnique = nil
			change.Unique = true
		}
		_, err = backends.ModifyIndex(ctx, c, change)
		require.NoError(t, err)
		r.Close()
		r = open()
		c = newCollection(r, dbName, "items")
		indexes, err := c.ListIndexes(ctx, &backends.ListIndexesParams{})
		require.NoError(t, err)
		index.Unique = unique
		index.PrepareUnique = !unique
		require.Contains(t, indexes.Indexes, index)
		if index.Sparse {
			doc := must.NotFail(types.NewDocument("_id", unique))
			_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
			require.NoError(t, err)
		}
		if index.PartialFilterExpression != nil {
			doc := must.NotFail(types.NewDocument("_id", unique, "value", "same", "active", false))
			_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
			require.NoError(t, err)
		}
		require.True(t, backends.ErrorCodeIs(insert("second"), backends.ErrorCodeInsertDuplicateID))
	}
	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{index.Name}})
	require.NoError(t, err)
	require.NoError(t, insert("second"))
}
