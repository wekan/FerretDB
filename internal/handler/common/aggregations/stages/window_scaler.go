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
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

type windowScaler struct {
	input any
	min   any
	max   any
}

func parseWindowScaler(value any, window *windowSpec) (*windowScaler, error) {
	doc, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch, "$minMaxScaler requires an object", "$minMaxScaler")
	}
	input, err := doc.Get("input")
	if err != nil {
		return nil, windowScalerError("$minMaxScaler requires an 'input' expression")
	}
	for _, key := range doc.Keys() {
		switch key {
		case "input", "min", "max":
		default:
			return nil, windowScalerError("unknown $minMaxScaler field: " + key)
		}
	}
	scaler := &windowScaler{input: input, min: int32(0), max: int32(1)}
	if doc.Has("min") || doc.Has("max") {
		if !doc.Has("min") || !doc.Has("max") {
			return nil, windowScalerError("$minMaxScaler requires both 'min' and 'max' when specifying an output range")
		}
		scaler.min, err = scalerBound(doc, "min")
		if err != nil {
			return nil, err
		}
		scaler.max, err = scalerBound(doc, "max")
		if err != nil {
			return nil, err
		}
		if types.CompareForAggregation(scaler.min, scaler.max) != types.Less {
			return nil, windowScalerError("$minMaxScaler 'max' must be greater than 'min'")
		}
	}

	if window != nil {
		containsCurrent := window.lower.offset <= 0 && window.upper.offset >= 0
		if frame := window.rangeFrame; frame != nil {
			lower, _ := toFloat64(frame.lower)
			upper, _ := toFloat64(frame.upper)
			containsCurrent = lower <= 0 && upper >= 0
		}
		if !containsCurrent {
			return nil, windowScalerError("$minMaxScaler window must include the current document")
		}
	}
	return scaler, nil
}

func scalerBound(doc *types.Document, key string) (any, error) {
	operand, _ := doc.Get(key)
	value, err := operators.EvaluateConstant(operand, types.MakeDocument(0))
	if err != nil {
		return nil, windowScalerError("$minMaxScaler '" + key + "' must be a constant numeric expression")
	}
	if number, ok := toFloat64(value); !ok || math.IsNaN(number) {
		return nil, windowScalerError("$minMaxScaler '" + key + "' must be numeric")
	}
	return value, nil
}

func windowScalerError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse, message, "$minMaxScaler")
}

func computeWindowScaler(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	positions, err := frameSortValues(ctx, part, out.window)
	if err != nil {
		return err
	}
	values := make([]any, len(part))
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := operators.EvaluateExpressionContext(ctx, out.scaler.input, doc)
		if err != nil {
			return err
		}
		if _, ok := toFloat64(value); !ok {
			return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(10487001),
				"$minMaxScaler 'input' must evaluate to a number", "$minMaxScaler")
		}
		values[i] = value
	}

	// Both frame edges move forward through the sorted partition. Each index can
	// enter and leave each monotonic queue at most once.
	var minimum, maximum []int
	next := 0
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, positions)
		if err != nil {
			return err
		}
		if lo > i || hi < i {
			return windowScalerError("$minMaxScaler window must include the current document")
		}
		for ; next <= hi; next++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			minimum = appendScalerExtremum(minimum, values, next, types.Less)
			maximum = appendScalerExtremum(maximum, values, next, types.Greater)
		}
		for minimum[0] < lo {
			if err := ctx.Err(); err != nil {
				return err
			}
			minimum = minimum[1:]
		}
		for maximum[0] < lo {
			if err := ctx.Err(); err != nil {
				return err
			}
			maximum = maximum[1:]
		}
		outputs[i].Set(out.field, out.scaler.scale(values[i], values[minimum[0]], values[maximum[0]]))
	}
	return nil
}

func appendScalerExtremum(queue []int, values []any, next int, direction types.CompareResult) []int {
	for len(queue) > 0 && compareScalerNumbers(values[queue[len(queue)-1]], values[next]) != direction {
		queue = queue[:len(queue)-1]
	}
	return append(queue, next)
}

// MongoDB orders NaN before all other numeric values.
func compareScalerNumbers(left, right any) types.CompareResult {
	a, _ := toFloat64(left)
	b, _ := toFloat64(right)
	switch {
	case math.IsNaN(a) && math.IsNaN(b):
		return types.Equal
	case math.IsNaN(a):
		return types.Less
	case math.IsNaN(b):
		return types.Greater
	default:
		return types.CompareForAggregation(left, right)
	}
}

func (s *windowScaler) scale(value, low, high any) float64 {
	min, _ := toFloat64(s.min)
	if compareScalerNumbers(low, high) == types.Equal {
		return min
	}

	// Keep large integer differences and spans beyond the double range exact.
	x, a, b := calculusNumber(value), calculusNumber(low), calculusNumber(high)
	lower, upper := calculusNumber(s.min), calculusNumber(s.max)
	if x != nil && a != nil && b != nil && lower != nil && upper != nil {
		x.Sub(x, a).Quo(x, b.Sub(b, a))
		x.Mul(x, upper.Sub(upper, lower)).Add(x, lower)
		v, _ := x.Float64()
		return v
	}

	v, _ := toFloat64(value)
	l, _ := toFloat64(low)
	h, _ := toFloat64(high)
	max, _ := toFloat64(s.max)
	return (v-l)/(h-l)*(max-min) + min
}
