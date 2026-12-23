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

// Package operators provides aggregation operators.
// Operators are used in aggregation stages to filter and model data.
// This package contains all operators apart from the accumulation operators,
// which are stored and described in accumulators package.
//
// Accumulators that can be used outside of accumulation with different behaviour (like `$sum`),
// should be stored in both operators and accumulators packages.
package operators

import (
	"context"
	"encoding/binary"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/vector"
)

type similarity struct {
	name          string
	first, second any
	calculate     func([]float64, []float64) float64
	normalize     func(float64) float64
}

func newSimilarity(name string, calculate func([]float64, []float64) float64, normalize func(float64) float64) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		var score bool
		var vectors *types.Array
		switch spec := args[0].(type) {
		case *types.Array:
			vectors = spec
		case *types.Document:
			for _, key := range spec.Keys() {
				value := must.NotFail(spec.Get(key))
				switch key {
				case "vectors":
					var ok bool
					if vectors, ok = value.(*types.Array); !ok {
						return nil, handlererrors.NewCommandErrorMsgWithArgument(10413205, "vectors must be an array of expressions", name)
					}
				case "score":
					var ok bool
					if score, ok = value.(bool); !ok {
						return nil, handlererrors.NewCommandErrorMsgWithArgument(10413206, "score must be a boolean", name)
					}
				default:
					return nil, handlererrors.NewCommandErrorMsgWithArgument(10413207, "Unknown similarity expression option: "+key, name)
				}
			}
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(10413208, "Expected an object or array", name)
		}
		if vectors == nil || vectors.Len() != 2 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(10413209, name+" requires exactly two vectors", name)
		}
		op := &similarity{name: name, first: must.NotFail(vectors.Get(0)), second: must.NotFail(vectors.Get(1)), calculate: calculate}
		if score {
			op.normalize = normalize
		}
		return op, nil
	}
}

func (o *similarity) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *similarity) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	a, err := EvaluateExpressionContext(ctx, o.first, doc)
	if err != nil {
		return nil, err
	}
	b, err := EvaluateExpressionContext(ctx, o.second, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(a) || isNullValue(b) {
		return types.Null, nil
	}
	left, err := o.sequence(a)
	if err != nil {
		return nil, err
	}
	right, err := o.sequence(b)
	if err != nil {
		return nil, err
	}
	if left.Len() != right.Len() {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(10413202, "Vectors must have the same size", o.name)
	}
	first, err := o.components(ctx, left, 10413203, "first")
	if err != nil {
		return nil, err
	}
	second, err := o.components(ctx, right, 10413204, "second")
	if err != nil {
		return nil, err
	}
	result := o.calculate(first, second)
	if o.normalize != nil {
		result = o.normalize(result)
	}
	return result, nil
}

func normalizedDotScore(value float64) float64          { return (1 + value) / 2 }
func normalizedEuclideanScore(distance float64) float64 { return 1 / (1 + distance) }

// Similarity expressions operate on BSON values without a search index's
// dimension or component restrictions. Check sizes before decoding elements.
type similaritySequence interface{ Len() int }

func (o *similarity) sequence(value any) (similaritySequence, error) {
	switch v := value.(type) {
	case *types.Array:
		return v, nil
	case types.Binary:
		if v.Subtype == types.BinaryVector {
			view, err := vector.ParseBinary(v.B)
			if err != nil {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(err.Code), err.Error(), o.name)
			}
			return view, nil
		}
	}
	return nil, handlererrors.NewCommandErrorMsgWithArgument(10413200, "Expected an array or BSON vector", o.name)
}

func (o *similarity) components(ctx context.Context, seq similaritySequence, code handlererrors.ErrorCode, position string) ([]float64, error) {
	result := make([]float64, seq.Len())
	for i := range result {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var value any
		switch v := seq.(type) {
		case *types.Array:
			value = must.NotFail(v.Get(i))
		case vector.BinaryView:
			value = v.At(i, binary.LittleEndian)
		}
		if flag, ok := value.(bool); ok {
			if flag {
				result[i] = 1
			}
			continue
		}
		n, ok := PercentileNumericValue(value)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(code, "All elements in the "+position+" argument must be numeric or boolean", o.name)
		}
		result[i] = n
	}
	return result, nil
}
