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

// Package projection provides projection for aggregations.
package projection

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ValidatePaths checks projection field names, sub-projection shapes, and
// overlapping paths without evaluating expressions.
func ValidatePaths(spec *types.Document, stage string) error {
	var mode *projectionMode
	if stage == "$project" {
		mode = new(projectionMode)
	}
	return make(projectionPaths).validate(spec, "", nil, stage, mode)
}

// A nil child is a leaf. A non-nil child can contain more projected fields.
type projectionPaths map[string]projectionPaths

func (paths projectionPaths) validate(spec *types.Document, prefix string, flattened *types.Document, stage string, mode *projectionMode) error {
	iter := spec.Iterator()
	defer iter.Close()

	for range spec.Len() {
		key, value, err := iter.Next()
		if err != nil {
			return err
		}
		switch {
		case strings.HasSuffix(key, ".$"):
			return projectionPathError(stage, handlererrors.ErrAggregatePositionalProject,
				"Cannot use positional projection in aggregation projection")
		case strings.Contains(key, ".$."):
			return projectionPathError(stage, handlererrors.ErrWrongPositionalOperatorLocation,
				"As of 4.4, it's illegal to specify positional operator in the middle of a path."+
					"Positional projection may only be used at the end, for example: a.b.$. If the query "+
					"previously used a form like a.b.$.d, remove the parts following the '$' and the "+
					"results will be equivalent.")
		}

		nested, isObject := value.(*types.Document)
		if isObject && nested.Len() == 0 {
			return projectionPathError(stage, handlererrors.ErrEmptySubProject, "Invalid empty sub-projection: "+key)
		}
		if code, message := aggregations.FieldPathError(key); message != "" {
			return projectionPathError(stage, code, message)
		}
		subProjection := isObject && (nested.Len() != 1 || !operators.IsOperator(nested))
		child, err := paths.add(key, subProjection, stage)
		if err != nil {
			return err
		}
		if subProjection {
			if err := child.validate(nested, prefix+key+".", flattened, stage, mode); err != nil {
				return err
			}
			continue
		}
		if mode != nil {
			normalized, err := mode.record(key, prefix == "", value)
			if err != nil {
				return err
			}
			value = normalized
		}
		if flattened != nil {
			flattened.Set(prefix+key, value)
		}
	}
	return nil
}

func (paths projectionPaths) add(path string, branch bool, stage string) (projectionPaths, error) {
	_, tail, _ := strings.Cut(path, ".")
	for rest := path; ; {
		part, next, hasNext := strings.Cut(rest, ".")
		child, exists := paths[part]
		if !hasNext {
			if exists && (child == nil || !branch) {
				return nil, projectionPathError(stage, handlererrors.ErrUnsetPathOverwrite, "Path collision at "+path)
			}
			if !exists {
				if branch {
					child = make(projectionPaths)
				}
				paths[part] = child
			}
			return child, nil
		}
		if exists && child == nil {
			return nil, projectionPathError(stage, handlererrors.ErrUnsetPathCollision,
				"Path collision at "+path+" remaining portion "+tail)
		}
		if !exists {
			child = make(projectionPaths)
			paths[part] = child
		}
		paths, rest = child, next
	}
}

func projectionPathError(stage string, code handlererrors.ErrorCode, message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(code, "Invalid "+stage+" :: caused by :: "+message, stage+" (stage)")
}

type projectionMode struct {
	explicit bool
	include  bool
	id       bool
	meta     bool
}

func (m *projectionMode) isInclusion() bool {
	if m.explicit {
		return m.include
	}
	return m.meta || m.id
}

func (m *projectionMode) record(key string, root bool, value any) (any, error) {
	var include, selection bool
	switch value := value.(type) {
	case bool:
		include, selection = value, true
	case float64, int32, int64, types.Decimal128:
		include, selection = types.CompareForAggregation(value, int32(0)) != types.Equal, true
	}
	if selection {
		if root && key == "_id" {
			m.id = include
		} else {
			if m.explicit && m.include != include {
				if include {
					return nil, projectionPathError("$project", handlererrors.ErrProjectionInEx,
						"Cannot do inclusion on field "+key+" in exclusion projection")
				}
				return nil, projectionPathError("$project", handlererrors.ErrProjectionExIn,
					"Cannot do exclusion on field "+key+" in inclusion projection")
			}
			m.explicit, m.include = true, include
		}
		return include, nil
	}

	if expression, ok := value.(*types.Document); ok && expression.Has("$meta") {
		m.meta = true
		return value, nil
	}
	if m.explicit && !m.include {
		if _, ok := value.(*types.Document); ok {
			return nil, projectionPathError("$project", handlererrors.ErrProjectExpressionInExclusion,
				"Cannot use expression other than $meta in exclusion projection")
		}
		return nil, projectionPathError("$project", handlererrors.ErrProjectLiteralInExclusion,
			fmt.Sprintf("Cannot use an expression %s: %s in an exclusion projection", key, types.FormatAnyValue(value)))
	}
	m.explicit, m.include = true, true
	return value, nil
}

