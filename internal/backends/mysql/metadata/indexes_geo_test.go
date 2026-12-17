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
		{Name: "ordinary", Index: "ordinary", Key: []IndexKeyPair{{Field: "name", Descending: true}}},
		{Name: "flat", Index: "flat", Key: []IndexKeyPair{{Field: "flat", Plane2D: true}},
			Plane2DOptions: backends.Plane2DOptions{Min: -600, Max: 600, Bits: 16}},
		{Name: "sphere", Index: "sphere", Key: []IndexKeyPair{{Field: "location", Sphere2D: true}},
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

func TestHashedIndexMetadata(t *testing.T) {
	t.Parallel()
	original := Indexes{
		{Name: "ordinary", Index: "ordinary_physical", Key: []IndexKeyPair{{Field: "tenant"}}},
		{Name: "tenant_hash", Index: "tenant_hash_physical", Hidden: true,
			Key: []IndexKeyPair{{Field: "tenant.id"}, {Field: "account.id", Hashed: true}, {Field: "rank", Descending: true}}},
	}
	encoded := original.marshal()
	ordinary := must.NotFail(encoded.Get(0)).(*types.Document)
	key := must.NotFail(ordinary.Get("key")).(*types.Document)
	require.Equal(t, int32(1), must.NotFail(key.Get("tenant")))

	var decoded Indexes
	require.NoError(t, decoded.unmarshal(encoded))
	require.Equal(t, original, decoded)
	info := decoded[1].BackendInfo()
	require.True(t, info.Hidden)
	require.Equal(t, "hashed", must.NotFail(must.NotFail(info.Document().Get("key")).(*types.Document).Get("account.id")))
	_, _, multikey := MultikeyPath(decoded[1])
	require.False(t, multikey)
}

func TestTextIndexMetadata(t *testing.T) {
	t.Parallel()
	original := Indexes{{
		Name: "search", Index: "search", Hidden: true,
		Key: []IndexKeyPair{{Field: "tenant"}, {Field: "article.body", Text: true}},
		TextOptions: &backends.TextIndexOptions{
			DefaultLanguage: "none", LanguageOverride: "locale", TextIndexVersion: 2,
			Weights: map[string]int32{"article.body": 4},
		},
	}}
	var decoded Indexes
	require.NoError(t, decoded.unmarshal(original.marshal()))
	require.Equal(t, original, decoded)
	info := decoded[0].BackendInfo()
	require.True(t, info.Key[1].Text)
	require.Equal(t, decoded[0].TextOptions, info.TextOptions)
	info.TextOptions.Weights["article.body"] = 9
	cloned := decoded.deepCopy()
	cloned[0].TextOptions.Weights["article.body"] = 10
	require.EqualValues(t, 4, decoded[0].TextOptions.Weights["article.body"])

	_, _, ok := MultikeyPath(IndexInfo{Key: []IndexKeyPair{{Field: "article.body", Text: true}}})
	require.False(t, ok)
}
