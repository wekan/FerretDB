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

import "strings"

func stemIndonesian(word string) string {
	syllables := 0
	for _, r := range word {
		if strings.ContainsRune("aeiou", r) {
			syllables++
		}
	}
	for _, group := range [][]string{{"kah", "lah", "pun"}, {"ku", "mu", "nya"}} {
		if syllables <= 2 {
			return word
		}
		for _, suffix := range group {
			if root, ok := strings.CutSuffix(word, suffix); ok {
				syllables--
				word = root
				break
			}
		}
	}
	if syllables <= 2 {
		return word
	}
	// A first-order prefix permits a second prefix only after a suffix
	// has been removed. Otherwise the second-order prefix is tried first.
	if root, prefix := indonesianFirstPrefix(word); prefix != "" {
		if syllables <= 3 {
			return root
		}
		stem := indonesianSuffix(root, prefix)
		if stem != root && syllables > 4 {
			stem, _ = indonesianSecondPrefix(stem)
		}
		return stem
	}
	root, prefix := indonesianSecondPrefix(word)
	if root != word && syllables <= 3 {
		return root
	}
	return indonesianSuffix(root, prefix)
}

func indonesianFirstPrefix(word string) (string, string) {
	for _, p := range []string{"meng", "meny", "men", "mem", "me", "peng", "peny", "pen", "pem", "di", "ter", "ke"} {
		root, ok := strings.CutPrefix(word, p)
		if !ok {
			continue
		}
		vowel := len(root) > 0 && strings.IndexByte("aeiou", root[0]) >= 0
		switch p {
		case "meny", "peny":
			if vowel {
				root = "s" + root
			} else if p == "meny" {
				root = "y" + root
			}
		case "pen":
			if vowel {
				root = "t" + root
			}
		}
		switch p[:2] {
		case "me":
			return root, "meng"
		case "pe":
			return root, "peng"
		}
		return root, p
	}
	return word, ""
}

func indonesianSecondPrefix(word string) (string, string) {
	switch {
	case strings.HasPrefix(word, "ber") || word == "belajar":
		return word[3:], "ber"
	case strings.HasPrefix(word, "be") && len(word) >= 5 && strings.IndexByte("aeiou", word[2]) < 0 && word[3:5] == "er":
		return word[2:], "ber"
	case strings.HasPrefix(word, "per") || word == "pelajar":
		return word[3:], ""
	case strings.HasPrefix(word, "pe"):
		return word[2:], "pe"
	}
	return word, ""
}

func indonesianSuffix(word, prefix string) string {
	switch {
	case strings.HasSuffix(word, "kan") && prefix != "ke" && prefix != "peng" && prefix != "pe":
		return word[:len(word)-3]
	case strings.HasSuffix(word, "an") && prefix != "di" && prefix != "meng" && prefix != "ter":
		return word[:len(word)-2]
	case strings.HasSuffix(word, "i") && !strings.HasSuffix(word, "si") && prefix != "ber" && prefix != "ke" && prefix != "peng":
		return word[:len(word)-1]
	}
	return word
}
