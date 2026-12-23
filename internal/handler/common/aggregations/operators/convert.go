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
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// isoDateLayout is the layout used to format dates converted to strings and is
// the primary layout accepted when parsing a string into a date. It matches the
// MongoDB `%Y-%m-%dT%H:%M:%S.%LZ` representation.
const isoDateLayout = "2006-01-02T15:04:05.000Z07:00"

// convertError returns a MongoDB-style conversion failure error.
func convertError(msg string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(
		conversionFailure,
		msg,
		"$convert",
	)
}

// toStringValueConv returns the string form of a BSON value, matching the
// MongoDB `$toString` conversion rules. The caller handles null and missing.
func toStringValueConv(v any) (any, error) {
	switch v := v.(type) {
	case string:
		return v, nil
	case int32:
		return strconv.FormatInt(int64(v), 10), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64), nil
	case bool:
		return strconv.FormatBool(v), nil
	case time.Time:
		return v.UTC().Format(isoDateLayout), nil
	case types.Decimal128:
		return v.String(), nil
	case types.Binary:
		return decodeBinary(v, "auto")
	case types.ObjectID:
		return hex.EncodeToString(v[:]), nil
	case *types.Array, *types.Document:
		return convertCompositeString(v)
	case types.Regex:
		return fmt.Sprintf("/%s/%s", v.Pattern, v.Options), nil
	case types.Timestamp:
		return fmt.Sprintf("Timestamp(%d, %d)", v.Time().Unix(), v.Increment()), nil
	case types.MinKeyType, types.MaxKeyType, types.Symbol, types.JavaScript, types.CodeWithScope, types.DBPointer:
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure,
			fmt.Sprintf("Unsupported conversion from %s to string", handlerparams.AliasFromType(v)))
	default:
		return nil, convertError(fmt.Sprintf("Unsupported conversion from %s to string", handlerparams.AliasFromType(v)))
	}
}

// Preserve diagnostic escaping even where MongoDB omits the enclosing quotes.
func unquotedDiagnostic(input string) string {
	quoted := quoteDiagnostic(input)
	return quoted[1 : len(quoted)-1]
}

func numberParseError(input, reason string) error {
	if strings.HasPrefix(input, "0x") {
		return convertError("Illegal hexadecimal input in $convert with no onError value: " + unquotedDiagnostic(input))
	}
	return convertError(fmt.Sprintf("Failed to parse number %s in $convert with no onError value: %s", quoteDiagnostic(input), reason))
}

// MongoDB parses the unsigned magnitude before checking the target
// width. A trailing character can therefore precede an int32 overflow.
func parseIntegerString(input string, bits int) (int64, error) {
	n, err := strconv.ParseInt(input, 10, bits)
	if err == nil {
		return n, nil
	}
	digits := input
	if len(digits) > 0 && (digits[0] == '+' || digits[0] == '-') {
		digits = digits[1:]
	}
	if digits == "" {
		return 0, numberParseError(input, "No digits")
	}
	_, err = strconv.ParseUint(digits, 10, 64)
	if err == nil || errors.Is(err, strconv.ErrRange) {
		return 0, numberParseError(input, "Overflow")
	}
	return 0, numberParseError(input, "Did not consume whole string.")
}

// toIntValueConv converts a BSON value to a 32-bit integer.
func toIntValueConv(v any) (any, error) {
	switch v := v.(type) {
	case types.Decimal128:
		n, err := decimalToInt64(v)
		if err != nil {
			return nil, err
		}
		if n < math.MinInt32 || n > math.MaxInt32 {
			return nil, handlererrors.NewCommandErrorMsg(conversionFailure, "Decimal conversion would overflow target type")
		}
		return int32(n), nil
	case int32:
		return v, nil
	case int64:
		if v > math.MaxInt32 || v < math.MinInt32 {
			return nil, convertError(fmt.Sprintf("Conversion would overflow target type: %d", v))
		}

		return int32(v), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, convertError(fmt.Sprintf("Attempt to convert %v to integer", v))
		}

		t := math.Trunc(v)
		if t > math.MaxInt32 || t < math.MinInt32 {
			return nil, convertError(fmt.Sprintf("Conversion would overflow target type: %v", v))
		}

		return int32(t), nil
	case bool:
		if v {
			return int32(1), nil
		}

		return int32(0), nil
	case string:
		n, err := parseIntegerString(v, 32)
		if err != nil {
			return nil, err
		}
		return int32(n), nil
	default:
		return nil, convertError(fmt.Sprintf("Unsupported conversion from %s to int", handlerparams.AliasFromType(v)))
	}
}

