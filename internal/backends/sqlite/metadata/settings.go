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
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// Settings represents collection settings.
type Settings struct {
	Validation         backends.ValidationOptions `json:"validation,omitzero"`
	ChangeStreamImages *bool                      `json:"changeStreamImages,omitempty"`
	UUID               string                     `json:"uuid"`
	JournalID          string                     `json:"journalID,omitempty"`
	Indexes            []IndexInfo                `json:"indexes"`
	CappedSize         int64                      `json:"cappedSize"`
	CappedDocuments    int64                      `json:"cappedDocuments"`
	TimeSeries         backends.TimeSeriesOptions `json:"timeseries,omitzero"`
	IndexFormat        int                        `json:"indexFormat,omitempty"`
	// Storage is StorageJSONB when the documents are stored as SQLite JSONB
	// (storage.go), empty for the sjson text every older table holds.
	Storage string `json:"storage,omitempty"`
}

func (s Settings) changeJournalID() string {
	if s.JournalID != "" {
		return s.JournalID
	}
	return s.UUID
}

// IndexInfo represents information about a single index.
type IndexInfo struct {
	Name string         `json:"name"`
	Key  []IndexKeyPair `json:"key"`
	// TimeSeriesTTL marks a physical partial time-series index.
	TimeSeriesTTL bool `json:"timeseriesTTL,omitempty"`
	// ExpireAfterSeconds, when non-nil, marks this as a TTL index.
	ExpireAfterSeconds *int32 `json:"expireAfterSeconds,omitempty"`
	Unique             bool   `json:"unique"`
	PrepareUnique      bool   `json:"prepareUnique,omitempty"`
	ConvertedUnique    bool   `json:"convertedUnique,omitempty"`
	Sparse             bool   `json:"sparse,omitempty"`
	// TextOptions, when non-nil, marks this as a text index and carries its options.
	TextOptions *TextIndexOptions `json:"textOptions,omitempty"`
	// Hidden excludes the index from query planning while retaining maintenance.
	Hidden bool `json:"hidden,omitempty"`
	// CollationKeyVersion tracks the Unicode data used by persisted keys.
	CollationKeyVersion string `json:"collationKeyVersion,omitempty"`
	// Collation holds the SJSON locale options used for unique key extraction.
	Collation json.RawMessage `json:"collation,omitempty"`
	// PartialFilterExpression holds the SJSON predicate used for index membership.
	PartialFilterExpression json.RawMessage `json:"partialFilterExpression,omitempty"`
	// Sphere2DIndexVersion, when non-zero, is the 2dsphereIndexVersion option of a 2dsphere index.
	Sphere2DIndexVersion int32                   `json:"sphere2dIndexVersion,omitempty"`
	SphereLevels         backends.SphereLevels   `json:"sphereLevels,omitzero"`
	Plane2DOptions       backends.Plane2DOptions `json:"plane2dOptions,omitzero"`
}

// TextIndexOptions holds the options of a MongoDB text index. Note that FerretDB
// stores these options so that the index round-trips through listIndexes, but it
// does not build a real inverted (full-text) index; see the $text query operator.
type TextIndexOptions struct {
	Weights          map[string]int32 `json:"weights,omitempty"`
	DefaultLanguage  string           `json:"defaultLanguage,omitempty"`
	LanguageOverride string           `json:"languageOverride,omitempty"`
	TextIndexVersion int32            `json:"textIndexVersion,omitempty"`
}

// IndexKeyPair consists of a field name and a sort order that are part of the index.
type IndexKeyPair struct {
	Hashed     bool   `json:"hashed,omitempty"`
	Field      string `json:"field"`
	Descending bool   `json:"descending"`
	// DateScalar indexes a validated BSON date by its numeric milliseconds.
	DateScalar bool `json:"dateScalar,omitempty"`
	// Text marks this key as a text index field (its requested value was "text").
	Text bool `json:"text,omitempty"`
	// Sphere2D marks this key as a 2dsphere index field (its requested value was "2dsphere").
	Sphere2D bool `json:"sphere2d,omitempty"`
	Plane2D  bool `json:"plane2d,omitempty"`
}

// deepCopy returns a deep copy.
func (s Settings) deepCopy() Settings {
	indexes := make([]IndexInfo, len(s.Indexes))

	for i, index := range s.Indexes {
		indexes[i] = IndexInfo{
			Name:                index.Name,
			CollationKeyVersion: index.CollationKeyVersion,
			TimeSeriesTTL:       index.TimeSeriesTTL,
			Key:                 slices.Clone(index.Key),
			ExpireAfterSeconds:  index.ExpireAfterSeconds,
			Unique:              index.Unique,
			PrepareUnique:       index.PrepareUnique, ConvertedUnique: index.ConvertedUnique,
			Sparse:               index.Sparse,
			Hidden:               index.Hidden,
			Sphere2DIndexVersion: index.Sphere2DIndexVersion,
			SphereLevels:         index.SphereLevels,
			Plane2DOptions:       index.Plane2DOptions,
		}

		if index.Collation != nil {
			indexes[i].Collation = slices.Clone(index.Collation)
		}

		if index.PartialFilterExpression != nil {
			indexes[i].PartialFilterExpression = slices.Clone(index.PartialFilterExpression)
		}

		if index.TextOptions != nil {
			opts := *index.TextOptions

			if index.TextOptions.Weights != nil {
				opts.Weights = make(map[string]int32, len(index.TextOptions.Weights))
				for k, v := range index.TextOptions.Weights {
					opts.Weights[k] = v
				}
			}

			indexes[i].TextOptions = &opts
		}
	}

	return Settings{
		UUID:               s.UUID,
		JournalID:          s.JournalID,
		Indexes:            indexes,
		CappedSize:         s.CappedSize,
		CappedDocuments:    s.CappedDocuments,
		Validation:         s.Validation,
		ChangeStreamImages: s.ChangeStreamImages,
		TimeSeries:         s.TimeSeries,
		IndexFormat:        s.IndexFormat,
		Storage:            s.Storage,
	}
}

// Value implements driver.Valuer interface.
func (s Settings) Value() (driver.Value, error) {
	res, err := json.Marshal(s)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return string(res), nil
}

// Scan implements sql.Scanner interface.
func (s *Settings) Scan(src any) error {
	var decoded Settings
	var err error

	switch src := src.(type) {
	case nil:
		// The zero value represents absent settings.
	case []byte:
		err = json.Unmarshal(src, &decoded)
	case string:
		err = json.Unmarshal([]byte(src), &decoded)
	default:
		panic("can't scan collection settings")
	}

	if err != nil {
		return lazyerrors.Error(err)
	}

	*s = decoded
	return nil
}

// check interfaces
var (
	_ driver.Valuer = Settings{}
	_ sql.Scanner   = (*Settings)(nil)
)
