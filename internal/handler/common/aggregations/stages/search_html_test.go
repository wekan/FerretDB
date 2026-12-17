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

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestSearchHTMLStrip(t *testing.T) {
	t.Parallel()
	spec := must.NotFail(types.NewDocument("type", "htmlStrip", "ignoredTags", must.NotFail(types.NewArray("I", "script", "Style"))))
	strip, err := compileHTMLStrip(spec)
	require.NoError(t, err)
	require.Len(t, searchEntities, 259)
	for input, want := range map[string]string{
		"a&nbsp;b&AMP;&apos;&lt;&QUOT;":                      "a b&'<\"",
		"&copycat &amp x &amp<b>!</b> &amp":                  "&copycat &amp x &amp! &",
		"&NotEqualTilde; &unknown; &amp;lt;":                 "&NotEqualTilde; &unknown; &lt;",
		"&#xD86C;&#XdC01; &#55404;&#56321; &#55404;&#xDC01;": "\U0002b001 \U0002b001 \U0002b001",
		"&#xD921;<br>&#Xd921<br>&#56321;":                    "�\n&#Xd921\n�",
		"&#1114112; &#x110000; &#00000001; &#x;":             "&#1114112; &#x110000; &#00000001; &#x;",
		"&#128; &#x1F600; &#65":                              "\u0080 😀 A",
		"&&&&amp;":                                           "&&&&",

		"pre<strong>fi</strong>x<img/>es":              "prefixes",
		"a<hr/>b<blockquote>c</blockquote>d":           "a\nb\nc\nd",
		"a<custom-tag>b</custom-tag>c<br>d":            "a\nb\nc\nd",
		"a<!--x-->b&amp;c":                             "ab&c",
		"a<I class='A'>b</I>c":                         "a<I class='A'>b</I>c",
		"<SCRIPT>secret</SCRIPT><style>hidden</style>": "<SCRIPT></SCRIPT><style></style>",
		"a<![CDATA[<b>&amp;</b>]]>b":                   "a<b>&amp;</b>b",
		"a<textarea><b>b</b></textarea>c":              "abc",
	} {
		require.Equal(t, want, strip(input), input)
	}
	spec = must.NotFail(types.NewDocument("type", "htmlStrip", "ignoredTags", types.MakeArray(0)))
	strip, err = compileHTMLStrip(spec)
	require.NoError(t, err)
	require.Equal(t, "a\nb\nc", strip("a<script>x</script>b<style>y</style>c"))
}
