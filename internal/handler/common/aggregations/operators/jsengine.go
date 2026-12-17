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
	"strconv"
	"time"

	"github.com/dop251/goja"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// JSInput converts BSON arguments into native values in one runtime.
// Capture Date before accumulator callbacks can reassign the global.
type JSInput struct {
	vm         *goja.Runtime
	date       goja.Constructor
	prototypes map[string]*goja.Object
}

// NewJSInput binds argument conversion to a fresh runtime.
func NewJSInput(vm *goja.Runtime) JSInput {
	date, _ := goja.AssertConstructor(vm.Get("Date"))
	in := JSInput{vm: vm, date: date}
	in.installBSON()
	return in
}

// Value preserves field order and treats __proto__ as ordinary BSON data.
func (in JSInput) Value(v any) (goja.Value, error) {
	switch v := v.(type) {
	case *types.Document:
		obj := in.vm.NewObject()
		it := v.Iterator()
		defer it.Close()
		for {
			k, val, err := it.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				return obj, nil
			}
			if err != nil {
				return nil, err
			}
			child, err := in.Value(val)
			if err != nil {
				return nil, err
			}
			if err = obj.DefineDataProperty(k, child, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_TRUE); err != nil {
				return nil, err
			}
		}
	case *types.Array:
		values := make([]any, v.Len())
		for i := range values {
			val, err := v.Get(i)
			if err != nil {
				return nil, err
			}
			values[i], err = in.Value(val)
			if err != nil {
				return nil, err
			}
		}
		return in.vm.NewArray(values...), nil
	case time.Time:
		return in.date(nil, in.vm.ToValue(v.UnixMilli()))
	case types.NullType:
		return goja.Null(), nil
	case types.UndefinedType:
		return goja.Undefined(), nil
	case types.ObjectID:
		return in.wrap("ObjectId", v), nil
	case types.Binary:
		return in.wrap("BinData", v), nil
	case types.Timestamp:
		return in.wrap("Timestamp", v), nil
	case int64:
		return in.wrap("NumberLong", v), nil
	case types.Decimal128:
		return in.wrap("NumberDecimal", v), nil
	default:
		return in.vm.ToValue(v), nil
	}
}

// JSToTypes preserves native dates, enumerable field order and nested
// undefined values. Top-level undefined is returned as BSON null.
func JSToTypes(ctx context.Context, v goja.Value) (any, error) {
	return jsResult(ctx, v, 0)
}

func jsResult(ctx context.Context, v goja.Value, depth int) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if depth > 100 {
		return nil, lazyerrors.Errorf("JavaScript value exceeds BSON nesting depth")
	}
	if v == nil || goja.IsUndefined(v) {
		if depth > 0 {
			return types.UndefinedType{}, nil
		}
		return types.Null, nil
	}
	if goja.IsNull(v) {
		return types.Null, nil
	}
	if obj, ok := v.(*goja.Object); ok {
		if wrapped := bsonWrapper(obj); wrapped != nil {
			return wrapped.value, nil
		}
		switch obj.ClassName() {
		case "Date":
			if t, valid := obj.Export().(time.Time); valid {
				return t.UTC(), nil
			}
			return time.UnixMilli(0).UTC(), nil
		case "Array":
			n := obj.Get("length").ToInteger()
			if n < 0 || n > 16*1024*1024 {
				return nil, lazyerrors.Errorf("JavaScript array exceeds BSON size limit")
			}
			arr := types.MakeArray(min(int(n), 1024))
			for i := 0; i < int(n); i++ {
				child, err := jsResult(ctx, obj.Get(strconv.Itoa(i)), depth+1)
				if err != nil {
					return nil, err
				}
				arr.Append(child)
			}
			return arr, nil
		case "Object":
			keys := obj.Keys()
			doc := types.MakeDocument(len(keys))
			for _, k := range keys {
				child, err := jsResult(ctx, obj.Get(k), depth+1)
				if err != nil {
					return nil, err
				}
				doc.Set(k, child)
			}
			return doc, nil
		}
	}
	switch value := v.Export().(type) {
	case bool, string, float64:
		return value, nil
	case int64:
		return float64(value), nil
	case int32:
		return float64(value), nil
	case int:
		return float64(value), nil
	default:
		return nil, lazyerrors.Errorf("cannot convert JavaScript value of type %T to BSON", value)
	}
}

// InterruptJavaScript wakes the runtime on operation cancellation. The returned
// cleanup waits for any running interrupt callback before clearing the flag.
func InterruptJavaScript(ctx context.Context, vm *goja.Runtime) func() {
	if ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		vm.Interrupt(ctx.Err())
		close(done)
	})
	return func() {
		if !stop() {
			<-done
			vm.ClearInterrupt()
		}
	}
}

// EvalWhere evaluates a `$where` JavaScript predicate against doc.
//
// code is either a JavaScript expression (evaluated with `this` bound to the
// document, e.g. `this.a > 1`) or a JavaScript function source string that is
// called with `this` bound to the document. The result is reported using
// JavaScript truthiness.
func EvalWhere(ctx context.Context, code string, doc *types.Document) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	vm := goja.New()
	defer InterruptJavaScript(ctx, vm)()

	this, err := NewJSInput(vm).Value(doc)
	if err != nil {
		return false, err
	}

	// A function source string wrapped in parentheses evaluates to a callable
	// function; call it with `this` bound to the document.
	if val, err := vm.RunString("(" + code + ")"); err == nil {
		if callable, ok := goja.AssertFunction(val); ok {
			res, cerr := callable(this)
			if cerr != nil {
				return false, fmt.Errorf("$where execution failure: %w", cerr)
			}

			return res.ToBoolean(), nil
		}
	}

	if err := ctx.Err(); err != nil {
		return false, err
	}

	// Otherwise treat the code as an expression and evaluate it inside a
	// function body so that `this` (and field access like `this.a`) is bound to
	// the document.
	fn, err := vm.RunString("(function(){ return (" + code + "); })")
	if err != nil {
		return false, fmt.Errorf("$where compile failure: %w", err)
	}

	callable, ok := goja.AssertFunction(fn)
	if !ok {
		return false, fmt.Errorf("$where compile failure: not a function")
	}

	res, err := callable(this)
	if err != nil {
		return false, fmt.Errorf("$where execution failure: %w", err)
	}

	return res.ToBoolean(), nil
}
