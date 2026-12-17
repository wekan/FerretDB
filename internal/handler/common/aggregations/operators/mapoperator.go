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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// mapOp represents `$map` operator.
type mapOp struct {
	input    any
	in       any
	bindings arrayBindings
}

// newMap returns `$map` operator.
//
// The specification document has the shape `{input: <arrayExpr>, as: <name>, in: <expr>}`.
// For each element of the evaluated `input` array, `in` is evaluated with the
// variable `$$<as>` (defaulting to `$$this`) bound to that element, and the
// array of results is returned.
func newMap(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$map",
			fmt.Sprintf("Expression $map takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseMap(args[0], nil)
}

func parseMap(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(16878, "$map only supports an object as its argument")
	}

	if err := validateArrayOptions("$map", spec); err != nil {
		return nil, err
	}

	input, err := spec.Get("input")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(16880, "Missing 'input' parameter to $map")
	}

	in, err := spec.Get("in")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(16882, "Missing 'in' parameter to $map")
	}

	if validate != nil {
		if err := validate(input); err != nil {
			return nil, err
		}
	}
	bindings, err := parseArrayBindings("$map", spec)
	if err != nil {
		return nil, err
	}

	if validate != nil {
		if err := validate(in); err != nil {
			return nil, err
		}
	}
	return &mapOp{input: input, in: in, bindings: bindings}, nil
}

// Process implements Operator interface.
func (m *mapOp) Process(doc *types.Document) (any, error) {
	return m.processWithContext(context.Background(), doc)
}

func (m *mapOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := evaluateExpressionValue(ctx, m.input, doc, false)
	if err != nil {
		return nil, err
	}

	if isNullValue(input) {
		return types.Null, nil
	}

	arr, ok := input.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(16883, fmt.Sprintf("input to $map must be an array not %s", handlerparams.AliasFromType(input)))
	}

	res := types.MakeArray(arr.Len())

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

		// bind the `$$<as>` variable to the element by substituting it into `in`,
		// then evaluate the resulting variable-free expression against the document
		bound, err := m.bindings.bind(m.in, index, elem, nil)
		if err != nil {
			return nil, err
		}

		v, err := evaluateExpressionValue(ctx, bound, doc, false)
		if err != nil {
			return nil, err
		}

		res.Append(v)
	}

	return res, nil
}

// bindVars returns a copy of expression v where every reference to the variable
// `$$name` (and dotted sub-paths `$$name.field`) is replaced by the resolved
// value taken from elem. Other values are returned unchanged, so the result is a
// variable-free expression that can be evaluated by evaluateExpression.
func bindVars(v any, name string, elem any) (any, error) {
	switch v := v.(type) {
	case *types.Document:
		if v.Len() == 1 {
			switch operator := v.Command(); operator {
			case "$literal", "$const":
				return v, nil
			case "$let", "$map", "$filter", "$reduce":
				if spec, ok := must.NotFail(v.Get(operator)).(*types.Document); ok {
					return bindScopedVariable(operator, spec, name, elem)
				}
			}
		}
		res := new(types.Document)

		iter := v.Iterator()
		defer iter.Close()

		for {
			k, val, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			bound, err := bindVars(val, name, elem)
			if err != nil {
				return nil, err
			}

			res.Set(k, bound)
		}

		return res, nil
	case *types.Array:
		res := types.MakeArray(v.Len())

		iter := v.Iterator()
		defer iter.Close()

		for {
			_, val, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			bound, err := bindVars(val, name, elem)
			if err != nil {
				return nil, err
			}

			res.Append(bound)
		}

		return res, nil
	case string:
		variable := "$$" + name

		if v == variable {
			return boundVariableValue(elem), nil
		}

		if path, ok := strings.CutPrefix(v, variable+"."); ok {
			return boundVariableValue(resolveBoundPath(elem, path)), nil
		}
		if name == "CURRENT" && strings.HasPrefix(v, "$") && !strings.HasPrefix(v, "$$") {
			return boundVariableValue(resolveBoundPath(elem, v[1:])), nil
		}

		return v, nil
	default:
		return v, nil
	}
}

// resolveBoundPath traverses the bound value using aggregation field-path
// rules. An array is given a synthetic parent field so array traversal uses
// the same implementation as a path from the root document.
func resolveBoundPath(value any, path string) any {
	var doc *types.Document
	switch value := value.(type) {
	case *types.Document:
		doc = value
	case *types.Array:
		doc = must.NotFail(types.NewDocument("value", value))
		path = "value." + path
	default:
		return nil
	}
	expression, err := aggregations.NewExpression("$"+path, nil)
	if err != nil {
		return nil
	}
	result, err := expression.Evaluate(doc)
	if err != nil {
		return nil
	}
	return result
}

// bindScopedVariable substitutes an inherited binding without taking over
// the body of an operator that declares the same name.
func bindScopedVariable(operator string, spec *types.Document, name string, elem any) (*types.Document, error) {
	body := "in"
	var shadows bool
	switch operator {
	case "$let":
		bindings, _ := spec.Get("vars")
		if bindings, ok := bindings.(*types.Document); ok {
			shadows = bindings.Has(name)
		}
	case "$map", "$filter", "$reduce":
		if operator == "$filter" {
			body = "cond"
		}
		bindings, err := parseArrayBindings(operator, spec)
		if err != nil {
			return nil, err
		}
		shadows = name == bindings.element || name == bindings.index || name == bindings.accumulator

	}

	result := types.MakeDocument(spec.Len())
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		if !(key == body && shadows) && !isArrayBindingOption(key) {
			var err error
			if bindings, ok := value.(*types.Document); operator == "$let" && key == "vars" && ok {
				// Binding names are keys, even when they resemble operator names.
				rewritten := types.MakeDocument(bindings.Len())
				iter := bindings.Iterator()
				defer iter.Close()
				for {
					variable, expr, err := iter.Next()
					if errors.Is(err, iterator.ErrIteratorDone) {
						break
					}
					if err != nil {
						return nil, err
					}
					bound, err := bindVars(expr, name, elem)
					if err != nil {
						return nil, err
					}
					rewritten.Set(variable, bound)
				}
				value = rewritten
			} else {
				value, err = bindVars(value, name, elem)
				if err != nil {
					return nil, err
				}
			}
		}
		result.Set(key, value)
	}
	return types.NewDocument(operator, result)
}

func boundVariableValue(value any) any {
	switch value := value.(type) {
	case nil:
		return "$$REMOVE"
	case *types.Document, *types.Array:
		return constantLiteral(value)
	case string:
		if strings.HasPrefix(value, "$") {
			return constantLiteral(value)
		}
	}
	return value
}

// check interfaces
var (
	_ Operator = (*mapOp)(nil)
)
