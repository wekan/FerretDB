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
	"math"
	"slices"
	"strings"

	"github.com/cockroachdb/apd/v3"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Find projection operators and the internal expression marker.
const (
	projectionComputed  = "computed"
	projectionSlice     = "$slice"
	projectionElemMatch = "$elemMatch"
	projectionMeta      = "$meta"
)

// The `$meta` keywords this handler can answer.
const (
	metaTextScore = "textScore"
	metaRecordID  = "recordId"
	metaSortKey   = "sortKey"
	metaIndexKey  = "indexKey"
)

// The `$meta` keywords MongoDB has that this handler cannot answer, and why.
// They are told apart from a typo on purpose: "not implemented" is a gap that
// could be filled, and an unknown keyword is a query to correct.
var metaNotImplemented = map[string]string{
	"searchScore":       "it belongs to Atlas Search",
	"searchHighlights":  "it belongs to Atlas Search",
	"vectorSearchScore": "it is available in aggregation after $vectorSearch",
}

// projectionOperator reports which of the supported operators the projection
// value is, together with its argument.
func projectionOperator(value *types.Document) (string, any, error) {
	notSupported := handlererrors.NewCommandErrorMsg(
		handlererrors.ErrNotImplemented,
		fmt.Sprintf("projection expression %s is not supported", types.FormatAnyValue(value)),
	)

	if value.Len() != 1 {
		return "", nil, notSupported
	}

	key := value.Keys()[0]

	switch key {
	case projectionSlice:
		arg := must.NotFail(value.Get(key))
		if bounds, ok := parseSliceProjection(arg); ok {
			return key, bounds, nil
		}
		// A failed find-style parse can still be a valid aggregation expression.
		if a, ok := arg.(*types.Array); ok && (a.Len() == 2 || a.Len() == 3) {
			return projectionComputed, value, nil
		}
		return "", nil, handlererrors.NewCommandErrorMsg(28667, "Invalid $slice syntax. Expected a number, [skip, limit], or a two- or three-argument expression.")
	case projectionElemMatch, projectionMeta:
		return key, must.NotFail(value.Get(key)), nil
	default:
		if operators.IsOperator(value) {
			return projectionComputed, value, nil
		}
		return "", nil, notSupported
	}
}

// projectionExpressionError converts expression errors to find command errors.
func projectionExpressionError(err error) error {
	var opErr operators.OperatorError
	if !errors.As(err, &opErr) {
		return err
	}
	code := handlererrors.ErrBadValue
	switch opErr.Code() {
	case operators.ErrNotImplemented:
		code = handlererrors.ErrNotImplemented
	case operators.ErrArgsInvalidLen:
		code = handlererrors.ErrOperatorWrongLenOfArgs
	case operators.ErrInvalidExpression, operators.ErrInvalidNestedExpression:
		code = handlererrors.ErrInvalidPipelineOperator
	}
	return handlererrors.NewCommandErrorMsg(code, opErr.Error())
}

// validateComputedProjection parses expression operands without evaluating
// them against a document. Every branch is parsed, including branches that
// may never run and expressions in queries that match no documents.
func validateComputedProjection(value any, fieldOperator bool, scope []string) error {
	switch value := value.(type) {
	case *types.Document:
		if operators.IsOperator(value) {
			if value.Len() != 1 {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrExpressionWrongLenOfFields,
					"An object representing an expression must have exactly one field: "+types.FormatAnyValue(value))
			}
			_, err := operators.NewOperator(value)
			if err != nil {
				var opErr operators.OperatorError
				if fieldOperator && errors.As(err, &opErr) && opErr.Code() == operators.ErrInvalidExpression {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrAggregateInvalidExpression, "Unknown expression "+value.Command())
				}
				return projectionExpressionError(err)
			}
			switch value.Command() {
			case "$literal", "$const":
				return nil
			case "$let", "$map", "$filter", "$reduce":
				if spec, ok := must.NotFail(value.Get(value.Command())).(*types.Document); ok {
					return validateScopedProjection(value.Command(), spec, scope)
				}
			}
		}
		iter := value.Iterator()
		defer iter.Close()
		for {
			_, operand, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return err
			}
			if err = validateComputedProjection(operand, false, scope); err != nil {
				return err
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if err := validateComputedProjection(must.NotFail(value.Get(i)), false, scope); err != nil {
				return err
			}
		}
	case string:
		return validateProjectionReference(value, scope)
	}
	return nil
}

