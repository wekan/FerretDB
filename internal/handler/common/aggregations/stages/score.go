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

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type scoreStage struct {
	expression     any
	normalization  string
	expressionText string
	weight         float64
	details        bool
}

func newScore(stage *types.Document) (aggregations.Stage, error) {
	spec, ok := must.NotFail(stage.Get("$score")).(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "$score expects an object")
	}

	result := &scoreStage{normalization: "none", weight: 1}
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		if _, null := value.(types.NullType); null && (key == "normalization" || key == "weight" || key == "scoreDetails") {
			continue
		}
		switch key {
		case "score":
			result.expression = value
		case "normalization":
			normalization, ok := value.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$score.normalization must be a string")
			}
			switch normalization {
			case "none", "sigmoid", "minMaxScaler":
				result.normalization = normalization
			default:
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown $score normalization: "+normalization)
			}
		case "weight":
			weight, ok := operators.PercentileNumericValue(value)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$score.weight must be numeric")
			}
			if !(weight >= 0 && weight <= 1) {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$score.weight must be between 0 and 1")
			}
			result.weight = weight
		case "scoreDetails":
			details, ok := value.(bool)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$score.scoreDetails must be a boolean")
			}
			result.details = details
		default:
			return nil, handlererrors.NewCommandErrorMsg(40415, "Unknown $score option "+key)
		}
	}
	if result.expression == nil {
		return nil, handlererrors.NewCommandErrorMsg(40414, "$score.score is required")
	}
	if result.details {
		result.expressionText = scoreExpressionText(result.expression)
	}
	return result, nil
}

func (s *scoreStage) rawScore(ctx context.Context, doc *types.Document) (float64, error) {
	value, err := operators.EvaluateExpressionPreservingMissingContext(ctx, s.expression, doc)
	if err != nil {
		return 0, err
	}
	if score, ok := operators.PercentileNumericValue(value); ok {
		return score, nil
	}
	actual := "missing"
	if value != nil {
		actual = handlerparams.AliasFromType(value)
	}
	return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "Meta field 'score' requires numeric type, found "+actual)
}

func (s *scoreStage) scoredDocument(doc *types.Document, raw, score float64) *types.Document {
	details := doc.ScoreDetails()
	if s.details {
		details = must.NotFail(types.NewDocument("value", score,
			"description", "the score calculated from multiplying a weight in the range [0,1] with either a normalized or nonnormalized value:",
			"rawScore", raw, "normalization", s.normalization, "weight", s.weight, "expression", s.expressionText,
			"details", types.MakeArray(0)))
	}
	output := doc.DeepCopy()
	output.SetScore(score, details)
	return output
}

func (s *scoreStage) Process(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	source := iterator.WithContext(ctx, input)
	if s.normalization == "minMaxScaler" {
		return s.scalePipeline(ctx, source, closer)
	}

	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := source.Next()
		if err != nil {
			return key, nil, err
		}
		raw, err := s.rawScore(ctx, doc)
		if err != nil {
			return key, nil, err
		}
		return key, s.scoredDocument(doc, raw, weightScore(raw, s.weight, s.normalization)), nil
	})
	closer.Add(result)
	return result, nil
}

// scalePipeline evaluates each score once and uses the extrema of the complete
// input stream. Unlike the other normalizations, it must read the stream first.
func (s *scoreStage) scalePipeline(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	type scored struct {
		doc *types.Document
		raw float64
	}
	var rows []scored
	var low, high float64
	for {
		_, doc, err := input.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		raw, err := s.rawScore(ctx, doc)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 || compareScalerNumbers(raw, low) == types.Less {
			low = raw
		}
		if len(rows) == 0 || compareScalerNumbers(raw, high) == types.Greater {
			high = raw
		}
		rows = append(rows, scored{doc, raw})
	}
	output := iterator.Values(iterator.ForSlice(rows))
	scaler := windowScaler{min: 0.0, max: 1.0}
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		_, row, err := output.Next()
		if err != nil {
			return struct{}{}, nil, err
		}
		normalized := scaler.scale(row.raw, low, high)
		return struct{}{}, s.scoredDocument(row.doc, row.raw, normalized*s.weight), nil
	})
	closer.Add(output)
	closer.Add(result)
	return result, nil
}

// weightScore applies pointwise normalization and weighting.
func weightScore(value, weight float64, normalization string) float64 {
	if normalization == "sigmoid" {
		value = 1 / (1 + math.Exp(-value))
	}
	return value * weight
}
