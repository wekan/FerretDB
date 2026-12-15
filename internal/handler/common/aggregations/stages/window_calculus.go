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
	"strconv"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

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
	if decimal, ok := value.(types.Decimal128); ok {
		var n float64
		switch {
		case decimal.IsNaN():
			n = math.NaN()
		case decimal.IsInf() != 0:
			n = math.Inf(decimal.IsInf())
		}
		return calculusValue{nonFinite: n, original: value}, true
	}
	if exact := seriesCoordinate(value); exact != nil {
		return calculusValue{exact: exact, original: value}, true
	}
	number, ok := value.(float64)
	return calculusValue{nonFinite: number, original: value}, ok
}

type trapezoidPrefix struct {
	area             big.Rat
	positiveInfinity int
	negativeInfinity int
	nan              int
	decimalSegments  int
	decimalNaNPoints int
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
		if !ok {
			return windowRangeError(out.op + " requires numeric or date sort values")
		}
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
				if math.IsNaN(positions[lo].nonFinite) || integral[hi].hasDecimalNaN(integral, lo) {
					value = math.NaN()
				} else {
					value, err = integral[hi].difference(&integral[lo], spec.unitMillis)
					if err != nil {
						return err
					}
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
		if !windowStatisticsNumeric(value) && err == nil {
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
			entry.decimalSegments, entry.decimalNaNPoints = prior.decimalSegments, prior.decimalNaNPoints
			left, right := positions[i-1], positions[i]
			if previousValid && valid {
				if left.isDecimal() || right.isDecimal() || previous.isDecimal() || current.isDecimal() {
					if err := entry.addDecimalSegment(left, right, previous, current); err != nil {
						return nil, err
					}
				} else if left.exact != nil && right.exact != nil && previous.exact != nil && current.exact != nil {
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
		if positions[i].isDecimal() && math.IsNaN(positions[i].nonFinite) || current.isDecimal() && math.IsNaN(current.nonFinite) {
			entry.decimalNaNPoints++
		}
		previous, previousValid = current, valid
	}
	return prefix, nil
}

func (v calculusValue) isDecimal() bool {
	_, ok := v.original.(types.Decimal128)
	return ok
}

func (p *trapezoidPrefix) hasDecimalNaN(prefix []trapezoidPrefix, lo int) bool {
	return p.decimalNaNPoints > 0 && (lo == 0 || p.decimalNaNPoints > prefix[lo-1].decimalNaNPoints)
}

func (p *trapezoidPrefix) addDecimalSegment(left, right, previous, current calculusValue) error {
	if math.IsNaN(left.nonFinite) || math.IsNaN(right.nonFinite) || math.IsNaN(previous.nonFinite) || math.IsNaN(current.nonFinite) {
		p.nan++
		return nil
	}
	width, err := calculusArithmetic("$subtract", right.original, left.original)
	if err != nil {
		return err
	}
	height, err := calculusArithmetic("$add", previous.original, current.original)
	if err != nil {
		return err
	}
	area, err := calculusArithmetic("$multiply", width, height)
	if err != nil {
		return err
	}
	area, err = calculusArithmetic("$divide", area, float64(2))
	if err != nil {
		return err
	}
	decimal := area.(types.Decimal128)
	p.decimalSegments++
	switch {
	case decimal.IsNaN():
		p.nan++
	case decimal.IsInf() > 0:
		p.positiveInfinity++
	case decimal.IsInf() < 0:
		p.negativeInfinity++
	default:
		value, _ := new(big.Rat).SetString(decimal.String())
		p.area.Add(&p.area, value)
	}
	return nil
}

func (p *trapezoidPrefix) difference(from *trapezoidPrefix, unit int64) (any, error) {
	positive := p.positiveInfinity != from.positiveInfinity
	negative := p.negativeInfinity != from.negativeInfinity
	decimal := p.decimalSegments > from.decimalSegments
	var special float64
	switch {
	case p.nan != from.nan || positive && negative:
		special = math.NaN()
	case positive:
		special = math.Inf(1)
	case negative:
		special = math.Inf(-1)
	}
	if math.IsNaN(special) || math.IsInf(special, 0) {
		if decimal {
			return primitive.ParseDecimal128(strconv.FormatFloat(special, 'g', -1, 64))
		}
		return special, nil
	}
	var area big.Rat
	area.Sub(&p.area, &from.area)
	if decimal {
		value, err := windowDecimalRational(&area)
		if err != nil || unit == 0 {
			return value, err
		}
		return calculusArithmetic("$divide", value, unit)
	}
	if unit != 0 {
		area.Quo(&area, new(big.Rat).SetInt64(unit))
	}
	result, _ := area.Float64()
	return result, nil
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
