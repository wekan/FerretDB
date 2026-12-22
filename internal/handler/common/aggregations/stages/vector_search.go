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
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/vector"
)

// VectorSearch ranks documents by vector similarity.
type VectorSearch struct {
	disk             fusionDiskPolicy
	index            string
	metric           string
	pathName         string
	path             types.Path
	query            []float64
	limit            int64
	filter           *types.Document
	filterPaths      []string
	candidates       int64
	nativeCandidates func(context.Context, []float64, int, func(*types.Document) error) error
}

func vectorSearchError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "$vectorSearch (stage)")
}

func newVectorSearch(stage *types.Document) (aggregations.Stage, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$vectorSearch")
	if err != nil {
		return nil, err
	}

	for _, key := range spec.Keys() {
		switch key {
		case "path", "queryVector", "limit", "index", "exact", "numCandidates", "filter":
		default:
			return nil, vectorSearchError(fmt.Sprintf("Unsupported $vectorSearch option %q", key))
		}
	}

	pathName, err := common.GetRequiredParam[string](spec, "path")
	if err != nil {
		return nil, err
	}
	path, err := types.NewPathFromString(pathName)
	if err != nil || pathName == "" {
		return nil, vectorSearchError("path must be a non-empty field path")
	}
	queryValue, _ := spec.Get("queryVector")
	query := vector.Decode(queryValue)
	if len(query) == 0 {
		return nil, vectorSearchError("queryVector must be a non-zero array or BSON vector of 1 to 4096 finite numbers")
	}
	limitValue, _ := spec.Get("limit")
	limit, err := handlerparams.GetWholeNumberParam(limitValue)
	if err != nil || limit < 1 {
		return nil, vectorSearchError("limit must be a positive integer")
	}

	var index string
	if spec.Has("index") {
		index, err = common.GetRequiredParam[string](spec, "index")
		if err != nil || index == "" {
			return nil, vectorSearchError("index must be a non-empty string")
		}
	}
	exact, err := common.GetOptionalParam(spec, "exact", false)
	if err != nil {
		return nil, err
	}
	var candidates int64
	if spec.Has("numCandidates") {
		value, _ := spec.Get("numCandidates")
		candidates, err = handlerparams.GetWholeNumberParam(value)
		if exact || err != nil || candidates < limit {
			return nil, vectorSearchError("numCandidates requires an approximate query and must be at least limit")
		}
	} else if !exact {
		return nil, vectorSearchError("numCandidates is required unless exact is true")
	}

	var filter *types.Document
	if spec.Has("filter") {
		filter, err = common.GetRequiredParam[*types.Document](spec, "filter")
		if err != nil {
			return nil, err
		}
	}

	return &VectorSearch{disk: defaultFusionDiskPolicy(), index: index, pathName: pathName, path: path, query: query, limit: limit, filter: filter, candidates: candidates}, nil
}

// BindSearchIndexes resolves named indexes for a pipeline, its facet branches, and its unions.
func BindSearchIndexes(list []aggregations.Stage, name string, bind func(string, *VectorSearch) error, resolve func(string, string) (*types.Document, error)) error {
	for _, stage := range list {
		switch stage := stage.(type) {
		case *textSearch:
			def, err := resolve(name, stage.index)
			if err != nil {
				return err
			}
			if def != nil {
				if err := stage.bindTextIndex(def); err != nil {
					return err
				}
			}
		case *VectorSearch:
			if err := bind(name, stage); err != nil {
				return err
			}
		case *facet:
			for _, field := range stage.fields {
				if err := BindSearchIndexes(field.stages, name, bind, resolve); err != nil {
					return err
				}
			}
		case *scoreFusion:
			for _, branch := range stage.branches {
				if err := BindSearchIndexes(branch.pipeline, name, bind, resolve); err != nil {
					return err
				}
			}
		case *rankFusion:
			for _, branch := range stage.branches {
				if err := BindSearchIndexes(branch.pipeline, name, bind, resolve); err != nil {
					return err
				}
			}
		case *UnionWith:
			if err := BindSearchIndexes(stage.pipeline, stage.Coll(), bind, resolve); err != nil {
				return err
			}
		}
	}
	return nil
}

// Index returns the explicitly selected search index name.
func (s *VectorSearch) Index() string { return s.index }

// SetIndex applies the selected search index's vector field definition.
func (s *VectorSearch) SetIndex(path, metric string, dimensions int64, filterPaths []string) error {
	if path != s.pathName {
		return vectorSearchError("path does not match the vector index definition")
	}
	if int64(len(s.query)) != dimensions {
		return vectorSearchError("queryVector dimensions do not match the vector index definition")
	}
	s.metric = metric
	s.filterPaths = filterPaths
	return nil
}

// FirstVectorSearch returns the vector stage when it starts the pipeline.
func FirstVectorSearch(pipeline []aggregations.Stage) *VectorSearch {
	if len(pipeline) == 0 {
		return nil
	}
	search, _ := pipeline[0].(*VectorSearch)
	return search
}

