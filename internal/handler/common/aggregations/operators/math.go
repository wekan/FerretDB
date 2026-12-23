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
	"math/big"
	"strconv"
	"strings"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// mathOp represents a single-argument math operator.
type mathOp struct {
	name        string
	arg         any
	preserveInt bool
	compute     func(float64) float64
}

// newMathOp returns a constructor for the single-argument math operator with the
// given name computing compute over its numeric operand.
func newMathOp(name string, preserveInt bool, compute func(float64) float64) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 argument. %d were passed in.", name, len(args)),
			)
		}

		return &mathOp{name: name, arg: args[0], preserveInt: preserveInt, compute: compute}, nil
	}
}

// newAbs returns `$abs` operator.
func newAbs(args ...any) (Operator, error) {
	return newMathOp("$abs", true, math.Abs)(args...)
}

// newCeil returns `$ceil` operator.
func newCeil(args ...any) (Operator, error) {
	return newMathOp("$ceil", true, math.Ceil)(args...)
}

// newFloor returns `$floor` operator.
func newFloor(args ...any) (Operator, error) {
	return newMathOp("$floor", true, math.Floor)(args...)
}

// newTrunc returns `$trunc`, which rounds toward zero.
func newTrunc(args ...any) (Operator, error) {
	return newRounding("$trunc", false)(args...)
}

// newSqrt returns `$sqrt` operator.
func newSqrt(args ...any) (Operator, error) {
	return newMathOp("$sqrt", false, math.Sqrt)(args...)
}

// newExp returns `$exp` operator.
func newExp(args ...any) (Operator, error) {
	return newMathOp("$exp", false, math.Exp)(args...)
}

// newSigmoid uses the same arithmetic expression as MongoDB to preserve
// numeric promotion and Decimal128 rounding at each step.
func newSigmoid(args ...any) (Operator, error) {
	input := args[0]
	switch v := input.(type) {
	case *types.Array:
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$sigmoid only supports numeric types, not array")
	case string:
		if !strings.HasPrefix(v, "$") {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$sigmoid only supports numeric types, not string")
		}
	}

	multiplyArgs := must.NotFail(types.NewArray(int32(-1), input))
	negated := must.NotFail(types.NewDocument("$multiply", multiplyArgs))
	exponent := must.NotFail(types.NewDocument("$exp", negated))
	addArgs := must.NotFail(types.NewArray(int32(1), exponent))
	denominator := must.NotFail(types.NewDocument("$add", addArgs))
	return newDivide(int32(1), denominator)
}

// newLn returns `$ln` operator.
func newLn(args ...any) (Operator, error) {
	return newMathOp("$ln", false, math.Log)(args...)
}

