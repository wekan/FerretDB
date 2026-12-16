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

	// A regular SQLite B-tree contains every row. Special indexes and options
	// can require different candidate sets or key semantics.
	if match.TimeSeriesTTL || match.TextOptions != nil || len(match.Collation) != 0 ||
		len(match.PartialFilterExpression) != 0 || slices.ContainsFunc(match.Key, func(key metadata.IndexKeyPair) bool {
		return key.Text || key.Sphere2D || key.Plane2D
	}) {
		return "", "", nil, fmt.Errorf("%w: %q", backends.ErrIndexHintUnsupported, match.Name)
	}
	if slices.ContainsFunc(match.Key, func(key metadata.IndexKeyPair) bool { return key.Hashed }) {
		if min.Len() != 0 || max.Len() != 0 {
			return "", "", nil, fmt.Errorf("%w: %q", backends.ErrIndexHintUnsupported, match.Name)
		}
		return collection.TableName + "_" + match.Name, "", nil, nil
	}
	var keys []backends.IndexKeyPair
	for _, key := range match.Key {
		keys = append(keys, backends.IndexKeyPair{Field: key.Field, Descending: key.Descending})
	}
	bounds, err := indexbounds.New(keys, min, max, ordered)
	if err != nil {
		return "", "", nil, err
	}
	if match.Sparse {
		bounds.SetSparse()
	}
	return collection.TableName + "_" + match.Name, metadata.SparsePredicate(*match), bounds, nil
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
