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

package sqlite

import (
	"fmt"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// resolveIndexHint looks up a MongoDB hint in the same catalog used for the query.
// SQLite index names are derived from that catalog rather than the client input.
func resolveIndexHint(collection *metadata.Collection, hint any, min, max *types.Document, ordered bool) (string, string, *indexbounds.Bounds, error) {
	if hint == nil {
		if min.Len() != 0 || max.Len() != 0 {
			return "", "", nil, backends.ErrIndexBoundsHintRequired
		}
		return "", "", nil, nil
	}
	var match *metadata.IndexInfo
	for _, index := range collection.Settings.Indexes {
		if index.Hidden || !indexHintMatches(index, hint) {
			continue
		}
		if match != nil {
			return "", "", nil, backends.ErrIndexHintAmbiguous
		}
		match = &index
	}
	if match == nil {
		return "", "", nil, backends.ErrIndexHintNotFound
	}

	partial := metadata.PartialBTreePredicate(*match)
	if match.TimeSeriesTTL || match.TextOptions != nil ||
		(len(match.PartialFilterExpression) != 0 && partial == "") ||
		slices.ContainsFunc(match.Key, func(key metadata.IndexKeyPair) bool {
			return key.Text || key.Sphere2D || key.Plane2D
		}) {
		return "", "", nil, fmt.Errorf("%w: %q", backends.ErrIndexHintUnsupported, match.Name)
	}
	info, err := match.BackendInfo()
	if err != nil {
		return "", "", nil, err
	}
	// The SQL predicate below already enforces membership, even when
	// projection decoding omits fields referenced by the partial filter.
	info.PartialFilterExpression = nil
	bounds, err := indexcollation.Bounds(info, min, max, ordered)
	if err != nil {
		return "", "", nil, err
	}
	if match.Sparse {
		bounds.SetSparse()
	}
	predicate := metadata.SparsePredicate(*match)
	if len(match.PartialFilterExpression) != 0 {
		predicate = partial
	}
	return collection.TableName + "_" + match.Name, predicate, bounds, nil
}

func indexHintMatches(index metadata.IndexInfo, hint any) bool {
	switch hint := hint.(type) {
	case string:
		return index.Name == hint
	case *types.Document:
		if len(index.Key) != hint.Len() {
			return false
		}
		for i, field := range hint.Keys() {
			key := index.Key[i]
			if key.Field != field {
				return false
			}
			var expected any = int32(1)
			switch {
			case key.Hashed:
				expected = "hashed"
			case key.Text:
				expected = "text"
			case key.Sphere2D:
				expected = "2dsphere"
			case key.Plane2D:
				expected = "2d"
			case key.Descending:
				expected = int32(-1)
			}
			if types.CompareForAggregation(must.NotFail(hint.Get(field)), expected) != types.Equal {
				return false
			}
		}
		return true
	default:
		return false
	}
}
