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
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type arraySelection struct {
	window     *windowInputs
	name       string
	input, n   any
	groupCount bool
	slidingMax bool
}

func newArraySelection(name string) newAccumulatorFunc {
	return func(args ...any) (Accumulator, error) {
		input, n, err := operators.ParseArraySelection(name, args...)
		if err != nil {
			return nil, err
		}
		return &arraySelection{name: name, input: input, n: n}, nil
	}
}

// NewWindowArraySelection binds the constant count once when parsing the window.
func NewWindowArraySelection(name string, spec any) (*arraySelection, error) {
	input, expr, err := operators.ParseArraySelection(name, spec)
	if err != nil {
		return nil, err
	}
	rawN, err := operators.EvaluateWithoutInput(expr, nil)
	if err != nil {
		return nil, err
	}
	n, err := operators.ArraySelectionCount(name, rawN)
	if err != nil {
		return nil, err
	}
	return &arraySelection{name: name, input: input, n: n}, nil
}

// SetSliding selects the tie rule for windows that can evict rows.
func (a *arraySelection) SetSliding(sliding bool) {
	a.slidingMax = sliding && a.name == "$maxN"
}

// AccumulateGroup supplies the finalized group key for operators with a dynamic
// bound. All other accumulators keep their existing execution path.
func AccumulateGroup(ctx context.Context, acc Accumulator, iter types.DocumentsIterator, key any) (any, error) {
	iter = iterator.WithContext(ctx, iter)
	group, _ := key.(*types.Document)
	return acc.accumulateContext(ctx, iter, group)
}

func (a *arraySelection) accumulateContext(ctx context.Context, iter types.DocumentsIterator, group *types.Document) (any, error) {
	defer iter.Close()
	if group == nil {
		group = types.MakeDocument(0)
	}
	rawN, err := operators.EvaluateExpressionContext(ctx, a.n, group)
	if err != nil {
		return nil, err
	}
	n, err := selectionCount(a.name, rawN, a.groupCount)
	if err != nil {
		return nil, err
	}
	ranked := a.name == "$minN" || a.name == "$maxN"
	var values []any
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		value, err := a.window.next(ctx, a.input, doc)
		if err != nil {
			return nil, err
		}
		if value == nil {
			value = types.Null
		}
		if !ranked || !operators.IsNullish(value) {
			values = append(values, value)
		}
	}
	if a.slidingMax {
		return operators.SlidingMaxN(ctx, values, n)
	}
	if ranked {
		return operators.RankArrayValuesContext(ctx, values, n, a.name == "$maxN")
	}
	count := operators.BoundedArrayCount(n, len(values))
	if a.name == "$lastN" {
		values = values[len(values)-count:]
	} else {
		values = values[:count]
	}
	result := types.MakeArray(count)
	result.Append(values...)
	return result, nil
}

// ValidateBucketCount checks selection initializers independently of the
// input documents. Automatic buckets require a constant but check its
// numeric value only when a bucket is populated.
func ValidateBucketCount(ctx context.Context, acc Accumulator, automatic bool) error {
	var name string
	var n any
	switch a := acc.(type) {
	case *arraySelection:
		name, n = a.name, a.n
	case *rankSelection:
		if !a.multiple {
			return nil
		}
		name, n = a.name, a.n
	default:
		return nil
	}
	folded, constant, err := operators.FoldConstantExpressionContext(ctx, n)
	if err != nil {
		return err
	}
	if automatic {
		if !constant {
			return handlererrors.NewCommandErrorMsg(4544714, "Can't refer to the group key in $bucketAuto")
		}
		return nil
	}
	if !constant {
		return nil
	}
	raw, err := operators.EvaluateExpressionContext(ctx, folded, types.MakeDocument(0))
	if err != nil {
		return err
	}
	if _, err = operators.GroupSelectionCount(name, raw); err != nil {
		return handlererrors.NewCommandErrorMsg(7548606, "parameter 'n' must be coercible to a positive 64-bit integer")
	}
	return nil
}

func selectionCount(name string, raw any, group bool) (int64, error) {
	if !group {
		return operators.ArraySelectionCount(name, raw)
	}
	n, err := operators.GroupSelectionCount(name, raw)
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(7548607, "parameter 'n' must be coercible to a positive 64-bit integer")
	}
	return n, nil
}
