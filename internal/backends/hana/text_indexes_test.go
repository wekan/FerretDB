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

package hana

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
)

func TestHANATextIndexDefinition(t *testing.T) {
	t.Parallel()
	original := textIndexDefinition{
		Name: "search", Hidden: true,
		Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "nested.body", Text: true}},
		Options: &backends.TextIndexOptions{
			Weights: map[string]int32{"nested.body": 4}, DefaultLanguage: "none",
			LanguageOverride: "locale", TextIndexVersion: 2,
		},
	}
	raw, err := json.Marshal(original)
	require.NoError(t, err)
	var decoded textIndexDefinition
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, original.indexInfo(), decoded.indexInfo())
}
