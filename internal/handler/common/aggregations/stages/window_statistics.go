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
	"math"
	"math/big"
	"strconv"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type windowStatistics struct {
	input any
	alpha *apd.Decimal
}

func parseWindowStatistics(name string, value any) (*windowStatistics, error) {
	if name != "$expMovingAvg" {
		return &windowStatistics{input: value}, nil
	}

	spec, ok := value.(*types.Document)
	if !ok || spec.Len() != 2 || !spec.Has("input") || spec.Has("N") == spec.Has("alpha") {
		return nil, windowRangeError("$expMovingAvg requires 'input' and exactly one of 'N' or 'alpha'")
	}
	result := &windowStatistics{input: must.NotFail(spec.Get("input"))}
	if raw, err := spec.Get("N"); err == nil {
		var n int64
		if decimal, ok := raw.(types.Decimal128); ok {
			value, parseErr := operators.DecimalOperand(decimal)
			if parseErr != nil {
				return nil, parseErr
			}
			n, err = value.Int64()
		} else {
			n, err = handlerparams.GetWholeNumberParam(raw)
		}
		if err != nil || n <= 0 {
			return nil, windowRangeError("$expMovingAvg N must be a positive integer")
		}

		ctx := aggregations.DecimalContext()
		denominator := apd.New(n, 0)
		if _, err := ctx.Add(denominator, denominator, apd.New(1, 0)); err != nil {
			return nil, err
		}
		result.alpha = new(apd.Decimal)
		if _, err := aggregations.DecimalQuo(&ctx, result.alpha, apd.New(2, 0), denominator); err != nil {
			return nil, err
		}
	} else {
		raw := must.NotFail(spec.Get("alpha"))
		if !windowStatisticsNumeric(raw) {
			return nil, windowRangeError("$expMovingAvg alpha must be between 0 and 1, exclusive")
		}
		alpha, err := operators.DecimalOperand(raw)
		if err != nil || alpha.Form != apd.Finite || alpha.Sign() <= 0 || alpha.Cmp(apd.New(1, 0)) >= 0 {
			return nil, windowRangeError("$expMovingAvg alpha must be between 0 and 1, exclusive")
		}
		result.alpha = alpha
	}
	return result, nil
}

func computeWindowStatistics(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	if out.op == "$expMovingAvg" {
		return computeExpMovingAvg(ctx, part, outputs, out)
	}
	return computeCovariance(ctx, part, outputs, out)
}

func windowStatisticsNumeric(value any) bool {
	switch value.(type) {
	case types.Decimal128, float64, int32, int64:
		return true
	default:
		return false
	}
}

func computeExpMovingAvg(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	spec := out.statistics
	decimalCtx := aggregations.DecimalContext()
	var complement apd.Decimal
	if _, err := decimalCtx.Sub(&complement, apd.New(1, 0), spec.alpha); err != nil {
		return err
	}
	var result any = types.Null
	var average apd.Decimal
	var initialized, decimalResult bool
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := operators.EvaluateExpression(spec.input, doc)
		if err != nil {
			return err
		}
		if windowStatisticsNumeric(value) {
			number, err := operators.DecimalOperand(value)
			if err != nil {
				return err
			}
			if initialized {
				ops := apd.MakeErrDecimal(&decimalCtx)
				var weighted apd.Decimal
				ops.Mul(&weighted, number, spec.alpha)
				ops.Mul(&average, &average, &complement)
				ops.Add(&average, &weighted, &average)
				if err := ops.Err(); err != nil {
					return err
				}
			} else {
				average.Set(number)
				initialized = true
			}
			_, decimal := value.(types.Decimal128)
			decimalResult = decimalResult || decimal
			if decimalResult {
				result, err = primitive.ParseDecimal128(average.String())
				if err != nil {
					return err
				}
			} else {
				// Float64 returns the rounded value even if conversion overflows.
				result, _ = average.Float64()
			}
		}
		outputs[i].Set(out.field, result)
	}
	return nil
}

// covariancePrefix holds exact moments for finite pairs and independent counts
// for non-finite observations so they only affect frames that contain them.
type covariancePrefix struct {
	x, y, xy        big.Rat
	count, positive int64
	negative, nan   int64
	decimals        int64
}

