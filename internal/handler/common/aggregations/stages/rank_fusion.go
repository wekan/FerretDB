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
	"math"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func init() {
	Stages["$rankFusion"] = newRankFusion
}

// rankFusion combines independently ranked selections from its input collection.
type rankFusion struct {
	disk     fusionDiskPolicy
	branches []fusionBranch
	details  bool
}

type fusionBranch struct {
	name     string
	weight   float64
	pipeline []aggregations.Stage
	order    *common.DocumentSort
}

func rankFusionError(code handlererrors.ErrorCode, message string) error {
	return fusionError("$rankFusion", code, message)
}

func fusionError(stage string, code handlererrors.ErrorCode, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(code, message, stage+" (stage)")
}

func newRankFusion(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$rankFusion")
	if err != nil {
		return nil, rankFusionError(handlererrors.ErrFailedToParse, "$rankFusion expects an object")
	}
	for _, key := range spec.Keys() {
		switch key {
		case "input", "combination", "scoreDetails":
		default:
			return nil, rankFusionError(40415, "Unknown $rankFusion option "+key)
		}
	}
	input, err := common.GetRequiredParam[*types.Document](spec, "input")
	if err != nil {
		return nil, err
	}
	branches, err := common.GetRequiredParam[*types.Document](input, "pipelines")
	if err != nil {
		return nil, err
	}
	if input.Len() != 1 || branches.Len() == 0 {
		return nil, rankFusionError(handlererrors.ErrFailedToParse, "$rankFusion requires a nonempty input.pipelines object")
	}
	result := &rankFusion{disk: defaultFusionDiskPolicy()}
	if spec.Has("scoreDetails") {
		result.details, err = common.GetRequiredParam[bool](spec, "scoreDetails")
		if err != nil {
			return nil, err
		}
	}

	var weights *types.Document
	if spec.Has("combination") {
		combination, err := common.GetRequiredParam[*types.Document](spec, "combination")
		if err != nil {
			return nil, err
		}
		if combination.Has("weights") {
			weights, err = common.GetRequiredParam[*types.Document](combination, "weights")
			if err != nil {
				return nil, err
			}
		}
		if combination.Len() != 0 && (weights == nil || combination.Len() != 1) {
			return nil, rankFusionError(40415, "Unknown $rankFusion combination option")
		}
	}
	if err := validateFusionWeights("$rankFusion", branches, weights); err != nil {
		return nil, err
	}
	names := branches.Keys()
	slices.Sort(names)
	for _, name := range names {
		if name == "" || strings.HasPrefix(name, "$") || strings.ContainsAny(name, ".\x00") {
			return nil, rankFusionError(handlererrors.ErrBadValue, "Invalid $rankFusion pipeline name: "+name)
		}
		pipeline, err := common.GetRequiredParam[*types.Array](branches, name)
		if err != nil {
			return nil, err
		}
		branch, err := parseFusionBranch(ctx, "$rankFusion", name, pipeline)
		if err != nil {
			return nil, err
		}
		branch.weight, err = fusionWeight("$rankFusion", weights, name)
		if err != nil {
			return nil, err
		}
		result.branches = append(result.branches, branch)
	}
	return result, nil
}

func validateFusionWeights(stage string, branches, weights *types.Document) error {
	if weights.Len() > branches.Len() {
		return fusionError(stage, 9460301, stage+" has more weights than input pipelines")
	}
	for _, name := range weights.Keys() {
		if !branches.Has(name) {
			return fusionError(stage, 9967500, stage+" weight names an unknown pipeline: "+name)
		}
	}
	return nil
}

func fusionWeight(stage string, weights *types.Document, name string) (float64, error) {
	value, _ := weights.Get(name)
	if value == nil {
		return 1, nil
	}
	weight, ok := operators.PercentileNumericValue(value)
	if !ok {
		return 0, fusionError(stage, handlererrors.ErrTypeMismatch, stage+" weights must be numbers")
	}
	if math.IsNaN(weight) || weight < 0 {
		return 0, fusionError(stage, 9460300, stage+" weights must be nonnegative")
	}
	return weight, nil
}

