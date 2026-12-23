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

package aggregations

import (
	"math"
	"testing"

	"go.mongodb.org/mongo-driver/bson/primitive"
)

func TestDecimalNumericTotal(t *testing.T) {
	d := func(v string) primitive.Decimal128 {
		n, err := primitive.ParseDecimal128(v)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, tc := range []struct {
		values   []any
		sum, avg string
	}{
		{[]any{d("1.00"), 0.5}, "1.50", "0.75"},
		{[]any{d("0"), 1e20}, "100000000000000000000", "50000000000000000000"},
		{[]any{d("1"), 1e-10}, "1.000000000100000000000000003643220", "0.500000000050000000000000001821610"},
		{[]any{d("1.00"), int32(-1)}, "0.00", "0.00"},
		{[]any{d("1E+200")}, "1.000000000000000000000000000000000E+200", "1.000000000000000000000000000000000E+200"},
		{[]any{d("1E+200"), d("-1E+200")}, "0", "0"},
		{[]any{d("1E-6176"), d("0")}, "1E-6176", "0E-6176"},
		{[]any{d("3E-6176"), d("0")}, "3E-6176", "2E-6176"},
		{[]any{d("5E-6176"), d("0")}, "5E-6176", "2E-6176"},
		{[]any{d("1.0"), int64(math.MaxInt64)}, "9223372036854775808.0", "4611686018427387904.0"},
		{[]any{d("1"), math.Inf(1)}, "Infinity", "Infinity"},
		{[]any{d("0"), 1e16, 1.5, -1e16}, "1.5", "0.375"},
		{[]any{d("0"), 1e16, 1.5}, "10000000000000001.5", "3333333333333333.833333333333333333"},
		{[]any{d("1.00"), 0.25, 0.75}, "2.00", "0.6666666666666666666666666666666667"},
		{[]any{d("2"), 1.1, 2.2}, "5.300000000000000266453525910037570", "1.766666666666666755484508636679190"},
	} {
		var total NumericTotal
		for _, v := range tc.values {
			total.Add(v)
		}
		if sum, avg := total.Sum(), total.Average(); sum != d(tc.sum) || avg != d(tc.avg) {
			t.Errorf("%v got %v %v want %s %s", tc.values, sum, avg, tc.sum, tc.avg)
		}
	}
}

func TestSlidingTotalRemoval(t *testing.T) {
	var s SlidingTotal
	s.Add(int64(math.MinInt64))
	s.Add(int64(7))
	s.Add(0.5)
	s.Remove(int64(math.MinInt64))
	if got := s.Result(false); got != 7.5 {
		t.Fatalf("after MinInt64 expired: %v", got)
	}
	s.Remove(0.5)
	if got := s.Result(false); got != int32(7) {
		t.Fatalf("after double expired: %T %v", got, got)
	}
	s.Add(math.Inf(1))
	s.Add(math.Inf(-1))
	s.Add(math.NaN())
	for _, v := range []float64{math.NaN(), math.Inf(1)} {
		if !math.IsNaN(s.Result(true).(float64)) {
			t.Fatal("expected NaN average")
		}
		s.Remove(v)
	}
	if s.Result(false) != math.Inf(-1) {
		t.Fatal("expected negative infinity")
	}
	s.Remove(math.Inf(-1))
	if got := s.Result(true); got != 7.0 {
		t.Fatalf("after infinities expired: %v", got)
	}
}

func TestSlidingDeviationRounding(t *testing.T) {
	for _, tc := range []struct {
		values []float64
		width  int
		want   []any
	}{
		{[]float64{1, 2, 3, 3, 3, 3}, 3, []any{int32(0), 0.5, 0.816496580927726, 0.4714045207910316, int32(0), 0.0}},
		{[]float64{1.1, 2.2, 3.3, 4.4, 5.5}, 2, []any{int32(0), 0.55, 0.55, 0.5500000000000004, 0.55}},
		{[]float64{0, 2, 3, 4, 6, 9, 10}, 2, []any{int32(0), 1.0, 0.5, 0.4999999999999998, 1.0, 1.5, 0.5}},
	} {
		var s SlidingDeviation
		for i, v := range tc.values {
			s.Add(v)
			if i >= tc.width {
				s.Remove(tc.values[i-tc.width])
			}
			if got := s.Result(false); got != tc.want[i] {
				t.Errorf("%v row %d got %T %v want %T %v", tc.values, i, got, got, tc.want[i], tc.want[i])
			}
		}
	}
}
