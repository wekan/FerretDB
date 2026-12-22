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
	"context"
	"errors"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// numericSummary represents expressions that consume a list or a single array.
type numericSummary struct {
	name string
	args []any
}

// newNumericSummary returns a constructor for the given summary expression.
func newNumericSummary(name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		return &numericSummary{name: name, args: args}, nil
	}
}

// newMax returns `$max` expression operator.
func newMax(args ...any) (Operator, error) {
	return newNumericSummary("$max")(args...)
}

// newMin returns `$min` expression operator.
func newMin(args ...any) (Operator, error) {
	return newNumericSummary("$min")(args...)
}

// newSum returns `$sum` expression operator.
func newSum(args ...any) (Operator, error) {
	return newNumericSummary("$sum")(args...)
}

// newAvg returns `$avg` expression operator.
func newAvg(args ...any) (Operator, error) {
	return newNumericSummary("$avg")(args...)
}

// values evaluates the operator arguments and flattens them into a list of
// values. When called with a single argument that resolves to an array, the
// array elements are used; otherwise the evaluated arguments are used directly.
func (o *numericSummary) values(ctx context.Context, doc *types.Document) ([]any, error) {
	evaluated := make([]any, 0, len(o.args))

	for _, arg := range o.args {
		v, err := EvaluateExpressionContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}

		evaluated = append(evaluated, v)
	}

	if len(evaluated) == 1 {
		arr, ok := evaluated[0].(*types.Array)
		if !ok {
			return evaluated, nil
		}

		res := make([]any, 0, arr.Len())

		iter := arr.Iterator()
		defer iter.Close()

		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			_, v, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			res = append(res, v)
		}

		return res, nil
	}

	return evaluated, nil
}

// Process implements Operator interface.
func (o *numericSummary) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *numericSummary) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	values, err := o.values(ctx, doc)
	if err != nil {
		return nil, err
	}

	switch o.name {
	case "$avg", "$sum":
		var total aggregations.NumericTotal
		for _, value := range values {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			total.Add(value)
		}
		if o.name == "$avg" {
			return total.Average(), nil
		}
		return total.Sum(), nil
	case "$stdDevPop", "$stdDevSamp":
		var deviation aggregations.StandardDeviation
		for _, value := range values {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			deviation.Add(value)
		}
		return deviation.Result(o.name == "$stdDevSamp"), nil
	default:
		return minMax(ctx, o.name, values)
	}
}

// minMax returns the minimum (for `$min`) or maximum (for `$max`) of values,
// ignoring null and missing values. It returns Null for an empty result.
func minMax(ctx context.Context, name string, values []any) (any, error) {
	locale := aggregations.ReadCollation(ctx)
	var best, bestKey any

	found := false

	for _, v := range values {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if isNullValue(v) {
			continue
		}

		key := locale.Key(v)
		if !found {
			best, bestKey = v, key
			found = true

			continue
		}

		cmp := types.CompareForAggregation(key, bestKey)

		if name == "$max" && cmp == types.Greater {
			best, bestKey = v, key
		}

		if name == "$min" && cmp == types.Less {
			best, bestKey = v, key
		}
	}

	if !found {
		return types.Null, nil
	}

	return best, nil
}

// check interfaces
var (
	_ Operator = (*numericSummary)(nil)
)
