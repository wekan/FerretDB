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
// Adapted from Apache Lucene Indic, Hindi and Bengali analysis for Go.
package common

import (
	"strings"
	"unicode/utf8"
)

// Match the longest decomposition first. The third character can be
// a joiner even when it is outside the block of the first two.
var indicCompositions = map[[3]rune]rune{
	{0x905, 0x93e, 0x945}:  0x911,
	{0xa85, 0xabe, 0xac5}:  0xa91,
	{0x905, 0x93e, 0x946}:  0x912,
	{0x905, 0x93e, 0x947}:  0x913,
	{0xa85, 0xabe, 0xac7}:  0xa93,
	{0x905, 0x93e, 0x948}:  0x914,
	{0xa85, 0xabe, 0xac8}:  0xa94,
	{0x905, 0x93e, 0}:      0x906,
	{0x985, 0x9be, 0}:      0x986,
	{0xa05, 0xa3e, 0}:      0xa06,
	{0xa85, 0xabe, 0}:      0xa86,
	{0xb05, 0xb3e, 0}:      0xb06,
	{0x905, 0x945, 0}:      0x972,
	{0xa85, 0xac5, 0}:      0xa8d,
	{0x905, 0x946, 0}:      0x904,
	{0xa85, 0xac7, 0}:      0xa8f,
	{0xa05, 0xa48, 0}:      0xa10,
	{0xa85, 0xac8, 0}:      0xa90,
	{0x905, 0x949, 0}:      0x911,
	{0xa85, 0xac9, 0}:      0xa91,
	{0x905, 0x94a, 0}:      0x912,
	{0x905, 0x94b, 0}:      0x913,
	{0xa85, 0xacb, 0}:      0xa93,
	{0x905, 0x94c, 0}:      0x914,
	{0xa05, 0xa4c, 0}:      0xa14,
	{0xa85, 0xacc, 0}:      0xa94,
	{0x906, 0x945, 0}:      0x911,
	{0xa86, 0xac5, 0}:      0xa91,
	{0x906, 0x946, 0}:      0x912,
	{0x906, 0x947, 0}:      0x913,
	{0xa86, 0xac7, 0}:      0xa93,
	{0x906, 0x948, 0}:      0x914,
	{0xa86, 0xac8, 0}:      0xa94,
	{0xd07, 0xd57, 0}:      0xd08,
	{0x909, 0x941, 0}:      0x90a,
	{0xb89, 0xbd7, 0}:      0xb8a,
	{0xd09, 0xd57, 0}:      0xd0a,
	{0xd0e, 0xd46, 0}:      0xd10,
	{0x90f, 0x945, 0}:      0x90d,
	{0x90f, 0x946, 0}:      0x90e,
	{0x90f, 0x947, 0}:      0x910,
	{0xb0f, 0xb57, 0}:      0xb10,
	{0xd12, 0xd3e, 0}:      0xd13,
	{0xc12, 0xc4c, 0}:      0xc14,
	{0xc92, 0xccc, 0}:      0xc94,
	{0xc12, 0xc55, 0}:      0xc13,
	{0xb92, 0xbd7, 0}:      0xb94,
	{0xd12, 0xd57, 0}:      0xd14,
	{0xb13, 0xb57, 0}:      0xb14,
	{0x915, 0x93c, 0}:      0x958,
	{0x916, 0x93c, 0}:      0x959,
	{0xa16, 0xa3c, 0}:      0xa59,
	{0x917, 0x93c, 0}:      0x95a,
	{0xa17, 0xa3c, 0}:      0xa5a,
	{0x91c, 0x93c, 0}:      0x95b,
	{0xa1c, 0xa3c, 0}:      0xa5b,
	{0x921, 0x93c, 0}:      0x95c,
	{0x9a1, 0x9bc, 0}:      0x9dc,
	{0xb21, 0xb3c, 0}:      0xb5c,
	{0x922, 0x93c, 0}:      0x95d,
	{0x9a2, 0x9bc, 0}:      0x9dd,
	{0xb22, 0xb3c, 0}:      0xb5d,
	{0xd23, 0xd4d, 0x200d}: 0xd7a,
	{0x9a4, 0x9cd, 0x200d}: 0x9ce,
	{0x928, 0x93c, 0}:      0x929,
	{0xd28, 0xd4d, 0x200d}: 0xd7b,
	{0x92b, 0x93c, 0}:      0x95e,
	{0xa2b, 0xa3c, 0}:      0xa5e,
	{0x92f, 0x93c, 0}:      0x95f,
	{0x9af, 0x9bc, 0}:      0x9df,
	{0xc2c, 0xc41, 0xc41}:  0xc0b,
	{0x930, 0x93c, 0}:      0x931,
	{0xd30, 0xd4d, 0x200d}: 0xd7c,
	{0xd32, 0xd4d, 0x200d}: 0xd7d,
	{0x933, 0x93c, 0}:      0x934,
	{0xd33, 0xd4d, 0x200d}: 0xd7e,
	{0xc35, 0xc41, 0}:      0xc2e,
	{0x93e, 0x945, 0}:      0x949,
	{0xabe, 0xac5, 0}:      0xac9,
	{0x93e, 0x946, 0}:      0x94a,
	{0x93e, 0x947, 0}:      0x94b,
	{0xabe, 0xac7, 0}:      0xacb,
	{0x93e, 0x948, 0}:      0x94c,
	{0xabe, 0xac8, 0}:      0xacc,
	{0xcbf, 0xcd5, 0}:      0xcc0,
	{0xa41, 0xa41, 0}:      0xa42,
	{0xbc6, 0xbbe, 0}:      0xbca,
	{0xd46, 0xd3e, 0}:      0xd4a,
	{0xcc6, 0xcc2, 0xcd5}:  0xccb,
	{0xcc6, 0xcc2, 0}:      0xcca,
	{0xd46, 0xd46, 0}:      0xd48,
	{0xc46, 0xc55, 0}:      0xc47,
	{0xcc6, 0xcd5, 0}:      0xcc7,
	{0xc46, 0xc56, 0}:      0xc48,
	{0xcc6, 0xcd6, 0}:      0xcc8,
	{0xbc6, 0xbd7, 0}:      0xbcc,
	{0xd46, 0xd57, 0}:      0xd4c,
	{0x9c7, 0x9be, 0}:      0x9cb,
	{0xb47, 0xb3e, 0}:      0xb4b,
	{0xbc7, 0xbbe, 0}:      0xbcb,
	{0xd47, 0xd3e, 0}:      0xd4b,
	{0x9c7, 0x9d7, 0}:      0x9cc,
	{0xb47, 0xb57, 0}:      0xb4c,
	{0xcca, 0xcd5, 0}:      0xccb,
	{0xa72, 0xa3f, 0}:      0xa07,
	{0xa72, 0xa40, 0}:      0xa08,
	{0xa72, 0xa47, 0}:      0xa0f,
	{0xa73, 0xa41, 0}:      0xa09,
	{0xa73, 0xa42, 0}:      0xa0a,
	{0xa73, 0xa4b, 0}:      0xa13,
}
var hindiEndings = newSuffixTable(suffixGroup{anywhere, "", `ाएंगी ाएंगे ाऊंगी ाऊंगा ाइयाँ ाइयों ाइयां ाएगी ाएगा ाओगी ाओगे एंगी ेंगी
एंगे ेंगे ूंगी ूंगा ातीं नाओं नाएं ताओं ताएं ियाँ ियों ियां ाकर ाइए ाईं ाया
ेगी ेगा ोगी ोगे ाने ाना ाते ाती ाता तीं ाओं ाएं ुओं ुएं ुआं कर ाओ िए ाई ाए
ने नी ना ते ीं ती ता ाँ ां ों ें ो े ू ु ी ि ा`})
var bengaliEndings = newSuffixTable(suffixGroup{anywhere, "", `িয়াছিলাম িতেছিলাম িতেছিলেন ইতেছিলেন িয়াছিলেন ইয়াছিলেন িতেছিলি িতেছিলে
িয়াছিলা িয়াছিলে িতেছিলা িয়াছিলি য়েদেরকে িতেছিস িতেছেন িয়াছিস িয়াছেন েছিলাম
েছিলেন েদেরকে িতেছি িতেছা িতেছে ছিলাম ছিলেন িয়াছি িয়াছা িয়াছে েছিলে েছিলা
য়েদের দেরকে িলাম িলেন িতাম িতেন িবেন ছিলি ছিলে ছিলা তেছে িতেছ খানা খানি
গুলো গুলি য়েরা েদের লাম িলি ইলি িলে ইলে লেন িলা ইলা তাম িতি ইতি িতে ইতে তেন
িতা িবা ইবা িবি ইবি বেন িবে ইবে ছেন য়োন য়ের েরা দের িস েন লি লে লা তি তে তা
বি বে বা ছি ছা ছে ুন ুক টা টি নি ের তে রা কে ি ী া ো ে ব ত`})
var hindiLetters = map[rune]rune{
	'\u0901': '\u0902',
	'\u0929': '\u0928',
	'\u0931': '\u0930',
	'\u0934': '\u0933',
	'\u0958': '\u0915',
	'\u0959': '\u0916',
	'\u095A': '\u0917',
	'\u095B': '\u091C',
	'\u095C': '\u0921',
	'\u095D': '\u0922',
	'\u095E': '\u092B',
	'\u095F': '\u092F',
	'\u0945': '\u0947',
	'\u0946': '\u0947',
	'\u0949': '\u094B',
	'\u094A': '\u094B',
	'\u090D': '\u090F',
	'\u090E': '\u090F',
	'\u0911': '\u0913',
	'\u0912': '\u0913',
	'\u0972': '\u0905',
	'\u0906': '\u0905',
	'\u0908': '\u0907',
	'\u090A': '\u0909',
	'\u0960': '\u090B',
	'\u0961': '\u090C',
	'\u0910': '\u090F',
	'\u0914': '\u0913',
	'\u0940': '\u093F',
	'\u0942': '\u0941',
	'\u0944': '\u0943',
	'\u0963': '\u0962',
	'\u0948': '\u0947',
	'\u094C': '\u094B',
}

