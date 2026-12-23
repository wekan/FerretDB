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

package operators

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// FoldProjectionConstants folds supported deterministic expressions once the
// projection has passed syntax and scope validation.
func FoldProjectionConstants(ctx context.Context, value any) (any, error) {
	value, _, err := preparePercentileExpressions(ctx, value)
	if err != nil {
		return nil, err
	}
	folded, constant, err := foldConstantValue(ctx, value)
	if err != nil {
		return nil, err
	}
	switch v := folded.(type) {
	case bool, int32, int64, float64:
		// Keep a computed value distinct from include/exclude flags.
		return constantLiteral(v), nil
	case *types.Document:
		if !IsOperator(v) {
			if constant {
				return constantLiteral(v), nil
			}
			// A raw object at this level would be interpreted as a nested projection.
			return value, nil
		}
	}
	return folded, nil
}

// FoldPipelineExpression folds constants in an aggregation expression slot.
// Leave invalid operand syntax to the stage's own parser so it can report
// the error with its usual command code and context.
func FoldPipelineExpression(value any) (any, error) {
	return FoldPipelineExpressionContext(context.Background(), value)
}

// FoldPipelineExpressionContext checks cancellation during recursive folding.
func FoldPipelineExpressionContext(ctx context.Context, value any) (any, error) {
	var folded any
	var err error
	if op, ok := value.(*types.Document); ok && IsOperator(op) {
		folded, err = FoldProjectionConstants(ctx, value)
	} else {
		folded, _, err = FoldConstantExpressionContext(ctx, value)
	}
	var syntaxErr OperatorError
	if errors.As(err, &syntaxErr) {
		return value, nil
	}
	return folded, err
}

// ParseConstantExpression checks operand syntax before folding an expression
// supplied in a position that requires a constant.
func ParseConstantExpression(ctx context.Context, expr any) (any, bool, error) {
	if err := validateUnfoldedExpression(ctx, expr); err != nil {
		return nil, false, err
	}
	return FoldConstantExpressionContext(ctx, expr)
}

// FoldConstantExpression reports whether the folded expression is deterministic
// and independent of the current document.
func FoldConstantExpression(expr any) (any, bool, error) {
	return FoldConstantExpressionContext(context.Background(), expr)
}

// FoldConstantExpressionContext checks cancellation during recursive folding.
func FoldConstantExpressionContext(ctx context.Context, expr any) (any, bool, error) {
	expr, _, err := preparePercentileExpressions(ctx, expr)
	if err != nil {
		return nil, false, err
	}
	return foldConstantValue(ctx, expr)
}

func foldConstantValue(ctx context.Context, value any) (any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	switch value := value.(type) {
	case string:
		return value, !strings.HasPrefix(value, "$"), nil
	case *types.Array:
		folded := types.MakeArray(value.Len())
		constant := true
		for i := 0; i < value.Len(); i++ {
			elem, static, err := foldConstantValue(ctx, must.NotFail(value.Get(i)))
			if err != nil {
				return nil, false, err
			}
			constant = constant && static
			folded.Append(elem)
		}
		return folded, constant, nil
	case *types.Document:
		if value.Len() == 1 && IsOperator(value) {
			return foldConstantOperator(ctx, value)
		}
		fields := make([]any, 0, 2*value.Len())
		constant := true
		iter := value.Iterator()
		defer iter.Close()
		for {
			key, operand, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				return must.NotFail(types.NewDocument(fields...)), constant, nil
			}
			if err != nil {
				return nil, false, err
			}
			elem, static, err := foldConstantValue(ctx, operand)
			if err != nil {
				return nil, false, err
			}
			constant = constant && static
			fields = append(fields, key, elem)
		}
	default:
		return value, true, nil
	}
}

