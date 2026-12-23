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
	"math"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// size represents `$size` operator.
type size struct {
	arg any
}

// newSize returns `$size` operator.
//
// It takes a single argument which must evaluate to an array; it returns the
// number of elements as an int32.
func newSize(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$size",
			fmt.Sprintf("Expression $size takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return &size{arg: args[0]}, nil
}

// Process implements Operator interface.
func (o *size) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *size) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := evaluateExpressionValue(ctx, o.arg, doc, true)
	if err != nil {
		return nil, err
	}

	// null is tolerated during the $project dry-run validation.
	if doc == nil && (v == nil || isNullValue(v)) {
		return types.Null, nil
	}

	arr, ok := v.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(17124, fmt.Sprintf("The argument to $size must be an array, but was of type: %s", setOperandType(v)), "$size")
	}

	return int32(arr.Len()), nil
}

// arrayElemAt represents `$arrayElemAt` operator.
type arrayElemAt struct {
	args []any
}

// newArrayElemAt returns `$arrayElemAt` operator.
//
// It takes two arguments: an array and an index. A negative index counts from
// the end of the array. An out-of-range index resolves to a missing value.
func newArrayElemAt(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$arrayElemAt",
			fmt.Sprintf("Expression $arrayElemAt takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &arrayElemAt{args: args}, nil
}

// Process implements Operator interface.
func (o *arrayElemAt) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *arrayElemAt) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	arrValue, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	idxValue, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(arrValue) || isNullValue(idxValue) {
		return types.Null, nil
	}

	arr, ok := arrValue.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(28689, fmt.Sprintf("$arrayElemAt's first argument must be an array, but is %s", handlerparams.AliasFromType(arrValue)), "$arrayElemAt")
	}

	idx, integral, ok := types.NumericInt64Ceiling(idxValue)
	if !ok || !integral || idx < math.MinInt32 || idx > math.MaxInt32 {
		n, numeric := PercentileNumericValue(idxValue)
		if !numeric {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(28690, fmt.Sprintf("$arrayElemAt's second argument must be a numeric value, but is %s", handlerparams.AliasFromType(idxValue)), "$arrayElemAt")
		}
		return nil, handlererrors.NewCommandErrorMsgWithArgument(28691, fmt.Sprintf("$arrayElemAt's second argument must be representable as a 32-bit integer: %s", expressionDiagnostic(n)), "$arrayElemAt")
	}

	length := int64(arr.Len())
	if idx < 0 {
		idx += length
	}

	if idx < 0 || idx >= length {
		return nil, nil
	}

	i, err := strconv.Atoi(strconv.FormatInt(idx, 10))
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return must.NotFail(arr.Get(i)), nil
}

// arrayEndpoint returns the first or last element of an array.
type arrayEndpoint struct {
	name string
	arg  any
}

func newArrayEndpoint(name string) func(...any) (Operator, error) {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(ErrArgsInvalidLen, name,
				fmt.Sprintf("Expression %s takes exactly 1 arguments. %d were passed in.", name, len(args)))
		}
		return &arrayEndpoint{name: name, arg: args[0]}, nil
	}
}

// Process implements Operator.
func (o *arrayEndpoint) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *arrayEndpoint) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	value, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(value) {
		return types.Null, nil
	}
	array, ok := value.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(28689),
			fmt.Sprintf("%s's argument must be an array, but is %s", o.name, handlerparams.AliasFromType(value)), o.name)
	}
	if array.Len() == 0 {
		return nil, nil
	}
	index := 0
	if o.name == "$last" {
		index = array.Len() - 1
	}
	return must.NotFail(array.Get(index)), nil
}

// concatArrays represents `$concatArrays` operator.
type concatArrays struct {
	args []any
}

// newConcatArrays returns `$concatArrays` operator.
//
// It concatenates its array arguments into a single array. If any argument
// resolves to Null, the result is Null.
func newConcatArrays(args ...any) (Operator, error) {
	return &concatArrays{args: args}, nil
}

