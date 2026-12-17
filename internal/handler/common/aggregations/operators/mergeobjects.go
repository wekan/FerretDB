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
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type mergeObjects struct {
	operands []any
}

func newMergeObjects(args ...any) (Operator, error) {
	return &mergeObjects{operands: args}, nil
}

func (m *mergeObjects) Process(doc *types.Document) (any, error) {
	return m.processWithContext(context.Background(), doc)
}

func (m *mergeObjects) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	if doc == nil {
		return types.Null, nil // Accumulator and $expr validators supply no input document.
	}

	result := types.MakeDocument(0)
	for _, operand := range m.operands {
		value, err := EvaluateExpressionContext(ctx, operand, doc)
		if err != nil {
			return nil, err
		}
		// With one expression operand, MongoDB also accepts an array of objects.
		if array, ok := value.(*types.Array); ok && len(m.operands) == 1 {
			for i := 0; i < array.Len(); i++ {
				if err := MergeObjectInto(ctx, result, must.NotFail(array.Get(i)), 40400); err != nil {
					return nil, err
				}
			}
			continue
		}
		if err := MergeObjectInto(ctx, result, value, 40400); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// MergeObjectInto merges the fields of an operand in order, ignoring nullish values.
func MergeObjectInto(ctx context.Context, result *types.Document, value any, invalidInputCode handlererrors.ErrorCode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch value := value.(type) {
	case nil, types.NullType, types.UndefinedType:
		return nil
	case *types.Document:
		for _, key := range value.Keys() {
			if err := ctx.Err(); err != nil {
				return err
			}
			result.Set(key, must.NotFail(value.Get(key)))
		}
		return nil
	default:
		return handlererrors.NewCommandErrorMsgWithArgument(invalidInputCode,
			fmt.Sprintf("$mergeObjects requires object inputs, but input %s is of type %s",
				types.FormatAnyValue(value), handlerparams.AliasFromType(value)), "$mergeObjects")
	}
}
