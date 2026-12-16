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
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

const fusionPayloadLimit = 100 * 1024 * 1024

type fusionDiskPolicy struct {
	memoryLimit  int64
	allowDiskUse bool
}

func defaultFusionDiskPolicy() fusionDiskPolicy {
	return fusionDiskPolicy{memoryLimit: fusionPayloadLimit, allowDiskUse: true}
}

type fusionPayload struct {
	doc    *types.Document
	offset int64
}

// fusionPayloads keeps documents in memory until its byte limit is reached,
// then keeps their offsets in memory and moves the payloads to a private file.
type fusionPayloads struct {
	policy   fusionDiskPolicy
	stats    *aggregations.StageExecutionStats
	records  []fusionPayload
	retained int64
	file     *os.File
	end      int64
}

func (p *fusionPayloads) add(ctx context.Context, doc *types.Document) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	record := fusionPayload{doc: doc}
	if p.file == nil {
		size := bson.DocumentSize(doc) + 128
		if details := doc.ScoreDetails(); details != nil {
			size += bson.DocumentSize(details)
		}
		p.retained += size
		if p.retained > p.policy.memoryLimit {
			if err := p.spill(ctx); err != nil {
				return 0, err
			}
		}
	}
	if p.file != nil {
		var err error
		if record, err = p.write(doc); err != nil {
			return 0, err
		}
	}
	index := len(p.records)
	p.records = append(p.records, record)
	return index, nil
}

func (p *fusionPayloads) spill(ctx context.Context) error {
	if !p.policy.allowDiskUse {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrQueryExceededMemoryLimitNoDiskUseAllowed,
			"Fusion exceeded its document memory limit and disk use is disabled")
	}
	file, err := os.CreateTemp("", "ferretdb-fusion-*.spill")
	if err != nil {
		return err
	}
	p.file = file
	if p.stats != nil {
		p.stats.Spills++
	}
	for i, record := range p.records {
		if err := ctx.Err(); err != nil {
			return err
		}
		p.records[i], err = p.write(record.doc)
		if err != nil {
			return err
		}
	}
	p.retained = 0
	return nil
}

func (p *fusionPayloads) write(doc *types.Document) (fusionPayload, error) {
	envelope := must.NotFail(types.NewDocument("document", doc, "recordID", doc.RecordID()))
	if score, meta := doc.SearchMetadata(); meta != nil {
		envelope.Set("searchMeta", meta)
		envelope.Set("searchScore", score)
	}
	if score, ok := doc.TextScore(); ok {
		envelope.Set("textScore", score)
	}
	if score, ok := doc.VectorSearchScore(); ok {
		envelope.Set("vectorScore", score)
	}
	if score, ok := doc.Score(); ok {
		envelope.Set("score", score)
		if details := doc.ScoreDetails(); details != nil {
			envelope.Set("details", details)
		}
	}
	data, err := sjson.Marshal(envelope)
	if err != nil {
		return fusionPayload{}, err
	}
	if uint64(len(data)) > math.MaxUint32 {
		return fusionPayload{}, fmt.Errorf("fusion spill document is too large")
	}

	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(data)))
	record := fusionPayload{offset: p.end}
	if _, err := p.file.Write(size[:]); err != nil {
		return fusionPayload{}, err
	}
	if _, err := p.file.Write(data); err != nil {
		return fusionPayload{}, err
	}
	p.end += int64(len(size) + len(data))
	return record, nil
}

