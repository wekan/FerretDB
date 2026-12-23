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
	"fmt"
	"math"
	"math/big"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// decimalExp11000 rescales binary128 exponentials into Decimal128 range.
const decimalExp11000 = "1.735005819277738509638425077349642E+4777"

var decimalContext = aggregations.DecimalContext()

type decimalOperation func(*apd.Context, *apd.Decimal, *apd.Decimal, *apd.Decimal) (apd.Condition, error)

// DecimalOperand converts a numeric input for mixed Decimal128 calculations.
func DecimalOperand(value any) (*apd.Decimal, error) {
	converted, err := toDecimalValueConv(value)
	if err != nil {
		return nil, err
	}
	d, _, err := apd.NewFromString(converted.(types.Decimal128).String())
	return d, err
}

func decimalArithmetic(op decimalOperation, first, second any) (types.Decimal128, error) {
	x, err := DecimalOperand(first)
	if err != nil {
		return types.Decimal128{}, err
	}
	y, err := DecimalOperand(second)
	if err != nil {
		return types.Decimal128{}, err
	}
	var result apd.Decimal
	if _, err := op(&decimalContext, &result, x, y); err != nil {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
	}
	return primitive.ParseDecimal128(result.String())
}

func roundedDecimalMilliseconds(value types.Decimal128) (int64, error) {
	n, ok := roundedDecimalInt64(value)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsg(15, "date overflow")
	}
	return n, nil
}

// roundedDecimalInt64 rounds ties to even without an intermediate double.
func roundedDecimalInt64(value types.Decimal128) (int64, bool) {
	operand, err := DecimalOperand(value)
	if err != nil || operand.Form != apd.Finite {
		return 0, false
	}
	var rounded apd.Decimal
	if _, err := decimalContext.RoundToIntegralValue(&rounded, operand); err != nil {
		return 0, false
	}
	n, err := rounded.Int64()
	return n, err == nil
}

// quantizeDecimal changes the decimal exponent while preserving the sign of
// zero. Round and trunc use the full available precision when the requested
// exponent is finer than Decimal128 can represent.
func quantizeDecimal(value types.Decimal128, exponent int32, mode apd.Rounder, normalize bool) (types.Decimal128, error) {
	if value.IsInf() != 0 || value.IsNaN() {
		return value, nil
	}
	operand, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	if normalize && !operand.IsZero() {
		exponent = max(exponent, operand.Exponent+int32(operand.NumDigits())-34)
	}
	ctx := decimalContext
	ctx.Rounding = mode
	var result apd.Decimal
	if _, err = ctx.Quantize(&result, operand, exponent); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(result.String())
}

func decimalRemainder(first, second any) (types.Decimal128, error) {
	left, err := toDecimalValueConv(first)
	if err != nil {
		return types.Decimal128{}, err
	}
	right, err := toDecimalValueConv(second)
	if err != nil {
		return types.Decimal128{}, err
	}
	x, y := left.(types.Decimal128), right.(types.Decimal128)
	if decimalZero(y) {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(5733415, "can't $mod by zero")
	}
	if x.IsNaN() || y.IsNaN() || x.IsInf() != 0 {
		return primitive.ParseDecimal128("NaN")
	}
	if y.IsInf() != 0 {
		return x, nil
	}

	// Align the coefficients exactly. The integer quotient can exceed 34
	// digits even when the remainder is representable as Decimal128.
	a, ae, err := x.BigInt()
	if err != nil {
		return types.Decimal128{}, err
	}
	b, be, err := y.BigInt()
	if err != nil {
		return types.Decimal128{}, err
	}
	exponent := min(ae, be)
	if ae > exponent {
		a.Mul(a, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(ae-exponent)), nil))
	}
	if be > exponent {
		b.Mul(b, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(be-exponent)), nil))
	}
	a.Rem(a, b)
	result, ok := primitive.ParseDecimal128FromBigInt(a, exponent)
	if !ok {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, "Unrepresentable decimal remainder")
	}
	if a.Sign() == 0 {
		sign, _ := x.GetBytes()
		h, l := result.GetBytes()
		result = primitive.NewDecimal128(h|sign&(1<<63), l)
	}
	return result, nil
}

