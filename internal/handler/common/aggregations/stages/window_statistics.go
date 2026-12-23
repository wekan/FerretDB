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

func parseWindowStatistics(ctx context.Context, name string, value any) (*windowStatistics, error) {
	if name != "$expMovingAvg" {
		return &windowStatistics{input: value}, operators.ValidateExpressionSyntax(ctx, value)
	}

	spec, ok := value.(*types.Document)
	if !ok || spec.Len() != 2 || !spec.Has("input") || spec.Has("N") == spec.Has("alpha") {
		return nil, rangeParseError("$expMovingAvg requires 'input' and exactly one of 'N' or 'alpha'")
	}
	result := &windowStatistics{input: must.NotFail(spec.Get("input"))}
	if err := operators.ValidateExpressionSyntax(ctx, result.input); err != nil {
		return nil, err
	}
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
			return nil, rangeParseError("$expMovingAvg N must be a positive integer")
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
			return nil, rangeParseError("$expMovingAvg alpha must be between 0 and 1, exclusive")
		}
		alpha, err := operators.DecimalOperand(raw)
		if err != nil || alpha.Form != apd.Finite || alpha.Sign() <= 0 || alpha.Cmp(apd.New(1, 0)) >= 0 {
			return nil, rangeParseError("$expMovingAvg alpha must be between 0 and 1, exclusive")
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
		value, err := operators.EvaluateExpressionContext(ctx, spec.input, doc)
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

func computeCovariance(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	sortValues, err := frameSortValues(ctx, part, out.window)
	if err != nil {
		return err
	}
	pairs := make([]*types.Array, len(part))

	rolling := covarianceWindow{hi: -1}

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
			// Evaluate only entering rows. Keep their pairs for removal, so
			// overlapping frames never evaluate the same expression twice.
			for j := max(lo, rolling.hi+1); j <= hi; j++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				value, err := operators.EvaluateExpressionContext(ctx, out.statistics.input, part[j])
				if err != nil {
					return err
				}
				pair, _ := value.(*types.Array)
				if pair == nil || pair.Len() != 2 {
					continue
				}
				x, y := must.NotFail(pair.Get(0)), must.NotFail(pair.Get(1))
				if !windowStatisticsNumeric(x) || !windowStatisticsNumeric(y) {
					continue
				}
				pairs[j] = pair
			}
			value, err = rolling.result(ctx, pairs, lo, hi, sample)
			if err != nil {
				return err
			}
		} else {
			rolling = covarianceWindow{hi: -1}
		}
		outputs[i].Set(out.field, value)
	}
	return nil
}

// covarianceWindow maintains the removable means and co-moment for a
// partition. Each update uses BSON arithmetic so that
// the type and rounding of intermediate terms survive across frames.
type covarianceWindow struct {
	lo, hi      int
	count       int64
	x, y, cross windowNumericTotal
}

func (w *covarianceWindow) result(ctx context.Context, pairs []*types.Array, lo, hi int, sample bool) (any, error) {
	for i := max(w.hi+1, lo); i <= hi; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := w.update(pairs[i], 1); err != nil {
			return nil, err
		}
	}
	for i := w.lo; i < min(lo, w.hi+1); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := w.update(pairs[i], -1); err != nil {
			return nil, err
		}
	}
	w.lo, w.hi = lo, hi
	if w.count == 1 && !sample {
		return float64(0), nil
	}
	count := w.count
	if sample {
		count--
	}
	if count <= 0 {
		return types.Null, nil
	}
	sum, err := w.cross.result()
	if err != nil {
		return nil, err
	}
	return windowArithmetic("$divide", sum, float64(count))
}

func (w *covarianceWindow) update(pair *types.Array, sign int) error {
	if pair == nil {
		return nil
	}
	x, y := must.NotFail(pair.Get(0)), must.NotFail(pair.Get(1))
	if special := nonFiniteCovariancePair(x, y); special != nil {
		w.cross.update(special, sign)
		return nil
	}

	xCount, yCount := w.count, w.count
	w.count += int64(sign)
	if w.count == 0 {
		w.x, w.y, w.cross = windowNumericTotal{}, windowNumericTotal{}, windowNumericTotal{}
		return nil
	}
	if sign > 0 {
		w.y.update(y, sign)
		yCount = w.count
	} else {
		w.x.update(x, sign)
		xCount = w.count
	}
	meanX, err := covarianceMean(&w.x, xCount)
	if err != nil {
		return err
	}
	meanY, err := covarianceMean(&w.y, yCount)
	if err != nil {
		return err
	}
	deltaX, err := windowArithmetic("$subtract", x, meanX)
	if err != nil {
		return err
	}
	deltaY, err := windowArithmetic("$subtract", y, meanY)
	if err != nil {
		return err
	}
	product, err := windowArithmetic("$multiply", deltaX, deltaY)
	if err != nil {
		return err
	}
	w.cross.update(product, sign)
	if sign > 0 {
		w.x.update(x, sign)
	} else {
		w.y.update(y, sign)
	}
	return nil
}

func covarianceMean(sum *windowNumericTotal, count int64) (any, error) {
	if count == 0 {
		return types.Null, nil
	}
	result, err := sum.result()
	if err != nil {
		return nil, err
	}
	if _, ok := result.(types.Decimal128); ok {
		return windowArithmetic("$divide", result, count)
	}
	return windowArithmetic("$divide", result, float64(count))
}

func nonFiniteCovariancePair(x, y any) any {
	var positive, negative, nan, decimal bool
	for _, value := range []any{x, y} {
		var n float64
		switch value := value.(type) {
		case types.Decimal128:
			if value.IsNaN() {
				nan = true
				continue
			}
			decimal = true
			if sign := value.IsInf(); sign != 0 {
				n = math.Inf(sign)
			}
		case float64:
			n = value
		}
		positive = positive || math.IsInf(n, 1)
		negative = negative || math.IsInf(n, -1)
		nan = nan || math.IsNaN(n)
	}
	var result float64
	switch {
	case nan || positive && negative:
		result = math.NaN()
	case positive:
		result = math.Inf(1)
	case negative:
		result = math.Inf(-1)
	default:
		return nil
	}
	if decimal {
		return must.NotFail(primitive.ParseDecimal128(strconv.FormatFloat(result, 'g', -1, 64)))
	}
	return result
}
