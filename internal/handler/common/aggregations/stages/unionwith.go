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
// The command binds the collection source before Process runs. Ordinary
// union sources are pre-fetched. A vector-search source is opened on demand.
type UnionWith struct {
	coll     string
	pipeline []aggregations.Stage
	inline   *foreignPipeline
	vars     *types.Document

	// fromDocs holds all documents of the `coll` collection, injected via SetFromDocuments.
	fromDocs         []*types.Document
	openVectorSource func(context.Context) (types.DocumentsIterator, error)
}

// newUnionWith creates a new $unionWith stage.
func newUnionWith(stage *types.Document) (aggregations.Stage, error) {
	spec, err := stage.Get("$unionWith")
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	switch spec := spec.(type) {
	case string:
		// Short form: { $unionWith: "<collName>" }.
		return &UnionWith{coll: spec}, nil

	case *types.Document:
		// Long form: { $unionWith: { coll: "<collName>", pipeline: [ ... ] } }.
		return newUnionWithObject(spec)

	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf(
				"the $unionWith stage specification must be a string or an object, got %s",
				types.FormatAnyValue(spec),
			),
			"$unionWith (stage)",
		)
	}
}

// newUnionWithObject creates a $unionWith stage from its object form.
func newUnionWithObject(specDoc *types.Document) (aggregations.Stage, error) {
	if !specDoc.Has("coll") {
		pipeline, err := newForeignUnion(specDoc)
		if err != nil {
			return nil, err
		}
		return &UnionWith{inline: &pipeline}, nil
	}
	collV, err := specDoc.Get("coll")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"missing 'coll' option to $unionWith stage specification",
			"$unionWith (stage)",
		)
	}

	coll, ok := collV.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("'coll' option to $unionWith stage must be a string, is type %s", types.FormatAnyValue(collV)),
			"$unionWith (stage)",
		)
	}

	res := &UnionWith{coll: coll}

	pipelineV, err := specDoc.Get("pipeline")
	if err != nil {
		// pipeline is optional.
		return res, nil
	}

	pipeline, ok := pipelineV.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("'pipeline' option to $unionWith stage must be an array, is type %s", types.FormatAnyValue(pipelineV)),
			"$unionWith (stage)",
		)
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

// Coll returns the name of the collection whose documents are unioned into the pipeline.
func (u *UnionWith) Coll() string {
	return u.coll
}

// SetFromDocuments injects the pre-fetched documents of the `coll` collection.
func (u *UnionWith) SetFromDocuments(docs []*types.Document) {
	u.fromDocs = docs
}

// Process implements Stage interface.
func (u *UnionWith) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) { //nolint:lll // for readability
	return u.ProcessWithStats(ctx, iter, closer, nil)
}

// ProcessWithStats records execution measurements for the union subpipeline.
func (u *UnionWith) ProcessWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	return unionDocuments(iter, closer, func() ([]*types.Document, error) {
		if u.inline != nil {
			return u.inline.runUnion(ctx, u.vars, stats)
		}

		var subIter types.DocumentsIterator
		if u.openVectorSource != nil {
			source, err := u.openVectorSource(ctx)
			if err != nil {
				return nil, err
			}
			defer source.Close()
			subIter = source
		} else {
			// A sub-pipeline can mutate documents, so copy the injected slice's values.
			unionDocs := make([]*types.Document, len(u.fromDocs))
			for i, doc := range u.fromDocs {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				unionDocs[i] = doc.DeepCopy()
			}
			if len(u.pipeline) == 0 {
				return unionDocs, nil
			}
			subIter = iterator.Values(iterator.ForSlice(unionDocs))
			closer.Add(subIter)
		}

		var measured []aggregations.StageExecutionStats
		if stats != nil {
			if stats.Pipeline == nil {
				stats.Pipeline = make([]aggregations.StageExecutionStats, len(u.pipeline))
			}
			measured = stats.Pipeline
		}
		subIter, err := aggregations.ProcessPipelineWithStats(ctx, subIter, closer, u.pipeline, measured)
		if err != nil {
			return nil, err
		}
		return iterator.ConsumeValues(subIter)
	})
}

func unionDocuments(iter types.DocumentsIterator, closer *iterator.MultiCloser, readUnion func() ([]*types.Document, error)) (types.DocumentsIterator, error) {
	docs, err := iterator.ConsumeValues(iter)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	unionDocs, err := readUnion()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	out := make([]*types.Document, 0, len(docs)+len(unionDocs))
	out = append(out, docs...)
	out = append(out, unionDocs...)

	resIter := iterator.Values(iterator.ForSlice(out))
	closer.Add(resIter)

	return resIter, nil
}

// check interfaces
var (
	_ aggregations.Stage = (*UnionWith)(nil)
)
