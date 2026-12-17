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
	"math"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestFusionSpill(t *testing.T) {
	ctx := context.Background()
	t.Run("KeyRuns", func(t *testing.T) {
		temp := t.TempDir()
		t.Setenv("TMPDIR", temp)
		t.Setenv("TMP", temp)
		key := strings.Repeat("x", 1024)
		blocked := fusionSorter{policy: fusionDiskPolicy{memoryLimit: 512}}
		var commandError *handlererrors.CommandError
		require.ErrorAs(t, blocked.add(ctx, fusionHit{id: key}), &commandError)
		require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
		blocked.Close()
		// Thirteen equal keys leave three occupied levels. Stable merging
		// must preserve branch order even when finishing uneven runs.
		for _, cancelMerge := range []bool{false, true} {
			sorter := fusionSorter{policy: fusionDiskPolicy{memoryLimit: 512, allowDiskUse: true}}
			for i := range 13 {
				require.NoError(t, sorter.add(ctx, fusionHit{id: key, branch: i, payload: i}))
			}
			require.Empty(t, sorter.batch)
			if cancelMerge {
				stopped, cancel := context.WithCancel(ctx)
				cancel()
				require.ErrorIs(t, sorter.finish(stopped), context.Canceled)
			} else {
				require.NoError(t, sorter.finish(ctx))
				require.Nil(t, sorter.result.records)
				require.NotNil(t, sorter.result.offsets)
				for i := range 13 {
					h, err := sorter.next(ctx)
					require.NoError(t, err)
					require.Equal(t, fusionHit{id: key, branch: i, payload: i}, h)
				}
				_, err := sorter.next(ctx)
				require.ErrorIs(t, err, iterator.ErrIteratorDone)
			}
			sorter.Close()
			files, err := os.ReadDir(temp)
			require.NoError(t, err)
			require.Empty(t, files)
		}
	})
	makeDoc := func(values ...any) *types.Document { return must.NotFail(types.NewDocument(values...)) }
	for _, name := range []string{"$rankFusion", "$scoreFusion"} {
		t.Run(name, func(t *testing.T) {
			temp := t.TempDir()
			t.Setenv("TMPDIR", temp)
			t.Setenv("TMP", temp)
			sortStage := makeDoc("$sort", makeDoc("value", int32(-1)))
			branch := must.NotFail(types.NewArray(sortStage))
			if name == "$scoreFusion" {
				branch = must.NotFail(types.NewArray(makeDoc("$score", makeDoc("score", "$value")), sortStage))
			}
			inputSpec := makeDoc("pipelines", makeDoc("first", branch, "second", branch))
			if name == "$scoreFusion" {
				inputSpec.Set("normalization", "minMaxScaler")
			}
			spec := makeDoc(name, makeDoc("input", inputSpec, "scoreDetails", true))
			inputDocs := []*types.Document{
				makeDoc("_id", int32(2), "value", int32(4), "payload", strings.Repeat("x", 256)),
				makeDoc("_id", int32(1), "value", int32(4), "payload", strings.Repeat("y", 256)),
				makeDoc("_id", int32(3), "value", int32(1), "payload", strings.Repeat("z", 256)),
			}
			inputDocs[0].SetRecordID(42)
			inputDocs[0].SetVectorSearchScore(0.75)
			run := func(policy fusionDiskPolicy, stopEarly bool) ([]*types.Document, int64, error) {
				stage, err := NewStageContext(ctx, spec)
				require.NoError(t, err)
				switch stage := stage.(type) {
				case *rankFusion:
					stage.disk.memoryLimit = policy.memoryLimit
				case *scoreFusion:
					stage.disk.memoryLimit = policy.memoryLimit
				}
				BindAggregationSources([]aggregations.Stage{stage}, policy.allowDiskUse, nil)
				input := iterator.Values(iterator.ForSlice(inputDocs))
				closer := iterator.NewMultiCloser(input)
				defer closer.Close()
				stats := make([]aggregations.StageExecutionStats, 1)
				output, err := aggregations.ProcessPipelineWithStats(ctx, input, closer, []aggregations.Stage{stage}, stats)
				if err != nil {
					return nil, stats[0].Spills, err
				}
				files, err := os.ReadDir(os.TempDir())
				require.NoError(t, err)
				if stats[0].Spills > 0 {
					expected := 2
					if policy.memoryLimit == 1 {
						expected = 4
					}
					require.Len(t, files, expected, "only cursor data and offset files should remain")
				}
				if stopEarly {
					_, _, err := output.Next()
					return nil, stats[0].Spills, err
				}
				docs, err := iterator.ConsumeValues(output)
				return docs, stats[0].Spills, err
			}
			want, spills, err := run(defaultFusionDiskPolicy(), false)
			require.NoError(t, err)
			require.Zero(t, spills)
			require.Len(t, want, 3)
			got, spills, err := run(fusionDiskPolicy{memoryLimit: 700, allowDiskUse: true}, false)
			require.NoError(t, err)
			require.EqualValues(t, 3, spills)
			require.Equal(t, want, got)
			_, spills, err = run(fusionDiskPolicy{memoryLimit: 700, allowDiskUse: true}, true)
			require.NoError(t, err)
			require.EqualValues(t, 3, spills)
			// One key per run forces multiple merge levels and an odd final run.
			got, spills, err = run(fusionDiskPolicy{memoryLimit: 1, allowDiskUse: true}, false)
			require.NoError(t, err)
			require.EqualValues(t, 12, spills)
			require.Equal(t, want, got)
			_, _, err = run(fusionDiskPolicy{memoryLimit: 1, allowDiskUse: true}, true)
			require.NoError(t, err)
			files, err := os.ReadDir(os.TempDir())
			require.NoError(t, err)
			require.Empty(t, files)
			_, spills, err = run(fusionDiskPolicy{memoryLimit: 700}, false)
			var commandError *handlererrors.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
			require.Zero(t, spills)
		})
	}
}

func TestSearchSpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	ctx := context.Background()
	doc := func(values ...any) *types.Document { return must.NotFail(types.NewDocument(values...)) }
	source := doc("title", "apple", "_id", int32(2))
	t.Run("GeoNear", func(t *testing.T) {
		path := func(name string) types.Path { return must.NotFail(types.NewPathFromString(name)) }
		point := func(id int32, x float64) *types.Document {
			return doc("_id", id, "loc", must.NotFail(types.NewArray(x, 0.0)))
		}
		rows := []*types.Document{point(3, 10), point(2, 1), point(1, 1)}
		run := func(limit int64, allow bool) ([]*types.Document, int64, error) {
			g := &geoNear{disk: fusionDiskPolicy{memoryLimit: limit}, location: path("loc"), distance: path("dist"), includeLocs: path("nearest"), maximum: math.Inf(1), multiplier: 2, fusionDistance: true}
			BindAggregationSources([]aggregations.Stage{g}, allow, nil)
			input := iterator.Values(iterator.ForSlice(rows))
			closer := iterator.NewMultiCloser(input)
			defer closer.Close()
			stats := new(aggregations.StageExecutionStats)
			out, err := g.ProcessWithStats(ctx, input, closer, stats)
			if err != nil {
				return nil, stats.Spills, err
			}
			docs, err := iterator.ConsumeValues(out)
			return docs, stats.Spills, err
		}
		want, spills, err := run(fusionPayloadLimit, false)
		require.NoError(t, err)
		require.Zero(t, spills)
		require.Len(t, want, 3)
		for i, id := range []int32{2, 1, 3} {
			require.Equal(t, id, must.NotFail(want[i].Get("_id")))
			require.Equal(t, must.NotFail(want[i].Get("loc")), must.NotFail(want[i].Get("nearest")))
			score, ok := want[i].Score()
			require.True(t, ok)
			require.Equal(t, -2*score, must.NotFail(want[i].Get("dist")))
			require.False(t, rows[i].Has("dist"))
		}
		got, spills, err := run(1, true)
		require.NoError(t, err)
		require.EqualValues(t, 4, spills)
		require.Equal(t, want, got)
		_, spills, err = run(1, false)
		var commandError *handlererrors.CommandError
		require.ErrorAs(t, err, &commandError)
		require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
		require.Zero(t, spills)
		files, err := os.ReadDir(temp)
		require.NoError(t, err)
		require.Empty(t, files)
	})
	t.Run("CountWithoutSpool", func(t *testing.T) {
		stage, err := newSearch(doc("$searchMeta", doc("text", doc("path", "title", "query", "apple"))))
		require.NoError(t, err)
		search := stage.(*textSearch)
		search.disk = fusionDiskPolicy{memoryLimit: 1}
		input := iterator.Values(iterator.ForSlice([]*types.Document{source}))
		closer := iterator.NewMultiCloser(input)
		defer closer.Close()
		result, err := search.Process(ctx, input, closer)
		require.NoError(t, err)
		_, meta, err := result.Next()
		require.NoError(t, err)
		require.Equal(t, doc("count", doc("lowerBound", int64(1))), meta)
	})
	for _, fuzzy := range []bool{false, true} {
		clause := doc("path", "title", "query", "apple")
		if fuzzy {
			clause.Set("fuzzy", doc("maxExpansions", int32(1)))
		}
		for _, allow := range []bool{false, true} {
			stage, err := newSearch(doc("$search", doc("text", clause)))
			require.NoError(t, err)
			search := stage.(*textSearch)
			search.disk = fusionDiskPolicy{memoryLimit: 1, allowDiskUse: allow}
			input := iterator.Values(iterator.ForSlice([]*types.Document{doc("title", "appl"), source, doc("title", "apple", "_id", int32(1))}))
			closer := iterator.NewMultiCloser(input)
			stats := new(aggregations.StageExecutionStats)
			result, err := search.ProcessWithStats(ctx, input, closer, stats)
			if allow {
				require.NoError(t, err)
				expected := 5 // documents, match counters, frequencies and two score runs
				if fuzzy {
					expected += 3
				} // one expansion run per input token
				require.EqualValues(t, expected, stats.Spills)
				_, hit, err := result.Next()
				require.NoError(t, err)
				require.Equal(t, int32(2), must.NotFail(hit.Get("_id")))
				_, second, err := result.Next()
				require.NoError(t, err)
				require.Equal(t, int32(1), must.NotFail(second.Get("_id")))
				score, meta := hit.SearchMetadata()
				require.InDelta(t, math.Log(4.0/2.5)/2.2, score, 1e-12)
				require.Equal(t, doc("count", doc("lowerBound", int64(2))), meta)
				_, original := source.SearchMetadata()
				require.Nil(t, original)
				// A second spill can occur when a fusion branch stores its hits.
				spool := fusionPayloads{policy: search.disk}
				closer.Add(&spool)
				i, err := spool.add(ctx, hit)
				require.NoError(t, err)
				restored, err := spool.read(ctx, i)
				require.NoError(t, err)
				score2, meta2 := restored.SearchMetadata()
				require.Equal(t, score, score2)
				require.Equal(t, meta, meta2)
			} else {
				var commandError *handlererrors.CommandError
				require.ErrorAs(t, err, &commandError)
				require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
			}
			closer.Close()
			files, err := os.ReadDir(temp)
			require.NoError(t, err)
			require.Empty(t, files)
		}
	}
}
