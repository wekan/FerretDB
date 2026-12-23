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
	"math/big"
	"sync"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// The largest Decimal128 angle has 6145 integer digits. Fixed-point
// reduction also needs enough fractional digits to resolve a small remainder.
const trigScale = 6300

var fixedHalfPi = sync.OnceValue(func() *big.Int {
	// Machin's identity: pi/2 = 8*atan(1/5) - 2*atan(1/239).
	// Keep extra digits for the truncations in the integer series.
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(trigScale+12), nil)
	a := fixedReciprocalAtan(scale, 5)
	b := fixedReciprocalAtan(scale, 239)
	a.Lsh(a, 3)
	b.Lsh(b, 1)
	return a.Sub(a, b).Quo(a, big.NewInt(1_000_000_000_000))
})

// fixedReciprocalAtan evaluates the alternating arctangent series for 1/base.
func fixedReciprocalAtan(scale *big.Int, base int64) *big.Int {
	power := new(big.Int).Quo(scale, big.NewInt(base))
	square := big.NewInt(base * base)
	var sum, term, divisor big.Int
	for i := int64(1); power.Sign() != 0; i += 2 {
		term.Quo(power, divisor.SetInt64(i))
		if i%4 == 1 {
			sum.Add(&sum, &term)
		} else {
			sum.Sub(&sum, &term)
		}
		power.Quo(power, square)
	}
	return &sum
}

// reduceDecimalAngle selects the nearest quadrant and replaces x with
// its signed remainder, rounded as in the BID trigonometric functions.
func reduceDecimalAngle(x *apd.Decimal) (int, error) {
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(trigScale+int64(x.Exponent)), nil)
	var scaled, quadrant, remainder, twice big.Int
	scaled.Mul(x.Coeff.MathBigInt(), scale)
	halfPi := fixedHalfPi()
	quadrant.QuoRem(&scaled, halfPi, &remainder)
	if twice.Lsh(&remainder, 1).Cmp(halfPi) > 0 {
		remainder.Sub(&remainder, halfPi)
		quadrant.Add(&quadrant, big.NewInt(1))
	}
	k := int(quadrant.Uint64() & 3)
	if x.Negative {
		remainder.Neg(&remainder)
		k = (4 - k) & 3
	}
	// Divide the exact fixed-point integers before converting back to
	// radians. The fraction is truncated, but the product rounds to nearest.
	q := new(big.Float).SetPrec(113).SetMode(big.ToZero)
	q.Quo(new(big.Float).SetInt(&remainder), new(big.Float).SetInt(halfPi))
	pi, _, err := big.ParseFloat(decimalWorkingPi.String(), 10, 113, big.ToNearestEven)
	if err != nil {
		return 0, err
	}
	pi.SetMantExp(pi, -1)
	q.SetMode(big.ToNearestEven).Mul(q, pi)
	_, _, err = x.SetString(q.Text('e', 90))
	return k, err
}

func decimalCircular(name string, value types.Decimal128) (types.Decimal128, error) {
	if value.IsNaN() {
		return value, nil
	}
	if value.IsInf() != 0 {
		return types.Decimal128{}, handlererrors.NewCommandErrorMsg(50989,
			fmt.Sprintf("cannot apply %s to %s, value must be in (-inf, inf)", name, value))
	}
	x, err := DecimalOperand(value)
	if err != nil {
		return types.Decimal128{}, err
	}
	// The BID implementation dispatches on the encoded decimal exponent.
	if x.IsZero() || x.Exponent < -52 {
		switch {
		case name == "$cos":
			return primitive.ParseDecimal128("1.000000000000000000000000000000000")
		case x.IsZero():
			if name == "$tan" {
				x.Exponent = max(primitive.MinDecimal128Exp, x.Exponent-40)
			}
		default:
			if err := fullDecimalMagnitude(x); err != nil {
				return types.Decimal128{}, err
			}
		}
		return primitive.ParseDecimal128(x.String())
	}
	quadrant := 0
	if x.Exponent < -35 {
		if err := roundBinary128Significand(x); err != nil {
			return types.Decimal128{}, err
		}
	} else {
		quadrant, err = reduceDecimalAngle(x)
		if err != nil {
			return types.Decimal128{}, err
		}
	}
	ctx := decimalContext.WithPrecision(64)
	ops := apd.MakeErrDecimal(ctx)
	ops.Round(x, x)
	var sine, cosine, sineTerm, cosineTerm, negativeSquare, divisor apd.Decimal
	sine.Set(x)
	cosine.SetInt64(1)
	sineTerm.Set(x)
	cosineTerm.Set(&cosine)
	ops.Mul(&negativeSquare, x, x)
	negativeSquare.Negative = true
	for n := int64(2); n <= 70; n += 2 {
		ops.Mul(&sineTerm, &sineTerm, &negativeSquare)
		ops.Quo(&sineTerm, &sineTerm, divisor.SetFinite(n*(n+1), 0))
		ops.Add(&sine, &sine, &sineTerm)
		ops.Mul(&cosineTerm, &cosineTerm, &negativeSquare)
		ops.Quo(&cosineTerm, &cosineTerm, divisor.SetFinite(n*(n-1), 0))
		ops.Add(&cosine, &cosine, &cosineTerm)
	}
	s, c := &sine, &cosine
	if quadrant&1 != 0 {
		s, c = c, s
		c.Negative = !c.Negative
	}
	if quadrant&2 != 0 {
		s.Negative = !s.Negative
		c.Negative = !c.Negative
	}
	switch name {
	case "$sin":
		x.Set(s)
	case "$cos":
		x.Set(c)
	case "$tan":
		if quadrant&1 == 0 {
			ops.Quo(x, s, c)
		} else {
			// Odd quadrants take the reciprocal after rounding the tangent.
			ops.Quo(x, c, s)
			if err := roundBinary128Significand(x); err != nil {
				return types.Decimal128{}, err
			}
			ops.Quo(x, apd.New(1, 0), x)
		}
	}
	if err := ops.Err(); err != nil {
		return types.Decimal128{}, err
	}
	if err := roundBinary128Significand(x); err != nil {
		return types.Decimal128{}, err
	}
	if _, err := decimalContext.Round(x, x); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(x.String())
}
