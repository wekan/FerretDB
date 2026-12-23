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

package operators

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/cockroachdb/apd/v3"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// numberValue reports whether v is a numeric BSON value (int32, int64 or float64).
func numberValue(v any) bool {
	switch v.(type) {
	case int32, int64, float64:
		return true
	default:
		return false
	}
}

// IsNullish reports whether an aggregation input is missing, null or BSON undefined.
func IsNullish(v any) bool {
	return v == nil || isNullValue(v)
}

// isNullValue reports whether v is nullish, including a missing value resolved to Null.
func isNullValue(v any) bool {
	switch v.(type) {
	case types.NullType, types.UndefinedType:
		return true
	default:
		return false
	}
}

// toFloat64 converts a numeric BSON value to float64.
// It panics for non-numeric values, so numberValue must be checked first.
func toFloat64(v any) float64 {
	switch v := v.(type) {
	case int32:
		return float64(v)
	case int64:
		return float64(v)
	case float64:
		return v
	default:
		panic(fmt.Sprintf("not a number: %T", v))
	}
}

// add represents `$add` operator.
type add struct {
	args []any
}

// newAdd returns `$add` operator that returns the sum of its numeric operands.
func newAdd(args ...any) (Operator, error) {
	return &add{args: args}, nil
}

// Process implements Operator interface.
func (o *add) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *add) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	var integerTotal int64
	var doubleTotal float64
	var decimalTotal types.Decimal128
	var hasDate, hasLong, useDouble, useDecimal bool
	for _, arg := range o.args {
		v, err := EvaluateExpressionContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			return types.Null, nil
		}

		if date, ok := v.(time.Time); ok {
			if hasDate {
				return nil, handlererrors.NewCommandErrorMsg(16612, "only one date allowed in an $add expression")
			}
			if useDecimal {
				integerTotal, err = roundedDateMilliseconds(decimalTotal)
				if err != nil {
					return nil, err
				}
			} else if useDouble {
				integerTotal, err = roundedDateMilliseconds(doubleTotal)
				if err != nil {
					return nil, err
				}
			}
			hasDate = true
			v = date.UnixMilli()
		}
		_, decimal := v.(types.Decimal128)
		if !decimal && !numberValue(v) {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				fmt.Sprintf("$add only supports numeric or date types, not %s", handlerparams.AliasFromType(v)),
				"$add",
			)
		}
		if hasDate {
			delta, err := roundedDateMilliseconds(v)
			if err != nil {
				return nil, err
			}
			var ok bool
			integerTotal, ok = checkedAdd(integerTotal, delta)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(15, "date overflow")
			}
			continue
		}

		if useDecimal || decimal {
			var prior any = decimalTotal
			if !useDecimal {
				prior = integerTotal
				if useDouble {
					prior = doubleTotal
				}
			}
			decimalTotal, err = decimalArithmetic((*apd.Context).Add, prior, v)
			if err != nil {
				return nil, err
			}
			useDecimal = true
			continue
		}

		if useDouble {
			doubleTotal += toFloat64(v)
			continue
		}
		if f, ok := v.(float64); ok {
			doubleTotal = float64(integerTotal) + f
			useDouble = true
			continue
		}
		_, isLong := v.(int64)
		hasLong = hasLong || isLong
		if result, ok := checkedAdd(integerTotal, intValue(v)); ok {
			integerTotal = result
		} else {
			doubleTotal = float64(integerTotal) + toFloat64(v)
			useDouble = true
		}
	}

	switch {
	case hasDate:
		return time.UnixMilli(integerTotal).UTC(), nil
	case useDecimal:
		return decimalTotal, nil
	case useDouble:
		return doubleTotal, nil
	case hasLong:
		return integerTotal, nil
	default:
		return intResult(integerTotal), nil
	}
}

func checkedAdd(a, b int64) (int64, bool) {
	result := a + b
	return result, (a^result)&(b^result) >= 0
}

