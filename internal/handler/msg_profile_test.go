// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package handler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestTransactionProfileBudget(t *testing.T) {
	t.Parallel()
	var pending transactionProfiles
	small := must.NotFail(types.NewDocument("op", "query"))
	size := int(bson.DocumentSize(small))
	// Leave exactly one record of space in the shared budget.
	large := must.NotFail(types.NewDocument("op", strings.Repeat("x", (1<<20)-2*size+len("query"))))
	pending.add("first", large)
	pending.add("second", large)
	require.NotContains(t, pending.databases, "second")
	pending.add("second", small)
	require.Equal(t, 1<<20, pending.size)
	pending.add("first", small)
	require.Equal(t, []*types.Document{large}, pending.databases["first"])
	require.Equal(t, []*types.Document{small}, pending.databases["second"])
}

// Two handlers with separate SQLite pools share a capped collection. An
// intervening append and eviction can preserve count while changing bytes.
func TestProfileRetentionWriters(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	cwd, err := os.Getwd()
	require.NoError(t, err)
	dir, err := filepath.Rel(cwd, t.TempDir())
	require.NoError(t, err)
	open := func() *Handler {
		provider, err := state.NewProvider("")
		require.NoError(t, err)
		backend, err := sqlite.NewBackend(&sqlite.NewBackendParams{URI: "file:" + filepath.ToSlash(dir) + "/", L: testutil.Logger(t), P: provider, BatchSize: 100})
		require.NoError(t, err)
		t.Cleanup(backend.Close)
		return &Handler{NewOpts: &NewOpts{Backend: backend}}
	}
	first := open()
	record := func(extra int) *types.Document {
		return must.NotFail(types.NewDocument("_id", types.NewObjectID(), "op", "insert", "ns", strings.Repeat("x", extra)))
	}
	size := bson.DocumentSize(record(0))
	for _, tc := range []struct {
		name           string
		initial, other int
		want           int64
	}{
		{"Larger", 0, int(size), 2}, {"Smaller", int(size), 0, 3},
	} {
		db, err := first.Backend.Database(tc.name)
		require.NoError(t, err)
		require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: profileCollection, CappedSize: 3 * size}))
		coll, err := db.Collection(profileCollection)
		require.NoError(t, err)
		second := open()
		first.writeProfiles(ctx, tc.name, []*types.Document{record(tc.initial), record(0)})
		second.writeProfiles(ctx, tc.name, []*types.Document{record(tc.other)})
		before, err := measureProfileUsage(ctx, coll, "")
		require.NoError(t, err)
		require.EqualValues(t, 2, before.count)
		require.NotEqual(t, first.profiler.retention[tc.name].bytes, before.bytes)
		first.writeProfiles(ctx, tc.name, []*types.Document{record(0)})
		after, err := measureProfileUsage(ctx, coll, "")
		require.NoError(t, err)
		require.Equal(t, tc.want, after.count, tc.name)
		require.Equal(t, 3*size, after.bytes, tc.name)
	}

	// A transaction flush can span several deletion batches. The cached
	// oldest ID must point to the first survivor, even after another write.
	db, err := first.Backend.Database("Batch")
	require.NoError(t, err)
	require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: profileCollection, CappedSize: 3 * size}))
	coll, err := db.Collection(profileCollection)
	require.NoError(t, err)
	batch := make([]*types.Document, 260)
	for i := range batch {
		batch[i] = record(0)
	}
	first.writeProfiles(ctx, "Batch", batch)
	for i := 257; i < 260; i++ {
		usage, err := measureProfileUsage(ctx, coll, first.profiler.retention["Batch"].uuid)
		require.NoError(t, err)
		require.Equal(t, 3*size, usage.bytes)
		require.Equal(t, profileID(batch[i]), usage.oldest)
		require.Equal(t, usage, first.profiler.retention["Batch"])
		first.writeProfiles(ctx, "Batch", []*types.Document{record(0)})
	}

}

// TestProfileSharedPrefixes supplies a confirmed union independently of
// the SQL optimizer, which can choose a single scan on small collections.
func TestProfileSharedPrefixes(t *testing.T) {
	doc := func(kv ...any) *types.Document { return must.NotFail(types.NewDocument(kv...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	indexes := []backends.IndexInfo{
		{Name: "tenant_color", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "color"}}},
		{Name: "tenant", Key: []backends.IndexKeyPair{{Field: "tenant"}}},
	}
	plan := &backends.QueryPlanStats{UnionIndexes: indexes}
	for _, idx := range indexes {
		plan.AddIndex(idx)
		plan.IndexesUsed = append(plan.IndexesUsed, idx.Name)
	}
	qp := &backends.QueryParams{PlanStats: plan, Filter: doc("$or", arr(
		doc("tenant", "west", "color", "blue"), doc("tenant", "east")))}
	docs := []*types.Document{
		doc("tenant", "west", "color", arr("blue", "blue", "red")),
		doc("tenant", "east", "color", arr("blue", "red")),
	}
	stats := new(cursor.AggregateStats)
	source := profileInput(t.Context(), iterator.Values(iterator.ForSlice(docs)), nil, stats, qp)
	defer source.Close()
	for i := range docs {
		_, _, err := source.Next()
		require.NoError(t, err)
		require.False(t, stats.UnknownKeys)
		require.EqualValues(t, i+1, stats.Keys)
	}
	require.Equal(t, plan.IndexesUsed, stats.Indexes)
}
