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
	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// decimalContext uses the Decimal128 IEEE 754 precision and adjusted exponent
// range. Inexact, underflow, overflow, and invalid arithmetic retain their
// rounded result, infinity, or NaN. Expression-specific errors are checked by
// the caller.
var decimalContext = apd.Context{
	Precision:   34,
	MinExponent: -6143,
	MaxExponent: 6144,
	Rounding:    apd.RoundHalfEven,
	Traps:       apd.SystemOverflow | apd.SystemUnderflow,
}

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
