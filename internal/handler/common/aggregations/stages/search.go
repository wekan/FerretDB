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
	"errors"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// textSearch scans string fields using a single local analyzer. Match data
// belongs to each execution, including repeated invocations in a lookup.
type textSearch struct {
	paths         [][]string
	terms         map[string]bool
	all, metaOnly bool
	count         string
	disk          fusionDiskPolicy
}

func searchError(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, message)
}

func searchStrings(v any, visit func(string) error) error {
	if s, ok := v.(string); ok && s != "" {
		return visit(s)
	}
	a, ok := v.(*types.Array)
	if !ok || a.Len() == 0 {
		return searchError("text query and path require a string or nonempty array of strings")
	}
	for i := range a.Len() {
		s, ok := must.NotFail(a.Get(i)).(string)
		if !ok || s == "" {
			return searchError("text query and path require nonempty strings")
		}
		if err := visit(s); err != nil {
			return err
		}
	}
	return nil
}

func newSearch(stage *types.Document) (aggregations.Stage, error) {
	raw, _ := stage.Get(stage.Command())
	spec, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError(stage.Command() + " requires an object")
	}
	s := &textSearch{terms: map[string]bool{}, metaOnly: stage.Has("$searchMeta"), disk: defaultFusionDiskPolicy(), count: "lowerBound"}
	for _, k := range spec.Keys() {
		v, _ := spec.Get(k)
		switch k {
		case "text":
		case "index":
			if v != "default" {
				return nil, searchError("Local text search supports only the default index")
			}
		case "count":
			c, ok := v.(*types.Document)
			if !ok {
				return nil, searchError("count requires an object")
			}
			for _, key := range c.Keys() {
				val, _ := c.Get(key)
				switch key {
				case "type":
					if val != "total" && val != "lowerBound" {
						return nil, searchError("count.type must be total or lowerBound")
					}
					s.count = val.(string)
				case "threshold":
					if n, err := handlerparams.GetWholeNumberParam(val); err != nil || n < 1 {
						return nil, searchError("count.threshold must be a positive integer")
					}
				default:
					return nil, searchError("Unsupported count option: " + key)
				}
			}
			if s.count == "total" && c.Has("threshold") {
				return nil, searchError("count.threshold requires lowerBound")
			}
		default:
			return nil, searchError("Unsupported search option: " + k)
		}
	}
	raw, _ = spec.Get("text")
	text, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError("Local search requires a text operator")
	}
	for _, key := range text.Keys() {
		switch key {
		case "query", "path":
		case "matchCriteria":
			v, _ := text.Get(key)
			if v != "any" && v != "all" {
				return nil, searchError("matchCriteria must be any or all")
			}
			s.all = v == "all"
		default:
			return nil, searchError("Unsupported text option: " + key)
		}
	}
	paths, _ := text.Get("path")
	seen := map[string]bool{}
	err := searchStrings(paths, func(field string) error {
		path, err := types.NewPathFromString(field)
		if err != nil || strings.HasPrefix(field, "$") {
			return searchError("Invalid text search path")
		}
		if !seen[field] {
			s.paths = append(s.paths, path.Slice())
			seen[field] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	query, _ := text.Get("query")
	err = searchStrings(query, func(q string) error {
		for token := range strings.FieldsFuncSeq(q, searchSeparator) {
			s.terms[strings.ToLower(token)] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

func searchSeparator(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
}

func (s *textSearch) scan(v any, path []string, freq map[string]int) int {
	switch v := v.(type) {
	case *types.Array:
		n := 0
		for i := range v.Len() {
			n += s.scan(must.NotFail(v.Get(i)), path, freq)
		}
		return n
	case *types.Document:
		if len(path) > 0 {
			child, _ := v.Get(path[0])
			return s.scan(child, path[1:], freq)
		}
	case string:
		if len(path) != 0 {
			return 0
		}
		n := 0
		for token := range strings.FieldsFuncSeq(v, searchSeparator) {
			n++
			term := strings.ToLower(token)
			if s.terms[term] {
				freq[term]++
			}
		}
		return n
	}
	return 0
}

func (s *textSearch) Process(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return s.ProcessWithStats(ctx, input, closer, nil)
}

func (s *textSearch) ProcessWithStats(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	payloads := &fusionPayloads{policy: s.disk, stats: stats}
	closer.Add(payloads)
	type hit struct {
		index int
		score float64
	}
	var hits []hit
	var matches int64
	freq := map[string]int{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, err := input.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		clear(freq)
		length := 0
		for _, path := range s.paths {
			length += s.scan(doc, path, freq)
		}
		if len(freq) == 0 || s.all && len(freq) != len(s.terms) {
			continue
		}
		matches++
		if s.metaOnly {
			continue
		}
		// Normalize term frequency by field length. Repeated matches have
		// diminishing weight. Sum in sorted order to keep ties deterministic.
		keys := make([]string, 0, len(freq))
		for k := range freq {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		var score float64
		for _, k := range keys {
			score += math.Sqrt(float64(freq[k]))
		}
		index, err := payloads.add(ctx, doc)
		if err != nil {
			return nil, err
		}
		hits = append(hits, hit{index, score / math.Sqrt(float64(length))})
	}
	meta := must.NotFail(types.NewDocument("count", must.NotFail(types.NewDocument(s.count, matches))))
	if s.metaOnly {
		result := iterator.Values(iterator.ForSlice([]*types.Document{meta}))
		closer.Add(result)
		return result, nil
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})
	pos := 0
	result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if pos == len(hits) {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		h := hits[pos]
		pos++
		doc, err := payloads.read(ctx, h.index)
		if err != nil {
			return struct{}{}, nil, err
		}
		out := doc.DeepCopy()
		out.SetSearchMetadata(h.score, meta)
		return struct{}{}, out, nil
	})
	closer.Add(result)
	return result, nil
}
