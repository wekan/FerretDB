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

// Package stages provides aggregation stages.
package stages

import (
	"context"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type redact struct {
	expression any
}

func bindRedactVariables(ctx context.Context, expression any) (any, error) {
	return replaceExpressionReferences(ctx, expression, map[string]any{
		"$$KEEP": "keep", "$$PRUNE": "prune", "$$DESCEND": "descend",
	}, true)
}

func newRedact(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	expression, err := bindRedactVariables(ctx, must.NotFail(stage.Get("$redact")))
	if err != nil {
		return nil, err
	}
	return &redact{expression: expression}, nil
}

// Process implements Stage.
func (r *redact) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	output := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key := struct{}{}
		for {
			if err := ctx.Err(); err != nil {
				return key, nil, err
			}
			_, doc, err := iter.Next()
			if err != nil {
				return key, nil, err
			}

			result, err := r.redactValue(ctx, doc, doc)
			if err != nil {
				return key, nil, err
			}
			if result != nil {
				return key, result.(*types.Document), nil
			}
		}
	})
	closer.Add(output)
	return output, nil
}

func (r *redact) redactValue(ctx context.Context, value any, root *types.Document) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch value := value.(type) {
	case *types.Document:
		decision, err := operators.EvaluateWithCurrent(ctx, r.expression, root, value)
		if err != nil {
			return nil, err
		}

		switch decision {
		case "keep":
			return value, nil
		case "prune":
			return nil, nil
		case "descend":
			out := types.MakeDocument(value.Len())
			for _, key := range value.Keys() {
				field, err := r.redactValue(ctx, must.NotFail(value.Get(key)), root)
				if err != nil {
					return nil, err
				}
				if field != nil {
					out.Set(key, field)
				}
			}
			out.CopyScoreMetadata(value)
			return out, nil
		default:
			formatted := "missing"
			if decision != nil {
				formatted = types.FormatAnyValue(decision)
			}
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(17053), fmt.Sprintf(
				"$redact's expression should not return anything aside from the variables $$KEEP, $$DESCEND, and $$PRUNE, but returned %s", formatted,
			))
		}

	case *types.Array:
		out := types.MakeArray(value.Len())
		for i := 0; i < value.Len(); i++ {
			elem, err := r.redactValue(ctx, must.NotFail(value.Get(i)), root)
			if err != nil {
				return nil, err
			}
			if elem != nil {
				out.Append(elem)
			}
		}
		return out, nil

	default:
		return value, nil
	}
}
