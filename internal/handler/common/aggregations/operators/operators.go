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

// Package operators provides aggregation operators.
// Operators are used in aggregation stages to filter and model data.
// This package contains all operators apart from the accumulation operators,
// which are stored and described in accumulators package.
//
// Accumulators that can be used outside of accumulation with different behaviour (like `$sum`),
// should be stored in both operators and accumulators packages.
package operators

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/vector"
)

// aggregationIndex returns the smallest BSON integer type that can represent a
// native collection/string index without narrowing it. Real BSON documents are
// far below MaxInt32, but the int64 fallback keeps the conversion correct even
// for synthetic values on 64-bit hosts.
func aggregationIndex(index int) any {
	text := strconv.Itoa(index)
	if value, err := strconv.ParseInt(text, 10, 32); err == nil {
		return int32(value)
	}

	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		panic(err)
	}

	return value
}

// newOperatorFunc is a type for a function that creates a standard aggregation operator.
//
// By standard aggregation operator we mean any operator that is not accumulator.
// While accumulators perform operations on multiple documents
// (for example `$count` can count documents in each `$group` group),
// standard operators perform operations on a single document.
// It takes the arguments extracted from the document, and not the
// whole array/document.
type newOperatorFunc func(args ...any) (Operator, error)

// Operator is a common interface for standard aggregation operators.
type Operator interface {
	// Process document and returns the result of applying operator.
	Process(in *types.Document) (any, error)
}

// IsOperator returns true if provided document should be
// treated as operator document.
func IsOperator(doc *types.Document) bool {
	iter := doc.Iterator()
	defer iter.Close()

	for {
		key, _, err := iter.Next()
		if err != nil {
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			return false
		}

		if strings.HasPrefix(key, "$") {
			return true
		}
	}

	return false
}

// NewOperator returns operator from provided document.
// The document should look like: `{<$operator>: <operator-value>}`.
//
// Before calling NewOperator on document it's recommended to validate
// document before by using IsOperator on it.
func NewOperator(doc *types.Document) (Operator, error) {
	return newOperatorContext(context.Background(), doc)
}

func newOperatorContext(ctx context.Context, doc *types.Document) (Operator, error) {
	validate := func(expr any) error { return validateUnfoldedExpression(ctx, expr) }

	if doc.Len() == 0 {
		return nil, lazyerrors.New(
			"The operator field is empty",
		)
	}

	if doc.Len() > 1 {
		return nil, newOperatorError(
			ErrTooManyFields,
			doc.Command(),
			"The operator field specifies more than one operator",
		)
	}

	operator := doc.Command()

	newOperator, supported := Operators[operator]
	_, unsupported := unsupportedOperators[operator]

	expr := must.NotFail(doc.Get(operator))

	if isDateExtraction(operator) {
		spec, err := parseDateExtraction(operator, expr)
		if err != nil {
			return nil, err
		}
		return newOperator(spec)
	}
	// These operators consume the raw operand, including arrays.
	switch operator {
	case "$function":
		return parseFunction(validate, expr)
	case "$dateFromString":
		return parseDateFromString(expr, validate)
	case "$dateToString":
		return parseDateToString(expr, validate)
	case "$dateToParts":
		return parseDateToParts(expr, validate)
	case "$dateFromParts":
		return parseDateFromParts(expr, validate)
	case "$dateTrunc":
		return parseDateTrunc(expr, validate)
	case "$dateDiff":
		return parseDateDiff(expr, validate)
	case "$dateAdd":
		return newDateArith(operator, 1, validate)(expr)
	case "$dateSubtract":
		return newDateArith(operator, -1, validate)(expr)
	case "$convert":
		return parseConvert(expr, validate)
	case "$cond":
		return parseCond(expr, validate)
	case "$sortArray":
		return parseSortArray(expr, validate)
	case "$let":
		return parseLet(expr, validate)
	case "$map":
		return parseMap(expr, validate)
	case "$filter":
		return parseFilter(expr, validate)
	case "$reduce":
		return parseReduce(expr, validate)
	case "$zip":
		return parseZip(expr, validate)
	case "$firstN", "$lastN", "$minN", "$maxN":
		return newArraySelection(validate, operator)(expr)
	case "$hash", "$hexHash":
		return newHashExpression(operator, validate)(expr)
	case "$serializeEJSON", "$deserializeEJSON":
		return newEJSONExpression(operator, validate)(expr)
	case "$regexMatch", "$regexFind", "$regexFindAll":
		return newRegexExpression(operator, validate)(expr)
	case "$trim", "$ltrim", "$rtrim":
		return newTrimOp(operator, operator != "$rtrim", operator != "$ltrim", validate)(expr)
	case "$replaceOne", "$replaceAll":
		return newReplaceOp(operator, operator == "$replaceAll", validate)(expr)
	case "$getField":
		return parseGetField(expr, validate)
	case "$setField", "$unsetField":
		return parseSetField(operator, expr, validate)
	case "$switch":
		return parseSwitch(expr, validate)
	case "$similarityCosine", "$similarityDotProduct", "$similarityEuclidean", "$literal", "$const", "$rand", "$createObjectId", "$sigmoid", "$median", "$percentile", "$top", "$bottom", "$topN", "$bottomN":
		return newOperator(expr)
	}

	var args []any

	if arr, ok := expr.(*types.Array); ok {
		iter := arr.Iterator()
		defer iter.Close()

		for {
			_, v, err := iter.Next()

			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			args = append(args, v)
		}
	} else {
		args = append(args, expr)
	}

	switch {
	case supported:
		return newOperator(args...)
	case unsupported:
		return nil, newOperatorError(
			ErrNotImplemented,
			operator,
			fmt.Sprintf("The operator %s is not implemented yet", operator),
		)
	default:
		return nil, newOperatorError(
			ErrInvalidExpression,
			operator,
			fmt.Sprintf("Unrecognized expression %s", quoteDiagnostic(operator)),
		)
	}
}