// ValidateProjection check projection document.
// Document fields could be either included or excluded but not both.
// Exception is for the _id field that could be included or excluded.
//
// Command error codes:
//   - `ErrEmptyProject` when projection document is empty;
//   - `ErrProjectionExIn` when there is exclusion in inclusion projection;
//   - `ErrProjectionInEx` when there is inclusion in exclusion projection;
//   - `ErrEmptyFieldPath` when projection path is empty;
//   - `ErrPathContainsEmptyElement` when projection path contains empty key;
//   - `ErrFieldPathInvalidName` when `$` is at the prefix of a key in the path;
//   - `ErrWrongPositionalOperatorLocation` when there are multiple `$`;
//   - `ErrAggregatePositionalProject` when `$` is used in the suffix key;
//   - `ErrAggregatePositionalProject` when positional projection contains empty path;
//   - `ErrNotImplemented` when there is unimplemented projection operators and expressions.
func ValidateProjection(projection *types.Document) (*types.Document, bool, error) {
	flattened, inclusion, err := parseProjection(projection)
	if err != nil {
		return nil, false, err
	}

	for _, key := range flattened.Keys() {
		expr, ok := must.NotFail(flattened.Get(key)).(*types.Document)
		if !ok {
			continue
		}
		op, err := operators.NewOperator(expr)
		if err != nil {
			return nil, false, processOperatorError(err)
		}
		if !requiresProjectionInput(expr) && !operators.ContainsJavaScriptFunction(expr) {
			sample := must.NotFail(types.NewDocument("key", "value"))
			sample.SetSearchMetadata(0.5, types.MakeDocument(0))
			sample.SetVectorSearchScore(0.5)
			sample.SetTextScore(0.5)
			sample.SetScore(0.5, types.MakeDocument(0))
			if _, err := op.Process(sample); err != nil {
				return nil, false, processOperatorError(err)
			}
		}
	}

	return flattened, inclusion, nil
}

// ValidateProjectionShape checks selection modes and output paths without
// evaluating expressions that may refer to enclosing pipeline variables.
func ValidateProjectionShape(projection *types.Document) error {
	_, _, err := parseProjection(projection)
	return err
}

func parseProjection(projection *types.Document) (*types.Document, bool, error) {
	if projection.Len() == 0 {
		return nil, false, projectionPathError("$project", handlererrors.ErrEmptyProject,
			"projection specification must have at least one field")
	}

	flattened := types.MakeDocument(projection.Len())
	var mode projectionMode
	if err := make(projectionPaths).validate(projection, "", flattened, "$project", &mode); err != nil {
		return nil, false, err
	}
	return flattened, mode.isInclusion(), nil
}

// projectionNode groups projection fields that share the same parent path.
type projectionNode struct {
	fields   map[string]projectionField
	order    []string
	computed bool
}

type projectionField struct {
	child      *projectionNode
	expression any
	operator   operators.Operator
	include    bool
}

func newProjectionNode() *projectionNode {
	return &projectionNode{fields: make(map[string]projectionField)}
}

func prepareProjection(spec *types.Document) (*projectionNode, error) {
	root := newProjectionNode()
	for _, path := range spec.Keys() {
		value := must.NotFail(spec.Get(path))
		var field projectionField
		switch value := value.(type) {
		case bool:
			field.include = value
		case *types.Document:
			op, err := operators.NewOperator(value)
			if err != nil {
				return nil, processOperatorError(err)
			}
			field.operator = op
		default:
			field.expression = value
		}
		root.add(path, field)
	}
	if _, ok := root.fields["_id"]; !ok {
		root.fields["_id"] = projectionField{include: true}
	}
	return root, nil
}