// Process implements Operator interface.
func (o *mathOp) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *mathOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(v) {
		return types.Null, nil
	}

	if decimal, ok := v.(types.Decimal128); ok {
		switch o.name {
		case "$abs":
			h, l := decimal.GetBytes()
			return primitive.NewDecimal128(h&^(1<<63), l), nil
		case "$ceil":
			return quantizeDecimal(decimal, 0, apd.RoundCeiling, false)
		case "$floor":
			return quantizeDecimal(decimal, 0, apd.RoundFloor, false)
		case "$degreesToRadians":
			return decimalArithmetic((*apd.Context).Mul, decimal, decimalPiOver180)
		case "$radiansToDegrees":
			return decimalArithmetic((*apd.Context).Mul, decimal, decimal180OverPi)
		case "$sinh", "$cosh":
			return decimalHyperbolicSineCosine(o.name, decimal)
		case "$sin", "$cos", "$tan":
			return decimalCircular(o.name, decimal)
		case "$asin", "$acos":
			return decimalInverseCircular(o.name, decimal)
		case "$atan":
			return decimalAtan2(decimal, int32(1), true)
		case "$asinh", "$acosh":
			return decimalInverseHyperbolic(o.name, decimal)
		case "$tanh", "$atanh":
			return decimalHyperbolicTangent(o.name, decimal)
		case "$sqrt", "$exp", "$ln", "$log10":
			return decimalTranscendental(o.name, decimal)
		}
	}

	if !numberValue(v) {
		return nil, handlererrors.NewCommandErrorMsg(28765,
			fmt.Sprintf("%s only supports numeric types, not %s", o.name, handlerparams.AliasFromType(v)))
	}

	if o.preserveInt {
		if _, isDouble := v.(float64); !isDouble {
			if o.name != "$abs" {
				return v, nil
			}
			n, err := coerceNumericLong(v)
			if err != nil {
				return nil, err
			}
			if n == math.MinInt64 {
				return nil, handlererrors.NewCommandErrorMsg(28680, "can't take $abs of long long min")
			}
			if n < 0 {
				n = -n
			}
			return intResult(n, v), nil
		}
	}

	value := toFloat64(v)
	switch {
	case o.name == "$sqrt" && value < 0:
		return nil, handlererrors.NewCommandErrorMsg(28714, "$sqrt's argument must be greater than or equal to 0")
	case o.name == "$ln" && value <= 0:
		return nil, handlererrors.NewCommandErrorMsg(28766,
			fmt.Sprintf("$ln's argument must be a positive number, but is %s", expressionDiagnostic(value)))
	case o.name == "$log10" && value <= 0:
		return nil, handlererrors.NewCommandErrorMsg(28761,
			fmt.Sprintf("$log10's argument must be a positive number, but is %s", expressionDiagnostic(value)))
	}
	if err := trigDomainError(o.name, value); err != nil {
		return nil, err
	}
	return o.compute(value), nil
}

// rounding represents the `$round` and `$trunc` operators which accept an
// optional place argument: `{$round: [<number>, <place>]}`.
type rounding struct {
	name    string
	number  any
	place   any
	nearest bool
}

// newRounding returns a constructor for a rounding operator (`$round` or
// `$trunc`) with the given name and rounding mode.
func newRounding(name string, nearest bool) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes at least 1 argument, and at most 2 arguments.", name),
			)
		}

		op := &rounding{name: name, number: args[0], nearest: nearest}
		if len(args) == 2 {
			op.place = args[1]
		}

		return op, nil
	}
}

// newRound returns `$round` operator.
func newRound(args ...any) (Operator, error) {
	return newRounding("$round", true)(args...)
}

// Process implements Operator interface.
func (o *rounding) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *rounding) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.number, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(v) {
		return types.Null, nil
	}
	decimal, isDecimal := v.(types.Decimal128)
	if !isDecimal && !numberValue(v) {
		return nil, handlererrors.NewCommandErrorMsg(51081,
			fmt.Sprintf("%s only supports numeric types, not %s", o.name, handlerparams.AliasFromType(v)))
	}

	place := int64(0)
	if o.place != nil {
		p, err := EvaluateExpressionContext(ctx, o.place, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(p) {
			return types.Null, nil
		}
		var integral bool
		if d, ok := p.(types.Decimal128); ok {
			place, err = decimalToInt64(d)
			integral = err == nil && types.CompareForAggregation(d, place) == types.Equal
		} else {
			if !numberValue(p) {
				return nil, handlererrors.NewCommandErrorMsg(16004,
					fmt.Sprintf("can't convert from BSON type %s to long", handlerparams.AliasFromType(p)))
			}
			place, err = coerceNumericLong(p)
			if err != nil {
				return nil, err
			}
			_, err = handlerparams.GetWholeNumberParam(p)
			integral = err == nil
		}
		if !integral || place < math.MinInt32 || place > math.MaxInt32 {
			return nil, handlererrors.NewCommandErrorMsg(51082,
				fmt.Sprintf("precision argument to  %s must be a integral value", o.name))
		}
		if place < -20 || place > 100 {
			return nil, handlererrors.NewCommandErrorMsg(51083,
				fmt.Sprintf("cannot apply %s with precision value %d value must be in [-20, 100]", o.name, place))
		}
	}

	if isDecimal {
		mode := apd.RoundDown
		if o.nearest {
			mode = apd.RoundHalfEven
		}
		return quantizeDecimal(decimal, -int32(place), mode, true)
	}
	if f, ok := v.(float64); ok {
		return o.roundDouble(f, place), nil
	}
	if place >= 0 {
		return v, nil
	}

	n, _ := coerceNumericLong(v)
	quantum := new(big.Int).Exp(big.NewInt(10), big.NewInt(-place), nil)
	ticks := roundQuotient(big.NewInt(n), quantum, o.nearest)
	result := ticks.Mul(ticks, quantum)
	if !result.IsInt64() {
		return nil, handlererrors.NewCommandErrorMsg(51080,
			fmt.Sprintf("invalid conversion from rounded result in %s (number: %d, precision: %d)", o.name, n, place))
	}
	out := result.Int64()
	// MongoDB 8.0 widens int32 results above MaxInt32. It narrows negative
	// results to int32, including those below MinInt32.
	if _, ok := v.(int32); ok && out <= math.MaxInt32 {
		return int32(out), nil
	}
	return out, nil
}

