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
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type synonymSource struct {
	collection string
	analyzer   *textAnalyzer
}

func (s *textSearch) parseSynonyms(def *types.Document, registry analyzerRegistry) error {
	s.synonyms = map[string]synonymSource{}
	return analyzerObjects(def, "synonyms", func(spec *types.Document) error {
		raw, _ := spec.Get("name")
		name, _ := raw.(string)
		raw, _ = spec.Get("analyzer")
		key, _ := raw.(string)
		a := registry[key]
		if spec.Len() != 3 || name == "" || s.synonyms[name].analyzer != nil || a == nil || a.hasGrams {
			return searchError("Invalid synonym name or analyzer")
		}
		raw, _ = spec.Get("source")
		src, ok := raw.(*types.Document)
		if !ok || src.Len() != 1 {
			return searchError("Expected synonym source collection")
		}
		raw, _ = src.Get("collection")
		coll, _ := raw.(string)
		if coll == "" || strings.HasPrefix(coll, "system.") || strings.HasPrefix(coll, backends.ReservedPrefix) {
			return searchError("Invalid synonym source collection")
		}
		s.synonyms[name] = synonymSource{coll, a}
		return nil
	})
}

func (src synonymSource) phrases(doc *types.Document, key string) ([][]string, error) {
	raw, _ := doc.Get(key)
	list, ok := raw.(*types.Array)
	if !ok || list.Len() == 0 {
		return nil, searchError("Expected a nonempty synonym " + key + " array")
	}
	var phrases [][]string
	for i := range list.Len() {
		value, _ := must.NotFail(list.Get(i)).(string)
		if strings.TrimSpace(value) == "" {
			return nil, searchError("Invalid synonym phrase")
		}
		var words []string
		src.analyzer.analyze(value, func(word string) { words = append(words, word) })
		if len(words) == 0 {
			return nil, searchError("Synonym phrase has no searchable terms")
		}
		phrases = append(phrases, words)
	}
	return phrases, nil
}

func (src synonymSource) rule(doc *types.Document) ([][]string, [][]string, error) {
	output, err := src.phrases(doc, "synonyms")
	if err != nil {
		return nil, nil, err
	}
	kind, _ := doc.Get("mappingType")
	switch kind {
	case "equivalent":
		if doc.Has("input") {
			return nil, nil, searchError("Equivalent synonyms cannot specify input")
		}
		return output, output, nil
	case "explicit":
		input, err := src.phrases(doc, "input")
		return input, output, err
	default:
		return nil, nil, searchError("Expected explicit or equivalent synonym mappingType")
	}
}

// Keep one longest input length per position in the query, independent
// of the size of the source collection.
type synonymPosition struct {
	words   []string
	longest int
}
type synonymPlan struct {
	sequences [][]synonymPosition
	starts    map[string][]*synonymPosition
}

func planSynonyms(clause *textClause) *synonymPlan {
	plan := &synonymPlan{starts: map[string][]*synonymPosition{}}
	for _, raw := range clause.queries {
		var words []string
		clause.analyzer.analyze(raw, func(word string) { words = append(words, word) })
		positions := make([]synonymPosition, len(words))
		for i, word := range words {
			positions[i].words = words[i:]
			plan.starts[word] = append(plan.starts[word], &positions[i])
		}
		plan.sequences = append(plan.sequences, positions)
	}
	return plan
}

func (p *synonymPlan) consider(input [][]string) bool {
	relevant := false
	for _, phrase := range input {
		for _, pos := range p.starts[phrase[0]] {
			if len(phrase) >= pos.longest && len(phrase) <= len(pos.words) && slices.Equal(pos.words[:len(phrase)], phrase) {
				pos.longest = len(phrase)
				relevant = true
			}
		}
	}
	return relevant
}

type synonymMatch struct {
	group string
	words []string
}

type synonymQuery struct {
	slop         int
	slots        []int64
	starts       map[string][]synonymMatch
	sequences    [][]string
	groups       int
	alternatives fusionSorter
	ctx          context.Context
	err          error
}

