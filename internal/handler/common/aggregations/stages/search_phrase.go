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
	"slices"
)

type phrasePosition struct {
	offset int
	terms  []string
}

func (s *textClause) compilePositions(a *textAnalyzer) {
	ids := map[string]bool{}
	if s.phrase {
		s.sequences = [][]phrasePosition{}
	} else {
		s.alternatives = map[string][]int64{}
	}
	for _, raw := range s.queries {
		var seq []phrasePosition
		a.positions(raw, func(term string, pos int) {
			if len(seq) == 0 || seq[len(seq)-1].offset != pos {
				seq = append(seq, phrasePosition{offset: pos})
			}
			s.terms[term] = 0
			last := &seq[len(seq)-1]
			last.terms = append(last.terms, term)
		})
		if len(seq) == 0 {
			continue
		}
		if s.phrase {
			s.sequences = append(s.sequences, seq)
			s.groups++
			continue
		}
		for _, p := range seq {
			slices.Sort(p.terms)
			key := synonymKey(p.terms)
			if _, ok := ids[key]; ok {
				continue
			}
			slot := int64(s.groups)
			ids[key] = true
			s.groups++
			for _, term := range p.terms {
				s.alternatives[term] = append(s.alternatives[term], slot)
			}
		}
	}
}

// Count one source word once even if multiple lemmas hit the same slot.
// Each string in an array has its own positions and phrase boundaries.
func (s *textClause) countPositions(value string, freq *searchMatches) int {
	length, last := 0, -1
	seen := map[int64]int{}
	postings := map[string][]int{}
	s.analyzer.positions(value, func(term string, pos int) {
		if pos != last {
			length++
			last = pos
		}
		if s.phrase {
			if _, ok := s.terms[term]; ok {
				postings[term] = append(postings[term], pos)
			}
			return
		}
		for _, slot := range s.alternatives[term] {
			if seen[slot] != pos {
				freq.add(slot, 1)
				seen[slot] = pos
			}
		}
	})
	for slot, seq := range s.sequences {
		if len(seq) > length {
			continue
		}
		positions := make([][]int, len(seq))
		for i, p := range seq {
			if len(p.terms) == 1 {
				positions[i] = postings[p.terms[0]]
			} else {
				for _, term := range p.terms {
					positions[i] = append(positions[i], postings[term]...)
				}
				slices.Sort(positions[i])
				positions[i] = slices.Compact(positions[i])
			}
			if len(positions[i]) == 0 {
				break
			}
		}
		if len(positions[len(seq)-1]) == 0 {
			continue
		}
		for _, start := range positions[0] {
			if freq.ctx != nil && freq.ctx.Err() != nil {
				freq.err = freq.ctx.Err()
				return length
			}
			distance := phraseDistance(freq.ctx, seq, positions, start, s.slop)
			if distance <= s.slop {
				freq.add(int64(slot), 1/(1+float64(distance)))
				if freq.presenceOnly {
					return length
				}
			}
		}
	}
	return length
}

// Slop is the spread of document positions minus query positions. An
// adjacent transposition costs two. Anchor the first word and consider
// only windows whose lower edge is an actual offset in the postings.
func phraseDistance(ctx context.Context, seq []phrasePosition, positions [][]int, start, slop int) int {
	anchor := start - seq[0].offset
	exact := true
	for i := 1; i < len(seq); i++ {
		if _, ok := slices.BinarySearch(positions[i], anchor+seq[i].offset); !ok {
			exact = false
			break
		}
	}
	if exact {
		return 0
	}
	if slop == 0 {
		return 1
	}
	best := slop + 1
	owner := map[int]int{}
	visited := map[int]bool{}
	type edge struct{ word, pos, parent int }
	var queue []edge
	low, high := anchor-slop, anchor
	for low <= anchor && high <= anchor+slop {
		if ctx != nil && ctx.Err() != nil {
			return best
		}
		nextHigh := anchor + slop + 1
		clear(owner)
		owner[start] = 0
		// Augment the assignment when two query words compete for the same
		// document position. Repeated terms cannot reuse one occurrence.
		assign := func(word int) bool {
			queue = append(queue[:0], edge{word: word, parent: -1})
			for head := 0; head < len(queue); head++ {
				if ctx != nil && ctx.Err() != nil {
					return false
				}
				i := queue[head].word
				offset := seq[i].offset
				j, _ := slices.BinarySearch(positions[i], low+offset)
				for _, pos := range positions[i][j:] {
					if pos-offset > high {
						nextHigh = min(nextHigh, pos-offset)
						break
					}
					if visited[pos] || pos == start {
						continue
					}
					visited[pos] = true
					if previous, used := owner[pos]; used {
						queue = append(queue, edge{word: previous, pos: pos, parent: head})
						continue
					}
					// Walk the alternating path back to the unassigned word.
					for k := head; k >= 0; k = queue[k].parent {
						owner[pos] = queue[k].word
						pos = queue[k].pos
					}
					return true
				}
			}
			return false
		}
		matched := true
		for i := 1; i < len(seq); i++ {
			clear(visited)
			if !assign(i) {
				matched = false
				break
			}
		}
		if !matched {
			// Widen only to the next available posting. Narrowing the
			// left side cannot make an infeasible assignment feasible.
			high = nextHigh
			low = max(low, high-slop)
			continue
		}
		minShift := anchor
		for pos, i := range owner {
			minShift = min(minShift, pos-seq[i].offset)
		}
		best = min(best, high-minShift)
		if best == 1 {
			return best
		}
		low = minShift + 1
	}
	return best
}