// CandidateFilter returns a prefilter that can use the backend's ordinary
// indexes. The original filter still runs when the vectors are ranked.
func (s *VectorSearch) CandidateFilter(numeric, allNumeric, dates bool) *types.Document {
	if s.filter.Len() == 0 || len(s.filterPaths) == 0 {
		return nil
	}
	filter := types.MakeDocument(s.filter.Len())
	s.addCandidateConditions(filter, s.filter, numeric, allNumeric, dates)
	if filter.Len() == 0 {
		return nil
	}
	return filter
}

// addCandidateConditions extracts necessary indexed conditions. It only
// descends into conjunctions and keeps one condition per field.
func (s *VectorSearch) addCandidateConditions(filter, clause *types.Document, numeric, allNumeric, dates bool) {
	for _, field := range clause.Keys() {
		value := must.NotFail(clause.Get(field))
		if field == "$and" {
			if children, ok := value.(*types.Array); ok {
				for i := range children.Len() {
					if child, ok := must.NotFail(children.Get(i)).(*types.Document); ok {
						s.addCandidateConditions(filter, child, numeric, allNumeric, dates)
					}
				}
			}
			continue
		}
		if filter.Has(field) || !slices.Contains(s.filterPaths, field) ||
			!vectorCandidatePath(field) || !vectorCandidateCondition(value, numeric, allNumeric, dates) {
			continue
		}
		if expression, ok := value.(*types.Document); ok && expression.Command() == "$eq" {
			// SQLite's dotted accessor accepts scalar equality directly.
			value = must.NotFail(expression.Get("$eq"))
		}
		filter.Set(field, value)
	}
}

// Restrict dotted pushdown to ordinary object labels. In particular a numeric
// component can select an array element in SQL while MongoDB can also match
// an embedded document whose field name is the same number.
func vectorCandidatePath(field string) bool {
	if !strings.ContainsRune(field, '.') {
		return true
	}
	for _, segment := range strings.Split(field, ".") {
		if segment == "" {
			return false
		}
		for i, r := range segment {
			if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
				return false
			}
		}
	}
	return true
}

