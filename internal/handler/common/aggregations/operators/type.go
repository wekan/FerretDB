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
package operators

import (
	"context"
	"errors"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// typeOp represents `$type` operator.
type typeOp struct {
	param any
}

// newType returns `$type` operator.
func newType(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$type",
			fmt.Sprintf("Expression $type takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return &typeOp{
		param: args[0],
	}, nil
}

// Process implements Operator interface.
func (t *typeOp) Process(doc *types.Document) (any, error) {
	return t.processWithContext(context.Background(), doc)
}

func (t *typeOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	value, err := EvaluateExpressionPreservingMissingContext(ctx, t.param, doc)
	if err != nil {
		var opErr OperatorError
		if errors.As(err, &opErr) && opErr.Code() == ErrInvalidExpression {
			opErr.code = ErrInvalidNestedExpression
			return nil, opErr
		}
		return nil, err
	}
	if value == nil {
		return "missing", nil
	}
	return handlerparams.AliasFromType(value), nil
}

// check interfaces
var (
	_ Operator = (*typeOp)(nil)
)