// Positive logarithm operands retain decimal precision. MongoDB falls back
// to double for NaN results and for rendering logarithm domain errors.
func decimalTranscendental(name string, value types.Decimal128) (any, error) {
	if value.IsNaN() {
		if name == "$ln" || name == "$log10" {
			return math.NaN(), nil
		}
		return value, nil
	}
	operand, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	var result apd.Decimal
	switch name {
	case "$sqrt":
		if operand.Sign() < 0 {
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(28714, "$sqrt's argument must be greater than or equal to 0")
		}
		if operand.Form == apd.Finite {
			coefficient, exponent, err := value.BigInt()
			if err != nil {
				return types.Decimal128{}, err
			}
			if exponent%2 != 0 {
				coefficient.Mul(coefficient, big.NewInt(10))
				exponent--
			}
			root := new(big.Int).Sqrt(coefficient)
			if coefficient.Cmp(new(big.Int).Mul(root, root)) == 0 {
				d, ok := primitive.ParseDecimal128FromBigInt(root, exponent/2)
				if ok {
					sign, _ := value.GetBytes()
					h, l := d.GetBytes()
					return primitive.NewDecimal128(h|sign&(1<<63), l), nil
				}
			}
		}
		_, err = decimalContext.Sqrt(&result, operand)
	case "$exp":
		_, err = decimalContext.Exp(&result, operand)
	case "$ln":
		if operand.Sign() <= 0 {
			v, _ := operand.Float64()
			return nil, handlererrors.NewCommandErrorMsg(28766, fmt.Sprintf("$ln's argument must be a positive number, but is %g", v))
		}
		_, err = decimalContext.Ln(&result, operand)
	case "$log10":
		if operand.Sign() <= 0 {
			v, _ := operand.Float64()
			return nil, handlererrors.NewCommandErrorMsg(28761, fmt.Sprintf("$log10's argument must be a positive number, but is %g", v))
		}
		err = decimalLog10(&result, operand)
	default:
		panic("unknown decimal math operator")
	}
	if err != nil {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
	}
	return primitive.ParseDecimal128(result.String())
}

func decimalLog10(result, operand *apd.Decimal) error {
	if operand.Form == apd.Finite {
		// Powers of ten have an exact integer logarithm.
		var reduced apd.Decimal
		reduced.Reduce(operand)
		if reduced.Coeff.Cmp(apd.NewBigInt(1)) == 0 {
			result.SetInt64(int64(reduced.Exponent))
			return nil
		}
	}
	_, err := decimalContext.Log10(result, operand)
	return err
}

func decimalLog(number, base any) (any, error) {
	x, err := DecimalOperand(number)
	if err != nil {
		return types.Decimal128{}, err
	}
	b, err := DecimalOperand(base)
	if err != nil {
		return types.Decimal128{}, err
	}
	if x.Form == apd.NaN || b.Form == apd.NaN || x.Sign() <= 0 || b.Sign() <= 0 || b.Cmp(apd.New(1, 0)) == 0 {
		// Check both operands even if one is NaN. Overflow converts to infinity.
		arg, _ := x.Float64()
		baseValue, _ := b.Float64()
		return doubleLog(arg, baseValue)
	}
	if b.Cmp(apd.New(10, 0)) == 0 {
		var result apd.Decimal
		if err := decimalLog10(&result, x); err != nil {
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
		}
		return primitive.ParseDecimal128(result.String())
	}

	ctx := &decimalContext
	baseTwo := b.Cmp(apd.New(2, 0)) == 0
	if baseTwo {
		// MongoDB uses a dedicated log2 operation. Carry extra digits to
		// avoid double rounding when deriving it from natural logarithms.
		ctx = ctx.WithPrecision(ctx.Precision + 10)
	}
	d := apd.MakeErrDecimal(ctx)
	var logarithm, baseLog apd.Decimal
	d.Ln(&logarithm, x)
	d.Ln(&baseLog, b)
	if err := d.Err(); err != nil {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
	}
	if _, err := decimalContext.Quo(&logarithm, &logarithm, &baseLog); err != nil {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
	}
	if baseTwo {
		// The exact log2 of a power of two is returned without zero padding.
		logarithm.Reduce(&logarithm)
	}
	return primitive.ParseDecimal128(logarithm.String())
}