func (o *rounding) roundDouble(value float64, place int64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value == 0 {
		return value
	}

	// Convert the binary double to a 34-digit decimal before quantizing.
	formatted := strconv.FormatFloat(value, 'e', 33, 64)
	_, exponent, _ := strings.Cut(formatted, "e")
	magnitude, _ := strconv.Atoi(exponent)
	if int64(magnitude)+place >= 34 {
		// The requested place adds more precision than Decimal128 can hold.
		return value
	}
	decimal, _ := new(big.Rat).SetString(formatted)
	quantum := new(big.Rat)
	quantum.SetString("1e" + strconv.FormatInt(-place, 10))
	decimal.Quo(decimal, quantum)
	ticks := roundQuotient(decimal.Num(), decimal.Denom(), o.nearest)
	if ticks.Sign() == 0 {
		return math.Copysign(0, value)
	}
	digits := ticks.Text(10)
	if len(strings.TrimPrefix(digits, "-")) > 34 {
		return math.NaN()
	}
	result, _ := new(big.Rat).Mul(new(big.Rat).SetInt(ticks), quantum).Float64()
	return result
}

// roundQuotient rounds numerator/denominator to an integer, with ties to even
// in nearest mode and toward zero otherwise. The denominator is positive.
func roundQuotient(numerator, denominator *big.Int, nearest bool) *big.Int {
	whole, remainder := new(big.Int), new(big.Int)
	whole.QuoRem(numerator, denominator, remainder)
	if nearest {
		remainder.Abs(remainder).Lsh(remainder, 1)
		cmp := remainder.Cmp(denominator)
		if cmp > 0 || cmp == 0 && whole.Bit(0) != 0 {
			whole.Add(whole, big.NewInt(int64(numerator.Sign())))
		}
	}
	return whole
}

// coerceNumericLong truncates doubles toward zero before checking the int64 range.
func coerceNumericLong(value any) (int64, error) {
	number := value
	if n, ok := value.(float64); ok {
		number = math.Trunc(n)
	}
	if n, err := handlerparams.GetWholeNumberParam(number); err == nil {
		return n, nil
	}
	return 0, handlererrors.NewCommandErrorMsg(31109,
		fmt.Sprintf("Can't coerce out of range value %s to long", expressionDiagnostic(value)))
}

// logOp represents the `$log` operator: `{$log: [<number>, <base>]}`.
type logOp struct {
	number any
	base   any
}

