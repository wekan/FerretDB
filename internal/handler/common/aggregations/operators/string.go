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
	"fmt"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// stringValue reports the string form of a BSON value evaluated by an operator.
//
// isNull is true for nullish values; isString is
// true when v is a string. When isString is true, s holds the string.
func stringValue(v any) (s string, isNull bool, isString bool) {
	switch v := v.(type) {
	case string:
		return v, false, true
	case types.NullType, types.UndefinedType:
		return "", true, false
	default:
		return "", false, false
	}
}

// stringTypeError returns a MongoDB-style type mismatch error for an operator
// that requires a string operand.
func stringTypeError(name string, v any) error {
	return handlererrors.NewCommandErrorMsgWithArgument(
		handlererrors.ErrTypeMismatch,
		fmt.Sprintf("%s requires a string argument, found: %s", name, handlerparams.AliasFromType(v)),
		name,
	)
}

// concat represents `$concat` operator.
type concat struct {
	args []any
}

// newConcat returns `$concat` operator that concatenates its string operands.
//
// If any operand resolves to null or missing the result is null; a non-string,
// non-null operand is an error.
func newConcat(args ...any) (Operator, error) {
	return &concat{args: args}, nil
}

// Process implements Operator interface.
func (o *concat) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *concat) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	var sb strings.Builder

	for _, arg := range o.args {
		v, err := EvaluateExpressionContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}

		s, isNull, isString := stringValue(v)

		switch {
		case isNull:
			return types.Null, nil
		case isString:
			sb.WriteString(s)
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				16702,
				fmt.Sprintf("$concat only supports strings, not %s", handlerparams.AliasFromType(v)),
				"$concat",
			)
		}
	}

	return sb.String(), nil
}

// caseConv represents the `$toUpper` and `$toLower` operators.
type caseConv struct {
	arg   any
	upper bool
}

// newToUpper returns `$toUpper` operator.
func newToUpper(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$toUpper",
			fmt.Sprintf("Expression $toUpper takes exactly 1 argument. %d were passed in.", len(args)),
		)
	}

	return &caseConv{arg: args[0], upper: true}, nil
}

// newToLower returns `$toLower` operator.
func newToLower(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$toLower",
			fmt.Sprintf("Expression $toLower takes exactly 1 argument. %d were passed in.", len(args)),
		)
	}

	return &caseConv{arg: args[0], upper: false}, nil
}

// Process implements Operator interface.
func (o *caseConv) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *caseConv) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	s, err := coerceExpressionString(v)
	if err != nil {
		return nil, err
	}

	var result strings.Builder
	result.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		b := s[i]
		if o.upper {
			b = asciiUpperByte(b)
		} else if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		result.WriteByte(b)
	}
	return result.String(), nil
}

func asciiUpperByte(b byte) byte {
	if b >= 'a' && b <= 'z' {
		return b - ('a' - 'A')
	}
	return b
}

// coerceExpressionString applies MongoDB string coercion for string expressions.
func coerceExpressionString(value any) (string, error) {
	switch value := value.(type) {
	case types.NullType, types.UndefinedType:
		return "", nil
	case string:
		return value, nil
	case types.Symbol:
		return string(value), nil
	case types.Decimal128:
		return value.String(), nil
	case int32:
		return strconv.FormatInt(int64(value), 10), nil
	case int64:
		return strconv.FormatInt(value, 10), nil
	case float64:
		switch {
		case math.IsInf(value, 1):
			return "inf", nil
		case math.IsInf(value, -1):
			return "-inf", nil
		case math.IsNaN(value):
			return "nan", nil
		default:
			return strconv.FormatFloat(value, 'g', 6, 64), nil
		}
	case time.Time:
		return value.UTC().Format(isoDateLayout), nil
	case types.Timestamp:
		return fmt.Sprintf("%s:%d", value.Time().Local().Format("Jan _2 15:04:05"), value.Increment()), nil
	default:
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(16007),
			fmt.Sprintf("can't convert from BSON type %s to String", handlerparams.AliasFromType(value)))
	}
}

