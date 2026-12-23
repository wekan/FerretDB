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

package hana

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/testbackend"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestDatabaseStats(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	hanaURL := testutil.TestHanaURI(t)

	params := NewBackendParams{
		URI: hanaURL,
		L:   testutil.Logger(t),
	}

	b, err := NewBackend(&params)
	require.NoError(t, err)
	t.Cleanup(b.Close)

	dbName := testutil.DatabaseName(t)
	db, err := b.Database(dbName)
	require.NoError(t, err)

	t.Cleanup(func() {
		err = b.DropDatabase(ctx, &backends.DropDatabaseParams{Name: dbName})
		require.NoError(t, err)
	})

	cNames := []string{"collectionOne", "collectionTwo"}
	for _, cName := range cNames {
		err = db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: cName})
		require.NoError(t, err)
		require.NotNil(t, db)
	}

	t.Run("DatabaseWithCollections", func(t *testing.T) {
		res, err := db.Stats(ctx, &backends.DatabaseStatsParams{
			Refresh: true,
		})
		require.NoError(t, err)
		// Should this be non zero if we don't have data in collections?
		// require.NotZero(t, res.SizeTotal)
		// require.NotZero(t, res.SizeCollections)
		require.Zero(t, res.CountDocuments)
	})

	t.Run("FreeStorageSize", func(t *testing.T) {
		c, err := db.Collection(cNames[0])
		require.NoError(t, err)

		nInsert, deleteFromIndex, deleteToIndex := 50, 10, 40
		ids := make([]any, nInsert)
		toInsert := make([]*types.Document, nInsert)
		for i := 0; i < nInsert; i++ {
			ids[i] = types.NewObjectID()
			toInsert[i] = must.NotFail(types.NewDocument("_id", ids[i], "v", "foo"))
		}

		_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: toInsert})
		require.NoError(t, err)

		_, err = c.DeleteAll(ctx, &backends.DeleteAllParams{IDs: ids[deleteFromIndex:deleteToIndex]})
		require.NoError(t, err)

		_, err = db.Stats(ctx, new(backends.DatabaseStatsParams))
		require.NoError(t, err)

		// HANATODO calculate storage
		// t.Logf("freeStorage size: %d", res.SizeFreeStorage)
		// require.NotZero(t, res.SizeFreeStorage)
	})
}

func TestCollectionUUID(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	id := collectionUUID("db", 100, 200, created)
	require.NotEmpty(t, id)
	require.Equal(t, id, collectionUUID("db", 100, 200, created.In(time.FixedZone("east", 3600))))
	require.NotEqual(t, id, collectionUUID("db", 101, 200, created))
	require.NotEqual(t, id, collectionUUID("db", 100, 201, created))
	require.NotEqual(t, id, collectionUUID("db", 100, 200, created.Add(time.Millisecond)))
	require.NotEqual(t, id, collectionUUID("other", 100, 200, created))
}

func TestHANACollectionUUIDLifecycle(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	b, err := NewBackend(&NewBackendParams{URI: testutil.TestHanaURI(t), L: testutil.Logger(t)})
	require.NoError(t, err)
	t.Cleanup(b.Close)
	dbName := testutil.DatabaseName(t)
	db, err := b.Database(dbName)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, b.DropDatabase(ctx, &backends.DropDatabaseParams{Name: dbName}))
	})

	id := func(name string) string {
		t.Helper()
		result, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name})
		require.NoError(t, err)
		require.Len(t, result.Collections, 1)
		require.NotEmpty(t, result.Collections[0].UUID)
		return result.Collections[0].UUID
	}
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "original"}))
	first := id("original")
	require.NoError(t, db.RenameCollection(ctx, &backends.RenameCollectionParams{OldName: "original", NewName: "renamed"}))
	require.Equal(t, first, id("renamed"))
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "retained"}))
	retained := id("retained")
	catalog := must.NotFail(backends.SearchIndexCatalog(db))
	peer, err := NewBackend(&NewBackendParams{URI: testutil.TestHanaURI(t), L: testutil.Logger(t)})
	require.NoError(t, err)
	t.Cleanup(peer.Close)
	peerDB := must.NotFail(peer.Database(dbName))
	testbackend.SearchIndexPublication(t, ctx, first, catalog, must.NotFail(backends.SearchIndexCatalog(peerDB)))
	record := func(owner string) *types.Document {
		return must.NotFail(types.NewDocument("_id", owner+"/index", "owner", owner))
	}
	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first), record(retained)}})
	require.NoError(t, err)

	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "renamed"}))
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "renamed"}))
	require.NotEqual(t, first, id("renamed"))
	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first)}})
	require.ErrorContains(t, err, "Search index collection no longer exists")
	query := must.NotFail(catalog.Query(ctx, &backends.QueryParams{}))
	rows, err := iterator.ConsumeValues(query.Iter)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, retained, must.NotFail(rows[0].Get("owner")))

}

