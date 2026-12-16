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
	"strconv"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// NumericIndexPosition parses canonical BSON array slot names.
func NumericIndexPosition(field string) (int, bool) {
	position, err := strconv.Atoi(field)
	return position, err == nil && position >= 0 && strconv.Itoa(position) == field
}

// SelectNumericIndexPosition selects a BSON array slot and rejects collisions
// with a literal field of the same name anywhere in the array.
func SelectNumericIndexPosition(array *types.Array, field string) (any, bool, error) {
	position, ok := NumericIndexPosition(field)
	if !ok || position >= array.Len() {
		return nil, false, nil
	}
	for i := 0; i < array.Len(); i++ {
		if doc, ok := must.NotFail(array.Get(i)).(*types.Document); ok && doc.Has(field) {
			return nil, false, ErrIndexBoundsAmbiguousPath
		}
	}
	return must.NotFail(array.Get(position)), true, nil
}

// ValidateNumericIndexPath rejects ambiguous slots encountered while deriving
// a single B-tree key path. It visits only child documents during ordinary
// array expansion.
func ValidateNumericIndexPath(value any, path []string) error {
	if len(path) == 0 {
		return nil
	}
	switch value := value.(type) {
	case *types.Document:
		next, err := value.Get(path[0])
		if err != nil {
			return nil
		}
		return ValidateNumericIndexPath(next, path[1:])
	case *types.Array:
		selected, ok, err := SelectNumericIndexPosition(value, path[0])
		if err != nil {
			return err
		}
		if ok {
			return ValidateNumericIndexPath(selected, path[1:])
		}
		for i := 0; i < value.Len(); i++ {
			if child, ok := must.NotFail(value.Get(i)).(*types.Document); ok {
				if err = ValidateNumericIndexPath(child, path); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
