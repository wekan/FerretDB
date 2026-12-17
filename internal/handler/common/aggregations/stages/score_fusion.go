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
	Stages["$scoreFusion"] = newScoreFusion
}

type scoreFusion struct {
	disk           fusionDiskPolicy
	branches       []fusionBranch
	normalization  string
	expression     any
	expressionText string
	details        bool
}

func scoreFusionError(code handlererrors.ErrorCode, message string) error {
	return fusionError("$scoreFusion", code, message)
}

func newScoreFusion(ctx context.Context, stage *types.Document) (aggregations.Stage, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$scoreFusion")
	if err != nil {
		return nil, scoreFusionError(handlererrors.ErrFailedToParse, "$scoreFusion expects an object")
	}
	for _, key := range spec.Keys() {
		switch key {
		case "input", "combination", "scoreDetails":
		default:
			return nil, scoreFusionError(40415, "Unknown $scoreFusion option "+key)
		}
	}
	input, err := common.GetRequiredParam[*types.Document](spec, "input")
	if err != nil {
		return nil, err
	}
	pipelines, err := common.GetRequiredParam[*types.Document](input, "pipelines")
	if err != nil {
		return nil, err
	}
	if pipelines.Len() == 0 {
		return nil, scoreFusionError(handlererrors.ErrFailedToParse, "$scoreFusion requires at least one input pipeline")
	}
	rawNormalization, _ := input.Get("normalization")
	if _, null := rawNormalization.(types.NullType); rawNormalization == nil || null {
		return nil, scoreFusionError(40414, "$scoreFusion.input.normalization is required")
	}
	normalization, ok := rawNormalization.(string)
	if !ok {
		return nil, scoreFusionError(handlererrors.ErrTypeMismatch, "$scoreFusion.input.normalization must be a string")
	}
	switch normalization {
	case "none", "sigmoid", "minMaxScaler":
	default:
		return nil, scoreFusionError(handlererrors.ErrBadValue, "Unknown $scoreFusion normalization "+normalization)
	}
	if input.Len() != 2 {
		return nil, scoreFusionError(40415, "Unknown $scoreFusion input option")
	}
	result := &scoreFusion{disk: defaultFusionDiskPolicy(), normalization: normalization}
	if value, _ := spec.Get("scoreDetails"); value != nil {
		if _, null := value.(types.NullType); !null {
			var ok bool
			result.details, ok = value.(bool)
			if !ok {
				return nil, scoreFusionError(handlererrors.ErrTypeMismatch, "$scoreFusion.scoreDetails must be a boolean")
			}
		}
	}
	weights, expression, err := parseScoreCombination(spec)
	if err != nil {
		return nil, err
	}
	result.expression = expression
	if expression != nil && result.details {
		result.expressionText = scoreExpressionText(expression)
	}
	if err := validateFusionWeights("$scoreFusion", pipelines, weights); err != nil {
		return nil, err
	}
	names := pipelines.Keys()
	slices.Sort(names)
	for _, name := range names {
		if name == "" || strings.HasPrefix(name, "$") || strings.ContainsAny(name, ".\x00") {
			return nil, scoreFusionError(handlererrors.ErrBadValue, "Invalid $scoreFusion pipeline name: "+name)
		}
		stages, err := common.GetRequiredParam[*types.Array](pipelines, name)
		if err != nil {
			return nil, err
		}
		branch, err := parseFusionBranch(ctx, "$scoreFusion", name, stages)
		if err != nil {
			return nil, err
		}
		branch.weight, err = fusionWeight("$scoreFusion", weights, name)
		if err != nil {
			return nil, err
		}
		result.branches = append(result.branches, branch)
	}
	return result, nil
}

func parseScoreCombination(spec *types.Document) (*types.Document, any, error) {
	raw, _ := spec.Get("combination")
	if raw == nil {
		return nil, nil, nil
	}
	if _, null := raw.(types.NullType); null {
		return nil, nil, nil
	}
	combo, ok := raw.(*types.Document)
	if !ok {
		return nil, nil, scoreFusionError(handlererrors.ErrTypeMismatch, "$scoreFusion.combination must be an object")
	}
	var weights *types.Document
	var expression any
	var method string
	for _, key := range combo.Keys() {
		value := must.NotFail(combo.Get(key))
		switch key {
		case "weights":
			if _, null := value.(types.NullType); !null {
				var ok bool
				weights, ok = value.(*types.Document)
				if !ok {
					return nil, nil, scoreFusionError(handlererrors.ErrTypeMismatch, "$scoreFusion.combination.weights must be an object")
				}
			}
		case "expression":
			expression = value
		case "method":
			if _, null := value.(types.NullType); !null {
				var ok bool
				method, ok = value.(string)
				if !ok {
					return nil, nil, scoreFusionError(handlererrors.ErrTypeMismatch, "$scoreFusion.combination.method must be a string")
				}
				if method == "" {
					return nil, nil, scoreFusionError(handlererrors.ErrBadValue, "$scoreFusion.combination.method must be avg or expression")
				}
			}
		default:
			return nil, nil, scoreFusionError(40415, "Unknown $scoreFusion combination option "+key)
		}
	}
	switch method {
	case "":
		// MongoDB uses the default average when the method is omitted.
		expression = nil
	case "avg", "expression":
		if (method == "expression") != (expression != nil) {
			return nil, nil, scoreFusionError(10017300, "combination.expression is required only with combination.method expression")
		}
		if weights != nil && expression != nil {
			return nil, nil, scoreFusionError(10017301, "combination.expression and combination.weights cannot be specified together")
		}
	default:
		return nil, nil, scoreFusionError(handlererrors.ErrBadValue, "Unknown $scoreFusion combination method "+method)
	}
	return weights, expression, nil
}

