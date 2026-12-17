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
// Adapted from Apache Lucene Latvian and Indonesian analysis for Go.
package common

import (
	"strings"
	"unicode/utf8"
)

var latvianEndings = []struct {
	suffix string
	vowels int
	soften bool
}{
	{"ajiem", 3, false},
	{"ajai", 3, false},
	{"ajam", 2, false},
	{"ajām", 2, false},
	{"ajos", 2, false},
	{"ajās", 2, false},
	{"iem", 2, true},
	{"ajā", 2, false},
	{"ais", 2, false},
	{"ai", 2, false},
	{"ei", 2, false},
	{"ām", 1, false},
	{"am", 1, false},
	{"ēm", 1, false},
	{"īm", 1, false},
	{"im", 1, false},
	{"um", 1, false},
	{"us", 1, true},
	{"as", 1, false},
	{"ās", 1, false},
	{"es", 1, false},
	{"os", 1, true},
	{"ij", 1, false},
	{"īs", 1, false},
	{"ēs", 1, false},
	{"is", 1, false},
	{"ie", 1, false},
	{"u", 1, true},
	{"a", 1, true},
	{"i", 1, true},
	{"e", 1, false},
	{"ā", 1, false},
	{"ē", 1, false},
	{"ī", 1, false},
	{"ū", 1, false},
	{"o", 1, false},
	{"s", 0, false},
	{"š", 0, false},
}

func stemLatvian(word string) string {
	vowels := 0
	for _, r := range word {
		if strings.ContainsRune("aeiouāīēū", r) {
			vowels++
		}
	}
	for _, ending := range latvianEndings {
		if vowels <= ending.vowels {
			continue
		}
		root, ok := strings.CutSuffix(word, ending.suffix)
		if !ok || utf8.RuneCountInString(root) < 3 {
			continue
		}
		if !ending.soften {
			return root
		}
		// Two consonant changes occur only before a suffix starting in u.
		if ending.suffix[0] == 'u' {
			if prefix, ok := strings.CutSuffix(root, "kš"); ok {
				return prefix + "kst"
			}
			if prefix, ok := strings.CutSuffix(root, "ņņ"); ok {
				return prefix + "nn"
			}
		}
		for _, pair := range latvianConsonants {
			if prefix, ok := strings.CutSuffix(root, pair[0]); ok {
				return prefix + pair[1]
			}
		}
		return root
	}
	return word
}

// Restore clusters before individual consonants.
var latvianConsonants = [][2]string{
	{"pj", "p"}, {"bj", "b"}, {"mj", "m"}, {"vj", "v"},
	{"šņ", "sn"}, {"žņ", "zn"}, {"šļ", "sl"}, {"žļ", "zl"}, {"ļņ", "ln"}, {"ļļ", "ll"},
	{"č", "c"}, {"ļ", "l"}, {"ņ", "n"},
}
