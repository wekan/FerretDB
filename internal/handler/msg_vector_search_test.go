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

package handler

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestAggregateVectorSearch(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	logger := testutil.Logger(t)
	provider := must.NotFail(state.NewProvider(""))
	backend := must.NotFail(sqlite.NewBackend(&sqlite.NewBackendParams{
		URI: testutil.TestSQLiteURI(t, ""), L: logger, P: provider, BatchSize: 100,
	}))
	t.Cleanup(backend.Close)
	h := &Handler{NewOpts: &NewOpts{L: logger}, b: backend, cursors: cursor.NewRegistry(logger)}
	t.Cleanup(h.cursors.Close)

	doc := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	arr := func(values ...any) *types.Array { return must.NotFail(types.NewArray(values...)) }
	x := arr(int32(1), int32(0))
	y := arr(int32(0), int32(1))
	db := must.NotFail(backend.Database("test"))
	coll := must.NotFail(db.Collection("embeddings"))
	_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		doc("_id", "blocked", "group", "private", "embedding", x),
		doc("_id", "orthogonal", "group", "public", "embedding", y),
		doc("_id", "nearest", "group", "public", "embedding", x),
		doc("_id", "wrong dimensions", "group", "public", "embedding", arr(int32(1))),
	}})
	require.NoError(t, err)

	pipeline := func(stages ...any) (*types.Document, error) {
		request := doc("aggregate", "embeddings", "pipeline", arr(stages...), "cursor", doc(), "$db", "test")
		reply, err := h.MsgAggregate(ctx, must.NotFail(documentOpMsg(request)))
		if err != nil {
			return nil, err
		}
		return opMsgDocument(reply)
	}
	spec := doc("path", "embedding", "queryVector", x, "limit", int32(1), "exact", true, "filter", doc("group", "public"))
	vector := doc("$vectorSearch", spec)

	reply, err := pipeline(vector, doc("$project", doc("_id", int32(1))))
	require.NoError(t, err)
	cursorDoc := must.NotFail(reply.Get("cursor")).(*types.Document)
	batch := must.NotFail(cursorDoc.Get("firstBatch")).(*types.Array)
	require.Equal(t, 1, batch.Len())
	first := must.NotFail(batch.Get(0)).(*types.Document)
	require.Equal(t, "nearest", must.NotFail(first.Get("_id")))

	reply, err = pipeline(vector, doc("$match", doc("_id", "orthogonal")))
	require.NoError(t, err)
	cursorDoc = must.NotFail(reply.Get("cursor")).(*types.Document)
	batch = must.NotFail(cursorDoc.Get("firstBatch")).(*types.Array)
	require.Zero(t, batch.Len(), "a later match must not filter candidates before ranking")

	_, err = pipeline(doc("$limit", int32(1)), vector)
	require.ErrorContains(t, err, "must be the first stage")

	invalid := spec.DeepCopy()
	invalid.Set("queryVector", arr(int32(0), int32(0)))
	_, err = pipeline(doc("$vectorSearch", invalid))
	require.ErrorContains(t, err, "non-zero array")
}

func TestSearchIndexCatalogPersists(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	logger := testutil.Logger(t)
	provider := must.NotFail(state.NewProvider(""))
	uri := testutil.TestSQLiteURI(t, "")
	params := &sqlite.NewBackendParams{URI: uri, L: logger, P: provider, BatchSize: 10}

	func() {
		backend := must.NotFail(sqlite.NewBackend(params))
		defer backend.Close()
		db := must.NotFail(backend.Database("test"))
		require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "embeddings"}))
		h := &Handler{NewOpts: &NewOpts{L: logger}, b: backend}
		field := must.NotFail(types.NewDocument("type", "vector", "path", "embedding", "numDimensions", int32(2), "similarity", "euclidean"))
		definition := must.NotFail(types.NewDocument("fields", must.NotFail(types.NewArray(field))))
		spec := must.NotFail(types.NewDocument("name", "nearest", "type", "vectorSearch", "definition", definition))
		mapping := must.NotFail(types.NewDocument("dynamic", true))
		textDef := must.NotFail(types.NewDocument("mappings", mapping, "analyzer", "lucene.keyword"))
		textSpec := must.NotFail(types.NewDocument("name", "codes", "definition", textDef))
		command := must.NotFail(types.NewDocument("createSearchIndexes", "embeddings", "$db", "test",
			"indexes", must.NotFail(types.NewArray(spec, textSpec))))
		_, err := h.MsgCreateSearchIndexes(ctx, must.NotFail(documentOpMsg(command)))
		require.NoError(t, err)
	}()

	backend := must.NotFail(sqlite.NewBackend(params))
	t.Cleanup(backend.Close)
	db := must.NotFail(backend.Database("test"))
	saved, err := textIndexDefinition(ctx, db, "embeddings", "codes")
	require.NoError(t, err)
	require.NotNil(t, saved)
	require.Equal(t, "lucene.keyword", must.NotFail(saved.Get("analyzer")))
	indexes, err := listSearchIndexes(ctx, db, "embeddings", must.NotFail(types.NewDocument("name", "nearest")))
	require.NoError(t, err)
	require.Len(t, indexes, 1)
	require.Equal(t, "nearest", must.NotFail(indexes[0].Get("name")))
	require.Equal(t, "READY", must.NotFail(indexes[0].Get("status")))

	// Inspect the reserved catalog directly: filtering by the replacement
	// collection's UUID alone would also hide an orphaned record.
	catalog := must.NotFail(backends.SearchIndexCatalog(db))
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "other"}))
	otherCatalog, err := openSearchIndexCatalog(ctx, db, "other")
	require.NoError(t, err)
	oldCatalog, err := openSearchIndexCatalog(ctx, db, "embeddings")
	require.NoError(t, err)
	other := must.NotFail(types.NewDocument("_id", otherCatalog.owner+"/nearest", "owner", otherCatalog.owner))
	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{other}})
	require.NoError(t, err)
	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "embeddings"}))
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "embeddings"}))
	indexes, err = listSearchIndexes(ctx, db, "embeddings", types.MakeDocument(0))
	require.NoError(t, err)
	require.Empty(t, indexes)
	stale := must.NotFail(types.NewDocument("_id", oldCatalog.owner+"/stale", "owner", oldCatalog.owner))
	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{stale}})
	require.ErrorContains(t, err, "Search index collection no longer exists")

	query, err := catalog.Query(ctx, &backends.QueryParams{})
	require.NoError(t, err)
	defer query.Iter.Close()
	_, record, err := query.Iter.Next()
	require.NoError(t, err)
	require.Equal(t, otherCatalog.owner+"/nearest", must.NotFail(record.Get("_id")))
	_, _, err = query.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)

}