func TestHANATextIndexLifecycle(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	params := NewBackendParams{URI: testutil.TestHanaURI(t), L: testutil.Logger(t)}
	b, err := NewBackend(&params)
	require.NoError(t, err)
	t.Cleanup(b.Close)

	dbName := testutil.DatabaseName(t)
	db, err := b.Database(dbName)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, b.DropDatabase(ctx, &backends.DropDatabaseParams{Name: dbName}))
	})

	index := backends.IndexInfo{
		Name: "text_search", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "body", Text: true}},
		Hidden: true, TextOptions: &backends.TextIndexOptions{
			DefaultLanguage: "none", LanguageOverride: "locale", TextIndexVersion: 2,
			Weights: map[string]int32{"body": 4},
		},
	}
	c, err := db.Collection("original")
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)
	check := func(name string, present bool) backends.Collection {
		t.Helper()
		target, err := db.Collection(name)
		require.NoError(t, err)
		result, err := target.ListIndexes(ctx, new(backends.ListIndexesParams))
		require.NoError(t, err)
		require.True(t, result.TextIndexMetadata)
		if present {
			require.Contains(t, result.Indexes, index)
		} else {
			require.NotContains(t, result.Indexes, index)
		}
		return target
	}
	check("original", true)
	require.NoError(t, db.RenameCollection(ctx, &backends.RenameCollectionParams{OldName: "original", NewName: "renamed"}))
	c = check("renamed", true)
	hidden := false
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: index.Name}, Hidden: &hidden}
	old, err := backends.ModifyIndex(ctx, c, change)
	require.NoError(t, err)
	require.True(t, *old.Hidden)
	index.Hidden = false
	check("renamed", true)
	old, err = backends.ModifyIndex(ctx, c, change)
	require.NoError(t, err)
	require.Nil(t, old.Hidden)
	hidden = true
	change.IndexExpiration = backends.IndexExpiration{Key: index.Key}
	old, err = backends.ModifyIndex(ctx, c, change)
	require.NoError(t, err)
	require.False(t, *old.Hidden)
	index.Hidden = true
	check("renamed", true)
	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{index.Name}})
	require.NoError(t, err)
	check("renamed", false)

	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)
	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "renamed"}))
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "renamed"}))
	check("renamed", false)
}

func TestHANAHashVisibilityLifecycle(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	params := NewBackendParams{URI: testutil.TestHanaURI(t), L: testutil.Logger(t)}
	b, err := NewBackend(&params)
	require.NoError(t, err)
	t.Cleanup(b.Close)

	dbName := testutil.DatabaseName(t)
	db, err := b.Database(dbName)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, b.DropDatabase(ctx, &backends.DropDatabaseParams{Name: dbName}))
	})

	c, err := db.Collection("items")
	require.NoError(t, err)
	index := backends.IndexInfo{Name: "sku_1", Key: []backends.IndexKeyPair{{Field: "sku"}}, Hidden: true}
	create := func() {
		_, err := c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
		require.NoError(t, err)
	}
	check := func(hidden bool) {
		res, err := c.ListIndexes(ctx, nil)
		require.NoError(t, err)
		for _, idx := range res.Indexes {
			if idx.Name == index.Name {
				require.Equal(t, hidden, idx.Hidden)
				return
			}
		}
		t.Fatal("missing hash index")
	}
	probe := func(tracked bool) {
		t.Helper()
		readCtx := ctx
		if !tracked {
			readCtx = backends.WithoutIndexAccessTracking(ctx)
		}
		result, err := c.Query(readCtx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("sku", "abc"))})
		require.NoError(t, err)
		result.Iter.Close()
	}
	count := func(want int64) {
		t.Helper()
		other, err := db.Collection("items")
		require.NoError(t, err)
		stats, err := backends.ReadIndexAccessStats(ctx, other)
		require.NoError(t, err)
		for _, entry := range stats {
			if entry.Index.Name == index.Name {
				require.Equal(t, want, entry.Ops)
				return
			}
		}
		t.Fatal("missing hash index statistics")
	}
	create()
	check(true)
	probe(true)
	count(0)
	hidden := false
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: index.Name}, Hidden: &hidden}
	old, err := backends.ModifyIndex(ctx, c, change)
	require.NoError(t, err)
	require.True(t, *old.Hidden)
	check(false)
	probe(false)
	count(0)
	probe(true)
	count(1)
	old, err = backends.ModifyIndex(ctx, c, change)
	require.NoError(t, err)
	require.Nil(t, old.Hidden)
	count(1)
	hidden = true
	old, err = backends.ModifyIndex(ctx, c, change)
	require.NoError(t, err)
	require.False(t, *old.Hidden)
	check(true)
	count(0)
	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{index.Name}})
	require.NoError(t, err)
	index.Hidden = false
	create()
	check(false)
	count(0)
}
