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

package backends

import (
	"maps"
	"slices"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// TextIndexWeights returns the indexed text paths and their weights.
func (index IndexInfo) TextIndexWeights() map[string]int32 {
	weights := make(map[string]int32)
	for _, key := range index.Key {
		if key.Text {
			weights[key.Field] = 1
		}
	}
	if index.TextOptions != nil {
		maps.Copy(weights, index.TextOptions.Weights)
	}
	return weights
}

// Document returns the MongoDB representation of an index specification.
func (index IndexInfo) Document() *types.Document {
	indexKey := must.NotFail(types.NewDocument())

	var isText bool

	var isSphere2D, isPlane2D bool

	for _, key := range index.Key {
		if key.Text {
			isText = true

			// Text index fields are reported with the string value "text".
			indexKey.Set(key.Field, "text")

			continue
		}

		if key.Plane2D {
			isPlane2D = true
			indexKey.Set(key.Field, "2d")
			continue
		}

		if key.Sphere2D {
			isSphere2D = true

			// 2dsphere index fields are reported with the string value "2dsphere".
			indexKey.Set(key.Field, "2dsphere")

			continue
		}

		if key.Hashed {
			indexKey.Set(key.Field, "hashed")
			continue
		}

		order := int32(1)
		if key.Descending {
			order = -1
		}

		indexKey.Set(key.Field, order)
	}

	indexDoc := must.NotFail(types.NewDocument(
		"v", int32(2), // for compatibility, the meaning of this field is not documented
		"key", indexKey,
		"name", index.Name,
	))

	// only non-default unique indexes should have unique field in the response
	if index.Sparse {
		indexDoc.Set("sparse", true)
	}
	if index.PrepareUnique {
		indexDoc.Set("prepareUnique", true)
	}
	if index.Unique && index.Name != DefaultIndexName {
		indexDoc.Set("unique", index.Unique)
	}

	if index.ExpireAfterSeconds != nil {
		indexDoc.Set("expireAfterSeconds", *index.ExpireAfterSeconds)
	}

	if isText {
		// Report the text index options, defaulting like MongoDB does
		// (weight 1 per field, english, "language", textIndexVersion 3).
		fields := index.TextIndexWeights()
		weights := types.MakeDocument(len(fields))
		for _, path := range slices.Sorted(maps.Keys(fields)) {
			weights.Set(path, fields[path])
		}

		defaultLanguage := "english"
		languageOverride := "language"
		textIndexVersion := int32(3)

		if index.TextOptions != nil {
			if index.TextOptions.DefaultLanguage != "" {
				defaultLanguage = index.TextOptions.DefaultLanguage
			}

			if index.TextOptions.LanguageOverride != "" {
				languageOverride = index.TextOptions.LanguageOverride
			}

			if index.TextOptions.TextIndexVersion != 0 {
				textIndexVersion = index.TextOptions.TextIndexVersion
			}
		}

		indexDoc.Set("weights", weights)
		indexDoc.Set("default_language", defaultLanguage)
		indexDoc.Set("language_override", languageOverride)
		indexDoc.Set("textIndexVersion", textIndexVersion)
	}

	if isSphere2D {
		// 2dsphere indexes report their version, defaulting like MongoDB does.
		sphereVersion := int32(3)
		if index.Sphere2DIndexVersion != 0 {
			sphereVersion = index.Sphere2DIndexVersion
		}

		indexDoc.Set("2dsphereIndexVersion", sphereVersion)
		index.SphereLevels.AppendTo(indexDoc)
	}

	if isPlane2D {
		options := index.Plane2DOptions.WithDefaults()
		indexDoc.Set("bits", options.Bits)
		indexDoc.Set("min", options.Min)
		indexDoc.Set("max", options.Max)
	}

	// Visible indexes omit the hidden field.
	if index.Hidden {
		indexDoc.Set("hidden", true)
	}

	if index.Collation != nil {
		indexDoc.Set("collation", index.Collation)
	}

	if index.PartialFilterExpression != nil {
		indexDoc.Set("partialFilterExpression", index.PartialFilterExpression)
	}

	return indexDoc
}
