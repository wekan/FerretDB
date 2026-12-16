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
	"time"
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
	match    searchPredicate
	fuzzy    []*textClause
	metaOnly bool
	count    string
	disk     fusionDiskPolicy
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
	s := &textSearch{metaOnly: stage.Has("$searchMeta"), disk: defaultFusionDiskPolicy(), count: "lowerBound"}
	for _, k := range spec.Keys() {
		v, _ := spec.Get(k)
		switch k {
		case "text", "compound", "equals":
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
	var err error
	for _, key := range spec.Keys() {
		switch key {
		case "index", "count":
			continue
		}
		if s.match != nil {
			return nil, searchError("Expected one search operator")
		}
		v, _ := spec.Get(key)
		s.match, err = s.parseSearchPredicate(key, v)
		if err != nil {
			return nil, err
		}
	}
	if s.match == nil {
		return nil, searchError("Missing search operator")
	}
	return s, nil
}

type textClause struct {
	paths [][]string
	terms map[string]bool
	fuzzy *fuzzyOptions
	all   bool
}

// Predicates share a per-execution scratch map. Each text clause clears it before use.
type searchPredicate func(*types.Document, *searchState) (float64, bool)

func (stage *textSearch) parseSearchPredicate(name string, raw any) (searchPredicate, error) {
	spec, ok := raw.(*types.Document)
	if !ok || !spec.Has("score") {
		return stage.parseSearchOperator(name, raw)
	}
	// Leave the original command intact for explain and repeated execution.
	args := must.NotFail(types.NewDocument())
	for _, key := range spec.Keys() {
		if key != "score" {
			v, _ := spec.Get(key)
			args.Set(key, v)
		}
	}
	modifier, _ := spec.Get("score")
	modify, err := parseSearchScore(modifier)
	if err != nil {
		return nil, err
	}
	predicate, err := stage.parseSearchOperator(name, args)
	if err != nil {
		return nil, err
	}
	return func(doc *types.Document, freq *searchState) (float64, bool) {
		base, matched := predicate(doc, freq)
		if !matched {
			return 0, false
		}
		return modify(doc, base), true
	}, nil
}

func (stage *textSearch) parseSearchOperator(name string, raw any) (searchPredicate, error) {
	switch name {
	case "compound":
		return stage.parseCompound(raw)
	case "equals":
		return parseSearchEquals(raw)
	case "text":
	default:
		return nil, searchError("Unsupported search operator: " + name)
	}
	s := &textClause{terms: map[string]bool{}}
	text, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError("Local search requires a text operator")
	}
	for _, key := range text.Keys() {
		switch key {
		case "query", "path":
		case "fuzzy":
			v, _ := text.Get(key)
			opts, err := parseFuzzy(v)
			if err != nil {
				return nil, err
			}
			s.fuzzy = opts
			stage.fuzzy = append(stage.fuzzy, s)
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
	return s.matchText, nil
}

func searchSeparator(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r)
}

func (s *textClause) scan(v any, path []string, visit func(string)) int {
	switch v := v.(type) {
	case *types.Array:
		n := 0
		for i := range v.Len() {
			n += s.scan(must.NotFail(v.Get(i)), path, visit)
		}
		return n
	case *types.Document:
		if len(path) > 0 {
			child, _ := v.Get(path[0])
			return s.scan(child, path[1:], visit)
		}
	case string:
		if len(path) != 0 {
			return 0
		}
		n := 0
		for token := range strings.FieldsFuncSeq(v, searchSeparator) {
			n++
			visit(strings.ToLower(token))
		}
		return n
	}
	return 0
}

func (s *textClause) matchText(doc *types.Document, state *searchState) (float64, bool) {
	freq := state.counts
	visit := func(term string) {
		if s.terms[term] {
			freq[term]++
		}
	}
	if s.fuzzy != nil {
		expanded := state.expanded[s]
		visit = func(term string) {
			for query, weight := range expanded[term] {
				freq[query] += weight
			}
		}
	}
	clear(freq)
	length := 0
	for _, path := range s.paths {
		length += s.scan(doc, path, visit)
	}
	if len(freq) == 0 || s.all && len(freq) != len(s.terms) {
		return 0, false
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
		score += math.Sqrt(freq[k])
	}
	return score / math.Sqrt(float64(length)), true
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
	sourceIndex := -1
	freq := &searchState{counts: map[string]float64{}}
	if len(s.fuzzy) > 0 {
		var err error
		input, err = s.expandFuzzy(ctx, input, closer, payloads, freq)
		if err != nil {
			return nil, err
		}
	}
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
		sourceIndex++
		score, ok := s.match(doc, freq)
		if !ok {
			continue
		}
		matches++
		if s.metaOnly {
			continue
		}
		// Fuzzy expansion already retained every input in this spool.
		index := sourceIndex
		if len(s.fuzzy) == 0 {
			index, err = payloads.add(ctx, doc)
			if err != nil {
				return nil, err
			}
		}
		hits = append(hits, hit{index, score})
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

func parseSearchEquals(raw any) (searchPredicate, error) {
	spec, ok := raw.(*types.Document)
	if !ok || spec.Len() != 2 {
		return nil, searchError("equals requires path and value")
	}
	field, _ := spec.Get("path")
	name, _ := field.(string)
	path, err := types.NewPathFromString(name)
	if err != nil || name == "" || strings.HasPrefix(name, "$") {
		return nil, searchError("Invalid equals path")
	}
	value, _ := spec.Get("value")
	switch value.(type) {
	case string, bool, int32, int64, float64, time.Time, types.ObjectID, types.NullType:
	default:
		return nil, searchError("Unsupported equals value")
	}
	return func(doc *types.Document, _ *searchState) (float64, bool) {
		if searchEquals(doc, path.Slice(), value) {
			return 1, true
		}
		return 0, false
	}, nil
}

func searchEquals(v any, path []string, value any) bool {
	if a, ok := v.(*types.Array); ok {
		for i := range a.Len() {
			if searchEquals(must.NotFail(a.Get(i)), path, value) {
				return true
			}
		}
		return false
	}
	if len(path) == 0 {
		return v != nil && types.CompareForAggregation(v, value) == types.Equal
	}
	d, ok := v.(*types.Document)
	if !ok {
		return false
	}
	child, _ := d.Get(path[0])
	return searchEquals(child, path[1:], value)
}

func (stage *textSearch) parseCompound(raw any) (searchPredicate, error) {
	spec, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError("compound requires an object")
	}
	groups := map[string][]searchPredicate{}
	minimum := 0
	for _, key := range spec.Keys() {
		raw, _ := spec.Get(key)
		switch key {
		case "minimumShouldMatch":
			n, err := handlerparams.GetWholeNumberParam(raw)
			if err != nil || n < 0 || n > math.MaxInt32 {
				return nil, searchError("Invalid minimumShouldMatch")
			}
			minimum = int(n)
			continue
		case "must", "should", "mustNot", "filter":
		default:
			return nil, searchError("Unsupported compound option: " + key)
		}
		a, ok := raw.(*types.Array)
		if !ok || a.Len() == 0 {
			return nil, searchError("Compound clauses require nonempty arrays")
		}
		for i := range a.Len() {
			sub, ok := must.NotFail(a.Get(i)).(*types.Document)
			if !ok || sub.Len() != 1 {
				return nil, searchError("Expected one operator per compound clause")
			}
			name := sub.Keys()[0]
			arg, _ := sub.Get(name)
			pred, err := stage.parseSearchPredicate(name, arg)
			if err != nil {
				return nil, err
			}
			groups[key] = append(groups[key], pred)
		}
	}
	if len(groups) == 0 || minimum > len(groups["should"]) {
		return nil, searchError("Invalid compound clauses or minimumShouldMatch")
	}
	if minimum == 0 && len(groups["should"]) > 0 && len(groups["must"])+len(groups["filter"]) == 0 {
		minimum = 1
	}
	return func(doc *types.Document, freq *searchState) (float64, bool) {
		for _, test := range groups["filter"] {
			if _, ok := test(doc, freq); !ok {
				return 0, false
			}
		}
		for _, test := range groups["mustNot"] {
			if _, ok := test(doc, freq); ok {
				return 0, false
			}
		}
		var total float64
		for _, test := range groups["must"] {
			score, ok := test(doc, freq)
			if !ok {
				return 0, false
			}
			total += score
		}
		hits := 0
		for _, test := range groups["should"] {
			if score, ok := test(doc, freq); ok {
				total += score
				hits++
			}
		}
		return total, hits >= minimum
	}, nil
}