func composeIndic(s []rune) []rune {
	out := s[:0]
	for len(s) > 0 {
		if len(s) >= 2 && s[0] >= 0x900 && s[0] < 0xd80 {
			key := [3]rune{s[0], s[1]}
			if len(s) >= 3 && s[2] != 0 {
				key[2] = s[2]
				if r, ok := indicCompositions[key]; ok {
					out = append(out, r)
					s = s[3:]
					continue
				}
				key[2] = 0
			}
			if r, ok := indicCompositions[key]; ok {
				out = append(out, r)
				s = s[2:]
				continue
			}
		}
		out = append(out, s[0])
		s = s[1:]
	}
	return out
}

func normalizeHindi(s []rune) []rune {
	out := s[:0]
	for i := 0; i < len(s); i++ {
		r := s[i]
		switch r {
		case 'न':
			if i+1 < len(s) && s[i+1] == '्' {
				r = 'ं'
				i++
			}
		case '़', '्', '\u200d', '\u200c':
			continue
		default:
			if folded, ok := hindiLetters[r]; ok {
				r = folded
			}
		}
		out = append(out, r)
	}
	return out
}

func normalizeBengali(s []rune) []rune {
	out := s[:0]
	for i := 0; i < len(s); i++ {
		r := s[i]
		n := len(out)
		switch r {
		case 'ঁ':
			continue
		case 'ী':
			r = 'ি'
		case 'ূ':
			r = 'ু'
		case 'ক':
			if i+2 < len(s) && s[i+1] == '্' && s[i+2] == 'ি' {
				if n != 0 {
					out = append(out, r)
				}
				r = 'খ'
				i += 2
			}
		case 'ঙ':
			r = 'ং'
		case 'য':
			if n >= 1 && out[n-1] == '্' {
				if n == 2 {
					out[n-1] = 'ে'
					if i+1 < len(s) && s[i+1] == 'া' {
						i++
					}
				} else {
					out = out[:n-1]
				}
				continue
			}
		case 'ব':
			if n >= 2 && out[n-1] == '্' {
				if n == 2 || n >= 5 && out[n-3] == '্' {
					out = out[:n-1]
				} else {
					out[n-1] = out[n-2]
				}
				continue
			}
		case 'ঃ':
			if i+1 < len(s) {
				r = s[i+1]
			} else if n < 3 {
				r = 'হ'
			} else {
				continue
			}
		case 'শ', 'ষ':
			r = 'স'
		case 'ণ':
			r = 'ন'
		case 'ড়', 'ঢ়':
			r = 'র'
		case 'ৎ':
			r = 'ত'
		}
		out = append(out, r)
	}
	return out
}

// Keep at least two characters after removing one suffix.
func stemIndic(word string, table suffixTable) string {
	_, a := utf8.DecodeRuneInString(word)
	_, b := utf8.DecodeRuneInString(word[a:])
	c := suffixCursor{word: word, end: len(word)}
	c.apply(table, a+b)
	return c.word
}

func indicSearchFilter(name string, normalize func([]rune) []rune, table suffixTable) func(string) string {
	stops := loadStopWords(name)
	return func(word string) string {
		word = strings.Map(decimalASCII, strings.ToLower(word))
		word = string(normalize(composeIndic([]rune(word))))
		if stops[word] {
			return ""
		}
		return stemIndic(word, table)
	}
}
