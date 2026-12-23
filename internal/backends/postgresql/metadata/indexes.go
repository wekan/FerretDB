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
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Indexes represents information about all indexes in a collection.
type Indexes []IndexInfo

// IndexInfo represents information about a single index.
type IndexInfo struct {
	ExpireAfterSeconds             *int32
	StatsOffset                    int64
	StatsSince                     time.Time
	Name                           string
	PgIndex                        string
	Key                            []IndexKeyPair
	Unique                         bool
	PrepareUnique, ConvertedUnique bool
	CollationKeyVersion            string
	Sparse                         bool
	Hidden                         bool
	Collation                      *types.Document
	PartialFilterExpression        *types.Document
	Sphere2DIndexVersion           int32
	SphereLevels                   backends.SphereLevels
	Plane2DOptions                 backends.Plane2DOptions
	TextOptions                    *backends.TextIndexOptions
}

// IndexKeyPair consists of a field name and a sort order that are part of the index.
type IndexKeyPair struct {
	Hashed     bool
	Field      string
	Descending bool
	Sphere2D   bool
	Plane2D    bool
	Text       bool
}

// HasText reports whether the index has a text key.
func (index IndexInfo) HasText() bool {
	return slices.ContainsFunc(index.Key, func(key IndexKeyPair) bool { return key.Text })
}

// deepCopy returns a deep copy.
func (indexes Indexes) deepCopy() Indexes {
	res := make(Indexes, len(indexes))

	for i, index := range indexes {
		res[i] = IndexInfo{
			Name:                index.Name,
			PgIndex:             index.PgIndex,
			StatsOffset:         index.StatsOffset,
			StatsSince:          index.StatsSince,
			Key:                 slices.Clone(index.Key),
			Unique:              index.Unique,
			CollationKeyVersion: index.CollationKeyVersion, PrepareUnique: index.PrepareUnique, ConvertedUnique: index.ConvertedUnique,
			Sparse:               index.Sparse,
			Hidden:               index.Hidden,
			Sphere2DIndexVersion: index.Sphere2DIndexVersion,
			SphereLevels:         index.SphereLevels,
			Plane2DOptions:       index.Plane2DOptions,
		}
		if index.TextOptions != nil {
			options := *index.TextOptions
			options.Weights = maps.Clone(options.Weights)
			res[i].TextOptions = &options
		}
		if index.ExpireAfterSeconds != nil {
			seconds := *index.ExpireAfterSeconds
			res[i].ExpireAfterSeconds = &seconds
		}
		if index.Collation != nil {
			res[i].Collation = index.Collation.DeepCopy()
		}
		if index.PartialFilterExpression != nil {
			res[i].PartialFilterExpression = index.PartialFilterExpression.DeepCopy()
		}
	}

	return res
}

// marshal returns [*types.Array] for indexes.
func (indexes Indexes) marshal() *types.Array {
	res := types.MakeArray(len(indexes))

	for _, index := range indexes {
		key := types.MakeDocument(len(index.Key))
		geo := types.MakeDocument(0)

		for _, pair := range index.Key {
			switch {
			case pair.Hashed:
				key.Set(pair.Field, "hashed")
				continue
			case pair.Text:
				key.Set(pair.Field, "text")
				continue
			}
			order := int32(1)
			if pair.Descending {
				order = int32(-1)
			}

			key.Set(pair.Field, order)
			switch {
			case pair.Sphere2D:
				geo.Set(pair.Field, "2dsphere")
			case pair.Plane2D:
				geo.Set(pair.Field, "2d")
			}
		}

		entry := must.NotFail(types.NewDocument(
			"pgindex", index.PgIndex,
			"name", index.Name,
			"key", key,
			"unique", index.Unique,
		))
		if index.ExpireAfterSeconds != nil {
			entry.Set("expireAfterSeconds", *index.ExpireAfterSeconds)
		}
		if !index.StatsSince.IsZero() {
			entry.Set("statsOffset", index.StatsOffset)
			entry.Set("statsSince", index.StatsSince)
			// BSON dates lose sub-millisecond precision. Preserve PostgreSQL's
			// timestamp for resets and edits in the same millisecond.
			entry.Set("statsSinceMicros", index.StatsSince.UnixMicro())
		}
		if geo.Len() != 0 {
			entry.Set("geo", geo)
		}
		if index.PrepareUnique {
			entry.Set("prepareUnique", true)
		}
		if index.CollationKeyVersion != "" {
			entry.Set("collationKeyVersion", index.CollationKeyVersion)
		}
		if index.ConvertedUnique {
			entry.Set("convertedUnique", true)
		}
		if index.Sparse {
			entry.Set("sparse", true)
		}
		if index.Hidden {
			entry.Set("hidden", true)
		}
		if index.Collation != nil {
			entry.Set("collation", index.Collation)
		}
		if index.PartialFilterExpression != nil {
			entry.Set("partialFilterExpression", index.PartialFilterExpression)
		}
		if index.Sphere2DIndexVersion != 0 {
			entry.Set("2dsphereIndexVersion", index.Sphere2DIndexVersion)
		}
		index.SphereLevels.AppendTo(entry)
		if options := index.Plane2DOptions; options.Bits != 0 {
			entry.Set("plane2DOptions", must.NotFail(types.NewDocument("min", options.Min, "max", options.Max, "bits", options.Bits)))
		}
		if options := index.TextOptions; options != nil {
			weights := types.MakeDocument(len(options.Weights))
			for _, field := range slices.Sorted(maps.Keys(options.Weights)) {
				weights.Set(field, options.Weights[field])
			}
			entry.Set("textOptions", must.NotFail(types.NewDocument(
				"weights", weights,
				"defaultLanguage", options.DefaultLanguage,
				"languageOverride", options.LanguageOverride,
				"textIndexVersion", options.TextIndexVersion,
			)))
		}
		res.Append(entry)
	}

	return res
}

