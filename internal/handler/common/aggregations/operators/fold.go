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
func FoldProjectionConstants(value any) (any, error) {
	value, _, err := preparePercentileExpressions(value)
	if err != nil {
		return nil, err
	}
	folded, constant, err := foldConstantValue(value)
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
	var folded any
	var err error
	if op, ok := value.(*types.Document); ok && IsOperator(op) {
		folded, err = FoldProjectionConstants(value)
	} else {
		folded, _, err = FoldConstantExpression(value)
	}
	var syntaxErr OperatorError
	if errors.As(err, &syntaxErr) {
		return value, nil
	}
	return folded, err
}

// FoldConstantExpression reports whether the folded expression is deterministic
// and independent of the current document.
func FoldConstantExpression(expr any) (any, bool, error) {
	expr, _, err := preparePercentileExpressions(expr)
	if err != nil {
		return nil, false, err
	}
	return foldConstantValue(expr)
}

func foldConstantValue(value any) (any, bool, error) {
	switch value := value.(type) {
	case string:
		return value, !strings.HasPrefix(value, "$"), nil
	case *types.Array:
		folded := types.MakeArray(value.Len())
		constant := true
		for i := 0; i < value.Len(); i++ {
			elem, static, err := foldConstantValue(must.NotFail(value.Get(i)))
			if err != nil {
				return nil, false, err
			}
			constant = constant && static
			folded.Append(elem)
		}
		return folded, constant, nil
	case *types.Document:
		if value.Len() == 1 && IsOperator(value) {
			return foldConstantOperator(value)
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
			elem, static, err := foldConstantValue(operand)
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

func foldConstantOperator(value *types.Document) (any, bool, error) {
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
	case "$function", "$getField", "$setField", "$unsetField", "$toHashedIndexKey":
		// MongoDB parses these operands without optimizing them, so an
		// unused value or an expression on an empty input cannot fail at runtime.
		return value, false, validateUnfoldedExpression(value)
	case "$let":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		binding := op.(*letOp)
		if binding.vars.Len() == 0 {
			return foldConstantValue(binding.in)
		}
		vars := types.MakeDocument(binding.vars.Len())
		for _, name := range binding.vars.Keys() {
			folded, _, err := foldConstantValue(must.NotFail(binding.vars.Get(name)))
			if err != nil {
				return nil, false, err
			}
			vars.Set(name, folded)
		}
		body, _, err := foldConstantValue(binding.in)
		if err != nil {
			return nil, false, err
		}
		spec := must.NotFail(types.NewDocument("vars", vars, "in", body))
		return must.NotFail(types.NewDocument(name, spec)), false, nil
	case "$map", "$filter", "$reduce", "$zip":
		if err := validateUnfoldedExpression(value); err != nil {
			return nil, false, err
		}
		spec := must.NotFail(value.Get(name)).(*types.Document).DeepCopy()
		for _, operand := range arrayOperatorOperands(name) {
			option, err := spec.Get(operand)
			if err != nil {
				continue
			}
			folded, _, err := foldConstantValue(option)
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
		if _, err := NewOperator(value); err != nil {
			return nil, false, err
		}
		// MongoDB optimizes the operands in evaluation order and leaves
		// replacement type checks to execution.
		spec := must.NotFail(value.Get(name)).(*types.Document).DeepCopy()
		for _, key := range [...]string{"input", "find", "replacement"} {
			operand, _, err := foldConstantValue(must.NotFail(spec.Get(key)))
			if err != nil {
				return nil, false, err
			}
			spec.Set(key, operand)
		}
		return must.NotFail(types.NewDocument(name, spec)), false, nil
	case "$dateFromString", "$dateToString", "$dateFromParts", "$dateToParts", "$dateTrunc", "$dateDiff", "$dateAdd", "$dateSubtract", "$convert", "$trim", "$ltrim", "$rtrim", "$regexFind", "$regexFindAll", "$regexMatch":
		// Parse in source order, then optimize in argument order even when
		// an earlier operand would make a fallback unreachable at runtime.
		if _, err := NewOperator(value); err != nil {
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
		if _, err := NewOperator(value); err != nil {
			return nil, false, err
		}
	case "$literal", "$const":
		return value, true, nil
	case "$rand", "$createObjectId":
		_, err := NewOperator(value)
		return value, false, err
	case "$firstN", "$lastN", "$minN", "$maxN":
		// MongoDB defers evaluation of these operands until a document
		// reaches the expression, even when both operands are constant.
		_, err := NewOperator(value)
		return value, false, err
	case "$sortArray":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		spec := op.(*sortArray)
		input, _, err := foldConstantValue(spec.input)
		if err != nil {
			return nil, false, err
		}
		return sortArrayExpression(input, spec.pattern), false, nil
	case "$top", "$bottom", "$topN", "$bottomN":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		folded, err := op.(*arrayRank).bindExpressions(func(operand any) (any, error) {
			result, _, err := foldConstantValue(operand)
			return result, err
		})
		return folded, false, err
	case "$cond":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		return foldCond(op.(*cond))
	case "$ifNull":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		return foldIfNull(op.(*ifNull).args)
	case "$and", "$or":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		if conjunction, ok := op.(*and); ok {
			return foldLogicalOperands(name, conjunction.args)
		}
		return foldLogicalOperands(name, op.(*or).args)
	case "$setEquals":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		return foldSetEquals(op.(*setEquals))
	case "$switch":
		op, err := NewOperator(value)
		if err != nil {
			return nil, false, err
		}
		return foldConstantSwitch(op.(*switchOp))
	}

	operand, constant, err := foldConstantValue(must.NotFail(value.Get(name)))
	if err != nil {
		return nil, false, err
	}
	folded := must.NotFail(types.NewDocument(name, operand))
	switch name {
	case "$regexFind", "$regexFindAll", "$regexMatch":
		return folded, false, prepareConstantRegex(folded, operand.(*types.Document))
	}
	if !constant && (isDateExtraction(name) || name == "$dateFromString" || name == "$dateToString" || name == "$dateToParts" || name == "$dateFromParts" || name == "$dateTrunc" || name == "$dateDiff" || name == "$dateAdd" || name == "$dateSubtract") {
		spec := operand.(*types.Document)
		for _, key := range []string{"unit", "startOfWeek", "timezone", "binSize"} {
			arg, err := spec.Get(key)
			if err != nil {
				continue
			}
			_, static, err := foldConstantValue(arg)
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
	if !constant && name == "$setIsSubset" {
		op, err := NewOperator(folded)
		if err != nil {
			return nil, false, err
		}
		return folded, false, prepareSetIsSubset(op.(*setIsSubset), operand.(*types.Array))
	}
	if !constant && name == "$indexOfArray" {
		op, err := NewOperator(folded)
		if err != nil {
			return nil, false, err
		}
		arg, static, err := foldConstantValue(op.(*indexOfArray).args[0])
		if err != nil {
			return nil, false, err
		}
		if static {
			input, err := EvaluateExpressionPreservingMissing(arg, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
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
			must.NoError(operand.(*types.Array).Set(0, constantReference(array.PrepareAggregationLookup())))
		}
		return folded, false, nil
	}
	// Restrict evaluation to deterministic operators whose operands have no
	// document dependencies. Other operators still have their operands visited.
	switch name {
	case "$bitAnd", "$bitOr", "$bitXor":
		if constant {
			op, err := NewOperator(folded)
			if err != nil {
				return nil, false, err
			}
			result, err := op.(*bitwise).evaluate(context.Background(), types.MakeDocument(0), true)
			if err != nil {
				return nil, false, err
			}
			return constantReference(result), true, nil
		}
	case "$abs", "$add", "$divide", "$mod", "$multiply", "$subtract",
		"$ceil", "$exp", "$sigmoid", "$floor", "$ln", "$log", "$log10", "$pow", "$round", "$sqrt", "$trunc",
		"$acos", "$acosh", "$asin", "$asinh", "$atan", "$atan2", "$atanh",
		"$cos", "$cosh", "$degreesToRadians", "$radiansToDegrees", "$sin", "$sinh", "$tan", "$tanh",
		"$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$cmp", "$not",
		"$binarySize", "$bsonSize", "$subtype", "$isArray", "$isNumber", "$size", "$type",
		"$bitNot",
		"$allElementsTrue", "$anyElementTrue", "$arrayElemAt", "$concatArrays", "$first", "$last", "$in", "$indexOfArray",
		"$range", "$reverseArray", "$setDifference", "$setIntersection", "$setIsSubset", "$setUnion", "$slice",
		"$arrayToObject", "$mergeObjects", "$objectToArray", "$min", "$max",
		"$convert", "$toBool", "$toDate", "$toDecimal", "$toDouble", "$toInt", "$toLong", "$toObjectId", "$toString", "$toUUID",
		"$concat", "$indexOfBytes", "$indexOfCP", "$ltrim", "$rtrim", "$split", "$strcasecmp",
		"$strLenBytes", "$strLenCP", "$substr", "$substrBytes", "$substrCP", "$toLower", "$toUpper", "$trim",
		"$dateAdd", "$dateDiff", "$dateSubtract", "$dateTrunc",
		"$dateFromParts", "$dateFromString", "$dateToParts", "$dateToString",
		"$dayOfMonth", "$dayOfWeek", "$dayOfYear", "$hour", "$isoDayOfWeek", "$isoWeek", "$isoWeekYear",
		"$millisecond", "$minute", "$month", "$second", "$week", "$year",
		"$sum", "$avg", "$stdDevPop", "$stdDevSamp", "$tsIncrement", "$tsSecond":
		if constant {
			result, err := EvaluateExpressionPreservingMissing(folded, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			return constantReference(result), true, nil
		}
	}
	return folded, false, nil
}

// foldCond optimizes both branches in semantic order regardless of the
// order of fields in the object syntax. Only constant conditions select
// a branch here. Dynamic conditions keep runtime short-circuit evaluation.
func foldCond(c *cond) (any, bool, error) {
	args := [...]any{c.ifExpr, c.thenExpr, c.elseExpr}
	var static [3]bool
	for i, arg := range args {
		var err error
		args[i], static[i], err = foldConstantValue(arg)
		if err != nil {
			return nil, false, err
		}
	}
	if !static[0] {
		return must.NotFail(types.NewDocument("$cond", must.NotFail(types.NewArray(args[:]...)))), false, nil
	}
	v, err := EvaluateExpression(args[0], types.MakeDocument(0))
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
	result, err := EvaluateExpressionPreservingMissing(args[selected], types.MakeDocument(0))
	if err != nil {
		return nil, false, err
	}
	return constantReference(result), true, nil
}

// foldIfNull removes nullish constants and stops retaining operands after
// the first fixed fallback. Discarded children still have to parse and fold.
func foldIfNull(args []any) (any, bool, error) {
	for _, arg := range args {
		if err := validateUnfoldedExpression(arg); err != nil {
			return nil, false, err
		}
	}
	pending := types.MakeArray(len(args))
	resolved := false
	for i, arg := range args {
		folded, static, err := foldConstantValue(arg)
		if err != nil {
			return nil, false, err
		}
		if resolved {
			continue
		}
		if static {
			v, err := EvaluateExpressionPreservingMissing(folded, types.MakeDocument(0))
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
func foldLogicalOperands(name string, args []any) (any, bool, error) {
	decisive := name == "$or"
	resolved := !decisive
	pending := types.MakeArray(len(args))
	for _, arg := range args {
		folded, constant, err := foldConstantValue(arg)
		if err != nil {
			return nil, false, err
		}
		if !constant {
			pending.Append(folded)
			continue
		}
		value, err := EvaluateExpressionPreservingMissing(folded, types.MakeDocument(0))
		if err != nil {
			return nil, false, err
		}
		if IsTruthy(value) == decisive {
			resolved = decisive
		}
	}
	if pending.Len() == 0 || resolved == decisive {
		for _, arg := range args {
			if err := validateUnfoldedExpression(arg); err != nil {
				return nil, false, err
			}
		}
		return constantReference(resolved), true, nil
	}
	// Retain the logical operator even for one remaining operand so the
	// result is coerced to a boolean.
	return must.NotFail(types.NewDocument(name, pending)), false, nil
}

// validateUnfoldedExpression checks syntax without evaluating operands.
// It also preserves syntax errors in branches the optimizer removes.
func validateUnfoldedExpression(expr any) error {
	switch value := expr.(type) {
	case *types.Document:
		if IsOperator(value) {
			if _, err := NewOperator(value); err != nil {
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
			case "$function", "$dateFromString", "$dateToString", "$dateFromParts", "$dateToParts", "$dateTrunc", "$dateDiff", "$dateAdd", "$dateSubtract", "$getField", "$setField", "$unsetField", "$convert", "$cond", "$switch", "$literal", "$const", "$sortArray", "$let", "$map", "$filter", "$reduce", "$zip", "$trim", "$ltrim", "$rtrim", "$replaceOne", "$replaceAll",
				"$regexFind", "$regexFindAll", "$regexMatch":
				return nil
			}
		}
		for _, key := range value.Keys() {
			if err := validateUnfoldedExpression(must.NotFail(value.Get(key))); err != nil {
				return err
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if err := validateUnfoldedExpression(must.NotFail(value.Get(i))); err != nil {
				return err
			}
		}
	}
	return nil
}

// foldSetEquals validates every constant operand and prepares the first
// constant set as the comparison baseline.
func foldSetEquals(op *setEquals) (any, bool, error) {
	operands := types.MakeArray(len(op.args))
	prepared := false
	for i, operand := range op.args {
		folded, constant, err := foldConstantValue(operand)
		if err != nil {
			return nil, false, err
		}
		if constant {
			value, err := EvaluateExpressionPreservingMissing(folded, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			array, ok := value.(*types.Array)
			if !ok {
				return nil, false, setEqualsOperandError(5887502, i, value)
			}
			if !prepared {
				if op.cachedIndex != i || op.cached == nil {
					folded = preparedSetLiteral(array)
				}
				prepared = true
			}
		}
		operands.Append(folded)
	}
	return must.NotFail(types.NewDocument("$setEquals", operands)), false, nil
}

func prepareSetIsSubset(op *setIsSubset, operands *types.Array) error {
	if op.cachedRight != nil {
		return nil
	}
	right, constant, err := foldConstantValue(op.right)
	if err != nil || !constant {
		return err
	}
	value, err := EvaluateExpressionPreservingMissing(right, types.MakeDocument(0))
	if err != nil {
		return err
	}
	array, ok := value.(*types.Array)
	if !ok {
		return setIsSubsetOperandError(17311, "Second", value)
	}
	return operands.Set(1, preparedSetLiteral(array))
}

func preparedSetLiteral(array *types.Array) *types.Document {
	set := sortedSet(array.DeepCopy())
	set.Freeze()
	literal := constantLiteral(array)
	literal.SetAggregationSet(set)
	literal.Freeze()
	return literal
}

func foldConstantSwitch(op *switchOp) (any, bool, error) {
	fallback, fallbackConstant, err := foldConstantValue(op.defaultExpr)
	if err != nil {
		return nil, false, err
	}
	hasFallback := op.hasDefault
	branches := types.MakeArray(len(op.branches))
	for _, branch := range op.branches {
		condition, constant, err := foldConstantValue(branch.caseExpr)
		if err != nil {
			return nil, false, err
		}
		if constant {
			result, err := EvaluateExpression(condition, types.MakeDocument(0))
			if err != nil {
				return nil, false, err
			}
			if !IsTruthy(result) {
				continue
			}
		}

		then, static, err := foldConstantValue(branch.thenExpr)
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