// Encoding the token array preserves boundaries even when the analyzer
// produces punctuation, spaces or embedded separators.
func synonymKey(words []string) string { return string(must.NotFail(json.Marshal(words))) }

func compareSynonyms(a, b fusionHit) int {
	return cmp.Or(cmp.Compare(a.id.(string), b.id.(string)), cmp.Compare(a.branch, b.branch))
}

func (q *synonymQuery) compile(plan *synonymPlan, phrase bool, src synonymSource, rules *fusionPayloads) error {
	ids := map[string]int{}
	for _, positions := range plan.sequences {
		var sequence []string
		for len(positions) > 0 {
			pos := positions[0]
			size := max(1, pos.longest)
			key := synonymKey(pos.words[:size])
			id, seen := ids[key]
			if !seen {
				id = q.groups
				q.groups++
				ids[key] = id
				if pos.longest == 0 {
					if err := q.alternatives.add(q.ctx, fusionHit{id: key, branch: id}); err != nil {
						return err
					}
				}
			}
			sequence = append(sequence, strconv.Itoa(id))
			positions = positions[size:]
		}
		if phrase && len(sequence) > 0 {
			q.sequences = append(q.sequences, sequence)
		}
	}
	// Decimal group and phrase IDs previously sorted as strings.
	width := max(q.groups, len(q.sequences))
	names := make([]string, width)
	for i := range names {
		names[i] = strconv.Itoa(i)
	}
	slices.Sort(names)
	q.slots = make([]int64, width)
	for slot, name := range names {
		id, _ := strconv.Atoi(name)
		q.slots[id] = int64(slot)
	}
	for i := range rules.count {
		doc, err := rules.read(q.ctx, i)
		if err != nil {
			return err
		}
		input, output, err := src.rule(doc)
		if err != nil {
			return err
		}
		seen := map[int]bool{}
		for _, words := range input {
			id, ok := ids[synonymKey(words)]
			if !ok || seen[id] {
				continue
			}
			seen[id] = true
			for _, alternative := range output {
				if err := q.alternatives.add(q.ctx, fusionHit{id: synonymKey(alternative), branch: id}); err != nil {
					return err
				}
			}
		}
	}
	if err := q.alternatives.finish(q.ctx); err != nil {
		return err
	}
	if q.alternatives.result != nil {
		return nil
	}
	// Keep the usual first-token lookup for small dictionaries. Release
	// each encoded key as it is converted to the in-memory representation.
	q.starts = map[string][]synonymMatch{}
	var prev string
	group := -1
	for i, h := range q.alternatives.batch {
		q.alternatives.batch[i] = fusionHit{}
		key := h.id.(string)
		if key == prev && group == h.branch {
			continue
		}
		prev, group = key, h.branch
		var words []string
		if err := json.Unmarshal([]byte(key), &words); err != nil {
			return err
		}
		q.starts[words[0]] = append(q.starts[words[0]], synonymMatch{strconv.Itoa(group), words})
	}
	q.alternatives.batch = nil
	return nil
}

func (q *synonymQuery) at(i int) fusionHit {
	var h fusionHit
	h, q.err = q.alternatives.read(q.ctx, q.alternatives.result, i)
	return h
}

