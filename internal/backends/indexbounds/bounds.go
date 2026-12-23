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

// Package indexbounds applies BSON B-tree bounds to SQL index candidates.
package indexbounds

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// NewComputed orders sparse, handler-generated tuples with the same
// comparison and spill machinery as ordinary index keys.
func NewComputed(keys []backends.IndexKeyPair, extract func(*types.Document) ([]any, error)) *Bounds {
	return &Bounds{keys: keys, extract: extract}
}

// Bounds is an inclusive lower and exclusive upper interval in BSON index-key order.
type Bounds struct {
	member    func(*types.Document) (bool, error)
	keyFilter func([]any) bool
	transform func(any) any
	extract   func(*types.Document) ([]any, error)
	keys      []backends.IndexKeyPair
	paths     [][]string
	min, max  []any
	sparse    bool
	hashed    bool
}

// New validates the interval for the selected index. An empty interval
// specification returns nil unless index-key ordering is requested.
func New(keys []backends.IndexKeyPair, min, max *types.Document, ordered bool) (*Bounds, error) {
	return NewWithTransform(keys, min, max, ordered, nil)
}

// NewWithTransform uses the same comparison keys for endpoints and expanded
// index tuples. The source documents and user-supplied bounds stay intact.
func NewWithTransform(keys []backends.IndexKeyPair, min, max *types.Document, ordered bool, transform func(any) any) (*Bounds, error) {
	if !ordered && min.Len() == 0 && max.Len() == 0 {
		return nil, nil
	}
	b := &Bounds{keys: keys, transform: transform}
	fields := make([]string, len(keys))
	for i, k := range keys {
		fields[i] = k.Field
		b.hashed = b.hashed || k.Hashed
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
			values[j] = b.comparisonKey(must.NotFail(bound.Get(field)))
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

// SetSparse restricts bounds and ordering to keys present in a sparse index.
func (b *Bounds) SetSparse() {
	if b != nil {
		b.sparse = true
	}
}

// HasSparseKey reports whether any compound key branch contributes an index entry.
func HasSparseKey(doc *types.Document, paths [][]string) (bool, error) {
	b := Bounds{sparse: true}
	key, err := b.matchingKey(indexPaths(doc, paths), false, false)
	return key != nil, err
}

// LeadingRange returns the ascending, inclusive candidate interval for the
// leading key when the request supplied both endpoints. A physical seek
// using this interval still needs the exact residual bound check.
func (b *Bounds) LeadingRange() (field string, lower, upper any, ok bool) {
	field, lower, upper, ok = b.LeadingInterval()
	return field, lower, upper, ok && lower != nil && upper != nil
}

// LeadingInterval returns the ascending candidate interval. A nil endpoint
// is unbounded, distinct from an explicit BSON null.
func (b *Bounds) LeadingInterval() (field string, lower, upper any, ok bool) {
	if b == nil || b.transform != nil || (b.min == nil && b.max == nil) || b.keys[0].Hashed {
		return "", nil, nil, false
	}
	if b.min != nil {
		lower = b.min[0]
	}
	if b.max != nil {
		upper = b.max[0]
	}
	if b.keys[0].Descending {
		lower, upper = upper, lower
	}
	// Symbols and strings share both BSON comparison order and the
	// serialized string representation. Normalize only the seek endpoints
	// so the residual comparison still sees the original BSON types.
	if symbol, ok := lower.(types.Symbol); ok {
		lower = string(symbol)
	}
	if symbol, ok := upper.(types.Symbol); ok {
		upper = string(symbol)
	}
	return b.keys[0].Field, lower, upper, true
}

type emptyArrayIndexKey struct{}

func (b *Bounds) compare(key, bound []any) types.CompareResult {
	for i, v := range key {
		c := compareBoundsValues(v, bound[i])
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

// An empty terminal array generates a BSON undefined index key.
// The marker remains distinct in the serialized keys for existing indexes.
func compareBoundsValues(a, b any) types.CompareResult {
	if _, empty := a.(emptyArrayIndexKey); empty {
		a = types.UndefinedType{}
	}
	if _, empty := b.(emptyArrayIndexKey); empty {
		b = types.UndefinedType{}
	}
	return types.CompareForAggregation(a, b)
}

type indexPathValue struct {
	value     any
	remaining []string
	expanded  bool
	missing   bool
}

// VisitFieldKeys visits the BSON keys of one ordinary index field,
// including null for missing paths and undefined for empty arrays.
func VisitFieldKeys(doc *types.Document, field string, visit func(any) error) error {
	paths := []indexPathValue{{value: doc, remaining: strings.Split(field, ".")}}
	_, err := new(Bounds).walkKeys(paths, false, false, func(key []any) error {
		if _, empty := key[0].(emptyArrayIndexKey); empty {
			return visit(types.UndefinedType{})
		}
		return visit(key[0])
	})
	return err
}

// ValidateCompoundPaths checks every reachable key branch without retaining keys.
func ValidateCompoundPaths(doc *types.Document, paths [][]string) error {
	b := new(Bounds)
	_, err := b.matchingKey(indexPaths(doc, paths), true, true)
	return err
}

var errExpiredDateKey = errors.New("found expired date index key")

// HasExpiredDateKey reports whether a single-field index receives a BSON date
// at or before cutoff, including dates contributed by multikey indexing.
func HasExpiredDateKey(doc *types.Document, path types.Path, cutoff time.Time) (bool, error) {
	b := new(Bounds)
	paths := []indexPathValue{{value: doc, remaining: path.Slice()}}
	_, err := b.walkKeys(paths, false, false, func(values []any) error {
		if date, ok := values[0].(time.Time); ok && !date.After(cutoff) {
			return errExpiredDateKey
		}
		return nil
	})
	if errors.Is(err, errExpiredDateKey) {
		return true, nil
	}
	return false, err
}

func indexPaths(doc *types.Document, paths [][]string) []indexPathValue {
	values := make([]indexPathValue, len(paths))
	for i, path := range paths {
		values[i] = indexPathValue{value: doc, remaining: path}
	}
	return values
}

// matchingKey finds an in-range compound key. Paths traversing the same array
// consume the same element before continuing with their individual suffixes.
func (b *Bounds) matchingKey(paths []indexPathValue, firstInOrder, validateOnly bool) ([]any, error) {
	return b.walkKeys(paths, firstInOrder, validateOnly, nil)
}

func (b *Bounds) walkKeys(paths []indexPathValue, firstInOrder, validateOnly bool, visit func([]any) error) ([]any, error) {
	var array *types.Array
	members := make([]int, 0, len(paths))
	for i, p := range paths {
		for {
			if a, ok := p.value.(*types.Array); ok && !p.expanded {
				if array != nil && array != a {
					return nil, backends.ErrParallelIndexArrays
				}
				array = a
				if selected, ok, err := selectIndexPosition(a, p.remaining); err != nil {
					return nil, err
				} else if ok {
					p = selected
					break
				}
				members = append(members, i)
				break
			}
			if len(p.remaining) == 0 {
				break
			}
			doc, ok := p.value.(*types.Document)
			if !ok {
				p = indexPathValue{value: types.Null, missing: true}
				break
			}
			v, err := doc.Get(p.remaining[0])
			if err != nil {
				p = indexPathValue{value: types.Null, missing: true}
				break
			}
			p = indexPathValue{value: v, remaining: p.remaining[1:]}
		}
		paths[i] = p
	}
	if array != nil && len(members) == 0 {
		return b.walkKeys(paths, firstInOrder, validateOnly, visit)
	}
	if array == nil {
		if validateOnly || b.sparse && !slices.ContainsFunc(paths, func(p indexPathValue) bool { return !p.missing }) {
			return nil, nil
		}
		key := make([]any, len(paths))
		for i, p := range paths {
			key[i] = b.comparisonKey(p.value)
		}
		if b.keyFilter != nil && !b.keyFilter(key) {
			return nil, nil
		}
		if visit != nil {
			return nil, visit(key)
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
				p.missing = true
			default:
				p.value = emptyArrayIndexKey{}
			}
			p.expanded = true
		}
		key, err := b.walkKeys(next, firstInOrder, validateOnly, visit)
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

// selectIndexPosition treats a component as a position only if it names
// an existing BSON array slot. Otherwise a child document can supply that
// literal field name, just as for a nonnumeric component.
func selectIndexPosition(array *types.Array, path []string) (indexPathValue, bool, error) {
	if len(path) == 0 {
		return indexPathValue{}, false, nil
	}
	selected, ok, err := backends.SelectNumericIndexPosition(array, path[0])
	if !ok || err != nil {
		return indexPathValue{}, false, err
	}
	remaining := path[1:]
	if nested, ok := selected.(*types.Array); ok && len(remaining) == 0 && nested.Len() == 0 {
		selected = emptyArrayIndexKey{}
	}
	return indexPathValue{value: selected, remaining: remaining, expanded: len(remaining) == 0}, true, nil
}

// Wrap applies the bounds to candidate documents from the SQL index scan.
func (b *Bounds) Wrap(ctx context.Context, source types.DocumentsIterator, ordered bool) types.DocumentsIterator {
	if b == nil {
		return source
	}
	matches, _ := ctx.Value(predicateContextKey{}).(KeyPredicate)
	bounded := &boundedIndexIterator{DocumentsIterator: source, bounds: b, matches: matches}
	if !ordered {
		return bounded
	}
	return &orderedBoundsIterator{source: bounded, ctx: ctx, memoryLimit: boundsSortMemoryLimit}
}

// documentKey selects a concrete key in the interval. Hashed indexes
// reject array paths, so each document contributes exactly one tuple.
func (b *Bounds) documentKey(doc *types.Document, firstInOrder bool) ([]any, error) {
	if b.extract != nil {
		return b.extract(doc)
	}
	if !b.hashed {
		return b.matchingKey(indexPaths(doc, b.paths), firstInOrder, false)
	}

	values := make([]any, len(b.keys))
	for i, key := range b.keys {
		value, err := backends.HashedIndexPathValue(doc, b.paths[i])
		if err != nil {
			return nil, err
		}
		if key.Hashed {
			value, err = bson.HashedIndexKey(value)
			if err != nil {
				return nil, err
			}
		} else if value == nil {
			value = types.Null
		}
		values[i] = value
	}
	if b.min != nil && b.compare(values, b.min) < 0 || b.max != nil && b.compare(values, b.max) >= 0 {
		return nil, nil
	}
	return values, nil
}

type boundedIndexIterator struct {
	types.DocumentsIterator
	bounds  *Bounds
	matches KeyPredicate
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
		if it.bounds.member != nil {
			ok, err := it.bounds.member(doc)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				continue
			}
		}
		var key []any
		if firstInOrder && it.matches != nil {
			key, err = it.bounds.preferredKey(doc, false, it.matches.For(doc))
		} else {
			key, err = it.bounds.documentKey(doc, firstInOrder)
		}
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
// interval. The SQL indexes order serialized values and cannot supply
// the BSON order of those keys.
type orderedBoundsIterator struct {
	mu          sync.Mutex
	source      *boundedIndexIterator
	ctx         context.Context
	rows        []boundedIndexRow
	spill       *boundsSortSpill
	memoryLimit int64
}

func (it *orderedBoundsIterator) Next() (struct{}, *types.Document, error) {
	it.mu.Lock()
	defer it.mu.Unlock()

	if it.source != nil {
		err := it.load()
		it.source.Close()
		it.source = nil
		if err != nil {
			it.clear()
			return struct{}{}, nil, err
		}
	}
	if it.spill == nil && len(it.rows) == 0 {
		return struct{}{}, nil, iterator.ErrIteratorDone
	}
	if err := context.Cause(it.ctx); err != nil {
		it.clear()
		return struct{}{}, nil, err
	}
	if it.spill != nil {
		doc, err := it.spill.next()
		if err != nil {
			it.clear()
		}
		return struct{}{}, doc, err
	}
	doc := it.rows[0].doc
	it.rows[0] = boundedIndexRow{}
	it.rows = it.rows[1:]
	return struct{}{}, doc, nil
}

func (it *orderedBoundsIterator) load() error {
	var bytes int64
	for {
		doc, key, err := it.source.nextMatch(true)
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return err
		}
		row := boundedIndexRow{doc: doc, key: key}
		if it.spill == nil {
			bytes += bson.DocumentSize(doc) + 128 + int64(len(key))*16
			if bytes <= it.memoryLimit {
				it.rows = append(it.rows, row)
				continue
			}
			it.spill, err = newBoundsSortSpill(it.ctx, it.source.bounds)
			if err != nil {
				return err
			}
			for _, prior := range it.rows {
				if err = it.spill.add(it.ctx, prior); err != nil {
					return err
				}
			}
			it.rows = nil
		}
		if err = it.spill.add(it.ctx, row); err != nil {
			return err
		}
	}
	if it.spill != nil {
		return it.spill.finish(it.ctx)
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
	it.clear()
}

func (it *orderedBoundsIterator) clear() {
	it.rows = nil
	if it.spill != nil {
		it.spill.close()
		it.spill = nil
	}
}

type predicateContextKey struct{}

// KeyPredicate selects tuple bounds once per document before array expansion.
type KeyPredicate func(*types.Document) func([]any) bool

// For returns the unbounded predicate for a scan without key conditions.
func (p KeyPredicate) For(doc *types.Document) func([]any) bool {
	if p == nil {
		return nil
	}
	return p(doc)
}

// WithKeyPredicate lets ordered scans use the same matching tuple as the
// projection. Document filtering remains the responsibility of the caller.
func WithKeyPredicate(ctx context.Context, matches KeyPredicate) context.Context {
	return context.WithValue(ctx, predicateContextKey{}, matches)
}

func predicateValues(key []any) []any {
	values := key
	copied := false
	for i, v := range key {
		if _, empty := v.(emptyArrayIndexKey); empty {
			if !copied {
				copied = true
				values = slices.Clone(key)
			}
			values[i] = types.UndefinedType{}
		}
	}
	return values
}

// TrialKeyCount counts distinct keys for one matching document. Compact
// repeated array entries in memory and spill large sets of distinct keys.
func (b *Bounds) TrialKeyCount(ctx context.Context, doc *types.Document, matches func([]any) bool) (int, error) {
	n, err := b.DistinctKeyCount(ctx, doc, matches)
	if err != nil {
		return 0, err
	}
	return max(1, n), nil
}

// DistinctKeyCount counts logical entries in the requested interval, including
// zero for a storage candidate outside the BSON predicate.
func (b *Bounds) DistinctKeyCount(ctx context.Context, doc *types.Document, matches func([]any) bool) (int, error) {
	if b.hashed && (b.min != nil || b.max != nil) {
		// SQL can widen the interval to whole buckets. Recheck the
		// complete tuple, including ordinary prefix and suffix fields.
		key, err := b.documentKey(doc, false)
		if err != nil || key == nil {
			return 0, err
		}
		return 1, nil
	}
	if b.hashed || b.extract != nil {
		return 1, nil
	}
	const batchSize = 4096
	var keys [][]any
	var spill *boundsSortSpill
	defer func() {
		if spill != nil {
			spill.close()
		}
	}()
	compact := func() {
		slices.SortFunc(keys, func(a, c []any) int { return int(b.compare(a, c)) })
		keys = slices.CompactFunc(keys, func(a, c []any) bool { return b.compare(a, c) == types.Equal })
	}
	flush := func() error {
		compact()
		// Avoid spilling arrays with many repeated entries.
		if spill == nil && len(keys) < batchSize/2 {
			return nil
		}
		if spill == nil {
			var err error
			spill, err = newBoundsSortSpill(ctx, b)
			if err != nil {
				return err
			}
		}
		for _, k := range keys {
			if err := spill.addTrialKey(ctx, k); err != nil {
				return err
			}
		}
		clear(keys)
		keys = keys[:0]
		return nil
	}
	visited := 0
	_, err := b.walkKeys(indexPaths(doc, b.paths), false, false, func(key []any) error {
		if visited%128 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		visited++
		if b.min != nil && b.compare(key, b.min) < 0 || b.max != nil && b.compare(key, b.max) >= 0 {
			return nil
		}
		if matches != nil && !matches(predicateValues(key)) {
			return nil
		}
		if len(keys) == batchSize {
			if err := flush(); err != nil {
				return err
			}
		}
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return 0, err
	}
	if spill == nil {
		if len(keys) < 2 {
			return len(keys), nil
		}
		compact()
		return len(keys), nil
	}
	if err := flush(); err != nil {
		return 0, err
	}
	return spill.distinctTrialKeys(ctx)
}

func (b *Bounds) preferredKey(doc *types.Document, reverse bool, matches func([]any) bool) ([]any, error) {
	if b.hashed || matches == nil && !reverse {
		return b.documentKey(doc, true)
	}
	var best []any
	preferred := false
	_, err := b.walkKeys(indexPaths(doc, b.paths), false, false, func(key []any) error {
		if b.min != nil && b.compare(key, b.min) < 0 || b.max != nil && b.compare(key, b.max) >= 0 {
			return nil
		}
		match := false
		if matches != nil {
			match = matches(predicateValues(key))

		}
		if best != nil && match == preferred {
			cmp := b.compare(key, best)
			if reverse && cmp <= 0 || !reverse && cmp >= 0 {
				return nil
			}
		}
		if best == nil || match || !preferred {
			best, preferred = key, match
		}
		return nil
	})
	return best, err
}

// ProjectionKey returns the first tuple within the scan bounds.
func (b *Bounds) ProjectionKey(doc *types.Document, reverse bool, matches func([]any) bool) (*types.Document, error) {
	best, err := b.preferredKey(doc, reverse, matches)
	if err != nil || best == nil {
		return nil, err
	}
	out := types.MakeDocument(len(best))
	for i, v := range best {
		if _, empty := v.(emptyArrayIndexKey); empty {
			v = types.UndefinedType{}
		}
		out.Set(b.keys[i].Field, v)
	}
	return out, nil
}

func (b *Bounds) comparisonKey(v any) any {
	if b.transform == nil {
		return v
	}
	switch v.(type) {
	case *types.Document, *types.Array:
		v = types.CopyValue(v)
	}
	return b.transform(v)
}

// SetKeyFilter restricts a locale scan to matching index tuples. Comparison
// keys have already been transformed using the selected index's collation.
func (b *Bounds) SetKeyFilter(matches func([]any) bool) {
	if b != nil && b.transform != nil {
		b.keyFilter = matches
	}
}

// SetMembership checks the partial predicate before expanding index keys
// when the storage engine returns a superset of the index entries.
func (b *Bounds) SetMembership(member func(*types.Document) (bool, error)) { b.member = member }
