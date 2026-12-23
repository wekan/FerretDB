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

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Round the conversion factors to Decimal128 before applying them.
var (
	decimalPiOver180 = must.NotFail(primitive.ParseDecimal128("0.01745329251994329576923690768488613"))
	decimal180OverPi = must.NotFail(primitive.ParseDecimal128("57.29577951308232087679815481410517"))
)

// newSin returns `$sin` operator.
func newSin(args ...any) (Operator, error) {
	return newMathOp("$sin", false, math.Sin)(args...)
}

// newCos returns `$cos` operator.
func newCos(args ...any) (Operator, error) {
	return newMathOp("$cos", false, math.Cos)(args...)
}

// newTan returns `$tan` operator.
func newTan(args ...any) (Operator, error) {
	return newMathOp("$tan", false, math.Tan)(args...)
}

// newAsin returns `$asin` operator.
func newAsin(args ...any) (Operator, error) {
	return newMathOp("$asin", false, math.Asin)(args...)
}

// newAcos returns `$acos` operator.
func newAcos(args ...any) (Operator, error) {
	return newMathOp("$acos", false, math.Acos)(args...)
}

// newAtan returns `$atan` operator.
func newAtan(args ...any) (Operator, error) {
	return newMathOp("$atan", false, math.Atan)(args...)
}

// newSinh returns `$sinh` operator.
func newSinh(args ...any) (Operator, error) {
	return newMathOp("$sinh", false, math.Sinh)(args...)
}

// newCosh returns `$cosh` operator.
func newCosh(args ...any) (Operator, error) {
	return newMathOp("$cosh", false, math.Cosh)(args...)
}

// newTanh returns `$tanh` operator.
func newTanh(args ...any) (Operator, error) {
	return newMathOp("$tanh", false, math.Tanh)(args...)
}

// newAsinh returns `$asinh` operator.
func newAsinh(args ...any) (Operator, error) {
	return newMathOp("$asinh", false, math.Asinh)(args...)
}

// newAcosh returns `$acosh` operator.
func newAcosh(args ...any) (Operator, error) {
	return newMathOp("$acosh", false, math.Acosh)(args...)
}

// newAtanh returns `$atanh` operator.
func newAtanh(args ...any) (Operator, error) {
	return newMathOp("$atanh", false, math.Atanh)(args...)
}

// roundBinary128Significand rounds a finite intermediate to the binary128
// significand. Callers handle exponents outside the normal range.
func roundBinary128Significand(x *apd.Decimal) error {
	q, _, err := big.ParseFloat(x.String(), 10, 113, big.ToNearestEven)
	if err != nil {
		return err
	}
	if q.Cmp(big.NewFloat(1)) == 0 || q.Cmp(big.NewFloat(-1)) == 0 {
		x.SetInt64(int64(q.Sign()))
		return nil
	}
	_, _, err = x.SetString(q.Text('e', 100))
	return err
}

// fullDecimalMagnitude fills the available digits without going below
// the minimum Decimal128 exponent.
func fullDecimalMagnitude(x *apd.Decimal) error {
	exponent := max(int32(primitive.MinDecimal128Exp), x.Exponent+int32(x.NumDigits())-34)
	_, err := decimalContext.Quantize(x, x, exponent)
	return err
}

