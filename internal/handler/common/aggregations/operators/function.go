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

	"github.com/dop251/goja"
	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// function represents `$function` operator.
type function struct {
	body string
	args []any
}

// newFunction returns `$function` operator.
//
// The specification document has the shape
// `{body: <js function source>, args: [<expr>...], lang: "js"}`.
// `body` is required, `args` is optional (defaults to empty) and `lang`, when
// present, must be "js".
func newFunction(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$function",
			fmt.Sprintf("$function takes exactly 1 argument. %d were passed in.", len(args)),
		)
	}

	spec, ok := args[0].(*types.Document)
	if !ok {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$function",
			"$function only supports an object as its argument",
		)
	}

	bodyVal, err := spec.Get("body")
	if err != nil {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$function",
			"$function requires 'body' to be specified",
		)
	}

	var body string
	switch source := bodyVal.(type) {
	case string:
		body = source
	case types.JavaScript:
		body = string(source)
	default:
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$function",
			"$function requires 'body' to be a string or code",
		)
	}

	if langVal, err := spec.Get("lang"); err == nil {
		lang, ok := langVal.(string)
		if !ok || lang != "js" {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				"$function",
				"$function only supports 'js' as its language",
			)
		}
	}

	var fnArgs []any

	if argsVal, err := spec.Get("args"); err == nil {
		arr, ok := argsVal.(*types.Array)
		if !ok {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				"$function",
				"$function requires 'args' to be an array",
			)
		}

		iter := arr.Iterator()
		defer iter.Close()

		for {
			_, v, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			fnArgs = append(fnArgs, v)
		}
	}

	return &function{body: body, args: fnArgs}, nil
}

// Process implements Operator interface.
func (o *function) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *function) processWithContext(ctx context.Context, doc *types.Document) (value any, resultErr error) {
	vm := goja.New()
	defer InterruptJavaScript(ctx, vm)()
	defer func() {
		if failure := recover(); failure != nil {
			switch failure := failure.(type) {
			case *goja.InterruptedError, *goja.StackOverflowError:
				value, resultErr = nil, functionExecutionError(failure.(error))
			default:
				panic(failure)
			}
		}
	}()

	input := NewJSInput(vm)
	jsArgs := make([]goja.Value, 0, len(o.args))

	for _, arg := range o.args {
		v, err := evaluateExpressionValue(ctx, arg, doc, false)
		if err != nil {
			return nil, err
		}

		argValue, err := input.Value(v)
		if err != nil {
			return nil, err
		}
		jsArgs = append(jsArgs, argValue)
	}

	program, err := compileFunctionBody(o.body)
	if err != nil {
		return nil, functionExecutionError(err)
	}
	val, err := vm.RunProgram(program)
	if err != nil {
		return nil, functionExecutionError(err)
	}

	callable, ok := goja.AssertFunction(val)
	if !ok {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$function",
			"$function body must be a function",
		)
	}

	res, err := callable(goja.Undefined(), jsArgs...)
	if err != nil {
		return nil, functionExecutionError(err)
	}

	var result any
	if exception := vm.Try(func() { result, err = JSToTypes(ctx, res) }); exception != nil {
		return nil, functionExecutionError(exception)
	}
	if err != nil {
		return nil, newOperatorError(ErrArgsInvalidLen, "$function",
			fmt.Sprintf("$function returned an unsupported value: %s", err))
	}

	return result, ctx.Err()
}

// Compile before invoking the body so an expression with side effects
// is never evaluated twice. Bare expressions can use arguments just like
// statements in an anonymous function.
func compileFunctionBody(body string) (*goja.Program, error) {
	source := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(body), ";"))
	if source == "" {
		return nil, errors.New("empty function body")
	}
	if tree, err := goja.Parse("", "("+source+"\n)", parser.WithDisableSourceMaps); err == nil && len(tree.Body) == 1 {
		if expr, ok := tree.Body[0].(*ast.ExpressionStatement); ok {
			switch expr.Expression.(type) {
			case *ast.FunctionLiteral, *ast.ArrowFunctionLiteral:
				return goja.CompileAST(tree, false)
			}
		}
	}
	if program, err := goja.Compile("", "(function(){return ("+source+"\n);})", false); err == nil {
		return program, nil
	}
	return goja.Compile("", "(function(){"+body+"\n})", false)
}

func functionExecutionError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return newOperatorError(ErrArgsInvalidLen, "$function",
		fmt.Sprintf("$function body failed to execute: %s", err))
}

// ContainsJavaScriptFunction reports whether evaluating an expression could
// execute a user-supplied JavaScript function. Validation dry runs must skip it.
func ContainsJavaScriptFunction(expression any) bool {
	switch expression := expression.(type) {
	case *types.Document:
		switch expression.Command() {
		case "$function":
			return true
		case "$literal", "$const":
			return false
		}
		for _, value := range expression.Values() {
			if ContainsJavaScriptFunction(value) {
				return true
			}
		}
	case *types.Array:
		for i := range expression.Len() {
			value, _ := expression.Get(i)
			if ContainsJavaScriptFunction(value) {
				return true
			}
		}
	}
	return false
}

// check interfaces
var (
	_ Operator = (*function)(nil)
)
