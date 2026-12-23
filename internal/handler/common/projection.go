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

package common

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type projectionField struct {
	path  string
	value any
}

// flattenProjection expands nested projection syntax into dotted paths while
// preserving field order and duplicates for path conflict validation.
func flattenProjection(fields []projectionField, prefix string, projection *types.Document) ([]projectionField, error) {
	iter := projection.Iterator()
	defer iter.Close()
	for {
		key, value, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return fields, nil
		}
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
		if key == "" {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrEmptyFieldPath,
				"FieldPath cannot be constructed with empty string", "projection")
		}

		path := prefix + key
		nested, ok := value.(*types.Document)
		if !ok || operators.IsOperator(nested) {
			fields = append(fields, projectionField{path, value})
			continue
		}
		if strings.HasSuffix(path, ".$") {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrPositionalProjectionExpression,
				"positional projection cannot be used with an expression or sub object")
		}
		if nested.Len() == 0 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrEmptySubProject,
				"Invalid empty sub-projection: "+key)
		}
		fields, err = flattenProjection(fields, path+".", nested)
		if err != nil {
			return nil, err
		}
	}
}

// ValidateProjection check projection document.
// Document fields could be either included or excluded but not both.
// Exception is for the _id field that could be included or excluded.
// ValidateProjection returns errProjectionEmpty for empty projection and
// CommandError for invalid projection fields.
//
// Command error codes:
//   - `ErrProjectionExIn` when there is exclusion in inclusion projection;
//   - `ErrProjectionInEx` when there is inclusion in exclusion projection;
//   - `ErrEmptyFieldPath` when projection path is empty;
//   - `ErrInvalidFieldPath` when positional projection path contains empty key;
//   - `ErrPathContainsEmptyElement` when projection path contains empty key;
//   - `ErrFieldPathInvalidName` when `$` is at the prefix of a key in the path;
//   - `ErrWrongPositionalOperatorLocation` when there are multiple `$`;
//   - `ErrExclusionPositionalProjection` when positional projection is used for exclusion;
//   - `ErrBadPositionalProjection` when array or filter at positional projection path is empty;
//   - `ErrBadPositionalProjection` when there is no filter field key for positional projection path;
//   - `ErrElementMismatchPositionalProjection` when unexpected array was found on positional projection path;
//   - `ErrNotImplemented` when there is unimplemented projection operators and expressions.
func ValidateProjection(projection *types.Document) (*types.Document, bool, error) {
	return ValidateProjectionContext(context.Background(), projection)
}

// ValidateProjectionContext folds constants using the command's comparison rules.
func ValidateProjectionContext(ctx context.Context, projection *types.Document) (*types.Document, bool, error) {
	return prepareProjection(ctx, projection, nil)
}

// BindFindProjection validates a projection with the find command's variables
// in scope and binds them for use by the query and its cursor.
func BindFindProjection(ctx context.Context, projection, variables *types.Document) (*types.Document, error) {
	bound, _, err := prepareProjection(ctx, projection, variables)
	return bound, err
}

func prepareProjection(ctx context.Context, projection, variables *types.Document) (*types.Document, bool, error) {
	validated, inclusion, err := validateProjection(ctx, projection, variables)
	if err != nil {
		return nil, false, err
	}
	for _, key := range validated.Keys() {
		value := must.NotFail(validated.Get(key))
		switch v := value.(type) {
		case bool:
			continue
		case *types.Document:
			operator, _, err := projectionOperator(v)
			if err != nil {
				return nil, false, err
			}
			if operator != projectionComputed {
				continue
			}
		}
		folded, err := operators.FoldProjectionConstants(ctx, value)
		if err != nil {
			return nil, false, projectionExpressionError(err)
		}
		validated.Set(key, folded)
	}
	return validated, inclusion, nil
}