// doubleToInt64 checks the representable range before converting. The
// largest int64 rounds up to 2^63 as a double, so the upper bound is open.
func doubleToInt64(v float64, target string) (int64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, convertError(fmt.Sprintf("Attempt to convert %v to %s", v, target))
	}
	if v < -0x1p63 || v >= 0x1p63 {
		return 0, convertError(fmt.Sprintf("Conversion would overflow target type: %v", v))
	}
	return int64(math.Trunc(v)), nil
}

// toLongValueConv converts a BSON value to a 64-bit integer.
func toLongValueConv(v any) (any, error) {
	switch v := v.(type) {
	case types.Decimal128:
		return decimalToInt64(v)
	case int32:
		return int64(v), nil
	case int64:
		return v, nil
	case types.Timestamp:
		if uint64(v) > uint64(math.MaxInt64) {
			return nil, convertError(fmt.Sprintf("Conversion would overflow target type: %v", v))
		}
		return int64(v), nil
	case float64:
		return doubleToInt64(v, "long")
	case bool:
		if v {
			return int64(1), nil
		}

		return int64(0), nil
	case time.Time:
		return v.UnixMilli(), nil
	case string:
		n, err := parseIntegerString(v, 64)
		if err != nil {
			return nil, err
		}
		return n, nil
	default:
		return nil, convertError(fmt.Sprintf("Unsupported conversion from %s to long", handlerparams.AliasFromType(v)))
	}
}

var doubleNaNString = regexp.MustCompile(`^[+-]?[Nn][Aa][Nn](?:\(([^)]*)\))?$`)

// parseDoubleString follows MongoDB 8.0 string conversion. Its explicit
// lowercase 0x check precedes parsing, so signed and uppercase hex forms
// reach the numeric parser. Go also accepts separators, which MongoDB rejects.
func parseDoubleString(text string) (float64, error) {
	if m := doubleNaNString.FindStringSubmatch(text); m != nil {
		payload, err := strconv.ParseUint(m[1], 0, 64)
		if err != nil {
			payload = 0
		}
		// Keep only the low 51 payload bits, leaving the quiet bit set.
		const maxPayload = 1<<51 - 1
		if payload > maxPayload {
			payload &= maxPayload
		}
		bits := uint64(0x7ff8000000000000) | payload
		if text[0] == '-' {
			bits |= 1 << 63
		}
		return math.Float64frombits(bits), nil
	}
	if strings.HasPrefix(text, "0x") || strings.Contains(text, "_") {
		return 0, strconv.ErrSyntax
	}
	unsigned := text
	if len(text) > 0 && (text[0] == '+' || text[0] == '-') {
		unsigned = text[1:]
	}
	hexadecimal := strings.HasPrefix(unsigned, "0x") || strings.HasPrefix(unsigned, "0X")
	if hexadecimal && !strings.ContainsAny(text, "pP") {
		text += "p0"
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || math.Abs(f) >= 0x1p-1022 {
		return f, err
	}

	// MongoDB 8.0 rejects decimal subnormals, including exact decimal
	// expansions. An all-zero significand stays valid at any exponent.
	if !hexadecimal {
		mantissa := unsigned
		if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
			mantissa = mantissa[:i]
		}
		if f != 0 || strings.Trim(mantissa, "0.") != "" {
			return 0, strconv.ErrRange
		}
		return f, nil
	}

	// Hexadecimal subnormals must be exact at both parsing and conversion.
	n, _, err := big.ParseFloat(text, 0, 53, big.ToNearestEven)
	if err != nil || n.Acc() != big.Exact {
		return 0, strconv.ErrRange
	}
	if _, acc := n.Float64(); acc != big.Exact {
		return 0, strconv.ErrRange
	}
	return f, nil
}

