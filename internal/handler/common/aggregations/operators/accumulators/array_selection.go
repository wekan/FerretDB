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

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type arraySelection struct {
	name     string
	input, n any
}

func newArraySelection(name string) newAccumulatorFunc {
	return func(args ...any) (Accumulator, error) {
		input, n, err := operators.ParseArraySelection(name, args...)
		if err != nil {
			return nil, err
		}
		return &arraySelection{name: name, input: input, n: n}, nil
	}
}

// NewWindowArraySelection binds the constant count once when parsing the window.
func NewWindowArraySelection(name string, spec any) (Accumulator, error) {
	input, expr, err := operators.ParseArraySelection(name, spec)
	if err != nil {
		return nil, err
	}
	rawN, err := operators.EvaluateConstant(expr, nil)
	if err != nil {
		return nil, err
	}
	n, err := operators.ArraySelectionCount(name, rawN)
	if err != nil {
		return nil, err
	}
	return &arraySelection{name: name, input: input, n: n}, nil
}

// AccumulateGroup supplies the finalized group key for operators with a dynamic
// bound. All other accumulators keep their existing execution path.
func AccumulateGroup(ctx context.Context, acc Accumulator, iter types.DocumentsIterator, key any) (any, error) {
	iter = iterator.WithContext(ctx, iter)
	group, _ := key.(*types.Document)
	if js, ok := acc.(*javaScriptAccumulator); ok {
		return js.accumulateContext(ctx, iter, group)
	}
	if selection, ok := acc.(interface {
		accumulate(types.DocumentsIterator, *types.Document) (any, error)
	}); ok {
		return selection.accumulate(iter, group)
	}
	return acc.Accumulate(iter)
}

func (a *arraySelection) Accumulate(iter types.DocumentsIterator) (any, error) {
	return a.accumulate(iter, nil)
}

func (a *arraySelection) accumulate(iter types.DocumentsIterator, group *types.Document) (any, error) {
	defer iter.Close()
	if group == nil {
		group = types.MakeDocument(0)
	}
	rawN, err := operators.EvaluateExpression(a.n, group)
	if err != nil {
		return nil, err
	}
	n, err := operators.ArraySelectionCount(a.name, rawN)
	if err != nil {
		return nil, err
	}
	ranked := a.name == "$minN" || a.name == "$maxN"
	var values []any
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpression(a.input, doc)
		if err != nil {
			return nil, err
		}
		if value == nil {
			value = types.Null
		}
		if _, null := value.(types.NullType); !ranked || !null {
			values = append(values, value)
		}
	}
	if ranked {
		return operators.RankArrayValues(values, n, a.name == "$maxN"), nil
	}
	count := operators.BoundedArrayCount(n, len(values))
	if a.name == "$lastN" {
		values = values[len(values)-count:]
	} else {
		values = values[:count]
	}
	result := types.MakeArray(count)
	result.Append(values...)
	return result, nil
}
