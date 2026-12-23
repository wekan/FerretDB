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

// Each position contains alternative forms of one searchable word.
type synonymWords [][]string

func (a *textAnalyzer) synonymWords(value string) synonymWords {
	var words synonymWords
	last := -1
	a.positions(value, func(term string, pos int) {
		if len(words) == 0 || pos != last {
			words = append(words, []string{term})
			last = pos
			return
		}
		i := len(words) - 1
		if !slices.Contains(words[i], term) {
			words[i] = append(words[i], term)
		}
	})
	return words
}

func (words synonymWords) matchesPrefix(phrase synonymWords) bool {
	if len(words) < len(phrase) {
		return false
	}
	for i, forms := range phrase {
		if !slices.ContainsFunc(forms, func(term string) bool { return slices.Contains(words[i], term) }) {
			return false
		}
	}
	return true
}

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

func (src synonymSource) phrases(doc *types.Document, key string) ([]synonymWords, error) {
	raw, _ := doc.Get(key)
	list, ok := raw.(*types.Array)
	if !ok || list.Len() == 0 {
		return nil, searchError("Expected a nonempty synonym " + key + " array")
	}
	var phrases []synonymWords
	for i := range list.Len() {
		value, _ := must.NotFail(list.Get(i)).(string)
		if strings.TrimSpace(value) == "" {
			return nil, searchError("Invalid synonym phrase")
		}
		words := src.analyzer.synonymWords(value)
		if len(words) == 0 {
			return nil, searchError("Synonym phrase has no searchable terms")
		}
		phrases = append(phrases, words)
	}
	return phrases, nil
}

func (src synonymSource) rule(doc *types.Document) ([]synonymWords, []synonymWords, error) {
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
	words   synonymWords
	longest int
}
type synonymPlan struct {
	sequences [][]synonymPosition
	starts    map[string][]*synonymPosition
}

func planSynonyms(clause *textClause) *synonymPlan {
	plan := &synonymPlan{starts: map[string][]*synonymPosition{}}
	for _, raw := range clause.queries {
		words := clause.analyzer.synonymWords(raw)
		positions := make([]synonymPosition, len(words))
		for i, forms := range words {
			for _, word := range forms {
				positions[i].words = words[i:]
				plan.starts[word] = append(plan.starts[word], &positions[i])
			}
		}
		plan.sequences = append(plan.sequences, positions)
	}
	return plan
}

func (p *synonymPlan) consider(input []synonymWords) bool {
	relevant := false
	for _, phrase := range input {
		for _, first := range phrase[0] {
			for _, pos := range p.starts[first] {
				if len(phrase) >= pos.longest && pos.words.matchesPrefix(phrase) {
					pos.longest = len(phrase)
					relevant = true
				}
			}
		}
	}
	return relevant
}

type synonymMatch struct {
	group string
	words synonymWords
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
func synonymKey[T ~[]string | synonymWords](words T) string {
	return string(must.NotFail(json.Marshal(words)))
}

func compareSynonyms(a, b fusionHit) int {
	return cmp.Or(cmp.Compare(a.id.(string), b.id.(string)), cmp.Compare(a.branch, b.branch))
}

// Index only the first position. Keeping the remaining positions grouped
// avoids multiplying alternatives for every ambiguous word in the phrase.
func (q *synonymQuery) addAlternative(id int, words synonymWords) error {
	entry := slices.Clone(words)
	for _, first := range words[0] {
		entry[0] = []string{first}
		if err := q.alternatives.add(q.ctx, fusionHit{id: synonymKey(entry), branch: id}); err != nil {
			return err
		}
	}
	return nil
}

func (q *synonymQuery) compile(plan *synonymPlan, phrase bool, src synonymSource, rules *fusionPayloads) error {
	ids := map[string]int{}
	selected := map[string][]int{}
	var groups []synonymWords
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
				groups = append(groups, pos.words[:size])
				if pos.longest > 0 {
					for _, first := range pos.words[0] {
						selected[first] = append(selected[first], id)
					}
				}
				if pos.longest == 0 {
					if err := q.addAlternative(id, pos.words[:size]); err != nil {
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
			for _, first := range words[0] {
				for _, id := range selected[first] {
					if seen[id] || len(groups[id]) != len(words) || !groups[id].matchesPrefix(words) {
						continue
					}
					seen[id] = true
					for _, alternative := range output {
						if err := q.addAlternative(id, alternative); err != nil {
							return err
						}
					}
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
		var words synonymWords
		if err := json.Unmarshal([]byte(key), &words); err != nil {
			return err
		}
		q.starts[words[0][0]] = append(q.starts[words[0][0]], synonymMatch{strconv.Itoa(group), words})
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
func (q *synonymQuery) alternativesFor(first string, visit func(string, synonymWords)) {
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
	prefix := synonymKey(synonymWords{{first}})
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
		var phrase synonymWords
		if q.err = json.Unmarshal([]byte(key), &phrase); q.err != nil {
			return
		}
		visit(strconv.Itoa(group), phrase)
		if q.err != nil {
			return
		}
	}
}

func (q *synonymQuery) atPosition(forms []string, visit func(string, synonymWords)) {
	for _, first := range forms {
		q.alternativesFor(first, visit)
		if q.err != nil {
			return
		}
	}
}

func (q *synonymQuery) matches(words synonymWords, visit func(string, int)) {
	q.atPosition(words[0], func(group string, phrase synonymWords) {
		if words.matchesPrefix(phrase) {
			visit(group, len(phrase))
		}
	})
}

func (q *synonymQuery) count(value string, a *textAnalyzer, freq *searchMatches) int {
	words := a.synonymWords(value)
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
	seen := map[[2]int]bool{}
	for i := range words {
		clear(seen)
		q.matches(words[i:], func(group string, size int) {
			id, _ := strconv.Atoi(group)
			key := [2]int{id, size}
			if !seen[key] {
				seen[key] = true
				freq.add(q.slots[id], 1)
			}
		})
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
