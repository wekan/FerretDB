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

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// $facet is registered here rather than in the Stages map literal to avoid a
// static initialization cycle: newFacet -> NewStage -> Stages -> newFacet.
// init runs after package-level variables are initialized, breaking the cycle.
func init() {
	Stages["$facet"] = newFacet
}

// facetDisallowedStages contains the aggregation stages that must not appear
// inside a $facet sub-pipeline.
var facetDisallowedStages = map[string]struct{}{
	"$facet":        {},
	"$out":          {},
	"$merge":        {},
	"$collStats":    {},
	"$geoNear":      {},
	"$changeStream": {},
	"$rankFusion":   {},
	"$scoreFusion":  {},
	"$vectorSearch": {},
}

// facetField represents a single named sub-pipeline of a $facet stage.
type facetField struct {
	name   string
	stages []aggregations.Stage
	scoped *foreignPipeline
}

// facet represents the $facet stage.
//
//	{ $facet: { <outputField1>: [ <stage>, ... ], <outputField2>: [ <stage>, ... ], ... } }
//
// It processes multiple sub-pipelines over the same set of input documents and
// produces a single output document mapping each output field to the array of
// documents produced by its sub-pipeline.
type facet struct {
	fields []facetField
	scope  *foreignPipeline
	vars   *types.Document
}

// newFacet creates a new $facet stage.
func newFacet(stage *types.Document) (aggregations.Stage, error) {
	return parseFacet(stage, func(name string, pipeline []any) (facetField, error) {
		field := facetField{name: name, stages: make([]aggregations.Stage, 0, len(pipeline))}
		for _, raw := range pipeline {
			subStage, err := NewStage(raw.(*types.Document))
			if err != nil {
				return facetField{}, err
			}
			field.stages = append(field.stages, subStage)
		}
		return field, nil
	})
}

func parseFacet(stage *types.Document, compile func(string, []any) (facetField, error)) (*facet, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$facet")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageInvalid,
			"$facet specification stage must be an object",
			"$facet (stage)",
		)
	}

	if spec.Len() == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageInvalid,
			"$facet specification must contain at least one field",
			"$facet (stage)",
		)
	}

	fields := make([]facetField, 0, spec.Len())

	// iterate in field order to preserve output order.
	for _, name := range spec.Keys() {
		v := must.NotFail(spec.Get(name))

		pipeline, ok := v.(*types.Array)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrStageInvalid,
				fmt.Sprintf("arguments to $facet must be arrays, %s is not an array", name),
				"$facet (stage)",
			)
		}

		branch := make([]any, pipeline.Len())

		for i := range branch {
			stageDoc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrStageInvalid,
					"$facet pipeline elements must be objects",
					"$facet (stage)",
				)
			}

			if _, disallowed := facetDisallowedStages[stageDoc.Command()]; disallowed {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrStageInvalid,
					fmt.Sprintf("%s is not allowed to be used within a $facet stage", stageDoc.Command()),
					"$facet (stage)",
				)
			}

			branch[i] = stageDoc
		}
		field, err := compile(name, branch)
		if err != nil {
			return nil, err
		}
		fields = append(fields, field)
	}

	return &facet{
		fields: fields,
	}, nil
}

// branchExecutionStats shares counters between source binding and branch execution.
func (f *facet) branchExecutionStats(stats *aggregations.StageExecutionStats, field facetField) []aggregations.StageExecutionStats {
	if stats == nil {
		return nil
	}
	if stats.FacetBranches == nil {
		stats.FacetBranches = make(map[string][]aggregations.StageExecutionStats, len(f.fields))
	}
	branch := stats.FacetBranches[field.name]
	if branch == nil {
		size := len(field.stages)
		if field.scoped != nil {
			size = len(field.scoped.pipeline)
		}
		branch = make([]aggregations.StageExecutionStats, size)
		stats.FacetBranches[field.name] = branch
	}
	return branch
}

// Process implements Stage interface.
func (f *facet) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	return f.ProcessWithStats(ctx, iter, closer, nil)
}

// ProcessWithStats records the output of each submitted branch stage when explaining.
func (f *facet) ProcessWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	// Buffer the full input once; each sub-pipeline runs over the same set.
	docs, err := iterator.ConsumeValues(iter)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	res := types.MakeDocument(len(f.fields))

	for _, field := range f.fields {
		// Build a fresh in-memory iterator from copies of the buffered input
		// documents so that mutating stages in one sub-pipeline cannot affect
		// another sub-pipeline (or the shared buffer).
		input := make([]*types.Document, len(docs))
		for i, doc := range docs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			input[i] = doc.DeepCopy()
		}

		var subIter types.DocumentsIterator = iterator.Values(iterator.ForSlice(input))
		closer.Add(subIter)

		branchStats := f.branchExecutionStats(stats, field)
		if field.scoped == nil {
			subIter, err = aggregations.ProcessPipelineWithStats(ctx, subIter, closer, field.stages, branchStats)
		} else {
			scoped := *field.scoped
			scoped.graphSource = f.scope.graphSource
			scoped.allowDiskUse = f.scope.allowDiskUse
			subIter, err = scoped.process(ctx, subIter, closer, f.vars, branchStats)
		}
		if err != nil {
			return nil, err
		}

		out, err := iterator.ConsumeValues(subIter)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		arr := types.MakeArray(len(out))
		for _, doc := range out {
			arr.Append(doc)
		}

		res.Set(field.name, arr)
	}

	resIter := iterator.Values(iterator.ForSlice([]*types.Document{res}))
	closer.Add(resIter)

	return resIter, nil
}

// check interfaces
var (
	_ aggregations.Stage = (*facet)(nil)
)
