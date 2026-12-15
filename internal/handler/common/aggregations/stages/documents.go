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

package stages

import (
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// CollectionlessSource validates the relationship between a pipeline and its namespace.
func CollectionlessSource(pipeline []any, collectionless bool) (any, error) {
	var source any
	for i, value := range pipeline {
		stage, ok := value.(*types.Document)
		if !ok || !stage.Has("$documents") {
			continue
		}
		if stage.Len() != 1 || i != 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrStageInvalid,
				"$documents must appear as the first stage in the pipeline", "$documents (stage)")
		}
		source = must.NotFail(stage.Get("$documents"))
	}
	if (source != nil) != collectionless {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace,
			"A pipeline beginning with $documents requires a collectionless namespace", "$documents (stage)")
	}
	return source, nil
}

// EvaluateDocuments evaluates a source expression without a current document.
func EvaluateDocuments(expr any, vars *types.Document) ([]*types.Document, error) {
	value, err := operators.EvaluateConstant(expr, vars)
	if err != nil {
		return nil, err
	}
	array, ok := value.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			"$documents requires an expression that evaluates to an array of objects", "$documents (stage)")
	}
	docs := make([]*types.Document, array.Len())
	for i := range docs {
		doc, ok := must.NotFail(array.Get(i)).(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				"$documents array elements must be objects", "$documents (stage)")
		}
		docs[i] = doc
	}
	return docs, nil
}
