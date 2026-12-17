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

package stages

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// rankedOutput streams documents in descending score order. The caller
// registers the buffers with the pipeline closer before collecting hits.
func rankedOutput(ctx context.Context, closer *iterator.MultiCloser, order *fusionSorter, payloads *fusionPayloads, decorate func(*types.Document, float64) *types.Document) (types.DocumentsIterator, error) {
	if err := order.finish(ctx); err != nil {
		return nil, err
	}
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		hit, err := order.next(ctx)
		if err != nil {
			return struct{}{}, nil, err
		}
		doc, err := payloads.read(ctx, hit.payload)
		if err != nil {
			return struct{}{}, nil, err
		}
		if decorate != nil {
			doc = decorate(doc, hit.score)
		}
		return struct{}{}, doc, nil
	})
	closer.Add(result)
	return result, nil
}

// fusionSorter uses stable runs for both the branch join and the final
// descending score order. In each pass the earlier input wins ties.
type fusionSorter struct {
	policy      fusionDiskPolicy
	stats       *aggregations.StageExecutionStats
	byScore     bool
	compareKeys func(fusionHit, fusionHit) int
	spec        *common.DocumentSort
	batch       []fusionHit
	retained    int64
	levels      []*fusionPayloads
	result      *fusionPayloads
	index       int
}

func (s *fusionSorter) compare(a, b fusionHit) int {
	if s.compareKeys != nil {
		return s.compareKeys(a, b)
	}
	if s.byScore {
		return cmp.Compare(b.score, a.score)
	}
	if s.spec != nil {
		return s.spec.Compare(a.id.([]any), b.id.([]any))
	}
	return int(types.CompareForAggregation(a.id, b.id))
}

func (s *fusionSorter) add(ctx context.Context, h fusionHit) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Include the hit structure and slice allocation overhead.
	s.retained += 96
	if s.spec != nil {
		s.retained += bson.DocumentSize(sortKeyDocument(h.id.([]any))) + int64(16*len(h.id.([]any)))
	} else if !s.byScore {
		s.retained += bson.DocumentSize(must.NotFail(types.NewDocument("id", h.id)))
	}
	s.batch = append(s.batch, h)
	if s.retained > s.policy.memoryLimit {
		return s.flush(ctx)
	}
	return nil
}

// A terminal empty array sorts before BSON null. Omit those nil
// components and retain the width so even trailing empty keys survive.
func sortKeyDocument(key []any) *types.Document {
	d := types.MakeDocument(len(key) + 1)
	d.Set("width", int32(len(key)))
	for i, v := range key {
		if v != nil {
			d.Set(strconv.Itoa(i), v)
		}
	}
	return d
}

func (s *fusionSorter) encode(h fusionHit) *types.Document {
	d := must.NotFail(types.NewDocument("payload", int64(h.payload), "score", h.score))
	if s.spec != nil {
		d.Set("key", sortKeyDocument(h.id.([]any)))
	} else if !s.byScore {
		d.Set("id", h.id)
		d.Set("branch", int64(h.branch))
		d.Set("rank", h.rank)
	}
	return d
}

func (s *fusionSorter) read(ctx context.Context, run *fusionPayloads, index int) (fusionHit, error) {
	d, err := run.read(ctx, index)
	if err != nil {
		return fusionHit{}, err
	}
	h := fusionHit{payload: int(must.NotFail(d.Get("payload")).(int64)), score: must.NotFail(d.Get("score")).(float64)}
	if s.spec != nil {
		key := must.NotFail(d.Get("key")).(*types.Document)
		values := make([]any, must.NotFail(key.Get("width")).(int32))
		for i := range values {
			values[i], _ = key.Get(strconv.Itoa(i))
		}
		h.id = values
	} else if !s.byScore {
		h.id = must.NotFail(d.Get("id"))
		h.branch = int(must.NotFail(d.Get("branch")).(int64))
		h.rank = must.NotFail(d.Get("rank")).(int64)
	}
	return h, nil
}