// MongoDB 8 distinguishes a missing numeric prefix from trailing bytes.
var doublePrefix = regexp.MustCompile(`(?i)^[+-]?(?:inf|nan|(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]+)?)`)

func doubleParseError(input string, err error) error {
	switch {
	case input == "":
		return numberParseError(input, "Empty string")
	case strings.ContainsRune(" \t\r\n\v\f", rune(input[0])):
		return numberParseError(input, "Leading whitespace")
	case errors.Is(err, strconv.ErrRange):
		return numberParseError(input, "Out of range")
	}
	prefix := doublePrefix.FindString(input)
	if prefix == "" {
		return numberParseError(input, "Did not consume any digits")
	}
	if len(prefix) < len(input) {
		if _, err := parseDoubleString(prefix); errors.Is(err, strconv.ErrRange) {
			return numberParseError(input, "Out of range")
		}
	}
	return numberParseError(input, "Did not consume whole string.")
}

// toDoubleValueConv converts a BSON value to a double.
func toDoubleValueConv(v any) (any, error) {
	switch v := v.(type) {
	case types.Decimal128:
		return decimalToDouble(v)
	case int32:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case float64:
		return v, nil
	case bool:
		if v {
			return float64(1), nil
		}

		return float64(0), nil
	case time.Time:
		return float64(v.UnixMilli()), nil
	case string:
		f, err := parseDoubleString(v)
		if err != nil {
			return nil, doubleParseError(v, err)
		}

		return f, nil
	default:
		return nil, convertError(fmt.Sprintf("Unsupported conversion from %s to double", handlerparams.AliasFromType(v)))
	}
}

// toBoolValueConv converts a BSON value to a boolean, matching MongoDB rules:
// numbers are true when non-zero, every other non-null value is true.
func toBoolValueConv(v any) (any, error) {
	switch v := v.(type) {
	case types.Decimal128:
		return !decimalZero(v), nil
	case bool:
		return v, nil
	case int32:
		return v != 0, nil
	case int64:
		return v != 0, nil
	case float64:
		return v != 0, nil
	default:
		return true, nil
	}
}

// toObjectIDValueConv converts a BSON value to an ObjectID.
func toObjectIDValueConv(v any) (any, error) {
	switch v := v.(type) {
	case types.ObjectID:
		return v, nil
	case string:
		var oid types.ObjectID
		const prefix = "Failed to parse objectId %s in $convert with no onError value: "
		if len(v) != 2*len(oid) {
			return nil, convertError(fmt.Sprintf(prefix+"Invalid string length for parsing to OID, expected 24 but found %d", quoteDiagnostic(v), len(v)))
		}
		if _, err := hex.Decode(oid[:], []byte(v)); err != nil {
			return nil, convertError(fmt.Sprintf(prefix+"Invalid character found in hex string: %s", quoteDiagnostic(v), unquotedDiagnostic(string(err.(hex.InvalidByteError)))))
		}
		return oid, nil
	default:
		return nil, convertError(fmt.Sprintf("Unsupported conversion from %s to objectId", handlerparams.AliasFromType(v)))
	}
}

