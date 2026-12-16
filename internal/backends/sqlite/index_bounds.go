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
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type indexBounds struct {
	keys     []metadata.IndexKeyPair
	paths    [][]string
	min, max []any
}

func newIndexBounds(keys []metadata.IndexKeyPair, min, max *types.Document) (*indexBounds, error) {
	if min.Len() == 0 && max.Len() == 0 {
		return nil, nil
	}
	b := &indexBounds{keys: keys}
	fields := make([]string, len(keys))
	for i, k := range keys {
		fields[i] = k.Field
		b.paths = append(b.paths, strings.Split(k.Field, "."))
	}
	for i, bound := range []*types.Document{min, max} {
		if bound.Len() == 0 {
			continue
		}
		if !slices.Equal(bound.Keys(), fields) {
			return nil, backends.ErrIndexBoundsFields
		}
		values := make([]any, len(fields))
		for j, field := range fields {
			values[j] = must.NotFail(bound.Get(field))
		}
		if i == 0 {
			b.min = values
		} else {
			b.max = values
		}
	}
	if b.min != nil && b.max != nil && b.compare(b.min, b.max) >= 0 {
		return nil, backends.ErrIndexBoundsOrder
	}
	return b, nil
}

type emptyArrayIndexKey struct{}

func (b *indexBounds) compare(key, bound []any) types.CompareResult {
	for i, v := range key {
		// An empty terminal array generates an undefined index key, which
		// sorts before all BSON values currently supported by the wire codec.
		c := types.Less
		if _, empty := v.(emptyArrayIndexKey); !empty {
			c = types.CompareForAggregation(v, bound[i])
		}
		if c == types.Equal {
			continue
		}
		if b.keys[i].Descending {
			return -c
		}
		return c
	}
	return types.Equal
}

type indexPathValue struct {
	value     any
	remaining []string
	expanded  bool
}

// contains tests correlated compound keys. Paths traversing the same array
// consume the same element before continuing with their individual suffixes.
func (b *indexBounds) contains(paths []indexPathValue) (bool, error) {
	var array *types.Array
	members := make([]int, 0, len(paths))
	for i, p := range paths {
		for {
			if a, ok := p.value.(*types.Array); ok && !p.expanded {
				if array != nil && array != a {
					return false, backends.ErrIndexHintUnsupported
				}
				if len(p.remaining) != 0 {
					if _, err := strconv.Atoi(p.remaining[0]); err == nil {
						return false, backends.ErrIndexHintUnsupported
					}
				}
				array = a
				members = append(members, i)
				break
			}
			if len(p.remaining) == 0 {
				break
			}
			doc, ok := p.value.(*types.Document)
			if !ok {
				p = indexPathValue{value: types.Null}
				break
			}
			v, err := doc.Get(p.remaining[0])
			if err != nil {
				p = indexPathValue{value: types.Null}
				break
			}
			p = indexPathValue{value: v, remaining: p.remaining[1:]}
		}
		paths[i] = p
	}
	if array == nil {
		key := make([]any, len(paths))
		for i, p := range paths {
			key[i] = p.value
		}
		return (b.min == nil || b.compare(key, b.min) >= 0) && (b.max == nil || b.compare(key, b.max) < 0), nil
	}

	next := slices.Clone(paths)
	for j := 0; j < max(array.Len(), 1); j++ {
		copy(next, paths)
		for _, i := range members {
			p := &next[i]
			switch {
			case array.Len() > 0:
				p.value = must.NotFail(array.Get(j))
			case len(p.remaining) > 0:
				p.value = types.Null
			default:
				p.value = emptyArrayIndexKey{}
			}
			p.expanded = true
		}
		match, err := b.contains(next)
		if match || err != nil {
			return match, err
		}
	}
	return false, nil
}

type boundedIndexIterator struct {
	types.DocumentsIterator
	bounds *indexBounds
}

func (it *boundedIndexIterator) Next() (struct{}, *types.Document, error) {
	for {
		key, doc, err := it.DocumentsIterator.Next()
		if err != nil {
			return key, nil, err
		}
		paths := make([]indexPathValue, len(it.bounds.paths))
		for i, path := range it.bounds.paths {
			paths[i] = indexPathValue{value: doc, remaining: path}
		}
		match, err := it.bounds.contains(paths)
		if err != nil {
			return key, nil, err
		}
		if match {
			return key, doc, nil
		}
	}
}
