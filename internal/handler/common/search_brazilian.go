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
// Adapted from Apache Lucene Brazilian and Persian analysis for Go.
package common

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var brazilianStandard = []struct {
	ending      string
	region      int
	replacement string
}{
	{"uciones", secondRegion, "u"},
	{"imentos", secondRegion, ""},
	{"amentos", secondRegion, ""},
	{"adores", secondRegion, ""},
	{"adoras", secondRegion, ""},
	{"logias", secondRegion, "log"},
	{"encias", secondRegion, "ente"},
	{"amente", firstRegion, ""},
	{"idades", secondRegion, ""},
	{"acoes", secondRegion, ""},
	{"imento", secondRegion, ""},
	{"amento", secondRegion, ""},
	{"adora", secondRegion, ""},
	{"ismos", secondRegion, ""},
	{"istas", secondRegion, ""},
	{"logia", secondRegion, "log"},
	{"ucion", secondRegion, "u"},
	{"encia", secondRegion, "ente"},
	{"mente", secondRegion, ""},
	{"idade", secondRegion, ""},
	{"acao", secondRegion, ""},
	{"ezas", secondRegion, ""},
	{"icos", secondRegion, ""},
	{"icas", secondRegion, ""},
	{"ismo", secondRegion, ""},
	{"avel", secondRegion, ""},
	{"ivel", secondRegion, ""},
	{"ista", secondRegion, ""},
	{"osos", secondRegion, ""},
	{"osas", secondRegion, ""},
	{"ador", secondRegion, ""},
	{"ivas", secondRegion, ""},
	{"ivos", secondRegion, ""},
	{"iras", afterVowel, "ir"},
	{"eza", secondRegion, ""},
	{"ico", secondRegion, ""},
	{"ica", secondRegion, ""},
	{"oso", secondRegion, ""},
	{"osa", secondRegion, ""},
	{"iva", secondRegion, ""},
	{"ivo", secondRegion, ""},
	{"ira", afterVowel, "ir"},
}
var brazilianVerbs = strings.Fields(`issemos essemos assemos ariamos eriamos iriamos iremos eremos aremos avamos
iramos eramos aramos asseis esseis isseis arieis erieis irieis irmos iamos armos
ermos areis ereis ireis asses esses isses astes assem essem issem ardes erdes
irdes ariam eriam iriam arias erias irias estes istes aveis aria eria iria asse
esse isse aste este iste arei erei irei aram eram iram avam arem erem irem ando
endo indo arao erao irao adas idas aras eras iras avas ares eres ires ados idos
amos emos imos ieis ada ida ara era ira iam ado ido ias ais eis ear ia ei am em
ar er ir as es is eu iu ou`)

var brazilianFold = strings.NewReplacer("á", "a", "â", "a", "ã", "a", "é", "e", "ê", "e", "í", "i", "ó", "o", "ô", "o", "õ", "o", "ú", "u", "ü", "u", "ç", "c", "ñ", "n")

func stemBrazilian(word string) string {
	if n := utf8.RuneCountInString(word); n < 3 || n >= 30 {
		return word
	}
	word = brazilianFold.Replace(word)
	for _, r := range word {
		if !unicode.IsLetter(r) {
			return word
		}
	}
	c := newSuffixCursor(word, "aeiou")
	c.regions[afterVowel] = brazilianRV(word)
	rv := word[c.regions[afterVowel]:]
	// All region checks refer to the original folded token.
	root, changed := brazilianStrip(word, c.regions)
	if changed {
		if strings.HasSuffix(rv, "ci") {
			root = strings.TrimSuffix(root, "i")
		}
	} else {
		for _, ending := range []string{"os", "a", "i", "o"} {
			if strings.HasSuffix(rv, ending) {
				root = strings.TrimSuffix(root, ending)
				break
			}
		}
	}
	if strings.HasSuffix(rv, "e") {
		root = strings.TrimSuffix(root, "e")
		if strings.HasSuffix(rv, "gue") {
			root = strings.TrimSuffix(root, "u")
		}
		if strings.HasSuffix(rv, "cie") {
			root = strings.TrimSuffix(root, "i")
		}
	}
	return root
}

// RV starts after the next vowel if the second letter is a consonant,
// after the next consonant for two initial vowels, or after letter three.
func brazilianRV(word string) int {
	v := func(r rune) bool { return strings.ContainsRune("aeiou", r) }
	letters := []rune(word)
	second := v(letters[1])
	if !second || v(letters[0]) {
		for i := 2; i < len(letters)-1; i++ {
			if v(letters[i]) != second {
				return len(string(letters[:i+1]))
			}
		}
	}
	return len(string(letters[:3]))
}

func brazilianStrip(word string, regions [4]int) (string, bool) {
	for _, rule := range brazilianStandard {
		if !strings.HasSuffix(word[regions[rule.region]:], rule.ending) {
			continue
		}
		root := strings.TrimSuffix(word, rule.ending)
		if rule.region == afterVowel && !strings.HasSuffix(root, "e") {
			continue
		}
		return root + rule.replacement, true
	}
	for _, verb := range brazilianVerbs {
		if strings.HasSuffix(word[regions[afterVowel]:], verb) {
			// Lucene consumes this rule without shortening the word.
			if verb == "ira" {
				return word, true
			}
			return strings.TrimSuffix(word, verb), true
		}
	}
	return word, false
}
