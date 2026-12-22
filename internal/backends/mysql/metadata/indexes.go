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
	"cmp"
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

// BackendIndexes converts and sorts the collection indexes for callers.
func (indexes Indexes) BackendIndexes() []backends.IndexInfo {
	public := make([]backends.IndexInfo, len(indexes))
	for i, index := range indexes {
		public[i] = index.BackendInfo()
	}
	slices.SortFunc(public, func(a, b backends.IndexInfo) int { return cmp.Compare(a.Name, b.Name) })
	return public
}

// IndexInfo represents information about a single index.
type IndexInfo struct {
	// nil identifies an index that predates history tracking.
	geoPrefixMultikey       *bool
	ExpireAfterSeconds      *int32
	StatsOffset             int64
	StatsSince              time.Time
	Name                    string
	Index                   string
	Key                     []IndexKeyPair
	Unique                  bool
	PrepareUnique           bool
	ConvertedUnique         bool
	Sparse                  bool
	SparseColumn            string
	UniqueDigest            string
	Hidden                  bool
	Collation               *types.Document
	PartialFilterExpression *types.Document
	Sphere2DIndexVersion    int32
	SphereLevels            backends.SphereLevels
	Plane2DOptions          backends.Plane2DOptions
	TextOptions             *backends.TextIndexOptions
}

// BackendInfo returns the public index definition.
func (index IndexInfo) BackendInfo() backends.IndexInfo {
	info := backends.IndexInfo{
		Name:                    index.Name,
		ExpireAfterSeconds:      index.ExpireAfterSeconds,
		Hidden:                  index.Hidden,
		Collation:               index.Collation,
		PartialFilterExpression: index.PartialFilterExpression,
		Sphere2DIndexVersion:    index.Sphere2DIndexVersion,
		SphereLevels:            index.SphereLevels,
		Plane2DOptions:          index.Plane2DOptions,
		TextOptions:             cloneTextOptions(index.TextOptions),
		Unique:                  index.Unique,
		PrepareUnique:           index.PrepareUnique,
		Sparse:                  index.Sparse,
		Key:                     make([]backends.IndexKeyPair, len(index.Key)),
	}

	for j, key := range index.Key {
		info.Key[j] = backends.IndexKeyPair{
			Field:      key.Field,
			Descending: key.Descending,
			Sphere2D:   key.Sphere2D,
			Plane2D:    key.Plane2D,
			Hashed:     key.Hashed,
			Text:       key.Text,
		}
	}
	return info
}

// IndexKeyPair consists of a field name and a sort order that are part of the index.
type IndexKeyPair struct {
	Text       bool
	Hashed     bool
	Field      string
	Descending bool
	Sphere2D   bool
	Plane2D    bool
}

// deepCopy returns a deep copy.
func (indexes Indexes) deepCopy() Indexes {
	res := make(Indexes, len(indexes))

	for i, index := range indexes {
		res[i] = IndexInfo{
			Name:                 index.Name,
			Index:                index.Index,
			StatsOffset:          index.StatsOffset,
			StatsSince:           index.StatsSince,
			Key:                  slices.Clone(index.Key),
			Unique:               index.Unique,
			PrepareUnique:        index.PrepareUnique,
			ConvertedUnique:      index.ConvertedUnique,
			Sparse:               index.Sparse,
			SparseColumn:         index.SparseColumn,
			UniqueDigest:         index.UniqueDigest,
			Hidden:               index.Hidden,
			Sphere2DIndexVersion: index.Sphere2DIndexVersion,
			SphereLevels:         index.SphereLevels,
			Plane2DOptions:       index.Plane2DOptions,
			TextOptions:          cloneTextOptions(index.TextOptions),
		}
		if index.Collation != nil {
			res[i].Collation = index.Collation.DeepCopy()
		}
		if index.geoPrefixMultikey != nil {
			value := *index.geoPrefixMultikey
			res[i].geoPrefixMultikey = &value
		}
		if index.ExpireAfterSeconds != nil {
			seconds := *index.ExpireAfterSeconds
			res[i].ExpireAfterSeconds = &seconds
		}
		if index.PartialFilterExpression != nil {
			res[i].PartialFilterExpression = index.PartialFilterExpression.DeepCopy()
		}
	}

	return res
}

func cloneTextOptions(options *backends.TextIndexOptions) *backends.TextIndexOptions {
	if options == nil {
		return nil
	}
	copied := *options
	copied.Weights = maps.Clone(options.Weights)
	return &copied
}

