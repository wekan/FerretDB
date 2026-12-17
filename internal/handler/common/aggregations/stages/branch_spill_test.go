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

func TestBranchSpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	ctx := context.Background()
	doc := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	rows := []*types.Document{
		doc("_id", int32(1), "a", int32(2), "b", int32(4)),
		doc("_id", int32(2), "a", types.Null),
		doc("_id", int32(3), "a", arr()),
		doc("_id", int32(4)),
		doc("_id", int32(5), "a", arr(int32(3), int32(2)), "b", int32(7)),
	}
	for i, row := range rows {
		row.SetScore(float64(i), nil)
	}
	run := func(stage aggregations.Stage, allow bool) ([]*types.Document, int64, error) {
		BindAggregationSources([]aggregations.Stage{stage}, allow, nil)
		input := iterator.Values(iterator.ForSlice(rows))
		closer := iterator.NewMultiCloser(input)
		defer closer.Close()
		stats := make([]aggregations.StageExecutionStats, 1)
		out, err := aggregations.ProcessPipelineWithStats(ctx, input, closer, []aggregations.Stage{stage}, stats)
		if err != nil {
			return nil, stats[0].Spills, err
		}
		docs, err := iterator.ConsumeValues(out)
		return docs, stats[0].Spills, err
	}
	tiny := fusionDiskPolicy{memoryLimit: 1}
	fields := doc("a", int32(1), "b", int32(-1))
	ordered := &sort{fields: fields, disk: tiny}
	got, spills, err := run(ordered, true)
	require.NoError(t, err)
	require.EqualValues(t, 6, spills)
	require.Equal(t, []*types.Document{rows[2], rows[1], rows[3], rows[4], rows[0]}, got)
	sampled := &sample{size: 3, disk: tiny}
	got, spills, err = run(sampled, true)
	require.NoError(t, err)
	require.EqualValues(t, 1, spills)
	require.Len(t, got, 3)
	seen := map[int32]bool{}
	for _, d := range got {
		id := must.NotFail(d.Get("_id")).(int32)
		require.False(t, seen[id])
		seen[id] = true
		require.Equal(t, rows[id-1], d)
	}
	for _, stage := range []aggregations.Stage{ordered, sampled} {
		_, spills, err = run(stage, false)
		var commandError *handlererrors.CommandError
		require.ErrorAs(t, err, &commandError)
		require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
		require.Zero(t, spills)
	}
	reservoir := &fusionPayloads{policy: fusionDiskPolicy{memoryLimit: 512, allowDiskUse: true}}
	defer reservoir.Close()
	_, err = reservoir.add(ctx, rows[0])
	require.NoError(t, err)
	_, err = reservoir.add(ctx, rows[1])
	require.NoError(t, err)
	require.Nil(t, reservoir.file)
	large := doc("payload", strings.Repeat("x", 1024))
	require.NoError(t, reservoir.replaceSample(ctx, 0, large))
	require.NotNil(t, reservoir.file)
	require.NoError(t, reservoir.replaceSample(ctx, 1, rows[4]))
	require.NoError(t, reservoir.swapOffsets(0, 1))
	require.Equal(t, rows[4], must.NotFail(reservoir.read(ctx, 0)))
	require.Equal(t, large, must.NotFail(reservoir.read(ctx, 1)))
	reservoir.Close()
	require.Empty(t, must.NotFail(os.ReadDir(temp)))
}
