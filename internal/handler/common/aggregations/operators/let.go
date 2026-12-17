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
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// letOp represents `$let` operator.
type letOp struct {
	vars *types.Document
	in   any
}

// newLet returns `$let` operator.
//
// The specification document has the shape `{vars: {<name>: <expr>, ...}, in: <expr>}`.
// Each variable expression is evaluated against the current document and bound
// to `$$<name>`; `in` is then evaluated with those variables substituted.
func newLet(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$let",
			fmt.Sprintf("Expression $let takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseLet(args[0], nil)
}

func parseLet(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(16874), "$let only supports an object as its argument")
	}
	for _, key := range spec.Keys() {
		if key != "vars" && key != "in" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(16875), "Unrecognized parameter to $let: "+key)
		}
	}

	varsVal, err := spec.Get("vars")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(16876), "Missing 'vars' parameter to $let")
	}
	in, err := spec.Get("in")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(16877), "Missing 'in' parameter to $let")
	}

	vars, ok := varsVal.(*types.Document)
	if !ok {
		array, isArray := varsVal.(*types.Array)
		if !isArray {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10065), "invalid parameter: expected an object (vars)")
		}
		if validate != nil {
			if err := validate(array); err != nil {
				return nil, err
			}
		}
		if array.Len() != 0 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, VariableNameErrorMessage("0", true))
		}
		vars = types.MakeDocument(0)
	}

	// MongoDB parses every initializer in the enclosing scope before
	// declaring local names and parsing the body, even when "in" comes first.
	if validate != nil {
		for _, name := range vars.Keys() {
			initializer, _ := vars.Get(name)
			if err := validate(initializer); err != nil {
				return nil, err
			}
		}
		for _, name := range vars.Keys() {
			if msg := VariableNameErrorMessage(name, true); msg != "" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, msg)
			}
		}
		if err := validate(in); err != nil {
			return nil, err
		}
	}
	return &letOp{vars: vars, in: in}, nil
}

// Process implements Operator interface.
func (o *letOp) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *letOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	bound := o.in

	iter := o.vars.Iterator()
	defer iter.Close()

	for {
		name, expr, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		value, err := EvaluateExpressionPreservingMissingContext(ctx, expr, doc)
		if err != nil {
			return nil, err
		}

		// bind `$$<name>` to the evaluated value by substituting it into the
		// (partially bound) `in` expression, reusing the $map/$filter approach.
		bound, err = bindVars(bound, name, value)
		if err != nil {
			return nil, err
		}
	}

	return EvaluateExpressionPreservingMissingContext(ctx, bound, doc)
}

// check interfaces
var (
	_ Operator = (*letOp)(nil)
)