// decimalHyperbolicSineCosine keeps the exponential's intermediate range
// wider than Decimal128 so that division by two can bring it back into range.
func decimalHyperbolicSineCosine(name string, value types.Decimal128) (types.Decimal128, error) {
	if value.IsNaN() {
		return value, nil
	}
	x, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	sine := name == "$sinh"
	negative := sine && x.Negative
	x.Negative = false
	one := apd.New(1, 0)
	switch {
	case x.Cmp(apd.New(15000, 0)) > 0:
		// Even half of exp(15000) exceeds the Decimal128 range.
		x.Form = apd.Infinite
	case x.Cmp(apd.New(1, -40)) <= 0:
		if !sine {
			x.Set(one)
		}
		if x.IsZero() {
			x.Exponent = -40
		} else if err := fullDecimalMagnitude(x); err != nil {
			return types.Decimal128{}, err
		}
	default:
		ctx := decimalContext.WithPrecision(100)
		ctx.MaxExponent, ctx.MinExponent = 6600, -6600
		ops := apd.MakeErrDecimal(ctx)
		var reciprocal apd.Decimal
		half := apd.New(5, -1)
		switch {
		case x.Cmp(one) <= 0:
			if err := roundBinary128Significand(x); err != nil {
				return types.Decimal128{}, err
			}
			ops.Exp(x, x)
			ops.Quo(&reciprocal, one, x)
			if sine {
				ops.Sub(x, x, &reciprocal)
			} else {
				ops.Add(x, x, &reciprocal)
			}
			ops.Mul(x, x, half)
			if err := roundBinary128Significand(x); err != nil {
				return types.Decimal128{}, err
			}
		case x.Cmp(apd.New(64, 0)) <= 0:
			if err := powerExponential(ctx, x, x); err != nil {
				return types.Decimal128{}, err
			}
			narrow := apd.MakeErrDecimal(&decimalContext)
			narrow.Quo(&reciprocal, one, x)
			narrow.Mul(&reciprocal, &reciprocal, half)
			if err := narrow.Err(); err != nil {
				return types.Decimal128{}, err
			}
			ops.Mul(x, x, half)
			if sine {
				ops.Sub(x, x, &reciprocal)
			} else {
				ops.Add(x, x, &reciprocal)
			}
		default:
			// Beyond 64 the reciprocal contribution rounds away. Split the
			// exponent to retain fractional digits and avoid binary128 overflow.
			var whole, frac apd.Decimal
			ops.Quantize(&whole, x, 0)
			ops.Sub(&frac, x, &whole)
			scale := whole.Cmp(apd.New(11000, 0)) > 0
			if scale {
				ops.Sub(&whole, &whole, apd.New(11000, 0))
			}
			if err := roundBinary128Significand(&frac); err != nil {
				return types.Decimal128{}, err
			}
			for _, part := range []*apd.Decimal{&whole, &frac} {
				ops.Exp(part, part)
				if err := roundBinary128Significand(part); err != nil {
					return types.Decimal128{}, err
				}
			}
			ops.Mul(x, &whole, &frac)
			ops.Mul(x, x, half)
			if err := roundBinary128Significand(x); err != nil {
				return types.Decimal128{}, err
			}
			if scale {
				if _, err := decimalContext.Round(x, x); err != nil {
					return types.Decimal128{}, err
				}
				factor, _, err := apd.NewFromString(decimalExp11000)
				if err != nil {
					return types.Decimal128{}, err
				}
				ops.Mul(x, x, factor)
			}
		}
		if err := ops.Err(); err != nil {
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
		}
	}
	x.Negative = negative
	if _, err := decimalContext.Round(x, x); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(x.String())
}

// tinyDecimalAsinh converts a positive magnitude through binary128.
// The cubic correction to asinh is negligible here. Subnormals are
// integer multiples of 2^-16494, with ties rounded to the even integer.
func tinyDecimalAsinh(x *apd.Decimal, negative bool) (types.Decimal128, error) {
	const precision = 113
	const scale = 16382 + precision - 1
	q := new(big.Float).SetPrec(precision)
	if _, ok := q.SetString(x.String()); !ok {
		return types.Decimal128{}, fmt.Errorf("invalid decimal magnitude %s", x)
	}
	if q.MantExp(nil) <= -16382 {
		// Start from the exact decimal coefficient to avoid double rounding
		// near the midpoint between adjacent subnormal values.
		numerator := x.Coeff.MathBigInt()
		numerator.Lsh(numerator, scale)
		denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(-int64(x.Exponent)), nil)
		var units, rem big.Int
		units.QuoRem(numerator, denominator, &rem)
		cmp := rem.Lsh(&rem, 1).Cmp(denominator)
		if cmp > 0 || cmp == 0 && units.Bit(0) == 1 {
			units.Add(&units, big.NewInt(1))
		}
		q.SetInt(&units)
		q.SetMantExp(q, -scale)
	}
	if negative {
		q.Neg(q)
	}
	if q.Sign() == 0 {
		return primitive.ParseDecimal128(q.Text('g', -1))
	}
	return primitive.ParseDecimal128(q.Text('e', 33))
}

