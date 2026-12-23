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
	stdcmp "cmp"
	"context"
	"fmt"
	"math"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/sortutil"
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
	return ParsePercentileSpecContext(context.Background(), name, value)
}

// ParsePercentileSpecContext resolves constant probabilities with cancellation.
func ParsePercentileSpecContext(ctx context.Context, name string, value any) (*PercentileSpec, error) {
	spec, err := parsePercentileSpec(name, value)
	if err != nil {
		return nil, err
	}
	if err := spec.bindProbabilities(ctx); err != nil {
		return nil, err
	}
	return spec, nil
}

func parsePercentileSpec(name string, value any) (*PercentileSpec, error) {
	doc, ok := value.(*types.Document)
	if !ok {
		code := handlererrors.ErrorCode(7429703)
		if name == "$median" {
			code = 7436100
		}
		return nil, handlererrors.NewCommandErrorMsg(code, "specification must be an object")
	}
	if key, duplicate := doc.DuplicateKey(); duplicate {
		return nil, handlererrors.NewCommandErrorMsg(40413, fmt.Sprintf("BSON field '%s.%s' is a duplicate field", name, key))
	}
	spec := &PercentileSpec{median: name == "$median"}
	// Check supplied options in BSON order before reporting absent fields.
	var method string
	for _, key := range doc.Keys() {
		arg := must.NotFail(doc.Get(key))
		switch key {
		case "input":
			spec.Input = arg
			continue
		case "p":
			if !spec.median {
				spec.p = arg
				continue
			}
		case "method":
			if isNullValue(arg) {
				continue
			}
			method, ok = arg.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, fmt.Sprintf("BSON field '%s.method' is the wrong type '%s', expected type 'string'", name, handlerparams.AliasFromType(arg)))
			}
			if method != "approximate" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Currently only 'approximate' can be used as percentile 'method'.")
			}
			continue
		}
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParseInput, fmt.Sprintf("BSON field '%s.%s' is an unknown field.", name, key))
	}
	missing := ""
	switch {
	case spec.Input == nil:
		missing = "input"
	case method == "":
		missing = "method"
	case spec.median:
		spec.probabilities = []float64{0.5}
	case spec.p == nil:
		missing = "p"
	}
	if missing != "" {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMissingField, fmt.Sprintf("BSON field '%s.%s' is missing but a required field", name, missing))
	}
	return spec, nil
}

// preparePercentileExpressions resolves probability arguments before the
// optimizer can discard branches or defer evaluation of their inputs.
func preparePercentileExpressions(ctx context.Context, expr any) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	switch value := expr.(type) {
	case *types.Document:
		// The enclosing expression parser owns duplicate-key diagnostics.
		if _, duplicate := value.DuplicateKey(); duplicate {
			return value, false, nil
		}
		if value.Len() == 1 {
			switch value.Command() {
			case "$literal", "$const":
				return value, false, nil
			case "$median", "$percentile":
				return preparePercentileExpression(ctx, value)
			case "$sortArray":
				// sortBy is a literal pattern.
				spec, ok := must.NotFail(value.Get("$sortArray")).(*types.Document)
				if !ok {
					return value, false, nil
				}
				if _, duplicate := spec.DuplicateKey(); duplicate {
					return value, false, nil
				}
				raw, err := spec.Get("input")
				if err != nil {
					return value, false, nil
				}
				input, changed, err := preparePercentileExpressions(ctx, raw)
				if err != nil || !changed {
					return value, false, err
				}
				rewritten := spec.DeepCopy()
				rewritten.Set("input", input)
				return must.NotFail(types.NewDocument("$sortArray", rewritten)), true, nil
			}
		}
		result := value
		for _, key := range value.Keys() {
			operand, changed, err := preparePercentileExpressions(ctx, must.NotFail(value.Get(key)))
			if err != nil {
				return nil, false, err
			}
			if changed {
				if result == value {
					result = value.DeepCopy()
				}
				result.Set(key, operand)
			}
		}
		return result, result != value, nil
	case *types.Array:
		result := value
		for i := range value.Len() {
			operand, changed, err := preparePercentileExpressions(ctx, must.NotFail(value.Get(i)))
			if err != nil {
				return nil, false, err
			}
			if changed {
				if result == value {
					result = value.DeepCopy()
				}
				must.NoError(result.Set(i, operand))
			}
		}
		return result, result != value, nil
	default:
		return expr, false, nil
	}
}

