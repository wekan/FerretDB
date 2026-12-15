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
	"errors"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type mergeObjects struct {
	input any
}

func newMergeObjects(args ...any) (Accumulator, error) {
	return &mergeObjects{input: args[0]}, nil
}

func (m *mergeObjects) Accumulate(iter types.DocumentsIterator) (any, error) {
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
		value, err := operators.EvaluateExpression(m.input, doc)
		if err != nil {
			return nil, err
		}
		if err := operators.MergeObjectInto(result, value, 5911200); err != nil {
			return nil, err
		}
	}
}