func validateProjection(ctx context.Context, projection, variables *types.Document) (*types.Document, bool, error) {
	scope := variables.Keys()
	validated := types.MakeDocument(0)

	if projection.Len() == 0 {
		// empty projection is exclusion project.
		return types.MakeDocument(0), false, nil
	}

	var inclusion *bool
	var hasPositional, hasElemMatch bool
	var paths []types.Path
	recordPath := func(path types.Path) error {
		err := types.IsConflictPath(paths, path)
		var pathErr *types.PathError
		if errors.As(err, &pathErr) {
			switch pathErr.Code() {
			case types.ErrPathConflictOverwrite:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnsetPathOverwrite, "Path collision at "+path.String())
			case types.ErrPathConflictCollision:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnsetPathCollision,
					"Path collision at "+path.String()+" remaining portion "+path.TrimPrefix().String())
			}
		}
		if err != nil {
			return err
		}
		paths = append(paths, path)
		return nil
	}

	fields, err := flattenProjection(nil, "", projection)
	if err != nil {
		return nil, false, err
	}
	for _, field := range fields {
		key, value := field.path, field.value

		positionalProjection := strings.HasSuffix(key, ".$")

		// TODO https://github.com/FerretDB/FerretDB/issues/3127
		path, err := types.NewPathFromString(key)
		if err != nil {
			if positionalProjection {
				return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrInvalidFieldPath,
					"FieldPath must not end with a '.'.",
					"projection",
				)
			}

			return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrPathContainsEmptyElement,
				"FieldPath field names may not be empty strings.",
				"projection",
			)
		}

		if parts := path.Slice(); len(parts) > 2 && slices.Contains(parts[1:len(parts)-1], "$") {
			// there cannot be a positional operator along the path, can only be at the end.
			return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrWrongPositionalOperatorLocation,
				"Positional projection may only be used at the end, "+
					"for example: a.b.$. If the query previously used a form "+
					"like a.b.$.d, remove the parts following the '$' and "+
					"the results will be equivalent.",
				"projection",
			)
		}

		if key == "$" || strings.HasPrefix(key, "$") {
			// positional operator cannot be at the prefix.
			return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFieldPathInvalidName,
				"FieldPath field names may not start with '$'. Consider using $getField or $setField.",
				"projection",
			)
		}

		for _, k := range path.Slice() {
			if strings.HasPrefix(k, "$") && k != "$" {
				// arbitrary `$` cannot exist in the path,
				// `v.$foo` is invalid, `v.$` and `v.foo$` are fine.
				return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrFieldPathInvalidName,
					"FieldPath field names may not start with '$'. Consider using $getField or $setField.",
					"projection",
				)
			}
		}

		normalized := path
		if positionalProjection {
			normalized = path.TrimSuffix()
		}
		if _, expression := value.(*types.Document); !expression {
			// Positional inclusions and ordinary inclusions share the same target path.
			if positionalProjection && hasPositional {
				return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrMultiplePositionalProjections,
					"Cannot specify more than one positional projection per query.")
			}
			if positionalProjection && hasElemMatch {
				return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrPositionalAfterElemMatch,
					"Cannot specify positional operator and $elemMatch.")
			}
			if err := recordPath(normalized); err != nil {
				return nil, false, err
			}
		}

		var inclusionField, computed bool

		switch value := value.(type) {
		case *types.Document:
			if positionalProjection {
				return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrPositionalProjectionExpression,
					"positional projection cannot be used with an expression or sub object")
			}
			operator, arg, err := projectionOperator(value)
			if err != nil {
				return nil, false, err
			}

			computed = operator == projectionComputed

			if err = validateProjectionOperator(operator, arg, scope); err != nil {
				return nil, false, err
			}

			if operator == projectionElemMatch {
				if hasPositional {
					return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrElemMatchAfterPositional,
						"Cannot specify positional operator and $elemMatch.")
				}
				if path.Len() != 1 {
					return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrNestedElemMatchProjection,
						"Cannot use $elemMatch projection on a nested field.")
				}
				hasElemMatch = true
			}

			if err := recordPath(path); err != nil {
				return nil, false, err
			}
			validated.Set(key, value)

			if operator == projectionSlice || operator == projectionMeta {
				// Neither says anything about inclusion or exclusion. `$slice`
				// limits one array and `$meta` adds a field of its own, and both
				// leave every other field to whatever the rest of the projection
				// decides - `{v: {$slice: 1}}` on its own returns the WHOLE
				// document with `v` sliced, and `{score: {$meta: "textScore"}}`
				// returns the whole document with a score beside it. So neither
				// may set `inclusion`, nor be compared against it.
				continue
			}

			// Both an element match and a computed field add a value to the result.
			inclusionField = true

		case *types.Array, string, types.Binary, types.ObjectID,
			time.Time, types.NullType, types.Regex, types.Timestamp: // all these types are treated as new fields value
			if err := validateComputedProjection(value, false, scope); err != nil {
				return nil, false, err
			}
			inclusionField, computed = true, true

			validated.Set(key, value)
		case float64, int32, int64:
			// projection treats 0 as false and any other value as true
			comparison := types.Compare(value, int32(0))

			if comparison != types.Equal {
				inclusionField = true
			}

			// set the value with boolean inclusionField to omit type assertion when we will apply projection
			validated.Set(key, inclusionField)
		case bool:
			inclusionField = value

			// set the value with boolean inclusionField to omit type assertion when we will apply projection
			validated.Set(key, inclusionField)
		default:
			return nil, false, lazyerrors.Errorf("unsupported operation %s %value (%T)", key, value, value)
		}

		if computed && variables.Len() != 0 {
			bound, err := operators.BindLookupExpressionContext(ctx, value, variables)
			if err != nil {
				return nil, false, err
			}
			validated.Set(key, bound)
		}

		if len(fields) == 1 && key == "_id" {
			return validated, inclusionField, nil
		}

		if !inclusionField && positionalProjection {
			return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrExclusionPositionalProjection,
				"positional projection cannot be used with exclusion",
				"projection",
			)
		}

		hasPositional = hasPositional || positionalProjection

		// if inclusion is nil we are processing the first field
		if inclusion == nil {
			if key == "_id" && !computed {
				continue
			}

			inclusion = &inclusionField

			continue
		}

		if *inclusion != inclusionField {
			if key == "_id" && !computed {
				continue
			}
			if *inclusion {
				return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrProjectionExIn,
					fmt.Sprintf("Cannot do exclusion on field %s in inclusion projection", key),
					"projection",
				)
			}

			if computed {
				return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(31252),
					"Cannot use expression other than $meta in exclusion projection")
			}

			return nil, false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrProjectionInEx,
				fmt.Sprintf("Cannot do inclusion on field %s in exclusion projection", key),
				"projection",
			)
		}
	}

	if inclusion == nil {
		// An explicit _id inclusion determines the result when all other
		// fields add metadata or slice arrays without choosing a mode.
		id, _ := validated.Get("_id")
		if id == true {
			return validated, true, nil
		}
		return validated, false, nil
	}

	return validated, *inclusion, nil
}