// strLen represents the `$strLenCP` and `$strLenBytes` operators.
type strLen struct {
	name  string
	arg   any
	bytes bool
}

// newStrLenCP returns `$strLenCP` operator returning the number of UTF-8 code points.
func newStrLenCP(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$strLenCP",
			fmt.Sprintf("Expression $strLenCP takes exactly 1 argument. %d were passed in.", len(args)),
		)
	}

	return &strLen{name: "$strLenCP", arg: args[0], bytes: false}, nil
}

// newStrLenBytes returns `$strLenBytes` operator returning the number of bytes.
func newStrLenBytes(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$strLenBytes",
			fmt.Sprintf("Expression $strLenBytes takes exactly 1 argument. %d were passed in.", len(args)),
		)
	}

	return &strLen{name: "$strLenBytes", arg: args[0], bytes: true}, nil
}

// Process implements Operator interface.
func (o *strLen) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *strLen) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	v, err := EvaluateExpressionPreservingMissingContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	s, ok := v.(string)
	if !ok {
		code := handlererrors.ErrorCode(34471)
		if o.bytes {
			code = 34473
		}
		alias := "missing"
		if v != nil {
			alias = handlerparams.AliasFromType(v)
		}
		return nil, handlererrors.NewCommandErrorMsgWithArgument(code,
			fmt.Sprintf("%s requires a string argument, found: %s", o.name, alias), o.name)
	}

	if o.bytes {
		return int32(len(s)), nil
	}

	count := 0
	for i := 0; i < len(s); i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if !isUTF8Continuation(s[i]) {
			count++
		}
	}
	return aggregationIndex(count), nil
}

// strcasecmp represents `$strcasecmp` operator.
type strcasecmp struct {
	args []any
}

// newStrcasecmp returns `$strcasecmp` operator that compares two strings
// case-insensitively, returning -1, 0 or 1.
func newStrcasecmp(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$strcasecmp",
			fmt.Sprintf("Expression $strcasecmp takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &strcasecmp{args: args}, nil
}

// Process implements Operator interface.
func (o *strcasecmp) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *strcasecmp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	first, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	second, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	a, err := coerceExpressionString(first)
	if err != nil {
		return nil, err
	}
	b, err := coerceExpressionString(second)
	if err != nil {
		return nil, err
	}

	for i := 0; i < min(len(a), len(b)); i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		switch left, right := asciiUpperByte(a[i]), asciiUpperByte(b[i]); {
		case left < right:
			return int32(-1), nil
		case left > right:
			return int32(1), nil
		}
	}
	switch {
	case len(a) < len(b):
		return int32(-1), nil
	case len(a) > len(b):
		return int32(1), nil
	default:
		return int32(0), nil
	}
}

// substr represents the `$substr`, `$substrBytes` and `$substrCP` operators.
type substr struct {
	name string
	args []any
	// codePoints selects code-point offsets (`$substrCP`) rather than byte
	// offsets (`$substr`, `$substrBytes`).
	codePoints bool
}

// newSubstrBytes returns `$substrBytes` operator (also used for `$substr`).
func newSubstrBytes(name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 3 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 3 arguments. %d were passed in.", name, len(args)),
			)
		}

		return &substr{name: name, args: args, codePoints: false}, nil
	}
}

// newSubstr returns `$substr` operator, an alias of `$substrBytes`.
func newSubstr(args ...any) (Operator, error) {
	return newSubstrBytes("$substr")(args...)
}

// newSubstrBytesOp returns `$substrBytes` operator.
func newSubstrBytesOp(args ...any) (Operator, error) {
	return newSubstrBytes("$substrBytes")(args...)
}

// newSubstrCP returns `$substrCP` operator working on code points.
func newSubstrCP(args ...any) (Operator, error) {
	if len(args) != 3 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$substrCP",
			fmt.Sprintf("Expression $substrCP takes exactly 3 arguments. %d were passed in.", len(args)),
		)
	}

	return &substr{name: "$substrCP", args: args, codePoints: true}, nil
}

