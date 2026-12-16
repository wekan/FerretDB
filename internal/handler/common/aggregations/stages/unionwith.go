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
	"errors"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// $unionWith is registered here (via init) rather than in the Stages map literal for the
// same reason as $facet: its sub-pipeline form calls NewStage, and referencing NewStage
// (which reads the Stages map) from a Stages map initializer would create a static
// initialization cycle: newUnionWith -> NewStage -> Stages -> newUnionWith. init runs after
// package-level variables are initialized, breaking the cycle.
func init() {
	Stages["$unionWith"] = newUnionWith
}

// unionWithDisallowedStages contains the aggregation stages that must not appear inside a
// $unionWith sub-pipeline (MongoDB disallows writing stages there).
var unionWithDisallowedStages = map[string]struct{}{
	"$out":   {},
	"$merge": {},
}

// UnionWith represents the $unionWith stage:
//
//	{ $unionWith: "<collName>" }
//	{ $unionWith: { coll: "<collName>", pipeline: [ <stage>, ... ] } }
//
// It first yields every input document unchanged (pass-through), then yields the documents of
// the `coll` collection; if a `pipeline` is present, those documents are first run through the
// sub-pipeline.
//
// The command binds a collection reader before Process runs. The reader opens
// after upstream input is exhausted and downstream requests more output.
type UnionWith struct {
	coll     string
	pipeline []aggregations.Stage
	inline   *foreignPipeline
	vars     *types.Document

	openSource func(context.Context) (types.DocumentsIterator, error)
	bindBranch func(context.Context, []aggregations.StageExecutionStats) error
}

// newUnionWith creates a new $unionWith stage.
func newUnionWith(stage *types.Document) (aggregations.Stage, error) {
	spec, err := stage.Get("$unionWith")
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	coll, pipeline, err := parseUnionOptions(spec)
	if err != nil {
		return nil, err
	}
	if coll == "" {
		inline, err := newForeignPipeline(coll, pipeline)
		if err != nil {
			return nil, err
		}
		return &UnionWith{inline: &inline}, nil
	}
	res := &UnionWith{coll: coll}
	if pipeline == nil {
		return res, nil
	}

	subStages := make([]aggregations.Stage, 0, pipeline.Len())

	for i := 0; i < pipeline.Len(); i++ {
		stageDoc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				"$unionWith pipeline elements must be objects",
				"$unionWith (stage)",
			)
		}

		if _, disallowed := unionWithDisallowedStages[stageDoc.Command()]; disallowed {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrStageInvalid,
				fmt.Sprintf("%s is not allowed within a $unionWith's sub-pipeline", stageDoc.Command()),
				"$unionWith (stage)",
			)
		}

		if stageDoc.Has("$documents") {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace,
				"$unionWith with a $documents source requires omitting coll", "$documents (stage)")
		}
		if stageDoc.Has("$geoNear") && i != 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, "$geoNear must be the first stage", "aggregate")
		}

		if (stageDoc.Has("$rankFusion") || stageDoc.Has("$scoreFusion")) && i != 0 {
			return nil, fusionError(stageDoc.Command(), 10170100, "$rankFusion/$scoreFusion can only be the first stage of an aggregation pipeline.")
		}

		if stageDoc.Has("$vectorSearch") && i != 0 {
			return nil, vectorSearchError("$vectorSearch must be the first stage in the $unionWith pipeline")
		}

		subStage, err := NewStage(stageDoc)
		if err != nil {
			return nil, err
		}

		subStages = append(subStages, subStage)
	}

	res.pipeline = subStages

	return res, nil
}

// parseUnionOptions validates the collection and pipeline fields before compilation.
func parseUnionOptions(value any) (string, *types.Array, error) {
	switch spec := value.(type) {
	case string:
		if spec == "" {
			return "", nil, invalidUnionCollection()
		}
		return spec, nil, nil
	case *types.Document:
		for _, field := range spec.Keys() {
			if field != "coll" && field != "pipeline" {
				return "", nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrFailedToParseInput,
					fmt.Sprintf("BSON field '$unionWith.%s' is an unknown field.", field),
					"$unionWith (stage)",
				)
			}
		}
		coll, err := common.GetOptionalParam(spec, "coll", "")
		if err != nil {
			return "", nil, err
		}
		if spec.Has("coll") && coll == "" {
			return "", nil, invalidUnionCollection()
		}
		pipeline, err := common.GetOptionalParam(spec, "pipeline", (*types.Array)(nil))
		if err != nil {
			return "", nil, err
		}
		if coll == "" && pipeline == nil {
			return "", nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFailedToParse,
				"$unionWith requires a collection name or a pipeline", "$unionWith (stage)")
		}
		return coll, pipeline, nil
	default:
		return "", nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("the $unionWith stage specification must be a string or an object, got %s", types.FormatAnyValue(value)),
			"$unionWith (stage)",
		)
	}
}

func invalidUnionCollection() error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace,
		"$unionWith coll must name a collection", "$unionWith (stage)")
}

// Coll returns the name of the collection whose documents are unioned into the pipeline.
func (u *UnionWith) Coll() string {
	return u.coll
}

// Process implements Stage interface.
func (u *UnionWith) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	return u.ProcessWithStats(ctx, iter, closer, nil)
}

// ProcessWithStats records execution measurements for the union subpipeline.
func (u *UnionWith) ProcessWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	out := unionDocuments(ctx, iter, closer, stats, func(branch *iterator.MultiCloser) (types.DocumentsIterator, error) {
		if u.inline != nil {
			return u.inline.runUnion(ctx, branch, u.vars, stats)
		}

		var measured []aggregations.StageExecutionStats
		if stats != nil && len(u.pipeline) != 0 {
			if stats.Pipeline == nil {
				stats.Pipeline = make([]aggregations.StageExecutionStats, len(u.pipeline))
			}
			measured = stats.Pipeline
		}
		if u.bindBranch != nil {
			if err := u.bindBranch(ctx, measured); err != nil {
				return nil, err
			}
		}

		var source types.DocumentsIterator
		if u.openSource == nil {
			source = iterator.Values(iterator.ForSlice([]*types.Document(nil)))
		} else {
			var err error
			source, err = u.openSource(ctx)
			if err != nil {
				return nil, err
			}
		}
		branch.Add(source)
		return aggregations.ProcessPipelineWithStats(ctx, source, branch, u.pipeline, measured)
	})
	return out, nil
}

// unionDocuments drains upstream first, then opens and streams the branch.
func unionDocuments(ctx context.Context, upstream types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats, open func(*iterator.MultiCloser) (types.DocumentsIterator, error)) types.DocumentsIterator {
	branch := iterator.NewMultiCloser()
	var downstream types.DocumentsIterator
	var openErr error
	iter := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if err := ctx.Err(); err != nil {
			return struct{}{}, nil, err
		}
		if upstream != nil {
			key, doc, err := upstream.Next()
			if !errors.Is(err, iterator.ErrIteratorDone) {
				return key, doc, err
			}
			upstream = nil
			if stats != nil {
				stats.UnionInvocations++
			}
			downstream, openErr = open(branch)
		}
		if openErr != nil {
			return struct{}{}, nil, openErr
		}
		return downstream.Next()
	})
	out := iterator.WithClose(iter, func() {
		iter.Close()
		branch.Close()
	})
	closer.Add(out)
	return out
}

// check interfaces
var (
	_ aggregations.Stage = (*UnionWith)(nil)
)
