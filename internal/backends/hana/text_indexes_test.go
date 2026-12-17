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

func TestHANATextIndexVisibility(t *testing.T) {
	t.Parallel()
	def := textIndexDefinition{Name: "search", Key: []backends.IndexKeyPair{{Field: "org"}, {Field: "body", Text: true}}, Options: &backends.TextIndexOptions{DefaultLanguage: "none", Weights: map[string]int32{"body": 3}}}
	raw, err := json.Marshal(def)
	require.NoError(t, err)
	hidden := true
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: def.Name}, Hidden: &hidden}
	updated, old, err := editTextVisibility(raw, change)
	require.NoError(t, err)
	require.False(t, *old.Hidden)
	var decoded textIndexDefinition
	require.NoError(t, json.Unmarshal(updated, &decoded))
	def.Hidden = true
	require.Equal(t, def, decoded)
	same, old, err := editTextVisibility(updated, change)
	require.NoError(t, err)
	require.Nil(t, same)
	require.Nil(t, old.Hidden)
	hidden = false
	change.Name = ""
	change.Key = def.Key
	restored, old, err := editTextVisibility(updated, change)
	require.NoError(t, err)
	require.True(t, *old.Hidden)
	require.Equal(t, raw, restored)
	change.Key = def.Key[1:]
	_, _, err = editTextVisibility(updated, change)
	require.Error(t, err)
	change.IndexExpiration = backends.IndexExpiration{Name: "physical"}
	_, _, err = editTextVisibility(updated, change)
	require.ErrorIs(t, err, backends.ErrIndexVisibilityUnsupported)
	require.ErrorIs(t, visibilitySelectorError([]backends.IndexInfo{{Name: "physical"}}, change), backends.ErrIndexVisibilityUnsupported)
	require.ErrorContains(t, visibilitySelectorError(nil, change), "cannot find index")
	change.Name = backends.DefaultIndexName
	require.ErrorContains(t, visibilitySelectorError([]backends.IndexInfo{{Name: backends.DefaultIndexName}}, change), "cannot hide")
	_, _, err = editTextVisibility([]byte("{"), change)
	require.Error(t, err)
	c := new(collection)
	change.SetExpiration = true
	_, err = c.ModifyIndex(t.Context(), change)
	require.ErrorIs(t, err, backends.ErrIndexExpirationUnsupported)
	change.SetExpiration = false
	change.Images = &hidden
	_, err = c.ModifyIndex(t.Context(), change)
	require.ErrorIs(t, err, backends.ErrChangeJournalUnsupported)
	change.Images = nil
	change.Validation.Level = "strict"
	_, err = c.ModifyIndex(t.Context(), change)
	require.ErrorIs(t, err, backends.ErrValidationUnsupported)
}
