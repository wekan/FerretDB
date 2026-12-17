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
// Adapted from Apache Lucene Persian analysis for Go.
package common

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

func persianSearchFilter() func(string) string {
	stops := loadStopWords("persian")
	return func(word string) string {
		word = strings.Map(func(r rune) rune {
			switch r {
			case 'ی', 'ے':
				return 'ي'
			case 'ک':
				return 'ك'
			case 'ۀ', 'ہ':
				return 'ه'
			case '\u0654':
				return -1
			}
			return normalizeArabic(decimalASCII(unicode.ToLower(r)))
		}, word)
		if stops[word] {
			return ""
		}
		for _, suffix := range []string{"ات", "ان", "ترين", "تر", "يي", "ي", "ها", "\u200c"} {
			if root, ok := strings.CutSuffix(word, suffix); ok && utf8.RuneCountInString(root) >= 2 {
				word = root
			}
		}
		return word
	}
}
