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
	"context"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// FilterIterator returns an iterator that filters out documents that don't match the filter.
// It will be added to the given closer.
//
// Next method returns the next document that matches the filter.
//
// Close method closes the underlying iterator.
func FilterIterator(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, filter *types.Document) types.DocumentsIterator {
	res := &filterIterator{
		ctx:    ctx,
		iter:   iterator.WithContext(ctx, iter),
		filter: filter,
	}
	// A standalone $expr compares evaluated operands and needs original field paths.
	if filter.Len() > 0 && !(filter.Len() == 1 && filter.Has("$expr")) {
		if transform := aggregations.ReadCollation(ctx); transform != nil {
			res.transform = transform
			res.filter = transform(filter.DeepCopy()).(*types.Document)
		}
	}
	closer.Add(res)

	return res
}

// WithTextScores attaches scores to documents matched by an aggregation text query.
func WithTextScores(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, filter *types.Document) types.DocumentsIterator {
	text := textFilterDoc(filter)
	if text == nil {
		return iter
	}
	scored := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		key, doc, err := iter.Next()
		if err != nil {
			return key, nil, err
		}
		score, err := textSearchScore(ctx, doc, text)
		if err != nil {
			return key, nil, err
		}
		doc = doc.DeepCopy()
		doc.SetTextScore(score)
		return key, doc, nil
	})
	closer.Add(scored)
	return scored
}

// filterIterator is returned by FilterIterator.
type filterIterator struct {
	transform func(any) any
	ctx       context.Context
	iter      types.DocumentsIterator
	filter    *types.Document
}

// Next implements iterator.Interface. See FilterIterator for details.
func (iter *filterIterator) Next() (struct{}, *types.Document, error) {
	var unused struct{}

	for {
		_, doc, err := iter.iter.Next()
		if err != nil {
			return unused, nil, lazyerrors.Error(err)
		}

		candidate := doc
		if iter.transform != nil {
			candidate = iter.transform(doc.DeepCopy()).(*types.Document)
		}
		matches, err := FilterDocumentContext(iter.ctx, candidate, iter.filter)
		if err != nil {
			return unused, nil, lazyerrors.Error(err)
		}

		if matches {
			return unused, doc, nil
		}
	}
}

// Close implements iterator.Interface. See FilterIterator for details.
func (iter *filterIterator) Close() {
	iter.iter.Close()
}

// check interfaces
var (
	_ types.DocumentsIterator = (*filterIterator)(nil)
)

// FilterHashPrefix removes extra SQL prefix candidates before the profiler
// counts logical index entries. Hash collisions still reach the full filter.
func FilterHashPrefix(ctx context.Context, iter types.DocumentsIterator, stats *backends.QueryPlanStats) types.DocumentsIterator {
	if stats == nil || !stats.KeyPerCandidate || stats.HashPrefix == nil {
		return iter
	}
	return &filterIterator{ctx: ctx, iter: iter, filter: stats.HashPrefix}
}
