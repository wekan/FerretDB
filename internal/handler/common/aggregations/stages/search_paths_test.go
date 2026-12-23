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

func TestSearchWildcardSpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	d := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	stage, err := newSearch(d("$search", d("text", d("path", d("wildcard", "*"), "query", "apple", "fuzzy", d("maxEdits", int32(1))))))
	require.NoError(t, err)
	search := stage.(*textSearch)
	run := func(ctx context.Context, key string, allowed bool) error {
		search.disk = fusionDiskPolicy{memoryLimit: 1, allowDiskUse: allowed}
		input := iterator.Values(iterator.ForSlice([]*types.Document{d(key, "applf"), d(key, "orange")}))
		closer := iterator.NewMultiCloser(input)
		defer func() { closer.Close(); require.Empty(t, must.NotFail(os.ReadDir(temp))) }()
		stats := new(aggregations.StageExecutionStats)
		out, err := search.ProcessWithStats(ctx, input, closer, stats)
		if err != nil {
			return err
		}
		docs, err := iterator.ConsumeValues(out)
		require.NoError(t, err)
		require.Len(t, docs, 1)
		require.True(t, docs[0].Has(key))
		require.Positive(t, stats.Spills)
		return nil
	}
	ctx := context.Background()
	require.NoError(t, run(ctx, "first", true))
	require.NoError(t, run(ctx, "second", true))
	require.Empty(t, search.discovered)
	var cmd *handlererrors.CommandError
	require.ErrorAs(t, run(ctx, "third", false), &cmd)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, run(canceled, "last", true), context.Canceled)
}
