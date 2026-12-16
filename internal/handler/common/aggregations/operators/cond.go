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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// cond represents `$cond` operator.
type cond struct {
	ifExpr   any
	thenExpr any
	elseExpr any
}

// newCond returns `$cond` operator.
//
// It supports both the array form `{$cond: [<if>, <then>, <else>]}` and the
// object form `{$cond: {if: <e>, then: <e>, else: <e>}}`. It evaluates `if` and
// returns `then` when it is truthy, otherwise `else`.
func newCond(args ...any) (Operator, error) {
	if len(args) == 1 {
		return parseCond(args[0], nil)
	}
	return parseCond(must.NotFail(types.NewArray(args...)), nil)
}

func parseCond(expr any, validate func(any) error) (Operator, error) {
	if spec, ok := expr.(*types.Document); ok {
		var c cond
		for _, key := range spec.Keys() {
			value := must.NotFail(spec.Get(key))
			switch key {
			case "if":
				c.ifExpr = value
			case "then":
				c.thenExpr = value
			case "else":
				c.elseExpr = value
			default:
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(17083), "Unrecognized parameter to $cond: "+key)
			}
			if validate != nil {
				if err := validate(value); err != nil {
					return nil, err
				}
			}
		}
		if c.ifExpr == nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(17080), "Missing 'if' parameter to $cond")
		}
		if c.thenExpr == nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(17081), "Missing 'then' parameter to $cond")
		}
		if c.elseExpr == nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(17082), "Missing 'else' parameter to $cond")
		}
		return &c, nil
	}

	if validate != nil {
		if err := validate(expr); err != nil {
			return nil, err
		}
	}
	n := 1
	if a, ok := expr.(*types.Array); ok {
		n = a.Len()
		if n == 3 {
			return &cond{ifExpr: must.NotFail(a.Get(0)), thenExpr: must.NotFail(a.Get(1)), elseExpr: must.NotFail(a.Get(2))}, nil
		}
	}
	return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrOperatorWrongLenOfArgs,
		fmt.Sprintf("Expression $cond takes exactly 3 arguments. %d were passed in.", n))
}

// Process implements Operator interface.
func (o *cond) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *cond) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	condition, err := evaluateExpressionValue(ctx, o.ifExpr, doc, false)
	if err != nil {
		return nil, err
	}

	if IsTruthy(condition) {
		return EvaluateExpressionPreservingMissingContext(ctx, o.thenExpr, doc)
	}

	return EvaluateExpressionPreservingMissingContext(ctx, o.elseExpr, doc)
}

// check interfaces
var (
	_ Operator = (*cond)(nil)
)