// decimalInverseHyperbolic uses extra precision around 0 and 1, and
// avoids squaring large arguments whose logarithms are representable.
func decimalInverseHyperbolic(name string, value types.Decimal128) (types.Decimal128, error) {
	if value.IsNaN() {
		return value, nil
	}
	x, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	one := apd.New(1, 0)
	sine := name == "$asinh"
	negative := x.Negative
	if sine {
		x.Negative = false
		if x.IsZero() {
			x.Exponent = primitive.MinDecimal128Exp
			x.Negative = negative
			return primitive.ParseDecimal128(x.String())
		}
		if x.Form == apd.Infinite {
			return value, nil
		}
		if x.Cmp(apd.New(1, -18)) <= 0 {
			return tinyDecimalAsinh(x, negative)
		}
	} else {
		switch x.Cmp(one) {
		case -1:
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(50989,
				fmt.Sprintf("cannot apply %s to %s, value must be in [1, inf]", name, value))
		case 0:
			return primitive.ParseDecimal128("0")
		}
		if x.Form == apd.Infinite {
			return value, nil
		}
	}

	ctx := decimalContext.WithPrecision(100)
	ops := apd.MakeErrDecimal(ctx)
	var root, other apd.Decimal
	if x.Exponent > 34 {
		// At this scale both functions reduce to ln(2*coefficient) +
		// exponent*ln(10). Round each binary128 term before adding.
		exponent := x.Exponent
		x.Exponent = 0
		ops.Add(x, x, x)
		ops.Ln(x, x)
		ops.Ln(&other, apd.New(10, 0))
		if err := roundBinary128Significand(&other); err != nil {
			return types.Decimal128{}, err
		}
		ops.Mul(&other, &other, apd.New(int64(exponent), 0))
		for _, part := range []*apd.Decimal{x, &other} {
			if err := roundBinary128Significand(part); err != nil {
				return types.Decimal128{}, err
			}
		}
		ops.Add(x, x, &other)
	} else {
		// Near one, acosh(x) = asinh(sqrt(x*x-1)). Compute the difference
		// before rounding to Decimal128 so a small offset from one survives.
		if !sine && x.Cmp(apd.New(103125, -5)) < 0 {
			ops.Mul(&root, x, x)
			ops.Sub(&root, &root, one)
			narrow := apd.MakeErrDecimal(&decimalContext)
			narrow.Round(&root, &root)
			narrow.Sqrt(x, &root)
			if err := narrow.Err(); err != nil {
				return types.Decimal128{}, err
			}
			sine = true
		}
		if err := roundBinary128Significand(x); err != nil {
			return types.Decimal128{}, err
		}
		ops.Mul(&root, x, x)
		if sine {
			ops.Add(&root, &root, one)
		} else {
			ops.Sub(&root, &root, one)
		}
		ops.Sqrt(&root, &root)
		ops.Add(x, x, &root)
		ops.Ln(x, x)
	}
	if err := ops.Err(); err != nil {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
	}
	if err := roundBinary128Significand(x); err != nil {
		return types.Decimal128{}, err
	}
	x.Negative = negative
	if _, err := decimalContext.Round(x, x); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(x.String())
}

