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
// Adapted from Apache Lucene Galician and Sorani analysis for Go.
package common

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func normalizeSorani(word string) string {
	out := make([]rune, 0, len(word))
	for i, r := range word {
		switch r {
		case 'ي', 'ى':
			r = 'ی'
		case 'ك':
			r = 'ک'
		case '\u200c':
			if len(out) > 0 && out[len(out)-1] == 'ه' {
				out[len(out)-1] = 'ە'
			}
			continue
		case 'ه':
			if i+utf8.RuneLen(r) == len(word) {
				r = 'ە'
			}
		case 'ة':
			r = 'ە'
		case 'ھ':
			r = 'ه'
		case 'ر':
			if len(out) == 0 {
				r = 'ڕ'
			}
		case 'ڒ':
			r = 'ڕ'
		default:
			if r == 'ـ' || r >= 0x64b && r <= 0x652 || unicode.Is(unicode.Cf, r) {
				continue
			}
		}
		out = append(out, r)
	}
	return string(out)
}

// Each pass strips at most one ending and keeps four root characters.
// Postpositions and possessives can follow a noun ending.
func stemSorani(word string) string {
	n := utf8.RuneCountInString(word)
	switch {
	case n > 5 && strings.HasSuffix(word, "دا"):
		word = strings.TrimSuffix(word, "دا")
	case n > 4 && strings.HasSuffix(word, "نا"):
		word = strings.TrimSuffix(word, "ا")
	case n > 6 && strings.HasSuffix(word, "ەوە"):
		word = strings.TrimSuffix(word, "ەوە")
	}
	for _, suffix := range []string{"مان", "یان", "تان"} {
		if root, ok := strings.CutSuffix(word, suffix); ok && utf8.RuneCountInString(root) >= 4 {
			word = root
			break
		}
	}
	for _, suffix := range []string{"ێکی", "یەکی", "ێک", "یەک", "ەکە", "کە", "ەکان", "کان", "یانی", "انی", "یان", "ان", "یانە", "انە"} {
		if root, ok := strings.CutSuffix(word, suffix); ok && utf8.RuneCountInString(root) >= 4 {
			return root
		}
	}
	n = utf8.RuneCountInString(word)
	if n > 5 && (strings.HasSuffix(word, "ایە") || strings.HasSuffix(word, "ەیە")) {
		return strings.TrimSuffix(word, "یە")
	}
	if n > 4 {
		if root, ok := strings.CutSuffix(word, "ە"); ok {
			return root
		}
		return strings.TrimSuffix(word, "ی")
	}
	return word
}

func soraniSearchFilter() func(string) string {
	stops := loadStopWords("sorani")
	return func(word string) string {
		word = strings.Map(decimalASCII, strings.ToLower(normalizeSorani(word)))
		if stops[word] {
			return ""
		}
		return stemSorani(word)
	}
}
