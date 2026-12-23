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
	"encoding/binary"
	"slices"
)

// Each state describes a partial phrase. Offsets are document positions
// minus expanded query positions. Only occurrences still reachable by
// later terms have to remain marked as used.
type synonymWindow struct {
	offset, low, high int
	used              string
}

func (w synonymWindow) bounds(n, slop int) (int, int) {
	return max(0, w.offset+w.high-slop), min(n, w.offset+w.low+slop+1)
}

// The first word anchors the match. For all subsequent words, a window
// may grow on either side, but the total spread cannot exceed slop.
func (w synonymWindow) extend(pos, slop int) (synonymWindow, bool) {
	shift := pos - w.offset
	if w.offset == 0 {
		w.low, w.high = shift, shift
	}
	w.low = min(w.low, shift)
	w.high = max(w.high, shift)
	if w.high-w.low > slop {
		return synonymWindow{}, false
	}
	w.offset++
	floor := w.offset + w.high - slop
	// Keep positions sorted so paths reaching the same window coalesce.
	var buf []byte
	added := pos < floor
	for i := 0; i < len(w.used); i += 4 {
		old := int(binary.LittleEndian.Uint32([]byte(w.used[i : i+4])))
		if old == pos {
			return synonymWindow{}, false
		}
		if old < floor {
			continue
		}
		if !added && pos < old {
			buf = binary.LittleEndian.AppendUint32(buf, uint32(pos))
			added = true
		}
		buf = append(buf, w.used[i:i+4]...)
	}
	if !added {
		buf = binary.LittleEndian.AppendUint32(buf, uint32(pos))
	}
	w.used = string(buf)
	return w, true
}

// Bound the active position sets independently of the spillable dictionary.
// Large slop and many repeated words can otherwise retain combinatorial
// numbers of partial assignments.
type synonymWindows struct {
	states map[synonymWindow]struct{}
	bytes  int
}

func (ws *synonymWindows) add(w synonymWindow) error {
	if ws.states == nil {
		ws.states = make(map[synonymWindow]struct{})
	}
	if _, ok := ws.states[w]; ok {
		return nil
	}
	ws.bytes += 80 + len(w.used)
	if ws.bytes > fusionPayloadLimit/4 {
		return searchError("Synonym phrase exceeded the position memory limit")
	}
	ws.states[w] = struct{}{}
	return nil
}

type synonymField struct {
	words    synonymWords
	postings map[string][]int
}

// Once a first word selects an alternative, consume only that rule's
// remaining words. Never combine fragments of different replacements.
func (f synonymField) follow(q *synonymQuery, first synonymWindow, tail synonymWords, slop int, next *synonymWindows) error {
	if len(tail) == 0 {
		return next.add(first)
	}
	states := synonymWindows{states: map[synonymWindow]struct{}{first: {}}}
	for i, forms := range tail {
		following := new(synonymWindows)
		if i == len(tail)-1 {
			following = next
		}
		for _, word := range forms {
			positions := f.postings[word]
			for partial := range states.states {
				if err := q.ctx.Err(); err != nil {
					return err
				}
				left, right := partial.bounds(len(f.words), slop)
				j, _ := slices.BinarySearch(positions, left)
				for _, p := range positions[j:] {
					if p >= right {
						break
					}
					if extended, ok := partial.extend(p, slop); ok {
						if err := following.add(extended); err != nil {
							return err
						}
					}
				}
			}
		}
		states = *following
		if len(states.states) == 0 {
			return nil
		}
	}
	return nil
}

func (f synonymField) distance(q *synonymQuery, sequence []string, start, slop int) int {
	current := synonymWindows{states: map[synonymWindow]struct{}{{}: {}}}
	for index, group := range sequence {
		var next synonymWindows
		for w := range current.states {
			lo, hi := w.bounds(len(f.words), slop)
			if index == 0 {
				lo, hi = start, start+1
			}
			for pos := lo; pos < hi; pos++ {
				if q.err = q.ctx.Err(); q.err != nil {
					return -1
				}
				first, ok := w.extend(pos, slop)
				if !ok {
					continue
				}
				q.atPosition(f.words[pos], func(id string, alternative synonymWords) {
					if id != group || w.offset+len(alternative)+len(sequence)-index-1 > len(f.words) {
						return
					}
					q.err = f.follow(q, first, alternative[1:], slop, &next)
				})
				if q.err != nil {
					return -1
				}
			}
		}
		current = next
		if len(current.states) == 0 {
			return -1
		}
	}
	best := slop
	for w := range current.states {
		best = min(best, w.high-w.low)
	}
	return best
}

// Count each anchor once at its best distance. Try narrow windows first
// so a large allowance does not make an exact match expensive.
func (q *synonymQuery) countSloppy(words synonymWords, freq *searchMatches) {
	f := synonymField{words: words, postings: map[string][]int{}}
	for i, forms := range words {
		for _, word := range forms {
			f.postings[word] = append(f.postings[word], i)
		}
	}
	for slot, sequence := range q.sequences {
		if len(sequence) > len(words) {
			continue
		}
		limit := min(q.slop, 2*(len(words)-1))
		for start := range words {
			for slop := min(1, limit); ; slop = min(limit, slop*2) {
				best := f.distance(q, sequence, start, slop)
				if q.err != nil {
					return
				}
				if best >= 0 {
					freq.add(q.slots[slot], 1/(1+float64(best)))
					if freq.presenceOnly || freq.err != nil {
						return
					}
					break
				}
				if slop == limit {
					break
				}
			}
		}
	}
}