// toDateValueConv converts a BSON value to a date.
func toDateValueConv(v any) (any, error) {
	switch v := v.(type) {
	case types.Decimal128:
		n, err := decimalToInt64(v)
		if err != nil {
			return nil, err
		}
		return time.UnixMilli(n).UTC(), nil
	case time.Time:
		return v, nil
	case types.Timestamp:
		return v.Time(), nil
	case int64:
		return time.UnixMilli(v).UTC(), nil
	case float64:
		// Dates use the same signed millisecond limits and truncation as $toLong.
		ms, err := doubleToInt64(v, "date")
		if err != nil {
			return nil, err
		}
		return time.UnixMilli(ms).UTC(), nil
	case types.ObjectID:
		secs := int64(uint32(v[0])<<24 | uint32(v[1])<<16 | uint32(v[2])<<8 | uint32(v[3]))
		return time.Unix(secs, 0).UTC(), nil
	case string:
		t, err := parseDateString(v, time.UTC)
		if err != nil {
			return nil, convertError(err.Error())
		}
		return t.UTC(), nil
	default:
		return nil, convertError(fmt.Sprintf("Unsupported conversion from %s to date", handlerparams.AliasFromType(v)))
	}
}

// convertValue converts v to the type identified by code, returning a conversion
// error on failure. Null and missing values are the caller's responsibility.
func convertValue(v any, code handlerparams.TypeCode) (any, error) {
	switch code {
	case handlerparams.TypeCodeArray, handlerparams.TypeCodeObject:
		if input, ok := v.(string); ok {
			return convertJSONContainer(input, code)
		}
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure,
			fmt.Sprintf("Unsupported conversion from %s to %s", handlerparams.AliasFromType(v), code))
	case handlerparams.TypeCodeDecimal:
		return toDecimalValueConv(v)
	case handlerparams.TypeCodeBinData:
		return encodeBinary(v, types.BinaryUUID, "uuid")
	case handlerparams.TypeCodeString:
		return toStringValueConv(v)
	case handlerparams.TypeCodeInt:
		return toIntValueConv(v)
	case handlerparams.TypeCodeLong:
		return toLongValueConv(v)
	case handlerparams.TypeCodeDouble:
		return toDoubleValueConv(v)
	case handlerparams.TypeCodeBool:
		return toBoolValueConv(v)
	case handlerparams.TypeCodeObjectID:
		return toObjectIDValueConv(v)
	case handlerparams.TypeCodeDate:
		return toDateValueConv(v)
	default:
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure,
			fmt.Sprintf("%s is not a supported target type for $convert", code.String()))
	}
}

// toOp represents the family of single-argument type conversion operators such
// as `$toString`, `$toInt`, `$toLong`, `$toDouble`, `$toBool`, `$toObjectId`
// and `$toDate`.
type toOp struct {
	name string
	arg  any
	code handlerparams.TypeCode
}

// newToOp returns a constructor for the conversion operator with the given name
// and target type code.
func newToOp(name string, code handlerparams.TypeCode) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 arguments. %d were passed in.", name, len(args)),
			)
		}

		return &toOp{name: name, arg: args[0], code: code}, nil
	}
}

// newToString returns `$toString` operator.
func newToString(args ...any) (Operator, error) {
	return newToOp("$toString", handlerparams.TypeCodeString)(args...)
}

// newToInt returns `$toInt` operator.
func newToInt(args ...any) (Operator, error) {
	return newToOp("$toInt", handlerparams.TypeCodeInt)(args...)
}

// newToLong returns `$toLong` operator.
func newToLong(args ...any) (Operator, error) {
	return newToOp("$toLong", handlerparams.TypeCodeLong)(args...)
}

// newToDecimal returns the `$toDecimal` operator.
func newToDecimal(args ...any) (Operator, error) {
	return newToOp("$toDecimal", handlerparams.TypeCodeDecimal)(args...)
}

// newToDouble returns `$toDouble` operator.
func newToDouble(args ...any) (Operator, error) {
	return newToOp("$toDouble", handlerparams.TypeCodeDouble)(args...)
}

// newToBool returns `$toBool` operator.
func newToBool(args ...any) (Operator, error) {
	return newToOp("$toBool", handlerparams.TypeCodeBool)(args...)
}

// newToObjectID returns `$toObjectId` operator.
func newToObjectID(args ...any) (Operator, error) {
	return newToOp("$toObjectId", handlerparams.TypeCodeObjectID)(args...)
}