// decimalHyperbolicTangent evaluates the two odd functions at the absolute
// input, retaining extra precision for the subtraction near zero.
func decimalHyperbolicTangent(name string, value types.Decimal128) (types.Decimal128, error) {
	if value.IsNaN() {
		return value, nil
	}
	x, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	negative := x.Negative
	x.Negative = false
	one, two := apd.New(1, 0), apd.New(2, 0)
	inverse := name == "$atanh"
	saturated := !inverse && x.Cmp(apd.New(50, 0)) >= 0
	if inverse && x.IsZero() {
		x.Exponent = primitive.MinDecimal128Exp
		x.Negative = negative
		return primitive.ParseDecimal128(x.String())
	}
	if inverse {
		switch x.Cmp(one) {
		case 1:
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(50989,
				fmt.Sprintf("cannot apply %s to %s, value must be in [-1, 1]", name, value))
		case 0:
			x.Form = apd.Infinite
		}
	} else if saturated {
		// At this magnitude the distance from 1 rounds away in Decimal128.
		x.Set(one)
	}
	if x.IsZero() || inverse && x.Exponent <= -51 {
		return value, nil
	}
	if !inverse && x.Cmp(apd.New(1, -40)) < 0 {
		if err := fullDecimalMagnitude(x); err != nil {
			return types.Decimal128{}, err
		}
	} else if x.Form == apd.Finite && !saturated {
		ctx := decimalContext.WithPrecision(110)
		ops := apd.MakeErrDecimal(ctx)
		var numerator, denominator apd.Decimal
		if inverse {
			narrow := apd.MakeErrDecimal(&decimalContext)
			narrow.Sub(&denominator, one, x)
			narrow.Quo(x, x, &denominator)
			narrow.Add(x, x, x)
			if err := narrow.Err(); err != nil {
				return types.Decimal128{}, err
			}
			if err := roundBinary128Significand(x); err != nil {
				return types.Decimal128{}, err
			}
			ops.Add(x, x, one)
			ops.Ln(x, x)
			ops.Quo(x, x, two)
		} else {
			if err := roundBinary128Significand(x); err != nil {
				return types.Decimal128{}, err
			}
			ops.Mul(x, x, two)
			ops.Exp(x, x)
			ops.Sub(&numerator, x, one)
			ops.Add(&denominator, x, one)
			ops.Quo(x, &numerator, &denominator)
		}
		if err := ops.Err(); err != nil {
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
		}
		if err := roundBinary128Significand(x); err != nil {
			return types.Decimal128{}, err
		}
	}
	x.Negative = negative
	if _, err := decimalContext.Round(x, x); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(x.String())
}

// newLog10 returns `$log10` operator.
func newLog10(args ...any) (Operator, error) {
	return newMathOp("$log10", false, math.Log10)(args...)
}

// newDegreesToRadians returns `$degreesToRadians` operator.
func newDegreesToRadians(args ...any) (Operator, error) {
	return newMathOp("$degreesToRadians", false, func(x float64) float64 {
		return x * (math.Pi / 180)
	})(args...)
}

// newRadiansToDegrees returns `$radiansToDegrees` operator.
func newRadiansToDegrees(args ...any) (Operator, error) {
	return newMathOp("$radiansToDegrees", false, func(x float64) float64 {
		return x * (180 / math.Pi)
	})(args...)
}

// trigDomainError checks the bounds of trigonometric expressions that have a restricted domain.
func trigDomainError(name string, x float64) error {
	var bounds string
	switch name {
	case "$sin", "$cos", "$tan":
		if math.IsInf(x, 0) {
			bounds = "(-inf, inf)"
		}
	case "$asin", "$acos", "$atanh":
		if x < -1 || x > 1 {
			bounds = "[-1, 1]"
		}
	case "$acosh":
		if x < 1 {
			bounds = "[1, inf]"
		}
	}
	if bounds == "" {
		return nil
	}
	return handlererrors.NewCommandErrorMsg(50989,
		fmt.Sprintf("cannot apply %s to %s, value must be in %s", name, types.FormatAnyValue(x), bounds))
}

var (
	decimalWorkingPi = func() *apd.Decimal {
		pi, _, err := apd.NewFromString("3.141592653589793238462643383279502884197169399375105820974944592307816406")
		must.NoError(err)
		return pi
	}()
	decimalPi = must.NotFail(DecimalOperand(
		must.NotFail(primitive.ParseDecimal128("3.141592653589793238462643383279503")),
	))
	decimalHalfPi = must.NotFail(DecimalOperand(
		must.NotFail(primitive.ParseDecimal128("1.570796326794896619231321691639751")),
	))
)