func projectionVariableName(name string, declaration bool) error {
	if message := operators.VariableNameErrorMessage(name, declaration); message != "" {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, message)
	}
	return nil
}

func validateProjectionReference(value string, scope []string) error {
	path, reference := strings.CutPrefix(value, "$")
	if !reference {
		return nil
	}
	if path == "" {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrGroupInvalidFieldPath, "'$' by itself is not a valid FieldPath")
	}
	if variable, ok := strings.CutPrefix(path, "$"); ok {
		name, rest, nested := strings.Cut(variable, ".")
		if err := projectionVariableName(name, false); err != nil {
			return err
		}
		switch name {
		case "ROOT", "CURRENT", "REMOVE", "NOW", "CLUSTER_TIME", "SEARCH_META", "USER_ROLES", "DESCEND", "PRUNE", "KEEP":
			// System variables need no local declaration.
		default:
			if !slices.Contains(scope, name) {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrGroupUndefinedVariable, "Use of undefined variable: "+name)
			}
		}
		if !nested {
			return nil
		}
		path = rest
	}
	if path == "" || strings.HasSuffix(path, ".") {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidFieldPath, "FieldPath must not end with a '.'.")
	}
	const hint = "Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: "
	for _, part := range strings.Split(path, ".") {
		switch part {
		case "":
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrPathContainsEmptyElement, hint+"FieldPath field names may not be empty strings.")
		case "$ref", "$id", "$db", "$sortKey", "$recordId", "$searchSortValues", "$searchScore":
			continue
		}
		if strings.HasPrefix(part, "$") {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrFieldPathInvalidName,
				hint+fmt.Sprintf("FieldPath field names may not start with '$', given '%s'.", part))
		}
		if strings.ContainsRune(part, 0) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(16411), hint+`FieldPath field names may not contain '\0'.`)
		}
	}
	return nil
}

// validateScopedProjection applies local names only to the operator body.
// Binding initializers and array inputs resolve names in the enclosing scope.
func validateScopedProjection(operator string, spec *types.Document, scope []string) error {
	body := "in"
	var names []string
	switch operator {
	case "$let":
		bindings, _ := must.NotFail(spec.Get("vars")).(*types.Document)
		iter := bindings.Iterator()
		defer iter.Close()
		for {
			name, expr, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return err
			}
			if err := projectionVariableName(name, name != "CURRENT"); err != nil {
				return err
			}
			if err := validateComputedProjection(expr, false, scope); err != nil {
				return err
			}
			names = append(names, name)
		}
	case "$reduce":
		names = []string{"this", "value"}
	case "$map", "$filter":
		if operator == "$filter" {
			body = "cond"
		}
		name := "this"
		if alias, err := spec.Get("as"); err == nil {
			name = alias.(string)
			if err := projectionVariableName(name, name != "CURRENT"); err != nil {
				return err
			}
		}
		names = []string{name}
	}

	for _, key := range spec.Keys() {
		if key == "as" || key == "vars" || key == body {
			continue
		}
		if err := validateComputedProjection(must.NotFail(spec.Get(key)), false, scope); err != nil {
			return err
		}
	}
	return validateComputedProjection(must.NotFail(spec.Get(body)), false, append(slices.Clone(scope), names...))
}

// validateProjectionOperator checks the operator's argument, so a bad one is
// refused when the projection is parsed rather than per document.
func validateProjectionOperator(operator string, arg any, scope []string) error {
	switch operator {
	case projectionComputed:
		return validateComputedProjection(arg, true, scope)
	case projectionSlice:
		return nil

	case projectionElemMatch:
		condition, ok := arg.(*types.Document)
		if !ok {
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrElemMatchProjectionArgument,
				fmt.Sprintf(
					"elemMatch: Invalid argument, object required, but got %s",
					handlerparams.AliasFromType(arg),
				),
				"projection",
			)
		}

		return checkElemMatchScope(condition)

	case projectionMeta:
		keyword, ok := arg.(string)
		if !ok {
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"$meta expects a string argument",
				"projection",
			)
		}

		switch keyword {
		case metaTextScore, metaRecordID, metaSortKey, metaIndexKey:
			return nil
		}

		if why, known := metaNotImplemented[keyword]; known {
			return handlererrors.NewCommandErrorMsg(
				handlererrors.ErrNotImplemented,
				fmt.Sprintf("$meta %s is not supported: %s", keyword, why),
			)
		}

		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf("unsupported $meta keyword: %s", keyword),
			"projection",
		)

	default:
		panic(fmt.Sprintf("unhandled projection operator %q", operator))
	}
}

