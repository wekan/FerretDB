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

package types

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/util/must"
)

// TestCompare tests edge cases of the comparison.
func TestCompare(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		a        any
		b        any
		expected CompareResult
	}{
		"EmptyArrayCompareNullFieldArray": {
			a:        must.NotFail(NewArray()),
			b:        must.NotFail(NewArray(NullType{})),
			expected: Less,
		},
		"ArrayCompareNumber": {
			a:        must.NotFail(NewArray(int32(1))),
			b:        int32(2),
			expected: Less,
		},
		"NumberCompareArray": {
			a:        int32(1),
			b:        must.NotFail(NewArray(int32(2))),
			expected: Less,
		},
		"NullCompareEmptyArray": {
			b:        must.NotFail(NewArray()),
			a:        NullType{},
			expected: Less,
		},
		"EmptyDocumentCompareEmptyArrayUsesSortOrder": {
			a:        must.NotFail(NewDocument()),
			b:        must.NotFail(NewArray()),
			expected: Less,
		},
		"DocumentCompareEmptyArrayUsesSortOrder": {
			a:        must.NotFail(NewDocument("foo", "bar")),
			b:        must.NotFail(NewArray()),
			expected: Less,
		},
		"DocumentCompareArrayUsesSortOrder": {
			a: must.NotFail(NewDocument("foo", "bar")),
			b: must.NotFail(NewArray(
				must.NotFail(NewDocument("foo", "bar")),
			)),
			expected: Less,
		},
		"EmptyArrayCompareEmptyDocument": {
			a:        must.NotFail(NewArray()),
			b:        must.NotFail(NewDocument()),
			expected: Less,
		},
		"EmptyArrayCompareDocument": {
			a:        must.NotFail(NewArray()),
			b:        must.NotFail(NewDocument("foo", "bar")),
			expected: Less,
		},
		"ArrayCompareEqualDocument": {
			a: must.NotFail(NewArray(
				must.NotFail(NewDocument("foo", "a")),
				must.NotFail(NewDocument("foo", "b")),
				must.NotFail(NewDocument("foo", "bar")),
			)),
			b:        must.NotFail(NewDocument("foo", "bar")),
			expected: Equal,
		},
		"ArrayCompareGreaterDocument": {
			a: must.NotFail(NewArray(
				must.NotFail(NewDocument("foo", "a")),
				must.NotFail(NewDocument("foo", "b")),
				must.NotFail(NewDocument("foo", "baz")),
			)),
			b:        must.NotFail(NewDocument("foo", "bar")),
			expected: Greater,
		},
		"ArrayCompareLessDocument": {
			a: must.NotFail(NewArray(
				must.NotFail(NewDocument("foo", "a")),
				must.NotFail(NewDocument("foo", "b")),
				must.NotFail(NewDocument("foo", "bar")),
			)),
			b:        must.NotFail(NewDocument("foo", "baz")),
			expected: Less,
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			res := Compare(tc.a, tc.b)
			require.Equal(t, tc.expected, res)
		})
	}
}

// TestNumericEqualityAlternatives checks storage candidates without rounding BSON keys.
func TestNumericEqualityAlternatives(t *testing.T) {
	t.Parallel()
	decimal := func(s string) Decimal128 { return must.NotFail(primitive.ParseDecimal128(s)) }
	for _, tc := range []struct {
		value any
		want  []any
	}{
		{int64(math.MinInt64), []any{int64(math.MinInt64), float64(math.MinInt64)}},
		{int64(math.MaxInt64), []any{int64(math.MaxInt64)}},
		{float64(math.MaxInt64), []any{float64(math.MaxInt64)}},
		{decimal("9007199254740993"), []any{int64(9007199254740993)}},
		{decimal("-0.000"), []any{int64(0)}},
		{decimal("2.50"), []any{2.5}},
		{decimal("0.1"), nil},
		{decimal("1E+6000"), nil},
		{decimal("1E-6000"), nil},
		{decimal("-Infinity"), []any{math.Inf(-1)}},
	} {
		forms := NumericEqualityAlternatives(tc.value)
		require.Equal(t, tc.want, forms, "%v", tc.value)
		for _, form := range forms {
			require.Equal(t, Equal, CompareForAggregation(tc.value, form))
		}
	}
	forms := NumericEqualityAlternatives(decimal("NaN"))
	require.Len(t, forms, 1)
	require.True(t, math.IsNaN(forms[0].(float64)))
}
