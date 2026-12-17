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

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestSearchMatchSpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	ctx := context.Background()
	t.Run("SparseFields", func(t *testing.T) {
		m := searchMatches{ctx: ctx, policy: fusionDiskPolicy{memoryLimit: 80, allowDiskUse: true}}
		defer m.Close()
		m.beginClause(false)
		m.beginField()
		m.add(300, 0.5)
		m.add(1, 1)
		m.add(300, 0.25)
		m.add(129, 1)
		var slots []int64
		require.NoError(t, m.each(func(slot int64, weight float64) error {
			slots = append(slots, slot)
			if slot == 300 {
				require.Equal(t, 0.75, weight)
			}
			return nil
		}))
		require.Equal(t, []int64{1, 129, 300}, slots)
		m.beginField()
		m.add(1, 2)
		m.add(300, 3)
		require.Equal(t, 3, m.matched)
		slots = nil
		require.NoError(t, m.each(func(slot int64, weight float64) error { slots = append(slots, slot); return nil }))
		require.Equal(t, []int64{1, 300}, slots)
		require.NoError(t, m.file.Close())
		m.add(1, 1)
		require.Error(t, m.err)
	})
	d := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	rows := []*types.Document{
		d("a", "pear apple pear", "b", "lime apple"),
		d("a", "pear apple", "b", "apple pear"),
		d("a", "lime", "b", "lime"),
		d("a", "pear lime apple apple apple"),
		d("a", "apple", "b", "pear lime"),
	}
	run := func(name string, policy fusionDiskPolicy) ([]*types.Document, int64, error) {
		text := d("path", must.NotFail(types.NewArray("a", "b")), "query", "pear lime apple pear", "matchCriteria", "all")
		stage, err := newSearch(d(name, d("text", text)))
		require.NoError(t, err)
		search := stage.(*textSearch)
		search.disk = policy
		input := iterator.Values(iterator.ForSlice(rows))
		closer := iterator.NewMultiCloser(input)
		defer func() { closer.Close(); require.Empty(t, must.NotFail(os.ReadDir(temp))) }()
		stats := new(aggregations.StageExecutionStats)
		out, err := search.ProcessWithStats(ctx, input, closer, stats)
		if err != nil {
			return nil, stats.Spills, err
		}
		docs, err := iterator.ConsumeValues(out)
		return docs, stats.Spills, err
	}
	for _, name := range []string{"$search", "$searchMeta"} {
		want, spills, err := run(name, defaultFusionDiskPolicy())
		require.NoError(t, err)
		require.Zero(t, spills)
		if name == "$search" {
			require.Len(t, want, 3)
		} else {
			require.Equal(t, []*types.Document{d("count", d("lowerBound", int64(3)))}, want)
		}
		for _, budget := range []int64{1, 80, 160} {
			got, spills, err := run(name, fusionDiskPolicy{memoryLimit: budget, allowDiskUse: true})
			require.NoError(t, err)
			require.Equal(t, want, got)
			require.Positive(t, spills)
			if name == "$searchMeta" {
				require.EqualValues(t, 1, spills, "reuse one file across documents")
			}
		}
	}
	_, spills, err := run("$searchMeta", fusionDiskPolicy{memoryLimit: 160})
	var cmd *handlererrors.CommandError
	require.ErrorAs(t, err, &cmd)
	require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, cmd.Code())
	require.Zero(t, spills)
}
