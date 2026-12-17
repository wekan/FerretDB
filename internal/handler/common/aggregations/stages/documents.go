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
	"context"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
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
		if stage.Len() != 1 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrStageInvalid,
				"A pipeline stage specification object must contain exactly one field.")
		}
		if i != 0 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40602),
				"$documents is only valid as the first stage in a pipeline")
		}
		source = must.NotFail(stage.Get("$documents"))
	}
	if source != nil && !collectionless {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace,
			"'$documents' can only be run with {aggregate: 1}")
	}
	if source == nil && collectionless {
		message := "{aggregate: 1} is not valid for this pipeline."
		if len(pipeline) == 0 {
			message = "{aggregate: 1} is not valid for an empty pipeline."
		}
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, message)
	}
	return source, nil
}

// EvaluateDocuments evaluates a source expression without a current document.
func EvaluateDocuments(ctx context.Context, expr any, vars *types.Document) ([]*types.Document, error) {
	value, err := operators.EvaluateWithoutInputContext(ctx, expr, vars)
	if err != nil {
		return nil, err
	}
	array, ok := value.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(5858203),
			"PlanExecutor error during aggregation :: caused by :: an array is expected")
	}
	docs := make([]*types.Document, array.Len())
	for i := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		element := must.NotFail(array.Get(i))
		doc, ok := element.(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40228), fmt.Sprintf(
				"PlanExecutor error during aggregation :: caused by :: elements within the array passed to $documents must evaluate to an object, "+
					"but resulting value was: %s. Type of resulting value: '%s'. Input document: {_tempDocumentsField: %s}",
				types.FormatAnyValue(element), handlerparams.AliasFromType(element), types.FormatAnyValue(element)))

		}
		docs[i] = doc
	}
	return docs, nil
}
