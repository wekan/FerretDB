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
	"fmt"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// arrayRank implements the expression forms of $top, $bottom, $topN and $bottomN.
type arrayRank struct {
	name              string
	input, n, pattern any
	sort              arraySortPattern
	bottom, multiple  bool
	errors            arrayRankErrors
}

type arrayRankErrors struct {
	specType, unknownOption, missingInput, missingN handlererrors.ErrorCode
	inputType, nType, negativeN                     handlererrors.ErrorCode
}

func newArrayRank(name string) newOperatorFunc {
	var codes arrayRankErrors
	switch name {
	case "$top":
		codes = arrayRankErrors{specType: handlererrors.ErrArrayTopSpecType, unknownOption: handlererrors.ErrArrayTopUnknownOption, missingInput: handlererrors.ErrArrayTopMissingInput, inputType: handlererrors.ErrArrayTopInputType}
	case "$bottom":
		codes = arrayRankErrors{specType: handlererrors.ErrArrayBottomSpecType, unknownOption: handlererrors.ErrArrayBottomUnknownOption, missingInput: handlererrors.ErrArrayBottomMissingInput, inputType: handlererrors.ErrArrayBottomInputType}
	case "$topN":
		codes = arrayRankErrors{specType: handlererrors.ErrArrayTopNSpecType, unknownOption: handlererrors.ErrArrayTopNUnknownOption, missingInput: handlererrors.ErrArrayTopNMissingInput,
			missingN: handlererrors.ErrArrayTopNMissingCount, inputType: handlererrors.ErrArrayTopNInputType, nType: handlererrors.ErrArrayTopNCountType, negativeN: handlererrors.ErrArrayTopNNegativeCount}
	case "$bottomN":
		codes = arrayRankErrors{specType: handlererrors.ErrArrayBottomNSpecType, unknownOption: handlererrors.ErrArrayBottomNUnknownOption, missingInput: handlererrors.ErrArrayBottomNMissingInput,
			missingN: handlererrors.ErrArrayBottomNMissingCount, inputType: handlererrors.ErrArrayBottomNInputType, nType: handlererrors.ErrArrayBottomNCountType, negativeN: handlererrors.ErrArrayBottomNNegativeCount}
	}

	return func(args ...any) (Operator, error) {
		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(codes.specType,
				name+" requires an object as an argument, found: "+handlerparams.AliasFromType(args[0]))
		}
		o := &arrayRank{
			name: name, errors: codes, sort: arraySortPattern{order: types.Ascending},
			bottom: name == "$bottom" || name == "$bottomN", multiple: codes.missingN != 0,
		}

		iter := spec.Iterator()
		defer iter.Close()
		for range spec.Len() {
			key, value, err := iter.Next()
			if err != nil {
				return nil, err
			}
			switch {
			case key == "input":
				o.input = value
			case key == "n" && o.multiple:
				o.n = value
			case key == "sortBy":
				o.pattern = value
				o.sort, err = parseArraySortPattern(value)
				if err != nil {
					return nil, err
				}
			default:
				return nil, handlererrors.NewCommandErrorMsg(codes.unknownOption, name+" found an unknown argument: "+key)
			}
		}

		if o.multiple && o.n == nil {
			return nil, handlererrors.NewCommandErrorMsg(codes.missingN, name+" requires 'n' to be specified")
		}
		if o.input == nil {
			return nil, handlererrors.NewCommandErrorMsg(codes.missingInput, name+" requires 'input' to be specified")
		}
		return o, nil
	}
}

// bindExpressions visits only expression operands, leaving the sort pattern literal.
func (o *arrayRank) bindExpressions(bind func(any) (any, error)) (*types.Document, error) {
	spec := types.MakeDocument(3)
	if o.multiple {
		n, err := bind(o.n)
		if err != nil {
			return nil, err
		}
		spec.Set("n", n)
	}
	input, err := bind(o.input)
	if err != nil {
		return nil, err
	}
	spec.Set("input", input)
	if o.pattern != nil {
		spec.Set("sortBy", o.pattern)
	}
	return types.NewDocument(o.name, spec)
}

// Process implements Operator interface.
func (o *arrayRank) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *arrayRank) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	if doc == nil {
		return types.Null, nil // The group and $expr validators pass no input document.
	}

	var nValue any
	if o.multiple {
		var err error
		nValue, err = EvaluateExpressionContext(ctx, o.n, doc)
		if err != nil {
			return nil, err
		}
	}
	input, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(input) || o.multiple && isNullValue(nValue) {
		return types.Null, nil
	}

	n := int64(1)
	if o.multiple {
		n, err = arrayRankCount(nValue)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(o.errors.nType,
				fmt.Sprintf("The 'n' argument to %s must be an integer, but was of type: %s", o.name, handlerparams.AliasFromType(nValue)))
		}
	}
	arr, ok := input.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(o.errors.inputType,
			fmt.Sprintf("The input argument to %s must be an array, but was of type: %s", o.name, handlerparams.AliasFromType(input)))
	}
	if n < 0 {
		return nil, handlererrors.NewCommandErrorMsg(o.errors.negativeN, o.name+" requires 'n' to be non-negative")
	}
	if arr.Len() == 0 || n == 0 {
		if o.multiple {
			return types.MakeArray(0), nil
		}
		return types.Null, nil
	}

	if !o.multiple {
		collation := aggregations.ReadCollation(ctx)
		best := must.NotFail(arr.Get(0))
		bestKey := collation.Key(best)
		for i := 1; i < arr.Len(); i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value := must.NotFail(arr.Get(i))
			key := collation.Key(value)
			order := o.sort.compare(key, bestKey)
			if (!o.bottom && order == types.Less) || (o.bottom && order == types.Greater) {
				best, bestKey = value, key
			}
		}
		return best, nil
	}

	values, err := sortedValues(ctx, arr, o.sort.compare)
	if err != nil {
		return nil, err
	}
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

func arrayRankCount(value any) (int64, error) {
	if decimal, ok := value.(types.Decimal128); ok {
		number, err := DecimalOperand(decimal)
		if err != nil {
			return 0, err
		}
		return number.Int64()
	}
	if n, ok := value.(float64); ok && n >= -float64(math.MinInt64) {
		return 0, handlerparams.ErrLongExceededPositive
	}
	return handlerparams.GetWholeNumberParam(value)
}