// newToDate returns `$toDate` operator.
func newToDate(args ...any) (Operator, error) {
	return newToOp("$toDate", handlerparams.TypeCodeDate)(args...)
}

// newToUUID returns the `$toUUID` operator.
func newToUUID(args ...any) (Operator, error) {
	return newToOp("$toUUID", handlerparams.TypeCodeBinData)(args...)
}

// Process implements Operator interface.
func (o *toOp) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *toOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := evaluateExpressionValue(ctx, o.arg, doc, false)
	if err != nil {
		return nil, err
	}

	// null and missing convert to null, which also tolerates the $project dry-run.
	if isNullValue(v) {
		return types.Null, nil
	}

	if b, ok := v.(types.Binary); ok && binaryNumericTarget(o.code) {
		return decodeBinaryNumber(b, o.code, binary.LittleEndian)
	}
	return convertValue(v, o.code)
}

// convert represents `$convert` operator.
type convert struct {
	input     any
	to        any
	base      any
	format    any
	byteOrder any
	onError   any
	onNull    any
}

// newConvert returns `$convert` operator.
//
// The specification document has the shape
// `{input: <expr>, to: <type>, onError?: <expr>, onNull?: <expr>}`.
func newConvert(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$convert",
			fmt.Sprintf("Expression $convert takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseConvert(args[0], nil)
}

func parseConvert(arg any, validate func(any) error) (Operator, error) {
	spec, ok := arg.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			fmt.Sprintf("$convert expects an object of named arguments but found: %s", handlerparams.AliasFromType(arg)),
			"$convert",
		)
	}

	for _, key := range spec.Keys() {
		switch key {
		case "input", "to", "base", "format", "byteOrder", "onError", "onNull":
			if validate != nil {
				operand, _ := spec.Get(key)
				if err := validate(operand); err != nil {
					return nil, err
				}
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
				fmt.Sprintf("$convert found an unknown argument: %s", key))
		}
	}

	input, err := spec.Get("input")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"Missing 'input' parameter to $convert",
			"$convert",
		)
	}

	to, err := spec.Get("to")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrFailedToParse,
			"Missing 'to' parameter to $convert",
			"$convert",
		)
	}

	base, _ := spec.Get("base")
	format, _ := spec.Get("format")
	byteOrder, _ := spec.Get("byteOrder")
	op := &convert{input: input, to: to, base: base, format: format, byteOrder: byteOrder}

	if spec.Has("onError") {
		op.onError, _ = spec.Get("onError")
	}

	if spec.Has("onNull") {
		op.onNull, _ = spec.Get("onNull")
	}

	return op, nil
}

// These BSON types are valid conversion targets but have no stored
// representation or type-query alias in FerretDB.
var convertSpecialTargets = map[string]handlerparams.TypeCode{
	"missing":             0,
	"undefined":           6,
	"dbPointer":           12,
	"javascript":          13,
	"symbol":              14,
	"javascriptWithScope": 15,
	"minKey":              handlerparams.TypeCodeMinKey,
	"maxKey":              handlerparams.TypeCodeMaxKey,
}

// parseConvertTo resolves a BSON type name or exact numeric type code.
func parseConvertTo(v any) (handlerparams.TypeCode, error) {
	switch v := v.(type) {
	case nil:
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "$convert target object requires a type")
	case string:
		if code, ok := convertSpecialTargets[v]; ok {
			return code, nil
		}
		if code, err := handlerparams.ParseTypeCode(v); err == nil && code != handlerparams.TypeCodeNumber {
			return code, nil
		}
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, fmt.Sprintf("Unknown type name: %s", v))
	case types.Decimal128, int32, int64, float64:
		code, ok := exactConvertInt32(v)
		if !ok {
			return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "In $convert, numeric 'to' argument is not an integer")
		}
		return convertToCodeFromNumber(int64(code))
	default:
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
			fmt.Sprintf("$convert's 'to' argument must be a string or number, but is %s", handlerparams.AliasFromType(v)))
	}
}

