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
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var cjkStopWords = loadStopWords("cjk")

// SearchCJK emits overlapping pairs across adjacent East Asian scripts.
// An isolated character has no pair and is emitted on its own.
func SearchCJK(value string, emit func(string)) {
	var previous rune
	var paired bool
	var word strings.Builder
	length := 0
	flushWord := func() {
		if length != 0 && !cjkStopWords[word.String()] {
			emit(word.String())
		}
		word.Reset()
		length = 0
	}
	flushPair := func() {
		if previous != 0 && !paired {
			emit(string(previous))
		}
		previous, paired = 0, false
	}
	for len(value) > 0 {
		r, n := utf8.DecodeRuneInString(value)
		switch {
		case r >= 0xff01 && r <= 0xff5e:
			r -= 0xfee0
		case r >= 0xff65 && r <= 0xff9f:
			// Compose half-width katakana with a following voiced or semi-voiced
			// mark. Restrict compatibility folding to kana to preserve other text.
			next, size := utf8.DecodeRuneInString(value[n:])
			if next == 0xff9e || next == 0xff9f {
				composed := norm.NFKC.String(value[:n+size])
				if utf8.RuneCountInString(composed) == 1 {
					n += size
					r, _ = utf8.DecodeRuneInString(composed)
					break
				}
			}
			r, _ = utf8.DecodeRuneInString(norm.NFKC.String(value[:n]))
		}
		value = value[n:]
		if unicode.IsOneOf(cjkScripts, r) || r == 'ー' || r == '々' {
			if length != 0 {
				flushWord()
			}
			if previous != 0 {
				emit(string([]rune{previous, r}))
				paired = true
			}
			previous = r
			continue
		}
		flushPair()
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) {
			flushWord()
			continue
		}
		if length == 255 {
			flushWord()
		}
		word.WriteRune(unicode.ToLower(r))
		length++
	}
	flushPair()
	flushWord()
}

var cjkScripts = []*unicode.RangeTable{unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul}