// unmarshal sets indexes from [*types.Array].
func (s *Indexes) unmarshal(a *types.Array) error {
	res := make(Indexes, a.Len())

	iter := a.Iterator()
	defer iter.Close()

	for {
		i, v, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return lazyerrors.Error(err)
		}

		index := v.(*types.Document)

		keyDoc := must.NotFail(index.Get("key")).(*types.Document)
		geoValue, _ := index.Get("geo")
		geo, _ := geoValue.(*types.Document)
		hiddenValue, _ := index.Get("hidden")
		hidden, _ := hiddenValue.(bool)
		sparseValue, _ := index.Get("sparse")
		sparse, _ := sparseValue.(bool)
		keyVersionValue, _ := index.Get("collationKeyVersion")
		keyVersion, _ := keyVersionValue.(string)
		collationValue, _ := index.Get("collation")
		collation, _ := collationValue.(*types.Document)
		partialValue, _ := index.Get("partialFilterExpression")
		partial, _ := partialValue.(*types.Document)
		versionValue, _ := index.Get("2dsphereIndexVersion")
		version, _ := versionValue.(int32)
		var planar backends.Plane2DOptions
		if entry, err := index.Get("plane2DOptions"); err == nil {
			options := entry.(*types.Document)
			planar.Min = must.NotFail(options.Get("min")).(float64)
			planar.Max = must.NotFail(options.Get("max")).(float64)
			planar.Bits = must.NotFail(options.Get("bits")).(int32)
		}
		fields := keyDoc.Keys()
		orders := keyDoc.Values()
		key := make([]IndexKeyPair, keyDoc.Len())

		for j, f := range fields {
			switch orders[j] {
			case "hashed":
				key[j] = IndexKeyPair{Field: f, Hashed: true}
				continue
			case "text":
				key[j] = IndexKeyPair{Field: f, Text: true}
				continue
			}
			descending := false
			if orders[j].(int32) == -1 {
				descending = true
			}

			kind, _ := geo.Get(f)
			key[j] = IndexKeyPair{
				Sphere2D:   kind == "2dsphere",
				Plane2D:    kind == "2d",
				Field:      f,
				Descending: descending,
			}
		}

		// it was possible for it to be null in pgdb
		v, _ = index.Get("unique")
		unique, _ := v.(bool)

		res[i] = IndexInfo{
			Name:                must.NotFail(index.Get("name")).(string),
			PgIndex:             must.NotFail(index.Get("pgindex")).(string),
			Key:                 key,
			Unique:              unique,
			CollationKeyVersion: keyVersion, PrepareUnique: index.Has("prepareUnique"), ConvertedUnique: index.Has("convertedUnique"),
			Sparse:                  sparse,
			Hidden:                  hidden,
			Collation:               collation,
			PartialFilterExpression: partial,
			Sphere2DIndexVersion:    version,
			SphereLevels:            backends.ReadSphereLevels(index),
			Plane2DOptions:          planar,
		}
		if value, _ := index.Get("textOptions"); value != nil {
			options := value.(*types.Document)
			weights := must.NotFail(options.Get("weights")).(*types.Document)
			res[i].TextOptions = &backends.TextIndexOptions{
				DefaultLanguage:  must.NotFail(options.Get("defaultLanguage")).(string),
				LanguageOverride: must.NotFail(options.Get("languageOverride")).(string),
				TextIndexVersion: must.NotFail(options.Get("textIndexVersion")).(int32),
			}
			if weights.Len() != 0 {
				res[i].TextOptions.Weights = make(map[string]int32, weights.Len())
				for _, field := range weights.Keys() {
					res[i].TextOptions.Weights[field] = must.NotFail(weights.Get(field)).(int32)
				}
			}
		}
		if value, _ := index.Get("statsSince"); value != nil {
			res[i].StatsSince, _ = value.(time.Time)
		}
		if value, _ := index.Get("statsSinceMicros"); value != nil {
			if micros, ok := value.(int64); ok {
				res[i].StatsSince = time.UnixMicro(micros).UTC()
			}
		}
		if value, _ := index.Get("statsOffset"); value != nil {
			res[i].StatsOffset, _ = value.(int64)
		}
		if value, _ := index.Get("expireAfterSeconds"); value != nil {
			if seconds, ok := value.(int32); ok {
				res[i].ExpireAfterSeconds = &seconds
			}
		}
	}

	*s = res

	return nil
}
