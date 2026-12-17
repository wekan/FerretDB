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
	"fmt"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
)

type toHashedIndexKey struct {
	arg any
}

func newToHashedIndexKey(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(ErrArgsInvalidLen, "$toHashedIndexKey",
			fmt.Sprintf("Expression $toHashedIndexKey takes exactly 1 arguments. %d were passed in.", len(args)))
	}
	return &toHashedIndexKey{arg: args[0]}, nil
}

func (o *toHashedIndexKey) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *toHashedIndexKey) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	value, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}
	return bson.HashedIndexKey(value)
}
