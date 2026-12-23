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

type calculusValue struct {
	original any
}

func newCalculusValue(value any) (calculusValue, bool) {
	_, date := value.(time.Time)
	return calculusValue{original: value}, date || windowStatisticsNumeric(value)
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

func parseWindowCalculus(ctx context.Context, name string, value any) (*windowCalculus, error) {
	doc, ok := value.(*types.Document)
	if !ok {
		return nil, rangeParseError(name + " expects an object")
	}
	result := new(windowCalculus)
	iter := doc.Iterator()
	defer iter.Close()
	for range doc.Len() {
		key, arg, err := iter.Next()
		if err != nil {
			return nil, err
		}
		switch key {
		case "input":
			if err := operators.ValidateExpressionSyntax(ctx, arg); err != nil {
				return nil, err
			}
			result.input = arg
		case "unit":
			unit, ok := arg.(string)
			if !ok {
				return nil, rangeParseError("'unit' must be a string")
			}
			if utcDateUnitMonths[unit] != 0 {
				return nil, handlererrors.NewCommandErrorMsg(5490710, "unit must be 'week' or smaller")
			}
			result.unitMillis = utcDateUnitMillis[unit]
			if result.unitMillis == 0 {
				return nil, rangeParseError("unknown time unit value: " + unit)
			}
		default:
			return nil, rangeParseError(name + " got unexpected argument: " + key)
		}
	}
	if result.input == nil {
		return nil, rangeParseError(name + " requires an 'input' expression")
	}
	return result, nil
}

func (s *windowCalculus) position(op string, value any) (calculusValue, error) {
	position, ok := newCalculusValue(value)
	_, date := value.(time.Time)
	fail := func(code handlererrors.ErrorCode, msg string) (calculusValue, error) {
		return calculusValue{}, handlererrors.NewCommandErrorMsg(code, op+msg)
	}
	if op == "$integral" {
		switch {
		case !ok:
			return fail(5423900, " requires numeric or date sort values")
		case s.unitMillis != 0 && !date:
			return fail(5423901, " with 'unit' expects the sortBy field to be a Date")
		case s.unitMillis == 0 && date:
			return fail(5423902, " without 'unit' expects the sortBy field to be numeric")
		}
	} else {
		switch {
		case s.unitMillis != 0 && !date:
			return fail(5624900, " with 'unit' expects the sortBy field to be a Date")
		case s.unitMillis == 0 && date:
			return fail(5624901, " requires a unit for date sort values")
		case !ok:
			return fail(5624902, " without 'unit' expects the sortBy field to be numeric")
		}
	}
	return position, nil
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
		position, err := spec.position(out.op, value)
		if err != nil {
			return err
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
			err = handlererrors.NewCommandErrorMsg(5423900, "$integral input must evaluate to a number")
		}
		if err != nil {
			invalidIndex, invalidInput = i, err
			value = nil
		}
		currentNaN := integralInputNaN(value) || integralInputNaN(positions[i].original)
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
	start, end := positions[lo].original, positions[hi].original
	left, err := operators.EvaluateExpressionContext(ctx, s.input, part[lo])
	if err != nil {
		return nil, err
	}
	right, err := operators.EvaluateExpressionContext(ctx, s.input, part[hi])
	if err != nil {
		return nil, err
	}
	for _, v := range []any{left, right} {
		switch v.(type) {
		case nil, types.NullType, types.UndefinedType:
			return nil, handlererrors.NewCommandErrorMsg(5624903, "$derivative input must not be null or missing")
		case time.Time:
		default:
			if !windowStatisticsNumeric(v) {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$derivative inputs must be numbers or dates")
			}
		}
	}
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
