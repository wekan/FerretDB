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
	"cmp"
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
	branches []rankFusionBranch
	details  bool
}

type rankFusionBranch struct {
	name     string
	weight   float64
	pipeline []aggregations.Stage
	order    *common.DocumentSort
}

func rankFusionError(code handlererrors.ErrorCode, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(code, message, "$rankFusion (stage)")
}

func newRankFusion(stage *types.Document) (aggregations.Stage, error) {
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
	result := &rankFusion{}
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
	if weights.Len() > branches.Len() {
		return nil, rankFusionError(9460301, "$rankFusion has more weights than input pipelines")
	}
	for _, name := range weights.Keys() {
		if !branches.Has(name) {
			return nil, rankFusionError(9967500, "$rankFusion weight names an unknown pipeline: "+name)
		}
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
		branch, err := parseRankFusionBranch(name, pipeline)
		if err != nil {
			return nil, err
		}
		if weights != nil && weights.Has(name) {
			v := must.NotFail(weights.Get(name))
			weight, ok := operators.PercentileNumericValue(v)
			if !ok {
				return nil, rankFusionError(handlererrors.ErrTypeMismatch, "$rankFusion weights must be numbers")
			}
			if math.IsNaN(weight) || weight < 0 {
				return nil, rankFusionError(9460300, "$rankFusion weights must be nonnegative")
			}
			branch.weight = weight
		}
		result.branches = append(result.branches, branch)
	}
	return result, nil
}

func parseRankFusionBranch(name string, pipeline *types.Array) (rankFusionBranch, error) {
	branch := rankFusionBranch{name: name, weight: 1}
	if pipeline.Len() == 0 {
		return branch, rankFusionError(9834300, "$rankFusion input pipeline cannot be empty")
	}
	ranked := false
	for i := range pipeline.Len() {
		doc, ok := must.NotFail(pipeline.Get(i)).(*types.Document)
		if !ok || doc.Len() != 1 {
			return branch, rankFusionError(handlererrors.ErrStageInvalid, "$rankFusion pipeline elements must be single-field objects")
		}
		switch stage := doc.Command(); stage {
		case "$match", "$limit", "$skip", "$sample", "$sort":
		case "$search", "$vectorSearch", "$geoNear":
			if i != 0 {
				return branch, rankFusionError(9191100, stage+" must be the first stage in a $rankFusion input pipeline")
			}
			ranked = true
		default:
			return branch, rankFusionError(9191103, "$rankFusion requires selection pipelines, which cannot contain "+stage)
		}
		stage, err := NewStage(doc)
		if err != nil {
			return branch, err
		}
		switch stage := stage.(type) {
		case *sort:
			branch.order, err = common.NewDocumentSort(stage.fields)
			if err != nil {
				return branch, err
			}
			ranked = true
		case *geoNear:
			if stage.distance.Len() != 0 || stage.includeLocs.Len() != 0 {
				return branch, rankFusionError(9191103, "$geoNear cannot add fields in a $rankFusion input pipeline")
			}
			stage.fusionDistance = true
		}
		branch.pipeline = append(branch.pipeline, stage)
	}
	if !ranked {
		return branch, rankFusionError(9191100, "$rankFusion inputs must start with an ordered search stage or include $sort")
	}
	return branch, nil
}

type rankFusionHit struct {
	id     any
	doc    *types.Document
	branch int
	rank   int64
}

func (f *rankFusion) Process(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	source, err := iterator.ConsumeValues(iterator.WithContext(ctx, input))
	if err != nil {
		return nil, err
	}
	var hits []rankFusionHit
	for i, branch := range f.branches {
		hits, err = branch.collect(ctx, source, hits, i)
		if err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(hits, func(a, b rankFusionHit) int {
		return int(types.CompareForAggregation(a.id, b.id))
	})
	docs := make([]*types.Document, 0)
	for len(hits) != 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		end := 1
		for end < len(hits) && types.CompareForAggregation(hits[0].id, hits[end].id) == types.Equal {
			end++
		}
		docs = append(docs, f.combine(hits[:end]))
		hits = hits[end:]
	}
	// The stable sort preserves the _id ordering on equal fusion scores.
	slices.SortStableFunc(docs, func(a, b *types.Document) int {
		aScore, _ := a.Score()
		bScore, _ := b.Score()
		return cmp.Compare(bScore, aScore)
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := iterator.Values(iterator.ForSlice(docs))
	closer.Add(result)
	return result, nil
}

func (b rankFusionBranch) collect(ctx context.Context, source []*types.Document, hits []rankFusionHit, index int) ([]rankFusionHit, error) {
	input := iterator.Values(iterator.ForSlice(source))
	closer := iterator.NewMultiCloser(input)
	defer closer.Close()
	output, err := aggregations.ProcessPipeline(ctx, input, closer, b.pipeline)
	if err != nil {
		return nil, err
	}
	var key []any
	var prevScore float64
	var rank int64
	output = iterator.WithContext(ctx, output)
	for position := int64(1); ; position++ {
		_, doc, err := output.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return hits, nil
		}
		if err != nil {
			return nil, err
		}
		tie := false
		if b.order != nil {
			next, err := b.order.Key(doc)
			if err != nil {
				return nil, err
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
			return nil, rankFusionError(handlererrors.ErrBadValue, "$rankFusion input document has no _id")
		}
		hits = append(hits, rankFusionHit{id: id, doc: doc, branch: index, rank: rank})
	}
}

func (f *rankFusion) combine(hits []rankFusionHit) *types.Document {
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
				if value, ok := hits[next].doc.VectorSearchScore(); ok {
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
	doc.SetScore(score, details)
	return doc
}