// Process implements Operator interface.
func (o *substr) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *substr) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	values := [3]any{}
	for i, arg := range o.args {
		value, err := EvaluateExpressionPreservingMissingContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}

	input := values[0]
	if input == nil {
		input = types.Null
	}
	s, err := coerceExpressionString(input)
	if err != nil {
		return nil, err
	}

	if o.codePoints {
		start, err := substrCodePointBound(values[1], "starting index", 34450, 34451)
		if err != nil {
			return nil, err
		}
		length, err := substrCodePointBound(values[2], "length", 34452, 34453)
		if err != nil {
			return nil, err
		}
		if length < 0 {
			return nil, handlererrors.NewCommandErrorMsg(34454, "$substrCP: length must be a nonnegative integer.")
		}
		if start < 0 {
			return nil, handlererrors.NewCommandErrorMsg(34455, "$substrCP: the starting index must be nonnegative integer.")
		}
		return substrCodePoints(ctx, s, start, length)
	}

	for i, field := range []struct {
		name string
		code handlererrors.ErrorCode
	}{{"starting index", 16034}, {"length", 16035}} {
		if _, decimal := values[i+1].(types.Decimal128); !decimal && !numberValue(values[i+1]) {
			return nil, substrBoundTypeError("$substrBytes", field.name, field.code, values[i+1])
		}
	}
	start, err := substrByteBound(values[1])
	if err != nil {
		return nil, err
	}
	if start < 0 {
		return nil, handlererrors.NewCommandErrorMsg(50752,
			fmt.Sprintf("$substrBytes:  starting index must be non-negative (got: %d)", start))
	}
	length, err := substrByteBound(values[2])
	if err != nil {
		return nil, err
	}
	return substrBytes(s, start, length)
}

func substrBoundTypeError(operator, name string, code handlererrors.ErrorCode, value any) error {
	alias := "missing"
	if value != nil {
		alias = handlerparams.AliasFromType(value)
	}
	return handlererrors.NewCommandErrorMsg(code,
		fmt.Sprintf("%s: %s must be a numeric type (is BSON type %s)", operator, name, alias))
}

// substrByteBound follows MongoDB 8 decimal-to-long coercion. An invalid
// conversion yields the minimum signed integer, treated as a negative bound.
func substrByteBound(value any) (int64, error) {
	if d, ok := value.(types.Decimal128); ok {
		n, valid := roundedDecimalInt64(d)
		if !valid {
			return math.MinInt64, nil
		}
		return n, nil
	}
	return coerceNumericLong(value)
}

func substrCodePointBound(value any, name string, typeCode, rangeCode handlererrors.ErrorCode) (int64, error) {
	if _, decimal := value.(types.Decimal128); !decimal && !numberValue(value) {
		return 0, substrBoundTypeError("$substrCP", name, typeCode, value)
	}
	n, ok := exactConvertInt32(value)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsg(rangeCode,
			fmt.Sprintf("$substrCP: %s cannot be represented as a 32-bit integral value: %s", name, expressionDiagnostic(value)))
	}
	return int64(n), nil
}

func substrBytes(s string, start, length int64) (string, error) {
	end := int64(len(s))
	if start < 0 || start >= end {
		return "", nil
	}
	if length >= 0 && length < end-start {
		end = start + length
	}
	if isUTF8Continuation(s[start]) {
		return "", handlererrors.NewCommandErrorMsg(28656, "$substrBytes:  Invalid range, starting index is a UTF-8 continuation byte.")
	}
	if end < int64(len(s)) && isUTF8Continuation(s[end]) {
		return "", handlererrors.NewCommandErrorMsg(28657, "$substrBytes:  Invalid range, ending index is in the middle of a UTF-8 character.")
	}
	return s[start:end], nil
}

// isUTF8Continuation reports whether b begins with the UTF-8 continuation prefix.
func isUTF8Continuation(b byte) bool {
	return b&0xc0 == 0x80
}