func decimalPower(first, second any) (types.Decimal128, error) {
	base, err := DecimalOperand(first)
	if err != nil {
		return types.Decimal128{}, err
	}
	exponent, err := DecimalOperand(second)
	if err != nil {
		return types.Decimal128{}, err
	}
	if base.IsZero() && exponent.Sign() < 0 {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(28764, "$pow cannot take a base of 0 and a negative exponent")
	}

	var reduced, magnitude apd.Decimal
	reduced.Reduce(exponent)
	magnitude.Abs(base)
	integral := reduced.Form == apd.Finite && reduced.Exponent >= 0
	odd := integral && reduced.Exponent == 0 && reduced.Coeff.Bit(0) == 1
	negative := base.Negative && odd
	one := apd.New(1, 0)
	result := new(apd.Decimal)
	switch {
	case exponent.IsZero() || base.Cmp(one) == 0:
		result.Set(one)
	case base.Form == apd.NaN || exponent.Form == apd.NaN:
		result.Form = apd.NaN
	case exponent.Form == apd.Infinite:
		if magnitude.Cmp(one) == 0 {
			result.Set(one)
		} else if (magnitude.Cmp(one) > 0) != exponent.Negative {
			result.Form = apd.Infinite
		}
	case base.Form == apd.Infinite:
		if !exponent.Negative {
			result.Form = apd.Infinite
		}
	case base.IsZero():
		// The zero result is normalized below.
	case base.Negative && !integral:
		result.Form = apd.NaN
	case magnitude.Cmp(one) == 0:
		result.Set(one)
	case integral && int64(reduced.Exponent)+reduced.NumDigits() > 40:
		// No Decimal128 value other than ±1 is close enough to ±1 for
		// an integral exponent this large to produce a finite nonzero result.
		if (magnitude.Cmp(one) > 0) != exponent.Negative {
			result.Form = apd.Infinite
		}
	default:
		if err := finiteDecimalPower(result, &magnitude, &reduced, integral); err != nil {
			return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
		}
	}
	result.Negative = negative && result.Form != apd.NaN
	// MongoDB normalizes powers by adding the zero with the smallest
	// Decimal128 exponent, filling available precision and clearing -0.
	if _, err := decimalContext.Add(result, result, apd.New(0, primitive.MinDecimal128Exp)); err != nil {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(2, err.Error())
	}
	return primitive.ParseDecimal128(result.String())
}

func finiteDecimalPower(result, base, exponent *apd.Decimal, integral bool) error {
	// Guard digits cover repeated multiplication and cancellation when the
	// base is near one. Use wider exponent bounds for intermediate results.
	ctx := decimalContext.WithPrecision(80)
	ctx.MinExponent, ctx.MaxExponent = -10000, 10000
	d := apd.MakeErrDecimal(ctx)
	if !integral {
		return fractionalDecimalPower(ctx, result, base, exponent)
	}
	digits := exponent.Coeff.MathBigInt()
	if exponent.Exponent > 0 {
		digits.Mul(digits, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent.Exponent)), nil))
	}
	var factor apd.Decimal
	factor.Set(base)
	if exponent.Negative {
		d.Quo(&factor, apd.New(1, 0), &factor)
	}
	result.SetInt64(1)
	for i, bits := 0, digits.BitLen(); i < bits; i++ {
		if digits.Bit(i) != 0 {
			d.Mul(result, result, &factor)
		}
		if i+1 < bits {
			d.Mul(&factor, &factor, &factor)
		}
	}
	return d.Err()
}

