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
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestSearchASCIIFolding(t *testing.T) {
	for input, want := range map[string]string{
		"": "", "Ｆﬃ⑳⒜ßÆ": "Fffi20(a)ssAE", "Café Straße": "Cafe Strasse",
		"Cafe\u0301 漢字 🎉": "Cafe\u0301 漢字 🎉",
	} {
		require.Equal(t, want, foldASCII(input))
	}
	// Reference digest from Lucene's switch applied to every BMP scalar in order.
	var all strings.Builder
	for r := rune(0); r <= 0xffff; r++ {
		if utf8.ValidRune(r) {
			all.WriteRune(r)
		}
	}
	require.Len(t, asciiFolds, 1242)
	require.Equal(t, "eeafcc460e71373d241bdce80db9ed6694cf36225266dda5d2d617f55d285ec2", fmt.Sprintf("%x", sha256.Sum256([]byte(foldASCII(all.String())))))
}
