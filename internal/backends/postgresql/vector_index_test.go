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
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/testbackend"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestNativeVectorIndex(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_POSTGRESQL_URL")
	if baseURI == "" {
		t.Skip("requires a PostgreSQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, baseURI)
	sql, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer sql.Close(ctx)
	var enabled bool
	require.NoError(t, sql.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_extension WHERE extname = 'vector')").Scan(&enabled))
	if !enabled {
		t.Skip("requires pgvector enabled in the test database template")
	}

	r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(r.Close)
	_, err = r.DatabaseGetOrCreate(ctx, "native_vectors")
	require.NoError(t, err)
	create := func() string {
		t.Helper()
		_, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: "native_vectors", Name: "items"})
		require.NoError(t, err)
		info, err := r.CollectionGet(ctx, "native_vectors", "items")
		require.NoError(t, err)
		return info.UUID
	}
	owner := create()
	source := newCollection(r, "native_vectors", "items")
	indexed := source.(backends.VectorIndexCollection)
	collect := func(spec backends.VectorIndexSpec, query []float64, count int, filter backends.VectorCandidateFilter) ([]*types.Document, error) {
		var docs []*types.Document
		err := indexed.VectorCandidates(ctx, spec, query, count, filter, func(doc *types.Document) error { docs = append(docs, doc); return nil })
		return docs, err
	}
	doc := func(id string, value any) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "model", must.NotFail(types.NewDocument("embedding", value))))
	}
	embedding := func(values ...any) *types.Array { return must.NotFail(types.NewArray(values...)) }
	_, err = source.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		doc("first", embedding(float64(1.1), int32(0))),
		doc("second", embedding(int32(2), int32(0))),
		doc("short", embedding(int32(1))),
		doc("invalid", embedding(int32(1), "bad")),
		doc("overflow", embedding(float64(1e100), int32(0))),
	}})
	require.NoError(t, err)

	for _, tc := range []struct {
		metric, closest string
	}{
		{"euclidean", "first"},
		{"dotProduct", "second"},
		{"cosine", "first"},
	} {
		spec := backends.VectorIndexSpec{
			ID: "test", Owner: owner, Path: "model.embedding", Metric: tc.metric, Dimensions: 2,
		}
		require.NoError(t, indexed.CreateVectorIndex(ctx, spec))
		require.True(t, must.NotFail(indexed.VectorIndexReady(ctx, spec)))
		// A failed ranker must stop immediately and leave the next query usable.
		stop := errors.New("stop ranking")
		for _, filter := range []backends.VectorCandidateFilter{nil, func(*types.Document) (bool, error) { return true, nil }} {
			calls := 0
			err := indexed.VectorCandidates(ctx, spec, []float64{1, 0}, 2, filter, func(*types.Document) error {
				calls++
				return stop
			})
			require.ErrorIs(t, err, stop)
			require.Equal(t, 1, calls)
		}
		hits, err := collect(spec, []float64{1, 0}, 2, nil)
		require.NoError(t, err)
		require.Len(t, hits, 2)
		if tc.metric != "cosine" {
			require.Equal(t, tc.closest, must.NotFail(hits[0].Get("_id")))
		}
		c := collection{r: r, dbName: "native_vectors", name: "items"}
		_, physical, err := c.vectorIndex(ctx, spec)
		require.NoError(t, err)
		_, err = sql.Exec(ctx, "SET enable_seqscan = off")
		require.NoError(t, err)
		rows, err := sql.Query(ctx, "EXPLAIN "+physical.orderedCandidatesSQL()+" LIMIT $2", "[1,0]", 2)
		require.NoError(t, err)
		plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, err)
		require.Contains(t, strings.Join(plan, "\n"), "Index Scan using "+physical.name)

		if tc.metric == "dotProduct" {
			hits, err := collect(spec, []float64{1, 0}, 1, func(doc *types.Document) (bool, error) {
				return must.NotFail(doc.Get("_id")) == "first", nil
			})
			require.NoError(t, err)
			require.Len(t, hits, 1)
			require.Equal(t, "first", must.NotFail(hits[0].Get("_id")))

			rows, err := sql.Query(ctx, "EXPLAIN DECLARE candidate_plan NO SCROLL CURSOR FOR "+physical.orderedCandidatesSQL(), "[1,0]")
			require.NoError(t, err)
			plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
			require.NoError(t, err)
			require.Contains(t, strings.Join(plan, "\n"), "Index Scan using "+physical.name)
		}

		if tc.metric == "euclidean" {
			_, err = source.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc("second", embedding(int32(1), int32(0)))}})
			require.NoError(t, err)
			hits, err := collect(spec, []float64{1, 0}, 1, nil)
			require.NoError(t, err)
			require.Len(t, hits, 1)
			require.Equal(t, "second", must.NotFail(hits[0].Get("_id")))
			_, err = source.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc("second", embedding(int32(2), int32(0)))}})
			require.NoError(t, err)
		}
		require.NoError(t, indexed.DropVectorIndex(ctx, spec))
		require.False(t, must.NotFail(indexed.VectorIndexReady(ctx, spec)))
		_, err = collect(spec, []float64{1, 0}, 2, nil)
		require.ErrorContains(t, err, "native vector index does not exist")
	}
	binarySpec := backends.VectorIndexSpec{
		ID: "binary", Owner: owner, Path: "model.embedding", Metric: "dotProduct", Dimensions: 2,
	}
	require.NoError(t, indexed.CreateVectorIndex(ctx, binarySpec))
	_, err = source.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		doc("int8", types.Binary{Subtype: types.BinaryVector, B: []byte{3, 0, 0xfe, 3}}),
		doc("packed", types.Binary{Subtype: types.BinaryVector, B: []byte{16, 6, 0x40}}),
		doc("bad-subtype", types.Binary{Subtype: types.BinaryGeneric, B: []byte{3, 0, 127, 127}}),
		doc("bad-padding", types.Binary{Subtype: types.BinaryVector, B: []byte{3, 7, 127, 127}}),
		doc("infinity", types.Binary{Subtype: types.BinaryVector, B: []byte{39, 0, 0, 0, 0x80, 0x7f, 0, 0, 0, 0}}),
	}})
	require.NoError(t, err)
	hits, err := collect(binarySpec, []float64{-1, 1}, 10, nil)
	require.NoError(t, err)
	var ids []any
	for _, hit := range hits {
		ids = append(ids, must.NotFail(hit.Get("_id")))
	}
	require.Equal(t, []any{"int8", "packed", "first", "second"}, ids)
	require.NoError(t, indexed.DropVectorIndex(ctx, binarySpec))

	// An index created before binary support continues to use its original expression.
	c := collection{r: r, dbName: "native_vectors", name: "items"}
	_, physical, err := c.vectorIndex(ctx, binarySpec)
	require.NoError(t, err)
	legacyFunction := pgx.Identifier{"native_vectors", backends.ReservedPrefix + "vector_array"}.Sanitize()
	_, err = sql.Exec(ctx, fmt.Sprintf(`CREATE FUNCTION %s(value jsonb, dimensions integer) RETURNS %s
		LANGUAGE sql IMMUTABLE STRICT AS $$
		SELECT CASE WHEN value IN ('[1.1, 0]'::jsonb, '[2, 0]'::jsonb) THEN value::text::%s END
		$$`, legacyFunction, physical.dataType, physical.dataType))
	require.NoError(t, err)
	_, err = sql.Exec(ctx, fmt.Sprintf("CREATE INDEX %s ON %s USING hnsw (%s %s) WHERE %s IS NOT NULL",
		pgx.Identifier{physical.name}.Sanitize(), physical.table, physical.legacyExpression, physical.opClass, physical.legacyExpression))
	require.NoError(t, err)
	hits, err = collect(binarySpec, []float64{1, 0}, 10, nil)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Equal(t, "second", must.NotFail(hits[0].Get("_id")))
	require.NoError(t, indexed.DropVectorIndex(ctx, binarySpec))

	// The match is outside the initial HNSW window and a single FETCH batch.
	closer := make([]*types.Document, 130)
	for i := range closer {
		closer[i] = doc(fmt.Sprintf("closer-%03d", i), embedding(int32(100+i), int32(0)))
	}
	_, err = source.InsertAll(ctx, &backends.InsertAllParams{Docs: closer})
	require.NoError(t, err)
	scanSpec := backends.VectorIndexSpec{
		ID: "iterative", Owner: owner, Path: "model.embedding", Metric: "euclidean", Dimensions: 2,
	}
	require.NoError(t, indexed.CreateVectorIndex(ctx, scanSpec))
	seen := 0
	hits, err = collect(scanSpec, []float64{0, 0}, 1, func(candidate *types.Document) (bool, error) {
		seen++
		return must.NotFail(candidate.Get("_id")) == "closer-129", nil
	})
	require.NoError(t, err)
	require.Greater(t, seen, 64)
	require.Len(t, hits, 1)
	require.Equal(t, "closer-129", must.NotFail(hits[0].Get("_id")))

	_, err = r.CollectionDrop(ctx, "native_vectors", "items")
	require.NoError(t, err)
	require.NotEqual(t, owner, create())
	err = indexed.CreateVectorIndex(ctx, backends.VectorIndexSpec{
		ID: "test", Owner: owner, Path: "model.embedding", Metric: "cosine", Dimensions: 2,
	})
	require.ErrorContains(t, err, "incarnation changed")
}