// utf8ByteWidth uses the leading byte alone, as MongoDB's code-point
// expressions do. Its callers check for unexpected continuation bytes.
func utf8ByteWidth(b byte) int {
	return max(1, bits.LeadingZeros8(^b))
}

func substrCodePoints(ctx context.Context, s string, start, length int64) (string, error) {
	offset := 0
	for i := int64(0); i < start; i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		if offset >= len(s) {
			return "", nil
		}
		width, err := substrCodePointWidth(s[offset], 34456, 34457)
		if err != nil {
			return "", err
		}
		offset += width
	}
	if offset > len(s) {
		return "", handlererrors.NewCommandErrorMsg(34456, "$substrCP: invalid UTF-8 string")
	}

	end := offset
	for i := int64(0); i < length && end < len(s); i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return "", err
			}
		}
		width, err := substrCodePointWidth(s[end], 34458, 34459)
		if err != nil {
			return "", err
		}
		end += width
	}
	return s[offset:min(end, len(s))], nil
}

func substrCodePointWidth(b byte, continuation, invalidWidth handlererrors.ErrorCode) (int, error) {
	if isUTF8Continuation(b) {
		return 0, handlererrors.NewCommandErrorMsg(continuation, "$substrCP: invalid UTF-8 string")
	}
	width := utf8ByteWidth(b)
	if width > 4 {
		return 0, handlererrors.NewCommandErrorMsg(invalidWidth, "$substrCP: invalid UTF-8 string")
	}
	return width, nil
}

// split represents `$split` operator.
type split struct {
	args []any
}

// newSplit returns `$split` operator that splits a string on a non-empty delimiter.
func newSplit(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$split",
			fmt.Sprintf("Expression $split takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &split{args: args}, nil
}

// Process implements Operator interface.
func (o *split) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *split) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	strVal, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}

	delimVal, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(strVal) || isNullValue(delimVal) {
		return types.Null, nil
	}

	s, isString := strVal.(string)
	if !isString {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(40085),
			fmt.Sprintf("$split requires an expression that evaluates to a string as a first argument, found: %s",
				handlerparams.AliasFromType(strVal)),
			"$split",
		)
	}

	delim, isString := delimVal.(string)
	if !isString {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(40086),
			fmt.Sprintf("$split requires an expression that evaluates to a string as a second argument, found: %s",
				handlerparams.AliasFromType(delimVal)),
			"$split",
		)
	}

	if delim == "" {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(40087),
			"$split requires a non-empty separator",
			"$split",
		)
	}

	res := types.MakeArray(0)
	for {
		at, err := stringIndex(ctx, s, delim)
		if err != nil {
			return nil, err
		}
		if at < 0 {
			res.Append(s)
			return res, nil
		}
		res.Append(s[:at])
		s = s[at+len(delim):]
	}
}

// stringIndex searches blocks of candidate starting offsets. Overlap the
// input by len(token)-1 bytes so matches across a boundary are included.
func stringIndex(ctx context.Context, input, token string) (int, error) {
	if token == "" {
		return 0, ctx.Err()
	}
	block := max(32*1024, len(token))
	for start := 0; start <= len(input)-len(token); start += block {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		end := min(len(input), start+block+len(token)-1)
		if pos := strings.Index(input[start:end], token); pos >= 0 {
			return start + pos, nil
		}
	}
	return -1, ctx.Err()
}

// trim represents the `$trim`, `$ltrim` and `$rtrim` operators.
type trim struct {
	name  string
	input any
	chars any
	left  bool
	right bool
}

