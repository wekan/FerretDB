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

package metadata

import (
	"sort"

	"github.com/FerretDB/FerretDB/internal/backends"
)

// BackendIndexes converts and sorts the collection indexes for callers.
func (indexes Indexes) BackendIndexes() []backends.IndexInfo {
	public := make([]backends.IndexInfo, len(indexes))
	for i, index := range indexes {
		public[i] = index.BackendInfo()
	}
	sort.Slice(public, func(i, j int) bool { return public[i].Name < public[j].Name })
	return public
}

// BackendInfo returns the public index metadata.
func (index IndexInfo) BackendInfo() backends.IndexInfo {
	result := backends.IndexInfo{
		Name:                    index.Name,
		TextOptions:             index.TextOptions,
		ExpireAfterSeconds:      index.ExpireAfterSeconds,
		Hidden:                  index.Hidden,
		Collation:               index.Collation,
		PartialFilterExpression: index.PartialFilterExpression,
		Sphere2DIndexVersion:    index.Sphere2DIndexVersion,
		SphereLevels:            index.SphereLevels,
		Plane2DOptions:          index.Plane2DOptions,
		Unique:                  index.Unique,
		PrepareUnique:           index.PrepareUnique,
		Sparse:                  index.Sparse,
		Key:                     make([]backends.IndexKeyPair, len(index.Key)),
	}

	for j, key := range index.Key {
		result.Key[j] = backends.IndexKeyPair{
			Field:      key.Field,
			Descending: key.Descending,
			Sphere2D:   key.Sphere2D,
			Plane2D:    key.Plane2D,
			Hashed:     key.Hashed,
			Text:       key.Text,
		}
	}

	return result
}
