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