func parseFusionBranch(ctx context.Context, fusion, name string, pipeline *types.Array) (fusionBranch, error) {
	branch := fusionBranch{name: name, weight: 1}
	scoreMode := fusion == "$scoreFusion"
	emptyCode, orderingCode, selectionCode := handlererrors.ErrorCode(9834300), handlererrors.ErrorCode(9191100), handlererrors.ErrorCode(9191103)
	if scoreMode {
		emptyCode, orderingCode, selectionCode = 9402503, 9402500, 9402502
	}
	if pipeline.Len() == 0 {
		return branch, fusionError(fusion, emptyCode, fusion+" input pipeline cannot be empty")
	}
	ranked, scored := false, false
	for i := range pipeline.Len() {
		doc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok || doc.Len() != 1 {
			return branch, fusionError(fusion, handlererrors.ErrStageInvalid, fusion+" pipeline elements must be single-field objects")
		}
		switch stage := doc.Command(); stage {
		case "$match", "$limit", "$skip", "$sample", "$sort":
		case "$score":
			if !scoreMode {
				return branch, fusionError(fusion, 10614800, "$rankFusion input pipelines must not contain a $score stage")
			}
			scored = true
		case "$rankFusion", "$scoreFusion":
			code := handlererrors.ErrorCode(10473002)
			if scoreMode {
				code = 10473003
			}
			return branch, fusionError(fusion, code, fusion+" input pipelines cannot contain nested fusion stages")
		case "$search", "$vectorSearch", "$geoNear":
			if i != 0 {
				return branch, fusionError(fusion, orderingCode, stage+" must lead a fusion input pipeline")
			}
			ranked = true
			scored = stage != "$geoNear"
		default:
			return branch, fusionError(fusion, selectionCode, fusion+" requires selection pipelines, which cannot contain "+stage)
		}
		stage, err := NewStageContext(ctx, doc)
		if err != nil {
			return branch, err
		}
		switch stage := stage.(type) {
		case *sort:
			if !scoreMode {
				branch.order, err = common.NewContextDocumentSort(ctx, stage.fields)
				if err != nil {
					return branch, err
				}
			}
			ranked = true
		case *geoNear:
			if stage.distance.Len() != 0 || stage.includeLocs.Len() != 0 {
				return branch, fusionError(fusion, selectionCode, "$geoNear cannot add fields in a fusion input pipeline")
			}
			stage.fusionDistance = !scoreMode
		}
		branch.pipeline = append(branch.pipeline, stage)
	}
	if scoreMode && !scored {
		return branch, fusionError(fusion, orderingCode, "$scoreFusion inputs must produce scores")
	}
	if !scoreMode && !ranked {
		return branch, fusionError(fusion, orderingCode, "$rankFusion inputs must start with an ordered search stage or include $sort")
	}
	return branch, nil
}

type fusionHit struct {
	payload int
	id      any
	doc     *types.Document
	branch  int
	rank    int64
	score   float64
}

func (f *rankFusion) Process(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return f.ProcessWithStats(ctx, input, closer, nil)
}

// ProcessWithStats measures each submitted fusion branch when explaining.
func (f *rankFusion) ProcessWithStats(
	ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats,
) (types.DocumentsIterator, error) {
	w, err := prepareFusion(ctx, iterator.WithContext(ctx, input), f.disk, stats)
	if err != nil {
		return nil, err
	}
	defer w.close()
	for i, branch := range f.branches {
		if err := branch.collect(ctx, w, i, stats.NamedBranch(branch.name, len(branch.pipeline))); err != nil {
			return nil, err
		}
	}
	return w.merge(ctx, closer, f.combine)
}

func (b fusionBranch) collect(ctx context.Context, w *fusionWorkspace, index int, stats []aggregations.StageExecutionStats) error {
	input := w.source.iterator(ctx)
	closer := iterator.NewMultiCloser(input)
	defer closer.Close()
	output, err := aggregations.ProcessPipelineWithStats(ctx, input, closer, b.pipeline, stats)
	if err != nil {
		return err
	}
	var key []any
	var prevScore float64
	var rank int64
	output = iterator.WithContext(ctx, output)
	for position := int64(1); ; position++ {
		_, doc, err := output.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}
		if err != nil {
			return err
		}
		tie := false
		if b.order != nil {
			next, err := b.order.Key(doc)
			if err != nil {
				return err
			}
			tie = position > 1 && b.order.Compare(key, next) == 0
			key = next
		} else if score, ok := doc.Score(); ok {
			tie = position > 1 && prevScore == score
			prevScore = score
		}
		if !tie {
			rank = position
		}
		id, err := doc.Get("_id")
		if err != nil {
			return rankFusionError(handlererrors.ErrBadValue, "$rankFusion input document has no _id")
		}
		if err := w.addHit(ctx, fusionHit{id: id, branch: index, rank: rank}, doc); err != nil {
			return err
		}
	}
}

func (f *rankFusion) combine(hits []fusionHit) (*types.Document, error) {
	var score float64
	for _, hit := range hits {
		score += (1 / (60 + float64(hit.rank))) * f.branches[hit.branch].weight
	}
	var details *types.Document
	if f.details {
		entries := types.MakeArray(len(f.branches))
		next := 0
		for i, branch := range f.branches {
			entry := must.NotFail(types.NewDocument("inputPipelineName", branch.name, "rank", "NA", "details", types.MakeArray(0)))
			if next < len(hits) && hits[next].branch == i {
				entry.Set("rank", hits[next].rank)
				entry.Set("weight", branch.weight)
				if value, ok := hits[next].doc.Score(); ok {
					entry.Set("value", value)
				}
				next++
			}
			entries.Append(entry)
		}
		details = must.NotFail(types.NewDocument("value", score,
			"description", "value output by reciprocal rank fusion algorithm, computed as sum of weight * (1 / (60 + rank)) across input pipelines from which this document is output, from:",
			"details", entries))
	}
	doc := hits[0].doc.DeepCopy()
	doc.SetSearchMetadata(0, nil) // Branch counts do not describe the fused results.
	doc.SetScore(score, details)
	return doc, nil
}
