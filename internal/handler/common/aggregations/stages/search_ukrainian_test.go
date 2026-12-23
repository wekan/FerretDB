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

package stages

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearchUkrainian(t *testing.T) {
	t.Parallel()
	a := languageAnalyzers["lucene.ukrainian"]
	require.NotNil(t, a)
	for input, want := range map[string][]string{
		"КНИГА книги книгою книзі":            {"книга", "книга", "книга", "книга"},
		"комп’ютерами комп'ютер ґрунту грунт": {"комп'ютер", "комп'ютер", "грунт", "грунт"},
		"сімʼї сім’я":                         {"сім'я", "сім'я"},
		"Києва":                               {"Київ"},
		"мати":                                {"мати", "мата", "мат"},
		"і та в з на а до":                    nil,
		"йшли і чита\u0301ли":                 {"йти", "читати"},
		"«сло\u00adвами» слів слово":          {"слово", "слово", "слово"},
		"2025 TEST FooBar42":                  {"2025", "test", "foobar42"},
		"'' !":                                nil,
	} {
		var got []string
		count := a.analyze(input, func(s string) { got = append(got, s) })
		require.Equal(t, want, got, input)
		require.Equal(t, len(want), count, input)
	}
}