func preparePercentileExpression(ctx context.Context, value *types.Document) (any, bool, error) {
	name := value.Command()
	op, err := NewOperator(value)
	if err != nil {
		return nil, false, err
	}
	parsed := op.(*PercentileSpec)
	if err := validateUnfoldedExpression(ctx, parsed.Input); err != nil {
		return nil, false, err
	}
	input, changed, err := preparePercentileExpressions(ctx, parsed.Input)
	if err != nil {
		return nil, false, err
	}
	if parsed.median && !changed {
		return value, false, nil
	}
	spec := must.NotFail(value.Get(name)).(*types.Document).DeepCopy()
	spec.Set("input", input)
	if !parsed.median {
		if err := validateUnfoldedExpression(ctx, parsed.p); err != nil {
			return nil, false, err
		}
		if err := parsed.bindProbabilities(ctx); err != nil {
			return nil, false, err
		}
		p := types.MakeArray(len(parsed.probabilities))
		for _, probability := range parsed.probabilities {
			p.Append(probability)
		}
		spec.Set("p", constantReference(p))
	}
	return must.NotFail(types.NewDocument(name, spec)), true, nil
}

func (s *PercentileSpec) bindProbabilities(ctx context.Context) error {
	if s.median || len(s.probabilities) != 0 {
		return nil
	}
	folded, constant, err := FoldConstantExpressionContext(ctx, s.p)
	if err != nil {
		return err
	}
	if !constant {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(7750300),
			"The $percentile 'p' field must be an array of constant values")
	}
	value, err := evaluateBound(ctx, folded, nil, nil)
	if err != nil {
		return err
	}
	probabilities, ok := value.(*types.Array)
	if !ok || probabilities.Len() == 0 {
		return percentileProbabilityError(7750301)
	}
	result := make([]float64, 0, probabilities.Len())
	for i := range probabilities.Len() {
		if err := ctx.Err(); err != nil {
			return err
		}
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
	return s.processWithContext(context.Background(), doc)
}

func (s PercentileSpec) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	if err := s.bindProbabilities(ctx); err != nil {
		return nil, err
	}
	value, err := EvaluateExpressionContext(ctx, s.Input, doc)
	if err != nil {
		return nil, err
	}
	var sample []float64
	if arr, ok := value.(*types.Array); ok {
		sample = make([]float64, 0, arr.Len())
		for i := range arr.Len() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if n, ok := PercentileNumber(must.NotFail(arr.Get(i))); ok {
				sample = append(sample, n)
			}
		}
	} else if n, ok := PercentileNumericValue(value); ok {
		return s.results(ctx, 1, func(int64) float64 { return n })
	}
	ordered, err := sortutil.StableSortContext(ctx, sample, stdcmp.Compare[float64])
	if err != nil {
		return nil, err
	}
	return s.RankedSample(ctx, ordered)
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

// RankedSample selects nearest ranks from an already ordered window sample.
func (s *PercentileSpec) RankedSample(ctx context.Context, sample []float64) (any, error) {
	return s.results(ctx, int64(len(sample)), func(rank int64) float64 { return sample[rank] })
}

// Approximate estimates the nearest rank from a streaming digest.
func (s *PercentileSpec) Approximate(ctx context.Context, digest *PercentileDigest) (any, error) {
	digest.compress()
	return s.results(ctx, digest.count, digest.at)
}

func (s *PercentileSpec) results(ctx context.Context, count int64, element func(int64) float64) (any, error) {
	at := func(p float64) any {
		if count == 0 {
			return types.Null
		}
		rank := int64(math.Ceil(p*float64(count))) - 1
		return element(min(count-1, max(0, rank)))
	}
	if s.median {
		return at(0.5), ctx.Err()
	}
	results := types.MakeArray(len(s.probabilities))
	for _, p := range s.probabilities {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		results.Append(at(p))
	}
	return results, nil
}
