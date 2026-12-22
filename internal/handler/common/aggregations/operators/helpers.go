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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

type profileExpressionKey struct{}

// EvaluateProfileExpression evaluates a redacted record without inheriting
// system variables from the operation being profiled.
func EvaluateProfileExpression(ctx context.Context, value any, doc *types.Document) (any, error) {
	return evaluateExpressionValue(context.WithValue(ctx, profileExpressionKey{}, true), value, doc, true)
}

// EvaluateExpression resolves an aggregation value against the input document.
func EvaluateExpression(value any, doc *types.Document) (any, error) {
	return evaluateExpression(value, doc)
}

// EvaluateExpressionContext resolves an aggregation value with cancellation.
func EvaluateExpressionContext(ctx context.Context, value any, doc *types.Document) (any, error) {
	return evaluateExpressionValue(ctx, value, doc, false)
}

// ProcessContext evaluates an operator with cancellation and normal BSON null semantics.
func ProcessContext(ctx context.Context, op Operator, doc *types.Document) (any, error) {
	return processOperatorContext(ctx, op, doc, false)
}

// EvaluateExpressionPreservingMissing returns nil for a missing result.
// Use it where a missing result must be omitted or observed as a distinct type.
func EvaluateExpressionPreservingMissing(value any, doc *types.Document) (any, error) {
	return EvaluateExpressionPreservingMissingContext(context.Background(), value, doc)
}

// EvaluateExpressionPreservingMissingContext evaluates a value with cancellation
// and keeps a missing result distinct from BSON null.
func EvaluateExpressionPreservingMissingContext(ctx context.Context, value any, doc *types.Document) (any, error) {
	return evaluateExpressionValue(ctx, value, doc, true)
}

// contextualOperator evaluates with cancellation and preserves missing results.
type contextualOperator interface {
	processWithContext(context.Context, *types.Document) (any, error)
}

// ProcessPreservingMissing evaluates an operator in a context that can omit
// its result.
func ProcessPreservingMissing(op Operator, doc *types.Document) (any, error) {
	return ProcessPreservingMissingContext(context.Background(), op, doc)
}

// ProcessPreservingMissingContext is ProcessPreservingMissing with cancellation.
func ProcessPreservingMissingContext(ctx context.Context, op Operator, doc *types.Document) (any, error) {
	return processOperatorContext(ctx, op, doc, true)
}

func processOperatorContext(ctx context.Context, op Operator, doc *types.Document, preserveMissing bool) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if contextual, ok := op.(contextualOperator); ok {
		value, err := contextual.processWithContext(ctx, doc)
		if !preserveMissing {
			return missingAsNull(value, err)
		}
		return value, err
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
	return evaluateExpressionValue(context.Background(), value, doc, false)
}

func evaluateExpressionValue(ctx context.Context, arg any, doc *types.Document, preserveMissing bool) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch arg := arg.(type) {
	case *types.Document:
		if IsOperator(arg) {
			op, err := newOperatorContext(ctx, arg)
			if err != nil {
				return nil, err
			}

			return processOperatorContext(ctx, op, doc, preserveMissing)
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

			processed, err := evaluateExpressionValue(ctx, v, doc, true)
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

			processed, err := evaluateExpressionValue(ctx, v, doc, false)
			if err != nil {
				return nil, err
			}

			res.Append(processed)
		}

		return res, nil
	case string:
		if strings.HasPrefix(arg, "$$") && ctx.Value(profileExpressionKey{}) == true {
			// Resolve only when the branch is taken. Missing values participate
			// in $ifNull, whereas an unavailable binding aborts the match.
			name, _, _ := strings.Cut(arg, ".")
			switch name {
			case "$$SEARCH_META", "$$REMOVE":
				arg = "$$REMOVE"
			case "$$NOW", "$$CLUSTER_TIME", "$$USER_ROLES", "$$JS_SCOPE":
				return nil, handlererrors.NewCommandErrorMsg(51144, "Builtin variable '"+name+"' is not available")
			}
		}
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
			if errors.As(err, &exprErr) && exprErr.Code() == aggregations.ErrUndefinedVariable {
				return nil, handlererrors.NewCommandErrorMsg(6347902, "Can't access $$SEARCH_META without a preceding $search stage")
			}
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

// IsTruthy reports whether value is truthy using MongoDB boolean semantics.
//
// Falsy values are false, null (and missing, which is resolved to null) and a
// numeric zero of any type; every other value is truthy.
func IsTruthy(v any) bool {
	switch v := v.(type) {
	case bool:
		return v
	case nil, types.NullType, types.UndefinedType:
		return false
	case float64:
		return v != 0
	case int32:
		return v != 0
	case int64:
		return v != 0
	case types.Decimal128:
		coefficient, _, err := v.BigInt()
		return err != nil || coefficient.Sign() != 0
	default:
		return true
	}
}