// ProjectionNeedsWholeDocument reports whether a validated projection can read
// fields outside the paths it returns.
func ProjectionNeedsWholeDocument(projection *types.Document) bool {
	for _, key := range projection.Keys() {
		switch value := must.NotFail(projection.Get(key)).(type) {
		case *types.Document:
			operator, _, _ := projectionOperator(value)
			if operator == projectionComputed {
				return true
			}
		case string, *types.Array:
			return true
		}
	}
	return false
}

func applyComputedProjection(ctx context.Context, path []string, expression any, source, projected *types.Document) error {
	evaluate := func() (any, error) {
		return evaluateAddedFieldContext(ctx, expression, source)
	}
	_, err := setComputedProjection(path, evaluate, source, projected)
	if err != nil {
		return projectionExpressionError(err)
	}
	return nil
}

// setComputedProjection uses source arrays to shape the output. Evaluate
// against the whole document once for each destination, skipping empty arrays.
func setComputedProjection(path []string, evaluate func() (any, error), source, projected any) (any, error) {
	if source, ok := source.(*types.Array); ok {
		existing, _ := projected.(*types.Array)
		result := types.MakeArray(source.Len())
		index := 0
		for i := 0; i < source.Len(); i++ {
			elem := must.NotFail(source.Get(i))
			var prior any
			if existing != nil {
				// A previous computed path preserves all positions. Ordinary
				// inclusion preserves only the document and array elements.
				switch elem.(type) {
				case *types.Document, *types.Array:
					prior, _ = existing.Get(index)
					index++
				default:
					if existing.Len() == source.Len() {
						prior, _ = existing.Get(index)
						index++
					}
				}
			}
			child, err := setComputedProjection(path, evaluate, elem, prior)
			if err != nil {
				return nil, err
			}
			result.Append(child)
		}
		return result, nil
	}

	result, ok := projected.(*types.Document)
	if !ok {
		result = types.MakeDocument(1)
	}
	if len(path) == 1 {
		value, err := evaluate()
		if err != nil {
			return nil, err
		}
		setAddedField(result, path, types.CopyValue(value))
		return result, nil
	}

	key := path[0]
	var input any
	inputDoc, _ := source.(*types.Document)
	if inputDoc != nil {
		input, _ = inputDoc.Get(key)
	}
	prior, _ := result.Get(key)
	child, err := setComputedProjection(path[1:], evaluate, input, prior)
	if err != nil {
		return nil, err
	}
	if prior == nil && inputDoc != nil && inputDoc.Has(key) {
		setBySourceOrder(key, child, inputDoc, result)
	} else {
		result.Set(key, child)
	}
	return result, nil
}