// Process implements Operator interface.
func (o *concatArrays) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *concatArrays) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	res := types.MakeArray(0)

	for _, arg := range o.args {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := EvaluateExpressionContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}

		if isNullValue(v) {
			return types.Null, nil
		}

		arr, ok := v.(*types.Array)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(28664, fmt.Sprintf("$concatArrays only supports arrays, not %s", handlerparams.AliasFromType(v)), "$concatArrays")
		}

		if err = appendAll(ctx, res, arr); err != nil {
			return nil, err
		}
	}

	return res, nil
}

// isArray represents `$isArray` operator.
type isArray struct {
	arg any
}

// newIsArray returns `$isArray` operator.
//
// It takes a single argument and returns a boolean reporting whether it
// resolves to an array.
func newIsArray(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$isArray",
			fmt.Sprintf("Expression $isArray takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return &isArray{arg: args[0]}, nil
}

// Process implements Operator interface.
func (o *isArray) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *isArray) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	_, ok := v.(*types.Array)

	return ok, nil
}

// inArray represents the aggregation `$in` operator.
//
// Note: this is the aggregation-expression form `{$in: [value, arrayExpr]}`,
// which is different from the query `$in` operator.
type inArray struct {
	args []any
}

// newIn returns the aggregation `$in` operator.
func newIn(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$in",
			fmt.Sprintf("Expression $in takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &inArray{args: args}, nil
}

// Process implements Operator interface.
func (o *inArray) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *inArray) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	value, err := comparisonOperand(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	arrValue, err := EvaluateExpressionPreservingMissingContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	// null is tolerated during the $project dry-run validation.
	if doc == nil && (arrValue == nil || isNullValue(arrValue)) {
		return false, nil
	}

	arr, ok := arrValue.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(40081, fmt.Sprintf("$in requires an array as a second argument, found: %s", setOperandType(arrValue)), "$in")
	}

	index, err := findArrayValue(ctx, arr, value, 0, arr.Len())
	return index >= 0, err
}

// findArrayValue bypasses cached binary ordering for locale comparisons.
func findArrayValue(ctx context.Context, arr *types.Array, value any, start, end int) (int, error) {
	locale := aggregations.ReadCollation(ctx)
	if locale == nil {
		return arr.FindEqualForAggregationContext(ctx, value, start, end)
	}
	key := locale.Key(value)
	for i := start; i < end; i++ {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		if types.CompareForAggregation(key, locale.Key(must.NotFail(arr.Get(i)))) == types.Equal {
			return i, nil
		}
	}
	return -1, nil
}

// reverseArray represents `$reverseArray` operator.
type reverseArray struct {
	arg any
}

// newReverseArray returns `$reverseArray` operator.
func newReverseArray(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$reverseArray",
			fmt.Sprintf("Expression $reverseArray takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return &reverseArray{arg: args[0]}, nil
}

// Process implements Operator interface.
func (o *reverseArray) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *reverseArray) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(v) {
		return types.Null, nil
	}

	arr, ok := v.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(34435, fmt.Sprintf("The argument to $reverseArray must be an array, but was of type: %s", handlerparams.AliasFromType(v)), "$reverseArray")
	}

	res := types.MakeArray(arr.Len())

	for i := arr.Len() - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res.Append(must.NotFail(arr.Get(i)))
	}

	return res, nil
}

// sliceArray represents `$slice` operator.
type sliceArray struct {
	args []any
}

// newSlice returns `$slice` operator.
//
// The specification is `[array, n]` or `[array, position, n]`.
func newSlice(args ...any) (Operator, error) {
	if len(args) != 2 && len(args) != 3 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidArg,
			fmt.Sprintf("Expression $slice takes at least 2 arguments, and at most 3, but %d were passed in.", len(args)), "$slice")
	}

	return &sliceArray{args: args}, nil
}

