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

package stages

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestGraphLookupSpill(t *testing.T) {
	t.Parallel()
	decimal := func(value string) types.Decimal128 {
		return must.NotFail(primitive.ParseDecimal128(value))
	}
	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(1), "key", int32(7), "next", "branch")),
		must.NotFail(types.NewDocument("_id", int32(2), "key", "branch", "next", int64(7))),
		must.NotFail(types.NewDocument("_id", int32(3), "key", "branch", "next", "leaf")),
		must.NotFail(types.NewDocument("_id", int32(4), "key", "leaf")),
		must.NotFail(types.NewDocument("_id", int32(5), "key", decimal("7.00"), "next", decimal("8"))),
		must.NotFail(types.NewDocument("_id", int32(6), "key", int64(8), "next", decimal("1.0E+400"))),
		must.NotFail(types.NewDocument("_id", int32(7), "key", decimal("1E+400"))),
		must.NotFail(types.NewDocument("_id", int32(8), "key", decimal("2E+400"))),
	}
	start := must.NotFail(types.NewArray(float64(7), types.Regex{Pattern: "^lea"}))
	g := &graphLookup{
		maxDepth: 3, start: start,
		connectFrom: must.NotFail(types.NewPathFromString("next")),
		connectTo:   must.NotFail(types.NewPathFromString("key")),
		depthField:  must.NotFail(types.NewPathFromString("depth")),
		as:          must.NotFail(types.NewPathFromString("matches")),
		memoryLimit: 160,
		open: func(context.Context, string) (types.DocumentsIterator, error) {
			var i int
			return iterator.ForFunc(func() (struct{}, *types.Document, error) {
				if i == len(docs) {
					return struct{}{}, nil, iterator.ErrIteratorDone
				}
				doc := docs[i]
				i++
				return struct{}{}, doc, nil
			}), nil
		},
	}
	ctx := t.Context()
	_, err := g.readGraph(ctx)
	require.ErrorContains(t, err, "disk use is disabled")

	g.allowDiskUse = true
	disk, err := g.readGraph(ctx)
	require.NoError(t, err)
	require.NotNil(t, disk.disk)
	t.Cleanup(disk.disk.Close)
	require.Empty(t, disk.vertices)
	require.Empty(t, disk.entries)

	g.memoryLimit = graphLookupLimit
	mem, err := g.readGraph(ctx)
	require.NoError(t, err)
	require.Nil(t, mem.disk)

	walk := func(index *graphIndex) map[int32]int64 {
		t.Helper()
		result, err := g.walk(ctx, index, types.MakeDocument(0))
		require.NoError(t, err)
		resultValue, err := result.Get("matches")
		require.NoError(t, err)
		array := resultValue.(*types.Array)
		require.Equal(t, len(docs)-1, array.Len())
		depths := make(map[int32]int64)
		for i := 0; i < array.Len(); i++ {
			value, err := array.Get(i)
			require.NoError(t, err)
			doc := value.(*types.Document)
			id, err := doc.Get("_id")
			require.NoError(t, err)
			depth, err := doc.Get("depth")
			require.NoError(t, err)
			depths[id.(int32)] = depth.(int64)
		}
		return depths
	}
	require.Equal(t, map[int32]int64{1: 0, 2: 1, 3: 1, 4: 0, 5: 0, 6: 1, 7: 2}, walk(disk))
	require.Equal(t, walk(mem), walk(disk))
	path := disk.disk.file.Name()
	disk.disk.Close()
	_, err = os.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestGraphLocaleSpill(t *testing.T) {
	collator, err := indexcollation.New(must.NotFail(types.NewDocument("locale", "en", "strength", int32(1))))
	require.NoError(t, err)
	ctx := aggregations.WithCollation(t.Context(), collator.Transform())
	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(1), "key", "École", "next", "CAFÉ")),
		must.NotFail(types.NewDocument("_id", int32(2), "key", "cafe", "next", "Ecole")),
	}
	g := &graphLookup{
		maxDepth: 5, start: "ecole", allowDiskUse: true,
		connectFrom: must.NotFail(types.NewPathFromString("next")),
		connectTo:   must.NotFail(types.NewPathFromString("key")),
		as:          must.NotFail(types.NewPathFromString("matches")),
		open: func(context.Context, string) (types.DocumentsIterator, error) {
			return iterator.Values(iterator.ForSlice(docs)), nil
		},
	}
	for _, limit := range []int{1, graphLookupLimit} {
		g.memoryLimit = limit
		index, err := g.readGraph(ctx)
		require.NoError(t, err)
		if index.disk != nil {
			t.Cleanup(index.disk.Close)
		}
		require.Equal(t, limit == 1, index.disk != nil)
		result, err := g.walk(ctx, index, types.MakeDocument(0))
		require.NoError(t, err)
		matches := must.NotFail(result.Get("matches")).(*types.Array)
		require.Equal(t, 2, matches.Len())
		for i, doc := range docs {
			require.Equal(t, types.Equal, types.CompareForAggregation(doc, must.NotFail(matches.Get(i))))
		}
	}
}
