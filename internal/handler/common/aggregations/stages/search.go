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

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// textSearch scans string fields using local analyzers. Match data
// belongs to each execution, including repeated invocations in a lookup.
type textSearch struct {
	open     func(context.Context, string) (types.DocumentsIterator, error)
	synonyms map[string]synonymSource
	mapping  *searchMapping
	operator string
	argument any
	index    string
	match    searchPredicate
	fuzzy    []*textClause
	clauses  []*textClause
	metaOnly bool
	count    string
	disk     fusionDiskPolicy
}

func searchError(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, message)
}

// Search options accept either a single value or a nonempty array.
func searchValues(raw any, visit func(any) error) error {
	a, ok := raw.(*types.Array)
	if !ok {
		return visit(raw)
	}
	if a.Len() == 0 {
		return searchError("Expected a nonempty search option array")
	}
	for i := range a.Len() {
		if err := visit(must.NotFail(a.Get(i))); err != nil {
			return err
		}
	}
	return nil
}

type searchPath struct {
	parts []string
	multi string
}

func parseTextPaths(raw any) ([]searchPath, error) {
	var paths []searchPath
	seen := map[[2]string]bool{}
	err := searchValues(raw, func(value any) error {
		field, _ := value.(string)
		multi := ""
		if spec, ok := value.(*types.Document); ok {
			name, _ := spec.Get("value")
			variant, _ := spec.Get("multi")
			field, _ = name.(string)
			multi, _ = variant.(string)
			if spec.Len() != 2 || multi == "" {
				return searchError("Expected a value and a named multi analyzer")
			}
		}
		path, err := types.NewPathFromString(field)
		if err != nil || field == "" || strings.HasPrefix(field, "$") {
			return searchError("Invalid text search path")
		}
		key := [2]string{field, multi}
		if !seen[key] {
			paths = append(paths, searchPath{parts: path.Slice(), multi: multi})
			seen[key] = true
		}
		return nil
	})
	return paths, err
}

