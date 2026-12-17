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

package handler

import (
	"context"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// writeCommandBindings evaluates let before installing system variables.
// Each operation in a batched write shares the resulting timestamp.
func (h *Handler) writeCommandBindings(ctx context.Context, command, bindings *types.Document) (*types.Document, error) {
	vars, err := operators.ConstantBindingsContext(ctx, bindings)
	if err != nil {
		return nil, err
	}
	if referencesSystemVariables(command) {
		h.bindSystemVariables(ctx, vars)
	}
	return vars, nil
}

// bindUpdateVariables resolves per-operation declarations and binds only the
// expression slots in the query. Literal selector values remain unchanged.
func bindUpdateVariables(ctx context.Context, command string, spec *types.Array, inherited, local, filter *types.Document) (*types.Document, *types.Document, error) {
	vars := inherited
	if local != nil {
		if spec == nil {
			return nil, nil, common.NewUpdateError(handlererrors.ErrInvalidOptions,
				"Constant values may only be specified for pipeline updates", command)
		}
		var err error
		vars, err = operators.UpdateConstants(local, inherited)
		if err != nil {
			return nil, nil, err
		}
	}
	if vars.Len() == 0 {
		return vars, filter, nil
	}
	bound, err := stages.BindQueryExpressionsContext(ctx, filter, vars)
	return vars, bound, err
}

func compileUpdatePipeline(ctx context.Context, command string, spec *types.Array, vars *types.Document) ([]aggregations.Stage, error) {
	if spec == nil {
		return nil, nil
	}
	pipeline := make([]aggregations.Stage, 0, spec.Len())
	for i := 0; i < spec.Len(); i++ {
		doc, ok := must.NotFail(spec.Get(i)).(*types.Document)
		if !ok {
			return nil, common.NewUpdateError(handlererrors.ErrTypeMismatch,
				"Each element of the pipeline array must be an object", command)
		}
		if vars.Len() != 0 && doc.Len() == 1 {
			var err error
			doc, err = stages.BindStageExpressions(ctx, doc, vars)
			if err != nil {
				return nil, err
			}
		}
		stage, err := stages.NewStageContext(ctx, doc)
		if err != nil {
			return nil, err
		}
		switch name := doc.Command(); name {
		case "$addFields", "$set", "$project", "$unset", "$replaceRoot", "$replaceWith":
			pipeline = append(pipeline, stage)
		default:
			return nil, common.NewUpdateError(handlererrors.ErrInvalidOptions,
				fmt.Sprintf("%s is not allowed to be used within an update", name), command)
		}
	}
	return pipeline, nil
}
