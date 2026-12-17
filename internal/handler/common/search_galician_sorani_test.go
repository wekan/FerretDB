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
	"archive/zip"
	"bufio"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGalicianSearchVocabulary(t *testing.T) {
	t.Parallel()
	checkSearchVocabulary(t, "galician", 9416, stemGalician)
}
func TestSoraniSearchVocabulary(t *testing.T) {
	t.Parallel()
	checkSearchVocabulary(t, "sorani", 8272, func(word string) string { return stemSorani(normalizeSorani(word)) })
}
func checkSearchVocabulary(t *testing.T, name string, count int, stem func(string) string) {
	t.Helper()
	archive, err := zip.OpenReader("testdata/" + name + ".zip")
	require.NoError(t, err)
	defer archive.Close()
	require.Len(t, archive.File, 1)
	data, err := archive.File[0].Open()
	require.NoError(t, err)
	defer data.Close()
	scanner := bufio.NewScanner(data)
	seen := 0
	for scanner.Scan() {
		word, want, ok := strings.Cut(scanner.Text(), "\t")
		require.True(t, ok)
		require.Equal(t, want, stem(word), word)
		seen++
	}
	require.NoError(t, scanner.Err())
	require.Equal(t, count, seen)
}
func TestSoraniSearchNormalization(t *testing.T) {
	t.Parallel()
	for _, tc := range [][2]string{
		{"\u064A", "\u06CC"},
		{"\u0649", "\u06CC"},
		{"\u06CC", "\u06CC"},
		{"\u0643", "\u06A9"},
		{"\u06A9", "\u06A9"},
		{"\u0647\u200C", "\u06D5"},
		{"\u0647\u200C\u06A9", "\u06D5\u06A9"},
		{"\u06BE", "\u0647"},
		{"\u0629", "\u06D5"},
		{"\u0647\u0647\u0647", "\u0647\u0647\u06D5"},
		{"\u0692", "\u0695"},
		{"\u0631\u0631\u0631", "\u0695\u0631\u0631"},
		{"\u0640", ""},
		{"\u064B", ""},
		{"\u064C", ""},
		{"\u064D", ""},
		{"\u064E", ""},
		{"\u064F", ""},
		{"\u0650", ""},
		{"\u0651", ""},
		{"\u0652", ""},
		{"\u200C", ""},
		{"", ""},
	} {
		require.Equal(t, tc[1], normalizeSorani(tc[0]), tc[0])
	}
}
func TestSoraniSearchStem(t *testing.T) {
	t.Parallel()
	analyze := SearchLanguageFilters()["sorani"]
	for _, tc := range [][2]string{
		{"پیاوێک", "پیاو"},
		{"دەرگایەک", "دەرگا"},
		{"پیاوەكە", "پیاو"},
		{"دەرگاكە", "دەرگا"},
		{"کتاویە", "کتاوی"},
		{"دەرگایە", "دەرگا"},
		{"پیاوان", "پیاو"},
		{"دەرگایان", "دەرگا"},
		{"پیاوەکان", "پیاو"},
		{"دەرگاکان", "دەرگا"},
		{"پیاوانە", "پیاو"},
		{"دەرگایانە", "دەرگا"},
		{"هۆتیلی", "هۆتیل"},
		{"هۆتیلێکی", "هۆتیل"},
		{"هۆتیلانی", "هۆتیل"},
		{"دوورەوە", "دوور"},
		{"نیوەشەودا", "نیوەشەو"},
		{"سۆرانا", "سۆران"},
		{"پارەمان", "پارە"},
		{"پارەتان", "پارە"},
		{"پارەیان", "پارە"},
		{"", ""},
	} {
		require.Equal(t, tc[1], analyze(tc[0]), tc[0])
	}
}