// expressionDiagnostic uses aggregation Value formatting in execution
// errors, including the exception embedded in document validation failures.
func expressionDiagnostic(value any) string {
	if value == nil {
		return "MISSING"
	}
	var out strings.Builder
	writeExpressionDiagnostic(&out, value)
	return out.String()
}

func writeExpressionDiagnostic(out *strings.Builder, value any) {
	switch v := value.(type) {
	case *types.Document:
		out.WriteByte('{')
		iter := v.Iterator()
		defer iter.Close()
		for i := range v.Len() {
			k, child, err := iter.Next()
			must.NoError(err)
			if i > 0 {
				out.WriteString(", ")
			}
			out.WriteString(k)
			out.WriteString(": ")
			writeExpressionDiagnostic(out, child)
		}
		out.WriteByte('}')
	case *types.Array:
		out.WriteByte('[')
		for i := range v.Len() {
			if i > 0 {
				out.WriteString(", ")
			}
			writeExpressionDiagnostic(out, must.NotFail(v.Get(i)))
		}
		out.WriteByte(']')
	case types.CodeWithScope:
		fmt.Fprintf(out, "CodeWScope(%q, ", v.Code)
		writeScopeValue(out, v.Scope, true)
		out.WriteByte(')')
	case types.Binary:
		out.WriteString(binaryDiagnostic(v))
	case types.ObjectID:
		fmt.Fprintf(out, "%x", v[:])
	case types.MinKeyType:
		out.WriteString("MinKey")
	case types.MaxKeyType:
		out.WriteString("MaxKey")
	case float64, types.Decimal128, time.Time:
		out.WriteString(must.NotFail(coerceExpressionString(v)))
	default:
		out.WriteString(types.FormatAnyValue(v))
	}
}

// quoteDiagnostic keeps MongoDB's single quotes around values in error messages.
func quoteDiagnostic(value string) string {
	quoted := strconv.Quote(value)
	return "'" + strings.ReplaceAll(quoted[1:len(quoted)-1], "'", "\\'") + "'"
}

