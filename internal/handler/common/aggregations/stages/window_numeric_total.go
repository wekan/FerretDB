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
	"math"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
)

// windowNumericTotal adds and removes BSON numbers while keeping non-finite
// values out of the running finite total.
type windowNumericTotal struct {
	values                      aggregations.NumericTotal
	integers, doubles, decimals int
	positive, negative, nan     int
}

func (t *windowNumericTotal) update(operand any, sign int) {
	switch value := operand.(type) {
	case int32:
		t.integers += sign
		t.values.Add(int64(value) * int64(sign))
	case int64:
		t.integers += sign
		if value == math.MinInt64 && sign < 0 {
			t.values.Add(int64(math.MaxInt64))
			t.values.Add(int32(1))
		} else {
			t.values.Add(value * int64(sign))
		}
	case float64:
		t.doubles += sign
		switch {
		case math.IsNaN(value):
			t.nan += sign
		case math.IsInf(value, 1):
			t.positive += sign
		case math.IsInf(value, -1):
			t.negative += sign
		default:
			t.values.Add(value * float64(sign))
		}
	case types.Decimal128:
		t.decimals += sign
		switch {
		case value.IsNaN():
			t.nan += sign
		case value.IsInf() > 0:
			t.positive += sign
		case value.IsInf() < 0:
			t.negative += sign
		default:
			if sign < 0 {
				high, low := value.GetBytes()
				value = primitive.NewDecimal128(high^(uint64(1)<<63), low)
			}
			t.values.Add(value)
		}
	}
}

func (t *windowNumericTotal) result() (any, error) {
	var value any
	switch {
	case t.nan > 0 || t.positive > 0 && t.negative > 0:
		value = math.NaN()
	case t.positive > 0:
		value = math.Inf(1)
	case t.negative > 0:
		value = math.Inf(-1)
	case t.doubles == 0 && t.decimals == 0 && t.integers == 0:
		value = int32(0)
	default:
		value = t.values.Sum()
	}
	if number, ok := value.(float64); ok && t.decimals > 0 {
		decimal, err := operators.DecimalOperand(number)
		if err != nil {
			return nil, err
		}
		value, err = primitive.ParseDecimal128(decimal.String())
		if err != nil {
			return nil, err
		}
	} else if decimal, ok := value.(types.Decimal128); ok && t.decimals == 0 {
		number, err := operators.DecimalOperand(decimal)
		if err != nil {
			return nil, err
		}
		value, _ = number.Float64()
	}
	return value, nil
}
