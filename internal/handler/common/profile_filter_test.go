// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestProfileFilter(t *testing.T) {
	t.Parallel()
	doc := func(fields ...any) *types.Document { return must.NotFail(types.NewDocument(fields...)) }
	array := func(items ...any) *types.Array { return must.NotFail(types.NewArray(items...)) }
	filter := doc("op", "query", "errCode", doc("$exists", false), "nreturned", doc("$gt", int32(0)),
		"$expr", doc("$gt", array("$docsExamined", doc("$multiply", array(int32(10), "$nreturned")))))
	compiled, err := CompileProfileFilter(filter)
	require.NoError(t, err)
	for _, tc := range []struct {
		examined, returned int64
		want               bool
	}{
		{20, 2, false}, {21, 2, true}, {21, 0, false}, {21, 3, false},
	} {
		record := doc("op", "query", "docsExamined", tc.examined, "nreturned", tc.returned)
		matched, err := compiled.Match(t.Context(), record)
		require.NoError(t, err)
		require.Equal(t, tc.want, matched, "%v", tc)
		record.Set("errCode", int32(2))
		matched, err = compiled.Match(t.Context(), record)
		require.NoError(t, err)
		require.False(t, matched)
	}
	// Profiling predicates must not broaden partial index eligibility.
	for _, predicate := range []*types.Document{
		doc("op", doc("$nin", array("insert"))), doc("errCode", doc("$exists", false)),
		doc("$nor", array(doc("op", "remove"))), doc("$expr", doc("$gt", array("$millis", int32(5)))),
	} {
		_, err := CompileProfileFilter(predicate)
		require.NoError(t, err)
		require.Error(t, ValidatePartialFilter(nil, predicate))
	}
}

func TestProfileRegex(t *testing.T) {
	t.Parallel()
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	query := types.Regex{Pattern: "^QUERY$", Options: "i"}
	prefix := types.Regex{Pattern: "^read"}
	filter := doc("op", doc("$in", arr(query, query)), "indexesUsed", doc("$all", arr(prefix)), "ns", doc("$not", types.Regex{Pattern: "^admin"}))
	p, err := CompileProfileFilter(filter)
	require.NoError(t, err)
	require.Len(t, p.patterns, 3)
	require.Error(t, ValidatePartialFilter(nil, filter))
	original := p.Document()
	original.Set("op", "insert")
	require.IsType(t, new(types.Document), must.NotFail(p.Document().Get("op")))
	record := doc("op", "query", "indexesUsed", arr("read_1"), "ns", "reports.items")
	matched, err := p.Match(t.Context(), record)
	require.NoError(t, err)
	require.True(t, matched)
	record.Set("ns", "admin.items")
	matched, err = p.Match(t.Context(), record)
	require.NoError(t, err)
	require.False(t, matched)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = p.Match(ctx, record)
	require.ErrorIs(t, err, context.Canceled)
	for _, n := range []int{32, 33} {
		patterns := types.MakeArray(n)
		for range n {
			patterns.Append(query)
		}
		_, err := CompileProfileFilter(doc("op", doc("$nin", patterns)))
		require.Equal(t, n == 33, err != nil)
	}
	for _, n := range []int{4095, 4096} {
		_, err := CompileProfileFilter(doc("op", doc("$regex", strings.Repeat("x", n), "$options", "i")))
		require.Equal(t, n == 4096, err != nil)
	}
	// A failed match must not turn a negated predicate into a positive match.
	limited, err := CompileProfileFilter(doc("op", doc("$not", types.Regex{Pattern: "(*LIMIT_MATCH=1)^(a+)+b$"})))
	require.NoError(t, err)
	matched, err = limited.Match(t.Context(), doc("op", "aaaaab"))
	require.Error(t, err)
	require.False(t, matched)

	for range 8 {
		t.Run("shared", func(t *testing.T) {
			t.Parallel()
			record := doc("op", "query", "indexesUsed", arr("read_2"), "ns", "reports.items")
			matched, err := p.Match(t.Context(), record)
			require.NoError(t, err)
			require.True(t, matched)
		})
	}
}
