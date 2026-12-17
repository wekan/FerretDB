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

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type mergeObjects struct {
	input            any
	invalidInputCode handlererrors.ErrorCode
}

func newMergeObjects(stage string, input any) *mergeObjects {
	code := handlererrors.ErrorCode(5911200)
	if stage == "$bucketAuto" {
		code = 8745900
	}
	return &mergeObjects{input: input, invalidInputCode: code}
}

func (m *mergeObjects) accumulateContext(ctx context.Context, iter types.DocumentsIterator, _ *types.Document) (any, error) {
	defer iter.Close()
	result := types.MakeDocument(0)
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return result, nil
		}
		if err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpressionContext(ctx, m.input, doc)
		if err != nil {
			return nil, err
		}
		if err := operators.MergeObjectInto(ctx, result, value, m.invalidInputCode); err != nil {
			return nil, err
		}
	}
}