// Carry pairs of equally sized batches up a level immediately. Only
// logarithmically many sorted runs and two merge heads are needed.
func (s *fusionSorter) flush(ctx context.Context) error {
	run := &fusionPayloads{policy: s.policy, stats: s.stats}
	defer func() {
		if run != nil {
			run.Close()
		}
	}()
	if err := run.spill(ctx); err != nil {
		return err
	}
	slices.SortStableFunc(s.batch, s.compare)
	for _, h := range s.batch {
		if _, err := run.add(ctx, s.encode(h)); err != nil {
			return err
		}
	}
	clear(s.batch)
	s.batch = s.batch[:0]
	s.retained = 0
	for i := 0; ; i++ {
		if i == len(s.levels) {
			s.levels = append(s.levels, nil)
		}
		if s.levels[i] == nil {
			s.levels[i] = run
			run = nil
			return nil
		}
		merged, err := s.merge(ctx, s.levels[i], run)
		if err != nil {
			return err
		}
		s.levels[i].Close()
		s.levels[i] = nil
		run.Close()
		run = merged
	}
}

func (s *fusionSorter) merge(ctx context.Context, left, right *fusionPayloads) (*fusionPayloads, error) {
	dst := &fusionPayloads{policy: s.policy}
	ok := false
	defer func() {
		if !ok {
			dst.Close()
		}
	}()
	if err := dst.spill(ctx); err != nil {
		return nil, err
	}
	runs := [2]*fusionPayloads{left, right}
	var heads [2]fusionHit
	var pos [2]int
	for i, r := range runs {
		h, err := s.read(ctx, r, 0)
		if err != nil {
			return nil, err
		}
		heads[i] = h
	}
	for pos[0] < left.count || pos[1] < right.count {
		i := 0
		if pos[0] == left.count || (pos[1] < right.count && s.compare(heads[0], heads[1]) > 0) {
			i = 1
		}
		if _, err := dst.add(ctx, s.encode(heads[i])); err != nil {
			return nil, err
		}
		pos[i]++
		if pos[i] < runs[i].count {
			h, err := s.read(ctx, runs[i], pos[i])
			if err != nil {
				return nil, err
			}
			heads[i] = h
		}
	}
	ok = true
	return dst, nil
}

func (s *fusionSorter) finish(ctx context.Context) error {
	if len(s.levels) == 0 {
		slices.SortStableFunc(s.batch, s.compare)
		return ctx.Err()
	}
	if len(s.batch) > 0 {
		if err := s.flush(ctx); err != nil {
			return err
		}
	}
	s.batch = nil
	// Lower levels contain newer runs. Merge them first to minimize I/O.
	for i, r := range s.levels {
		if r == nil {
			continue
		}
		if s.result == nil {
			s.result = r
		} else {
			merged, err := s.merge(ctx, r, s.result)
			if err != nil {
				return err
			}
			s.result.Close()
			r.Close()
			s.result = merged
		}
		s.levels[i] = nil
	}
	return ctx.Err()
}

func (s *fusionSorter) next(ctx context.Context) (fusionHit, error) {
	if err := ctx.Err(); err != nil {
		return fusionHit{}, err
	}
	if s.result != nil {
		if s.index >= s.result.count {
			return fusionHit{}, iterator.ErrIteratorDone
		}
		h, err := s.read(ctx, s.result, s.index)
		s.index++
		return h, err
	}
	if s.index >= len(s.batch) {
		return fusionHit{}, iterator.ErrIteratorDone
	}
	h := s.batch[s.index]
	s.batch[s.index] = fusionHit{}
	s.index++
	return h, nil
}

func (s *fusionSorter) Close() {
	for _, r := range s.levels {
		if r != nil {
			r.Close()
		}
	}
	if s.result != nil {
		s.result.Close()
	}
	s.batch = nil
}