func vectorCandidateCondition(value any, numeric, allNumeric, dates bool) bool {
	expression, ok := value.(*types.Document)
	if !ok {
		return vectorCandidateScalar(value, numeric, allNumeric, dates)
	}
	if expression.Len() != 0 && vectorCandidateRange(expression, allNumeric, dates) {
		return true
	}
	if expression.Len() != 1 {
		return false
	}
	operator := expression.Command()
	value = must.NotFail(expression.Get(operator))
	switch operator {
	case "$eq":
		return vectorCandidateScalar(value, numeric, allNumeric, dates)
	case "$in":
		values, ok := value.(*types.Array)
		if !ok || values.Len() == 0 {
			return false
		}
		for i := 0; i < values.Len(); i++ {
			if !vectorCandidateScalar(must.NotFail(values.Get(i)), numeric, allNumeric, dates) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func vectorCandidateRange(expression *types.Document, numeric, dates bool) bool {
	for _, operator := range expression.Keys() {
		switch operator {
		case "$gt", "$gte", "$lt", "$lte":
			switch must.NotFail(expression.Get(operator)).(type) {
			case time.Time:
				if !dates {
					return false
				}
			case int32, int64, float64, types.Decimal128:
				if !numeric {
					return false
				}
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}

func vectorCandidateScalar(value any, numeric, allNumeric, dates bool) bool {
	switch value.(type) {
	case string, bool, types.ObjectID:
		return true
	case int32:
		return numeric || allNumeric
	case int64, float64, types.Decimal128:
		return allNumeric
	case time.Time:
		return dates
	default:
		return false
	}
}

// UseNativeCandidates enables bounded native search for eligible requests.
// The opener applies the full prefilter before counting its candidates.
func (s *VectorSearch) UseNativeCandidates(open func(context.Context, []float64, int, func(*types.Document) error) error) {
	if s.candidates <= 0 || s.candidates > 1000 {
		return
	}
	// Cosine queries are normalized before the backend converts to float32.
	if s.metric != "cosine" {
		for _, component := range s.query {
			if math.Abs(component) > math.MaxFloat32 {
				return
			}
		}
	}
	s.nativeCandidates = open
}

// Filter returns the original MongoDB prefilter for native candidate selection.
func (s *VectorSearch) Filter() *types.Document { return s.filter }

// HasNativeCandidates reports whether the ranker opens its own candidate source.
func (s *VectorSearch) HasNativeCandidates() bool {
	return s != nil && s.nativeCandidates != nil
}

type vectorHit struct {
	doc   *types.Document
	score float64
	order uint64
}

// vectorHits keeps the worst retained hit at the root.
type vectorHits []vectorHit

func (h vectorHits) Len() int { return len(h) }
func (h vectorHits) Less(i, j int) bool {
	if h[i].score == h[j].score {
		return h[i].order > h[j].order
	}
	return h[i].score < h[j].score
}
func (h vectorHits) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *vectorHits) Push(hit any) { *h = append(*h, hit.(vectorHit)) }
func (h *vectorHits) Pop() any {
	last := len(*h) - 1
	hit := (*h)[last]
	(*h)[last] = vectorHit{}
	*h = (*h)[:last]
	return hit
}

func (s *VectorSearch) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return s.ProcessWithStats(ctx, iter, closer, nil)
}

// ProcessWithStats records the number of documents passed to the ranker.
func (s *VectorSearch) ProcessWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	if s.index != "" && s.metric == "" {
		return nil, vectorSearchError("The search index was not resolved for this pipeline")
	}
	cosine := s.metric == "" || s.metric == "cosine"
	query := s.query
	if cosine {
		query = append([]float64(nil), s.query...)
		if !vector.Normalize(query) {
			return nil, vectorSearchError("queryVector must be a non-zero array or BSON vector for cosine similarity")
		}
	}
	var best vectorHits
	var retained int64
	var payloads *fusionPayloads
	var ranking *fusionSorter
	// A hit discarded from a batch already has limit better hits in
	// that batch. Only local winners can enter the final result.
	flush := func() error {
		if payloads == nil {
			payloads = &fusionPayloads{policy: s.disk, stats: stats}
			ranking = &fusionSorter{policy: s.disk, stats: stats, byScore: true}
			closer.Add(payloads, ranking)
			if err := payloads.spill(ctx); err != nil {
				return err
			}
		}
		// Restore scan order before the stable score sort, including ties
		// that straddle two batches.
		slices.SortFunc(best, func(a, b vectorHit) int { return cmp.Compare(a.order, b.order) })
		for _, h := range best {
			index, err := payloads.add(ctx, h.doc)
			if err != nil {
				return err
			}
			if err := ranking.add(ctx, fusionHit{payload: index, score: h.score}); err != nil {
				return err
			}
		}
		best = nil
		retained = 0
		return nil
	}
	var order uint64
	rank := func(doc *types.Document) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		order++
		if stats != nil {
			stats.VectorCandidatesRead++
		}
		value, err := doc.GetByPath(s.path)
		if err != nil {
			return nil
		}
		vec := vector.Decode(value)
		if len(vec) != len(query) || (cosine && !vector.Normalize(vec)) {
			return nil
		}
		if s.filter != nil {
			matches, err := common.FilterDocumentContext(ctx, doc, s.filter)
			if err != nil {
				return err
			}
			if !matches {
				return nil
			}
		}

		var score float64
		if s.metric == "euclidean" {
			score = -vector.Euclidean(vec, query)
		} else {
			score = vector.DotProduct(vec, query)
			if math.IsNaN(score) {
				return nil
			}
		}
		hit := vectorHit{doc: doc, score: score, order: order}
		if int64(len(best)) < s.limit {
			heap.Push(&best, hit)
		} else if score > best[0].score {
			retained -= retainedDocumentSize(best[0].doc)
			best[0] = hit
			heap.Fix(&best, 0)
		} else {
			return nil
		}
		retained += retainedDocumentSize(doc)
		if retained > s.disk.memoryLimit {
			if err := flush(); err != nil {
				return err
			}
		}
		return nil
	}
	if s.nativeCandidates != nil {
		iter.Close()
		if err := s.nativeCandidates(ctx, query, int(s.candidates), rank); err != nil {
			return nil, err
		}
	} else {
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			_, doc, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return nil, err
			}
			if err := rank(doc); err != nil {
				return nil, err
			}
		}
	}

	decorate := func(doc *types.Document, score float64) *types.Document {
		switch {
		case cosine:
			score = (1 + min(1, max(-1, score))) / 2
		case s.metric == "euclidean":
			score = 1 / (1 - score)
		default:
			score = (1 + score) / 2
		}
		out := doc.DeepCopy()
		out.SetVectorSearchScore(score)
		return out
	}
	if payloads != nil {
		if len(best) > 0 {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		sorted, err := rankedOutput(ctx, closer, ranking, payloads, decorate)
		if err != nil {
			return nil, err
		}
		// Vector limits are signed 64-bit values, even for small collections.
		remaining := s.limit
		result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
			if remaining == 0 {
				return struct{}{}, nil, iterator.ErrIteratorDone
			}
			remaining--
			return sorted.Next()
		})
		closer.Add(result)
		return result, nil
	}
	// Drain the heap in place, then copy documents only as requested.
	ordered := best
	for i := len(ordered) - 1; i >= 0; i-- {
		ordered[i] = heap.Pop(&best).(vectorHit)
	}
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if len(ordered) == 0 {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		if err := ctx.Err(); err != nil {
			return struct{}{}, nil, err
		}
		hit := ordered[0]
		ordered[0] = vectorHit{}
		ordered = ordered[1:]
		return struct{}{}, decorate(hit.doc, hit.score), nil
	})
	closer.Add(result)
	return result, nil
}

var _ aggregations.Stage = (*VectorSearch)(nil)