func (n *projectionNode) add(path string, field projectionField) {
	computed := field.operator != nil || field.expression != nil
	for {
		n.computed = n.computed || computed
		key, rest, more := strings.Cut(path, ".")
		if _, ok := n.fields[key]; !ok {
			n.order = append(n.order, key)
		}
		if !more {
			n.fields[key] = field
			return
		}
		child := n.fields[key].child
		if child == nil {
			child = newProjectionNode()
			n.fields[key] = projectionField{child: child}
		}
		n, path = child, rest
	}
}

func (n *projectionNode) project(ctx context.Context, doc *types.Document, inclusion bool) (*types.Document, error) {
	result := n.selectFields(doc, inclusion).(*types.Document)
	if err := n.applyExpressions(ctx, doc, result); err != nil {
		return nil, err
	}
	result.CopyScoreMetadata(doc)
	return result, nil
}

func (n *projectionNode) selectFields(input any, inclusion bool) any {
	switch input := input.(type) {
	case *types.Document:
		output := types.MakeDocument(0)
		for _, key := range input.Keys() {
			value := must.NotFail(input.Get(key))
			field, specified := n.fields[key]
			if field.child != nil {
				if selected := field.child.selectFields(value, inclusion); selected != nil {
					output.Set(key, selected)
				}
			} else if field.include || !specified && !inclusion {
				output.Set(key, types.CopyValue(value))
			}
		}
		return output
	case *types.Array:
		output := types.MakeArray(input.Len())
		for i := 0; i < input.Len(); i++ {
			value := n.selectFields(must.NotFail(input.Get(i)), inclusion)
			if value != nil {
				output.Append(value)
			} else if n.computed {
				// Keep the array position until expressions can fill it.
				output.Append(types.Null)
			}
		}
		return output
	default:
		if !inclusion {
			return input
		}
		return nil
	}
}

func (n *projectionNode) applyExpressions(ctx context.Context, root, output *types.Document) error {
	if !n.computed {
		return nil
	}
	for _, key := range n.order {
		if err := ctx.Err(); err != nil {
			return err
		}
		field := n.fields[key]
		if field.child != nil {
			if field.child.computed {
				existing, _ := output.Get(key)
				value, err := field.child.applyToValue(ctx, root, existing)
				if err != nil {
					return err
				}
				output.Set(key, value)
			}
			continue
		}

		var value any
		var err error
		switch {
		case field.operator != nil:
			value, err = operators.ProcessPreservingMissingContext(ctx, field.operator, root)
		case field.expression != nil:
			value, err = operators.EvaluateExpressionPreservingMissingContext(ctx, field.expression, root)
			err = processOperatorError(err)
		default:
			continue
		}
		if err != nil {
			return err
		}
		if value == nil {
			output.Remove(key)
		} else {
			output.Set(key, types.CopyValue(value))
		}
	}
	return nil
}

func (n *projectionNode) applyToValue(ctx context.Context, root *types.Document, value any) (any, error) {
	switch value := value.(type) {
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			computed, err := n.applyToValue(ctx, root, must.NotFail(value.Get(i)))
			if err != nil {
				return nil, err
			}
			must.NoError(value.Set(i, computed))
		}
		return value, nil
	case *types.Document:
		return value, n.applyExpressions(ctx, root, value)
	default:
		output := types.MakeDocument(0)
		return output, n.applyExpressions(ctx, root, output)
	}
}