// marshal returns [*types.Array] for indexes.
func (indexes Indexes) marshal() *types.Array {
	res := types.MakeArray(len(indexes))

	for _, index := range indexes {
		key := types.MakeDocument(len(index.Key))
		geo := types.MakeDocument(0)

		for _, pair := range index.Key {
			if pair.Text {
				key.Set(pair.Field, "text")
				continue
			}
			if pair.Hashed {
				key.Set(pair.Field, "hashed")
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
			"name", index.Name,
			"index", index.Index,
			"key", key,
			"unique", index.Unique,
		))
		if index.PrepareUnique {
			entry.Set("prepareUnique", true)
		}
		if index.UniqueDigest != "" {
			entry.Set("uniqueDigest", index.UniqueDigest)
		}
		if index.ConvertedUnique {
			entry.Set("convertedUnique", true)
		}
		if index.geoPrefixMultikey != nil {
			entry.Set("geoPrefixMultikey", *index.geoPrefixMultikey)
		}
		if index.Collation != nil {
			entry.Set("collation", index.Collation)
		}
		if index.Sparse {
			entry.Set("sparse", true)
			if index.SparseColumn != "" {
				entry.Set("sparseColumn", index.SparseColumn)
			}
		}
		if !index.StatsSince.IsZero() {
			entry.Set("statsOffset", index.StatsOffset)
			entry.Set("statsSince", index.StatsSince)
		}
		if geo.Len() != 0 {
			entry.Set("geo", geo)
		}
		if index.PartialFilterExpression != nil {
			entry.Set("partialFilterExpression", index.PartialFilterExpression)
		}
		if index.ExpireAfterSeconds != nil {
			entry.Set("expireAfterSeconds", *index.ExpireAfterSeconds)
		}
		if options := index.TextOptions; options != nil {
			weights := types.MakeDocument(len(options.Weights))
			for _, field := range slices.Sorted(maps.Keys(options.Weights)) {
				weights.Set(field, options.Weights[field])
			}
			entry.Set("textOptions", must.NotFail(types.NewDocument(
				"defaultLanguage", options.DefaultLanguage, "languageOverride", options.LanguageOverride,
				"textIndexVersion", options.TextIndexVersion, "weights", weights,
			)))
		}
		if index.Hidden {
			entry.Set("hidden", true)
		}
		if geo.Len() != 0 || slices.ContainsFunc(index.Key, func(key IndexKeyPair) bool { return key.Hashed || key.Text }) {
			if index.Sphere2DIndexVersion != 0 {
				entry.Set("2dsphereIndexVersion", index.Sphere2DIndexVersion)
			}
		}
		index.SphereLevels.AppendTo(entry)
		if options := index.Plane2DOptions; options.Bits != 0 {
			entry.Set("plane2DOptions", must.NotFail(types.NewDocument("min", options.Min, "max", options.Max, "bits", options.Bits)))
		}
		res.Append(entry)
	}

	return res
}

func (s *Indexes) unmarshal(a *types.Array) error {
	res := make([]IndexInfo, a.Len())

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
			if orders[j] == "text" {
				key[j] = IndexKeyPair{Field: f, Text: true}
				continue
			}
			if orders[j] == "hashed" {
				key[j] = IndexKeyPair{Field: f, Hashed: true}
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

		v, _ = index.Get("unique")
		unique, _ := v.(bool)
		v, _ = index.Get("sparse")
		sparse, _ := v.(bool)
		v, _ = index.Get("sparseColumn")
		sparseColumn, _ := v.(string)
		v, _ = index.Get("uniqueDigest")
		digest, _ := v.(string)

		res[i] = IndexInfo{
			Name:                    must.NotFail(index.Get("name")).(string),
			Index:                   must.NotFail(index.Get("index")).(string),
			Key:                     key,
			Unique:                  unique,
			PrepareUnique:           index.Has("prepareUnique"),
			ConvertedUnique:         index.Has("convertedUnique"),
			Sparse:                  sparse,
			SparseColumn:            sparseColumn,
			UniqueDigest:            digest,
			Hidden:                  hidden,
			Collation:               collation,
			PartialFilterExpression: partial,
			Sphere2DIndexVersion:    version,
			SphereLevels:            backends.ReadSphereLevels(index),
			Plane2DOptions:          planar,
		}
		if value, _ := index.Get("geoPrefixMultikey"); value != nil {
			if flag, ok := value.(bool); ok {
				res[i].geoPrefixMultikey = &flag
			}
		}
		if value, _ := index.Get("textOptions"); value != nil {
			entry := value.(*types.Document)
			weightsDoc := must.NotFail(entry.Get("weights")).(*types.Document)
			weights := make(map[string]int32, weightsDoc.Len())
			for _, field := range weightsDoc.Keys() {
				weights[field] = must.NotFail(weightsDoc.Get(field)).(int32)
			}
			res[i].TextOptions = &backends.TextIndexOptions{
				DefaultLanguage:  must.NotFail(entry.Get("defaultLanguage")).(string),
				LanguageOverride: must.NotFail(entry.Get("languageOverride")).(string),
				TextIndexVersion: must.NotFail(entry.Get("textIndexVersion")).(int32),
				Weights:          weights,
			}
		}
		if value, _ := index.Get("statsSince"); value != nil {
			res[i].StatsSince, _ = value.(time.Time)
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