// decimalInverseCircular keeps 1-|x| exact near the endpoints, where
// rounding x through a binary float can discard the entire difference.
func decimalInverseCircular(name string, value types.Decimal128) (types.Decimal128, error) {
	if value.IsNaN() {
		return value, nil
	}
	x, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	negative := x.Negative
	x.Negative = false
	one := apd.New(1, 0)
	sine := name == "$asin"
	switch x.Cmp(one) {
	case 1:
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(50989,
			fmt.Sprintf("cannot apply %s to %s, value must be in [-1, 1]", name, value))
	case 0:
		if sine {
			x.Set(decimalHalfPi)
			x.Negative = negative
		} else if negative {
			x.Set(decimalPi)
		} else {
			x.SetFinite(0, primitive.MinDecimal128Exp)
		}
		return primitive.ParseDecimal128(x.String())
	}
	if x.Cmp(apd.New(1, -40)) < 0 {
		if !sine {
			return primitive.ParseDecimal128(decimalHalfPi.String())
		}
		if x.IsZero() {
			x.Exponent = max(primitive.MinDecimal128Exp, x.Exponent-40)
		} else if err := fullDecimalMagnitude(x); err != nil {
			return types.Decimal128{}, err
		}
		x.Negative = negative
		return primitive.ParseDecimal128(x.String())
	}
	ctx := decimalContext.WithPrecision(100)
	ops := apd.MakeErrDecimal(ctx)
	// Near the endpoints compute 1-x² before rounding the input to
	// binary128. The resulting square root exchanges sine and cosine.
	complement := x.Cmp(apd.New(7, -1)) > 0
	if complement {
		ops.Mul(x, x, x)
		ops.Sub(x, one, x)
		if _, err := decimalContext.Round(x, x); err != nil {
			return types.Decimal128{}, err
		}
		if err := roundBinary128Significand(x); err != nil {
			return types.Decimal128{}, err
		}
		ops.Sqrt(x, x)
	}
	if err := roundBinary128Significand(x); err != nil {
		return types.Decimal128{}, err
	}
	var root, angle apd.Decimal
	ops.Mul(&root, x, x)
	ops.Sub(&root, one, &root)
	ops.Sqrt(&root, &root)
	if sine != complement {
		ops.Quo(&angle, x, &root)
	} else {
		ops.Quo(&angle, &root, x)
	}
	if err := ops.Err(); err != nil {
		return types.Decimal128{}, err
	}
	if err := decimalAtanPositive(ctx, &angle); err != nil {
		return types.Decimal128{}, err
	}
	if sine {
		angle.Negative = negative
	} else if negative {
		var pi apd.Decimal
		pi.Set(decimalWorkingPi)
		if complement {
			if err := roundBinary128Significand(&angle); err != nil {
				return types.Decimal128{}, err
			}
			if err := roundBinary128Significand(&pi); err != nil {
				return types.Decimal128{}, err
			}
		}
		ops.Sub(&angle, &pi, &angle)
	}
	if err := ops.Err(); err != nil {
		return types.Decimal128{}, err
	}
	if err := roundBinary128Significand(&angle); err != nil {
		return types.Decimal128{}, err
	}
	if _, err := decimalContext.Round(&angle, &angle); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(angle.String())
}

// decimalAtan2 handles the Decimal128 path for both arctangent expressions.
func decimalAtan2(yValue, xValue any, unary bool) (types.Decimal128, error) {
	y, err := DecimalOperand(yValue)
	if err != nil {
		return types.Decimal128{}, err
	}
	x, err := DecimalOperand(xValue)
	if err != nil {
		return types.Decimal128{}, err
	}
	if y.Form == apd.NaN || x.Form == apd.NaN {
		return primitive.ParseDecimal128("NaN")
	}
	yNegative, xNegative := y.Negative, x.Negative
	y.Negative, x.Negative = false, false
	var result apd.Decimal
	switch {
	case y.Form == apd.Infinite && x.Form == apd.Infinite:
		// MongoDB uses a 33-digit quarter-pi constant for this case.
		angle := "0.785398163397448309615660845819876"
		if xNegative {
			angle = "2.356194490192344928846982537459627"
		}
		if yNegative {
			angle = "-" + angle
		}
		return primitive.ParseDecimal128(angle)
	case y.IsZero() || x.Form == apd.Infinite:
		if unary {
			return yValue.(types.Decimal128), nil
		}
		if xNegative {
			result.Set(decimalPi)
		} else {
			result.SetFinite(0, primitive.MinDecimal128Exp)
		}
	case x.IsZero() || y.Form == apd.Infinite:
		result.Set(decimalHalfPi)
	default:
		if _, err := aggregations.DecimalQuo(&decimalContext, &result, y, x); err != nil {
			return types.Decimal128{}, err
		}
		switch {
		case result.Cmp(apd.New(1, 36)) > 0:
			result.Set(decimalHalfPi)
		case unary && result.Cmp(apd.New(1, -40)) < 0:
			if err := fullDecimalMagnitude(&result); err != nil {
				return types.Decimal128{}, err
			}
		case !unary && result.Cmp(apd.New(1, -36)) < 0:
			if xNegative {
				result.Set(decimalPi)
			}
		default:
			if err := roundBinary128Significand(&result); err != nil {
				return types.Decimal128{}, err
			}
			if err := decimalAtanPositive(decimalContext.WithPrecision(64), &result); err != nil {
				return types.Decimal128{}, err
			}
			if err := roundBinary128Significand(&result); err != nil {
				return types.Decimal128{}, err
			}
			if _, err := decimalContext.Round(&result, &result); err != nil {
				return types.Decimal128{}, err
			}
			if xNegative {
				if _, err := decimalContext.Sub(&result, decimalPi, &result); err != nil {
					return types.Decimal128{}, err
				}
			}
		}
	}
	result.Negative = yNegative
	return primitive.ParseDecimal128(result.String())
}

