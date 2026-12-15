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
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type changeUpdateDelta struct {
	updated       *types.Document
	removed       *types.Array
	truncated     *types.Array
	disambiguated *types.Document
	paths         backends.UpdateJournalPaths
}

func describeChangeUpdate(before, after *types.Document, expanded bool, paths backends.UpdateJournalPaths) *types.Document {
	delta := newChangeUpdateDelta(expanded)
	delta.paths = paths
	delta.diffDocument(nil, before, after)
	return delta.description()
}

func newChangeUpdateDelta(expanded bool) changeUpdateDelta {
	delta := changeUpdateDelta{
		updated:   types.MakeDocument(0),
		removed:   types.MakeArray(0),
		truncated: types.MakeArray(0),
	}
	if expanded {
		delta.disambiguated = types.MakeDocument(0)
	}
	return delta
}

func (delta *changeUpdateDelta) description() *types.Document {
	description := must.NotFail(types.NewDocument(
		"updatedFields", delta.updated, "removedFields", delta.removed, "truncatedArrays", delta.truncated,
	))
	if delta.disambiguated != nil {
		description.Set("disambiguatedPaths", delta.disambiguated)
	}
	return description
}

func (d *changeUpdateDelta) diffDocument(path []any, before, after *types.Document) {
	for _, key := range after.Keys() {
		value, _ := after.Get(key)
		previous, _ := before.Get(key)
		d.diffValue(append(path, key), previous, value)
	}
	for _, key := range before.Keys() {
		if !after.Has(key) {
			d.removed.Append(d.renderPath(append(path, key)))
		}
	}
}

func (d *changeUpdateDelta) diffValue(path []any, before, after any) {
	if before != nil && types.Identical(before, after) {
		return
	}
	if len(d.paths.Assigned) != 0 && slices.Contains(d.paths.Assigned, assignmentPath(path)) {
		d.updated.Set(d.renderPath(path), after)
		return
	}
	switch previous := before.(type) {
	case *types.Document:
		if current, ok := after.(*types.Document); ok {
			d.diffDocument(path, previous, current)
			return
		}
	case *types.Array:
		if current, ok := after.(*types.Array); ok && d.diffArray(path, previous, current) {
			return
		}
	}
	d.updated.Set(d.renderPath(path), after)
}

func (d *changeUpdateDelta) diffArray(path []any, before, after *types.Array) bool {
	name := assignmentPath(path)
	var explicitIndexes map[string]struct{}
	if name != "" {
		for _, write := range d.paths.ArrayWrites {
			split := strings.LastIndexByte(write, '.')
			if split >= 0 && write[:split] == name {
				if explicitIndexes == nil {
					explicitIndexes = make(map[string]struct{})
				}
				explicitIndexes[write[split+1:]] = struct{}{}
			}
		}
	}
	// Most updates publish a new array value when populating an empty array.
	if before.Len() == 0 && len(explicitIndexes) == 0 && !slices.Contains(d.paths.Indexed, name) {
		return false
	}
	if after.Len() < before.Len() {
		// A shorter snapshot represents a truncation when it preserves the prefix.
		// If elements were shifted, report the new array to preserve its ordering.
		for i := 0; i < after.Len(); i++ {
			if !types.Identical(must.NotFail(before.Get(i)), must.NotFail(after.Get(i))) {
				return false
			}
		}
		d.truncated.Append(must.NotFail(types.NewDocument("field", d.renderPath(path), "newSize", int32(after.Len()))))
		return true
	}
	for i := 0; i < after.Len(); i++ {
		value := must.NotFail(after.Get(i))
		var previous any
		if i < before.Len() {
			previous = must.NotFail(before.Get(i))
		} else if len(explicitIndexes) != 0 {
			if _, null := value.(types.NullType); null {
				if _, explicit := explicitIndexes[strconv.Itoa(i)]; !explicit {
					continue
				}
			}
		}
		d.diffValue(append(path, int32(i)), previous, value)
	}
	return true
}

func (d *changeUpdateDelta) renderPath(path []any) string {
	var name strings.Builder
	ambiguous := false
	for i, component := range path {
		if i != 0 {
			name.WriteByte('.')
		}
		switch component := component.(type) {
		case int32:
			name.WriteString(strconv.FormatInt(int64(component), 10))
		case string:
			name.WriteString(component)
			ambiguous = ambiguous || strings.Contains(component, ".") || (i != 0 && isChangePathIndex(component))
		}
	}
	result := name.String()
	if ambiguous && d.disambiguated != nil {
		parts := types.MakeArray(len(path))
		parts.Append(path...)
		d.disambiguated.Set(result, parts)
	}
	return result
}

func isChangePathIndex(value string) bool {
	if len(value) == 0 || (len(value) > 1 && value[0] == '0') {
		return false
	}
	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func assignmentPath(path []any) string {
	var result strings.Builder
	for i, component := range path {
		if i != 0 {
			result.WriteByte('.')
		}
		switch value := component.(type) {
		case int32:
			result.WriteString(strconv.FormatInt(int64(value), 10))
		case string:
			if strings.Contains(value, ".") {
				return ""
			}
			result.WriteString(value)
		}
	}
	return result.String()
}