// ProjectDocument applies projection to the copy of the document.
// It returns proper CommandError that can be returned by $project aggregation stage.
//
// Command error codes:
// - ErrEmptySubProject when operator value is empty.
// - ErrFieldPathInvalidName when FieldPath is invalid.
// - ErrNotImplemented when the operator is not implemented yet.
// - ErrOperatorWrongLenOfArgs when the operator has an invalid number of arguments.
// - ErrInvalidPipelineOperator when an the operator does not exist.
func ProjectDocument(doc, projection, filter *types.Document, inclusion bool) (*types.Document, error) {
	return ProjectDocumentContext(context.Background(), doc, projection, filter, inclusion)
}

// ProjectDocumentContext applies projection using the operation's metadata.
func ProjectDocumentContext(ctx context.Context, doc, projection, filter *types.Document, inclusion bool) (*types.Document, error) {
	projected, err := types.NewDocument("_id", must.NotFail(doc.Get("_id")))
	if err != nil {
		return nil, err
	}

	projected.SetRecordID(doc.RecordID())

	if projection.Has("_id") {
		idValue := must.NotFail(projection.Get("_id"))

		var set bool

		switch idValue := idValue.(type) {
		case *types.Document:
			operator, arg, err := projectionOperator(idValue)
			if err != nil {
				return nil, err
			}

			idPath, err := types.NewPathFromString("_id")
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			if operator == projectionComputed {
				err = applyComputedProjection(ctx, []string{"_id"}, arg, doc, projected)
			} else {
				err = applyProjectionOperator(ctx, operator, arg, idPath, doc, projected, filter, true)
			}
			if err != nil {
				return nil, err
			}

			set = projected.Has("_id")

		case *types.Array, string, types.Binary, types.ObjectID,
			time.Time, types.NullType, types.Regex, types.Timestamp: // all this types are treated as new fields value
			if err := applyComputedProjection(ctx, []string{"_id"}, idValue, doc, projected); err != nil {
				return nil, err
			}
			set = projected.Has("_id")
		case bool:
			set = idValue

		default:
			return nil, lazyerrors.Errorf("unsupported operation %s %v (%T)", "_id", idValue, idValue)
		}

		if !set {
			projected.Remove("_id")
		}
	}

	nestedID := slices.ContainsFunc(projection.Keys(), func(key string) bool {
		return strings.HasPrefix(key, "_id.")
	})
	fields, err := projectDocumentFields(ctx, doc, projection, filter, inclusion, nestedID)
	if err != nil {
		return nil, err
	}

	if nestedID && !fields.Has("_id") {
		projected.Remove("_id")
	}
	for _, key := range fields.Keys() {
		projected.Set(key, must.NotFail(fields.Get(key)))
	}

	return projected, nil
}

