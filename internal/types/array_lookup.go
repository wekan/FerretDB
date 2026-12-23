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

package types

import (
	"context"
	"sort"

	"github.com/FerretDB/FerretDB/internal/util/sortutil"
)

type aggregationLookup struct {
	scope *AggregationCollation
	keys  []any
	order []int
}

// PrepareAggregationLookup returns a frozen copy of a constant expression array
// with its original positions indexed by the operation’s comparison order. The copy is
// private to the expression and must only be read during evaluation.
func (a *Array) PrepareAggregationLookup(ctx context.Context) (*Array, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := MakeArray(a.Len())
	scope := aggregationScope(ctx)
	var keys []any
	if scope != nil {
		keys = make([]any, a.Len())
	}
	order := make([]int, a.Len())
	for i, v := range a.s {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result.Append(deepCopy(v))
		if scope != nil {
			keys[i] = scope.Key(v)
		}
		order[i] = i
	}
	if scope == nil {
		keys = result.s
	}
	// Stability keeps positions ascending within each group of equal values.
	ordered, err := sortutil.StableSortContext(ctx, order, func(i, j int) int {
		return int(CompareForAggregation(keys[i], keys[j]))
	})
	if err != nil {
		return nil, err
	}
	result.lookup = &aggregationLookup{scope: scope, keys: keys, order: ordered}
	result.Freeze()
	return result, nil
}

// FindEqualForAggregation finds the first matching position in [start, end).
// Callers provide nonnegative bounds and an end no greater than the array length.
func (a *Array) FindEqualForAggregation(value any, start, end int) int {
	index, _ := a.FindEqualForAggregationContext(context.Background(), value, start, end)
	return index
}

// FindEqualForAggregationContext also allows canceling a linear lookup.
func (a *Array) FindEqualForAggregationContext(ctx context.Context, value any, start, end int) (int, error) {
	return a.findEqual(ctx, nil, value, start, end)
}

// FindCollated applies the current operation's collation to original values.
// Accumulators that already hold comparison keys use the binary lookup above.
func (a *Array) FindCollated(ctx context.Context, value any, start, end int) (int, error) {
	return a.findEqual(ctx, aggregationScope(ctx), value, start, end)
}

func (a *Array) findEqual(ctx context.Context, scope *AggregationCollation, value any, start, end int) (int, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	var locale AggregationCollation
	if scope != nil {
		locale = *scope
	}
	value = locale.Key(value)
	if a.lookup == nil || a.lookup.scope != scope {
		for i := start; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return -1, err
			}
			if CompareForAggregation(locale.Key(a.s[i]), value) == Equal {
				return i, nil
			}
		}
		return -1, nil
	}

	order := a.lookup.order
	pos := sort.Search(len(order), func(i int) bool {
		index := order[i]
		cmp := CompareForAggregation(a.lookup.keys[index], value)
		return cmp == Greater || cmp == Equal && index >= start
	})
	if pos < len(order) {
		index := order[pos]
		if index < end && CompareForAggregation(a.lookup.keys[index], value) == Equal {
			return index, nil
		}
	}
	return -1, nil
}
