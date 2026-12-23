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

func TestSearchSynonymSpill(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	ctx := context.Background()
	d := func(v ...any) *types.Document { return must.NotFail(types.NewDocument(v...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	rule := func(input string, outputs ...any) *types.Document {
		return d("mappingType", "explicit", "input", arr(input), "synonyms", arr(outputs...))
	}
	rules := []*types.Document{
		rule("big", "huge"),
		rule("big apple", "new york", "nyc"),
		d("mappingType", "equivalent", "synonyms", arr("car", "vehicle", "motor car")),
		rule("big apple", "city", "new york"),
		rule("unrelated", "ignored"),
	}
	var rows []*types.Document
	for _, title := range []string{"new york vehicle", "nyc motor car", "city car", "car city", "huge apple car", "big apple car", "new york busy car", "new yorker car"} {
		rows = append(rows, d("title", title))
	}
	slop := 0
	query, analyzer := "big apple car", "lucene.standard"
	run := func(name string, phrase bool, policy fusionDiskPolicy, source []*types.Document) ([]*types.Document, int64, error) {
		text := d("path", "title", "query", query, "synonyms", "places")
		if !phrase {
			text.Set("matchCriteria", "all")
		}
		operator := "text"
		if slop > 0 {
			operator = "phrase"
			text.Set("slop", int32(slop))
		}
		stage, err := newSearch(d(name, d(operator, text)))
		require.NoError(t, err)
		search := stage.(*textSearch)
		search.disk = policy
		mapping := d("name", "places", "analyzer", analyzer, "source", d("collection", "rules"))
		require.NoError(t, search.bindTextIndex(d("analyzer", analyzer, "mappings", d("dynamic", true), "synonyms", arr(mapping))))
		search.open = func(_ context.Context, name string) (types.DocumentsIterator, error) {
			require.Equal(t, "rules", name)
			return iterator.Values(iterator.ForSlice(source)), nil
		}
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
	tiny := fusionDiskPolicy{memoryLimit: 1, allowDiskUse: true}
	for _, phrase := range []bool{false, true} {
		count := 5
		if phrase {
			count = 3
		}
		for _, name := range []string{"$search", "$searchMeta"} {
			want, spills, err := run(name, phrase, defaultFusionDiskPolicy(), rules)
			require.NoError(t, err)
			require.Zero(t, spills)
			if name == "$search" {
				require.Len(t, want, count)
			} else {
				require.Equal(t, []*types.Document{d("count", d("lowerBound", int64(count)))}, want)
			}
			got, spills, err := run(name, phrase, tiny, append(rules, rules[1]))
			require.NoError(t, err)
			require.Greater(t, spills, int64(1))
			require.Equal(t, want, got)
		}
	}
	slop = 1
	for _, name := range []string{"$search", "$searchMeta"} {
		want, _, err := run(name, true, defaultFusionDiskPolicy(), rules)
		require.NoError(t, err)
		if name == "$search" {
			require.Len(t, want, 4)
		} else {
			require.Equal(t, []*types.Document{d("count", d("lowerBound", int64(4)))}, want)
		}
		got, spills, err := run(name, true, tiny, append(rules, rules[1]))
		require.NoError(t, err)
		require.Positive(t, spills)
		require.Equal(t, want, got)
	}
	slop = 0
	_, _, err := run("$searchMeta", false, fusionDiskPolicy{memoryLimit: 1}, rules)
	var cmd *handlererrors.CommandError
	require.ErrorAs(t, err, &cmd)
	require.Equal(t, handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed, cmd.Code())
	_, _, err = run("$searchMeta", false, tiny, append(rules, rule("unrelated", "")))
	require.ErrorContains(t, err, "Invalid synonym phrase")

	query, analyzer = "Київ книга", "lucene.ukrainian"
	rules = []*types.Document{rule("Києва книги", "Київ Київ")}
	rows = []*types.Document{d("title", "Києва Київ"), d("title", "Київ"), d("title", "Київ книга Києва")}
	for _, slop = range []int{0, 1} {
		want, _, err := run("$search", true, defaultFusionDiskPolicy(), rules)
		require.NoError(t, err)
		require.Len(t, want, 1+slop)
		got, spills, err := run("$search", true, tiny, rules)
		require.NoError(t, err)
		require.Positive(t, spills)
		require.Equal(t, want, got)
	}
}