// Operators maps all standard aggregation operators.
var Operators = map[string]newOperatorFunc{
	"$similarityCosine":     newSimilarity("$similarityCosine", vector.Cosine, normalizedDotScore),
	"$similarityDotProduct": newSimilarity("$similarityDotProduct", vector.DotProduct, normalizedDotScore),
	"$similarityEuclidean":  newSimilarity("$similarityEuclidean", vector.Euclidean, normalizedEuclideanScore),

	// sorted alphabetically
	"$abs":              newAbs,
	"$acos":             newAcos,
	"$acosh":            newAcosh,
	"$add":              newAdd,
	"$allElementsTrue":  newAllElementsTrue,
	"$and":              newAnd,
	"$anyElementTrue":   newAnyElementTrue,
	"$arrayElemAt":      newArrayElemAt,
	"$arrayToObject":    newArrayToObject,
	"$asin":             newAsin,
	"$asinh":            newAsinh,
	"$atan":             newAtan,
	"$atan2":            newAtan2,
	"$atanh":            newAtanh,
	"$avg":              newAvg,
	"$binarySize":       newBinarySize,
	"$bitAnd":           newBitwise("$bitAnd", -1, func(a, b int64) int64 { return a & b }),
	"$bitNot":           newBitNot,
	"$bitOr":            newBitwise("$bitOr", 0, func(a, b int64) int64 { return a | b }),
	"$bitXor":           newBitwise("$bitXor", 0, func(a, b int64) int64 { return a ^ b }),
	"$bottom":           newArrayRank("$bottom"),
	"$bottomN":          newArrayRank("$bottomN"),
	"$bsonSize":         newBsonSize,
	"$ceil":             newCeil,
	"$cmp":              newCmp,
	"$concat":           newConcat,
	"$concatArrays":     newConcatArrays,
	"$cond":             newCond,
	"$const":            newLiteral,
	"$convert":          newConvert,
	"$cos":              newCos,
	"$cosh":             newCosh,
	"$createObjectId":   newCreateObjectID,
	"$dateAdd":          newDateAdd,
	"$dateDiff":         newDateDiff,
	"$dateFromParts":    newDateFromParts,
	"$dateFromString":   newDateFromString,
	"$dateSubtract":     newDateSubtract,
	"$dateToParts":      newDateToParts,
	"$dateToString":     newDateToString,
	"$dateTrunc":        newDateTrunc,
	"$dayOfMonth":       newDayOfMonth,
	"$dayOfWeek":        newDayOfWeek,
	"$dayOfYear":        newDayOfYear,
	"$degreesToRadians": newDegreesToRadians,
	"$deserializeEJSON": newEJSONExpression("$deserializeEJSON", nil),
	"$divide":           newDivide,
	"$eq":               newEq,
	"$exp":              newExp,
	"$filter":           newFilter,
	"$first":            newArrayEndpoint("$first"),
	"$firstN":           newArraySelection(nil, "$firstN"),
	"$floor":            newFloor,
	"$function":         newFunction,
	"$getField":         newGetField,
	"$gt":               newGt,
	"$gte":              newGte,
	"$hour":             newHour,
	"$hash":             newHashExpression("$hash", nil),
	"$hexHash":          newHashExpression("$hexHash", nil),
	"$ifNull":           newIfNull,
	"$in":               newIn,
	"$indexOfArray":     newIndexOfArray,
	"$indexOfBytes":     newIndexOfBytes,
	"$indexOfCP":        newIndexOfCP,
	"$isArray":          newIsArray,
	"$isNumber":         newIsNumber,
	"$isoDayOfWeek":     newIsoDayOfWeek,
	"$isoWeek":          newIsoWeek,
	"$isoWeekYear":      newIsoWeekYear,
	"$last":             newArrayEndpoint("$last"),
	"$lastN":            newArraySelection(nil, "$lastN"),
	"$let":              newLet,
	"$literal":          newLiteral,
	"$ln":               newLn,
	"$log":              newLog,
	"$log10":            newLog10,
	"$lt":               newLt,
	"$lte":              newLte,
	"$ltrim":            newLtrim,
	"$map":              newMap,
	"$max":              newMax,
	"$maxN":             newArraySelection(nil, "$maxN"),
	"$median":           newPercentile("$median"),
	"$mergeObjects":     newMergeObjects,
	"$meta":             newMeta,
	"$millisecond":      newMillisecond,
	"$min":              newMin,
	"$minN":             newArraySelection(nil, "$minN"),
	"$minute":           newMinute,
	"$mod":              newMod,
	"$month":            newMonth,
	"$multiply":         newMultiply,
	"$ne":               newNe,
	"$not":              newNot,
	"$objectToArray":    newObjectToArray,
	"$or":               newOr,
	"$percentile":       newPercentile("$percentile"),
	"$pow":              newPow,
	"$radiansToDegrees": newRadiansToDegrees,
	"$rand":             newRand,
	"$range":            newRange,
	"$reduce":           newReduce,
	"$regexFind":        newRegexExpression("$regexFind", nil),
	"$regexFindAll":     newRegexExpression("$regexFindAll", nil),
	"$regexMatch":       newRegexExpression("$regexMatch", nil),
	"$replaceAll":       newReplaceAll,
	"$replaceOne":       newReplaceOne,
	"$reverseArray":     newReverseArray,
	"$round":            newRound,
	"$rtrim":            newRtrim,
	"$second":           newSecond,
	"$serializeEJSON":   newEJSONExpression("$serializeEJSON", nil),
	"$setDifference":    newSetDifference,
	"$setEquals":        newSetEquals,
	"$setIntersection":  newSetIntersection,
	"$setIsSubset":      newSetIsSubset,
	"$setField":         newSetField,
	"$setUnion":         newSetUnion,
	"$sigmoid":          newSigmoid,
	"$sin":              newSin,
	"$sinh":             newSinh,
	"$size":             newSize,
	"$slice":            newSlice,
	"$sortArray":        newSortArray,
	"$split":            newSplit,
	"$sqrt":             newSqrt,
	"$strcasecmp":       newStrcasecmp,
	"$stdDevPop":        newNumericSummary("$stdDevPop"),
	"$stdDevSamp":       newNumericSummary("$stdDevSamp"),
	"$strLenBytes":      newStrLenBytes,
	"$strLenCP":         newStrLenCP,
	"$substr":           newSubstr,
	"$substrBytes":      newSubstrBytesOp,
	"$substrCP":         newSubstrCP,
	"$subtract":         newSubtract,
	"$subtype":          newSubtype,
	"$sum":              newSum,
	"$switch":           newSwitch,
	"$tan":              newTan,
	"$tanh":             newTanh,
	"$toBool":           newToBool,
	"$toDate":           newToDate,
	"$toDecimal":        newToDecimal,
	"$toDouble":         newToDouble,
	"$toHashedIndexKey": newToHashedIndexKey,
	"$toInt":            newToInt,
	"$toLong":           newToLong,
	"$toLower":          newToLower,
	"$toObjectId":       newToObjectID,
	"$top":              newArrayRank("$top"),
	"$topN":             newArrayRank("$topN"),
	"$toString":         newToString,
	"$toUpper":          newToUpper,
	"$toUUID":           newToUUID,
	"$trim":             newTrim,
	"$trunc":            newTrunc,
	"$tsIncrement":      newTimestampPart("$tsIncrement"),
	"$tsSecond":         newTimestampPart("$tsSecond"),
	"$type":             newType,
	"$unsetField":       newUnsetField,
	"$week":             newWeek,
	"$year":             newYear,
	"$zip":              newZip,
	// please keep sorted alphabetically
}

// unsupportedOperators maps all unsupported yet operators.
var unsupportedOperators = map[string]struct{}{
	// sorted alphabetically
	"$covariancePop":  {},
	"$covarianceSamp": {},
	"$denseRank":      {},
	"$derivative":     {},
	"$documentNumber": {},
	"$expMovingAvg":   {},
	"$integral":       {},
	"$linearFill":     {},
	"$locf":           {},
	"$rank":           {},
	"$shift":          {},
	// please keep sorted alphabetically
}