// projectDocumentFields applies projection paths other than the exact _id field.
func projectDocumentFields(ctx context.Context, doc *types.Document, projection, filter *types.Document, inclusion, nestedID bool) (*types.Document, error) {
	source := doc.DeepCopy()
	if !nestedID {
		source.Remove("_id")
	}

	projected := types.MakeDocument(0)

	if !inclusion {
		projected = source.DeepCopy()
	}

	type elemMatchField struct {
		path      types.Path
		condition *types.Document
	}
	var elemMatches []elemMatchField
	type computedField struct {
		path       types.Path
		expression any
	}
	var computed []computedField
	// Reuse prepared expressions across rows. Copy values written to the result.
	iter := projection.Iterator()
	defer iter.Close()

	for {
		key, value, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		if key == "_id" {
			continue
		}

		path, err := types.NewPathFromString(key)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		switch value := value.(type) { // found in the projection
		case *types.Document: // field: { $slice: 2 } or { $elemMatch: { field2: value }}
			operator, arg, err := projectionOperator(value)
			if err != nil {
				return nil, err
			}

			if operator == projectionComputed {
				computed = append(computed, computedField{path, arg})
				continue
			}
			if operator == projectionElemMatch {
				elemMatches = append(elemMatches, elemMatchField{path: path, condition: arg.(*types.Document)})
				continue
			}
			operatorSource := source
			if operator == projectionMeta {
				operatorSource = doc
			}
			if err = applyProjectionOperator(ctx, operator, arg, path, operatorSource, projected, filter, inclusion); err != nil {
				return nil, err
			}

		case *types.Array, string, types.Binary, types.ObjectID,
			time.Time, types.NullType, types.Regex, types.Timestamp: // all these types are treated as new fields value
			computed = append(computed, computedField{path, value})

		case bool: // field: bool
			if inclusion {
				// inclusion projection copies the field on the path from source to projected.
				position := -1
				if path.Suffix() == "$" {
					position, err = matchingPositionalIndexContext(ctx, doc, filter)
					if err != nil {
						return nil, err
					}
				}
				if _, err = includeProjection(path, 0, source, projected, position); err != nil {
					return nil, err
				}

				continue
			}

			// exclusion projection removes the field on the path in projected.
			excludeProjection(path, projected)
		default:
			return nil, lazyerrors.Errorf("unsupported operation %s %v (%T)", key, value, value)
		}
	}

	for _, field := range computed {
		if err := applyComputedProjection(ctx, field.path.Slice(), field.expression, doc, projected); err != nil {
			return nil, err
		}
	}

	// MongoDB appends fields projected with $elemMatch after the ordinary inclusions.
	for _, match := range elemMatches {
		if err := applyProjectionOperator(ctx, projectionElemMatch, match.condition, match.path, source, projected, filter, inclusion); err != nil {
			return nil, err
		}
	}
	return projected, nil
}