// subtract represents `$subtract` operator.
type subtract struct {
	args []any
}

// newSubtract returns `$subtract` operator that subtracts the second operand from the first.
func newSubtract(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$subtract",
			fmt.Sprintf("Expression $subtract takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &subtract{args: args}, nil
}

// Process implements Operator interface.
func (o *subtract) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *subtract) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	first, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	second, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(first) || isNullValue(second) {
		return types.Null, nil
	}

	if date, ok := first.(time.Time); ok {
		switch rhs := second.(type) {
		case time.Time:
			// Date-to-date differences use a signed 64-bit duration.
			return date.UnixMilli() - rhs.UnixMilli(), nil
		case int32, int64, float64, types.Decimal128:
			return subtractDateMilliseconds(date, rhs)
		}
	}
	_, leftDecimal := first.(types.Decimal128)
	_, rightDecimal := second.(types.Decimal128)
	if !leftDecimal && !numberValue(first) || !rightDecimal && !numberValue(second) {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("can't $subtract %s from %s", handlerparams.AliasFromType(second), handlerparams.AliasFromType(first)),
			"$subtract",
		)
	}

	if leftDecimal || rightDecimal {
		return decimalArithmetic((*apd.Context).Sub, first, second)
	}

	_, leftFloat := first.(float64)
	_, rightFloat := second.(float64)
	if !leftFloat && !rightFloat {
		if result, ok := checkedSubtract(intValue(first), intValue(second)); ok {
			return intResult(result, first, second), nil
		}
	}
	return toFloat64(first) - toFloat64(second), nil
}

func checkedSubtract(a, b int64) (int64, bool) {
	result := a - b
	return result, (a^b)&(a^result) >= 0
}

func subtractDateMilliseconds(date time.Time, value any) (time.Time, error) {
	delta, err := roundedDateMilliseconds(value)
	if err != nil {
		return time.Time{}, err
	}
	if result, ok := checkedSubtract(date.UnixMilli(), delta); ok {
		return time.UnixMilli(result).UTC(), nil
	}
	return time.Time{}, handlererrors.NewCommandErrorMsg(15, "date overflow")
}

func roundedDateMilliseconds(value any) (int64, error) {
	if d, ok := value.(types.Decimal128); ok {
		return roundedDecimalMilliseconds(d)
	}
	if n, ok := value.(float64); ok {
		value = math.Round(n)
	}
	delta, err := coerceNumericLong(value)
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(15, "date overflow")
	}
	return delta, nil
}

// multiply represents `$multiply` operator.
type multiply struct {
	args []any
}

// newMultiply returns `$multiply` operator that returns the product of its numeric operands.
func newMultiply(args ...any) (Operator, error) {
	return &multiply{args: args}, nil
}

// Process implements Operator interface.
func (o *multiply) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *multiply) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	integerProduct := int64(1)
	doubleProduct := 1.0
	var decimalProduct types.Decimal128
	var useDouble, hasLong, useDecimal bool
	for _, arg := range o.args {
		v, err := EvaluateExpressionContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			return types.Null, nil
		}
		_, decimal := v.(types.Decimal128)
		if !decimal && !numberValue(v) {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				fmt.Sprintf("$multiply only supports numeric types, not %s", handlerparams.AliasFromType(v)),
				"$multiply",
			)
		}

		if useDecimal || decimal {
			var prior any = decimalProduct
			if !useDecimal {
				prior = integerProduct
				if useDouble {
					prior = doubleProduct
				}
			}
			decimalProduct, err = decimalArithmetic((*apd.Context).Mul, prior, v)
			if err != nil {
				return nil, err
			}
			useDecimal = true
			continue
		}

		// Track the double product from the start. Converting only when the
		// integer product overflows can give a differently rounded result.
		doubleProduct *= toFloat64(v)
		_, isDouble := v.(float64)
		if useDouble || isDouble {
			useDouble = true
			continue
		}

		_, isLong := v.(int64)
		hasLong = hasLong || isLong
		n := intValue(v)
		product := integerProduct * n
		if n != 0 && (product/n != integerProduct || n == -1 && integerProduct == math.MinInt64) {
			useDouble = true
		}
		integerProduct = product
	}
	if useDecimal {
		return decimalProduct, nil
	}
	if useDouble {
		return doubleProduct, nil
	}
	if hasLong {
		return integerProduct, nil
	}
	return intResult(integerProduct), nil
}

