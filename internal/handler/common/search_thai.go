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

package common

import (
	_ "embed"
	"strings"
	"sync"
	"unicode"
)

//go:embed thai.txt
var thaiVocabulary string

type thaiDictionary struct {
	words   map[string]bool
	longest int
}

var thaiLexicon = sync.OnceValue(func() thaiDictionary {
	d := thaiDictionary{words: make(map[string]bool)}
	for word := range strings.FieldsSeq(thaiVocabulary) {
		d.words[word] = true
		d.longest = max(d.longest, len(word))
	}
	// The JDK Thai word iterator used by Lucene splits this ICU compound.
	delete(d.words, "ทำงาน")
	return d
})

var thaiStops = loadStopWords("thai")

// segmentThai minimizes unknown characters, then dictionary word count.
// Thai letters and marks all occupy three UTF-8 bytes. Keep only the best
// step per character and reuse a window of suffix costs for long inputs.
func segmentThai(text string, emit func(string)) {
	d := thaiLexicon()
	type cost struct{ unknown, words int }
	window := d.longest/3 + 1
	costs := make([]cost, window)
	steps := make([]byte, len(text)/3)
	for i := len(steps) - 1; i >= 0; i-- {
		best := costs[(i+1)%window]
		best.unknown++
		for j := i + 1; j <= len(steps) && j-i < window; j++ {
			if !d.words[text[i*3:j*3]] {
				continue
			}
			next := costs[j%window]
			next.words++
			if next.unknown < best.unknown || next.unknown == best.unknown && next.words <= best.words {
				best = next
				steps[i] = byte(j - i)
			}
		}
		costs[i%window] = best
	}
	for i := 0; i < len(steps); {
		j := i + int(steps[i])
		if j == i {
			j++
			for j < len(steps) && steps[j] == 0 {
				j++
			}
		}
		emit(text[i*3 : j*3])
		i = j
	}
}

func normalizeThai(value string) string {
	out := make([]rune, 0, len(value)/3)
	for _, r := range value {
		n := len(out)
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			continue
		}
		if n > 0 {
			prev := out[n-1]
			switch {
			case r == prev && unicode.IsMark(r) && unicode.In(r, unicode.Thai):
				continue
			case r == 'เ' && prev == 'เ':
				out[n-1] = 'แ'
				continue
			case r == 'ๅ' && prev != 'ฤ' && prev != 'ฦ':
				r = 'า'
			case r == 'า' && prev == 'ํ':
				out[n-1] = 'ำ'
				continue
			case r == 'า' && n >= 2 && out[n-2] == 'ํ' && prev >= '่' && prev <= '๋':
				out[n-2], out[n-1] = prev, 'ำ'
				continue
			case prev >= '่' && prev <= '๋' && (r == 'ั' || r >= 'ิ' && r <= 'ู'):
				out[n-1], r = r, prev
			}
		}
		out = append(out, decimalASCII(unicode.ToLower(r)))
	}
	return string(out)
}

// SearchThai analyzes mixed Thai and Latin text for lucene.thai.
func SearchThai(value string, emit func(string)) {
	text := normalizeThai(value)
	last := ""
	send := func(word string) {
		last = word
		if !thaiStops[word] {
			emit(word)
		}
	}
	start := 0
	thai := false
	flush := func(end int) {
		if start == end {
			return
		}
		if thai {
			segmentThai(text[start:end], send)
		} else {
			send(text[start:end])
		}
	}
	for i, r := range text {
		if r == 'ๆ' || !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)) {
			if r == '.' && start < i && !thai && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9' {
				continue
			}
			flush(i)
			if r == 'ๆ' && last != "" {
				send(last)
			}
			start = i + len(string(r))
			continue
		}
		current := unicode.In(r, unicode.Thai)
		if current != thai {
			flush(i)
			start = i
			thai = current
		}
	}
	flush(len(text))
}
