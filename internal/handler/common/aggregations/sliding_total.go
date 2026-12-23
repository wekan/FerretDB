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
	"math/big"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SlidingTotal keeps the arithmetic history of a removable window. Its
// current operands determine the result type, even after a wider type leaves.
type SlidingTotal struct {
	total                   NumericTotal
	decimals, doubles       int
	nan, positive, negative int
}

// Add includes one row entering the window.
func (s *SlidingTotal) Add(v any) { s.update(v, 1) }

// Remove subtracts a previously included row.
func (s *SlidingTotal) Remove(v any) { s.update(v, -1) }

func (s *SlidingTotal) update(v any, sign int) {
	t := &s.total
	switch n := v.(type) {
	case int32:
		delta := int64(n) * int64(sign)
		t.integers.Add(&t.integers, big.NewInt(delta))
		t.addDouble(float64(delta))
	case int64:
		// Keep exact integers even while a double is present.
		if sign > 0 {
			t.integers.Add(&t.integers, big.NewInt(n))
			t.addLong(n)
		} else {
			t.integers.Sub(&t.integers, big.NewInt(n))
			if n == math.MinInt64 {
				// Its inverse needs two signed operands. Adding the
				// final unit also folds the residual into the sum.
				t.addLong(math.MaxInt64)
				t.addDouble(1)
			} else {
				t.addLong(-n)
			}
		}
	case float64:
		s.doubles += sign
		if !s.special(math.IsNaN(n), math.IsInf(n, 1), math.IsInf(n, -1), sign) {
			t.addDouble(n * float64(sign))
		}
	case types.Decimal128:
		s.decimals += sign
		if !s.special(n.IsNaN(), n.IsInf() > 0, n.IsInf() < 0, sign) {
			if t.decimal == nil {
				t.decimal = apd.New(0, 0)
			}
			d := parseAccumulatorDecimal(n.String())
			if sign < 0 {
				d.Negative = !d.Negative
			}
			must.NotFail(decimalTotalContext.Add(t.decimal, t.decimal, d))
		}
	default:
		return
	}
	t.count += sign
}

// Track special values outside the finite total so they can expire.
func (s *SlidingTotal) special(nan, pos, neg bool, sign int) bool {
	switch {
	case nan:
		s.nan += sign
	case pos:
		s.positive += sign
	case neg:
		s.negative += sign
	default:
		return false
	}
	return true
}

// Result returns the current sum or average.
func (s *SlidingTotal) Result(average bool) any {
	t := &s.total
	if s.nan+s.positive+s.negative > 0 {
		value := math.NaN()
		if s.nan == 0 && (s.positive == 0 || s.negative == 0) {
			value = math.Inf(s.positive - s.negative)
		}
		if s.decimals > 0 {
			return must.NotFail(primitive.ParseDecimal128(doubleAccumulatorDecimal(value).String()))
		}
		return value
	}
	if s.decimals > 0 {
		if average {
			return t.Average()
		}
		return t.Sum()
	}
	if average {
		if t.count == 0 {
			return types.Null
		}
		return t.doubleSum() / float64(t.count)
	}
	if s.doubles > 0 || !t.integers.IsInt64() {
		return t.doubleSum()
	}
	n := t.integers.Int64()
	if n >= math.MinInt32 && n <= math.MaxInt32 {
		return int32(n)
	}
	return n
}
