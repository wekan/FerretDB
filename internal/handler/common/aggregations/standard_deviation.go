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
	"context"
	"math"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/types"
)

// StandardDeviation accumulates numeric BSON values with Welford's method.
type StandardDeviation struct {
	count            int64
	mean             float64
	squaredDeviation float64
}

// deviationNumber converts a numeric value to double and reports whether the
// input itself was non-finite. A finite Decimal128 can overflow as a double.
func deviationNumber(value any) (number float64, numeric, nonFinite bool) {
	switch value := value.(type) {
	case int32:
		return float64(value), true, false
	case int64:
		return float64(value), true, false
	case float64:
		return value, true, math.IsNaN(value) || math.IsInf(value, 0)
	case types.Decimal128:
		number, _ = strconv.ParseFloat(value.String(), 64)
		return number, true, value.IsNaN() || value.IsInf() != 0
	default:
		return 0, false, false
	}
}

// Add includes numeric values and ignores other BSON values.
func (s *StandardDeviation) Add(value any) {
	number, numeric, _ := deviationNumber(value)
	if !numeric {
		return
	}
	s.count++
	delta := number - s.mean
	s.mean += delta / float64(s.count)
	s.squaredDeviation += delta * (number - s.mean)
}

// Result returns the population or sample deviation, or null if there are
// too few numeric values.
func (s *StandardDeviation) Result(sample bool) any {
	divisor := s.count
	if sample {
		divisor--
	}
	if divisor <= 0 {
		return types.Null
	}
	return math.Sqrt(s.squaredDeviation / float64(divisor))
}

// WindowStandardDeviation scans the current frame. Left-unbounded frames use
// the group accumulator's arithmetic. Other frames use the removable-window
// update formula, whose first value initializes the sum without affecting
// the squared deviations.
func WindowStandardDeviation(ctx context.Context, values []any, sample, removesRows bool) (any, error) {
	if !removesRows {
		var deviation StandardDeviation
		for _, value := range values {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			deviation.Add(value)
		}
		return deviation.Result(sample), nil
	}

	var total, squared NumericTotal
	var count int64
	for _, value := range values {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		number, numeric, nonFinite := deviationNumber(value)
		if !numeric {
			continue
		}
		if nonFinite {
			return types.Null, nil
		}

		if count != 0 {
			delta := float64(count)*number - total.doubleSum()
			squared.addDouble(delta * delta / (float64(count) * float64(count+1)))
		}
		total.addDouble(number)
		count++
	}
	divisor := count
	if sample {
		divisor--
	}
	if divisor <= 0 {
		return types.Null, nil
	}
	m2 := squared.doubleSum()
	if m2 < 0 || !sample && count == 1 {
		return int32(0), nil
	}
	return math.Sqrt(m2 / float64(divisor)), nil
}
