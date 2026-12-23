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
	"testing"
)

// Compare the window matcher with every possible distinct assignment on
// small posting lists, including overlapping alternatives and stopword gaps.
func TestSearchPhraseDistance(t *testing.T) {
	for mask := 1; mask < 1<<12; mask++ {
		seq := []phrasePosition{{offset: 1}, {offset: 2}, {offset: 4}, {offset: 5}}
		postings := [][]int{{2}, nil, nil, nil}
		for bit := range 12 {
			if mask&(1<<bit) != 0 {
				postings[bit/4+1] = append(postings[bit/4+1], bit%4+1)
			}
		}
		best := 100
		for _, b := range postings[1] {
			for _, c := range postings[2] {
				for _, d := range postings[3] {
					if b == 2 || c == 2 || d == 2 || b == c || b == d || c == d {
						continue
					}
					best = min(best, max(1, b-2, c-4, d-5)-min(1, b-2, c-4, d-5))
				}
			}
		}
		for slop := 0; slop <= 6; slop++ {
			got := phraseDistance(context.Background(), seq, postings, 2, slop)
			if got != min(best, slop+1) {
				t.Fatalf("postings %v slop %d got %d best %d", postings, slop, got, best)
			}
		}
	}
}

// Compare grouped synonym outputs to the independent ordinary phrase
// matcher over every short two-word document and every anchor.
func TestSearchSynonymDistance(t *testing.T) {
	ctx := context.Background()
	q := &synonymQuery{ctx: ctx, starts: map[string][]synonymMatch{
		"a": {{"first", synonymWords{{"a"}}}, {"first", synonymWords{{"a"}, {"b"}}}},
		"b": {{"last", synonymWords{{"b"}}}, {"last", synonymWords{{"b"}, {"a"}}}},
	}}
	for mask := range 64 {
		f := synonymField{postings: map[string][]int{}}
		for i := range 6 {
			word := "a"
			if mask&(1<<i) != 0 {
				word = "b"
			}
			f.words = append(f.words, []string{word})
			f.postings[word] = append(f.postings[word], i)
		}
		for start, word := range f.words {
			if word[0] != "a" {
				continue
			}
			for slop := 1; slop <= 5; slop++ {
				best := slop + 1
				for _, expanded := range []string{"ab", "aba", "abb", "abba"} {
					seq := make([]phrasePosition, len(expanded))
					positions := make([][]int, len(expanded))
					for i, r := range expanded {
						seq[i].offset = i
						positions[i] = f.postings[string(r)]
					}
					best = min(best, phraseDistance(ctx, seq, positions, start, slop))
				}
				if best > slop {
					best = -1
				}
				got := f.distance(q, []string{"first", "last"}, start, slop)
				if got != best || q.err != nil {
					t.Fatalf("%v at %d slop %d got %d want %d err %v", f.words, start, slop, got, best, q.err)
				}
			}
		}
	}
}