// Process implements Operator interface.
func (o *sliceArray) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *sliceArray) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	arrValue, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	// Evaluate both leading operands before null propagation or type checks.
	second, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(arrValue) || isNullValue(second) {
		return types.Null, nil
	}
	arr, ok := arrValue.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(28724, fmt.Sprintf("First argument to $slice must be an array, but is of type: %s", handlerparams.AliasFromType(arrValue)), "$slice")
	}
	n, err := sliceInteger(second, false)
	if err != nil {
		return nil, err
	}
	length := int64(arr.Len())
	start, end := int64(0), length
	if len(o.args) == 2 {
		if n < 0 {
			start = max(length+n, 0)
		} else {
			end = min(n, length)
		}
	} else {
		third, err := EvaluateExpressionContext(ctx, o.args[2], doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(third) {
			return types.Null, nil
		}
		count, err := sliceInteger(third, true)
		if err != nil {
			return nil, err
		}
		if count <= 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(28729, fmt.Sprintf("Third argument to $slice must be positive: %d", count), "$slice")
		}
		if n < 0 {
			start = max(length+n, 0)
		} else {
			start = min(n, length)
		}
		end = start + min(count, length-start)
	}
	res := types.MakeArray(int(end - start))
	for i := start; i < end; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res.Append(must.NotFail(arr.Get(int(i))))
	}
	return res, nil
}

// sliceInteger checks the BSON value before converting it for diagnostics.
// Converting Decimal128 to double first can hide a fractional part.
func sliceInteger(value any, third bool) (int64, error) {
	n, integral, ok := types.NumericInt64Ceiling(value)
	if ok && integral && n >= math.MinInt32 && n <= math.MaxInt32 {
		return n, nil
	}
	code, name, expected := handlererrors.ErrorCode(28725), "Second", "a numeric value"
	if third {
		code, name, expected = 28727, "Third", "numeric"
	}
	number, numeric := PercentileNumericValue(value)
	if !numeric {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(code, fmt.Sprintf("%s argument to $slice must be %s, but is of type: %s", name, expected, handlerparams.AliasFromType(value)), "$slice")
	}
	display := expressionDiagnostic(number)
	return 0, handlererrors.NewCommandErrorMsgWithArgument(code+1, fmt.Sprintf("%s argument to $slice can't be represented as a 32-bit integer: %s", name, display), "$slice")
}

// rangeOp represents `$range` operator.
type rangeOp struct {
	args []any
}

// newRange returns `$range` operator.
//
// The specification is `[start, end, step?]`; it returns an array of int32
// values. The default step is 1, and a step of 0 is an error.
func newRange(args ...any) (Operator, error) {
	if len(args) != 2 && len(args) != 3 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$range",
			fmt.Sprintf("Expression $range takes at least 2 arguments, and at most 3, but %d were passed in.", len(args)),
		)
	}

	return &rangeOp{args: args}, nil
}

// Process implements Operator interface.
func (o *rangeOp) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *rangeOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	// Evaluate both endpoints before checking either value. The optional
	// step is evaluated only after both endpoints have passed validation.
	startValue, err := EvaluateExpressionPreservingMissingContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}
	endValue, err := EvaluateExpressionPreservingMissingContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}
	start, err := rangeInteger(startValue, 0)
	if err != nil {
		return nil, err
	}

	end, err := rangeInteger(endValue, 1)
	if err != nil {
		return nil, err
	}

	step := int64(1)

	if len(o.args) == 3 {
		stepValue, err := EvaluateExpressionPreservingMissingContext(ctx, o.args[2], doc)
		if err != nil {
			return nil, err
		}
		step, err = rangeInteger(stepValue, 2)
		if err != nil {
			return nil, err
		}
	}

	if step == 0 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(34449, "$range requires a non-zero step value", "$range")
	}

	// MongoDB estimates the memory requirement before allocating the array.
	// The estimate includes one value for an exact end boundary.
	const memoryLimit = 100 * 1024 * 1024
	estimatedCount := max(int64(0), (end-start)/step+1)
	estimatedBytes := 24 + 16*estimatedCount
	if estimatedBytes >= memoryLimit {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrExceededMemoryLimit,
			fmt.Sprintf("$range would use too much memory (%d bytes) and cannot spill to disk. Memory limit: %d bytes",
				estimatedBytes, memoryLimit), "$range")
	}

	count := int64(0)
	if step > 0 && start < end {
		count = (end-start-1)/step + 1
	} else if step < 0 && start > end {
		count = (start-end-1)/(-step) + 1
	}
	res := types.MakeArray(int(count))
	for i := int64(0); i < count; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := checkedInt32(start + i*step)
		if err != nil {
			return nil, err
		}
		res.Append(v)
	}

	return res, nil
}

