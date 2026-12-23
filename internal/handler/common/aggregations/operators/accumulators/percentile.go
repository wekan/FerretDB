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

package accumulators

import (
	"context"
	"errors"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type percentile struct {
	spec *operators.PercentileSpec
}

func newPercentile(name string) newAccumulatorFunc {
	return func(args ...any) (Accumulator, error) {
		if len(args) != 1 {
			return nil, rankSelectionError(name, "requires one object argument")
		}
		spec, err := operators.ParsePercentileSpec(name, args[0])
		if err != nil {
			return nil, err
		}
		return NewPercentileAccumulator(spec), nil
	}
}

// NewPercentileAccumulator uses a parsed specification for growing windows and groups.
func NewPercentileAccumulator(spec *operators.PercentileSpec) Accumulator {
	return &percentile{spec: spec}
}

func (p *percentile) accumulateContext(ctx context.Context, iter types.DocumentsIterator, _ *types.Document) (any, error) {
	defer iter.Close()
	var digest operators.PercentileDigest
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpressionContext(ctx, p.spec.Input, doc)
		if err != nil {
			return nil, err
		}
		n, ok := operators.PercentileNumber(value)
		if !ok {
			continue
		}
		digest.Add(n)
	}
	return p.spec.Approximate(ctx, &digest)
}