func computeCovariance(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	sortValues, err := frameSortValues(part, out.window)
	if err != nil {
		return err
	}
	prefix := make([]covariancePrefix, len(part)+1)
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := operators.EvaluateExpression(out.statistics.input, doc)
		if err != nil {
			return err
		}
		pair, _ := value.(*types.Array)
		prefix[i+1].appendPair(&prefix[i], pair)
	}

	sample := out.op == "$covarianceSamp"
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
			value, err = prefix[hi+1].difference(&prefix[lo], sample)
			if err != nil {
				return err
			}
		}
		outputs[i].Set(out.field, value)
	}
	return nil
}

func (p *covariancePrefix) appendPair(prior *covariancePrefix, pair *types.Array) {
	p.x.Set(&prior.x)
	p.y.Set(&prior.y)
	p.xy.Set(&prior.xy)
	p.count, p.positive, p.negative, p.nan = prior.count, prior.positive, prior.negative, prior.nan
	p.decimals = prior.decimals
	if pair == nil || pair.Len() != 2 {
		return
	}
	x, y := must.NotFail(pair.Get(0)), must.NotFail(pair.Get(1))
	if !windowStatisticsNumeric(x) || !windowStatisticsNumeric(y) {
		return
	}
	_, xDecimal := x.(types.Decimal128)
	_, yDecimal := y.(types.Decimal128)
	if xDecimal || yDecimal {
		p.decimals++
	}
	a, xSpecial := covarianceCoordinate(x)
	b, ySpecial := covarianceCoordinate(y)
	switch {
	case math.IsNaN(xSpecial) || math.IsNaN(ySpecial) || xSpecial*ySpecial == -1:
		p.nan++
	case xSpecial == 1 || ySpecial == 1:
		p.positive++
	case xSpecial == -1 || ySpecial == -1:
		p.negative++
	default:
		p.count++
		var product big.Rat
		p.x.Add(&p.x, a)
		p.y.Add(&p.y, b)
		p.xy.Add(&p.xy, product.Mul(a, b))
	}
}

// covarianceCoordinate returns an exact finite coordinate or a marker for
// positive infinity (1), negative infinity (-1), or NaN.
func covarianceCoordinate(value any) (*big.Rat, float64) {
	switch value := value.(type) {
	case types.Decimal128:
		if value.IsNaN() {
			return nil, math.NaN()
		}
		if sign := value.IsInf(); sign != 0 {
			return nil, float64(sign)
		}
		rat, _ := new(big.Rat).SetString(value.String())
		return rat, 0
	case float64:
		switch {
		case math.IsNaN(value):
			return nil, math.NaN()
		case math.IsInf(value, 1):
			return nil, 1
		case math.IsInf(value, -1):
			return nil, -1
		}
	}
	return seriesCoordinate(value), 0
}

func (p *covariancePrefix) difference(prior *covariancePrefix, sample bool) (any, error) {
	n := p.count - prior.count
	if n == 0 || sample && n == 1 {
		return types.Null, nil
	}
	if n == 1 {
		return float64(0), nil
	}
	decimal := p.decimals > prior.decimals
	positive := p.positive > prior.positive
	negative := p.negative > prior.negative
	var special float64
	switch {
	case p.nan > prior.nan || positive && negative:
		special = math.NaN()
	case positive:
		special = math.Inf(1)
	case negative:
		special = math.Inf(-1)
	}
	if math.IsNaN(special) || math.IsInf(special, 0) {
		if decimal {
			return primitive.ParseDecimal128(strconv.FormatFloat(special, 'g', -1, 64))
		}
		return special, nil
	}
	var x, y, xy, divisor big.Rat
	x.Sub(&p.x, &prior.x)
	y.Sub(&p.y, &prior.y)
	xy.Sub(&p.xy, &prior.xy)
	x.Mul(&x, &y)
	x.Quo(&x, divisor.SetInt64(n))
	xy.Sub(&xy, &x)
	if sample {
		n--
	}
	xy.Quo(&xy, divisor.SetInt64(n))
	if decimal {
		return windowDecimalRational(&xy)
	}
	result, _ := xy.Float64()
	return result, nil
}

// windowDecimalRational rounds an exact window total to BSON Decimal128.
func windowDecimalRational(value *big.Rat) (types.Decimal128, error) {
	decimalCtx := aggregations.DecimalContext()
	numerator := apd.NewWithBigInt(new(apd.BigInt).SetMathBigInt(value.Num()), 0)
	denominator := apd.NewWithBigInt(new(apd.BigInt).SetMathBigInt(value.Denom()), 0)
	var result apd.Decimal
	if _, err := aggregations.DecimalQuo(&decimalCtx, &result, numerator, denominator); err != nil {
		return types.Decimal128{}, err
	}
	return primitive.ParseDecimal128(result.String())
}