// includeProjection copies the field on the path from source to projected.
// When an array is on the path, it returns the array containing any document
// with the same key. Dot notation with array index path does not include
// the field unlike document.SetByPath(path).
// Inclusion projection with non-existent path creates an empty document
// or an empty array based on what source has.
// Positional projection returns the first element of an array which matches the filter condition.
// If the projected contains field that is not expected in source, it panics.
//
// Command error codes:
//   - ErrBadPositionalProjection when the query did not supply a matching index.
//   - ErrElementMismatchPositionalProjection when the selected index is outside the projected array.
//
// Example: "v.foo" path inclusion projection:
//
//	{v: {foo: 1, bar: 1}}               -> {v: {foo: 1}}
//	{v: {bar: 1}}                       -> {v: {}}
//	{v: [{bar: 1}]}                     -> {v: [{}]}
//	{v: [{foo: 1}, {foo: 2}, {bar: 1}]} -> {v: [{foo: 1}, {foo: 2}, {}]}
//
// Example: "v.0.foo" path inclusion projection:
//
//	{v: [{foo: 1}, {foo: 2}, {bar: 1}]} -> {v: [{}, {}, {}]}
//
// Example: "v.$" positional projection with filter {v: float64(2)}:
//
//	{v: [int64(1), int64(2), int32(2)]} -> {v: [int64(2)]}
func includeProjection(path types.Path, curIndex int, source any, projected *types.Document, position int) (*types.Array, error) {
	key := path.Slice()[curIndex]

	switch source := source.(type) {
	case *types.Document:
		embeddedSource, err := source.Get(key)
		if err != nil {
			// key does not exist, nothing to set.
			return nil, nil
		}

		if path.Len()-1 <= curIndex {
			// next index is suffix, set field in projected.
			setBySourceOrder(key, embeddedSource, source, projected)
			return nil, nil
		}

		doc := new(types.Document)

		if projected.Has(key) {
			// set doc if projected has field from other projection field.
			v := must.NotFail(projected.Get(key))
			if d, ok := v.(*types.Document); ok {
				doc = d
			}

			if arr, ok := v.(*types.Array); ok {
				// if array is at next index, pass it to allow array to use existing
				// projection fields.
				doc = must.NotFail(types.NewDocument(path.Slice()[curIndex+1], arr))
			}
		}

		if path.TrimPrefix().Prefix() == "$" {
			// positional projection sets the value for non array field.
			projected.Set(key, embeddedSource)
		}

		// when next index has an array use returned value arr,
		// if it has a document, field in the doc is set by includeProjection.
		arr, err := includeProjection(path, curIndex+1, embeddedSource, doc, position)
		if err != nil {
			return nil, err
		}

		switch embeddedSource.(type) {
		case *types.Document:
			setBySourceOrder(key, doc, source, projected)
		case *types.Array:
			projected.Set(key, arr)
		}

		return nil, nil
	case *types.Array:
		if key == "$" {
			v, err := getPositionalProjection(source, position)
			if err != nil {
				return nil, err
			}

			return v, nil
		}

		iter := source.Iterator()
		defer iter.Close()

		arr := new(types.Array)
		var inclusionExists bool

		if v, err := projected.Get(key); err == nil {
			projectedArr, ok := v.(*types.Array)
			if ok {
				arr = projectedArr
				inclusionExists = true
			}
		}

		i := 0

		for {
			_, arrElem, err := iter.Next()
			if err != nil {
				if errors.Is(err, iterator.ErrIteratorDone) {
					break
				}

				return nil, lazyerrors.Error(err)
			}

			switch elem := arrElem.(type) {
			case *types.Document:
				child := types.MakeDocument(1)
				if inclusionExists {
					child = must.NotFail(arr.Get(i)).(*types.Document)
				}
				if _, err = includeProjection(path, curIndex, elem, child, position); err != nil {
					return nil, err
				}
				if !inclusionExists {
					arr.Append(child)
				}
			case *types.Array:
				if path.Suffix() == "$" {
					continue
				}
				child := types.MakeDocument(1)
				if inclusionExists {
					child.Set(key, must.NotFail(arr.Get(i)))
				}
				nested, err := includeProjection(path, curIndex, elem, child, position)
				if err != nil {
					return nil, err
				}
				if !inclusionExists {
					arr.Append(nested)
				}
			default:
				continue
			}
			i++
		}

		if path.Suffix() == "$" && arr.Len() == 0 {
			// positional projection only handles one array at the suffix,
			// path prefixes cannot contain array.
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrElementMismatchPositionalProjection,
				"Executor error during find command :: caused by :: positional operator '.$' element mismatch",
				"projection",
			)
		}

		return arr, nil
	default:
		// field is not a document or an array, nothing to set.
		return nil, nil
	}
}

