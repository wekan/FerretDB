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
	"bytes"
	"strconv"

	"go.mongodb.org/mongo-driver/bson/bsontype"
	"go.mongodb.org/mongo-driver/x/bsonx/bsoncore"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type pipelineDelta struct {
	changes  []pipelineChange
	removed  []string
	truncate *int32
	size     int
}

type pipelineChange struct {
	field  any // string object key or int32 array index
	nested *pipelineDelta
}

// describePipelineUpdate returns nil when a replacement is smaller than the
// BSON delta that MongoDB would have to journal.
func describePipelineUpdate(before, after *types.Document, expanded bool) (*types.Document, error) {
	encode := func(doc *types.Document) (bsoncore.Document, error) {
		wire, err := bson.FromDocument(doc)
		if err != nil {
			return nil, err
		}
		raw, err := wire.Encode()
		return bsoncore.Document(raw), err
	}
	old, err := encode(before)
	if err != nil {
		return nil, err
	}
	current, err := encode(after)
	if err != nil {
		return nil, err
	}
	diff := buildPipelineDelta(old, current, false)
	// The root delta needs the BSON element headers for $v and diff.
	if diff.size+15 >= len(current) {
		return nil, nil
	}
	delta := newChangeUpdateDelta(expanded)
	diff.render(&delta, nil, after)
	return delta.description(), nil
}

// buildPipelineDelta calculates the size of the compact BSON delta, including
// BSON document envelopes, element headers and the insert/update/delete sections.
func buildPipelineDelta(before, after bsoncore.Document, array bool) *pipelineDelta {
	diff := &pipelineDelta{size: 5}
	old, current := must.NotFail(before.Elements()), must.NotFail(after.Elements())
	if array {
		diff.size += 4 // Boolean array marker.
		for i, element := range current {
			var previous bsoncore.Value
			if i < len(old) {
				previous = old[i].Value()
			}
			diff.add(int32(i), previous, element.Value(), nil)
		}
		if len(current) < len(old) {
			size := int32(len(current))
			diff.truncate = &size
			diff.size += 7 // Array length element.
		}
		return diff
	}

	// Retained fields form a prefix of the new document in their old relative
	// order. Fields after that prefix are emitted as insertions, including moved
	// fields. Only names absent from the new document are true deletions.
	offsets := make(map[string]int, len(old))
	for i, element := range old {
		offsets[element.Key()] = i
	}
	lastRetained := -1
	var inserts, updates bool
	for _, element := range current {
		key := element.Key()
		offset, retained := offsets[key]
		delete(offsets, key)
		if !retained || offset <= lastRetained || inserts {
			if !inserts {
				diff.size += 8 // Insert section header and empty BSON envelope.
				inserts = true
			}
			diff.add(key, bsoncore.Value{}, element.Value(), nil)
			continue
		}
		lastRetained = offset
		diff.add(key, old[offset].Value(), element.Value(), &updates)
	}
	if len(offsets) != 0 {
		diff.size += 8
		for _, element := range old {
			key := element.Key()
			if _, removed := offsets[key]; removed {
				diff.removed = append(diff.removed, key)
				diff.size += len(key) + 3 // Type, null-terminated key and boolean.
			}
		}
	}
	return diff
}

func (d *pipelineDelta) add(field any, before, after bsoncore.Value, updates *bool) {
	if before.Type == after.Type && bytes.Equal(before.Data, after.Data) {
		return
	}
	size := 3 // Type, key terminator and array action or subdelta prefix.
	if index, array := field.(int32); array {
		size += len(strconv.FormatInt(int64(index), 10))
	} else {
		size += len(field.(string))
	}
	change := pipelineChange{field: field}
	if before.Type == after.Type && (after.Type == bsontype.EmbeddedDocument || after.Type == bsontype.Array) {
		sub := buildPipelineDelta(before.Data, after.Data, after.Type == bsontype.Array)
		if sub.size < len(after.Data) {
			change.nested = sub
			d.changes = append(d.changes, change)
			d.size += size + sub.size
			return
		}
	}
	if _, object := field.(string); object {
		size-- // Direct object assignments use the key without an action prefix.
		if updates != nil && !*updates {
			d.size += 8
			*updates = true
		}
	}
	d.changes = append(d.changes, change)
	d.size += size + len(after.Data)
}

func (d *pipelineDelta) render(delta *changeUpdateDelta, path []any, after any) {
	if d.truncate != nil {
		delta.truncated.Append(must.NotFail(types.NewDocument("field", delta.renderPath(path), "newSize", *d.truncate)))
	}
	for _, key := range d.removed {
		delta.removed.Append(delta.renderPath(append(path, key)))
	}
	for _, change := range d.changes {
		var value any
		switch field := change.field.(type) {
		case int32:
			value = must.NotFail(after.(*types.Array).Get(int(field)))
		case string:
			value = must.NotFail(after.(*types.Document).Get(field))
		}
		child := append(path, change.field)
		if change.nested != nil {
			change.nested.render(delta, child, value)
		} else {
			delta.updated.Set(delta.renderPath(child), value)
		}
	}
}
