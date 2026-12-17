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
		if len(args) == 1 {
			if spec, ok := args[0].(*types.Document); ok {
				for _, key := range spec.Keys() {
					if key != "vectors" && key != "score" {
						return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
							"Unknown similarity expression option: "+key, name)
					}
				}
				value, _ := spec.Get("vectors")
				vectors, ok := value.(*types.Array)
				if !ok || vectors.Len() != 2 {
					return nil, newOperatorError(ErrArgsInvalidLen, name, name+" expects two vector expressions")
				}
				if spec.Has("score") {
					value, _ := spec.Get("score")
					score, ok = value.(bool)
					if !ok {
						return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch, "score must be a boolean", name)
					}
				}
				args = []any{must.NotFail(vectors.Get(0)), must.NotFail(vectors.Get(1))}
			}
		}
		if len(args) != 2 {
			return nil, newOperatorError(ErrArgsInvalidLen, name, name+" expects two vector expressions")
		}
		op := &similarity{name: name, first: args[0], second: args[1], calculate: calculate}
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
	if isNullValue(a) {
		return types.Null, nil
	}
	b, err := EvaluateExpressionContext(ctx, o.second, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(b) {
		return types.Null, nil
	}
	first, second := vector.Decode(a), vector.Decode(b)
	if first == nil || second == nil || len(first) != len(second) {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			"Arguments must be equal-length finite numeric arrays or BSON vectors with at most 4096 dimensions", o.name)
	}
	result := o.calculate(first, second)
	if o.normalize != nil {
		result = o.normalize(result)
	}
	return result, nil
}

func normalizedDotScore(value float64) float64          { return (1 + value) / 2 }
func normalizedEuclideanScore(distance float64) float64 { return 1 / (1 + distance) }
