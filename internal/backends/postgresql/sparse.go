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
	"fmt"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// readIndex resolves B-tree and hashed hints on native PostgreSQL and supplies
// the exact BSON bounds and any sparse membership condition for the read.
func (c *collection) readIndex(indexes metadata.Indexes, hint any, min, max *types.Document, ordered bool, filter *types.Document) (string, *indexbounds.Bounds, *metadata.IndexInfo, error) {
	if !c.r.NativePostgreSQL() {
		return "", nil, nil, nil
	}
	if hint == nil {
		if min.Len() != 0 || max.Len() != 0 {
			return "", nil, nil, backends.ErrIndexBoundsHintRequired
		}
		return automaticSparsePredicate(c.dbName, indexes, filter), nil, nil, nil
	}

	var match *metadata.IndexInfo
	for i := range indexes {
		index := &indexes[i]
		if index.Hidden || !btreeHintMatches(hint, index) {
			continue
		}
		if match != nil {
			return "", nil, nil, backends.ErrIndexHintAmbiguous
		}
		match = index
	}
	if match == nil {
		return "", nil, nil, backends.ErrIndexHintNotFound
	}
	if match.HasText() || (match.PartialFilterExpression != nil && match.Collation == nil) ||
		slices.ContainsFunc(match.Key, func(key metadata.IndexKeyPair) bool {
			return key.Plane2D || key.Sphere2D
		}) {
		return "", nil, nil, fmt.Errorf("%w: %q", backends.ErrIndexHintUnsupported, match.Name)
	}
	bounds, err := indexcollation.Bounds(match.BackendInfo(), min, max, ordered)
	if err != nil {
		return "", nil, nil, err
	}
	if match.Sparse {
		bounds.SetSparse()
		return metadata.SparsePredicate(c.dbName, *match), bounds, match, nil
	}
	return "", bounds, match, nil
}

func automaticSparsePredicate(schema string, indexes metadata.Indexes, filter *types.Document) string {
	if filter.Len() == 0 {
		return ""
	}
	var best *metadata.IndexInfo
	for i := range indexes {
		index := &indexes[i]
		if index.Hidden || index.Collation != nil || !index.Sparse || best != nil && len(index.Key) >= len(best.Key) {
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
		return ""
	}
	return metadata.SparsePredicate(schema, *best)
}

func btreeHintMatches(hint any, index *metadata.IndexInfo) bool {
	switch hint := hint.(type) {
	case string:
		return hint == index.Name
	case *types.Document:
		if hint.Len() != len(index.Key) {
			return false
		}
		for i, field := range hint.Keys() {
			key := index.Key[i]
			if key.Field != field || key.Plane2D || key.Sphere2D {
				return false
			}
			var dir any = int32(1)
			switch {
			case key.Hashed:
				dir = "hashed"
			case key.Text:
				dir = "text"
			case key.Descending:
				dir = int32(-1)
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

func appendIndexPredicate(where, predicate string) string {
	if predicate == "" {
		return where
	}
	if where == "" {
		return " WHERE " + predicate
	}
	return where + " AND " + predicate
}
