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
)

// decimalASCII folds Unicode decimal digits, including adjacent sets of
// mathematical digits in a single range, to the equivalent ASCII digit.
func decimalASCII(r rune) rune {
	if r < 128 || !unicode.IsDigit(r) {
		return r
	}
	first := r
	for unicode.IsDigit(first - 1) {
		first--
	}
	return '0' + (r-first)%10
}

// arabicSearchFilter implements the light affix removal used by the named
// analyzer. Custom Snowball filters use the separate Arabic stemmer.
func arabicSearchFilter() func(string) string {
	stops := loadStopWords("arabic")
	return func(word string) string {
		word = strings.Map(decimalASCII, strings.ToLower(word))
		if stops[word] {
			return ""
		}
		word = strings.Map(normalizeArabic, word)
		for _, prefix := range []string{"ال", "وال", "بال", "كال", "فال", "لل", "و"} {
			if rest, ok := strings.CutPrefix(word, prefix); ok {
				minLen := 2
				if prefix == "و" {
					minLen = 3
				}
				if utf8.RuneCountInString(rest) >= minLen {
					word = rest
					break
				}
			}
		}
		// Suffixes can stack. Preserve at least two letters of the stem.
		for _, suffix := range []string{"ها", "ان", "ات", "ون", "ين", "يه", "ه", "ي"} {
			if rest, ok := strings.CutSuffix(word, suffix); ok && utf8.RuneCountInString(rest) >= 2 {
				word = rest
			}
		}
		return word
	}
}

func irishSearchFilter() func(string) string {
	stops := loadStopWords("irish")
	stem := SearchStemmer("irish")
	return func(word string) string {
		word = strings.Trim(word, "'’")
		switch word {
		case "h", "H", "n", "N", "t", "T":
			return ""
		}
		word = stripElision(word, "dDmMbB")
		// Mark a mutation before lowercasing so Snowball can remove it.
		if len(word) > 1 && (word[0] == 'n' || word[0] == 't') {
			if vowel, _ := utf8.DecodeRuneInString(word[1:]); strings.ContainsRune("AEIOUÁÉÍÓÚ", vowel) {
				word = word[:1] + "-" + word[1:]
			}
		}
		word = strings.ToLower(word)
		if word == "" || stops[word] {
			return ""
		}
		return stem(word)
	}
}

// stripElision recognizes a single ASCII article and either apostrophe.
func stripElision(word, articles string) string {
	if len(word) > 1 && strings.IndexByte(articles, word[0]) >= 0 {
		if sep, size := utf8.DecodeRuneInString(word[1:]); sep == '\'' || sep == '’' {
			return word[1+size:]
		}
	}
	return word
}

func normalizeArabic(r rune) rune {
	switch r {
	case 'آ', 'أ', 'إ':
		return 'ا'
	case 'ى':
		return 'ي'
	case 'ة':
		return 'ه'
	case 'ـ':
		return -1
	}
	if r >= '\u064b' && r <= '\u0652' {
		return -1
	}
	return r
}
