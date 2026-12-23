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
	"errors"
	"math"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestMariaDBVectorEncoding(t *testing.T) {
	spec := backends.VectorIndexSpec{Metric: "cosine", Dimensions: 2}
	for _, values := range [][]float64{nil, {1}, {0, 0}, {math.NaN(), 1}, {1, math.Inf(1)}} {
		require.Nil(t, mariaVector(values, spec))
	}
	require.Equal(t, []byte{0, 0, 128, 63, 0, 0, 0, 0}, mariaVector([]float64{1e100, 0}, spec))
	spec.Metric = "euclidean"
	require.Nil(t, mariaVector([]float64{1e100, 0}, spec))
	require.Equal(t, make([]byte, 8), mariaVector([]float64{0, 0}, spec))
}

func TestMariaDBVectorStorage(t *testing.T) {
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("requires MariaDB")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, base)
	r, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName, name := testutil.DirectoryName(t), "items"
	c := newCollection(r, dbName, name)
	var docs []*types.Document
	for i := range 130 {
		docs = append(docs, must.NotFail(types.NewDocument("_id", int32(i), "embedding", must.NotFail(types.NewArray(int32(i), int32(1))))))
	}
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)
	meta := must.NotFail(r.CollectionGet(ctx, dbName, name))
	spec := backends.VectorIndexSpec{Owner: meta.UUID, ID: "storage", Path: "embedding", Metric: "euclidean", Dimensions: 2}
	native := c.(backends.VectorIndexCollection)
	err = native.CreateVectorIndex(ctx, spec)
	if err == backends.ErrVectorIndexUnsupported && os.Getenv("TEST_MARIADB_VECTOR") == "" {
		t.Skip("MariaDB Vector unavailable")
	}
	require.NoError(t, err)
	idx := must.NotFail((&collection{r: r, dbName: dbName, name: name}).vectorIndex(ctx, spec))
	var plan string
	require.NoError(t, idx.db.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+idx.candidateSQL(), "000000000000803f", 1).Scan(&plan))
	require.Regexp(t, `"key"\s*:\s*"v"`, plan)
	count := func(want int) {
		t.Helper()
		var n int
		require.NoError(t, idx.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_COMMENT='FerretDB vector'", dbName).Scan(&n))
		require.Equal(t, want, n)
	}
	count(2)
	var n int
	require.NoError(t, idx.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+idx.table).Scan(&n))
	require.Equal(t, 130, n)
	// Source writes and queue updates share the same commit boundary.
	tx := must.NotFail(idx.db.BeginTransaction(ctx))
	_, err = tx.ExecContext(ctx, "DELETE FROM "+idx.source)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	require.NoError(t, tx.Rollback())
	queued := func(want int) {
		t.Helper()
		var n int
		require.NoError(t, idx.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+idx.pending).Scan(&n))
		require.Equal(t, want, n)
	}
	queued(0)
	writes := make(chan error, 8)
	for i := range cap(writes) {
		doc := must.NotFail(types.NewDocument("_id", int32(i+130), "embedding", must.NotFail(types.NewArray(int32(i+130), int32(1)))))
		go func() {
			_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
			writes <- err
		}()
	}
	for range cap(writes) {
		require.NoError(t, <-writes)
	}
	queued(8)
	stop := errors.New("stop ranking")
	query := []float64{137, 1}
	err = native.VectorCandidates(ctx, spec, query, 1, nil, func(*types.Document) error { return stop })
	require.ErrorIs(t, err, stop)
	queued(8)
	// A fresh registry must find the same physical generation and drain
	// committed changes even when the original reader rolled back.
	reopened := must.NotFail(metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider(""))))
	t.Cleanup(reopened.Close)
	reader := newCollection(reopened, dbName, name).(backends.VectorIndexCollection)
	var hits []any
	require.NoError(t, reader.VectorCandidates(ctx, spec, query, 1, nil, func(doc *types.Document) error {
		hits = append(hits, must.NotFail(doc.Get("_id")))
		return nil
	}))
	require.Equal(t, []any{int32(137)}, hits)
	queued(0)
	require.NoError(t, native.DropVectorIndex(ctx, spec))
	count(0)
	require.NoError(t, native.CreateVectorIndex(ctx, spec))
	target := newCollection(r, dbName, "target")
	_, err = target.InsertAll(ctx, &backends.InsertAllParams{Docs: docs[:1]})
	require.NoError(t, err)
	other := spec
	other.Owner = must.NotFail(r.CollectionGet(ctx, dbName, "target")).UUID
	require.NoError(t, target.(backends.VectorIndexCollection).CreateVectorIndex(ctx, other))
	count(4)
	_, err = r.CollectionRename(ctx, dbName, &backends.RenameCollectionParams{OldName: name, NewName: "target", DropTarget: true})
	require.NoError(t, err)
	count(2)
	hits = nil
	require.NoError(t, target.(backends.VectorIndexCollection).VectorCandidates(ctx, spec, query, 1, nil, func(doc *types.Document) error {
		hits = append(hits, must.NotFail(doc.Get("_id")))
		return nil
	}))
	require.Equal(t, []any{int32(137)}, hits)
	_, err = r.CollectionDrop(ctx, dbName, "target")
	require.NoError(t, err)
	count(0)
}
