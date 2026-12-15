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
	"errors"
	"math"
	"math/big"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type windowCalculus struct {
	input      any
	unitMillis int64
}

// calculusValue keeps finite coordinates and readings exact, and retains
// IEEE 754 values that cannot be represented by a rational number.
type calculusValue struct {
	exact     *big.Rat
	nonFinite float64
	original  any
}

func (v calculusValue) float64() float64 {
	if v.exact == nil {
		return v.nonFinite
	}
	result, _ := v.exact.Float64()
	return result
}

func newCalculusValue(value any) (calculusValue, bool) {
	if exact := seriesCoordinate(value); exact != nil {
		return calculusValue{exact: exact}, true
	}
	number, ok := value.(float64)
	return calculusValue{nonFinite: number}, ok
}

type trapezoidPrefix struct {
	area             big.Rat
	positiveInfinity int
	negativeInfinity int
	nan              int
	invalidIndex     int
	invalidInput     error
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
	positions := make([]calculusValue, len(part))
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, _ := doc.GetByPath(path)
		_, date := value.(time.Time)
		if date != (spec.unitMillis != 0) {
			return windowRangeError(out.op + " requires a date sort value with a unit, or a numeric sort value without one")
		}
		position, ok := newCalculusValue(value)
		_, decimal := value.(types.Decimal128)
		if !ok && !(decimal && out.op == "$derivative") {
			return windowRangeError(out.op + " requires numeric or date sort values")
		}
		position.original = value
		positions[i] = position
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
				if math.IsNaN(positions[lo].nonFinite) {
					value = math.NaN()
				} else {
					value = integral[hi].difference(&integral[lo], spec.unitMillis)
				}
			} else {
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

// integralPrefixes stores finite area and counts of non-finite segments
// separately. An expired NaN or infinity cannot contaminate later frames.
func (s *windowCalculus) integralPrefixes(ctx context.Context, part []*types.Document, positions []calculusValue) ([]trapezoidPrefix, error) {
	prefix := make([]trapezoidPrefix, len(part))
	var previous calculusValue
	var previousValid bool
	var width, area big.Rat
	half := big.NewRat(1, 2)
	invalidIndex := -1
	var invalidInput error
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpression(s.input, doc)
		current, valid := newCalculusValue(value)
		if _, numeric := toFloat64(value); !numeric && err == nil {
			err = windowRangeError("$integral input must evaluate to a number")
		}
		valid = valid && err == nil
		if !valid {
			invalidIndex, invalidInput = i, err
		}
		entry := &prefix[i]
		entry.invalidIndex, entry.invalidInput = invalidIndex, invalidInput
		if i != 0 {
			prior := &prefix[i-1]
			entry.area.Set(&prior.area)
			entry.positiveInfinity, entry.negativeInfinity, entry.nan = prior.positiveInfinity, prior.negativeInfinity, prior.nan
			left, right := positions[i-1], positions[i]
			if previousValid && valid {
				if left.exact != nil && right.exact != nil && previous.exact != nil && current.exact != nil {
					width.Sub(right.exact, left.exact)
					area.Add(previous.exact, current.exact)
					area.Mul(&area, &width).Mul(&area, half)
					entry.area.Add(&entry.area, &area)
				} else {
					delta := right.float64() - left.float64()
					if left.exact != nil && right.exact != nil {
						width.Sub(right.exact, left.exact)
						delta, _ = width.Float64()
					}
					segment := (previous.float64() + current.float64()) * delta / 2
					switch {
					case math.IsNaN(segment):
						entry.nan++
					case math.IsInf(segment, 1):
						entry.positiveInfinity++
					case math.IsInf(segment, -1):
						entry.negativeInfinity++
					}
				}
			}
		}
		previous, previousValid = current, valid
	}
	return prefix, nil
}

func (p *trapezoidPrefix) difference(from *trapezoidPrefix, unit int64) float64 {
	positive := p.positiveInfinity != from.positiveInfinity
	negative := p.negativeInfinity != from.negativeInfinity
	switch {
	case p.nan != from.nan || positive && negative:
		return math.NaN()
	case positive:
		return math.Inf(1)
	case negative:
		return math.Inf(-1)
	}
	var area big.Rat
	area.Sub(&p.area, &from.area)
	if unit != 0 {
		area.Quo(&area, new(big.Rat).SetInt64(unit))
	}
	result, _ := area.Float64()
	return result
}

func (s *windowCalculus) derivative(part []*types.Document, positions []calculusValue, lo, hi int) (any, error) {
	start, end := positions[lo], positions[hi]
	var width big.Rat
	if start.exact != nil && end.exact != nil {
		width.Sub(end.exact, start.exact)
		if width.Sign() == 0 && lo == hi {
			return types.Null, nil
		}
	}
	left, err := operators.EvaluateExpression(s.input, part[lo])
	if err != nil {
		return nil, err
	}
	right, err := operators.EvaluateExpression(s.input, part[hi])
	if err != nil {
		return nil, err
	}
	if !windowStatisticsNumeric(left) || !windowStatisticsNumeric(right) {
		return nil, windowRangeError("$derivative input must evaluate to a number")
	}
	_, leftDecimal := left.(types.Decimal128)
	_, rightDecimal := right.(types.Decimal128)
	_, startDecimal := start.original.(types.Decimal128)
	_, endDecimal := end.original.(types.Decimal128)
	if leftDecimal || rightDecimal || startDecimal || endDecimal {
		return s.decimalDerivative(left, right, start.original, end.original)
	}
	leftFloat, _ := toFloat64(left)
	rightFloat, _ := toFloat64(right)
	if start.exact == nil || end.exact == nil {
		return (rightFloat - leftFloat) / (end.float64() - start.float64()), nil
	}
	if width.Sign() == 0 {
		return types.Null, nil
	}
	first, last := calculusNumber(left), calculusNumber(right)
	if first == nil || last == nil {
		dx, _ := width.Float64()
		return (rightFloat - leftFloat) / dx, nil
	}
	last.Sub(last, first).Quo(last, &width)
	if s.unitMillis != 0 {
		last.Mul(last, new(big.Rat).SetInt64(s.unitMillis))
	}
	result, _ := last.Float64()
	return result, nil
}

func (s *windowCalculus) decimalDerivative(left, right, start, end any) (any, error) {
	// Use the arithmetic operators so each intermediate result follows the
	// same BSON promotion and rounding as an equivalent aggregation expression.
	run, err := calculusArithmetic("$subtract", end, start)
	if err != nil {
		return nil, err
	}
	rise, err := calculusArithmetic("$subtract", right, left)
	if err != nil {
		return nil, err
	}
	slope, err := calculusArithmetic("$divide", rise, run)
	if err != nil {
		var commandErr *handlererrors.CommandError
		if errors.As(err, &commandErr) && commandErr.Code() == handlererrors.ErrBadValue {
			return types.Null, nil
		}
		return nil, err
	}
	if s.unitMillis != 0 {
		return calculusArithmetic("$multiply", slope, s.unitMillis)
	}
	return slope, nil
}

func calculusArithmetic(operator string, first, second any) (any, error) {
	args := must.NotFail(types.NewArray(first, second))
	expression := must.NotFail(types.NewDocument(operator, args))
	return operators.EvaluateExpression(expression, nil)
}

func calculusNumber(value any) *big.Rat {
	switch value.(type) {
	case int32, int64, float64:
		return seriesCoordinate(value)
	default:
		return nil
	}
}
