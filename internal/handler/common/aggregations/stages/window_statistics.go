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

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type windowStatistics struct {
	input any
	alpha float64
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
		n, err := handlerparams.GetWholeNumberParam(raw)
		if err != nil || n <= 0 {
			return nil, windowRangeError("$expMovingAvg N must be a positive integer")
		}
		result.alpha = 2 / (float64(n) + 1)
	} else {
		alpha, ok := toFloat64(must.NotFail(spec.Get("alpha")))
		if !ok || !(alpha > 0 && alpha < 1) {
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

func computeExpMovingAvg(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	spec := out.statistics
	var result any = types.Null
	var average float64
	var initialized bool
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		value, err := operators.EvaluateExpression(spec.input, doc)
		if err != nil {
			return err
		}
		if number, ok := toFloat64(value); ok {
			if initialized {
				average = spec.alpha*number + (1-spec.alpha)*average
			} else {
				average, initialized = number, true
			}
			result = average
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
			value = prefix[hi+1].difference(&prefix[lo], sample)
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
	if pair == nil || pair.Len() != 2 {
		return
	}
	x, y := must.NotFail(pair.Get(0)), must.NotFail(pair.Get(1))
	a, xNumeric := toFloat64(x)
	b, yNumeric := toFloat64(y)
	if !xNumeric || !yNumeric {
		return
	}
	switch {
	case math.IsNaN(a) || math.IsNaN(b):
		p.nan++
	case math.IsInf(a, 1) && math.IsInf(b, -1) || math.IsInf(a, -1) && math.IsInf(b, 1):
		p.nan++
	case math.IsInf(a, 1) || math.IsInf(b, 1):
		p.positive++
	case math.IsInf(a, -1) || math.IsInf(b, -1):
		p.negative++
	default:
		p.count++
		x, y := seriesCoordinate(x), seriesCoordinate(y)
		var product big.Rat
		p.x.Add(&p.x, x)
		p.y.Add(&p.y, y)
		p.xy.Add(&p.xy, product.Mul(x, y))
	}
}

func (p *covariancePrefix) difference(prior *covariancePrefix, sample bool) any {
	n := p.count - prior.count
	if n == 0 || sample && n == 1 {
		return types.Null
	}
	if n == 1 {
		return float64(0)
	}
	positive := p.positive > prior.positive
	negative := p.negative > prior.negative
	switch {
	case p.nan > prior.nan || positive && negative:
		return math.NaN()
	case positive:
		return math.Inf(1)
	case negative:
		return math.Inf(-1)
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
	result, _ := xy.Float64()
	return result
}
