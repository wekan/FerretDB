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

package operators

import (
	"math"
	"slices"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// PercentileSpec holds the validated operands used by expressions and accumulators.
type PercentileSpec struct {
	Input         any
	p             any
	probabilities []float64
	median        bool
}

// ParsePercentileSpec parses the common $percentile and $median argument document.
func ParsePercentileSpec(name string, value any) (*PercentileSpec, error) {
	spec, err := parsePercentileSpec(name, value)
	if err != nil {
		return nil, err
	}
	if err := spec.bindProbabilities(); err != nil {
		return nil, err
	}
	return spec, nil
}

func parsePercentileSpec(name string, value any) (*PercentileSpec, error) {
	doc, ok := value.(*types.Document)
	if !ok || !doc.Has("input") || !doc.Has("method") {
		return nil, percentileError(name, "requires 'input' and 'method'")
	}
	method := must.NotFail(doc.Get("method"))
	if method != "approximate" {
		return nil, percentileError(name, "'method' must be 'approximate'")
	}
	spec := &PercentileSpec{Input: must.NotFail(doc.Get("input")), median: name == "$median"}
	if spec.median {
		if doc.Len() != 2 {
			return nil, percentileError(name, "accepts only 'input' and 'method'")
		}
		spec.probabilities = []float64{0.5}
		return spec, nil
	}
	p, err := doc.Get("p")
	if err != nil || doc.Len() != 3 {
		return nil, percentileError(name, "requires exactly 'input', 'method', and 'p'")
	}
	spec.p = p
	return spec, nil
}

func (s *PercentileSpec) bindProbabilities() error {
	if s.median || len(s.probabilities) != 0 {
		return nil
	}
	folded, constant, err := FoldConstantExpression(s.p)
	if err != nil {
		return err
	}
	if !constant {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(7750300),
			"The $percentile 'p' field must be an array of constant values")
	}
	value, err := EvaluateConstant(folded, nil)
	if err != nil {
		return err
	}
	probabilities, ok := value.(*types.Array)
	if !ok || probabilities.Len() == 0 {
		return percentileProbabilityError(7750301)
	}
	result := make([]float64, 0, probabilities.Len())
	for i := range probabilities.Len() {
		value := must.NotFail(probabilities.Get(i))
		q, numeric := PercentileNumericValue(value)
		if !numeric {
			return percentileProbabilityError(7750302)
		}
		if q < 0 || q > 1 || math.IsNaN(q) {
			return percentileProbabilityError(7750303)
		}
		result = append(result, q)
	}

	s.probabilities = result
	return nil
}

func percentileProbabilityError(code handlererrors.ErrorCode) error {
	return handlererrors.NewCommandErrorMsg(code, "The $percentile 'p' field must be an array of numbers from [0.0, 1.0]")
}

func percentileError(name, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, name+" "+message, name)
}

func newPercentile(name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, percentileError(name, "requires one object argument")
		}
		if _, ok := args[0].(*types.Document); !ok {
			code := handlererrors.ErrorCode(7436200)
			if name == "$median" {
				code = 7436201
			}
			return nil, handlererrors.NewCommandErrorMsg(code, "specification must be an object")
		}
		return parsePercentileSpec(name, args[0])
	}
}

func (s PercentileSpec) Process(doc *types.Document) (any, error) {
	if err := s.bindProbabilities(); err != nil {
		return nil, err
	}
	value, err := evaluateExpression(s.Input, doc)
	if err != nil {
		return nil, err
	}
	var sample []float64
	if arr, ok := value.(*types.Array); ok {
		sample = make([]float64, 0, arr.Len())
		for i := range arr.Len() {
			if n, ok := PercentileNumber(must.NotFail(arr.Get(i))); ok {
				sample = append(sample, n)
			}
		}
	} else if n, ok := PercentileNumericValue(value); ok {
		return s.results(1, func(int64) float64 { return n }), nil
	}
	return s.Discrete(sample), nil
}

// PercentileNumber accepts numeric observations except NaN.
func PercentileNumber(value any) (float64, bool) {
	n, ok := PercentileNumericValue(value)
	return n, ok && !math.IsNaN(n)
}

// PercentileNumericValue coerces numeric observations, including NaN, to doubles.
func PercentileNumericValue(value any) (float64, bool) {
	if decimal, ok := value.(types.Decimal128); ok {
		// A range error still supplies the rounded result, including signed infinity.
		n, _ := strconv.ParseFloat(decimal.String(), 64)
		return n, true
	}
	if !numberValue(value) {
		return 0, false
	}
	return toFloat64(value), true
}

// Discrete selects the nearest rank from a caller-owned sample.
func (s *PercentileSpec) Discrete(sample []float64) any {
	slices.Sort(sample)
	return s.RankedSample(sample)
}

// RankedSample selects nearest ranks from an already ordered window sample.
func (s *PercentileSpec) RankedSample(sample []float64) any {
	return s.results(int64(len(sample)), func(rank int64) float64 { return sample[rank] })
}

// Approximate estimates the nearest rank from a streaming digest.
func (s *PercentileSpec) Approximate(digest *PercentileDigest) any {
	digest.compress()
	return s.results(digest.count, digest.at)
}

func (s *PercentileSpec) results(count int64, element func(int64) float64) any {
	at := func(p float64) any {
		if count == 0 {
			return types.Null
		}
		rank := int64(math.Ceil(p*float64(count))) - 1
		return element(min(count-1, max(0, rank)))
	}
	if s.median {
		return at(0.5)
	}
	results := types.MakeArray(len(s.probabilities))
	for _, p := range s.probabilities {
		results.Append(at(p))
	}
	return results
}
