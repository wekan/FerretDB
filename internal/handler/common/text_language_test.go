// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRomanianSearchLanguage(t *testing.T) {
	t.Parallel()
	analyze := SearchLanguageFilters()["romanian"]
	for _, word := range []string{"ȘI", "ŞI", "în", "pentru", "este"} {
		require.Empty(t, analyze(word))
	}
	require.NotEmpty(t, analyze("ştiinţă"))
	require.Equal(t, analyze("ştiinţă"), analyze("ȘTIINȚĂ"))
	require.Equal(t, analyze("caselor"), analyze("casa"))
	require.NotEmpty(t, analyze("license"))
	require.NotEmpty(t, SearchStemmer("romanian")("pentru"))
	require.False(t, lookupTextLanguage("ro").stops["pentru"])
}

func TestArabicIrishSearchLanguages(t *testing.T) {
	t.Parallel()
	filters := SearchLanguageFilters()
	ar, ga := filters["arabic"], filters["irish"]
	for input, want := range map[string]string{"إلى": "", "والكِتَابات": "كتاب", "مـدرسة": "مدرس", "آثار": "اثار", "هدى": "هد", "ولد": "ولد", "۱۲٣𝟜": "1234", "بالمعلماتها": "معلم"} {
		require.Equal(t, want, ar(input), input)
	}
	require.Empty(t, ga("AGUS"))
	require.Empty(t, ga("T"))
	require.NotEmpty(t, ga("athair"))
	for _, input := range []string{"D'athair", "m’athair", "b'athair", "tAthair"} {
		require.Equal(t, ga("athair"), ga(input), input)
	}
	require.Equal(t, ga("Éireann"), ga("nÉireann"))
	for _, name := range []string{"arabic", "irish"} {
		require.Nil(t, lookupTextLanguage(name))
	}
}

func TestArmenianBasqueSearchLanguages(t *testing.T) {
	t.Parallel()
	filters := SearchLanguageFilters()
	for _, tc := range []struct {
		name, stop string
		examples   map[string]string
	}{
		{"armenian", "այս", map[string]string{"ԱՇԽԱՏԱՆՔՆԵՐՈՒՄ": "աշխ", "դպրոցում": "դպրոց", "տներ": "տներ", "գրքերում": "գրքեր", "աշխատանք": "աշխ"}},
		{"basque", "eta", map[string]string{"ETXEETAN": "etxe", "liburuak": "liburu", "herriaren": "herriaren", "joka": "jok", "minutuko": "minutu", "ikusiko": "ikusi"}},
	} {
		analyze, stem := filters[tc.name], SearchStemmer(tc.name)
		require.NotNil(t, analyze)
		require.NotNil(t, stem)
		require.Nil(t, lookupTextLanguage(tc.name))
		require.Empty(t, analyze(tc.stop))
		require.NotEmpty(t, stem(tc.stop))
		require.Empty(t, stem(""))
		for word, want := range tc.examples {
			require.Equal(t, want, analyze(word), word)
		}
	}
}

func TestCatalanLithuanianSearchLanguages(t *testing.T) {
	t.Parallel()
	filters := SearchLanguageFilters()
	for name, cases := range map[string]map[string]string{
		"catalan":    {"L’ESCOLA": "esc", "d'escoles": "esc", "històries": "histor", "camió": "cam", "universitats": "univer", "ELS": "", "i": ""},
		"lithuanian": {"KNYGOSE": "knyg", "medžiai": "med", "advokatės": "advokat", "lietuvaitės": "lietuvait", "lietuviškas": "lietuv", "IR": ""},
	} {
		require.Nil(t, lookupTextLanguage(name))
		require.Empty(t, SearchStemmer(name)(""))
		for word, want := range cases {
			require.Equal(t, want, filters[name](word), word)
		}
	}
	require.NotEqual(t, filters["catalan"]("l'escola"), stemCatalan("l'escola"))
	require.NotEmpty(t, stemLithuanian("ir"))
}
