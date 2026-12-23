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

package aggregations

import (
	"math"
	"math/big"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// DecimalContext creates an IEEE 754 Decimal128 arithmetic context.
func DecimalContext() apd.Context {
	return apd.Context{
		Precision:   34,
		MinExponent: -6143,
		MaxExponent: 6144,
		Rounding:    apd.RoundHalfEven,
		Traps:       apd.SystemOverflow | apd.SystemUnderflow,
	}
}

// DecimalQuo divides two decimals, retaining the preferred exponent for an
// exact quotient instead of padding it to the full context precision.
func DecimalQuo(ctx *apd.Context, result, x, y *apd.Decimal) (apd.Condition, error) {
	preferred := x.Exponent - y.Exponent
	flags, err := ctx.Quo(result, x, y)
	if err != nil || flags.Inexact() || result.Form != apd.Finite || result.IsZero() {
		return flags, err
	}
	var reduced apd.Decimal
	reduced.Reduce(result)
	exponent := max(primitive.MinDecimal128Exp, min(preferred, reduced.Exponent, primitive.MaxDecimal128Exp))
	if exponent <= result.Exponent {
		return flags, nil
	}
	adjusted, err := ctx.Quantize(result, result, exponent)
	return flags | adjusted, err
}

var decimalTotalContext = DecimalContext()

// NumericTotal accumulates BSON numbers for $sum and $avg.
// Its zero value is an empty total.
type NumericTotal struct {
	integers  big.Int
	hasLong   bool
	hasDouble bool
	count     int
	high, low float64
	ordinary  float64
	decimal   *apd.Decimal
}

// Add includes a numeric BSON operand. Other BSON values are ignored.
func (t *NumericTotal) Add(value any) {
	switch n := value.(type) {
	case int32:
		if !t.hasDouble {
			t.integers.Add(&t.integers, big.NewInt(int64(n)))
		}
		t.addDouble(float64(n))
	case int64:
		t.hasLong = true
		if !t.hasDouble {
			t.integers.Add(&t.integers, big.NewInt(n))
		}
		t.addLong(n)
	case types.Decimal128:
		// Decimal inputs are summed separately from integer and double inputs.
		if t.decimal == nil {
			t.decimal = apd.New(0, 0)
		}
		d := parseAccumulatorDecimal(n.String())
		must.NotFail(decimalTotalContext.Add(t.decimal, t.decimal, d))
	case float64:
		t.hasDouble = true
		t.addDouble(n)
	default:
		return
	}
	t.count++
}

func (t *NumericTotal) addLong(n int64) {
	// Split a long into two exactly representable doubles.
	const part = int64(1) << 32
	high := n / part * part
	t.addDouble(float64(n - high))
	t.addDouble(float64(high))
}

// addDouble maintains a rounded sum and its residual with Fast2Sum and 2Sum.
func (t *NumericTotal) addDouble(x float64) {
	t.ordinary += x
	y := x + t.low
	residual := t.low - (y - x)
	sum := t.high + y
	shift := sum - t.high
	t.low = residual + ((t.high - (sum - shift)) + (y - shift))
	t.high = sum
}

func (t *NumericTotal) doubleSum() float64 {
	// Compensation is undefined for nonfinite intermediates, including
	// positive and negative infinity. Ordinary addition supplies their result.
	if math.IsNaN(t.high) {
		return t.ordinary
	}
	return t.high
}

func parseAccumulatorDecimal(text string) *apd.Decimal {
	d, _, err := apd.NewFromString(text)
	must.NoError(err)
	return d
}

func doubleAccumulatorDecimal(n float64) *apd.Decimal {
	if math.IsNaN(n) {
		return parseAccumulatorDecimal("NaN")
	}
	if math.IsInf(n, 1) {
		return parseAccumulatorDecimal("Infinity")
	}
	if math.IsInf(n, -1) {
		return parseAccumulatorDecimal("-Infinity")
	}
	// A finite binary float needs one decimal place per remaining power
	// of two in its denominator. Round once, retaining significant zeros
	// that general-format float printing would strip.
	f := new(big.Float).SetFloat64(n)
	places := max(0, int(f.MinPrec())-f.MantExp(nil))
	d := parseAccumulatorDecimal(f.Text('f', places))
	must.NotFail(decimalTotalContext.Round(d, d))
	return d
}

func (t *NumericTotal) decimalSum() *apd.Decimal {
	nonDecimal := doubleAccumulatorDecimal(t.doubleSum())
	if !math.IsNaN(t.high) && !math.IsInf(t.high, 0) && t.low != 0 {
		must.NotFail(decimalTotalContext.Add(nonDecimal, nonDecimal, doubleAccumulatorDecimal(t.low)))
	}
	must.NotFail(decimalTotalContext.Add(nonDecimal, t.decimal, nonDecimal))
	return nonDecimal
}

// Result reads a growing window without changing its running total.
func (t *NumericTotal) Result(average bool) any {
	if average {
		return t.Average()
	}
	return t.Sum()
}

// Sum returns the sum in the narrowest BSON type allowed by its numeric inputs.
func (t *NumericTotal) Sum() any {
	if t.decimal != nil {
		return must.NotFail(primitive.ParseDecimal128(t.decimalSum().String()))
	}
	if t.hasDouble || !t.integers.IsInt64() {
		return t.doubleSum()
	}
	value := t.integers.Int64()
	if !t.hasLong && value >= math.MinInt32 && value <= math.MaxInt32 {
		return int32(value)
	}
	return value
}

// Average returns a decimal, a double, or null when no numeric input was seen.
func (t *NumericTotal) Average() any {
	if t.count == 0 {
		return types.Null
	}
	if t.decimal != nil {
		total := t.decimalSum()
		must.NotFail(DecimalQuo(&decimalTotalContext, total, total, apd.New(int64(t.count), 0)))
		return must.NotFail(primitive.ParseDecimal128(total.String()))
	}
	return t.doubleSum() / float64(t.count)
}

// SumNumbers sums numeric values and ignores other BSON values.
func SumNumbers(values ...any) any {
	var total NumericTotal
	for _, v := range values {
		total.Add(v)
	}
	return total.Sum()
}

// AverageNumbers averages numeric values and ignores other BSON values.
func AverageNumbers(values []any) any {
	var total NumericTotal
	for _, v := range values {
		total.Add(v)
	}
	return total.Average()
}
