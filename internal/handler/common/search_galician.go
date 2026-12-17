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
	"unicode/utf8"
)

type galicianRule struct {
	suffix      string
	min         int
	replacement string
	exceptions  []string
}

// Plural and augmentative exceptions match whole words. Other steps
// allow exceptions that match the end of a longer word.
func galicianStep(word string, rules []galicianRule, whole bool) string {
nextRule:
	for _, rule := range rules {
		root, ok := strings.CutSuffix(word, rule.suffix)
		if !ok || utf8.RuneCountInString(root) < rule.min {
			continue
		}
		for _, ex := range rule.exceptions {
			if word == ex || !whole && strings.HasSuffix(word, ex) {
				continue nextRule
			}
		}
		return root + rule.replacement
	}
	return word
}

var galicianAccents = strings.NewReplacer("á", "a", "é", "e", "ê", "e", "í", "i", "ó", "o", "ú", "u")

func stemGalician(word string) string {
	if strings.HasSuffix(word, "s") && utf8.RuneCountInString(word) >= 3 {
		word = galicianStep(word, galicianPlural, true)
	}
	word = galicianStep(word, galicianUnification, false)
	word = galicianStep(word, galicianAdverb, false)
	for {
		n := utf8.RuneCountInString(word)
		word = galicianStep(word, galicianAugmentative, true)
		if utf8.RuneCountInString(word) == n {
			break
		}
	}
	n := utf8.RuneCountInString(word)
	word = galicianStep(word, galicianNoun, false)
	if utf8.RuneCountInString(word) == n {
		word = galicianStep(word, galicianVerb, false)
	}
	return galicianAccents.Replace(galicianStep(word, galicianVowel, false))
}
