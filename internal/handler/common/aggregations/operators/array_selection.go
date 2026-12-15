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
	"fmt"
	"slices"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// arraySelection implements the expression forms of $firstN, $lastN, $minN and $maxN.
type arraySelection struct {
	name     string
	input, n any
}

func newArraySelection(name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(ErrArgsInvalidLen, name, name+" requires one object argument")
		}
		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse, name+" requires an object argument", name)
		}
		input, inputErr := spec.Get("input")
		n, nErr := spec.Get("n")
		if inputErr != nil || nErr != nil || spec.Len() != 2 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse, name+" requires exactly 'input' and 'n'", name)
		}
		return &arraySelection{name: name, input: input, n: n}, nil
	}
}

func (o *arraySelection) Process(doc *types.Document) (any, error) {
	if doc == nil {
		return types.Null, nil // The group and $expr validators pass no input document.
	}

	rawN, err := evaluateExpression(o.n, doc)
	if err != nil {
		return nil, err
	}
	n, err := handlerparams.GetWholeNumberParam(rawN)
	if err != nil || n <= 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, o.name+" requires a positive integer 'n'", o.name)
	}

	value, err := evaluateExpression(o.input, doc)
	if err != nil {
		return nil, err
	}
	input, ok := value.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			fmt.Sprintf("%s requires an array 'input', got %s", o.name, handlerparams.AliasFromType(value)), o.name)
	}

	count := int(min(n, int64(input.Len())))
	switch o.name {
	case "$firstN", "$lastN":
		start := 0
		if o.name == "$lastN" {
			start = input.Len() - count
		}
		res := types.MakeArray(count)
		for i := start; i < start+count; i++ {
			res.Append(must.NotFail(input.Get(i)))
		}
		return res, nil
	default:
		values := make([]any, 0, input.Len())
		for i := range input.Len() {
			value := must.NotFail(input.Get(i))
			if !isNullValue(value) {
				values = append(values, value)
			}
		}
		slices.SortStableFunc(values, func(a, b any) int {
			order := int(types.CompareForAggregation(a, b))
			if o.name == "$maxN" {
				return -order
			}
			return order
		})
		count = min(count, len(values))
		res := types.MakeArray(count)
		res.Append(values[:count]...)
		return res, nil
	}
}
