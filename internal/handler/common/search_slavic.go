/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements.  See the NOTICE file distributed with
 * this work for additional information regarding copyright ownership.
 * The ASF licenses this file to You under the Apache License, Version 2.0
 * (the "License"); you may not use this file except in compliance with
 * the License.  You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */
// Adapted from Apache Lucene Bulgarian and Czech light stemmers for Go.
package common

import (
	"strings"
	"unicode/utf8"
)

func lightSearchFilter(name string, stem func(string) string) func(string) string {
	stops := loadStopWords(name)
	return func(word string) string {
		word = strings.ToLower(word)
		if stops[word] {
			return ""
		}
		return stem(word)
	}
}

var czechCases = newSuffixTable(suffixGroup{anywhere, "", `
 atech ětem etem atům
 ech ich ích ého ěmi emi ému ěte ete ěti eti ího iho ími ímu imu ách ata aty ých ama ami ové ovi ými
 em es ém ím ům at ám os us ým mi ou
 a e i o u ů y á é í ý ě`})

func stemCzech(word string) string {
	// Case stripping must retain three letters. A shorter suffix may
	// still apply when the longest one would leave too little.
	limit := 0
	for range 3 {
		_, size := utf8.DecodeRuneInString(word[limit:])
		limit += size
	}
	c := suffixCursor{word: word, end: len(word)}
	c.apply(czechCases, limit)
	word = c.word
	if utf8.RuneCountInString(word) > 5 {
		for _, ending := range []string{"ov", "in", "ův"} {
			if root, ok := strings.CutSuffix(word, ending); ok {
				word = root
				break
			}
		}
	}
	s := []rune(word)
	n := len(s)
	if n == 0 {
		return ""
	}
	switch {
	case strings.HasSuffix(word, "čt"):
		return strings.TrimSuffix(word, "čt") + "ck"
	case strings.HasSuffix(word, "št"):
		return strings.TrimSuffix(word, "št") + "sk"
	case s[n-1] == 'c' || s[n-1] == 'č':
		s[n-1] = 'k'
	case s[n-1] == 'z' || s[n-1] == 'ž':
		s[n-1] = 'h'
	case n > 1 && s[n-2] == 'e':
		s[n-2] = s[n-1]
		s = s[:n-1]
	case n > 2 && s[n-2] == 'ů':
		s[n-2] = 'o'
	}
	return string(s)
}

func stemBulgarian(word string) string {
	n := utf8.RuneCountInString(word)
	if n < 4 {
		return word
	}
	if n > 5 && strings.HasSuffix(word, "ища") {
		return strings.TrimSuffix(word, "ища")
	}
	// Remove the article before the plural ending.
	switch {
	case n > 6 && strings.HasSuffix(word, "ият"):
		word = strings.TrimSuffix(word, "ият")
	case n > 4 && strings.HasSuffix(word, "ят"):
		word = strings.TrimSuffix(word, "ят")
	case n > 5:
		for _, ending := range []string{"ът", "то", "те", "та", "ия"} {
			if root, ok := strings.CutSuffix(word, ending); ok {
				word = root
				break
			}
		}
	}
	s := bulgarianSingular(word)
	if len(s) > 3 {
		if s[len(s)-1] == 'я' {
			s = s[:len(s)-1]
		}
		if strings.ContainsRune("аое", s[len(s)-1]) {
			s = s[:len(s)-1]
		}
	}
	n = len(s)
	if n > 4 && s[n-2] == 'е' && s[n-1] == 'н' {
		s[n-2] = 'н'
		n--
	}
	if n > 5 && s[n-2] == 'ъ' {
		s[n-2] = s[n-1]
		n--
	}
	return string(s[:n])
}

func bulgarianSingular(word string) []rune {
	s := []rune(word)
	n := len(s)
	switch {
	case n > 6 && (strings.HasSuffix(word, "овци") || strings.HasSuffix(word, "ове")):
		return s[:n-3]
	case n > 6 && strings.HasSuffix(word, "еве"):
		s[n-3] = 'й'
		return s[:n-2]
	case n > 5 && strings.HasSuffix(word, "ища"):
		return s[:n-3]
	case n > 5 && strings.HasSuffix(word, "та"):
		return s[:n-2]
	case n > 5 && strings.HasSuffix(word, "ци"):
		s[n-2] = 'к'
	case n > 5 && strings.HasSuffix(word, "зи"):
		s[n-2] = 'г'
	case n > 5 && s[n-3] == 'е' && s[n-1] == 'и':
		s[n-3] = 'я'
	case n > 4 && strings.HasSuffix(word, "си"):
		s[n-2] = 'х'
	case n <= 4 || s[n-1] != 'и':
		return s
	}
	return s[:n-1]
}
