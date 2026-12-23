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

// Package accumulators provides aggregation accumulator operators.
// Accumulators are different from other operators as they perform operations
// on a group of documents rather than a single document.
// They are used only in small subset of available stages (like `$group`).
//
// Accumulators that can be used outside of accumulation with different behaviour (like `$sum`),
// should be stored in both operators and accumulators packages.
package accumulators

import (
	"context"
	"errors"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// newAccumulatorFunc is a type for a function that creates an accumulation operator.
// It takes the arguments extracted from the accumulator document.
type newAccumulatorFunc func(args ...any) (Accumulator, error)

// Accumulator is a common interface for aggregation accumulation operators.
type Accumulator interface {
	// accumulateContext evaluates the group with the operation context.
	// It should always close iterator.
	accumulateContext(ctx context.Context, iter types.DocumentsIterator, _ *types.Document) (any, error)
}

// WindowFrame evaluates an inclusive frame using absolute partition positions.
type WindowFrame func(context.Context, int, []*types.Document) (any, error)

// NewWindowFrame isolates evaluated inputs per output and partition. Each
// frame still uses the original documents for ranking and sort keys.
func NewWindowFrame(acc Accumulator, input any, size int) WindowFrame {
	var cache windowInputs
	switch a := acc.(type) {
	case *arraySelection:
		copy := *a
		copy.window = &cache
		acc = &copy
	case *rankSelection:
		copy := *a
		copy.window = &cache
		acc = &copy
	case *push:
		acc = &push{set: a.set, value: input, window: &cache}
	case nil: // $push has no separate accumulator in the stage parser.
		acc = &push{value: input, window: &cache}
	case *collectArrays:
		copy := *a
		copy.window = &cache
		acc = &copy
	default:
		return nil
	}
	cache.values = make([]any, size)
	return func(ctx context.Context, lo int, docs []*types.Document) (any, error) {
		// Drop references to expired rows. Empty frames may precede the
		// first contributing row, so never evaluate the entire partition.
		if lo > cache.first {
			clear(cache.values[cache.first:lo])
		}
		cache.first, cache.pos = lo, lo
		return AccumulateGroup(ctx, acc, iterator.Values(iterator.ForSlice(docs)), nil)
	}
}

type windowInputs struct {
	values     []any
	first, pos int
}

// next is called once per row in frame order. A missing operand is a
// cached result too, distinct from both BSON null and an unevaluated row.
func (w *windowInputs) next(ctx context.Context, expr any, doc *types.Document) (any, error) {
	if w == nil {
		return operators.EvaluateExpressionContext(ctx, expr, doc)
	}
	i := w.pos
	w.pos++
	if w.values[i] == nil {
		value, err := operators.EvaluateExpressionPreservingMissingContext(ctx, expr, doc)
		if err != nil {
			return nil, err
		}
		if value == nil {
			value = missingWindowInput{}
		}
		w.values[i] = value
	}
	if _, missing := w.values[i].(missingWindowInput); missing {
		return nil, nil
	}
	return w.values[i], nil
}

type missingWindowInput struct{}

// UsesBucketInputOrder reports which accumulators observe pipeline order
// even after $bucketAuto sorts documents to determine bucket boundaries.
func UsesBucketInputOrder(acc Accumulator) bool {
	switch a := acc.(type) {
	case *firstLast, *push, *mergeObjects:
		return true
	case *arraySelection:
		return a.name == "$firstN" || a.name == "$lastN"
	case *collectArrays:
		return a.name == "$concatArrays"
	default:
		return false
	}
}

// NewAccumulator returns accumulator for provided value.
func NewAccumulator(stage, key string, value any) (Accumulator, error) {
	return NewAccumulatorContext(context.Background(), stage, key, value)
}

// NewAccumulatorContext propagates cancellation during operand preparation.
func NewAccumulatorContext(ctx context.Context, stage, key string, value any) (Accumulator, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accumulation, ok := value.(*types.Document)
	if !ok || accumulation.Len() == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageGroupInvalidAccumulator,
			fmt.Sprintf("The field '%s' must be an accumulator object", key),
			stage+" (stage)",
		)
	}

	// accumulation document contains only one field.
	if accumulation.Len() > 1 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageGroupMultipleAccumulator,
			fmt.Sprintf("The field '%s' must specify one accumulator", key),
			stage+" (stage)",
		)
	}

	operator := accumulation.Command()

	expr := must.NotFail(accumulation.Get(operator))

	// These accumulators take one expression, which can itself be an array.
	switch operator {
	case "$mergeObjects":
		return newMergeObjects(stage, expr), nil
	case "$top", "$bottom", "$topN", "$bottomN", "$firstN", "$lastN", "$minN", "$maxN":
		acc, err := Accumulators[operator](expr)
		if err != nil {
			return nil, err
		}
		switch a := acc.(type) {
		case *arraySelection:
			a.groupCount = stage == "$group" || stage == "$bucket"
		case *rankSelection:
			a.groupCount = stage == "$group" || stage == "$bucket"
		}
		return acc, nil
	case "$addToSet", "$concatArrays", "$setUnion":
		return Accumulators[operator](expr)
	}

	var args []any

	switch expr := expr.(type) {
	case *types.Document:
		args = append(args, expr)
	case *types.Array:
		iter := expr.Iterator()
		defer iter.Close()

		for {
			_, v, err := iter.Next()

			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			args = append(args, v)
		}
	default:
		args = append(args, expr)
	}

	newAccumulator, ok := Accumulators[operator]
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrNotImplemented,
			fmt.Sprintf("%s accumulator %q is not implemented yet", stage, operator),
			operator+" (accumulator)",
		)
	}

	if operator == "$accumulator" {
		newAccumulator = func(args ...any) (Accumulator, error) { return parseJavaScriptAccumulator(ctx, args...) }
	}
	accumulator, err := newAccumulator(args...)
	if err != nil {
		return nil, err
	}
	if js, ok := accumulator.(*javaScriptAccumulator); ok && stage == "$bucketAuto" {
		if err := js.validateConstantInitializer(ctx); err != nil {
			return nil, err
		}
	}
	return accumulator, nil
}

// Accumulators maps all aggregation accumulators.
var Accumulators = map[string]newAccumulatorFunc{
	// sorted alphabetically
	"$accumulator":  newJavaScriptAccumulator,
	"$addToSet":     newAddToSet,
	"$avg":          newAvg,
	"$bottom":       newRankSelection("$bottom"),
	"$bottomN":      newRankSelection("$bottomN"),
	"$concatArrays": newCollectArrays("$concatArrays"),
	"$count":        newCount,
	"$first":        newFirst,
	"$firstN":       newArraySelection("$firstN"),
	"$last":         newLast,
	"$lastN":        newArraySelection("$lastN"),
	"$max":          newMax,
	"$maxN":         newArraySelection("$maxN"),
	"$median":       newPercentile("$median"),
	"$min":          newMin,
	"$minN":         newArraySelection("$minN"),
	"$percentile":   newPercentile("$percentile"),
	"$push":         newPush,
	"$setUnion":     newCollectArrays("$setUnion"),
	"$stdDevPop":    newStdDevPop,
	"$stdDevSamp":   newStdDevSamp,
	"$sum":          newSum,
	"$top":          newRankSelection("$top"),
	"$topN":         newRankSelection("$topN"),
	// please keep sorted alphabetically
}