// convertToCodeFromNumber accepts BSON type tags, including types without a conversion.
func convertToCodeFromNumber(code int64) (handlerparams.TypeCode, error) {
	if code >= 0 && code <= 19 || code == int64(handlerparams.TypeCodeMinKey) || code == int64(handlerparams.TypeCodeMaxKey) {
		return handlerparams.TypeCode(code), nil
	}
	return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
		fmt.Sprintf("In $convert, numeric value for 'to' does not correspond to a BSON type: %d", code))
}

func exactConvertInt32(value any) (int32, bool) {
	var n int64
	var err error
	switch value := value.(type) {
	case types.Decimal128:
		n, err = decimalToInt64(value)
		if err == nil && types.CompareForAggregation(value, n) != types.Equal {
			return 0, false
		}
	default:
		n, err = handlerparams.GetWholeNumberParam(value)
	}
	if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, false
	}
	return int32(n), true
}

// Process implements Operator interface.
func (o *convert) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *convert) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	toVal, err := evaluateExpressionValue(ctx, o.to, doc, false)
	if err != nil {
		return nil, err
	}

	input, err := evaluateExpressionValue(ctx, o.input, doc, false)
	if err != nil {
		return nil, err
	}
	baseValue, err := evaluateExpressionValue(ctx, o.base, doc, false)
	if err != nil {
		return nil, err
	}
	formatValue, err := evaluateExpressionValue(ctx, o.format, doc, false)
	if err != nil {
		return nil, err
	}
	byteOrderValue, err := evaluateExpressionValue(ctx, o.byteOrder, doc, false)
	if err != nil {
		return nil, err
	}

	nullTarget := isNullValue(toVal)
	var code handlerparams.TypeCode
	var rawSubtype any
	if !nullTarget {
		if target, ok := toVal.(*types.Document); ok {
			toVal, _ = target.Get("type")
			rawSubtype, _ = target.Get("subtype")
		}
		code, err = parseConvertTo(toVal)
		if err != nil {
			return nil, err
		}
	}

	if isNullValue(input) {
		if o.onNull != nil {
			return EvaluateExpressionPreservingMissingContext(ctx, o.onNull, doc)
		}

		return types.Null, nil
	}

	if nullTarget {
		return types.Null, nil
	}
	base, err := parseConversionBase(baseValue)
	if err != nil {
		return nil, err
	}
	format, err := parseBinaryFormat(formatValue)
	if err != nil {
		return nil, err
	}
	order, err := parseBinaryByteOrder(byteOrderValue)
	if err != nil {
		return nil, err
	}

	var res any
	_, binaryInput := input.(types.Binary)
	if code == handlerparams.TypeCodeBinData || binaryInput && (code == handlerparams.TypeCodeString || code == handlerparams.TypeCodeArray || binaryNumericTarget(code)) {
		res, err = convertBinary(input, code, rawSubtype, format, order)
	} else {
		res, err = convertWithBase(input, code, base)
	}
	var commandErr *handlererrors.CommandError
	if o.onError != nil && errors.As(err, &commandErr) && (commandErr.Code() == conversionFailure || commandErr.Code() == handlererrors.ErrTypeMismatch) {
		return EvaluateExpressionPreservingMissingContext(ctx, o.onError, doc)
	}
	return res, err
}

// isNumber represents `$isNumber` operator.
type isNumber struct {
	arg any
}

// newIsNumber returns `$isNumber` operator that reports whether its argument
// evaluates to a numeric value (int, long or double).
func newIsNumber(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$isNumber",
			fmt.Sprintf("Expression $isNumber takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return &isNumber{arg: args[0]}, nil
}

// Process implements Operator interface.
func (o *isNumber) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *isNumber) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	_, decimal := v.(types.Decimal128)
	return decimal || numberValue(v), nil
}

// check interfaces
var (
	_ Operator = (*toOp)(nil)
	_ Operator = (*convert)(nil)
	_ Operator = (*isNumber)(nil)
)
