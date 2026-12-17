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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestVectorSearchSpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	ctx := context.Background()
	doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	row := func(id int32, x, y float64) *types.Document {
		return doc("_id", id, "embedding", arr(x, y), "tenant", "public")
	}
	rows := []*types.Document{row(1, -1, 0), row(2, 0, 1), row(3, 1, 0), row(4, 1, 0), row(5, 1, 0), row(6, 1, 0), doc("_id", int32(7)), row(8, 0, -1)}
	rows[2].Set("data", strings.Repeat("x", 2048))
	rows[2].SetRecordID(123)
	rows[2].SetTextScore(1.25)
	rows[3].Set("tenant", "private")
	t.Run("NativeBackpressure", func(t *testing.T) {
		for _, allow := range []bool{false, true} {
			stage, err := newVectorSearch(doc("$vectorSearch", doc("path", "embedding", "queryVector", arr(1.0, 0.0), "numCandidates", int32(3), "limit", int32(1))))
			require.NoError(t, err)
			search := stage.(*VectorSearch)
			search.metric = "cosine"
			search.disk = fusionDiskPolicy{memoryLimit: 1, allowDiskUse: allow}
			calls := 0
			search.UseNativeCandidates(func(ctx context.Context, query []float64, count int, visit func(*types.Document) error) error {
				require.Equal(t, 3, count)
				for _, candidate := range rows[:count] {
					calls++
					if err := visit(candidate); err != nil {
						return err
					}
				}
				return nil
			})
			input := iterator.Values(iterator.ForSlice(rows))
			closer := iterator.NewMultiCloser(input)
			stats := new(aggregations.StageExecutionStats)
			out, err := search.ProcessWithStats(ctx, input, closer, stats)
			if allow {
				require.NoError(t, err)
				require.Equal(t, 3, calls)
				got, err := iterator.ConsumeValues(out)
				require.NoError(t, err)
				require.Len(t, got, 1)
				require.Equal(t, int32(3), must.NotFail(got[0].Get("_id")))
				require.Positive(t, stats.Spills)
			} else {
				var commandError *handlererrors.CommandError
				require.ErrorAs(t, err, &commandError)
				require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
				require.Equal(t, 1, calls)
			}
			require.EqualValues(t, calls, stats.VectorCandidatesRead)
			closer.Close()
			require.Empty(t, must.NotFail(os.ReadDir(temp)))
		}
	})
	run := func(metric string, limit int64, policy fusionDiskPolicy, early bool) ([]*types.Document, int64, error) {
		stage, err := newVectorSearch(doc("$vectorSearch", doc("path", "embedding", "queryVector", arr(1.0, 0.0), "exact", true, "limit", limit, "filter", doc("tenant", "public"))))
		require.NoError(t, err)
		search := stage.(*VectorSearch)
		search.metric = metric
		search.disk.memoryLimit = policy.memoryLimit
		BindAggregationSources([]aggregations.Stage{stage}, policy.allowDiskUse, nil)
		input := iterator.Values(iterator.ForSlice(rows))
		closer := iterator.NewMultiCloser(input)
		defer func() {
			closer.Close()
			require.Empty(t, must.NotFail(os.ReadDir(temp)))
		}()
		stats := new(aggregations.StageExecutionStats)
		out, err := search.ProcessWithStats(ctx, input, closer, stats)
		if err != nil {
			return nil, stats.Spills, err
		}
		require.EqualValues(t, len(rows), stats.VectorCandidatesRead)
		if early {
			_, first, err := out.Next()
			return []*types.Document{first}, stats.Spills, err
		}
		values, err := iterator.ConsumeValues(out)
		return values, stats.Spills, err
	}
	for _, metric := range []string{"cosine", "euclidean", "dotProduct"} {
		t.Run(metric, func(t *testing.T) {
			want, spills, err := run(metric, 2, defaultFusionDiskPolicy(), false)
			require.NoError(t, err)
			require.Zero(t, spills)
			require.Len(t, want, 2)
			for i, id := range []int32{3, 5} {
				require.Equal(t, id, must.NotFail(want[i].Get("_id")))
				score, ok := want[i].VectorSearchScore()
				require.True(t, ok)
				require.Equal(t, 1.0, score)
			}
			for _, budget := range []int64{1, 1024} {
				got, spills, err := run(metric, 2, fusionDiskPolicy{memoryLimit: budget, allowDiskUse: true}, false)
				require.NoError(t, err)
				require.Positive(t, spills)
				require.Equal(t, want, got)
			}
			// A larger replacement after the heap fills must trigger spilling.
			_, spills, err = run(metric, 2, fusionDiskPolicy{memoryLimit: 1024}, false)
			var commandError *handlererrors.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
			require.Zero(t, spills)
			got, _, err := run(metric, 2, fusionDiskPolicy{memoryLimit: 1, allowDiskUse: true}, true)
			require.NoError(t, err)
			require.Equal(t, want[:1], got)
			all, _, err := run(metric, 1<<32, defaultFusionDiskPolicy(), false)
			require.NoError(t, err)
			require.Len(t, all, 6)
			got, _, err = run(metric, 1<<32, fusionDiskPolicy{memoryLimit: 1, allowDiskUse: true}, false)
			require.NoError(t, err)
			require.Equal(t, all, got)
			_, ok := rows[2].VectorSearchScore()
			require.False(t, ok)
		})
	}
}
