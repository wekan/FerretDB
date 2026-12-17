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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSearchCJK(t *testing.T) {
	t.Parallel()
	analyzer := languageAnalyzers["lucene.cjk"]
	require.NotNil(t, analyzer)
	for input, want := range map[string][]string{
		"中华人民共和国":                {"中华", "华人", "人民", "民共", "共和", "和国"},
		"東京都 大阪。京":               {"東京", "京都", "大阪", "京"},
		"ひらカナ한글":                 {"ひら", "らカ", "カナ", "ナ한", "한글"},
		"𠀀山𠀀":                    {"𠀀山", "山𠀀"},
		"ｶﾞｯﾂﾎﾟｰｽﾞ":              {"ガッ", "ッツ", "ツポ", "ポー", "ーズ"},
		"ＴＨＥ ＡＢＣ１２東京Foo and 서울":  {"abc12", "東京", "foo", "서울"},
		"猫・猫":                    {"猫", "猫"},
		"人人人":                    {"人人", "人人"},
		"the AND www":            nil,
		strings.Repeat("x", 256): {strings.Repeat("x", 255), "x"},
	} {
		var got []string
		count := analyzer.analyze(input, func(token string) { got = append(got, token) })
		require.Equal(t, want, got, input)
		require.Equal(t, len(want), count, input)
	}
}