// newTrimOp returns a constructor for a trim operator with the given name that
// trims from the left and/or right.
func newTrimOp(name string, left, right bool, validate func(any) error) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 argument. %d were passed in.", name, len(args)),
			)
		}

		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(50696,
				fmt.Sprintf("%s only supports an object as an argument, found %s", name, handlerparams.AliasFromType(args[0])))
		}
		for _, key := range spec.Keys() {
			if key != "input" && key != "chars" {
				return nil, handlererrors.NewCommandErrorMsg(50694,
					fmt.Sprintf("%s found an unknown argument: %s", name, key))
			}
			if validate != nil {
				operand, _ := spec.Get(key)
				if err := validate(operand); err != nil {
					return nil, err
				}
			}
		}

		input, err := spec.Get("input")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(50695, fmt.Sprintf("%s requires an 'input' field", name))
		}

		op := &trim{name: name, input: input, left: left, right: right}

		if chars, err := spec.Get("chars"); err == nil {
			op.chars = chars
		}

		return op, nil
	}
}

// newTrim returns `$trim` operator.
func newTrim(args ...any) (Operator, error) {
	return newTrimOp("$trim", true, true, nil)(args...)
}

// newLtrim returns `$ltrim` operator.
func newLtrim(args ...any) (Operator, error) {
	return newTrimOp("$ltrim", true, false, nil)(args...)
}

// newRtrim returns `$rtrim` operator.
func newRtrim(args ...any) (Operator, error) {
	return newTrimOp("$rtrim", false, true, nil)(args...)
}

// defaultTrimChars is MongoDB's default set of characters to trim.
const defaultTrimChars = "\x00 \t\n\v\f\r\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a"

// Process implements Operator interface.
func (o *trim) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *trim) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}
	s, isNull, isString := stringValue(input)
	if isNull {
		return types.Null, nil
	}
	if !isString {
		return nil, handlererrors.NewCommandErrorMsg(50699,
			fmt.Sprintf("%s requires its input to be a string, got %s (of type %s) instead.",
				o.name, expressionDiagnostic(input), handlerparams.AliasFromType(input)))
	}

	cutset := defaultTrimChars
	if o.chars != nil {
		chars, err := EvaluateExpressionContext(ctx, o.chars, doc)
		if err != nil {
			return nil, err
		}
		cutset, isNull, isString = stringValue(chars)
		if isNull {
			return types.Null, nil
		}
		if !isString {
			return nil, handlererrors.NewCommandErrorMsg(50700,
				fmt.Sprintf("%s requires 'chars' to be a string, got %s (of type %s) instead.",
					o.name, expressionDiagnostic(chars), handlerparams.AliasFromType(chars)))
		}

	}
	const maxTrimCharsBytes = 4096
	if len(cutset) > maxTrimCharsBytes {
		return nil, handlererrors.NewCommandErrorMsg(12066800,
			fmt.Sprintf("%s requires 'chars' to be not greater than %d bytes, got %d bytes instead.",
				o.name, maxTrimCharsBytes, len(cutset)))
	}

	var points []string
	for cutset != "" {
		if isUTF8Continuation(cutset[0]) {
			return nil, handlererrors.NewCommandErrorMsg(5156305, "Invalid UTF-8 continuation byte in trim 'chars' argument")
		}
		width := utf8ByteWidth(cutset[0])
		if width > 4 {
			width = 1
		}
		if width > len(cutset) {
			return nil, handlererrors.NewCommandErrorMsg(5156304, "Truncated UTF-8 code point in trim 'chars' argument")
		}
		points = append(points, cutset[:width])
		cutset = cutset[width:]
	}
	if o.left {
		s, err = trimCodePoints(ctx, s, points, strings.CutPrefix)
		if err != nil {
			return nil, err
		}
	}
	if o.right {
		return trimCodePoints(ctx, s, points, strings.CutSuffix)
	}
	return s, nil
}

// trimCodePoints removes matching byte sequences without decoding the input.
func trimCodePoints(ctx context.Context, s string, points []string, cut func(string, string) (string, bool)) (string, error) {
	for s != "" {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		before := s
		for _, point := range points {
			if rest, ok := cut(s, point); ok {
				s = rest
				break
			}
		}
		if len(s) == len(before) {
			break
		}
	}
	return s, nil
}

