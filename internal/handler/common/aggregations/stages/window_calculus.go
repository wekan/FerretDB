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
	"math/big"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
)

type windowCalculus struct {
	input      any
	unitMillis int64
}

type trapezoidPrefix struct {
	area         big.Rat
	invalidIndex int
	invalidInput error
}

func parseWindowCalculus(name string, value any) (*windowCalculus, error) {
	doc, ok := value.(*types.Document)
	if !ok || !doc.Has("input") || doc.Len() > 1 && (!doc.Has("unit") || doc.Len() != 2) {
		return nil, windowRangeError(name + " requires 'input' and accepts an optional 'unit'")
	}
	result := new(windowCalculus)
	result.input, _ = doc.Get("input")
	if raw, err := doc.Get("unit"); err == nil {
		unit, _ := raw.(string)
		result.unitMillis = utcDateUnitMillis[unit]
		if result.unitMillis == 0 {
			return nil, windowRangeError(name + " requires a fixed-duration time unit")
		}
	}
	return result, nil
}

func (s *setWindowFields) computeCalculus(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	path, err := types.NewPathFromString(s.sortBy.Command())
	if err != nil {
		return err
	}
	spec := out.calculus
	positions := make([]*big.Rat, len(part))
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, _ := doc.GetByPath(path)
		_, date := value.(time.Time)
		if date != (spec.unitMillis != 0) {
			return windowRangeError(out.op + " requires a date sort value with a unit, or a numeric sort value without one")
		}
		positions[i] = seriesCoordinate(value)
		if positions[i] == nil {
			return windowRangeError(out.op + " requires finite numeric or date sort values")
		}
	}

	var integral []trapezoidPrefix
	if out.op == "$integral" {
		integral, err = spec.integralPrefixes(ctx, part, positions)
		if err != nil {
			return err
		}
	}
	sortValues, err := frameSortValues(part, out.window)
	if err != nil {
		return err
	}
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}
		var value any = types.Null
		if lo <= hi {
			if integral != nil {
				if integral[hi].invalidIndex >= lo {
					return integral[hi].invalidInput
				}
				var area big.Rat
				area.Sub(&integral[hi].area, &integral[lo].area)
				if spec.unitMillis != 0 {
					area.Quo(&area, new(big.Rat).SetInt64(spec.unitMillis))
				}
				value, _ = area.Float64()
			} else if lo < hi {
				value, err = spec.derivative(part, positions, lo, hi)
				if err != nil {
					return err
				}
			}
		}
		outputs[i].Set(out.field, value)
	}
	return nil
}

// integralPrefixes stores the sum of trapezoids up to each row. Subtracting
// frame endpoints then takes constant time without floating-point cancellation.
func (s *windowCalculus) integralPrefixes(ctx context.Context, part []*types.Document, positions []*big.Rat) ([]trapezoidPrefix, error) {
	prefix := make([]trapezoidPrefix, len(part))
	var previous *big.Rat
	var width, area big.Rat
	half := big.NewRat(1, 2)
	invalidIndex := -1
	var invalidInput error
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpression(s.input, doc)
		current := calculusNumber(value)
		if current == nil && err == nil {
			err = windowRangeError("$integral input must evaluate to a finite number")
		}
		if err != nil {
			// A row outside the requested frame does not invalidate its area.
			invalidIndex, invalidInput = i, err
		}
		prefix[i].invalidIndex, prefix[i].invalidInput = invalidIndex, invalidInput
		if i != 0 {
			prefix[i].area.Set(&prefix[i-1].area)
			if previous != nil && current != nil {
				width.Sub(positions[i], positions[i-1])
				area.Add(previous, current)
				area.Mul(&area, &width)
				area.Mul(&area, half)
				prefix[i].area.Add(&prefix[i].area, &area)
			}
		}
		previous = current
	}
	return prefix, nil
}

func (s *windowCalculus) derivative(part []*types.Document, positions []*big.Rat, lo, hi int) (any, error) {
	left, err := operators.EvaluateExpression(s.input, part[lo])
	if err != nil {
		return nil, err
	}
	right, err := operators.EvaluateExpression(s.input, part[hi])
	if err != nil {
		return nil, err
	}
	start, end := calculusNumber(left), calculusNumber(right)
	if start == nil || end == nil {
		return nil, windowRangeError("$derivative input must evaluate to a finite number")
	}
	var width big.Rat
	width.Sub(positions[hi], positions[lo])
	if width.Sign() == 0 {
		return types.Null, nil
	}
	end.Sub(end, start)
	end.Quo(end, &width)
	if s.unitMillis != 0 {
		end.Mul(end, new(big.Rat).SetInt64(s.unitMillis))
	}
	result, _ := end.Float64()
	return result, nil
}

func calculusNumber(value any) *big.Rat {
	switch value.(type) {
	case int32, int64, float64:
		return seriesCoordinate(value)
	default:
		return nil
	}
}
