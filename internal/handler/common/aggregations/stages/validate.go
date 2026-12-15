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

// validateFieldPath checks assignment paths and nested specifications in $set and $addFields.
func validateFieldPath(stage string, fieldsDoc *types.Document) error {
	validator := addedFieldValidator{
		spec:        fieldsDoc,
		leaves:      make(map[string]struct{}),
		descendants: make(map[string]string),
	}
	if code, message := validator.validateObject(fieldsDoc, ""); message != "" {
		return handlererrors.NewCommandErrorMsgWithArgument(
			code, "Invalid "+stage+" :: caused by :: "+message, stage+" (stage)")
	}
	return nil
}

type addedFieldValidator struct {
	spec        *types.Document
	leaves      map[string]struct{}
	descendants map[string]string
}

func (v *addedFieldValidator) validateObject(doc *types.Document, prefix string) (handlererrors.ErrorCode, string) {
	iter := doc.Iterator()
	defer iter.Close()

	for range doc.Len() {
		key, value, err := iter.Next()
		if err != nil {
			return handlererrors.ErrBadValue, err.Error()
		}
		path := key
		if prefix != "" {
			switch {
			case strings.HasPrefix(key, "$"):
				if doc.Len() != 1 {
					return handlererrors.ErrAddFieldsExpressionWrongAmountOfArgs, fmt.Sprintf(
						"an expression specification must contain exactly one field, the name of the expression. Found %d fields in %s, while parsing object %s",
						doc.Len(), types.FormatAnyValue(doc), types.FormatAnyValue(v.spec))
				}
				return v.addLeaf(prefix)
			case strings.ContainsRune(key, '.'):
				return handlererrors.ErrAddFieldsDottedSubfield, fmt.Sprintf(
					"cannot use dotted field name '%s' in a sub object: %s", key, types.FormatAnyValue(v.spec))
			}
			path = prefix + "." + key
		}
		if code, message := addedFieldPathError(path); message != "" {
			return code, message
		}
		if nested, ok := value.(*types.Document); ok {
			if code, message := v.validateObject(nested, path); message != "" {
				return code, message
			}
		} else if code, message := v.addLeaf(path); message != "" {
			return code, message
		}
	}
	return 0, ""
}

func (v *addedFieldValidator) addLeaf(path string) (handlererrors.ErrorCode, string) {
	if _, ok := v.leaves[path]; ok {
		return v.conflict(path, path)
	}
	if descendant, ok := v.descendants[path]; ok {
		return v.conflict(path, descendant)
	}
	for offset, rest := 0, path; ; {
		dot := strings.IndexByte(rest, '.')
		if dot < 0 {
			break
		}
		offset += dot
		prefix := path[:offset]
		if _, ok := v.leaves[prefix]; ok {
			return v.conflict(path, prefix)
		}
		if previous, ok := v.descendants[prefix]; !ok || path < previous {
			v.descendants[prefix] = path
		}
		offset++
		rest = path[offset:]
	}
	v.leaves[path] = struct{}{}
	return 0, ""
}

func (v *addedFieldValidator) conflict(path, other string) (handlererrors.ErrorCode, string) {
	return handlererrors.ErrAddFieldsPathConflict, fmt.Sprintf(
		"specification contains two conflicting paths. Cannot specify both '%s' and '%s': %s",
		path, other, types.FormatAnyValue(v.spec))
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
