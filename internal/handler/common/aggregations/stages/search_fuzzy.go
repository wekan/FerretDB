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
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type fuzzyOptions struct{ edits, prefix, limit int }

func parseFuzzy(raw any) (*fuzzyOptions, error) {
	d, ok := raw.(*types.Document)
	if !ok {
		return nil, searchError("fuzzy requires an object")
	}
	opts := &fuzzyOptions{edits: 2, limit: 50}
	for _, key := range d.Keys() {
		v, _ := d.Get(key)
		n, err := handlerparams.GetWholeNumberParam(v)
		if err != nil || n < 0 || n > 2147483647 {
			return nil, searchError("Invalid fuzzy option: " + key)
		}
		switch key {
		case "maxEdits":
			if n < 1 || n > 2 {
				return nil, searchError("maxEdits must be 1 or 2")
			}
			opts.edits = int(n)
		case "maxExpansions":
			if n == 0 {
				return nil, searchError("maxExpansions must be positive")
			}
			opts.limit = int(n)
		case "prefixLength":
			opts.prefix = int(n)
		default:
			return nil, searchError("Unknown fuzzy option: " + key)
		}
	}
	return opts, nil
}

// Only diagonals within two edits of the main diagonal can match. Keep
// three rows for adjacent transpositions and a sentinel on each edge.
func fuzzyDistance(a, b []rune, k int) int {
	if len(a) > len(b)+k || len(b) > len(a)+k {
		return k + 1
	}
	var rows [3][7]int
	for i := 0; i <= len(a); i++ {
		row := &rows[i%3]
		for j := range row {
			row[j] = k + 1
		}
		best := k + 1
		for j := max(0, i-k); j <= min(len(b), i+k); j++ {
			d := j - i + 3
			if i == 0 || j == 0 {
				row[d] = i + j
			} else {
				prev := &rows[(i+2)%3]
				cost := 1
				if a[i-1] == b[j-1] {
					cost = 0
				}
				row[d] = min(prev[d]+cost, prev[d+1]+1, row[d-1]+1)
				if i >= 2 && j >= 2 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
					row[d] = min(row[d], rows[(i+1)%3][d]+1)
				}
			}
			best = min(best, row[d])
		}
		if best > k {
			return k + 1
		}
	}
	return rows[len(a)%3][len(b)-len(a)+3]
}

type fuzzyTerm struct {
	query    string
	chars    []rune
	variants map[string]float64
	limit    int
	cutoff   string
	minimum  float64
}

func (q *fuzzyTerm) weight(token string, opts *fuzzyOptions) float64 {
	n := utf8.RuneCountInString(token)
	if n > len(q.chars)+opts.edits || n < len(q.chars)-opts.edits {
		return 0
	}
	chars := []rune(token)
	prefix := min(opts.prefix, len(q.chars))
	if n < prefix || string(chars[:prefix]) != string(q.chars[:prefix]) {
		return 0
	}
	edits := fuzzyDistance(q.chars[prefix:], chars[prefix:], opts.edits)
	size := min(n, len(q.chars))
	if edits > opts.edits || edits >= size {
		return 0
	}
	return 1 - float64(edits)/float64(size)
}

// consider keeps the local top expansions. A discarded token already
// has limit distinct better tokens, so cannot qualify after merging.
func (q *fuzzyTerm) consider(token string, opts *fuzzyOptions) int64 {
	if _, seen := q.variants[token]; seen {
		return 0
	}
	weight := q.weight(token, opts)
	if weight == 0 {
		return 0
	}
	// Include both the candidate and the eventual reverse lookup entry.
	delta := int64(len(token)) + 192
	if len(q.variants) == opts.limit {
		worst, low := token, weight
		for term, w := range q.variants {
			if w < low || w == low && term > worst {
				worst, low = term, w
			}
		}
		if worst == token {
			return 0
		}
		delta -= int64(len(worst)) + 192
		delete(q.variants, worst)
	}
	q.variants[strings.Clone(token)] = weight
	return delta
}

// Sort by query ordinal, decreasing similarity and finally lexical
// order. Repeated occurrences of a variant are adjacent across runs.
func compareFuzzyKeys(a, b fusionHit) int {
	return cmp.Or(cmp.Compare(a.branch, b.branch), cmp.Compare(b.score, a.score), cmp.Compare(a.id.(string), b.id.(string)))
}

