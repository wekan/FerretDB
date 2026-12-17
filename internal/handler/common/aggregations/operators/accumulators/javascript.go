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
	"fmt"
	"sync"
	"time"

	"github.com/dop251/goja"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type lazyProgram func() (*goja.Program, error)

type javaScriptAccumulator struct {
	init, accumulateProgram, finalize lazyProgram
	initArgs, accumulateArgs          any
}

func newJavaScriptAccumulator(args ...any) (Accumulator, error) {
	return parseJavaScriptAccumulator(context.Background(), args...)
}

func parseJavaScriptAccumulator(ctx context.Context, args ...any) (Accumulator, error) {
	if len(args) != 1 {
		return nil, handlererrors.NewCommandErrorMsg(4544703, "$accumulator expects an object as an argument")
	}
	spec, ok := args[0].(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(4544703, "$accumulator expects an object as an argument")
	}
	acc := &javaScriptAccumulator{initArgs: types.MakeArray(0)}
	programs := map[string]string{}
	for _, name := range spec.Keys() {
		value := must.NotFail(spec.Get(name))
		switch name {
		case "init", "accumulate", "merge", "finalize":
			expression, constant, err := operators.FoldConstantExpressionContext(ctx, value)
			if err != nil {
				return nil, err
			}
			if !constant {
				return nil, handlererrors.NewCommandErrorMsg(4544701, "$accumulator "+name+" must be a constant expression")
			}
			source, err := operators.EvaluateConstantContext(ctx, expression, nil)
			if err != nil {
				return nil, err
			}
			switch text := source.(type) {
			case string:
				programs[name] = text
			case types.JavaScript:
				programs[name] = string(text)
			default:
				return nil, handlererrors.NewCommandErrorMsg(4544702, "$accumulator "+name+" must be a String or Code")
			}
		case "initArgs":
			acc.initArgs = value
		case "accumulateArgs":
			acc.accumulateArgs = value
		case "lang":
			language, ok := value.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(4544704, "$accumulator lang must be a string")
			}
			if language != "js" {
				return nil, handlererrors.NewCommandErrorMsg(4544705, "$accumulator only supports lang: 'js'")
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(4544706, "$accumulator got an unexpected field: "+name)
		}
	}
	for i, name := range []string{"init", "accumulate", "merge"} {
		if programs[name] == "" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(4544707+i), "$accumulator missing required argument '"+name+"'")
		}
	}
	if acc.accumulateArgs == nil {
		return nil, handlererrors.NewCommandErrorMsg(4544710, "$accumulator missing required argument 'accumulateArgs'")
	}
	// A local group never merges partial states. Validate the merge field
	// above, but compile only callbacks actually used, once across groups.
	compile := func(name string) lazyProgram {
		return sync.OnceValues(func() (*goja.Program, error) {
			return goja.Compile("$accumulator "+name, "("+programs[name]+"\n)", false)
		})
	}
	acc.init = compile("init")
	acc.accumulateProgram = compile("accumulate")
	if _, ok := programs["finalize"]; ok {
		acc.finalize = compile("finalize")
	}
	return acc, nil
}

// validateConstantInitializer applies the $bucketAuto restriction before any
// input is read. Other grouping stages can initialize from the group key.
func (a *javaScriptAccumulator) validateConstantInitializer(ctx context.Context) error {
	expression, constant, err := operators.FoldConstantExpressionContext(ctx, a.initArgs)
	if err != nil {
		return err
	}
	if !constant {
		return handlererrors.NewCommandErrorMsg(4544714, "Can't refer to the group key in $bucketAuto")
	}
	a.initArgs = expression
	return nil
}

func (a *javaScriptAccumulator) accumulateContext(ctx context.Context, iter types.DocumentsIterator, group *types.Document) (any, error) {
	defer iter.Close()
	if group == nil {
		group = types.MakeDocument(0)
	}
	vm := goja.New()
	input := operators.NewJSInput(vm)
	initArgs, err := javaScriptArgs(ctx, input, a.initArgs, group, 4544711, "initArgs")
	if err != nil {
		return nil, err
	}
	state, err := runAccumulatorJS(ctx, vm, a.init, nil, initArgs)
	if err != nil {
		return nil, err
	}
	var accumulate goja.Callable
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		args, err := javaScriptArgs(ctx, input, a.accumulateArgs, doc, 4544712, "accumulateArgs")
		if err != nil {
			return nil, err
		}
		stateValue, err := input.Value(state)
		if err != nil {
			return nil, err
		}
		args = append([]goja.Value{stateValue}, args...)
		state, err = runAccumulatorJS(ctx, vm, a.accumulateProgram, &accumulate, args)
		if err != nil {
			return nil, err
		}
	}
	if a.finalize != nil {
		stateValue, err := input.Value(state)
		if err != nil {
			return nil, err
		}
		return runAccumulatorJS(ctx, vm, a.finalize, nil, []goja.Value{stateValue})
	}
	return state, nil
}

func javaScriptArgs(ctx context.Context, input operators.JSInput, expression any, doc *types.Document, code handlererrors.ErrorCode, name string) ([]goja.Value, error) {
	value, err := operators.EvaluateExpressionContext(ctx, expression, doc)
	if err != nil {
		return nil, err
	}
	array, ok := value.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(code, "$accumulator "+name+" must evaluate to an array")
	}
	args := make([]goja.Value, array.Len())
	for i := range args {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		args[i], err = input.Value(must.NotFail(array.Get(i)))
		if err != nil {
			return nil, err
		}
	}
	return args, nil
}

func runAccumulatorJS(ctx context.Context, vm *goja.Runtime, compile lazyProgram, cached *goja.Callable, args []goja.Value) (resultValue any, resultErr error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Keep the existing per-callback bound, including getters invoked by export.
	callbackCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	defer operators.InterruptJavaScript(callbackCtx, vm)()

	defer func() {
		if failure := recover(); failure != nil {
			switch failure := failure.(type) {
			case *goja.InterruptedError:
				resultErr = accumulatorJSError(ctx, failure)
			case *goja.StackOverflowError:
				resultErr = accumulatorJSError(ctx, failure)
			default:
				panic(failure)
			}
		}
	}()
	var callable goja.Callable
	if cached != nil {
		callable = *cached
	}
	if callable == nil {
		program, err := compile()
		if err != nil {
			return nil, accumulatorJSError(ctx, err)
		}
		value, err := vm.RunProgram(program)
		if err != nil {
			return nil, accumulatorJSError(ctx, err)
		}
		var ok bool
		callable, ok = goja.AssertFunction(value)
		if !ok {
			return nil, accumulatorJSError(ctx, fmt.Errorf("body must be a function"))
		}
		if cached != nil {
			*cached = callable
		}
	}
	result, err := callable(goja.Undefined(), args...)
	if err != nil {
		return nil, accumulatorJSError(ctx, err)
	}
	var value any
	if exception := vm.Try(func() { value, err = operators.JSToTypes(ctx, result) }); exception != nil {
		return nil, accumulatorJSError(ctx, exception)
	}
	if err != nil {
		return nil, accumulatorJSError(ctx, err)
	}
	if err := callbackCtx.Err(); err != nil {
		return nil, accumulatorJSError(ctx, err)
	}
	return value, nil
}

func accumulatorJSError(ctx context.Context, err error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("JavaScript execution timed out")
	}
	return operators.JavaScriptError("$accumulator JavaScript execution failed", err)
}
