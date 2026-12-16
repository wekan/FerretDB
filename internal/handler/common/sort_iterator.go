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

package common

import (
	"container/heap"
	"context"
	"errors"
	"math"
	"time"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// sortLimitInitialCapacity keeps an effectively unlimited wire-protocol limit
// from becoming a multi-gigabyte allocation before the first document is read.
// The slice still grows normally when the result set actually contains more.
const sortLimitInitialCapacity int64 = 1024

// SortIterator returns an iterator of sorted documents.
// It will be added to the given closer.
//
// Since sorting iterator is impossible, this function fully consumes and closes the underlying iterator,
// sorts documents in memory and returns a new iterator over the sorted slice.
func SortIterator(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, sort *types.Document) (types.DocumentsIterator, error) { //nolint:lll // for readability
	// don't consume all documents if there is no sort
	if sort.Len() == 0 {
		return iter, nil
	}

	docs, err := iterator.ConsumeValues(iterator.WithContext(ctx, iter))
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if err = SortDocuments(ctx, docs, sort); err != nil {
		return nil, lazyerrors.Error(err)
	}

	res := iterator.Values(iterator.ForSlice(docs))
	closer.Add(res)

	return res, nil
}

// SortLimitIterator returns the first keep documents in MongoDB sort order.
// It retains at most keep documents while consuming the filtered stream.
func SortLimitIterator(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, sortDoc *types.Document, keep int64) (types.DocumentsIterator, error) { //nolint:lll // arguments document the iterator pipeline
	if sortDoc.Len() == 0 || keep <= 0 {
		return SortIterator(ctx, iter, closer, sortDoc)
	}

	spec, err := newContextDocumentSort(ctx, sortDoc)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	capacity := min(keep, sortLimitInitialCapacity)
	h := &documentsMaxHeap{spec: spec, rows: make([]keyedDocument, 0, capacity)}
	heap.Init(h)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, nextErr := iter.Next()
		if nextErr != nil {
			if errors.Is(nextErr, iterator.ErrIteratorDone) {
				break
			}
			return nil, lazyerrors.Error(nextErr)
		}
		key, err := spec.Key(doc)
		if err != nil {
			return nil, err
		}
		row := keyedDocument{doc: doc, key: key}
		if int64(h.Len()) < keep {
			heap.Push(h, row)
		} else if spec.Compare(key, h.rows[0].key) < 0 {
			h.rows[0] = row
			heap.Fix(h, 0)
		}
	}

	sortKeyedDocuments(ctx, h.rows, spec)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	docs := make([]*types.Document, len(h.rows))
	for i, row := range h.rows {
		docs[i] = row.doc
	}
	res := iterator.Values(iterator.ForSlice(docs))
	closer.Add(res)
	return res, nil
}

type documentsMaxHeap struct {
	rows []keyedDocument
	spec *DocumentSort
}

func (h documentsMaxHeap) Len() int      { return len(h.rows) }
func (h documentsMaxHeap) Swap(i, j int) { h.rows[i], h.rows[j] = h.rows[j], h.rows[i] }
func (h documentsMaxHeap) Less(i, j int) bool {
	return h.spec.Compare(h.rows[i].key, h.rows[j].key) > 0
}
func (h *documentsMaxHeap) Push(value any) { h.rows = append(h.rows, value.(keyedDocument)) }
func (h *documentsMaxHeap) Pop() any {
	last := len(h.rows) - 1
	result := h.rows[last]
	h.rows[last] = keyedDocument{}
	h.rows = h.rows[:last]
	return result
}

// OrderedSortIterator sorts documents a backend has already sorted
// (backends.QueryResult.Ordered): every document whose sort values are simple
// comes in order, and any other comes BEFORE them. So the first document is
// enough to decide: when it is simple, no document the backend could not sort
// follows, and the documents stream as they are - a query that keeps ten reads
// ten, instead of all of them. When it is not, everything is sorted as before.
// keep is SortLimitIterator's, or 0 for no limit.
func OrderedSortIterator(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, sortDoc *types.Document, keep int64) (types.DocumentsIterator, error) { //nolint:lll // arguments document the iterator pipeline
	_, first, err := iterator.WithContext(ctx, iter).Next()
	if err != nil {
		if errors.Is(err, iterator.ErrIteratorDone) {
			res := iterator.Values(iterator.ForSlice([]*types.Document{}))
			closer.Add(res)

			return res, nil
		}

		return nil, lazyerrors.Error(err)
	}

	pending := first
	rest := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if pending != nil {
			doc := pending
			pending = nil

			return struct{}{}, doc, nil
		}

		return iter.Next()
	})
	closer.Add(rest)

	if simpleSortValues(first, sortDoc) {
		return rest, nil
	}

	if keep > 0 {
		return SortLimitIterator(ctx, rest, closer, sortDoc, keep)
	}

	return SortIterator(ctx, rest, closer, sortDoc)
}

// simpleSortValues reports whether every sort field of doc is missing, null, a
// finite number, a string, an ObjectID, a bool or a date - the values a backend
// orders exactly.
func simpleSortValues(doc *types.Document, sortDoc *types.Document) bool {
	for _, key := range sortDoc.Keys() {
		v, err := doc.Get(key)
		if err != nil {
			continue // missing
		}

		switch v := v.(type) {
		case types.NullType, int32, int64, string, types.ObjectID, bool, time.Time:
		case float64:
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return false
			}
		default:
			return false
		}
	}

	return true
}
