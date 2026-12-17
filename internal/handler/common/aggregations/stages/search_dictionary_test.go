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

func TestSearchDictionarySpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	ctx := context.Background()
	d := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	rows := []*types.Document{
		d("a", "applz applz", "b", "pear"),
		d("a", "applb", "b", "peaz"),
		d("a", "appla appla", "b", "peaa"),
		d("a", "apple", "b", "pear"),
		d("b", "apple pear"),
	}
	run := func(name string, policy fusionDiskPolicy, inputDocs []*types.Document) ([]*types.Document, int64, error) {
		clause := d("query", "apple pear apple", "path", must.NotFail(types.NewArray("a", "b")), "matchCriteria", "all", "fuzzy", d("maxExpansions", int32(2), "maxEdits", int32(1)))
		stage, err := newSearch(d(name, d("text", clause)))
		require.NoError(t, err)
		search := stage.(*textSearch)
		search.disk = policy
		input := iterator.Values(iterator.ForSlice(inputDocs))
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
		want, spills, err := run(name, defaultFusionDiskPolicy(), rows)
		require.NoError(t, err)
		require.Zero(t, spills)
		if name == "$search" {
			require.Len(t, want, 3)
		} else {
			require.Equal(t, []*types.Document{d("count", d("lowerBound", int64(3)))}, want)
		}
		for _, limit := range []int64{1, 450} {
			got, spills, err := run(name, fusionDiskPolicy{memoryLimit: limit, allowDiskUse: true}, rows)
			require.NoError(t, err)
			require.Greater(t, spills, int64(1))
			require.Equal(t, want, got)
		}
	}
	// The input fits, but the variant dictionary alone crosses the limit.
	_, _, err := run("$searchMeta", fusionDiskPolicy{memoryLimit: 300}, rows[3:4])
	var commandError *handlererrors.CommandError
	require.ErrorAs(t, err, &commandError)
	require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, commandError.Code())
	freq := searchFrequencies{memory: make(map[int64]int64)}
	defer freq.Close()
	require.NoError(t, freq.increment(ctx, 10, fusionDiskPolicy{memoryLimit: 1, allowDiskUse: true}, nil))
	require.Zero(t, freq.get(5))
	require.NoError(t, freq.increment(ctx, 10, defaultFusionDiskPolicy(), nil))
	require.EqualValues(t, 2, freq.get(10))
	require.NoError(t, freq.file.Close())
	freq.get(10)
	require.Error(t, freq.err)
}