// divide represents `$divide` operator.
type divide struct {
	args []any
}

// newDivide returns `$divide` operator that divides the first operand by the second.
func newDivide(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$divide",
			fmt.Sprintf("Expression $divide takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &divide{args: args}, nil
}

// Process implements Operator interface.
func (o *divide) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *divide) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	first, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	second, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(first) || isNullValue(second) {
		return types.Null, nil
	}

	_, leftDecimal := first.(types.Decimal128)
	right, rightDecimal := second.(types.Decimal128)
	if !leftDecimal && !numberValue(first) || !rightDecimal && !numberValue(second) {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("$divide only supports numeric types, not %s and %s", handlerparams.AliasFromType(first), handlerparams.AliasFromType(second)),
			"$divide",
		)
	}

	if rightDecimal && decimalZero(right) || !rightDecimal && toFloat64(second) == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"can't $divide by zero",
			"$divide",
		)
	}

	if leftDecimal || rightDecimal {
		return decimalArithmetic(aggregations.DecimalQuo, first, second)
	}

	return toFloat64(first) / toFloat64(second), nil
}

// mod represents `$mod` operator.
type mod struct {
	args []any
}

// newMod returns `$mod` operator that returns the remainder of dividing the first operand by the second.
func newMod(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$mod",
			fmt.Sprintf("Expression $mod takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &mod{args: args}, nil
}

// Process implements Operator interface.
func (o *mod) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *mod) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	first, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	second, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(first) || isNullValue(second) {
		return types.Null, nil
	}

	_, leftDecimal := first.(types.Decimal128)
	_, rightDecimal := second.(types.Decimal128)
	if !leftDecimal && !numberValue(first) || !rightDecimal && !numberValue(second) {
		return nil, handlererrors.NewCommandErrorMsg(16611,
			fmt.Sprintf("$mod only supports numeric types, not %s and %s", handlerparams.AliasFromType(first), handlerparams.AliasFromType(second)))
	}

	if leftDecimal || rightDecimal {
		return decimalRemainder(first, second)
	}

	divisor := toFloat64(second)
	if divisor == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(16610),
			"can't $mod by zero",
			"$mod",
		)
	}

	_, firstFloat := first.(float64)
	_, secondFloat := second.(float64)

	if firstFloat || secondFloat {
		return math.Mod(toFloat64(first), divisor), nil
	}

	return intResult(intValue(first)%intValue(second), first, second), nil
}

// intValue returns the int64 value of an int32 or int64 value.
// It panics for other types, so numberValue must be checked first.
func intValue(v any) int64 {
	switch v := v.(type) {
	case int32:
		return int64(v)
	case int64:
		return int64(v)
	default:
		panic(fmt.Sprintf("not an integer: %T", v))
	}
}

// intResult returns result typed as int32 when all operands are int32 and the
// result fits into int32, otherwise it returns int64. It mirrors how MongoDB
// widens integer arithmetic results.
func intResult(result int64, operands ...any) any {
	hasInt64 := false

	for _, v := range operands {
		if _, ok := v.(int64); ok {
			hasInt64 = true
		}
	}

	if !hasInt64 && result <= math.MaxInt32 && result >= math.MinInt32 {
		return int32(result)
	}

	return result
}

// check interfaces
var (
	_ Operator = (*add)(nil)
	_ Operator = (*subtract)(nil)
	_ Operator = (*multiply)(nil)
	_ Operator = (*divide)(nil)
	_ Operator = (*mod)(nil)
)
