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
	"slices"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// arrayRank implements the expression forms of $top, $bottom, $topN and $bottomN.
type arrayRank struct {
	name     string
	input, n any
	fields   []fieldSort
	order    types.SortType
	bottom   bool
	multiple bool
}

func newArrayRank(name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, arrayRankError(name, "requires one object argument")
		}
		spec, ok := args[0].(*types.Document)
		if !ok || !spec.Has("input") || !spec.Has("sortBy") {
			return nil, arrayRankError(name, "requires 'input' and 'sortBy'")
		}
		o := &arrayRank{
			name: name, input: must.NotFail(spec.Get("input")),
			bottom: name == "$bottom" || name == "$bottomN", multiple: name == "$topN" || name == "$bottomN",
		}
		if o.multiple {
			if spec.Len() != 3 || !spec.Has("n") {
				return nil, arrayRankError(name, "requires exactly 'input', 'sortBy', and 'n'")
			}
			o.n = must.NotFail(spec.Get("n"))
		} else if spec.Len() != 2 {
			return nil, arrayRankError(name, "requires exactly 'input' and 'sortBy'")
		}

		sortBy := must.NotFail(spec.Get("sortBy"))
		if fields, ok := sortBy.(*types.Document); ok {
			var err error
			o.fields, err = parseArraySortFields(name, fields)
			if err != nil {
				return nil, err
			}
		} else {
			direction, err := handlerparams.GetWholeNumberParam(sortBy)
			if err != nil || direction != 1 && direction != -1 {
				return nil, arrayRankError(name, "'sortBy' must be 1, -1, or a sort specification")
			}
			o.order = types.Ascending
			if direction == -1 {
				o.order = types.Descending
			}
		}
		return o, nil
	}
}

func arrayRankError(name, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, name+" "+message, name)
}

func (o *arrayRank) Process(doc *types.Document) (any, error) {
	if doc == nil {
		return types.Null, nil // The group and $expr validators pass no input document.
	}
	n := int64(1)
	if o.multiple {
		value, err := evaluateExpression(o.n, doc)
		if err != nil {
			return nil, err
		}
		n, err = handlerparams.GetWholeNumberParam(value)
		if err != nil || n < 0 {
			return nil, arrayRankError(o.name, "'n' must be a nonnegative integer")
		}
	}
	input, err := evaluateExpression(o.input, doc)
	if err != nil {
		return nil, err
	}
	if input == nil || isNullValue(input) {
		return types.Null, nil
	}
	arr, ok := input.(*types.Array)
	if !ok {
		return nil, arrayRankError(o.name, "'input' must evaluate to an array")
	}
	if arr.Len() == 0 || n == 0 {
		if o.multiple {
			return types.MakeArray(0), nil
		}
		return types.Null, nil
	}

	if !o.multiple {
		best := must.NotFail(arr.Get(0))
		for i := 1; i < arr.Len(); i++ {
			value := must.NotFail(arr.Get(i))
			order := o.compare(value, best)
			if (!o.bottom && order < 0) || (o.bottom && order > 0) {
				best = value
			}
		}
		return best, nil
	}

	values := make([]any, arr.Len())
	for i := range values {
		values[i] = must.NotFail(arr.Get(i))
	}
	slices.SortStableFunc(values, o.compare)
	count := BoundedArrayCount(n, len(values))
	if o.bottom {
		values = values[len(values)-count:]
	} else {
		values = values[:count]
	}
	result := types.MakeArray(count)
	result.Append(values...)
	return result, nil
}

func (o *arrayRank) compare(a, b any) int {
	if o.fields != nil {
		for _, field := range o.fields {
			if order := compareArrayRankValues(fieldValue(a, field.path), fieldValue(b, field.path), field.order); order != 0 {
				return order
			}
		}
		return 0
	}
	return compareArrayRankValues(a, b, o.order)
}

func compareArrayRankValues(a, b any, direction types.SortType) int {
	order := int(types.CompareForAggregation(a, b))
	if direction == types.Descending {
		return -order
	}
	return order
}