// indexOf represents the `$indexOfCP` and `$indexOfBytes` operators.
type indexOf struct {
	name string
	args []any
	// codePoints selects code-point offsets (`$indexOfCP`) rather than byte
	// offsets (`$indexOfBytes`).
	codePoints bool
}

// newIndexOfCP returns `$indexOfCP` operator.
func newIndexOfCP(args ...any) (Operator, error) {
	return newIndexOf("$indexOfCP", true)(args...)
}

// newIndexOfBytes returns `$indexOfBytes` operator.
func newIndexOfBytes(args ...any) (Operator, error) {
	return newIndexOf("$indexOfBytes", false)(args...)
}

// newIndexOf returns a constructor for an index-of operator with the given name.
func newIndexOf(name string, codePoints bool) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) < 2 || len(args) > 4 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes at least 2 arguments, and at most 4 arguments.", name),
			)
		}

		return &indexOf{name: name, args: args, codePoints: codePoints}, nil
	}
}

// Process implements Operator interface.
func (o *indexOf) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *indexOf) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	inputVal, err := EvaluateExpressionPreservingMissingContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}
	if inputVal == nil || isNullValue(inputVal) {
		return types.Null, nil
	}

	input, ok := inputVal.(string)
	if !ok {
		return nil, o.operandTypeError(inputVal, false)
	}

	tokenVal, err := EvaluateExpressionPreservingMissingContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}
	token, ok := tokenVal.(string)
	if !ok {
		return nil, o.operandTypeError(tokenVal, true)
	}

	start, end := 0, len(input)
	if len(o.args) > 2 {
		start, err = indexOfBound(ctx, o.args[2], doc, o.name, "starting index")
		if err != nil {
			return nil, err
		}
	}
	if o.codePoints {
		return o.indexCodePoints(ctx, doc, input, token, start)
	}
	end, err = o.searchEnd(ctx, doc, end)
	if err != nil {
		return nil, err
	}
	if start <= end {
		index, err := stringIndex(ctx, input[start:end], token)
		if err != nil {
			return nil, err
		}
		if index >= 0 {
			return aggregationIndex(start + index), nil
		}
	}
	return int32(-1), nil
}

func (o *indexOf) searchEnd(ctx context.Context, doc *types.Document, limit int) (int, error) {
	if len(o.args) == 4 {
		end, err := indexOfBound(ctx, o.args[3], doc, o.name, "ending index")
		return min(end, limit), err
	}
	return limit, nil
}

func (o *indexOf) indexCodePoints(ctx context.Context, doc *types.Document, input, token string, start int) (any, error) {
	count, startByte := 0, 0
	for offset := 0; offset < len(input); offset += utf8ByteWidth(input[offset]) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if isUTF8Continuation(input[offset]) {
			return nil, handlererrors.NewCommandErrorMsg(40095, "$indexOfCP found bad UTF-8 in the input")
		}
		if count == start {
			startByte = offset
		}
		count++
	}
	end, err := o.searchEnd(ctx, doc, count)
	if err != nil {
		return nil, err
	}
	if input == "" && token == "" && start == 0 {
		return int32(0), nil
	}
	// The bound applies to where the match starts, even if the token extends past it.
	offset := startByte
	for index := start; index < end; index++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.HasPrefix(input[offset:], token) {
			return aggregationIndex(index), nil
		}
		offset += utf8ByteWidth(input[offset])
	}
	return int32(-1), nil
}

func (o *indexOf) operandTypeError(value any, second bool) error {
	code := handlererrors.ErrorCode(40091)
	position := "first"
	if second {
		code++
		position = "second"
	}
	if o.codePoints {
		code += 2
	}
	alias := "missing"
	if value != nil {
		alias = handlerparams.AliasFromType(value)
	}
	return handlererrors.NewCommandErrorMsg(code,
		fmt.Sprintf("%s requires a string as the %s argument, found: %s", o.name, position, alias))
}

// replace represents the `$replaceOne` and `$replaceAll` operators.
type replace struct {
	name        string
	input       any
	find        any
	replacement any
	all         bool
}