func newSearch(stage *types.Document) (aggregations.Stage, error) {
	raw, _ := stage.Get(stage.Command())
	spec, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError(stage.Command() + " requires an object")
	}
	s := &textSearch{index: "default", metaOnly: stage.Has("$searchMeta"), disk: defaultFusionDiskPolicy(), count: "lowerBound"}
	for _, k := range spec.Keys() {
		v, _ := spec.Get(k)
		switch k {
		case "text", "compound", "equals":
		case "index":
			index, ok := v.(string)
			if !ok || index == "" {
				return nil, searchError("Invalid text index name")
			}
			s.index = index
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
		s.operator, s.argument = key, v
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
	phrase   bool
	synonym  string
	queries  []string
	analyzer *textAnalyzer
	paths    [][]string
	terms    map[string]searchQueryTerm
	fuzzy    *fuzzyOptions
	all      bool
}

type searchState struct {
	synonymErr  error
	frequencies searchFrequencies
	synonyms    map[*textClause]*synonymQuery
	keys        []string
	matched     map[string]bool
	fields      map[*textClause][]bm25Field
	counts      map[string]float64
	cutoffs     map[*textClause][]*fuzzyTerm
	expanded    map[*textClause]map[string]map[string]float64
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
	modify, err := stage.parseSearchScore(modifier)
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
		return stage.parseSearchEquals(raw)
	case "text":
	default:
		return nil, searchError("Unsupported search operator: " + name)
	}
	s := &textClause{}
	text, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError("Local search requires a text operator")
	}
	for _, key := range text.Keys() {
		switch key {
		case "query", "path":
		case "synonyms":
			raw, _ := text.Get(key)
			s.synonym, _ = raw.(string)
			s.phrase = !text.Has("matchCriteria")
			if s.synonym == "" || text.Has("fuzzy") {
				return nil, searchError("Expected a named synonym mapping without fuzzy")
			}
			if stage.mapping != nil && stage.synonyms[s.synonym].analyzer == nil {
				return nil, searchError("Unknown synonym mapping")
			}
		case "fuzzy":
			v, _ := text.Get(key)
			opts, err := parseFuzzy(v)
			if err != nil {
				return nil, err
			}
			s.fuzzy = opts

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
	rawPaths, _ := text.Get("path")
	paths, err := parseTextPaths(rawPaths)
	if err != nil {
		return nil, err
	}
	query, _ := text.Get("query")
	err = searchValues(query, func(raw any) error {
		q, ok := raw.(string)
		if !ok || q == "" {
			return searchError("Expected nonempty text query strings")
		}
		s.queries = append(s.queries, q)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stage.compileText(s, paths)
}

func (s *textClause) scan(v any, path []string, visit func(string)) int {
	return scanSearchValues(v, path, func(value string) int { return s.analyzer.analyze(value, visit) })
}

func scanSearchValues(v any, path []string, visit func(string) int) int {
	switch v := v.(type) {
	case *types.Array:
		n := 0
		for i := range v.Len() {
			n += scanSearchValues(must.NotFail(v.Get(i)), path, visit)
		}
		return n
	case *types.Document:
		if len(path) > 0 {
			child, _ := v.Get(path[0])
			return scanSearchValues(child, path[1:], visit)
		}
	case string:
		if len(path) != 0 {
			return 0
		}
		return visit(v)
	}
	return 0
}

// Each field has its own document frequency and average length. Keep these
// statistics local to one invocation, including correlated lookup pipelines.
type bm25Field struct {
	docs, tokens int64
	base         int64
}

func (s *textClause) frequencies(doc *types.Document, path []string, state *searchState) int {
	freq := state.counts
	clear(freq)
	if query := state.synonyms[s]; query != nil {
		length := scanSearchValues(doc, path, func(value string) int { return query.count(value, s.analyzer, freq) })
		if query.err != nil {
			state.synonymErr = query.err
		}
		return length
	}
	if s.fuzzy != nil {
		if terms := state.cutoffs[s]; terms != nil {
			return s.scan(doc, path, func(token string) {
				for _, q := range terms {
					if q.minimum == 0 {
						continue
					}
					weight := q.weight(token, s.fuzzy)
					if weight > q.minimum || weight == q.minimum && token <= q.cutoff {
						freq[q.query] += weight
					}
				}
			})
		}
		expanded := state.expanded[s]
		return s.scan(doc, path, func(term string) {
			for query, weight := range expanded[term] {
				freq[query] += weight
			}
		})
	}
	return s.scan(doc, path, func(term string) {
		// Retain the query string instead of a slice of a large input field.
		if query, ok := s.terms[term]; ok {
			freq[query.word]++
		}
	})
}

func (s *textSearch) collectBM25(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, source *fusionPayloads, state *searchState) (types.DocumentsIterator, error) {
	state.fields = map[*textClause][]bm25Field{}
	state.frequencies.memory = make(map[int64]int64)
	var base int64
	for _, clause := range s.clauses {
		fields := make([]bm25Field, len(clause.paths))
		width := len(clause.terms)
		if q := state.synonyms[clause]; q != nil {
			width = max(q.groups, len(q.sequences))
		}
		for i := range fields {
			fields[i].base = base
			base += int64(width)
		}
		state.fields[clause] = fields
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
		// Fuzzy expansion already retained every document for replay.
		if len(s.fuzzy) == 0 {
			if _, err = source.add(ctx, doc); err != nil {
				return nil, err
			}
		}
		for clause, fields := range state.fields {
			for i, path := range clause.paths {
				length := clause.frequencies(doc, path, state)
				if state.synonymErr != nil {
					return nil, state.synonymErr
				}
				if length == 0 {
					continue
				}
				fields[i].docs++
				fields[i].tokens += int64(length)
				for term := range state.counts {
					slot := fields[i].base + clause.termSlot(term)
					if err := state.frequencies.increment(ctx, slot, s.disk, source.stats); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	replay := source.iterator(ctx)
	closer.Add(replay)
	return replay, nil
}

func (s *textClause) matchText(doc *types.Document, state *searchState) (float64, bool) {
	const k1, b = 1.2, 0.75
	clear(state.matched)
	var score float64
	for i, path := range s.paths {
		length := s.frequencies(doc, path, state)
		if len(state.counts) == 0 {
			continue
		}
		state.keys = state.keys[:0]
		for term := range state.counts {
			state.matched[term] = true
			state.keys = append(state.keys, term)
		}
		if state.fields == nil {
			continue
		}
		field := state.fields[s][i]
		avg := float64(field.tokens) / float64(field.docs)
		norm := k1 * (1 - b + b*float64(length)/avg)
		slices.Sort(state.keys)
		for _, term := range state.keys {
			n := state.frequencies.get(field.base + s.termSlot(term))
			idf := math.Log1p((float64(field.docs-n) + 0.5) / (float64(n) + 0.5))
			freq := state.counts[term]
			score += idf * freq / (freq + norm)
		}
	}
	required := len(s.terms)
	if query := state.synonyms[s]; query != nil {
		required = query.groups
	}
	return score, len(state.matched) > 0 && (!s.all || len(state.matched) == required)
}

func (s *textSearch) Process(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return s.ProcessWithStats(ctx, input, closer, nil)
}

func (s *textSearch) ProcessWithStats(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, stats *aggregations.StageExecutionStats) (types.DocumentsIterator, error) {
	payloads := &fusionPayloads{policy: s.disk, stats: stats}
	order := &fusionSorter{policy: s.disk, stats: stats, byScore: true}
	closer.Add(payloads, order)
	var matches int64
	sourceIndex := -1
	freq := &searchState{counts: map[string]float64{}, matched: map[string]bool{}}
	defer freq.frequencies.Close()
	defer func() {
		for _, q := range freq.synonyms {
			q.alternatives.Close()
		}
	}()
	if err := s.prepareSynonyms(ctx, freq, stats); err != nil {
		return nil, err
	}
	if len(s.fuzzy) > 0 {
		var err error
		input, err = s.expandFuzzy(ctx, input, closer, payloads, freq)
		if err != nil {
			return nil, err
		}
	}
	if !s.metaOnly && len(s.clauses) > 0 {
		var err error
		input, err = s.collectBM25(ctx, input, closer, payloads, freq)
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
		if freq.synonymErr != nil {
			return nil, freq.synonymErr
		}
		if freq.frequencies.err != nil {
			return nil, freq.frequencies.err
		}
		if !ok {
			continue
		}
		matches++
		if s.metaOnly {
			continue
		}
		// Ranked text searches already retained the input for field statistics.
		index := sourceIndex
		if len(s.clauses) == 0 {
			index, err = payloads.add(ctx, doc)
			if err != nil {
				return nil, err
			}
		}
		if err := order.add(ctx, fusionHit{payload: index, score: score}); err != nil {
			return nil, err
		}
	}
	meta := must.NotFail(types.NewDocument("count", must.NotFail(types.NewDocument(s.count, matches))))
	if s.metaOnly {
		result := iterator.Values(iterator.ForSlice([]*types.Document{meta}))
		closer.Add(result)
		return result, nil
	}
	result, err := rankedOutput(ctx, closer, order, payloads, func(doc *types.Document, score float64) *types.Document {
		out := doc.DeepCopy()
		out.SetSearchMetadata(score, meta)
		return out
	})
	if err != nil {
		return nil, err
	}
	return &aggregations.SearchOutput{DocumentsIterator: result, Metadata: meta}, nil
}

func (stage *textSearch) parseSearchEquals(raw any) (searchPredicate, error) {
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
	kind := ""
	switch value.(type) {
	case string:
		kind = "token"
	case bool:
		kind = "boolean"
	case int32, int64, float64:
		kind = "number"
	case time.Time:
		kind = "date"
	case types.ObjectID:
		kind = "objectId"
	case types.NullType:
	default:
		return nil, searchError("Unsupported equals value")
	}
	_, mapped := stage.mapping.resolve(path.Slice(), kind, "")
	return func(doc *types.Document, _ *searchState) (float64, bool) {
		if mapped && searchEquals(doc, path.Slice(), value) {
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
