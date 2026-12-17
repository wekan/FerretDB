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