func foldConstantOperator(ctx context.Context, value *types.Document) (any, bool, error) {
	name := value.Command()
	if isDateExtraction(name) {
		spec, err := parseDateExtraction(name, must.NotFail(value.Get(name)))
		if err != nil {
			return nil, false, err
		}
		ordered := types.MakeDocument(spec.Len())
		for _, key := range []string{"date", "timezone"} {
			if arg, err := spec.Get(key); err == nil {
				ordered.Set(key, arg)
			}
		}
		value = must.NotFail(types.NewDocument(name, ordered))
	}
	switch name {
	case "$similarityCosine", "$similarityDotProduct", "$similarityEuclidean", "$function", "$getField", "$setField", "$unsetField", "$toHashedIndexKey":
		// MongoDB parses these operands without optimizing them, so an
		// unused value or an expression on an empty input cannot fail at runtime.
		return value, false, validateUnfoldedExpression(ctx, value)
	case "$let":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		binding := op.(*letOp)
		if binding.vars.Len() == 0 {
			return foldConstantValue(ctx, binding.in)
		}
		vars := types.MakeDocument(binding.vars.Len())
		for _, name := range binding.vars.Keys() {
			folded, _, err := foldConstantValue(ctx, must.NotFail(binding.vars.Get(name)))
			if err != nil {
				return nil, false, err
			}
			vars.Set(name, folded)
		}
		body, _, err := foldConstantValue(ctx, binding.in)
		if err != nil {
			return nil, false, err
		}
		spec := must.NotFail(types.NewDocument("vars", vars, "in", body))
		return must.NotFail(types.NewDocument(name, spec)), false, nil
	case "$map", "$filter", "$reduce", "$zip":
		if err := validateUnfoldedExpression(ctx, value); err != nil {
			return nil, false, err
		}
		spec := must.NotFail(value.Get(name)).(*types.Document).DeepCopy()
		for _, operand := range arrayOperatorOperands(name) {
			option, err := spec.Get(operand)
			if err != nil {
				continue
			}
			folded, _, err := foldConstantValue(ctx, option)
			if err != nil {
				return nil, false, err
			}
			spec.Set(operand, folded)
		}
		return must.NotFail(types.NewDocument(name, spec)), false, nil
	case "$median", "$percentile":
		// Probability constants are prepared before folding any inputs.
		return value, false, nil
	case "$replaceOne", "$replaceAll":
		if _, err := newOperatorContext(ctx, value); err != nil {
			return nil, false, err
		}
		// MongoDB optimizes the operands in evaluation order and leaves
		// replacement type checks to execution.
		spec := must.NotFail(value.Get(name)).(*types.Document).DeepCopy()
		for _, key := range [...]string{"input", "find", "replacement"} {
			operand, _, err := foldConstantValue(ctx, must.NotFail(spec.Get(key)))
			if err != nil {
				return nil, false, err
			}
			spec.Set(key, operand)
		}
		return must.NotFail(types.NewDocument(name, spec)), false, nil
	case "$dateFromString", "$dateToString", "$dateFromParts", "$dateToParts", "$dateTrunc", "$dateDiff", "$dateAdd", "$dateSubtract", "$convert", "$trim", "$ltrim", "$rtrim", "$hash", "$hexHash", "$serializeEJSON", "$deserializeEJSON", "$regexFind", "$regexFindAll", "$regexMatch":
		// Parse in source order, then optimize in argument order even when
		// an earlier operand would make a fallback unreachable at runtime.
		if _, err := newOperatorContext(ctx, value); err != nil {
			return nil, false, err
		}
		spec := must.NotFail(value.Get(name)).(*types.Document)
		ordered := types.MakeDocument(spec.Len())
		keys := []string{"input", "chars"}
		switch name {
		case "$dateFromString":
			keys = []string{"dateString", "format", "timezone", "onError", "onNull"}
		case "$dateToString":
			keys = []string{"date", "format", "timezone", "onNull"}
		case "$dateToParts":
			keys = dateToPartsKeys
		case "$dateFromParts":
			keys = dateFromPartsKeys
		case "$dateTrunc":
			keys = dateTruncKeys
		case "$dateDiff":
			keys = []string{"startDate", "endDate", "unit", "timezone", "startOfWeek"}
		case "$dateAdd", "$dateSubtract":
			keys = []string{"startDate", "unit", "amount", "timezone"}
		case "$regexFind", "$regexFindAll", "$regexMatch":
			keys = []string{"input", "regex", "options"}
		case "$hash", "$hexHash":
			keys = []string{"input", "algorithm"}
		case "$serializeEJSON", "$deserializeEJSON":
			keys = []string{"input", "relaxed", "onError"}
		case "$convert":
			keys = []string{"input", "to", "base", "format", "onError", "onNull", "byteOrder"}
		}
		for _, key := range keys {
			if arg, err := spec.Get(key); err == nil {
				ordered.Set(key, arg)
			}
		}
		value = must.NotFail(types.NewDocument(name, ordered))
	case "$sigmoid":
		// Check option names and shapes before optimizing their expressions.
		if _, err := newOperatorContext(ctx, value); err != nil {
			return nil, false, err
		}
	case "$literal", "$const":
		return value, true, nil
	case "$rand", "$createObjectId":
		_, err := newOperatorContext(ctx, value)
		return value, false, err
	case "$firstN", "$lastN", "$minN", "$maxN":
		// MongoDB defers evaluation of these operands until a document
		// reaches the expression, even when both operands are constant.
		_, err := newOperatorContext(ctx, value)
		return value, false, err
	case "$sortArray":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		spec := op.(*sortArray)
		input, _, err := foldConstantValue(ctx, spec.input)
		if err != nil {
			return nil, false, err
		}
		return sortArrayExpression(input, spec.pattern), false, nil
	case "$top", "$bottom", "$topN", "$bottomN":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		folded, err := op.(*arrayRank).bindExpressions(func(operand any) (any, error) {
			result, _, err := foldConstantValue(ctx, operand)
			return result, err
		})
		return folded, false, err
	case "$cond":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		return foldCond(ctx, op.(*cond))
	case "$ifNull":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		return foldIfNull(ctx, op.(*ifNull).args)
	case "$and", "$or":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		if conjunction, ok := op.(*and); ok {
			return foldLogicalOperands(ctx, name, conjunction.args)
		}
		return foldLogicalOperands(ctx, name, op.(*or).args)
	case "$add", "$multiply":
		return foldArithmeticPrefix(ctx, name, value)
	case "$concat", "$concatArrays":
		return foldConcat(ctx, name, value)
	case "$min", "$max", "$sum":
		// Preserve unary syntax for field path validation and array traversal.
		if multiOperandSummary(value) {
			return foldCommutativeOperands(ctx, name, value)
		}
	case "$setUnion", "$setIntersection", "$bitAnd", "$bitOr", "$bitXor":
		return foldCommutativeOperands(ctx, name, value)
	case "$setEquals":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		return foldSetEquals(ctx, op.(*setEquals))
	case "$switch":
		op, err := newOperatorContext(ctx, value)
		if err != nil {
			return nil, false, err
		}
		return foldConstantSwitch(ctx, op.(*switchOp))
	}

	operand, constant, err := foldConstantValue(ctx, must.NotFail(value.Get(name)))
	if err != nil {
		return nil, false, err
	}
	folded := must.NotFail(types.NewDocument(name, operand))
	switch name {
	case "$regexFind", "$regexFindAll", "$regexMatch":
		return folded, false, prepareConstantRegex(ctx, folded, operand.(*types.Document))
	}
	if !constant && (isDateExtraction(name) || name == "$dateFromString" || name == "$dateToString" || name == "$dateToParts" || name == "$dateFromParts" || name == "$dateTrunc" || name == "$dateDiff" || name == "$dateAdd" || name == "$dateSubtract") {
		spec := operand.(*types.Document)
		for _, key := range []string{"unit", "startOfWeek", "timezone", "binSize"} {
			arg, err := spec.Get(key)
			if err != nil {
				continue
			}
			_, static, err := foldConstantValue(ctx, arg)
			if err != nil {
				return nil, false, err
			}
			if !static {
				continue
			}
			v, err := evaluateExpression(arg, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			if isNullValue(v) {
				continue
			}
			if key == "unit" {
				_, err = dateArithmeticUnit(name, v)
			} else if key == "startOfWeek" {
				_, err = dateWeekday(name, v)
			} else if key == "binSize" {
				_, err = dateBinSize(v)
			} else if isDateExtraction(name) {
				_, err = extractionZone(name, v)
			} else {
				_, err = dateArithmeticZone(v)
			}
			if err != nil {
				return nil, false, err
			}
		}
	}
	if !constant && (name == "$setIsSubset" || name == "$setDifference") {
		_, err := newOperatorContext(ctx, folded)
		if err != nil {
			return nil, false, err
		}
		return folded, false, prepareRightSet(ctx, name, operand.(*types.Array))
	}
	if !constant && (name == "$indexOfArray" || name == "$in") {
		_, err := newOperatorContext(ctx, folded)
		if err != nil {
			return nil, false, err
		}
		pos := 0
		if name == "$in" {
			pos = 1
		}
		args := operand.(*types.Array)
		arg, static, err := foldConstantValue(ctx, must.NotFail(args.Get(pos)))
		if err != nil {
			return nil, false, err
		}
		if static {
			input, err := EvaluateExpressionPreservingMissingContext(ctx, arg, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			// A non-array $in operand is an execution error. The needle
			// must still be evaluated first on each input document.
			if _, ok := input.(*types.Array); name == "$in" && !ok {
				return folded, false, nil
			}
			if input == nil || isNullValue(input) {
				return constantReference(types.Null), true, nil
			}
			array, ok := input.(*types.Array)
			if !ok {
				return nil, false, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOfArrayConstantInput,
					fmt.Sprintf("First operand of $indexOfArray must be an array. First argument is of type: %s",
						handlerparams.AliasFromType(input)), "$indexOfArray")
			}
			// Cache the evaluated array in the expression while keeping the
			// search value and bounds dependent on the input document.
			indexed, err := array.PrepareAggregationLookup(ctx)
			if err != nil {
				return nil, false, err
			}
			must.NoError(args.Set(pos, constantReference(indexed)))
		}
		return folded, false, nil
	}
	// Restrict evaluation to deterministic operators whose operands have no
	// document dependencies. Other operators still have their operands visited.
	switch name {
	case "$abs", "$divide", "$mod", "$subtract",
		"$ceil", "$exp", "$sigmoid", "$floor", "$ln", "$log", "$log10", "$pow", "$round", "$sqrt", "$trunc",
		"$acos", "$acosh", "$asin", "$asinh", "$atan", "$atan2", "$atanh",
		"$cos", "$cosh", "$degreesToRadians", "$radiansToDegrees", "$sin", "$sinh", "$tan", "$tanh",
		"$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$cmp", "$not",
		"$binarySize", "$bsonSize", "$subtype", "$isArray", "$isNumber", "$size", "$type",
		"$bitNot",
		"$allElementsTrue", "$anyElementTrue", "$arrayElemAt", "$first", "$last", "$in", "$indexOfArray",
		"$range", "$reverseArray", "$setDifference", "$setIsSubset", "$slice",
		"$arrayToObject", "$mergeObjects", "$objectToArray", "$min", "$max", "$sum",
		"$convert", "$toBool", "$toDate", "$toDecimal", "$toDouble", "$toInt", "$toLong", "$toObjectId", "$toString", "$toUUID",
		"$indexOfBytes", "$indexOfCP", "$ltrim", "$rtrim", "$split", "$strcasecmp",
		"$strLenBytes", "$strLenCP", "$substr", "$substrBytes", "$substrCP", "$toLower", "$toUpper", "$trim",
		"$dateAdd", "$dateDiff", "$dateSubtract", "$dateTrunc",
		"$dateFromParts", "$dateFromString", "$dateToParts", "$dateToString",
		"$dayOfMonth", "$dayOfWeek", "$dayOfYear", "$hour", "$isoDayOfWeek", "$isoWeek", "$isoWeekYear",
		"$millisecond", "$minute", "$month", "$second", "$week", "$year",
		"$avg", "$stdDevPop", "$stdDevSamp", "$tsIncrement", "$tsSecond":
		if constant {
			result, err := EvaluateExpressionPreservingMissingContext(ctx, folded, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			return constantReference(result), true, nil
		}
	}
	return folded, false, nil
}

// foldArithmeticPrefix preserves rounding and numeric promotion by combining
// only the leading constants. Nested calls retain their own evaluation order.
func foldArithmeticPrefix(ctx context.Context, name string, expr *types.Document) (any, bool, error) {
	op, err := newOperatorContext(ctx, expr)
	if err != nil {
		return nil, false, err
	}
	var args []any
	switch op := op.(type) {
	case *add:
		args = op.args
	case *multiply:
		args = op.args
	}
	// Optimize every child before evaluating the prefix, even after a null.
	folded := make([]any, len(args))
	prefix := 0
	for i, arg := range args {
		value, constant, err := foldConstantValue(ctx, arg)
		if err != nil {
			return nil, false, err
		}
		folded[i] = value
		if constant && i == prefix {
			prefix++
		}
	}
	if prefix == len(args) || prefix >= 2 {
		var group Operator
		if name == "$add" {
			group = &add{args: folded[:prefix]}
		} else {
			group = &multiply{args: folded[:prefix]}
		}
		result, err := ProcessPreservingMissingContext(ctx, group, types.MakeDocument(0))
		if err != nil {
			return nil, false, err
		}
		if prefix == len(args) {
			return constantReference(result), true, nil
		}
		folded = folded[prefix-1:]
		folded[0] = constantReference(result)
	}
	operands := types.MakeArray(len(folded))
	operands.Append(folded...)
	return must.NotFail(types.NewDocument(name, operands)), false, nil
}

// foldConcat combines adjacent constants without reordering field reads.
// Optimize children first so their errors precede errors in the parent.
func foldConcat(ctx context.Context, name string, expr *types.Document) (any, bool, error) {
	type part struct {
		value    any
		constant bool
	}
	expression := func(parts []part) *types.Document {
		args := types.MakeArray(len(parts))
		for _, p := range parts {
			args.Append(p.value)
		}
		return must.NotFail(types.NewDocument(name, args))
	}
	var collect func(*types.Document) ([]part, error)
	collect = func(node *types.Document) ([]part, error) {
		op, err := newOperatorContext(ctx, node)
		if err != nil {
			return nil, err
		}
		var args []any
		switch op := op.(type) {
		case *concat:
			args = op.args
		case *concatArrays:
			args = op.args
		}
		parts := make([]part, 0, len(args))
		for _, arg := range args {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if child, ok := arg.(*types.Document); ok && child.Len() == 1 && child.Command() == name {
				nested, err := collect(child)
				if err != nil {
					return nil, err
				}
				parts = append(parts, nested...)
				continue
			}
			value, constant, err := foldConstantValue(ctx, arg)
			if err != nil {
				return nil, err
			}
			parts = append(parts, part{value, constant})
		}

		// Evaluate even an empty call, but leave isolated constants in a
		// mixed expression for runtime null short-circuiting.
		out := parts[:0]
		for start := 0; ; {
			end := start
			for end < len(parts) && parts[end].constant {
				end++
			}
			if end-start >= 2 || end-start == len(parts) {
				result, err := EvaluateExpressionPreservingMissingContext(ctx, expression(parts[start:end]), types.MakeDocument(0))
				if err != nil {
					return nil, err
				}
				out = append(out, part{constantReference(result), true})
			} else {
				out = append(out, parts[start:end]...)
			}
			if end == len(parts) {
				return out, nil
			}
			out = append(out, parts[end])
			start = end + 1
		}
	}
	parts, err := collect(expr)
	if err != nil {
		return nil, false, err
	}
	if len(parts) == 1 && parts[0].constant {
		return parts[0].value, true, nil
	}
	return expression(parts), false, nil
}

func multiOperandSummary(expr *types.Document) bool {
	args, ok := must.NotFail(expr.Get(expr.Command())).(*types.Array)
	return ok && args.Len() > 1
}

// foldCommutativeOperands flattens nested calls to the same operator.
// Dynamic operands keep their relative order and precede the constant
// group. A lone constant in a mixed expression is checked only at runtime.
func foldCommutativeOperands(ctx context.Context, name string, expr *types.Document) (any, bool, error) {
	dynamic := types.MakeArray(0)
	var collect func(*types.Document) ([]any, error)
	collect = func(node *types.Document) ([]any, error) {
		op, err := newOperatorContext(ctx, node)
		if err != nil {
			return nil, err
		}
		var args []any
		switch op := op.(type) {
		case *numericSummary:
			args = op.args
		case *bitwise:
			args = op.args
		case *setUnion:
			args = op.args
		case *setIntersection:
			args = op.args
		}
		// A unary child traverses one array level and must stay intact.
		_, summary := op.(*numericSummary)
		start := dynamic.Len()
		var constants []any
		for _, arg := range args {
			if child, ok := arg.(*types.Document); ok && child.Len() == 1 && child.Command() == name &&
				(!summary || multiOperandSummary(child)) {
				group, err := collect(child)
				if err != nil {
					return nil, err
				}
				constants = append(constants, group...)
				continue
			}
			folded, constant, err := foldConstantValue(ctx, arg)
			if err != nil {
				return nil, err
			}
			if constant {
				constants = append(constants, folded)
			} else {
				dynamic.Append(folded)
			}
		}
		if dynamic.Len() != start && len(constants) < 2 {
			return constants, nil
		}
		var result any
		switch op := op.(type) {
		case *bitwise:
			op.args = constants
			result, err = op.processWithContext(ctx, types.MakeDocument(0))
		case *numericSummary:
			op.args = constants
			result, err = op.processWithContext(ctx, types.MakeDocument(0))
		default:
			result, err = evalSets(ctx, name, constants, types.MakeDocument(0))
		}
		if err != nil {
			return nil, err
		}
		return []any{constantReference(result)}, nil
	}
	constants, err := collect(expr)
	if err != nil {
		return nil, false, err
	}
	if dynamic.Len() == 0 {
		return constants[0], true, nil
	}
	if len(constants) == 1 && (name == "$setUnion" || name == "$setIntersection") {
		// A lone scalar or null still participates in runtime error ordering.
		value, err := EvaluateExpressionPreservingMissingContext(ctx, constants[0], types.MakeDocument(0))
		if err != nil {
			return nil, false, err
		}
		if array, ok := value.(*types.Array); ok {
			set, err := sortedMergeSet(ctx, array.DeepCopy())
			if err != nil {
				return nil, false, err
			}
			set.keys.Freeze()
			set.values.Freeze()
			literal := constantLiteral(array)
			literal.SetAggregationSet(ctx, set.keys, set.values)
			literal.Freeze()
			constants[0] = literal
		}
	}
	dynamic.Append(constants...)
	return must.NotFail(types.NewDocument(name, dynamic)), false, nil
}

// foldCond optimizes both branches in semantic order regardless of the
// order of fields in the object syntax. Only constant conditions select
// a branch here. Dynamic conditions keep runtime short-circuit evaluation.
func foldCond(ctx context.Context, c *cond) (any, bool, error) {
	args := [...]any{c.ifExpr, c.thenExpr, c.elseExpr}
	var static [3]bool
	for i, arg := range args {
		var err error
		args[i], static[i], err = foldConstantValue(ctx, arg)
		if err != nil {
			return nil, false, err
		}
	}
	if !static[0] {
		return must.NotFail(types.NewDocument("$cond", must.NotFail(types.NewArray(args[:]...)))), false, nil
	}
	v, err := EvaluateExpressionContext(ctx, args[0], types.MakeDocument(0))
	if err != nil {
		return nil, false, err
	}
	selected := 2
	if IsTruthy(v) {
		selected = 1
	}
	if !static[selected] {
		return args[selected], false, nil
	}
	result, err := EvaluateExpressionPreservingMissingContext(ctx, args[selected], types.MakeDocument(0))
	if err != nil {
		return nil, false, err
	}
	return constantReference(result), true, nil
}

// foldIfNull removes nullish constants and stops retaining operands after
// the first fixed fallback. Discarded children still have to parse and fold.
func foldIfNull(ctx context.Context, args []any) (any, bool, error) {
	for _, arg := range args {
		if err := validateUnfoldedExpression(ctx, arg); err != nil {
			return nil, false, err
		}
	}
	pending := types.MakeArray(len(args))
	resolved := false
	for i, arg := range args {
		folded, static, err := foldConstantValue(ctx, arg)
		if err != nil {
			return nil, false, err
		}
		if resolved {
			continue
		}
		if static {
			v, err := EvaluateExpressionPreservingMissingContext(ctx, folded, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			if i < len(args)-1 && (v == nil || isNullValue(v)) {
				continue
			}
			folded = constantReference(v)
			resolved = true
		}
		pending.Append(folded)
	}
	if pending.Len() == 1 {
		return must.NotFail(pending.Get(0)), resolved, nil
	}
	return must.NotFail(types.NewDocument("$ifNull", pending)), false, nil
}

// foldLogicalOperands optimizes every child before removing neutral operands
// or applying a decisive constant. Constant child errors remain visible, even
// when a decisive constant makes document-dependent evaluation unnecessary.
func foldLogicalOperands(ctx context.Context, name string, args []any) (any, bool, error) {
	decisive := name == "$or"
	resolved := !decisive
	pending := types.MakeArray(len(args))
	for _, arg := range args {
		folded, constant, err := foldConstantValue(ctx, arg)
		if err != nil {
			return nil, false, err
		}
		if !constant {
			pending.Append(folded)
			continue
		}
		value, err := EvaluateExpressionPreservingMissingContext(ctx, folded, types.MakeDocument(0))
		if err != nil {
			return nil, false, err
		}
		if IsTruthy(value) == decisive {
			resolved = decisive
		}
	}
	if pending.Len() == 0 || resolved == decisive {
		for _, arg := range args {
			if err := validateUnfoldedExpression(ctx, arg); err != nil {
				return nil, false, err
			}
		}
		return constantReference(resolved), true, nil
	}
	// Retain the logical operator even for one remaining operand so the
	// result is coerced to a boolean.
	return must.NotFail(types.NewDocument(name, pending)), false, nil
}

// ValidateExpressionSyntax checks syntax without evaluating operands.
// It also preserves syntax errors in branches the optimizer removes.
func ValidateExpressionSyntax(ctx context.Context, expr any) error {
	return validateUnfoldedExpression(ctx, expr)
}

func validateUnfoldedExpression(ctx context.Context, expr any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch value := expr.(type) {
	case *types.Document:
		if IsOperator(value) {
			if _, err := newOperatorContext(ctx, value); err != nil {
				var opErr OperatorError
				if errors.As(err, &opErr) && opErr.Code() == ErrNotImplemented {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, opErr.Error())
				}
				return processExprOperatorErrors(err, value.Command())
			}
			// These operators validate their operands during construction.
			if isDateExtraction(value.Command()) {
				return nil
			}
			switch value.Command() {
			case "$function", "$dateFromString", "$dateToString", "$dateFromParts", "$dateToParts", "$dateTrunc", "$dateDiff", "$dateAdd", "$dateSubtract", "$getField", "$setField", "$unsetField", "$convert", "$cond", "$switch", "$literal", "$const", "$sortArray", "$let", "$map", "$filter", "$reduce", "$zip", "$trim", "$ltrim", "$rtrim", "$replaceOne", "$replaceAll", "$firstN", "$lastN", "$minN", "$maxN", "$hash", "$hexHash", "$serializeEJSON", "$deserializeEJSON",
				"$regexFind", "$regexFindAll", "$regexMatch":
				return nil
			}
		}
		iter := value.Iterator()
		defer iter.Close()
		for range value.Len() {
			_, arg, err := iter.Next()
			if err != nil {
				return err
			}
			if err := validateUnfoldedExpression(ctx, arg); err != nil {
				return err
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if err := validateUnfoldedExpression(ctx, must.NotFail(value.Get(i))); err != nil {
				return err
			}
		}
	}
	return nil
}

// foldSetEquals validates every constant operand and prepares the first
// constant set as the comparison baseline.
func foldSetEquals(ctx context.Context, op *setEquals) (any, bool, error) {
	operands := types.MakeArray(len(op.args))
	prepared := false
	for i, operand := range op.args {
		folded, constant, err := foldConstantValue(ctx, operand)
		if err != nil {
			return nil, false, err
		}
		if constant {
			value, err := EvaluateExpressionPreservingMissingContext(ctx, folded, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			array, ok := value.(*types.Array)
			if !ok {
				return nil, false, setEqualsOperandError(5887502, i, value)
			}
			if !prepared {
				if op.cachedIndex != i || op.cached.Keys(ctx) == nil {
					folded, err = preparedSetLiteral(ctx, array)
					if err != nil {
						return nil, false, err
					}
				}
				prepared = true
			}
		}
		operands.Append(folded)
	}
	return must.NotFail(types.NewDocument("$setEquals", operands)), false, nil
}

func prepareRightSet(ctx context.Context, name string, operands *types.Array) error {
	arg := must.NotFail(operands.Get(1))
	if literal, ok := arg.(*types.Document); ok && literal.AggregationSet().Keys(ctx) != nil {
		return nil
	}
	right, constant, err := foldConstantValue(ctx, arg)
	if err != nil || !constant {
		return err
	}
	value, err := EvaluateExpressionPreservingMissingContext(ctx, right, types.MakeDocument(0))
	if err != nil {
		return err
	}
	array, ok := value.(*types.Array)
	if !ok {
		// $setDifference propagates null and checks the left operand first.
		if name == "$setDifference" {
			return nil
		}
		return setIsSubsetOperandError(17311, "Second", value)
	}
	literal, err := preparedSetLiteral(ctx, array)
	if err != nil {
		return err
	}
	return operands.Set(1, literal)
}

func preparedSetLiteral(ctx context.Context, array *types.Array) (*types.Document, error) {
	set, err := sortedSetKeys(ctx, array.DeepCopy())
	if err != nil {
		return nil, err
	}
	set.Freeze()
	literal := constantLiteral(array)
	literal.SetAggregationSet(ctx, set, nil)
	literal.Freeze()
	return literal, nil
}

func foldConstantSwitch(ctx context.Context, op *switchOp) (any, bool, error) {
	fallback, fallbackConstant, err := foldConstantValue(ctx, op.defaultExpr)
	if err != nil {
		return nil, false, err
	}
	hasFallback := op.hasDefault
	branches := types.MakeArray(len(op.branches))
	for _, branch := range op.branches {
		condition, constant, err := foldConstantValue(ctx, branch.caseExpr)
		if err != nil {
			return nil, false, err
		}
		if constant {
			result, err := EvaluateExpressionContext(ctx, condition, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			if !IsTruthy(result) {
				continue
			}
		}

		then, static, err := foldConstantValue(ctx, branch.thenExpr)
		if err != nil {
			return nil, false, err
		}
		if constant {
			fallback, fallbackConstant, hasFallback = then, static, true
			break
		}
		branches.Append(must.NotFail(types.NewDocument("case", condition, "then", then)))
	}

	if branches.Len() == 0 {
		if !hasFallback {
			return nil, false, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40069),
				"Cannot execute a switch statement where all the cases evaluate to false without a default")
		}
		return fallback, fallbackConstant, nil
	}
	spec := must.NotFail(types.NewDocument("branches", branches))
	if hasFallback {
		spec.Set("default", fallback)
	}
	return must.NotFail(types.NewDocument("$switch", spec)), false, nil
}
