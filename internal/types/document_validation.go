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
	"fmt"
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
// If the document is not valid it returns *ValidationError.
func (d *Document) ValidateData() error {
	return d.validateData(true)
}

// validateData applies different validation rules to the `_id` field depending on the document level.
func (d *Document) validateData(isTopLevel bool) error {
	d.moveIDToTheFirstIndex()

	keys := d.Keys()
	values := d.Values()

	ref, _ := d.Get("$ref")
	database, _ := d.Get("$db")
	_, stringRef := ref.(string)
	_, stringDatabase := database.(string)
	dbRef := !isTopLevel && stringRef && d.Has("$id") && (database == nil || stringDatabase)

	duplicateChecker := make(map[string]struct{}, len(keys))
	var idPresent bool

	for i, key := range keys {
		// integration tests for those cases are in the `dance` repo

		if !utf8.ValidString(key) {
			return newValidationError(ErrValidation, fmt.Errorf("invalid key: %q (not a valid UTF-8 string)", key))
		}

		if strings.HasPrefix(key, "$") && !(dbRef && (key == "$ref" || key == "$id" || key == "$db")) {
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

		if isTopLevel && key == "_id" {
			switch value.(type) {
			case *Array:
				return newValidationError(ErrWrongIDType, fmt.Errorf("The '_id' value cannot be of type array"))
			case Regex:
				return newValidationError(ErrWrongIDType, fmt.Errorf("The '_id' value cannot be of type regex"))
			}
		}

		if err := validateDataValue(value); err != nil {
			return err
		}
	}

	if isTopLevel && !idPresent {
		return newValidationError(ErrIDNotFound, fmt.Errorf("invalid document: document must contain '_id' field"))
	}

	return nil
}

// validateDataValue checks embedded documents even when several array levels
// separate them from the document containing the array.
func validateDataValue(value any) error {
	switch value := value.(type) {
	case *Document:
		return value.validateData(false)
	case *Array:
		for i := 0; i < value.Len(); i++ {
			if err := validateDataValue(must.NotFail(value.Get(i))); err != nil {
				return err
			}
		}
	}
	return nil
}
