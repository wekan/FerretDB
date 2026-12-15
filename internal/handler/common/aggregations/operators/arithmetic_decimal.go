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
	"math/big"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

var decimalContext = aggregations.DecimalContext()

type decimalOperation func(*apd.Context, *apd.Decimal, *apd.Decimal, *apd.Decimal) (apd.Condition, error)

func decimalOperand(value any) (*apd.Decimal, error) {
	converted, err := toDecimalValueConv(value)
	if err != nil {
		return nil, err
	}
	d, _, err := apd.NewFromString(converted.(types.Decimal128).String())
	return d, err
}

func decimalArithmetic(op decimalOperation, first, second any) (types.Decimal128, error) {
	x, err := decimalOperand(first)
	if err != nil {
		return types.Decimal128{}, err
	}
	y, err := decimalOperand(second)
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
	operand, err := decimalOperand(value)
	if err != nil || operand.Form != apd.Finite {
		return 0, handlererrors.NewCommandErrorMsg(15, "date overflow")
	}
	var rounded apd.Decimal
	if _, err := decimalContext.RoundToIntegralValue(&rounded, operand); err != nil {
		return 0, handlererrors.NewCommandErrorMsg(15, "date overflow")
	}
	n, err := rounded.Int64()
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(15, "date overflow")
	}
	return n, nil
}

// quantizeDecimal changes the decimal exponent while preserving the sign of
// zero. Round and trunc use the full available precision when the requested
// exponent is finer than Decimal128 can represent.
func quantizeDecimal(value types.Decimal128, exponent int32, mode apd.Rounder, normalize bool) (types.Decimal128, error) {
	if value.IsInf() != 0 || value.IsNaN() {
		return value, nil
	}
	operand, err := decimalOperand(value)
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
