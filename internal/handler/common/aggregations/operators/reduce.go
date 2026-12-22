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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// reduce represents `$reduce` operator.
type reduce struct {
	input        any
	initialValue any
	in           any
	bindings     arrayBindings
}

// newReduce returns `$reduce` operator.
//
// The specification document has the shape
// `{input: <arrayExpr>, initialValue: <expr>, in: <expr>}`.
// It folds the evaluated `input` array, evaluating `in` for each element with
// the variables `$$value` (the accumulator) and `$$this` (the current element)
// bound, and returns the final accumulator value.
func newReduce(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$reduce",
			fmt.Sprintf("Expression $reduce takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseReduce(args[0], nil)
}

func parseReduce(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40075, "$reduce requires an object as an argument, found: "+handlerparams.AliasFromType(expr))
	}

	// Extended aliases must be checked before interpreting their scoped
	// expressions. The original three-option syntax parses in BSON order.
	withAliases := spec.Has("as") || spec.Has("valueAs") || spec.Has("arrayIndexAs")
	parseOperand := validate
	if withAliases {
		parseOperand = nil
	}
	if err := validateArrayOperands("$reduce", spec, parseOperand); err != nil {
		return nil, err
	}

	input, err := spec.Get("input")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40077, "$reduce requires 'input' to be specified")
	}

	initialValue, err := spec.Get("initialValue")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40078, "$reduce requires 'initialValue' to be specified")
	}

	in, err := spec.Get("in")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40079, "$reduce requires 'in' to be specified")
	}

	bindings, err := parseArrayBindings("$reduce", spec)
	if err != nil {
		return nil, err
	}

	if withAliases && validate != nil {
		if err := validateArrayOperands("$reduce", spec, validate); err != nil {
			return nil, err
		}
	}
	return &reduce{
		input:        input,
		initialValue: initialValue,
		in:           in,
		bindings:     bindings,
	}, nil
}

// Process implements Operator interface.
func (r *reduce) Process(doc *types.Document) (any, error) {
	return missingAsNull(r.processWithContext(context.Background(), doc))
}

func (r *reduce) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := evaluateExpressionValue(ctx, r.input, doc, false)
	if err != nil {
		return nil, err
	}

	if isNullValue(input) {
		return types.Null, nil
	}

	arr, ok := input.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40080, fmt.Sprintf("$reduce requires that 'input' be an array, found: %s", types.FormatAnyValue(input)))
	}

	// A missing accumulator remains observable through $type on the
	// next iteration and can remove a projected field on the final one.
	accumulator, err := EvaluateExpressionPreservingMissingContext(ctx, r.initialValue, doc)
	if err != nil {
		return nil, err
	}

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

		bound, err := r.bindings.bind(r.in, index, elem, accumulator)
		if err != nil {
			return nil, err
		}

		accumulator, err = EvaluateExpressionPreservingMissingContext(ctx, bound, doc)
		if err != nil {
			return nil, err
		}
	}

	return accumulator, nil
}

// check interfaces
var (
	_ Operator = (*reduce)(nil)
)
