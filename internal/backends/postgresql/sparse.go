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

package postgresql

import (
	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// sparseReadPredicate narrows candidates for explicit sparse hints, or when
// the query itself proves that all matches are members of a sparse index.
func sparseReadPredicate(schema string, indexes metadata.Indexes, hint any, filter *types.Document) (string, error) {
	var best *metadata.IndexInfo
	if hint == nil && filter.Len() == 0 {
		return "", nil
	}
	matching := 0
	for i := range indexes {
		index := &indexes[i]
		if index.Hidden {
			continue
		}
		if hint != nil {
			if sparseHintMatches(hint, index) {
				matching++
				if index.Sparse {
					best = index
				}
			}
			continue
		}
		if !index.Sparse || best != nil && len(index.Key) >= len(best.Key) {
			continue
		}
		fields := make([]string, len(index.Key))
		for j, key := range index.Key {
			fields[j] = key.Field
		}
		if backends.SparseFilterImpliesMembership(filter, fields) {
			best = index
		}
	}
	if best == nil {
		return "", nil
	}
	if matching > 1 {
		return "", backends.ErrIndexHintAmbiguous
	}
	return metadata.SparsePredicate(schema, *best), nil
}

func sparseHintMatches(hint any, index *metadata.IndexInfo) bool {
	switch hint := hint.(type) {
	case string:
		return hint == index.Name
	case *types.Document:
		if hint.Len() != len(index.Key) {
			return false
		}
		for i, field := range hint.Keys() {
			key := index.Key[i]
			if key.Field != field || key.Hashed || key.Plane2D || key.Sphere2D {
				return false
			}
			dir := int32(1)
			if key.Descending {
				dir = -1
			}
			if types.CompareForAggregation(must.NotFail(hint.Get(field)), dir) != types.Equal {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func appendSparsePredicate(where, predicate string) string {
	if predicate == "" {
		return where
	}
	if where == "" {
		return " WHERE " + predicate
	}
	return where + " AND " + predicate
}