// fractionalDecimalPower splits the logarithm into a leading term and a
// correction. MongoDB rounds the leading product and exponential to
// Decimal128 before applying the correction.
func fractionalDecimalPower(ctx *apd.Context, result, base, exponent *apd.Decimal) error {
	wide := apd.MakeErrDecimal(ctx)
	var logarithm, product, bound apd.Decimal
	wide.Ln(&logarithm, base)
	wide.Mul(&product, &logarithm, exponent)
	if err := wide.Err(); err != nil {
		return err
	}
	// The Decimal128 finite and subnormal limits both lie within exp(±15000).
	bound.Abs(&product)
	if bound.Cmp(apd.New(15000, 0)) > 0 {
		result.SetInt64(0)
		if !product.Negative {
			result.Form = apd.Infinite
		}
		return nil
	}

	// Powers of 2 and 10 use separate exponentiation functions in MongoDB.
	if base.Cmp(apd.New(2, 0)) == 0 || base.Cmp(apd.New(10, 0)) == 0 {
		wide.Exp(result, &product)
		return wide.Err()
	}

	truncate := *ctx
	truncate.Rounding = apd.RoundDown
	parts := apd.MakeErrDecimal(&truncate)
	var leading, correction, rounded apd.Decimal
	narrow := apd.MakeErrDecimal(&decimalContext)
	// Below 2^65 * 10^-28, splitting at a fixed decimal place loses
	// significant digits. Match the Decimal128 log1p expansion used by
	// MongoDB's Intel BID power implementation, including its residual sign.
	bound.Abs(&logarithm)
	var threshold apd.Decimal
	wide.Mul(&threshold, apd.New(1<<32, -28), apd.New(1<<33, 0))
	if bound.Cmp(&threshold) < 0 {
		var t, square, cube, fourth, tail, term, third apd.Decimal
		narrow.Sub(&t, base, apd.New(1, 0))
		narrow.Mul(&square, &t, &t)
		narrow.Mul(&cube, &square, &t)
		narrow.Mul(&fourth, &cube, &t)
		narrow.Mul(&tail, &square, apd.New(-5, -1))
		narrow.Quo(&third, apd.New(1, 0), apd.New(3, 0))
		narrow.Mul(&term, &cube, &third)
		narrow.Add(&tail, &tail, &term)
		narrow.Mul(&term, &fourth, apd.New(-25, -2))
		narrow.Add(&tail, &tail, &term)
		narrow.Add(&leading, &t, &tail)
		narrow.Sub(&correction, &leading, &t)
		narrow.Sub(&correction, &correction, &tail)
	} else {
		// The fixed-point logarithm uses ln(2) and ln(10) truncated
		// at 160 fractional bits. Their errors accumulate with the
		// bit length of the coefficient and the decimal exponent.
		var adjustment apd.Decimal
		wide.Mul(&adjustment, apd.New(int64(base.Coeff.BitLen()), 0), apd.New(3062895607857829271, -67))
		wide.Sub(&logarithm, &logarithm, &adjustment)
		wide.Mul(&adjustment, apd.New(int64(base.Exponent), 0), apd.New(2818920203385814668, -67))
		wide.Sub(&logarithm, &logarithm, &adjustment)
		parts.Quantize(&leading, &logarithm, -28)
		parts.Quantize(&correction, &logarithm, -47)
		wide.Sub(&correction, &correction, &leading)
	}
	wide.Mul(&leading, &leading, exponent)
	narrow.Round(&rounded, &leading)
	wide.Sub(&leading, &leading, &rounded)
	wide.Mul(&correction, &correction, exponent)
	wide.Add(&correction, &correction, &leading)
	narrow.Round(&correction, &correction)

	if err := powerExponential(ctx, result, &rounded); err != nil {
		return err
	}
	if result.Form == apd.Finite && !result.IsZero() {
		wide.Mul(&correction, result, &correction)
		wide.Add(result, result, &correction)
		narrow.Round(result, result)
	}
	for _, err := range []error{parts.Err(), wide.Err(), narrow.Err()} {
		if err != nil {
			return err
		}
	}
	return nil
}

// powerExponential mirrors the binary128 intermediate rounding in the
// Decimal128 exponential. Split the argument into a 113-bit value and
// its residual, then apply exp(x + r) = exp(x) * (1 + r) at that precision.
func powerExponential(ctx *apd.Context, result, x *apd.Decimal) error {
	const bits = 113
	arg, _, err := big.ParseFloat(x.String(), 10, 320, big.ToNearestEven)
	if err != nil {
		return err
	}
	high := new(big.Float).SetPrec(bits).SetMode(big.ToZero).Set(arg)
	low := new(big.Float).SetPrec(bits).SetMode(big.ToZero).Sub(arg, high)
	var shift int64
	if high.Cmp(big.NewFloat(11000)) > 0 {
		shift = 11000
	} else if high.Cmp(big.NewFloat(-11000)) < 0 {
		shift = -11000
	}
	high.SetMode(big.ToNearestEven)
	low.SetMode(big.ToNearestEven)
	high.Sub(high, new(big.Float).SetInt64(shift))
	input, _, err := apd.NewFromString(high.Text('e', 90))
	if err != nil {
		return err
	}
	var exp apd.Decimal
	if _, err = ctx.Exp(&exp, input); err != nil {
		return err
	}
	q, _, err := big.ParseFloat(exp.String(), 10, bits, big.ToNearestEven)
	if err != nil {
		return err
	}
	q.Add(q, low.Mul(low, q))
	if _, _, err = result.SetString(q.Text('e', 90)); err != nil {
		return err
	}
	if _, err = decimalContext.Round(result, result); err != nil {
		return err
	}
	// The BID scale factors are truncated to 34 significant digits.
	if shift != 0 {
		factor := decimalExp11000
		if shift < 0 {
			factor = "5.763669429168183696272822960961269E-4778"
		}
		if _, _, err = exp.SetString(factor); err != nil {
			return err
		}
		_, err = decimalContext.Mul(result, result, &exp)
	}
	return err
}