func (p *fusionPayloads) read(ctx context.Context, index int) (*types.Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	record := p.records[index]
	if record.doc != nil {
		return record.doc, nil
	}
	var header [4]byte
	if _, err := p.file.ReadAt(header[:], record.offset); err != nil {
		return nil, err
	}
	size := int64(binary.LittleEndian.Uint32(header[:]))
	offset := record.offset + int64(len(header))
	if size > p.end-offset || size > math.MaxInt {
		return nil, fmt.Errorf("invalid fusion spill document size %d", size)
	}
	data := make([]byte, int(size))
	if _, err := p.file.ReadAt(data, offset); err != nil {
		return nil, err
	}
	envelope, err := sjson.Unmarshal(data)
	if err != nil {
		return nil, err
	}
	doc := must.NotFail(envelope.Get("document")).(*types.Document)
	doc.SetRecordID(must.NotFail(envelope.Get("recordID")).(int64))
	if value, _ := envelope.Get("searchMeta"); value != nil {
		doc.SetSearchMetadata(must.NotFail(envelope.Get("searchScore")).(float64), value.(*types.Document))
	}
	if value, _ := envelope.Get("textScore"); value != nil {
		doc.SetTextScore(value.(float64))
	}
	if value, _ := envelope.Get("vectorScore"); value != nil {
		doc.SetVectorSearchScore(value.(float64))
	}
	if value, _ := envelope.Get("score"); value != nil {
		raw, _ := envelope.Get("details")
		details, _ := raw.(*types.Document)
		doc.SetScore(value.(float64), details)
	}
	return doc, nil
}

func (p *fusionPayloads) iterator(ctx context.Context) types.DocumentsIterator {
	index := 0
	return iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if index >= len(p.records) {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		doc, err := p.read(ctx, index)
		index++
		return struct{}{}, doc, err
	})
}

func (p *fusionPayloads) Close() {
	if p.file != nil {
		_ = p.file.Close()
		_ = os.Remove(p.file.Name())
	}
	p.records = nil
}

type fusionWorkspace struct {
	source   fusionPayloads
	payloads fusionPayloads
	hits     []fusionHit
}

func prepareFusion(ctx context.Context, input types.DocumentsIterator, policy fusionDiskPolicy, stats *aggregations.StageExecutionStats) (*fusionWorkspace, error) {
	w := &fusionWorkspace{
		source:   fusionPayloads{policy: policy, stats: stats},
		payloads: fusionPayloads{policy: policy, stats: stats},
	}
	for {
		_, doc, err := input.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return w, nil
		}
		if err == nil {
			_, err = w.source.add(ctx, doc)
		}
		if err != nil {
			w.close()
			return nil, err
		}
	}
}

func (w *fusionWorkspace) close() {
	w.source.Close()
	w.payloads.Close()
}

func (w *fusionWorkspace) addHit(ctx context.Context, hit fusionHit, doc *types.Document) error {
	index, err := w.payloads.add(ctx, doc)
	if err != nil {
		return err
	}
	hit.payload = index
	w.hits = append(w.hits, hit)
	return nil
}

func (w *fusionWorkspace) merge(ctx context.Context, closer *iterator.MultiCloser,
	combine func([]fusionHit) (*types.Document, error),
) (types.DocumentsIterator, error) {
	slices.SortStableFunc(w.hits, func(a, b fusionHit) int {
		return int(types.CompareForAggregation(a.id, b.id))
	})
	out := &fusionPayloads{policy: w.source.policy, stats: w.source.stats}
	published := false
	defer func() {
		if !published {
			out.Close()
		}
	}()
	type resultRef struct {
		index int
		score float64
	}
	var refs []resultRef
	for hits := w.hits; len(hits) > 0; {
		end := 1
		for end < len(hits) && types.CompareForAggregation(hits[0].id, hits[end].id) == types.Equal {
			end++
		}
		group := hits[:end]
		for i := range group {
			doc, err := w.payloads.read(ctx, group[i].payload)
			if err != nil {
				return nil, err
			}
			group[i].doc = doc
		}
		doc, err := combine(group)
		if err != nil {
			return nil, err
		}
		clear(group)
		index, err := out.add(ctx, doc)
		if err != nil {
			return nil, err
		}
		score, _ := doc.Score()
		refs = append(refs, resultRef{index: index, score: score})
		hits = hits[end:]
	}
	// Stable ordering preserves the _id tie break.
	slices.SortStableFunc(refs, func(a, b resultRef) int {
		return cmp.Compare(b.score, a.score)
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if len(refs) == 0 {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		doc, err := out.read(ctx, refs[0].index)
		refs = refs[1:]
		return struct{}{}, doc, err
	})
	closer.Add(result, out)
	published = true
	return result, nil
}