func TestSearchIndexCatalogDrop(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_POSTGRESQL_URL")
	if baseURI == "" {
		t.Skip("requires a PostgreSQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, baseURI)
	b := must.NotFail(NewBackend(&NewBackendParams{
		URI: uri, L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 10,
	}))
	t.Cleanup(b.Close)
	db := must.NotFail(b.Database("vector_catalog"))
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
	first, retained := create("first"), create("retained")
	_, err := catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first), record(retained)}})
	require.NoError(t, err)
	peer := must.NotFail(NewBackend(&NewBackendParams{
		URI: uri, L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 10,
	}))
	t.Cleanup(peer.Close)
	peerDB := must.NotFail(peer.Database("vector_catalog"))
	peerCatalog := must.NotFail(backends.SearchIndexCatalog(peerDB))
	testbackend.SearchIndexPublication(t, ctx, retained, catalog, peerCatalog)
	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "first"}))
	require.NotEqual(t, first, create("first"))

	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first)}})
	require.ErrorContains(t, err, "Search index collection no longer exists")

	query := must.NotFail(catalog.Query(ctx, &backends.QueryParams{}))
	defer query.Iter.Close()
	_, remaining, err := query.Iter.Next()
	require.NoError(t, err)
	require.Equal(t, retained, must.NotFail(remaining.Get("owner")))
	_, _, err = query.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
}
