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
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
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
		_, leftEmpty := v.(emptyArrayIndexKey)
		_, rightEmpty := bound[i].(emptyArrayIndexKey)
		var c types.CompareResult
		switch {
		case leftEmpty && rightEmpty:
		case leftEmpty:
			c = types.Less
		case rightEmpty:
			c = types.Greater
		default:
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

// matchingKey finds an in-range compound key. Paths traversing the same array
// consume the same element before continuing with their individual suffixes.
func (b *indexBounds) matchingKey(paths []indexPathValue, firstInOrder bool) ([]any, error) {
	var array *types.Array
	members := make([]int, 0, len(paths))
	for i, p := range paths {
		for {
			if a, ok := p.value.(*types.Array); ok && !p.expanded {
				if array != nil && array != a {
					return nil, backends.ErrIndexHintUnsupported
				}
				if len(p.remaining) != 0 {
					if _, err := strconv.Atoi(p.remaining[0]); err == nil {
						return nil, backends.ErrIndexHintUnsupported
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
		if (b.min == nil || b.compare(key, b.min) >= 0) && (b.max == nil || b.compare(key, b.max) < 0) {
			return key, nil
		}
		return nil, nil
	}

	var first []any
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
		key, err := b.matchingKey(next, firstInOrder)
		if err != nil {
			return nil, err
		}
		if key != nil {
			if !firstInOrder {
				return key, nil
			}
			if first == nil || b.compare(key, first) < 0 {
				first = key
			}
		}
	}
	return first, nil
}

type boundedIndexIterator struct {
	types.DocumentsIterator
	bounds *indexBounds
}

func (it *boundedIndexIterator) Next() (struct{}, *types.Document, error) {
	doc, _, err := it.nextMatch(false)
	return struct{}{}, doc, err
}

func (it *boundedIndexIterator) nextMatch(firstInOrder bool) (*types.Document, []any, error) {
	for {
		_, doc, err := it.DocumentsIterator.Next()
		if err != nil {
			return nil, nil, err
		}
		paths := make([]indexPathValue, len(it.bounds.paths))
		for i, path := range it.bounds.paths {
			paths[i] = indexPathValue{value: doc, remaining: path}
		}
		key, err := it.bounds.matchingKey(paths, firstInOrder)
		if err != nil {
			return nil, nil, err
		}
		if key != nil {
			return doc, key, nil
		}
	}
}

type boundedIndexRow struct {
	doc *types.Document
	key []any
}

// orderedBoundsIterator orders documents by their first key inside the scan
// interval. The SQLite expression index orders serialized values and cannot
// supply the BSON order of those keys.
type orderedBoundsIterator struct {
	mu     sync.Mutex
	source *boundedIndexIterator
	ctx    context.Context
	rows   []boundedIndexRow
}

func (it *orderedBoundsIterator) Next() (struct{}, *types.Document, error) {
	it.mu.Lock()
	defer it.mu.Unlock()

	if it.source != nil {
		err := it.load()
		it.source.Close()
		it.source = nil
		if err != nil {
			it.rows = nil
			return struct{}{}, nil, err
		}
	}
	if len(it.rows) == 0 {
		return struct{}{}, nil, iterator.ErrIteratorDone
	}
	if err := context.Cause(it.ctx); err != nil {
		it.rows = nil
		return struct{}{}, nil, err
	}
	doc := it.rows[0].doc
	it.rows[0] = boundedIndexRow{}
	it.rows = it.rows[1:]
	return struct{}{}, doc, nil
}

func (it *orderedBoundsIterator) load() error {
	for {
		doc, key, err := it.source.nextMatch(true)
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return err
		}
		it.rows = append(it.rows, boundedIndexRow{doc: doc, key: key})
	}
	slices.SortStableFunc(it.rows, func(a, b boundedIndexRow) int {
		return int(it.source.bounds.compare(a.key, b.key))
	})
	return context.Cause(it.ctx)
}

func (it *orderedBoundsIterator) Close() {
	it.mu.Lock()
	defer it.mu.Unlock()
	if it.source != nil {
		it.source.Close()
		it.source = nil
	}
	it.rows = nil
}
