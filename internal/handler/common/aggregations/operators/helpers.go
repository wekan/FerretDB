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
	"errors"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// EvaluateExpression resolves an aggregation value against the input document.
func EvaluateExpression(value any, doc *types.Document) (any, error) {
	return evaluateExpression(value, doc)
}

// EvaluateExpressionPreservingMissing returns nil for a missing result.
// Use it where a missing result must be omitted or observed as a distinct type.
func EvaluateExpressionPreservingMissing(value any, doc *types.Document) (any, error) {
	return evaluateExpressionValue(value, doc, true)
}

// missingResultOperator preserves the absence of a value for consumers such
// as projections and $type. Its normal Process method still returns BSON null.
type missingResultOperator interface {
	processPreservingMissing(*types.Document) (any, error)
}

// ProcessPreservingMissing evaluates an operator in a context that can omit
// its result.
func ProcessPreservingMissing(op Operator, doc *types.Document) (any, error) {
	if missing, ok := op.(missingResultOperator); ok {
		return missing.processPreservingMissing(doc)
	}
	return op.Process(doc)
}

// missingAsNull keeps the Operator.Process contract for BSON-value consumers.
func missingAsNull(value any, err error) (any, error) {
	if err == nil && value == nil {
		return types.Null, nil
	}
	return value, err
}

// evaluateExpression uses BSON null for missing operator operands.
func evaluateExpression(value any, doc *types.Document) (any, error) {
	return evaluateExpressionValue(value, doc, false)
}

func evaluateExpressionValue(arg any, doc *types.Document, preserveMissing bool) (any, error) {
	switch arg := arg.(type) {
	case *types.Document:
		if IsOperator(arg) {
			op, err := NewOperator(arg)
			if err != nil {
				return nil, err
			}

			if preserveMissing {
				return ProcessPreservingMissing(op, doc)
			}
			return op.Process(doc)
		}

		res := new(types.Document)

		iter := arg.Iterator()
		defer iter.Close()

		for {
			k, v, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			processed, err := EvaluateExpressionPreservingMissing(v, doc)
			if err != nil {
				return nil, err
			}

			if processed != nil {
				res.Set(k, processed)
			}
		}

		return res, nil
	case *types.Array:
		res := types.MakeArray(arg.Len())

		iter := arg.Iterator()
		defer iter.Close()

		for {
			_, v, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			processed, err := evaluateExpression(v, doc)
			if err != nil {
				return nil, err
			}

			res.Append(processed)
		}

		return res, nil
	case string:
		if arg == "$$REMOVE" {
			if preserveMissing {
				return nil, nil
			}
			return types.Null, nil
		}
		expression, err := aggregations.NewExpression(arg, nil)

		var exprErr *aggregations.ExpressionError
		if errors.As(err, &exprErr) && exprErr.Code() == aggregations.ErrNotExpression {
			// plain string, not a field path expression
			return arg, nil
		}
		if exprErr != nil && exprErr.Code() == aggregations.ErrUndefinedVariable {
			name, _, _ := strings.Cut(exprErr.Name(), ".")
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGroupUndefinedVariable, "Use of undefined variable: "+name)
		}

		if err != nil {
			return nil, err
		}

		v, err := expression.Evaluate(doc)
		if err != nil {
			if preserveMissing {
				return nil, nil
			}
			return types.Null, nil
		}

		return v, nil
	default:
		return arg, nil
	}
}

// isTruthy reports whether value is truthy using MongoDB boolean semantics.
//
// Falsy values are false, null (and missing, which is resolved to null) and a
// numeric zero of any type; every other value is truthy.
func isTruthy(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case types.NullType:
		return false
	case float64:
		return v != 0
	case int32:
		return v != 0
	case int64:
		return v != 0
	default:
		return true
	}
}