func (f *scoreFusion) Process(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return f.ProcessWithStats(ctx, input, closer, nil)
}

// ProcessWithStats measures each submitted fusion branch when explaining.
func (f *scoreFusion) ProcessWithStats(
	ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats,
) (types.DocumentsIterator, error) {
	w, err := prepareFusion(ctx, iterator.WithContext(ctx, input), f.disk, stats)
	if err != nil {
		return nil, err
	}
	defer w.close()
	for i, branch := range f.branches {
		if err := f.collect(ctx, w, branch, i, stats.NamedBranch(branch.name, len(branch.pipeline))); err != nil {
			return nil, err
		}
	}
	return w.merge(ctx, closer, func(hits []fusionHit) (*types.Document, error) { return f.combine(ctx, hits) })
}

func (f *scoreFusion) collect(ctx context.Context, w *fusionWorkspace, branch fusionBranch, index int, stats []aggregations.StageExecutionStats) error {
	input := w.source.iterator(ctx)
	closer := iterator.NewMultiCloser(input)
	defer closer.Close()
	output, err := aggregations.ProcessPipelineWithStats(ctx, input, closer, branch.pipeline, stats)
	if err != nil {
		return err
	}

	first := true
	var low, high float64
	output = iterator.WithContext(ctx, output)
	for {
		_, doc, err := output.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return err
		}
		raw, ok := doc.Score()
		if !ok {
			return scoreFusionError(40218, "query requires score metadata, but it is not available")
		}
		id, err := doc.Get("_id")
		if err != nil {
			return scoreFusionError(handlererrors.ErrBadValue, "$scoreFusion input document has no _id")
		}
		value := weightScore(raw, branch.weight, f.normalization)
		if f.normalization == "minMaxScaler" {
			if first || compareScalerNumbers(value, low) == types.Less {
				low = value
			}
			if first || compareScalerNumbers(value, high) == types.Greater {
				high = value
			}
			first = false
		}
		if err := w.addHit(ctx, fusionHit{id: id, branch: index, score: value}, doc); err != nil {
			return err
		}
	}
	if f.normalization == "minMaxScaler" {
		// Apply the final bounds during merging, including already spilled hits.
		w.bounds[index] = [2]float64{low, high}
	}
	return nil
}

func (f *scoreFusion) combine(ctx context.Context, hits []fusionHit) (*types.Document, error) {
	var total aggregations.NumericTotal
	var variables *types.Document
	var entries *types.Array
	if f.expression != nil {
		variables = types.MakeDocument(len(f.branches))
	}
	if f.details {
		entries = types.MakeArray(len(f.branches))
	}

	next := 0
	for i, branch := range f.branches {
		var value, raw float64
		var nested any = types.MakeArray(0)
		if next < len(hits) && hits[next].branch == i {
			hit := hits[next]
			raw, _ = hit.doc.Score()
			value = hit.score
			if details := hit.doc.ScoreDetails(); details != nil {
				nested = details
			}
			next++
		}
		// The merge takes the maximum of the branch score and a BSON int32 zero.
		weighted, original := fusionScoreFloor(value), fusionScoreFloor(raw)
		if variables != nil {
			variables.Set(branch.name, weighted)
		} else {
			total.Add(weighted)
		}
		if entries != nil {
			entries.Append(must.NotFail(types.NewDocument("inputPipelineName", branch.name,
				"inputPipelineRawScore", original, "weight", branch.weight, "value", weighted, "details", nested)))
		}
	}

	var score float64
	if f.expression != nil {
		value, err := operators.EvaluateWithoutInputContext(ctx, f.expression, variables)
		if err != nil {
			return nil, err
		}
		var ok bool
		score, ok = operators.PercentileNumericValue(value)
		if !ok {
			return nil, scoreFusionError(handlererrors.ErrTypeMismatch, "The $scoreFusion combination expression must produce a number")
		}
	} else {
		score = total.Average().(float64)
	}
	var details *types.Document
	if f.details {
		method := must.NotFail(types.NewDocument("method", "average"))
		if f.expression != nil {
			method.Set("method", "custom expression")
			method.Set("expression", f.expressionText)
		}
		details = must.NotFail(types.NewDocument("value", score,
			"description", "the value calculated by combining the scores across input pipelines from which this document is output from:",
			"normalization", f.normalization, "combination", method, "details", entries))
	}
	doc := hits[0].doc.DeepCopy()
	doc.SetSearchMetadata(0, nil) // Branch counts do not describe the fused results.
	doc.SetScore(score, details)
	return doc, nil
}

func scoreExpressionText(expression any) string {
	return "{ string: " + strings.ReplaceAll(types.FormatAnyValue(expression), "\"", "'") + " }"
}

func fusionScoreFloor(value float64) any {
	if value > 0 {
		return value
	}
	return int32(0)
}
