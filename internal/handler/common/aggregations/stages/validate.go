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

package stages

import (
	"errors"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// validateExpression recursively validates expressions in document and array
// returns error when there is unsupported expression present.
// Currently, it raises ErrNotImplemented if there is any expression.
// Command Errors:
//   - ErrNotImplemented
func validateExpression(stage string, doc *types.Document) error {
	iter := doc.Iterator()
	defer iter.Close()

	for {
		_, v, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}

		if err != nil {
			return lazyerrors.Error(err)
		}

		switch value := v.(type) {
		case *types.Document:
			if err := validateExpression(stage, value); err != nil {
				return err
			}
		case *types.Array:
			if err := validateArrayExpression(stage, value); err != nil {
				return err
			}
		}
	}
}

// validateArrayExpression validates each document in array arr and
// returns error when there is unsupported expression present in any document.
// Currently, it raises error if there is any expression.
// Command Errors:
//   - ErrNotImplemented
func validateArrayExpression(stage string, arr *types.Array) error {
	iter := arr.Iterator()
	defer iter.Close()

	for {
		_, v, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}

		if err != nil {
			return lazyerrors.Error(err)
		}

		doc, ok := v.(*types.Document)
		if !ok {
			continue
		}

		if err := validateExpression(stage, doc); err != nil {
			return err
		}
	}
}

// validateFieldPath checks each component of the output paths in $set and $addFields.
func validateFieldPath(stage string, fieldsDoc *types.Document) error {
	for _, path := range fieldsDoc.Keys() {
		code, message := addedFieldPathError(path)
		if message != "" {
			return handlererrors.NewCommandErrorMsgWithArgument(
				code, "Invalid "+stage+" :: caused by :: "+message, stage+" (stage)")
		}
	}
	return nil
}

func addedFieldPathError(path string) (handlererrors.ErrorCode, string) {
	const hint = "Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: "
	const maxPathDepth = 200
	switch {
	case path == "":
		return handlererrors.ErrEmptyFieldPath, "FieldPath cannot be constructed with empty string"
	case strings.HasSuffix(path, "."):
		return handlererrors.ErrInvalidFieldPath, "FieldPath must not end with a '.'."
	case strings.Count(path, ".") >= maxPathDepth:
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
