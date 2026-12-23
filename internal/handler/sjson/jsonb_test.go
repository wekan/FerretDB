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

package sjson

import (
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestJSONBStrings(t *testing.T) {
	text := "a\x00b"
	marker := must.NotFail(types.NewDocument("$nul", "610062"))
	original := must.NotFail(types.NewDocument("text", text, "doc", marker, "literal", `a\u0000b`, "mixed", "\\u0000\"\x00\x00"))
	raw, err := MarshalJSONB(original)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"text":{"$nul":"610062"}`)
	decoded, err := Unmarshal(raw)
	require.NoError(t, err)
	require.Equal(t, original, decoded)
	selected, err := UnmarshalFields(raw, []string{"text"})
	require.NoError(t, err)
	require.Equal(t, text, must.NotFail(selected.Get("text")))
	for _, value := range []string{"plain", `\u0000`, `"\u0000"`, `{"$nul":"610062"}`} {
		require.Equal(t, must.NotFail(MarshalSingleValue(value)), must.NotFail(MarshalJSONBValue(value)))
	}
	for _, raw := range []string{`{"$nul":"no"}`, `{"$nul":"ff00"}`, `{"$nul":"61"}`, `{"$nul":"00","other":""}`} {
		var value storedText
		require.Error(t, value.UnmarshalJSON([]byte(raw)))
	}
}
