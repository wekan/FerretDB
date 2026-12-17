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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// function represents `$function` operator.
type function struct {
	body string
	args any
}

func newFunction(args ...any) (Operator, error) {
	return parseFunction(func(any) error { return nil }, args...)
}

// parseFunction validates syntax without compiling JavaScript or evaluating
// the argument expression. Both operations require an input document.
func parseFunction(validate func(any) error, args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, handlererrors.NewCommandErrorMsg(31260, "$function requires an object as an argument")
	}
	spec, ok := args[0].(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(31260, "$function requires an object as an argument, found: "+handlerparams.AliasFromType(args[0]))
	}
	raw, err := spec.Get("body")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(31261, "The body function must be specified.")
	}
	if err := validate(raw); err != nil {
		return nil, err
	}
	dynamic := handlererrors.NewCommandErrorMsg(31432, "The body function must be a constant expression")
	switch v := raw.(type) {
	case *types.Document:
		if v.Len() == 1 && (v.Has("$literal") || v.Has("$const")) {
			raw, _ = v.Get(v.Command())
		} else if v.Len() > 0 {
			return nil, dynamic
		}
	case *types.Array:
		return nil, dynamic
	case string:
		if strings.HasPrefix(v, "$") {
			return nil, dynamic
		}
	}
	var body string
	switch v := raw.(type) {
	case string:
		body = v
	case types.JavaScript:
		body = string(v)
	default:
		return nil, handlererrors.NewCommandErrorMsg(31262, "The body function must evaluate to type string or code")
	}
	expr, err := spec.Get("args")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(31263, "The args field must be specified.")
	}
	if err := validate(expr); err != nil {
		return nil, err
	}
	lang, err := spec.Get("lang")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(31418, "The lang field must be specified.")
	}
	if lang != "js" {
		return nil, handlererrors.NewCommandErrorMsg(31419, "Currently the only supported language specifier is 'js'.")
	}
	return &function{body: body, args: expr}, nil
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

	evaluated, err := evaluateExpressionValue(ctx, o.args, doc, false)
	if err != nil {
		return nil, err
	}
	array, ok := evaluated.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(31266, "The args field must be of type array")
	}
	jsArgs := make([]goja.Value, array.Len())
	for i := range jsArgs {
		v, err := array.Get(i)
		if err != nil {
			return nil, err
		}
		jsArgs[i], err = input.Value(v)
		if err != nil {
			return nil, err
		}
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
	return JavaScriptError("$function body failed to execute", err)
}

// JavaScriptError preserves cancellation and BSON constructor error codes across callbacks.
func JavaScriptError(message string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var bsonErr *jsBSONError
	if errors.As(err, &bsonErr) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(bsonErr.code), bsonErr.message)
	}
	return handlererrors.NewCommandErrorMsg(139, fmt.Sprintf("%s: %s", message, err))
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
