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
	"encoding/binary"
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
		return nil, vectorSearchError("queryVector must be a non-zero array or BSON vector of 1 to 4096 finite numbers")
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
	vec := vectorComponents(value, dimensions)
	if len(vec) == 0 {
		return nil
	}

	var scale float64
	for _, component := range vec {
		if math.IsInf(component, 0) || math.IsNaN(component) {
			return nil
		}
		scale = max(scale, math.Abs(component))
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

const maxVectorDimensions = 4096

// vectorComponents decodes numeric arrays and BSON binary subtype 9 vectors.
func vectorComponents(value any, dimensions int) []float64 {
	validLength := func(n int) bool {
		return n > 0 && n <= maxVectorDimensions && (dimensions == 0 || n == dimensions)
	}
	switch value := value.(type) {
	case *types.Array:
		if !validLength(value.Len()) {
			return nil
		}
		vec := make([]float64, value.Len())
		for i := range vec {
			component, _ := value.Get(i)
			switch n := component.(type) {
			case float64:
				vec[i] = n
			case int32:
				vec[i] = float64(n)
			case int64:
				vec[i] = float64(n)
			default:
				return nil
			}
		}
		return vec
	case types.Binary:
		if value.Subtype != types.BinaryVector || len(value.B) < 3 {
			return nil
		}
		dtype, padding, payload := value.B[0], int(value.B[1]), value.B[2:]
		switch dtype {
		case 0x03: // int8
			if padding != 0 || !validLength(len(payload)) {
				return nil
			}
			vec := make([]float64, len(payload))
			for i, n := range payload {
				vec[i] = float64(int8(n))
			}
			return vec
		case 0x27: // float32
			if padding != 0 || len(payload)%4 != 0 || !validLength(len(payload)/4) {
				return nil
			}
			vec := make([]float64, len(payload)/4)
			for i := range vec {
				vec[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(payload[i*4:])))
			}
			return vec
		case 0x10: // packed bits, most significant bit first
			if padding > 7 || len(payload) > maxVectorDimensions/8 || !validLength(len(payload)*8-padding) {
				return nil
			}
			vec := make([]float64, len(payload)*8-padding)
			for i := range vec {
				vec[i] = float64((payload[i/8] >> (7 - i%8)) & 1)
			}
			return vec
		}
	}
	return nil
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
		hit := heap.Pop(&best).(vectorHit)
		docs[i] = hit.doc.DeepCopy()
		docs[i].SetVectorSearchScore((1 + min(1, max(-1, hit.score))) / 2)
	}
	result := iterator.Values(iterator.ForSlice(docs))
	closer.Add(result)
	return result, nil
}

var _ aggregations.Stage = (*vectorSearch)(nil)