// decimalAtanPositive reduces the Taylor series argument below 0.2 with
// two half-angle transformations. Terms then shrink by more than 25-fold.
func decimalAtanPositive(ctx *apd.Context, ratio *apd.Decimal) error {
	if ratio.Cmp(apd.New(1, -18)) <= 0 {
		return nil
	}
	ops := apd.MakeErrDecimal(ctx)
	one := apd.New(1, 0)
	inverted := ratio.Cmp(one) > 0
	if inverted {
		ops.Quo(ratio, one, ratio)
	}
	if ratio.Cmp(apd.New(1, -18)) > 0 {
		var square, denominator, power, term apd.Decimal
		for range 2 {
			ops.Mul(&square, ratio, ratio)
			ops.Add(&denominator, one, &square)
			ops.Sqrt(&denominator, &denominator)
			ops.Add(&denominator, &denominator, one)
			ops.Quo(ratio, ratio, &denominator)
		}
		ops.Mul(&square, ratio, ratio)
		square.Negative = true
		power.Set(ratio)
		for i := int64(3); i <= 97; i += 2 {
			denominator.SetFinite(i, 0)
			ops.Mul(&power, &power, &square)
			ops.Quo(&term, &power, &denominator)
			ops.Add(ratio, ratio, &term)
		}
		ops.Mul(ratio, ratio, apd.New(4, 0))
	}
	if inverted {
		var halfPi apd.Decimal
		ops.Quo(&halfPi, decimalWorkingPi, apd.New(2, 0))
		ops.Sub(ratio, &halfPi, ratio)
	}
	return ops.Err()
}

// atan2Op represents the `$atan2` operator: `{$atan2: [<y>, <x>]}`.
type atan2Op struct {
	y any
	x any
}

// newAtan2 returns `$atan2` operator that returns the arc tangent of y/x,
// using the signs of the arguments to determine the quadrant of the result.
func newAtan2(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$atan2",
			fmt.Sprintf("Expression $atan2 takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &atan2Op{y: args[0], x: args[1]}, nil
}

// Process implements Operator interface.
func (o *atan2Op) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *atan2Op) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	y, err := EvaluateExpressionContext(ctx, o.y, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(y) {
		return types.Null, nil
	}
	_, yDecimal := y.(types.Decimal128)
	if !yDecimal && !numberValue(y) {
		return nil, handlererrors.NewCommandErrorMsg(51044,
			fmt.Sprintf("$atan2 only supports numeric types, not %s", handlerparams.AliasFromType(y)))
	}
	x, err := EvaluateExpressionContext(ctx, o.x, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(x) {
		return types.Null, nil
	}
	_, xDecimal := x.(types.Decimal128)
	if !xDecimal && !numberValue(x) {
		return nil, handlererrors.NewCommandErrorMsg(51045,
			fmt.Sprintf("$atan2 only supports numeric types, not %s", handlerparams.AliasFromType(x)))
	}

	if xDecimal || yDecimal {
		return decimalAtan2(y, x, false)
	}
	return math.Atan2(toFloat64(y), toFloat64(x)), nil
}

// check interfaces
var (
	_ Operator = (*atan2Op)(nil)
)