// Binary-search the sorted alternatives by first word. Identical rules
// are adjacent, including duplicates from separate spill runs.
func (q *synonymQuery) alternativesFor(first string, visit func(string, []string)) {
	if q.err != nil {
		return
	}
	if q.starts != nil {
		for _, match := range q.starts[first] {
			visit(match.group, match.words)
			if q.err != nil {
				return
			}
		}
		return
	}
	prefix := synonymKey([]string{first})
	prefix = prefix[:len(prefix)-1]
	n := q.alternatives.result.count
	lo, hi := 0, n
	for lo < hi {
		mid := lo + (hi-lo)/2
		h := q.at(mid)
		if q.err != nil {
			return
		}
		if h.id.(string) < prefix {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	var prev string
	group := -1
	for i := lo; i < n; i++ {
		h := q.at(i)
		if q.err != nil {
			return
		}
		key := h.id.(string)
		if !strings.HasPrefix(key, prefix) {
			break
		}
		if key == prev && h.branch == group {
			continue
		}
		prev, group = key, h.branch
		var phrase []string
		if q.err = json.Unmarshal([]byte(key), &phrase); q.err != nil {
			return
		}
		visit(strconv.Itoa(group), phrase)
		if q.err != nil {
			return
		}
	}
}

func (q *synonymQuery) matches(words []string, visit func(string, int)) {
	q.alternativesFor(words[0], func(group string, phrase []string) {
		if len(phrase) <= len(words) && slices.Equal(phrase, words[:len(phrase)]) {
			visit(group, len(phrase))
		}
	})
}

func (q *synonymQuery) count(value string, a *textAnalyzer, freq *searchMatches) int {
	var words []string
	a.analyze(value, func(word string) { words = append(words, word) })
	if q.slop > 0 {
		q.countSloppy(words, freq)
		return len(words)
	}
	if len(q.sequences) > 0 {
		// Track reachable end positions instead of enumerating the Cartesian
		// product of alternatives for a multi-term phrase.
		ends, next := map[int]bool{}, map[int]bool{}
		for index, sequence := range q.sequences {
			clear(ends)
			for i := range words {
				ends[i] = true
			}
			for _, group := range sequence {
				clear(next)
				for pos := range ends {
					if pos >= len(words) {
						continue
					}
					q.matches(words[pos:], func(id string, size int) {
						if id == group {
							next[pos+size] = true
						}
					})
				}
				ends, next = next, ends
				if len(ends) == 0 {
					break
				}
			}
			if len(ends) > 0 {
				freq.add(q.slots[index], float64(len(ends)))
			}
		}
		return len(words)
	}
	for i := range words {
		q.matches(words[i:], func(group string, _ int) { id, _ := strconv.Atoi(group); freq.add(q.slots[id], 1) })
	}
	return len(words)
}

func (s *textSearch) prepareSynonyms(ctx context.Context, state *searchState, stats *aggregations.StageExecutionStats) error {
	plans := map[string]map[*textClause]*synonymPlan{}
	for _, clause := range s.clauses {
		if clause.synonym == "" {
			continue
		}
		if plans[clause.synonym] == nil {
			plans[clause.synonym] = map[*textClause]*synonymPlan{}
		}
		plans[clause.synonym][clause] = planSynonyms(clause)
	}
	if len(plans) == 0 {
		return nil
	}
	state.synonyms = map[*textClause]*synonymQuery{}
	for name, group := range plans {
		if err := s.compileSynonyms(ctx, state, stats, s.synonyms[name], group); err != nil {
			return err
		}
	}
	return nil
}

func (s *textSearch) compileSynonyms(ctx context.Context, state *searchState, stats *aggregations.StageExecutionStats, src synonymSource, plans map[*textClause]*synonymPlan) error {
	if src.analyzer == nil || s.open == nil {
		return searchError("Unknown synonym mapping")
	}
	it, err := s.open(ctx, src.collection)
	if err != nil {
		return err
	}
	defer it.Close()
	rules := &fusionPayloads{policy: s.disk, stats: stats}
	defer rules.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, doc, err := it.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return err
		}
		input, _, err := src.rule(doc)
		if err != nil {
			return err
		}
		relevant := false
		for _, plan := range plans {
			if plan.consider(input) {
				relevant = true
			}
		}
		if relevant {
			if _, err := rules.add(ctx, doc); err != nil {
				return err
			}
		}
	}
	for clause, plan := range plans {
		q := &synonymQuery{slop: clause.slop, ctx: ctx, alternatives: fusionSorter{policy: s.disk, stats: stats, compareKeys: compareSynonyms}}
		state.synonyms[clause] = q
		if err := q.compile(plan, clause.phrase, src, rules); err != nil {
			return err
		}
	}
	return nil
}