// requiresProjectionInput reports whether sample evaluation could reject an
// expression that is valid against the actual input document.
func requiresProjectionInput(value any) bool {
	switch value := value.(type) {
	case *types.Document:
		switch value.Command() {
		case "$literal", "$const":
			return false
		case "$similarityCosine", "$similarityDotProduct", "$similarityEuclidean", "$switch", "$getField", "$setField", "$unsetField", "$toHashedIndexKey", "$let", "$median", "$percentile":
			// These operators defer operand evaluation until they receive input.
			return true
		case "$bitAnd", "$bitOr", "$bitXor", "$range", "$size", "$in", "$allElementsTrue", "$anyElementTrue", "$convert", "$toBool", "$toDate", "$toDecimal", "$toDouble", "$toInt", "$toLong", "$toObjectId", "$toString", "$toUUID",
			"$hash", "$hexHash", "$serializeEJSON", "$deserializeEJSON", "$createObjectId", "$subtype", "$mergeObjects", "$first", "$last", "$firstN", "$lastN", "$minN", "$maxN", "$top", "$topN", "$bottom", "$bottomN",
			"$concat", "$concatArrays", "$binarySize", "$strLenBytes", "$strLenCP", "$replaceOne", "$replaceAll", "$indexOfArray", "$indexOfBytes", "$indexOfCP", "$tsIncrement", "$tsSecond",
			"$substr", "$substrBytes", "$substrCP", "$strcasecmp", "$toLower", "$toUpper", "$regexMatch", "$regexFind", "$regexFindAll",
			"$trim", "$ltrim", "$rtrim", "$abs", "$ceil", "$floor", "$exp", "$sqrt", "$ln", "$log10",
			"$round", "$trunc", "$log", "$pow", "$add", "$subtract", "$multiply", "$mod",
			"$sin", "$cos", "$tan", "$asin", "$acos", "$atan", "$atan2",
			"$sinh", "$cosh", "$tanh", "$asinh", "$acosh", "$atanh", "$degreesToRadians", "$radiansToDegrees", "$setEquals", "$setIsSubset", "$zip", "$sortArray", "$filter", "$map", "$reduce":
			return true
		}
		for _, key := range value.Keys() {
			if requiresProjectionInput(must.NotFail(value.Get(key))) {
				return true
			}
		}
	case *types.Array:
		for i := range value.Len() {
			if requiresProjectionInput(must.NotFail(value.Get(i))) {
				return true
			}
		}
	}
	return false
}

// processOperatorError takes internal error related to operator evaluation and
// returns proper CommandError that can be returned by $project aggregation stage.
//
// Command error codes:
// - ErrEmptySubProject when operator value is empty.
// - ErrFieldPathInvalidName when FieldPath is invalid.
// - ErrNotImplemented when the operator or expression is not implemented yet.
// - ErrOperatorWrongLenOfArgs when the operator has an invalid number of arguments.
// - ErrInvalidPipelineOperator when the operator does not exist.
// - ErrFailedToParse when operator has invalid variable expression.
// - ErrGroupInvalidFieldPath when operator has empty path expression.
func processOperatorError(err error) error {
	if err == nil {
		return nil
	}

	var opErr operators.OperatorError
	var exErr *aggregations.ExpressionError

	switch {
	case errors.As(err, &opErr):
		switch opErr.Code() {
		case operators.ErrTooManyFields:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFieldPathInvalidName,
				"Invalid $project :: caused by :: FieldPath field names may not start with '$'."+
					" Consider using $getField or $setField.",
				"$project (stage)",
			)
		case operators.ErrNotImplemented:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrNotImplemented,
				"Invalid $project :: caused by :: "+opErr.Error(),
				"$project (stage)",
			)
		case operators.ErrArgsInvalidLen:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrOperatorWrongLenOfArgs,
				"Invalid $project :: caused by :: "+opErr.Error(),
				"$project (stage)",
			)
		case operators.ErrInvalidExpression:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrAggregateInvalidExpression,
				"Invalid $project :: caused by :: "+opErr.Error(),
				"$project (stage)",
			)
		case operators.ErrInvalidNestedExpression:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrInvalidPipelineOperator,
				"Invalid $project :: caused by :: "+opErr.Error(),
				"$project (stage)",
			)
		}

	case errors.As(err, &exErr):
		switch exErr.Code() {
		case aggregations.ErrNotExpression:
			// handled by upstream and this should not be reachable for existing expression implementation
			fallthrough
		case aggregations.ErrInvalidExpression:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				"Invalid $project :: caused by :: '$' starts with an invalid character for a user variable name",
				"$project (stage)",
			)
		case aggregations.ErrEmptyFieldPath:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrGroupInvalidFieldPath,
				"Invalid $project :: caused by :: '$' by itself is not a valid FieldPath",
				"$project (stage)",
			)
		case aggregations.ErrUndefinedVariable:
			// TODO https://github.com/FerretDB/FerretDB/issues/2275
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrNotImplemented,
				"Aggregation expression variables are not implemented yet",
				"$project (stage)",
			)
		case aggregations.ErrEmptyVariable:
			return handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				"Invalid $project :: caused by :: empty variable names are not allowed",
				"$project (stage)",
			)
		}
	}

	return lazyerrors.Error(err)
}
