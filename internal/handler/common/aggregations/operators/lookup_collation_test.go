// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package operators

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestCollatedArrayLookup(t *testing.T) {
	t.Parallel()
	obj := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	values := arr("B", "A", "b", "a", "A")
	calls := 0
	ctx := aggregations.WithCollation(t.Context(), func(v any) any {
		calls++
		return strings.ToLower(v.(string))
	})
	for _, op := range []string{"$indexOfArray", "$in"} {
		t.Run(op, func(t *testing.T) {
			args := arr(values, "$needle", "$start", "$end")
			if op == "$in" {
				args = arr("$needle", values)
			}
			folded, constant, err := FoldConstantExpressionContext(ctx, obj(op, args))
			require.NoError(t, err)
			require.False(t, constant)
			check := func(scope context.Context, needle string, start, end int32, pos int32) {
				t.Helper()
				calls = 0
				got, err := EvaluateExpressionContext(scope, folded, obj("needle", needle, "start", start, "end", end))
				require.NoError(t, err)
				if op == "$in" {
					require.Equal(t, pos >= 0, got)
				} else {
					require.Equal(t, pos, got)
				}
			}
			child, cancel := context.WithCancel(ctx)
			defer cancel()
			check(child, "a", 0, 5, 1)
			require.Equal(t, 1, calls, "only the needle needs a new key")
			check(child, "x", 0, 5, -1)
			require.Equal(t, 1, calls)
			if op == "$indexOfArray" {
				check(child, "a", 2, 4, 3)
				check(child, "A", 2, 3, -1)
				check(child, "a", 4, 5, 4)
				check(child, "a", 5, 2, -1)
			}
			check(t.Context(), "a", 0, 5, 3)
			other := aggregations.WithCollation(ctx, func(v any) any { return v })
			check(other, "a", 0, 5, 3)
			check(child, "A", 0, 5, 1)
		})
	}
}