type sliceBounds struct{ skip, limit int64 }

// Find clamps numeric arguments to signed 32-bit bounds before indexing.
// Doubles truncate, while Decimal128 rounds ties to even at decimal precision.
func sliceProjectionNumber(value any) (int64, bool) {
	switch v := value.(type) {
	case int32:
		return int64(v), true
	case int64:
		return min(max(v, math.MinInt32), math.MaxInt32), true
	case float64:
		if math.IsNaN(v) {
			return 0, true
		}
		return int64(min(max(v, math.MinInt32), math.MaxInt32)), true
	case types.Decimal128:
		if v.IsNaN() {
			return 0, true
		}
		d, err := operators.DecimalOperand(v)
		if err != nil {
			return 0, false
		}
		if d.Cmp(apd.New(math.MinInt32, 0)) <= 0 {
			return math.MinInt32, true
		}
		if d.Cmp(apd.New(math.MaxInt32, 0)) >= 0 {
			return math.MaxInt32, true
		}
		ctx := apd.BaseContext.WithPrecision(34)
		ctx.Rounding = apd.RoundHalfEven
		if _, err := ctx.RoundToIntegralValue(d, d); err != nil {
			return 0, false
		}
		n, err := d.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func parseSliceProjection(arg any) (sliceBounds, bool) {
	if pair, ok := arg.(*types.Array); ok {
		if pair.Len() != 2 {
			return sliceBounds{}, false
		}
		skip, ok := sliceProjectionNumber(must.NotFail(pair.Get(0)))
		if !ok {
			return sliceBounds{}, false
		}
		limit, ok := sliceProjectionNumber(must.NotFail(pair.Get(1)))
		return sliceBounds{skip, limit}, ok && limit > 0
	}
	n, ok := sliceProjectionNumber(arg)
	if n < 0 {
		return sliceBounds{n, -n}, ok
	}
	return sliceBounds{0, n}, ok
}

func sliceProjection(arr *types.Array, bounds sliceBounds) *types.Array {
	length := int64(arr.Len())
	start := min(bounds.skip, length)
	if start < 0 {
		start = max(length+start, 0)
	}
	end := start + min(bounds.limit, length-start)
	res := types.MakeArray(int(end - start))

	for i := start; i < end; i++ {
		res.Append(must.NotFail(arr.Get(int(i))))
	}

	return res
}

// sliceProjectedPath visits direct document children of each array on a
// dotted path. Nested arrays at the same path depth retain their contents.
func sliceProjectedPath(ctx context.Context, doc *types.Document, path []string, bounds sliceBounds) error {
	value, _ := doc.Get(path[0])
	if len(path) == 1 {
		if arr, ok := value.(*types.Array); ok {
			doc.Set(path[0], sliceProjection(arr, bounds))
		}
		return nil
	}
	switch v := value.(type) {
	case *types.Document:
		return sliceProjectedPath(ctx, v, path[1:], bounds)
	case *types.Array:
		for i := range v.Len() {
			if err := ctx.Err(); err != nil {
				return err
			}
			if child, ok := must.NotFail(v.Get(i)).(*types.Document); ok {
				if err := sliceProjectedPath(ctx, child, path[1:], bounds); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// applyProjectionOperator applies `$slice` or `$elemMatch` at path, reading the
// field from source and writing what is left of it to projected.
//
// A field the operator cannot apply to is left as the projection's inclusion or
// exclusion nature already decided, which is what MongoDB does: `$slice` on a
// field that is not an array returns the field unchanged, and both operators on
// a field that is not there return nothing.
func applyProjectionOperator(ctx context.Context, operator string, arg any, path types.Path, source, projected, filter *types.Document,
	inclusion bool,
) error {
	if operator == projectionMeta {
		// `$meta` does not project a field, it ADDS one - so unlike the other
		// two it does not care whether the path is on the document.
		meta, err := metaValue(ctx, arg.(string), source, filter)
		if err != nil {
			return err
		}

		if meta == nil {
			projected.RemoveByPath(path)
			return nil
		}
		return projected.SetByPath(path, meta)
	}

	if operator == projectionSlice {
		if inclusion {
			if _, err := includeProjection(path, 0, source, projected, -1); err != nil {
				return err
			}
		}
		return sliceProjectedPath(ctx, projected, path.Slice(), arg.(sliceBounds))
	}

	value, err := source.GetByPath(path)
	if err != nil {
		// The field is not on this document. An exclusion projection has
		// already copied everything else, and an inclusion one has nothing to
		// copy, so either way there is nothing to do.
		return nil
	}

	arr, isArray := value.(*types.Array)

	switch operator {
	case projectionElemMatch:
		if !isArray {
			// $elemMatch matches elements, and a field that is not an array has
			// none - so the field is not in the result, whichever kind of
			// projection this is.
			removeByPath(projected, path)

			return nil
		}

		index, err := firstElemMatch(ctx, arr, arg.(*types.Document), path.String(), path.Suffix())
		if err != nil {
			return err
		}
		if index < 0 {
			removeByPath(projected, path)
			return nil
		}
		matched := must.NotFail(types.NewArray(must.NotFail(arr.Get(index))))
		return projected.SetByPath(path, matched)

	default:
		panic(fmt.Sprintf("unhandled projection operator %q", operator))
	}
}

type projectionSortContextKey struct{}

// ValidateSortKeyProjection checks metadata availability even on empty collections.
func ValidateSortKeyProjection(projection, sort *types.Document) error {
	if sort.Len() != 0 || projection.Len() == 0 {
		return nil
	}
	fields, err := flattenProjection(nil, "", projection)
	if err != nil {
		return err
	}
	for _, field := range fields {
		if expr, ok := field.value.(*types.Document); ok && expr.Len() == 1 && expr.Has(projectionMeta) && must.NotFail(expr.Get(projectionMeta)) == metaSortKey {
			return missingProjectionSort()
		}
	}
	return nil
}

func missingProjectionSort() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "cannot use sortKey $meta projection without a sort")
}

// WithProjectionSort preserves the requested sort even when a point lookup
// or backend ordering avoids an in-memory sort.
func WithProjectionSort(ctx context.Context, sort *types.Document) (context.Context, error) {
	spec, err := NewContextDocumentSort(ctx, sort)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, projectionSortContextKey{}, spec), nil
}

// metaValue computes the value added by a find metadata projection.
func metaValue(ctx context.Context, keyword string, doc, filter *types.Document) (any, error) {
	switch keyword {
	case metaIndexKey:
		key, err := projectedIndexKey(ctx, doc)
		if key == nil {
			return nil, err
		}
		return key, err
	case metaSortKey:
		spec, _ := ctx.Value(projectionSortContextKey{}).(*DocumentSort)
		if spec == nil {
			return nil, missingProjectionSort()
		}
		key, err := spec.Key(doc)
		if err != nil {
			return nil, err
		}
		for i, v := range key {
			if v == nil {
				key[i] = types.UndefinedType{}
			}
		}
		return types.NewArray(key...)
	case metaRecordID:
		// The storage-level identity of the document, which every backend
		// carries on the documents it returns.
		return doc.RecordID(), nil

	case metaTextScore:
		textDoc := textFilterDoc(filter)
		if textDoc == nil {
			// The same refusal MongoDB gives: a score can only come from a text
			// search, so asking for one without a $text query is a query to fix
			// rather than a zero to return.
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"query requires text score metadata, but it is not available",
				"projection",
			)
		}

		return textSearchScore(ctx, doc, textDoc)

	default:
		panic(fmt.Sprintf("unhandled $meta keyword %q", keyword))
	}
}

// FilterHasText reports whether a query contains a text search.
func FilterHasText(filter *types.Document) bool {
	return textFilterDoc(filter) != nil
}

// textFilterDoc finds the `$text` clause of a query, or nil when it has none.
// It descends into logical clauses while leaving literal field values alone.
func textFilterDoc(filter *types.Document) *types.Document {
	if filter == nil {
		return nil
	}

	if v, err := filter.Get("$text"); err == nil {
		if doc, ok := v.(*types.Document); ok {
			return doc
		}
	}

	for _, op := range []string{"$and", "$or", "$nor"} {
		value, _ := filter.Get(op)
		arr, ok := value.(*types.Array)
		if !ok {
			continue
		}
		for i := range arr.Len() {
			clause, _ := must.NotFail(arr.Get(i)).(*types.Document)
			if doc := textFilterDoc(clause); doc != nil {
				return doc
			}
		}
	}
	return nil
}

// removeByPath removes the field at path when it is there, and does nothing
// when it is not - `RemoveByPath` on a path a document does not have would
// otherwise have to be guarded at every call.
func removeByPath(doc *types.Document, path types.Path) {
	if doc.HasByPath(path) {
		doc.RemoveByPath(path)
	}
}