// checkedInt32 narrows a query-provided integer only after checking the exact
// BSON int32 range. Keeping the check beside the conversion also makes the
// trust boundary explicit to static analysis.
func checkedInt32(v int64) (int32, error) {
	if v < math.MinInt32 || v > math.MaxInt32 {
		return 0, newOperatorError(ErrArgsInvalidLen, "$range", "$range result is outside the 32-bit integer range")
	}

	return int32(v), nil
}

func rangeInteger(v any, pos int) (int64, error) {
	n, integral, ok := types.NumericInt64Ceiling(v)
	if ok && integral && n >= math.MinInt32 && n <= math.MaxInt32 {
		return n, nil
	}
	name := [...]string{"starting", "ending", "step"}[pos]
	code := handlererrors.ErrorCode(34443 + 2*pos)
	if _, decimal := v.(types.Decimal128); !decimal && !numberValue(v) {
		space := " "
		if pos == 2 {
			space = ""
		}
		return 0, handlererrors.NewCommandErrorMsgWithArgument(code, fmt.Sprintf("$range requires a numeric %s value, found value of type:%s%s", name, space, setOperandType(v)), "$range")
	}
	article := "a"
	if pos == 1 {
		article = "an"
	}
	return 0, handlererrors.NewCommandErrorMsgWithArgument(code+1, fmt.Sprintf("$range requires %s %s value that can be represented as a 32-bit integer, found value: %s", article, name, expressionDiagnostic(v)), "$range")
}

// indexOfArray represents `$indexOfArray` operator.
type indexOfArray struct {
	args []any
}

// newIndexOfArray returns `$indexOfArray` operator.
//
// The specification is `[array, search, start?, end?]`; it returns the index of
// the first matching element, or -1.
func newIndexOfArray(args ...any) (Operator, error) {
	if len(args) < 2 || len(args) > 4 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$indexOfArray",
			fmt.Sprintf("Expression $indexOfArray takes at least 2 arguments, and at most 4, but %d were passed in.", len(args)),
		)
	}

	return &indexOfArray{args: args}, nil
}

// Process implements Operator interface.
func (o *indexOfArray) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *indexOfArray) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	arrValue, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(arrValue) {
		return types.Null, nil
	}

	arr, ok := arrValue.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOfArrayRequiresArray,
			fmt.Sprintf("$indexOfArray requires an array as a first argument, found: %s", handlerparams.AliasFromType(arrValue)),
			"$indexOfArray")
	}

	start, end := 0, arr.Len()
	if len(o.args) >= 3 {
		start, err = indexOfBound(ctx, o.args[2], doc, "$indexOfArray", "starting index")
		if err != nil {
			return nil, err
		}
	}
	if len(o.args) == 4 {
		end, err = indexOfBound(ctx, o.args[3], doc, "$indexOfArray", "ending index")
		if err != nil {
			return nil, err
		}
		end = min(end, arr.Len())
	}

	search, err := comparisonOperand(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	index, err := findArrayValue(ctx, arr, search, start, end)
	if err != nil {
		return nil, err
	}
	return aggregationIndex(index), nil
}

func indexOfBound(ctx context.Context, arg any, doc *types.Document, operator, name string) (int, error) {
	v, err := EvaluateExpressionPreservingMissingContext(ctx, arg, doc)
	if err != nil {
		return 0, err
	}

	n, ok := exactConvertInt32(v)
	if !ok {
		// MongoDB 8 omits the space before "requires" in error 40096.
		alias := "missing"
		if v != nil {
			alias = handlerparams.AliasFromType(v)
		}
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOfArrayIntegralBound,
			fmt.Sprintf("%srequires an integral %s, found a value of type: %s, with value: %s", operator, name, alias, expressionDiagnostic(v)),
			operator)
	}
	if n < 0 {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexOfArrayNegativeBound,
			fmt.Sprintf("%s requires a nonnegative %s, found: %s", operator, name, expressionDiagnostic(v)), operator)
	}
	return int(n), nil
}

