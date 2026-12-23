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

package aggregations

import (
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

// ValidateReferencePath checks a field reference after removing its root.
// Both an implicit CURRENT and an explicit variable consume one component.
func ValidateReferencePath(path string) error {
	if path == "" {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidFieldPath, "FieldPath must not end with a '.'.")
	}
	if code, message := fieldPathError(path, 1); code != 0 {
		return handlererrors.NewCommandErrorMsg(code, message)
	}
	return nil
}

// FieldPathError describes an invalid aggregation output field path.
func FieldPathError(path string) (handlererrors.ErrorCode, string) {
	return fieldPathError(path, 0)
}

func fieldPathError(path string, rootDepth int) (handlererrors.ErrorCode, string) {
	const hint = "Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: "
	const maxPathDepth = 200
	switch {
	case path == "":
		return handlererrors.ErrEmptyFieldPath, "FieldPath cannot be constructed with empty string"
	case strings.HasSuffix(path, "."):
		return handlererrors.ErrInvalidFieldPath, "FieldPath must not end with a '.'."
	case rootDepth+strings.Count(path, ".") >= maxPathDepth:
		return handlererrors.ErrOverflow, "FieldPath is too long"
	}

	for field := range strings.SplitSeq(path, ".") {
		switch field {
		case "":
			return handlererrors.ErrPathContainsEmptyElement, hint + "FieldPath field names may not be empty strings."
		case "$id", "$ref", "$db", "$sortKey", "$recordId", "$searchSortValues", "$searchScore":
			continue
		}
		if strings.HasPrefix(field, "$") {
			return handlererrors.ErrFieldPathInvalidName, hint +
				fmt.Sprintf("FieldPath field names may not start with '$', given '%s'.", field)
		}
		if strings.ContainsRune(field, 0) {
			return handlererrors.ErrFieldPathEmbeddedNull, hint + fmt.Sprintf("FieldPath field names may not contain '\\0', given '%s'.", field)
		}
	}
	return 0, ""
}