func flushFuzzyTerms(ctx context.Context, sorter *fusionSorter, queries []*fuzzyTerm) error {
	for i, q := range queries {
		for token, weight := range q.variants {
			if err := sorter.add(ctx, fusionHit{branch: i, id: token, score: weight}); err != nil {
				return err
			}
		}
		q.variants = make(map[string]float64)
	}
	if len(sorter.batch) > 0 {
		return sorter.flush(ctx)
	}
	return nil
}

// Replay visits the same corpus. The last selected (weight, token)
// therefore determines membership without retaining every expansion.
func fuzzyCutoffs(ctx context.Context, sorter *fusionSorter, queries []*fuzzyTerm) error {
	if err := sorter.finish(ctx); err != nil {
		return err
	}
	previous := -1
	count := 0
	for {
		h, err := sorter.next(ctx)
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}
		if err != nil {
			return err
		}
		q := queries[h.branch]
		if previous != h.branch {
			previous = h.branch
			count = 0
		}
		token := h.id.(string)
		if count >= q.limit || token == q.cutoff {
			continue
		}
		q.cutoff, q.minimum = token, h.score
		count++
	}
}

// Select expansions across the entire input before producing hits, so a
// later exact match can displace an earlier typo even in a negated clause.
func (s *textSearch) expandFuzzy(ctx context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser, source *fusionPayloads, state *searchState) (types.DocumentsIterator, error) {
	terms := map[*textClause][]*fuzzyTerm{}
	var queries []*fuzzyTerm
	sorter := &fusionSorter{policy: s.disk, stats: source.stats, compareKeys: compareFuzzyKeys}
	defer sorter.Close()
	var retained int64
	for _, clause := range s.fuzzy {
		for query := range clause.terms {
			q := &fuzzyTerm{query: query, chars: []rune(query), variants: map[string]float64{}, limit: clause.fuzzy.limit}
			queries = append(queries, q)
			terms[clause] = append(terms[clause], q)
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
		if s.discovered == nil {
			if _, err = source.add(ctx, doc); err != nil {
				return nil, err
			}
		}
		for clause, group := range terms {
			for _, path := range clause.paths {
				clause.scan(doc, path, func(token string) {
					if err != nil {
						return
					}
					for _, q := range group {
						retained += q.consider(token, clause.fuzzy)
						if retained > sorter.policy.memoryLimit {
							err = flushFuzzyTerms(ctx, sorter, queries)
							if err != nil {
								return
							}
							retained = 0
						}
					}
				})
				if err != nil {
					return nil, err
				}
			}
		}
	}
	if len(sorter.levels) > 0 {
		if retained > 0 {
			if err := flushFuzzyTerms(ctx, sorter, queries); err != nil {
				return nil, err
			}
		}
		if err := fuzzyCutoffs(ctx, sorter, queries); err != nil {
			return nil, err
		}
		state.cutoffs = terms
	} else {
		state.expanded = map[*textClause]map[string]map[string]float64{}
		for clause, queries := range terms {
			index := map[string]map[string]float64{}
			for _, q := range queries {
				for token, weight := range q.variants {
					if index[token] == nil {
						index[token] = map[string]float64{}
					}
					index[token][q.query] = weight
				}
			}
			state.expanded[clause] = index
		}
	}
	replay := source.iterator(ctx)
	closer.Add(replay)
	return replay, nil
}

// fuzzyMatches applies the same expansion selection to independent
// terms and to alternatives at a shared position, including after spill.
func (s *textClause) fuzzyMatches(token string, state *searchState, visit func(string, float64)) {
	if terms := state.cutoffs[s]; terms != nil {
		for _, q := range terms {
			if q.minimum == 0 {
				continue
			}
			weight := q.weight(token, s.fuzzy)
			if weight > q.minimum || weight == q.minimum && token <= q.cutoff {
				visit(q.query, weight)
			}
		}
		return
	}
	for query, weight := range state.expanded[s][token] {
		visit(query, weight)
	}
}

// A source word can match more than one query lemma, and vice versa.
// Keep the highest similarity for each query group at this position.
// Flush between positions and array elements so repetitions still count.
func (s *textClause) countFuzzyPositions(value string, state *searchState) int {
	best := map[int64]float64{}
	flush := func() {
		for slot, weight := range best {
			state.counts.add(slot, weight)
		}
		clear(best)
	}
	consider := func(query string, weight float64) {
		for _, slot := range s.alternatives[query] {
			best[slot] = max(best[slot], weight)
		}
	}
	length, last := 0, -1
	s.analyzer.positions(value, func(term string, pos int) {
		if pos != last {
			flush()
			length++
			last = pos
		}
		s.fuzzyMatches(term, state, consider)
	})
	flush()
	return length
}