// arrayToObject represents `$arrayToObject` operator.
type arrayToObject struct {
	arg any
}

// newArrayToObject returns `$arrayToObject` operator.
//
// It takes an array of `{k, v}` documents OR an array of two-element `[k, v]`
// arrays and returns the corresponding document. It is the inverse of
// `$objectToArray`.
func newArrayToObject(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$arrayToObject",
			fmt.Sprintf("Expression $arrayToObject takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return &arrayToObject{arg: args[0]}, nil
}

// Process implements Operator interface.
func (o *arrayToObject) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *arrayToObject) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(v) {
		return types.Null, nil
	}

	arr, ok := v.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(40386, fmt.Sprintf("$arrayToObject requires an array input, found: %s", handlerparams.AliasFromType(v)), "$arrayToObject")
	}

	res := new(types.Document)
	if arr.Len() == 0 {
		return res, nil
	}

	// The first element selects a single representation for this input.
	// Keep this choice local because the next document may use the other form.
	first := must.NotFail(arr.Get(0))
	var readPair func(any) (string, any, error)
	var nulCode handlererrors.ErrorCode
	switch first.(type) {
	case *types.Array:
		readPair, nulCode = arrayPair, 4940400
	case *types.Document:
		readPair, nulCode = objectPair, 4940401
	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(40398, "Unrecognised input type format for $arrayToObject: "+handlerparams.AliasFromType(first), "$arrayToObject")
	}
	for i := range arr.Len() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, value, err := readPair(must.NotFail(arr.Get(i)))
		if err != nil {
			return nil, err
		}
		if strings.IndexByte(key, 0) >= 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(nulCode, "Key field cannot contain an embedded null byte", "$arrayToObject")
		}
		res.Set(key, value)
	}
	return res, nil
}

func pairError(code handlererrors.ErrorCode, msg string) (string, any, error) {
	return "", nil, handlererrors.NewCommandErrorMsgWithArgument(code, "$arrayToObject requires "+msg, "$arrayToObject")
}

// Preserve MongoDB’s exact wording in the nested validation exception.
const inconsistentPair = "a consistent input format. Elements mustall be arrays or all be objects. "

func arrayPair(elem any) (string, any, error) {
	pair, ok := elem.(*types.Array)
	if !ok {
		return pairError(40396, inconsistentPair+"Array was detected, now found: "+handlerparams.AliasFromType(elem))
	}
	if pair.Len() != 2 {
		return pairError(40397, fmt.Sprintf("an array of size 2 arrays,found array of size: %d", pair.Len()))
	}
	raw := must.NotFail(pair.Get(0))
	key, ok := raw.(string)
	if !ok {
		return pairError(40395, "an array of key-value pairs, where the key must be of type string. Found key type: "+handlerparams.AliasFromType(raw))
	}
	return key, must.NotFail(pair.Get(1)), nil
}

func objectPair(elem any) (string, any, error) {
	pair, ok := elem.(*types.Document)
	if !ok {
		return pairError(40391, inconsistentPair+"Object was detected, now found: "+handlerparams.AliasFromType(elem))
	}
	if pair.Len() != 2 {
		return pairError(40392, fmt.Sprintf("an object keys of 'k' and 'v'. Found incorrect number of keys:%d", pair.Len()))
	}
	if !pair.Has("k") || !pair.Has("v") {
		return pairError(40393, "an object with keys 'k' and 'v'. Missing either or both keys from: "+expressionDiagnostic(pair))
	}
	raw := must.NotFail(pair.Get("k"))
	key, ok := raw.(string)
	if !ok {
		return pairError(40394, "an object with keys 'k' and 'v', where the value of 'k' must be of type string. Found type: "+handlerparams.AliasFromType(raw))
	}
	return key, must.NotFail(pair.Get("v")), nil
}

