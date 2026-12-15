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

package types

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/util/must"
)

//go:generate ../../bin/stringer -linecomment -type ValidationErrorCode

// ValidationErrorCode represents ValidationData error code.
type ValidationErrorCode int

const (
	_ ValidationErrorCode = iota

	// ErrValidation indicates that document is invalid.
	ErrValidation

	// ErrWrongIDType indicates that _id field is invalid.
	ErrWrongIDType

	// ErrIDNotFound indicates that _id field is not found.
	ErrIDNotFound
)

// ValidationError describes an error that could occur when validating a document.
type ValidationError struct {
	code   ValidationErrorCode
	reason error
}

// newValidationError creates a new ValidationError.
func newValidationError(code ValidationErrorCode, reason error) error {
	return &ValidationError{reason: reason, code: code}
}

// Error implements the error interface.
func (e *ValidationError) Error() string {
	return e.reason.Error()
}

// Code returns the ValidationError code.
func (e *ValidationError) Code() ValidationErrorCode {
	return e.code
}

// ValidateData checks if the document represents a valid "data document".
// It places `_id` field into the fields slice 0 index.
// It replaces negative zero -0 with valid positive zero 0.
// If the document is not valid it returns *ValidationError.
func (d *Document) ValidateData() error {
	return d.validateData(true)
}

// validateData applies different validation rules to the `_id` field depending on the document level.
func (d *Document) validateData(isTopLevel bool) error {
	d.moveIDToTheFirstIndex()

	keys := d.Keys()
	values := d.Values()

	duplicateChecker := make(map[string]struct{}, len(keys))
	var idPresent bool

	for i, key := range keys {
		// integration tests for those cases are in the `dance` repo

		if !utf8.ValidString(key) {
			return newValidationError(ErrValidation, fmt.Errorf("invalid key: %q (not a valid UTF-8 string)", key))
		}

		if strings.HasPrefix(key, "$") {
			return newValidationError(ErrValidation, fmt.Errorf("invalid key: %q (key must not start with '$' sign)", key))
		}

		// Keys containing '.' are deliberately ALLOWED: MongoDB 3.6+
		// accepts documents with literal dotted field names, and data migrated from a
		// real MongoDB can legitimately contain them (importers, CollectionFS-era
		// metadata, third-party tools). Rejecting them made every such document fail to
		// insert during a MongoDB -> FerretDB migration, silently dropping data.
		// As in MongoDB, query/update paths still interpret '.' as a path separator, so
		// a literal dotted key is stored and round-tripped but not addressable by path —
		// exactly MongoDB's own semantics.

		if _, ok := duplicateChecker[key]; ok {
			return newValidationError(ErrValidation, fmt.Errorf("invalid key: %q (duplicate keys are not allowed)", key))
		}
		duplicateChecker[key] = struct{}{}

		if key == "_id" {
			idPresent = true
		}

		value := values[i]

		switch value := value.(type) {
		case *Document:
			err := value.validateData(false)
			if err != nil {
				var vErr *ValidationError

				if errors.As(err, &vErr) && vErr.code == ErrIDNotFound {
					continue
				}

				return err
			}
		case *Array:
			if isTopLevel && key == "_id" {
				return newValidationError(ErrWrongIDType, fmt.Errorf("The '_id' value cannot be of type array"))
			}

			// GeoJSON shapes use nested coordinate arrays with a fixed structure.
			if key == "coordinates" {
				kind, _ := d.Get("type")
				depth := 0
				switch kind {
				case "MultiPoint", "LineString":
					depth = 1
				case "MultiLineString", "Polygon":
					depth = 2
				case "MultiPolygon":
					depth = 3
				}
				if depth != 0 && validateGeoCoordinates(value, depth) {
					continue
				}
			}

			for i := 0; i < value.Len(); i++ {
				item := must.NotFail(value.Get(i))

				switch item := item.(type) {
				case *Document:
					err := item.validateData(false)
					if err != nil {
						var vErr *ValidationError

						if errors.As(err, &vErr) && vErr.code == ErrIDNotFound {
							continue
						}

						return err
					}
				case *Array:
					return newValidationError(ErrValidation, fmt.Errorf(
						"invalid value: { %q: %v } (nested arrays are not supported)", key, FormatAnyValue(value),
					))
				case float64:
					if item == 0 && math.Signbit(item) {
						must.NoError(value.Set(i, math.Copysign(0, +1)))
					}
				}
			}
		case float64:
			// MongoDB itself stores +Inf/-Inf doubles without complaint; sjson (the
			// storage encoding, see internal/handler/sjson/double.go) round-trips
			// them the same way it already did NaN, so there is no longer a
			// storage-layer reason to reject them here.
			if value == 0 && math.Signbit(value) {
				d.Set(key, math.Copysign(0, +1))
			}
		case Regex:
			if isTopLevel && key == "_id" {
				return newValidationError(ErrWrongIDType, fmt.Errorf("The '_id' value cannot be of type regex"))
			}
		}
	}

	if !idPresent {
		return newValidationError(ErrIDNotFound, fmt.Errorf("invalid document: document must contain '_id' field"))
	}

	return nil
}

// validateGeoCoordinates recognizes nested numeric positions and normalizes negative zero.
func validateGeoCoordinates(coordinates *Array, depth int) bool {
	if depth != 0 {
		for i := 0; i < coordinates.Len(); i++ {
			member, ok := must.NotFail(coordinates.Get(i)).(*Array)
			if !ok || !validateGeoCoordinates(member, depth-1) {
				return false
			}
		}
		return true
	}
	if coordinates.Len() < 2 {
		return false
	}
	for i := 0; i < coordinates.Len(); i++ {
		switch number := must.NotFail(coordinates.Get(i)).(type) {
		case int32, int64:
		case float64:
			if math.IsNaN(number) || math.IsInf(number, 0) {
				return false
			}
			if number == 0 && math.Signbit(number) {
				must.NoError(coordinates.Set(i, float64(0)))
			}
		default:
			return false
		}
	}
	return true
}
