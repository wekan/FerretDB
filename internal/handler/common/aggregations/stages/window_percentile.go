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
	"slices"
	stdsort "sort"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
)

func computeWindowPercentile(ctx context.Context, part, outputs []*types.Document, out windowOutput) error {
	sortValues, err := frameSortValues(ctx, part, out.window)
	if err != nil {
		return err
	}
	if !out.window.removesRows() {
		return computeGrowingPercentile(ctx, part, outputs, out, sortValues)
	}
	type observation struct {
		value   float64
		numeric bool
	}
	observations := make([]observation, len(part))
	var sample []float64
	previousLo, previousHi := 0, -1
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		lo, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}
		// MongoDB inserts new observations before removing expired ones.
		// The double comparisons intentionally leave NaN unordered.
		for j := max(lo, previousHi+1); j <= hi; j++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			value, err := operators.EvaluateExpressionContext(ctx, out.percentile.Input, part[j])
			if err != nil {
				return err
			}
			n, numeric := operators.PercentileNumericValue(value)
			observations[j] = observation{n, numeric}
			if numeric {
				at := stdsort.Search(len(sample), func(k int) bool { return n < sample[k] })
				sample = slices.Insert(sample, at, n)
			}
		}

		expired := min(lo-1, previousHi)
		if lo > hi {
			expired = previousHi
		}
		for j := previousLo; j <= expired; j++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			old := observations[j]
			if old.numeric {
				at := stdsort.Search(len(sample), func(k int) bool { return !(sample[k] < old.value) })
				if at == len(sample) || old.value < sample[at] {
					return windowRangeError("Cannot remove a value not tracked by the percentile window")
				}
				sample = slices.Delete(sample, at, at+1)
			}
		}
		value, err := out.percentile.RankedSample(ctx, sample)
		if err != nil {
			return err
		}
		outputs[i].Set(out.field, value)
		previousLo, previousHi = lo, hi
		if lo > hi {
			previousLo, previousHi = 0, -1
		}
	}
	return nil
}

// Growing frames share a left edge. Evaluate each input once as the right edge advances.
func computeGrowingPercentile(ctx context.Context, part, outputs []*types.Document, out windowOutput, sortValues []any) error {
	var digest operators.PercentileDigest
	next := 0
	var result any
	for i := range part {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, hi, err := frameBounds(i, len(part), out.window, sortValues)
		if err != nil {
			return err
		}
		dirty := result == nil
		for ; next <= hi; next++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			value, err := operators.EvaluateExpressionContext(ctx, out.percentile.Input, part[next])
			if err != nil {
				return err
			}
			if n, ok := operators.PercentileNumber(value); ok {
				digest.Add(n)
				dirty = true
			}
		}
		if dirty {
			result, err = out.percentile.Approximate(ctx, &digest)
			if err != nil {
				return err
			}
		}
		outputs[i].Set(out.field, result)
	}
	return nil
}