// newLog returns `$log` operator that returns the log of a number in the given base.
func newLog(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$log",
			fmt.Sprintf("Expression $log takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &logOp{number: args[0], base: args[1]}, nil
}

// Process implements Operator interface.
func (o *logOp) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *logOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	number, err := EvaluateExpressionContext(ctx, o.number, doc)
	if err != nil {
		return nil, err
	}

	base, err := EvaluateExpressionContext(ctx, o.base, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(number) || isNullValue(base) {
		return types.Null, nil
	}

	_, decimalNumber := number.(types.Decimal128)
	_, decimalBase := base.(types.Decimal128)
	if !decimalNumber && !numberValue(number) {
		return nil, handlererrors.NewCommandErrorMsg(28756,
			fmt.Sprintf("$log's argument must be numeric, not %s", handlerparams.AliasFromType(number)))
	}
	if !decimalBase && !numberValue(base) {
		return nil, handlererrors.NewCommandErrorMsg(28757,
			fmt.Sprintf("$log's base must be numeric, not %s", handlerparams.AliasFromType(base)))
	}

	if decimalNumber || decimalBase {
		return decimalLog(number, base)
	}

	return doubleLog(toFloat64(number), toFloat64(base))
}

func doubleLog(x, b float64) (any, error) {
	if x <= 0 {
		return nil, handlererrors.NewCommandErrorMsg(28758,
			fmt.Sprintf("$log's argument must be a positive number, but is %s", expressionDiagnostic(x)))
	}
	if b <= 0 || b == 1 {
		return nil, handlererrors.NewCommandErrorMsg(28759,
			fmt.Sprintf("$log's base must be a positive number not equal to 1, but is %s", expressionDiagnostic(b)))
	}
	return math.Log(x) / math.Log(b), nil
}

// powOp represents the `$pow` operator: `{$pow: [<number>, <exponent>]}`.
type powOp struct {
	number   any
	exponent any
}

// newPow returns `$pow` operator that raises a number to the given exponent.
func newPow(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$pow",
			fmt.Sprintf("Expression $pow takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &powOp{number: args[0], exponent: args[1]}, nil
}

// Process implements Operator interface.
func (o *powOp) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *powOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	number, err := EvaluateExpressionContext(ctx, o.number, doc)
	if err != nil {
		return nil, err
	}

	exponent, err := EvaluateExpressionContext(ctx, o.exponent, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(number) || isNullValue(exponent) {
		return types.Null, nil
	}

	_, decimalBase := number.(types.Decimal128)
	_, decimalExponent := exponent.(types.Decimal128)
	if !decimalBase && !numberValue(number) {
		return nil, handlererrors.NewCommandErrorMsg(28762,
			fmt.Sprintf("$pow's base must be numeric, not %s", handlerparams.AliasFromType(number)))
	}
	if !decimalExponent && !numberValue(exponent) {
		return nil, handlererrors.NewCommandErrorMsg(28763,
			fmt.Sprintf("$pow's exponent must be numeric, not %s", handlerparams.AliasFromType(exponent)))
	}

	if decimalBase || decimalExponent {
		return decimalPower(number, exponent)
	}

	baseDouble, exponentDouble := toFloat64(number), toFloat64(exponent)
	if baseDouble == 0 && exponentDouble < 0 {
		return nil, handlererrors.NewCommandErrorMsg(28764, "$pow cannot take a base of 0 and a negative exponent")
	}
	_, baseIsDouble := number.(float64)
	_, exponentIsDouble := exponent.(float64)
	if baseIsDouble || exponentIsDouble {
		return math.Pow(baseDouble, exponentDouble), nil
	}

	b, _ := coerceNumericLong(number)
	e, _ := coerceNumericLong(exponent)
	switch {
	case e == 0 || b == 1:
		return intResult(1, number, exponent), nil
	case b == -1:
		if e%2 == 0 {
			return intResult(1, number, exponent), nil
		}
		return intResult(-1, number, exponent), nil
	case b == 0:
		return intResult(0, number, exponent), nil
	case e > 0 && e <= 63:
		result := new(big.Int).Exp(big.NewInt(b), big.NewInt(e), nil)
		if result.IsInt64() {
			return intResult(result.Int64(), number, exponent), nil
		}
	}
	return math.Pow(baseDouble, exponentDouble), nil
}

// check interfaces
var (
	_ Operator = (*mathOp)(nil)
	_ Operator = (*rounding)(nil)
	_ Operator = (*logOp)(nil)
	_ Operator = (*powOp)(nil)
)
