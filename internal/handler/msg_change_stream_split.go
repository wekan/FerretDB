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

package handler

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Reserve space for the response envelope and BSON array field keys.
const maxChangeBatchBytes = types.MaxDocumentLen - 4096
const maxChangeEventBytes = maxChangeBatchBytes - 16

type sizedChangeEvent struct {
	doc  *types.Document
	size int
}

func (c *changeStreamCursor) sizedEvents(ctx context.Context, record backends.ChangeRecord) ([]sizedChangeEvent, error) {
	doc, err := c.event(ctx, record)
	if err != nil || doc == nil {
		return nil, err
	}
	if c.splitStats != nil {
		start := time.Now()
		defer func() { c.splitStats.Elapsed += time.Since(start) }()
	}
	size, err := changeEventSize(doc)
	if err != nil {
		return nil, err
	}
	if size <= maxChangeEventBytes {
		return []sizedChangeEvent{{doc: doc, size: size}}, nil
	}
	if !c.options.splitLargeEvents {
		return nil, changeStreamError(handlererrors.ErrBSONObjectTooLarge, "Change event exceeds the BSON response limit")
	}
	return c.splitEvent(doc, record.Sequence, maxChangeEventBytes)
}

func changeEventSize(doc *types.Document) (int, error) {
	data, err := bson.FromDocument(doc)
	if err != nil {
		return 0, err
	}
	raw, err := data.Encode()
	return len(raw), err
}

func (c *changeStreamCursor) splitEvent(event *types.Document, sequence int64, limit int) ([]sizedChangeEvent, error) {
	type field struct {
		name  string
		value any
		size  int
	}
	fields := make([]field, 0, event.Len()-1)
	for _, name := range event.Keys() {
		if name == "_id" {
			continue
		}
		if name == "splitEvent" {
			return nil, changeStreamError(handlererrors.ErrBadValue, "Change event already contains a splitEvent field")
		}
		value, _ := event.Get(name)
		size, err := changeEventSize(must.NotFail(types.NewDocument(name, value)))
		if err != nil {
			return nil, err
		}
		fields = append(fields, field{name, value, size - 5}) // Exclude the BSON document header and terminator.
	}
	slices.SortFunc(fields, func(a, b field) int {
		if order := cmp.Compare(a.size, b.size); order != 0 {
			return order
		}
		return cmp.Compare(a.name, b.name)
	})

	newFragment := func(number int) (sizedChangeEvent, error) {
		descriptor := must.NotFail(types.NewDocument("fragment", int32(number), "of", int32(0)))
		doc := must.NotFail(types.NewDocument("_id", c.fragmentToken(sequence, number, "0000000000000000"), "splitEvent", descriptor))
		size, err := changeEventSize(doc)
		return sizedChangeEvent{doc, size}, err
	}

	fragments := make([]sizedChangeEvent, 0, 2)
	current, err := newFragment(1)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if current.size+f.size > limit && current.doc.Len() > 2 {
			fragments = append(fragments, current)
			current, err = newFragment(len(fragments) + 1)
			if err != nil {
				return nil, err
			}
		}
		if current.size+f.size > limit {
			return nil, changeStreamError(handlererrors.ErrBSONObjectTooLarge, "A top-level change event field exceeds the BSON fragment limit")
		}
		current.doc.Set(f.name, f.value)
		current.size += f.size
	}
	fragments = append(fragments, current)
	// Persist the grouping of fields in partial tokens. An updateLookup can
	// see a newer document on reconnect and change which fields fit together.
	layout := make([][]string, len(fragments))
	for i, fragment := range fragments {
		layout[i] = fragment.doc.Keys()[2:]
	}
	hash := sha256.Sum256(must.NotFail(json.Marshal(layout)))
	signature := hex.EncodeToString(hash[:8])
	for i, fragment := range fragments {
		fragment.doc.Set("_id", c.fragmentToken(sequence, i+1, signature))
		descriptor := must.NotFail(types.NewDocument("fragment", int32(i+1), "of", int32(len(fragments))))
		fragment.doc.Set("splitEvent", descriptor)
	}
	// The final token can resume directly after the event even after that
	// event is pruned from the journal.
	last := &fragments[len(fragments)-1]
	last.doc.Set("_id", c.token(sequence))
	last.size, err = changeEventSize(last.doc)
	return fragments, err
}
