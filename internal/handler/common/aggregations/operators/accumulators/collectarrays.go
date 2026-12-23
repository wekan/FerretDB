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

package accumulators

import (
	"context"
	"errors"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type collectArrays struct {
	window  *windowInputs
	name    string
	operand any
	field   *aggregations.Expression
}

func newCollectArrays(name string) newAccumulatorFunc {
	return func(args ...any) (Accumulator, error) {
		c := &collectArrays{name: name, operand: args[0]}
		if path, ok := c.operand.(string); ok {
			c.field, _ = aggregations.NewExpression(path, nil)
		}
		return c, nil
	}
}

func (c *collectArrays) accumulateContext(ctx context.Context, iter types.DocumentsIterator, _ *types.Document) (any, error) {
	defer iter.Close()
	result := types.MakeArray(0)
	keys := result
	collation := aggregations.ReadCollation(ctx)
	if c.name == "$setUnion" && collation != nil {
		keys = types.MakeArray(0)
	}
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return result, nil
		}
		if err != nil {
			return nil, err
		}

		var value any
		if c.window != nil {
			value, err = c.window.next(ctx, c.operand, doc)
			if err != nil {
				return nil, err
			}
			if value == nil {
				continue
			}
		} else if c.field != nil {
			value, err = c.field.Evaluate(doc)
			if err != nil {
				// A missing field contributes no elements.
				continue
			}
		} else {
			value, err = operators.EvaluateExpressionContext(ctx, c.operand, doc)
			if err != nil {
				return nil, err
			}
		}

		array, ok := value.(*types.Array)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				fmt.Sprintf("%s requires array inputs, found %T", c.name, value), c.name)
		}

		for i := 0; i < array.Len(); i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			element := must.NotFail(array.Get(i))
			if c.name == "$setUnion" {
				key := collation.Key(element)
				index, err := keys.FindEqualForAggregationContext(ctx, key, 0, keys.Len())
				if err != nil {
					return nil, err
				}
				if index >= 0 {
					continue
				}
				if collation != nil {
					keys.Append(key)
				}
			}
			result.Append(element)
		}
	}
}