// newReplaceOp returns a constructor for a replace operator with the given name.
func newReplaceOp(name string, all bool, validate func(any) error) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 argument. %d were passed in.", name, len(args)),
			)
		}

		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(
				handlererrors.ErrorCode(51751),
				fmt.Sprintf("%s requires an object as an argument, found: %s", name, handlerparams.AliasFromType(args[0])),
			)
		}

		for _, key := range spec.Keys() {
			switch key {
			case "input", "find", "replacement":
				if validate != nil {
					operand, _ := spec.Get(key)
					if err := validate(operand); err != nil {
						return nil, err
					}
				}
			default:
				return nil, handlererrors.NewCommandErrorMsg(
					handlererrors.ErrorCode(51750), fmt.Sprintf("%s found an unknown argument: %s", name, key),
				)
			}
		}

		op := &replace{name: name, all: all}
		for _, field := range []struct {
			key  string
			dst  *any
			code handlererrors.ErrorCode
		}{
			{"input", &op.input, 51749},
			{"find", &op.find, 51748},
			{"replacement", &op.replacement, 51747},
		} {
			v, err := spec.Get(field.key)
			if err != nil {
				return nil, handlererrors.NewCommandErrorMsg(
					field.code, fmt.Sprintf("%s requires '%s' to be specified", name, field.key),
				)
			}
			*field.dst = v
		}

		return op, nil
	}
}

// newReplaceOne returns `$replaceOne` operator.
func newReplaceOne(args ...any) (Operator, error) {
	return newReplaceOp("$replaceOne", false, nil)(args...)
}

// newReplaceAll returns `$replaceAll` operator.
func newReplaceAll(args ...any) (Operator, error) {
	return newReplaceOp("$replaceAll", true, nil)(args...)
}

// Process implements Operator interface.
func (o *replace) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *replace) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	fields := [...]struct {
		key  string
		expr any
		code handlererrors.ErrorCode
	}{
		{"input", o.input, 51746},
		{"find", o.find, 51745},
		{"replacement", o.replacement, 51744},
	}
	var values [len(fields)]any
	for i, field := range fields {
		value, err := EvaluateExpressionContext(ctx, field.expr, doc)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}

	var texts [len(fields)]string
	var null bool
	for i, field := range fields {
		text, isNull, isString := stringValue(values[i])
		if !isNull && !isString {
			return nil, handlererrors.NewCommandErrorMsg(
				field.code,
				fmt.Sprintf("%s requires that '%s' be a string, found: %s", o.name, field.key, expressionDiagnostic(values[i])),
			)
		}
		null = null || isNull
		texts[i] = text
	}
	if null {
		return types.Null, nil
	}

	input, find, replacement := texts[0], texts[1], texts[2]
	if find != "" {
		var result strings.Builder
		for {
			at, err := stringIndex(ctx, input, find)
			if err != nil {
				return nil, err
			}
			if at < 0 {
				break
			}
			result.WriteString(input[:at])
			result.WriteString(replacement)
			input = input[at+len(find):]
			if !o.all {
				break
			}
		}
		result.WriteString(input)
		return result.String(), nil
	}
	if !o.all {
		return replacement + input, nil
	}
	if replacement == "" {
		return input, nil
	}

	// MongoDB 8.0 inserts around individual bytes when the search is empty.
	var result strings.Builder
	for i := 0; i < len(input); i++ {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		result.WriteString(replacement)
		result.WriteByte(input[i])
	}
	result.WriteString(replacement)
	return result.String(), nil
}

// check interfaces
var (
	_ Operator = (*concat)(nil)
	_ Operator = (*caseConv)(nil)
	_ Operator = (*strLen)(nil)
	_ Operator = (*strcasecmp)(nil)
	_ Operator = (*substr)(nil)
	_ Operator = (*split)(nil)
	_ Operator = (*trim)(nil)
	_ Operator = (*indexOf)(nil)
	_ Operator = (*replace)(nil)
)
