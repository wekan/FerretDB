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
	"errors"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type percentile struct {
	spec  *operators.PercentileSpec
	exact bool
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
		return &percentile{spec: spec}, nil
	}
}

// NewWindowPercentile evaluates exact nearest ranks for bounded or full windows.
func NewWindowPercentile(name string, value any) (Accumulator, error) {
	spec, err := operators.ParsePercentileSpec(name, value)
	if err != nil {
		return nil, err
	}
	return &percentile{spec: spec, exact: true}, nil
}

func (p *percentile) Accumulate(iter types.DocumentsIterator) (any, error) {
	defer iter.Close()
	var sample []float64
	var digest operators.PercentileDigest
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		value, err := operators.EvaluateExpression(p.spec.Input, doc)
		if err != nil {
			return nil, err
		}
		n, ok := operators.PercentileNumber(value)
		if !ok {
			continue
		}
		if p.exact {
			sample = append(sample, n)
		} else {
			digest.Add(n)
		}
	}
	if p.exact {
		return p.spec.Discrete(sample), nil
	}
	return p.spec.Approximate(&digest), nil
}
