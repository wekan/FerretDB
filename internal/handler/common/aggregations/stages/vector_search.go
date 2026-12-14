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
	"container/heap"
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

// vectorSearch ranks documents by cosine similarity using an exact scan.
type vectorSearch struct {
	path   types.Path
	query  []float64
	limit  int64
	filter *types.Document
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
	query := unitVector(queryValue, 0)
	if query == nil {
		return nil, vectorSearchError("queryVector must be a non-zero array of 1 to 4096 finite numbers")
	}
	limitValue, _ := spec.Get("limit")
	limit, err := handlerparams.GetWholeNumberParam(limitValue)
	if err != nil || limit < 1 {
		return nil, vectorSearchError("limit must be a positive integer")
	}

	if spec.Has("index") {
		index, err := common.GetRequiredParam[string](spec, "index")
		if err != nil || index == "" {
			return nil, vectorSearchError("index must be a non-empty string")
		}
	}
	exact, err := common.GetOptionalParam(spec, "exact", false)
	if err != nil {
		return nil, err
	}
	if spec.Has("numCandidates") {
		value, _ := spec.Get("numCandidates")
		candidates, err := handlerparams.GetWholeNumberParam(value)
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

	return &vectorSearch{path: path, query: query, limit: limit, filter: filter}, nil
}

// unitVector normalizes an embedding without overflowing on large coordinates.
func unitVector(value any, dimensions int) []float64 {
	a, ok := value.(*types.Array)
	if !ok || a.Len() == 0 || a.Len() > 4096 || (dimensions != 0 && a.Len() != dimensions) {
		return nil
	}

	vec := make([]float64, a.Len())
	var scale float64
	for i := range vec {
		value, _ := a.Get(i)
		switch n := value.(type) {
		case float64:
			vec[i] = n
		case int32:
			vec[i] = float64(n)
		case int64:
			vec[i] = float64(n)
		default:
			return nil
		}
		if math.IsInf(vec[i], 0) || math.IsNaN(vec[i]) {
			return nil
		}
		scale = max(scale, math.Abs(vec[i]))
	}
	if scale == 0 {
		return nil
	}

	var magnitude float64
	for i := range vec {
		vec[i] /= scale
		magnitude += vec[i] * vec[i]
	}
	magnitude = math.Sqrt(magnitude)
	for i := range vec {
		vec[i] /= magnitude
	}
	return vec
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

func (s *vectorSearch) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	var best vectorHits
	for order := uint64(0); ; order++ {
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
		value, err := doc.GetByPath(s.path)
		if err != nil {
			continue
		}
		vec := unitVector(value, len(s.query))
		if vec == nil {
			continue
		}
		if s.filter != nil {
			matches, err := common.FilterDocument(doc, s.filter)
			if err != nil {
				return nil, err
			}
			if !matches {
				continue
			}
		}

		var score float64
		for i, component := range vec {
			score += component * s.query[i]
		}
		hit := vectorHit{doc: doc, score: score, order: order}
		if int64(len(best)) < s.limit {
			heap.Push(&best, hit)
		} else if score > best[0].score {
			best[0] = hit
			heap.Fix(&best, 0)
		}
	}

	docs := make([]*types.Document, len(best))
	for i := len(docs) - 1; i >= 0; i-- {
		docs[i] = heap.Pop(&best).(vectorHit).doc
	}
	result := iterator.Values(iterator.ForSlice(docs))
	closer.Add(result)
	return result, nil
}

var _ aggregations.Stage = (*vectorSearch)(nil)
