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

type integralPoint struct {
	segment      any
	invalidIndex int
	invalidInput error
	nanCount     int
}

type integralTotal struct {
	lo, hi int
	sum    windowNumericTotal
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

	var integral []integralPoint
	total := integralTotal{hi: -1}
	if out.op == "$integral" {
		integral, err = spec.integralPoints(ctx, part, positions)
		if err != nil {
			return err
		}
	}
	sortValues, err := frameSortValues(ctx, part, out.window)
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
				value, err = total.result(ctx, integral, lo, hi, spec.unitMillis)
				if err != nil {
					return err
				}
			} else {
				value, err = spec.derivative(ctx, part, positions, lo, hi)
				if err != nil {
					return err
				}
			}
		}
		outputs[i].Set(out.field, value)
	}
	return nil
}

// integralPoints evaluates each input and computes each trapezoid once, using
// BSON arithmetic at each step. An input error is reported if it enters a frame.
func (s *windowCalculus) integralPoints(ctx context.Context, part []*types.Document, positions []calculusValue) ([]integralPoint, error) {
	points := make([]integralPoint, len(part))
	var previous any
	invalidIndex := -1
	var invalidInput error
	nanCount := 0
	previousNaN := false
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpressionContext(ctx, s.input, doc)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && !windowStatisticsNumeric(value) {
			err = windowRangeError("$integral input must evaluate to a number")
		}
		if err != nil {
			invalidIndex, invalidInput = i, err
			value = nil
		}
		currentNaN := integralInputNaN(value) || math.IsNaN(positions[i].nonFinite)
		if currentNaN {
			nanCount++
		}
		point := &points[i]
		point.invalidIndex, point.invalidInput, point.nanCount = invalidIndex, invalidInput, nanCount
		if previous != nil && value != nil && !previousNaN && !currentNaN {
			point.segment, err = integralSegment(positions[i-1].original, positions[i].original, previous, value)
			if err != nil {
				return nil, err
			}
		}
		previous, previousNaN = value, currentNaN
	}
	return points, nil
}

func integralInputNaN(value any) bool {
	switch value := value.(type) {
	case types.Decimal128:
		return value.IsNaN()
	case float64:
		return math.IsNaN(value)
	default:
		return false
	}
}

func integralSegment(left, right, previous, current any) (any, error) {
	width, err := windowArithmetic("$subtract", right, left)
	if err != nil {
		return nil, err
	}
	height, err := windowArithmetic("$add", previous, current)
	if err != nil {
		return nil, err
	}
	area, err := windowArithmetic("$multiply", width, height)
	if err != nil {
		return nil, err
	}
	return windowArithmetic("$divide", area, float64(2))
}

func (t *integralTotal) result(ctx context.Context, points []integralPoint, lo, hi int, unit int64) (any, error) {
	// Frames advance in sort order. Add new trapezoids before removing
	// expired ones so the Decimal128 running total rounds in window order.
	for i := max(t.hi+1, lo+1); i <= hi; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t.sum.update(points[i].segment, 1)
	}
	for i := t.lo + 1; i <= min(lo, t.hi); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t.sum.update(points[i].segment, -1)
	}
	t.lo, t.hi = lo, hi

	before := 0
	if lo > 0 {
		before = points[lo-1].nanCount
	}
	if points[hi].nanCount > before {
		return math.NaN(), nil
	}

	value, err := t.sum.result()
	if err != nil {
		return nil, err
	}
	if unit == 0 {
		return value, nil
	}
	return windowArithmetic("$divide", value, unit)
}

func (s *windowCalculus) derivative(ctx context.Context, part []*types.Document, positions []calculusValue, lo, hi int) (any, error) {
	start, end := positions[lo], positions[hi]
	var width big.Rat
	if start.exact != nil && end.exact != nil {
		width.Sub(end.exact, start.exact)
		if width.Sign() == 0 && lo == hi {
			return types.Null, nil
		}
	}
	left, err := operators.EvaluateExpressionContext(ctx, s.input, part[lo])
	if err != nil {
		return nil, err
	}
	right, err := operators.EvaluateExpressionContext(ctx, s.input, part[hi])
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
	run, err := windowArithmetic("$subtract", end, start)
	if err != nil {
		return nil, err
	}
	rise, err := windowArithmetic("$subtract", right, left)
	if err != nil {
		return nil, err
	}
	slope, err := windowArithmetic("$divide", rise, run)
	if err != nil {
		var commandErr *handlererrors.CommandError
		if errors.As(err, &commandErr) && commandErr.Code() == handlererrors.ErrBadValue {
			return types.Null, nil
		}
		return nil, err
	}
	if s.unitMillis != 0 {
		return windowArithmetic("$multiply", slope, s.unitMillis)
	}
	return slope, nil
}

func windowArithmetic(operator string, first, second any) (any, error) {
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
