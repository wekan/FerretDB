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
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"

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

// A spilled buffer stores its fixed-width offset table beside the data
// file. Logical indices stay valid across the transition to disk.
type fusionPayloads struct {
	policy   fusionDiskPolicy
	stats    *aggregations.StageExecutionStats
	records  []*types.Document
	count    int
	offsets  *os.File
	retained int64
	file     *os.File
	end      int64
}

func (p *fusionPayloads) add(ctx context.Context, doc *types.Document) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}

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
		if err := p.write(doc); err != nil {
			return 0, err
		}
	} else {
		p.records = append(p.records, doc)
	}
	index := p.count
	p.count++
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
	p.offsets, err = os.CreateTemp("", "ferretdb-fusion-*.offsets")
	if err != nil {
		return err
	}
	if p.stats != nil {
		p.stats.Spills++
	}
	for _, record := range p.records {
		if err := ctx.Err(); err != nil {
			return err
		}
		err = p.write(record)
		if err != nil {
			return err
		}
	}
	p.records = nil
	p.retained = 0
	return nil
}

func (p *fusionPayloads) write(doc *types.Document) error {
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
		return err
	}
	if uint64(len(data)) > math.MaxUint32 {
		return fmt.Errorf("fusion spill document is too large")
	}

	var size [4]byte
	binary.LittleEndian.PutUint32(size[:], uint32(len(data)))
	var pos [8]byte
	binary.LittleEndian.PutUint64(pos[:], uint64(p.end))
	if _, err := p.offsets.Write(pos[:]); err != nil {
		return err
	}
	if _, err := p.file.Write(size[:]); err != nil {
		return err
	}
	if _, err := p.file.Write(data); err != nil {
		return err
	}
	p.end += int64(len(size) + len(data))
	return nil
}

func (p *fusionPayloads) read(ctx context.Context, index int) (*types.Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if index < 0 || index >= p.count {
		return nil, fmt.Errorf("invalid fusion index %d", index)
	}
	if p.file == nil {
		return p.records[index], nil
	}
	var pos [8]byte
	if _, err := p.offsets.ReadAt(pos[:], int64(index)*8); err != nil {
		return nil, err
	}
	start := int64(binary.LittleEndian.Uint64(pos[:]))
	if start < 0 || start > p.end-4 {
		return nil, fmt.Errorf("invalid fusion offset %d", start)
	}
	var header [4]byte
	if _, err := p.file.ReadAt(header[:], start); err != nil {
		return nil, err
	}
	size := int64(binary.LittleEndian.Uint32(header[:]))
	offset := start + int64(len(header))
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
		if index >= p.count {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		doc, err := p.read(ctx, index)
		index++
		return struct{}{}, doc, err
	})
}

func (p *fusionPayloads) Close() {
	if p.offsets != nil {
		_ = p.offsets.Close()
		_ = os.Remove(p.offsets.Name())
	}
	if p.file != nil {
		_ = p.file.Close()
		_ = os.Remove(p.file.Name())
	}
	p.records = nil
}

type fusionWorkspace struct {
	source   fusionPayloads
	payloads fusionPayloads
	hits     fusionSorter
	bounds   map[int][2]float64
}

func prepareFusion(ctx context.Context, input types.DocumentsIterator, policy fusionDiskPolicy, stats *aggregations.StageExecutionStats) (*fusionWorkspace, error) {
	w := &fusionWorkspace{
		hits: fusionSorter{policy: policy, stats: stats}, bounds: make(map[int][2]float64),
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
	w.hits.Close()
	w.source.Close()
	w.payloads.Close()
}

func (w *fusionWorkspace) addHit(ctx context.Context, hit fusionHit, doc *types.Document) error {
	index, err := w.payloads.add(ctx, doc)
	if err != nil {
		return err
	}
	hit.payload = index
	return w.hits.add(ctx, hit)
}

func (w *fusionWorkspace) merge(ctx context.Context, closer *iterator.MultiCloser,
	combine func([]fusionHit) (*types.Document, error),
) (types.DocumentsIterator, error) {
	if err := w.hits.finish(ctx); err != nil {
		return nil, err
	}
	out := &fusionPayloads{policy: w.source.policy, stats: w.source.stats}
	order := &fusionSorter{policy: w.source.policy, stats: w.source.stats, byScore: true}
	published := false
	defer func() {
		if !published {
			order.Close()
			out.Close()
		}
	}()
	var group []fusionHit
	flush := func() error {
		doc, err := combine(group)
		if err != nil {
			return err
		}
		clear(group)
		group = group[:0]
		index, err := out.add(ctx, doc)
		if err != nil {
			return err
		}
		score, _ := doc.Score()
		return order.add(ctx, fusionHit{payload: index, score: score})
	}
	for {
		hit, err := w.hits.next(ctx)
		done := errors.Is(err, iterator.ErrIteratorDone)
		if err != nil && !done {
			return nil, err
		}
		if len(group) > 0 && (done || types.CompareForAggregation(group[0].id, hit.id) != types.Equal) {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		if done {
			break
		}
		hit.doc, err = w.payloads.read(ctx, hit.payload)
		if err != nil {
			return nil, err
		}
		if bounds, ok := w.bounds[hit.branch]; ok {
			scaler := windowScaler{min: 0.0, max: 1.0}
			hit.score = scaler.scale(hit.score, bounds[0], bounds[1])
		}
		group = append(group, hit)
	}
	if err := order.finish(ctx); err != nil {
		return nil, err
	}
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		hit, err := order.next(ctx)
		if err != nil {
			return struct{}{}, nil, err
		}
		doc, err := out.read(ctx, hit.payload)
		return struct{}{}, doc, err
	})
	closer.Add(result, order, out)
	published = true
	return result, nil
}
