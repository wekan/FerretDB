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
	"github.com/stretchr/testify/require"
	"testing"
)

func TestIndicSearchHindiNormalizer(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{
		{"अँगरेज़ी", "अंगरेजि"},
		{"अँगरेजी", "अंगरेजि"},
		{"अँग्रेज़ी", "अंगरेजि"},
		{"अँग्रेजी", "अंगरेजि"},
		{"अंगरेज़ी", "अंगरेजि"},
		{"अंगरेजी", "अंगरेजि"},
		{"अंग्रेज़ी", "अंगरेजि"},
		{"अंग्रेजी", "अंगरेजि"},
		{"क़िताब", "किताब"},
		{"फ़र्ज़", "फरज"},
		{"क़र्ज़", "करज"},
		{"ऱऴख़ग़ड़ढ़य़", "रळखगडढय"},
		{"शार्‍मा", "शारमा"},
		{"शार्‌मा", "शारमा"},
		{"ॅॆॉॊऍऎऑऒ\u0972", "ेेोोएएओओअ"},
		{"आईऊॠॡऐऔीूॄॣैौ", "अइउऋऌएओिुृॢेो"},
	} {
		require.Equal(t, tc[1], string(normalizeHindi([]rune(tc[0]))), tc[0])
	}
}
func TestIndicSearchHindiStemmer(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{
		{"लडका", "लडक"},
		{"लडके", "लडक"},
		{"लडकों", "लडक"},
		{"गुरु", "गुर"},
		{"गुरुओं", "गुर"},
		{"दोस्त", "दोस्त"},
		{"दोस्तों", "दोस्त"},
		{"लडकी", "लडक"},
		{"लडकियों", "लडक"},
		{"किताब", "किताब"},
		{"किताबें", "किताब"},
		{"किताबों", "किताब"},
		{"आध्यापीका", "आध्यापीक"},
		{"आध्यापीकाएं", "आध्यापीक"},
		{"आध्यापीकाओं", "आध्यापीक"},
		{"खाना", "खा"},
		{"खाता", "खा"},
		{"खाती", "खा"},
		{"खा", "खा"},
		{"कठिनाइयां", "कठिन"},
		{"कठिन", "कठिन"},
	} {
		require.Equal(t, tc[1], stemIndic(tc[0], hindiEndings), tc[0])
	}
}
func TestIndicSearchBengaliNormalizer(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{
		{"চাঁদ", "চাদ"},
		{"বাড়ী", "বারি"},
		{"তীর", "তির"},
		{"ভূল", "ভুল"},
		{"অনূপ", "অনুপ"},
		{"বাঙলা", "বাংলা"},
		{"ব্যাক্তি", "বেক্তি"},
		{"সন্ধ্যা", "সন্ধা"},
		{"স্বদেশ", "সদেস"},
		{"তত্ত্ব", "তত্ত"},
		{"বিশ্ব", "বিসস"},
		{"দুঃখ", "দুখখ"},
		{"উঃ", "উহ"},
		{"পুনঃ", "পুন"},
		{"কণা", "কনা"},
		{"শরীর", "সরির"},
		{"বাড়ি", "বারি"},
	} {
		require.Equal(t, tc[1], string(normalizeBengali([]rune(tc[0]))), tc[0])
	}
}
func TestIndicSearchBengaliStemmer(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{
		{"করেছিলাম", "কর"},
		{"করিতেছিলে", "কর"},
		{"খাইতাম", "খাই"},
		{"যাইবে", "যা"},
		{"করছিলাম", "কর"},
		{"করছিলে", "কর"},
		{"করতাম", "কর"},
		{"যাব", "যা"},
		{"যাবে", "যা"},
		{"করি", "কর"},
		{"করো", "কর"},
		{"মেয়েরা", "মে"},
		{"মেয়েদেরকে", "মে"},
		{"মেয়েদের", "মে"},
		{"একটি", "এক"},
		{"মানুষগুলি", "মানুষ"},
	} {
		require.Equal(t, tc[1], stemIndic(tc[0], bengaliEndings), tc[0])
	}
}
func TestIndicSearchComposition(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{
		{"अाॅअाॅ", "ऑऑ"},
		{"अाॆअाॆ", "ऒऒ"},
		{"अाेअाे", "ओओ"},
		{"अाैअाै", "औऔ"},
		{"अाअा", "आआ"},
		{"अाैर", "और"},
		{"ত্‍", "ৎ"},
	} {
		require.Equal(t, tc[1], string(composeIndic([]rune(tc[0]))), tc[0])
	}
	filters := SearchLanguageFilters()
	for name, cases := range map[string]map[string]string{
		"bengali": {"বাড়ী": "বার", "বারী": "বার", "১২৩৪৫৬৭৮৯০": "1234567890", "এই": "", "": ""},
		"hindi":   {"हिन्दी": "हिंद", "हिंदी": "हिंद", "१२३४": "1234", "और": "", "": ""},
	} {
		require.Nil(t, lookupTextLanguage(name))
		require.Nil(t, SearchStemmer(name))
		for word, want := range cases {
			require.Equal(t, want, filters[name](word), word)
		}
	}
}