// zip combines arrays by index, optionally padding shorter inputs.
type zip struct {
	inputs     *types.Array
	defaults   *types.Array
	useLongest bool
}

// newZip parses the option document and validates its shape before reading any rows.
func newZip(args ...any) (Operator, error) {
	return parseZip(args[0], nil)
}

func parseZip(arg any, validateOperand func(any) error) (Operator, error) {
	spec, ok := arg.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipSpecType, "$zip only supports an object as an argument")
	}

	z := new(zip)
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		switch key {
		case "inputs":
			z.inputs, ok = value.(*types.Array)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipInputsType, "inputs must be an array of expressions")
			}
			if validateOperand != nil {
				if err := validateOperand(z.inputs); err != nil {
					return nil, err
				}
			}
		case "defaults":
			z.defaults, ok = value.(*types.Array)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipDefaultsType, "defaults must be an array of expressions")
			}
			if validateOperand != nil {
				if err := validateOperand(z.defaults); err != nil {
					return nil, err
				}
			}
		case "useLongestLength":
			z.useLongest, ok = value.(bool)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipLongestType, "useLongestLength must be a bool")
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipUnknownOption, fmt.Sprintf("$zip found an unknown argument: %s", key))
		}
	}
	if z.inputs == nil || z.inputs.Len() == 0 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipNoInputs, "$zip requires at least one input array")
	}
	if z.defaults != nil && z.defaults.Len() != 0 {
		if !z.useLongest {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipPaddingRequired, "cannot specify defaults unless useLongestLength is true")
		}
		if z.defaults.Len() != z.inputs.Len() {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipDefaultCount, "defaults and inputs must have the same length")
		}
	}

	return z, nil
}

// Process implements Operator interface.
func (o *zip) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *zip) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	arrays := make([]*types.Array, o.inputs.Len())
	minLen, maxLen := 0, 0
	for i := range arrays {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		elem, err := EvaluateExpressionContext(ctx, must.NotFail(o.inputs.Get(i)), doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(elem) {
			return types.Null, nil
		}
		arr, ok := elem.(*types.Array)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrZipInputType,
				fmt.Sprintf("$zip found a non-array expression in input: %s", expressionDiagnostic(elem)))
		}

		arrays[i] = arr
		if i == 0 || arr.Len() < minLen {
			minLen = arr.Len()
		}
		maxLen = max(maxLen, arr.Len())
	}

	outLen := minLen
	if o.useLongest {
		outLen = maxLen
	}

	var defaults []any
	if outLen > minLen && o.defaults != nil && o.defaults.Len() != 0 {
		defaults = make([]any, len(arrays))
		for i := range defaults {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value, err := EvaluateExpressionContext(ctx, must.NotFail(o.defaults.Get(i)), doc)
			if err != nil {
				return nil, err
			}
			defaults[i] = value
		}
	}

	res := types.MakeArray(outLen)
	for i := 0; i < outLen; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row := types.MakeArray(len(arrays))
		for j, arr := range arrays {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			switch {
			case i < arr.Len():
				row.Append(must.NotFail(arr.Get(i)))
			case defaults != nil:
				row.Append(defaults[j])
			default:
				row.Append(types.Null)
			}
		}
		res.Append(row)
	}

	return res, nil
}

// appendAll appends every element of src to dst.
func appendAll(ctx context.Context, dst, src *types.Array) error {
	iter := src.Iterator()
	defer iter.Close()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, elem, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return lazyerrors.Error(err)
		}

		dst.Append(elem)
	}

	return nil
}

// check interfaces
var (
	_ Operator = (*size)(nil)
	_ Operator = (*arrayElemAt)(nil)
	_ Operator = (*concatArrays)(nil)
	_ Operator = (*isArray)(nil)
	_ Operator = (*inArray)(nil)
	_ Operator = (*reverseArray)(nil)
	_ Operator = (*sliceArray)(nil)
	_ Operator = (*rangeOp)(nil)
	_ Operator = (*indexOfArray)(nil)
	_ Operator = (*arrayToObject)(nil)
	_ Operator = (*zip)(nil)
)
