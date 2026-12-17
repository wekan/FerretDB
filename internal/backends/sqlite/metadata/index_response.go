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
	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"sort"
)

// BackendIndexes converts and sorts the collection indexes for callers.
func (s Settings) BackendIndexes() ([]backends.IndexInfo, error) {
	indexes := make([]backends.IndexInfo, len(s.Indexes))
	for i, index := range s.Indexes {
		info, err := index.BackendInfo()
		if err != nil {
			return nil, err
		}
		indexes[i] = info
	}
	sort.Slice(indexes, func(i, j int) bool { return indexes[i].Name < indexes[j].Name })
	return indexes, nil
}

// BackendInfo returns the public index metadata.
func (index IndexInfo) BackendInfo() (backends.IndexInfo, error) {
	result := backends.IndexInfo{
		Name:                 index.Name,
		Unique:               index.Unique,
		PrepareUnique:        index.PrepareUnique,
		Sparse:               index.Sparse,
		ExpireAfterSeconds:   index.ExpireAfterSeconds,
		Hidden:               index.Hidden,
		Sphere2DIndexVersion: index.Sphere2DIndexVersion,
		SphereLevels:         index.SphereLevels,
		Plane2DOptions:       index.Plane2DOptions,
		Key:                  make([]backends.IndexKeyPair, len(index.Key)),
	}

	if index.TextOptions != nil {
		result.TextOptions = &backends.TextIndexOptions{
			Weights:          index.TextOptions.Weights,
			DefaultLanguage:  index.TextOptions.DefaultLanguage,
			LanguageOverride: index.TextOptions.LanguageOverride,
			TextIndexVersion: index.TextOptions.TextIndexVersion,
		}
	}

	if index.Collation != nil {
		collation, err := sjson.Unmarshal(index.Collation)
		if err != nil {
			return backends.IndexInfo{}, lazyerrors.Error(err)
		}

		result.Collation = collation
	}

	if index.PartialFilterExpression != nil {
		filter, err := sjson.Unmarshal(index.PartialFilterExpression)
		if err != nil {
			return backends.IndexInfo{}, lazyerrors.Error(err)
		}

		result.PartialFilterExpression = filter
	}

	for j, key := range index.Key {
		result.Key[j] = backends.IndexKeyPair{
			Field:      key.Field,
			Descending: key.Descending,
			Text:       key.Text,
			Sphere2D:   key.Sphere2D,
			Plane2D:    key.Plane2D,
			Hashed:     key.Hashed,
		}
	}

	return result, nil
}
