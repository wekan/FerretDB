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
	"fmt"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// filter represents `$filter` operator.
type filter struct {
	input    any
	cond     any
	limit    any
	bindings arrayBindings
}

// newFilter returns `$filter` operator.
//
// The specification document has the shape
// `{input: <arrayExpr>, cond: <expr>, as: <name>, limit: <expr>}`.
// For each element of the evaluated `input` array, `cond` is evaluated with the
// variable `$$<as>` (defaulting to `$$this`) bound to that element, and the
// element is kept when `cond` is truthy. The optional `limit` caps the number of
// returned elements.
func newFilter(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$filter",
			fmt.Sprintf("Expression $filter takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseFilter(args[0], nil)
}

func parseFilter(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(28646, "$filter only supports an object as its argument")
	}

	if err := validateArrayOptions("$filter", spec); err != nil {
		return nil, err
	}

	input, err := spec.Get("input")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(28648, "Missing 'input' parameter to $filter")
	}

	cond, err := spec.Get("cond")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(28650, "Missing 'cond' parameter to $filter")
	}

	if validate != nil {
		if err := validate(input); err != nil {
			return nil, err
		}
	}
	bindings, err := parseArrayBindings("$filter", spec)
	if err != nil {
		return nil, err
	}

	if validate != nil {
		if err := validate(cond); err != nil {
			return nil, err
		}
	}
	f := &filter{input: input, cond: cond, bindings: bindings}

	if spec.Has("limit") {
		limitValue, _ := spec.Get("limit")
		if validate != nil {
			if err := validate(limitValue); err != nil {
				return nil, err
			}
		}
		f.limit = limitValue
	}

	return f, nil
}

// Process implements Operator interface.
func (f *filter) Process(doc *types.Document) (any, error) {
	return f.processWithContext(context.Background(), doc)
}

func (f *filter) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := evaluateExpressionValue(ctx, f.input, doc, false)
	if err != nil {
		return nil, err
	}

	if isNullValue(input) {
		return types.Null, nil
	}

	arr, ok := input.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(28651, fmt.Sprintf("input to $filter must be an array not %s", handlerparams.AliasFromType(input)))
	}

	if arr.Len() == 0 {
		return arr, nil
	}

	limit := int64(-1)

	if f.limit != nil {
		limitValue, err := evaluateExpressionValue(ctx, f.limit, doc, false)
		if err != nil {
			return nil, err
		}

		if !isNullValue(limitValue) {
			n, err := exactIntegerOperand(limitValue)
			if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
				return nil, handlererrors.NewCommandErrorMsg(327391,
					fmt.Sprintf("$filter: limit must be represented as a 32-bit integral value: %s", types.FormatAnyValue(limitValue)))
			}
			if n < 1 {
				return nil, handlererrors.NewCommandErrorMsg(327392,
					fmt.Sprintf("$filter: limit must be greater than 0: %s", types.FormatAnyValue(limitValue)))
			}

			limit = n
		}
	}

	res := types.MakeArray(0)

	iter := iterator.WithContext(ctx, arr.Iterator())
	defer iter.Close()

	for {
		index, elem, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		if limit >= 0 && int64(res.Len()) >= limit {
			break
		}

		// bind the `$$<as>` variable to the element by substituting it into `cond`,
		// then evaluate the resulting variable-free expression against the document.
		bound, err := f.bindings.bind(f.cond, index, elem, nil)
		if err != nil {
			return nil, err
		}

		v, err := evaluateExpressionValue(ctx, bound, doc, false)
		if err != nil {
			return nil, err
		}

		if IsTruthy(v) {
			res.Append(elem)
		}
	}

	return res, nil
}

// exactIntegerOperand accepts exact integer values, including integral Decimal128.
func exactIntegerOperand(value any) (int64, error) {
	if decimal, ok := value.(types.Decimal128); ok {
		number, err := DecimalOperand(decimal)
		if err != nil {
			return 0, err
		}
		return number.Int64()
	}
	return handlerparams.GetWholeNumberParam(value)
}

// check interfaces
var (
	_ Operator = (*filter)(nil)
)
