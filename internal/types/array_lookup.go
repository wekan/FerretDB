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
	"slices"
	"sort"
)

// PrepareAggregationLookup returns a frozen copy of a constant expression array
// with its original positions indexed by BSON comparison order. The copy is
// private to the expression and must only be read during evaluation.
func (a *Array) PrepareAggregationLookup() *Array {
	result := a.DeepCopy()
	order := make([]int, len(result.s))
	for i := range order {
		order[i] = i
	}
	// Stability keeps positions ascending within each group of equal values.
	slices.SortStableFunc(order, func(i, j int) int {
		return int(CompareForAggregation(result.s[i], result.s[j]))
	})
	result.aggregationOrder = order
	result.Freeze()
	return result
}

// FindEqualForAggregation finds the first matching position in [start, end).
// Callers provide nonnegative bounds and an end no greater than the array length.
func (a *Array) FindEqualForAggregation(value any, start, end int) int {
	index, _ := a.FindEqualForAggregationContext(context.Background(), value, start, end)
	return index
}

// FindEqualForAggregationContext also allows canceling a linear lookup.
func (a *Array) FindEqualForAggregationContext(ctx context.Context, value any, start, end int) (int, error) {
	if err := ctx.Err(); err != nil {
		return -1, err
	}
	if a.aggregationOrder == nil {
		for i := start; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return -1, err
			}
			if CompareForAggregation(a.s[i], value) == Equal {
				return i, nil
			}
		}
		return -1, nil
	}

	order := a.aggregationOrder
	pos := sort.Search(len(order), func(i int) bool {
		index := order[i]
		cmp := CompareForAggregation(a.s[index], value)
		return cmp == Greater || cmp == Equal && index >= start
	})
	if pos < len(order) {
		index := order[pos]
		if index < end && CompareForAggregation(a.s[index], value) == Equal {
			return index, nil
		}
	}
	return -1, nil
}
