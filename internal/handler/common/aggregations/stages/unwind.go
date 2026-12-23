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
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// unwind represents $unwind stage.
type unwind struct {
	field    *aggregations.Expression
	path     types.Path
	index    types.Path
	preserve bool
}

// newUnwind creates a new $unwind stage.
func newUnwind(stage *types.Document) (aggregations.Stage, error) {
	field, err := stage.Get("$unwind")
	if err != nil {
		return nil, err
	}

	u := new(unwind)
	var path string
	switch value := field.(type) {
	case *types.Document:
		path, err = u.parseOptions(value)
		if err != nil {
			return nil, err
		}
	case string:
		path = value
	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageUnwindWrongType,
			fmt.Sprintf("expected either a string or an object as specification for $unwind stage, got %s", types.FormatAnyValue(value)),
			"$unwind (Stage)",
		)
	}

	if path == "" {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrStageUnwindNoPath,
			"no path specified to $unwind stage",
			"$unwind (stage)",
		)
	}

	if strings.HasPrefix(path, "$$") {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrFieldPathInvalidName,
			"Expression field names may not start with '$'. Consider using $getField or $setField", "$unwind (stage)")
	}

	// For $unwind to deconstruct an array from dot notation, array must be at the suffix.
	// It returns empty result if array is found at other parts of dot notation,
	// so it does not return value by index of array nor values for given key in array's document.
	u.field, err = aggregations.NewExpression(path, &commonpath.FindValuesOpts{
		FindArrayIndex:     false,
		FindArrayDocuments: false,
	})
	if err != nil {
		var exprErr *aggregations.ExpressionError
		if !errors.As(err, &exprErr) {
			return nil, lazyerrors.Error(err)
		}

		switch exprErr.Code() {
		case aggregations.ErrNotExpression:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrStageUnwindNoPrefix,
				fmt.Sprintf("path option to $unwind stage should be prefixed with a '$': %v", types.FormatAnyValue(path)),
				"$unwind (stage)",
			)
		case aggregations.ErrEmptyFieldPath:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrEmptyFieldPath,
				"Expression cannot be constructed with empty string",
				"$unwind (stage)",
			)
		case aggregations.ErrEmptyVariable, aggregations.ErrInvalidExpression, aggregations.ErrUndefinedVariable:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFieldPathInvalidName,
				"Expression field names may not start with '$'. Consider using $getField or $setField",
				"$unwind (stage)",
			)
		default:
			return nil, lazyerrors.Error(err)
		}
	}
	u.path, err = types.NewPathFromString(strings.TrimPrefix(path, "$"))
	if err != nil {
		return nil, err
	}
	return u, nil
}

func (u *unwind) parseOptions(spec *types.Document) (string, error) {
	var path string
	iter := spec.Iterator()
	defer iter.Close()
	for range spec.Len() {
		key, value, err := iter.Next()
		if err != nil {
			return "", err
		}
		switch key {
		case "path":
			var ok bool
			path, ok = value.(string)
			if !ok {
				return "", handlererrors.NewCommandErrorMsg(28808, "$unwind path must be a string")
			}
		case "preserveNullAndEmptyArrays":
			var ok bool
			u.preserve, ok = value.(bool)
			if !ok {
				return "", handlererrors.NewCommandErrorMsg(28809, "$unwind preserveNullAndEmptyArrays must be a boolean")
			}
		case "includeArrayIndex":
			name, ok := value.(string)
			if !ok || name == "" {
				return "", handlererrors.NewCommandErrorMsg(28810, "$unwind includeArrayIndex must be a non-empty string")
			}
			if strings.HasPrefix(name, "$") {
				return "", handlererrors.NewCommandErrorMsg(28822, "$unwind includeArrayIndex must not start with '$'")
			}
			var err error
			u.index, err = types.NewPathFromString(name)
			if err != nil {
				return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrPathContainsEmptyElement, err.Error())
			}
		default:
			return "", handlererrors.NewCommandErrorMsg(28811, "Unrecognized option to $unwind stage: "+key)
		}
	}
	return path, nil
}

// Process implements Stage interface.
func (u *unwind) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	var current *types.Document
	var array *types.Array
	next := 0
	out := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		for {
			if err := ctx.Err(); err != nil {
				return struct{}{}, nil, err
			}
			if next < array.Len() {
				setDocumentPathReplacingParents(current, u.path, must.NotFail(array.Get(next)))
				doc := current.DeepCopy()
				if u.index.Len() != 0 {
					setDocumentPathReplacingParents(doc, u.index, int64(next))
				}
				next++
				return struct{}{}, doc, nil
			}

			current, array = nil, nil
			_, doc, err := iter.Next()
			if err != nil {
				return struct{}{}, nil, err
			}
			value, _ := u.field.Evaluate(doc)
			switch value := value.(type) {
			case *types.Array:
				if value.Len() != 0 {
					current, array, next = doc.DeepCopy(), value, 0
					// Keep the field position without copying the entire array for every output.
					setDocumentPathReplacingParents(current, u.path, types.Null)
					continue
				}
				if !u.preserve {
					continue
				}
				doc = doc.DeepCopy()
				doc.RemoveByPath(u.path)
			case nil, types.NullType, types.UndefinedType:
				if !u.preserve {
					continue
				}
			}
			if u.index.Len() != 0 {
				doc = doc.DeepCopy()
				setDocumentPathReplacingParents(doc, u.index, types.Null)
			}
			return struct{}{}, doc, nil
		}
	})
	closer.Add(out)
	return out, nil
}

// check interfaces
var (
	_ aggregations.Stage = (*unwind)(nil)
)