// excludeProjection removes the field on the path in projected.
// When an array is on the path, it checks if the array contains any document
// with the key to remove that document. This is not the case in document.Remove(key).
// Dot notation with array index path do not exclude unlike document.RemoveByPath(key).
//
// Examples: "v.foo" path exclusion projection:
//
//	{v: {foo: 1}}                       -> {v: {}}
//	{v: {foo: 1, bar: 1}}               -> {v: {bar: 1}}
//	{v: [{foo: 1}, {foo: 2}]}           -> {v: [{}, {}]}
//	{v: [{foo: 1}, {foo: 2}, {bar: 1}]} -> {v: [{}, {}, {bar: 1}]}
//
// Example: "v.0.foo" path exclusion projection:
//
//	{v: [{foo: 1}, {foo: 2}]}           -> {v: [{foo: 1}, {foo: 2}]}
func excludeProjection(path types.Path, projected any) {
	key := path.Prefix()

	switch projected := projected.(type) {
	case *types.Document:
		embeddedSource, err := projected.Get(key)
		if err != nil {
			// key does not exist, nothing to exclude.
			return
		}

		if path.Len() <= 1 {
			// path reached suffix, remove the field from the document.
			projected.Remove(key)
			return
		}

		// recursively remove field from the embeddedSource.
		excludeProjection(path.TrimPrefix(), embeddedSource)

		return
	case *types.Array:
		// modifies the field of projected, hence not using iterator.
		for i := 0; i < projected.Len(); i++ {
			arrElem := must.NotFail(projected.Get(i))

			if _, ok := arrElem.(*types.Document); !ok {
				// not a document, cannot possibly be part of path, do nothing.
				continue
			}

			excludeProjection(path, arrElem)
		}

		return
	default:
		// not a path, nothing to exclude.
		return
	}
}

// setBySourceOrder sets the key value field to projected in same field order as the source.
// Example:
//
//	key: foo
//	val: 1
//	source: {foo: 1, bar: 2}
//	projected: {bar: 2}
//
// setBySourceOrder sets projected to {foo: 1, bar: 2} rather than adding it to the last field.
func setBySourceOrder(key string, val any, source, projected *types.Document) {
	projectedKeys := projected.Keys()

	// newFieldIndex is where new field is to be inserted in projected document.
	newFieldIndex := 0

	for _, sourceKey := range source.Keys() {
		if sourceKey == key {
			break
		}

		if newFieldIndex >= len(projectedKeys) {
			break
		}

		if sourceKey == projectedKeys[newFieldIndex] {
			newFieldIndex++
		}
	}

	tmp := projected.DeepCopy()

	// remove fields of projected from newFieldIndex to the end
	for i := newFieldIndex; i < len(projectedKeys); i++ {
		projected.Remove(projectedKeys[i])
	}

	projected.Set(key, val)

	// copy newFieldIndex-th to the end from tmp to projected
	i := newFieldIndex
	for _, key := range tmp.Keys()[newFieldIndex:] {
		projected.Set(key, must.NotFail(tmp.Get(tmp.Keys()[i])))
		i++
	}
}
