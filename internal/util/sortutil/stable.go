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

// Package sortutil provides sorting with operation cancellation.
package sortutil

import "context"

// StableSortContext sorts a private working slice, checking cancellation
// throughout each merge. The returned slice may use a different backing array.
func StableSortContext[T any](ctx context.Context, values []T, compare func(T, T) int) ([]T, error) {
	if len(values) < 2 {
		return values, ctx.Err()
	}
	scratch := make([]T, len(values))
	for width := 1; width < len(values); width *= 2 {
		for start := 0; start < len(values); start += 2 * width {
			mid := min(start+width, len(values))
			end := min(mid+width, len(values))
			i, j := start, mid
			for k := start; k < end; k++ {
				if k%256 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
				}
				if i < mid && (j == end || compare(values[i], values[j]) <= 0) {
					scratch[k] = values[i]
					i++
				} else {
					scratch[k] = values[j]
					j++
				}
			}
		}
		values, scratch = scratch, values
	}
	return values, ctx.Err()
}
