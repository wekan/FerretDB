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

// Package operators provides aggregation operators.
// Operators are used in aggregation stages to filter and model data.
// This package contains all operators apart from the accumulation operators,
// which are stored and described in accumulators package.
//
// Accumulators that can be used outside of accumulation with different behaviour (like `$sum`),
// should be stored in both operators and accumulators packages.
package operators

import (
	"context"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

type bitwise struct {
	name    string
	args    []any
	initial int64
	combine func(int64, int64) int64
}

func newBitwise(name string, initial int64, combine func(int64, int64) int64) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		return &bitwise{name: name, args: args, initial: initial, combine: combine}, nil
	}
}

func (o *bitwise) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *bitwise) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	return o.evaluate(ctx, doc, false)
}

// Constant evaluation stops at the first null operand. Runtime evaluation
// still checks the remaining operand types, as MongoDB's slot-based path does.
func (o *bitwise) evaluate(ctx context.Context, doc *types.Document, folding bool) (any, error) {
	result := o.initial
	var long, null bool
	for _, operand := range o.args {
		value, err := EvaluateExpressionContext(ctx, operand, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(value) {
			if folding {
				return types.Null, nil
			}
			null = true
			continue
		}

		switch v := value.(type) {
		case int32:
			result = o.combine(result, int64(v))
		case int64:
			result = o.combine(result, v)
			long = true
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				o.name+" only supports int and long operands.", o.name)
		}
	}
	if null {
		return types.Null, nil
	}
	if long {
		return result, nil
	}
	return int32(result), nil
}

type bitNot struct {
	arg any
}

func newBitNot(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(ErrArgsInvalidLen, "$bitNot",
			fmt.Sprintf("Expression $bitNot takes exactly 1 arguments. %d were passed in.", len(args)))
	}
	return &bitNot{arg: args[0]}, nil
}

func (o *bitNot) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *bitNot) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	value, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(value) {
		return types.Null, nil
	}

	switch v := value.(type) {
	case int32:
		return ^v, nil
	case int64:
		return ^v, nil
	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			fmt.Sprintf("$bitNot only supports int and long, not: %s.", handlerparams.AliasFromType(value)), "$bitNot")
	}
}
