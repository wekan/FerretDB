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

package operators

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestSortCancellation(t *testing.T) {
	t.Parallel()
	arr := types.MakeArray(1024)
	for i := int32(1024); i > 0; i-- {
		arr.Append(i)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	comparisons := 0
	_, err := sortedValues(ctx, arr, func(a, b any) types.CompareResult {
		comparisons++
		if comparisons == 100 {
			cancel()
		}
		return types.CompareForAggregation(a, b)
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Less(t, comparisons, 512)
	require.Equal(t, int32(1024), must.NotFail(arr.Get(0)))
}

func TestSetOperationContext(t *testing.T) {
	t.Parallel()
	left, right := types.MakeArray(4), types.MakeArray(3)
	left.Append(int32(3), int64(1), float64(1), int32(2))
	right.Append(int32(1), int32(4), int32(4))
	doc := must.NotFail(types.NewDocument("left", left, "right", right))
	args := []any{"$left", "$right"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		op   Operator
		want any
	}{
		{&setUnion{args: args}, []any{int64(1), int32(2), int32(3), int32(4)}},
		{&setIntersection{args: args}, []any{int64(1)}},
		{&setDifference{args: args}, []any{int32(3), int32(2)}},
		{must.NotFail(newSetEquals(args...)), false},
		{must.NotFail(newSetIsSubset(args...)), false},
		{&sortArray{input: "$left", sort: must.NotFail(parseArraySortPattern(int32(1)))}, []any{int64(1), float64(1), int32(2), int32(3)}},
	} {
		op := tc.op.(contextualOperator)
		_, err := op.processWithContext(ctx, doc)
		require.ErrorIs(t, err, context.Canceled)
		got, err := tc.op.Process(doc)
		require.NoError(t, err)
		if arr, ok := got.(*types.Array); ok {
			values := make([]any, arr.Len())
			for i := range values {
				values[i] = must.NotFail(arr.Get(i))
			}
			got = values
		}
		require.Equal(t, tc.want, got)
	}
}

func TestSetDifferenceCapacity(t *testing.T) {
	t.Parallel()
	const limit = setDifferencePreallocLimit
	for _, tc := range []struct{ left, right, want int }{
		{0, 0, 0},
		{5, 0, 5},
		{1, limit - 2, limit - 1},
		{limit - 1, 1, limit},
		{1, math.MaxInt, limit},
		{math.MaxInt, 1, limit},
		{math.MaxInt, math.MaxInt, limit},
	} {
		require.Equal(t, tc.want, setDifferenceCapacity(tc.left, tc.right))
	}
}

func TestSetDifferenceBeyondPreallocation(t *testing.T) {
	t.Parallel()
	const n = setDifferencePreallocLimit + 2
	left := types.MakeArray(n)
	for i := range n {
		left.Append(int32(i))
	}
	right := must.NotFail(types.NewArray(int32(0)))
	doc := must.NotFail(types.NewDocument("left", left, "right", right))
	op := must.NotFail(newSetDifference("$left", "$right"))
	got, err := op.Process(doc)
	require.NoError(t, err)
	result := got.(*types.Array)
	require.Equal(t, n-1, result.Len())
	require.Equal(t, int32(1), must.NotFail(result.Get(0)))
	require.Equal(t, int32(n-1), must.NotFail(result.Get(n-2)))
}
