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

package metadata

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestGeospatialIndexMetadata(t *testing.T) {
	t.Parallel()
	original := Indexes{
		{Name: "ordinary", PgIndex: "ordinary", Key: []IndexKeyPair{{Field: "name", Descending: true}}},
		{Name: "flat", PgIndex: "flat", Key: []IndexKeyPair{{Field: "flat", Plane2D: true}},
			Plane2DOptions: backends.Plane2DOptions{Min: -600, Max: 600, Bits: 16}},
		{Name: "sphere", PgIndex: "sphere", Key: []IndexKeyPair{{Field: "location", Sphere2D: true}},
			Hidden: true, Sphere2DIndexVersion: 3, SphereLevels: backends.SphereLevels{HasCoarsest: true, HasFinest: true, Finest: 8}, PartialFilterExpression: must.NotFail(types.NewDocument("active", true))},
	}
	encoded := original.marshal()
	ordinary := must.NotFail(encoded.Get(0)).(*types.Document)
	require.False(t, ordinary.Has("geo"), "keep the existing format for non-geospatial indexes")
	var decoded Indexes
	require.NoError(t, decoded.unmarshal(encoded))
	require.Equal(t, original, decoded)

	copy := decoded.deepCopy()
	copy[2].PartialFilterExpression.Set("active", false)
	require.Equal(t, true, must.NotFail(decoded[2].PartialFilterExpression.Get("active")))
}

func TestTextIndexMetadata(t *testing.T) {
	t.Parallel()
	original := Indexes{
		{Name: "plain", PgIndex: "plain", Key: []IndexKeyPair{{Field: "body"}}},
		{
			Name: "text", PgIndex: "text", Key: []IndexKeyPair{{Field: "tenant"}, {Field: "title", Text: true}, {Field: "body", Text: true}},
			TextOptions: &backends.TextIndexOptions{
				Weights: map[string]int32{"title": 5, "body": 2}, DefaultLanguage: "spanish",
				LanguageOverride: "locale", TextIndexVersion: 2,
			},
		},
	}
	var decoded Indexes
	require.NoError(t, decoded.unmarshal(original.marshal()))
	require.Equal(t, original, decoded)
	require.False(t, decoded[0].HasText())
	require.True(t, decoded[1].HasText())
	require.True(t, decoded[1].BackendInfo().Key[2].Text)
	require.Equal(t, original[1].TextOptions, decoded[1].BackendInfo().TextOptions)

	copy := decoded.deepCopy()
	copy[1].TextOptions.Weights["title"] = 1
	require.EqualValues(t, 5, decoded[1].TextOptions.Weights["title"])
}
