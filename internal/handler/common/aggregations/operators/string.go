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
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// stringValue reports the string form of a BSON value evaluated by an operator.
//
// isNull is true for Null (and missing values resolved to Null); isString is
// true when v is a string. When isString is true, s holds the string.
func stringValue(v any) (s string, isNull bool, isString bool) {
	switch v := v.(type) {
	case string:
		return v, false, true
	case types.NullType:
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
	var sb strings.Builder

	hasNull := false

	for _, arg := range o.args {
		v, err := evaluateExpression(arg, doc)
		if err != nil {
			return nil, err
		}

		s, isNull, isString := stringValue(v)

		switch {
		case isNull:
			hasNull = true
		case isString:
			sb.WriteString(s)
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				fmt.Sprintf("$concat only supports strings, not %s", handlerparams.AliasFromType(v)),
				"$concat",
			)
		}
	}

	if hasNull {
		return types.Null, nil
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
	v, err := evaluateExpression(o.arg, doc)
	if err != nil {
		return nil, err
	}

	s, err := coerceCaseString(v)
	if err != nil {
		return nil, err
	}

	return strings.Map(func(r rune) rune {
		if o.upper && r >= 'a' && r <= 'z' {
			return r - ('a' - 'A')
		}
		if !o.upper && r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s), nil
}

// coerceCaseString applies the string coercion used by the case operators.
func coerceCaseString(value any) (string, error) {
	switch value := value.(type) {
	case types.NullType:
		return "", nil
	case string:
		return value, nil
	case int32:
		return strconv.FormatInt(int64(value), 10), nil
	case int64:
		return strconv.FormatInt(value, 10), nil
	case float64:
		if math.IsInf(value, 1) {
			return "inf", nil
		}
		return strconv.FormatFloat(value, 'g', 6, 64), nil
	case time.Time:
		return value.UTC().Format(isoDateLayout), nil
	case types.Timestamp:
		return fmt.Sprintf("%s:%d", value.Time().Local().Format("Jan _2 15:04:05"), uint32(value)), nil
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
	v, err := EvaluateExpressionPreservingMissing(o.arg, doc)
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

	return int32(utf8.RuneCountInString(s)), nil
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
	first, err := evaluateExpression(o.args[0], doc)
	if err != nil {
		return nil, err
	}

	second, err := evaluateExpression(o.args[1], doc)
	if err != nil {
		return nil, err
	}

	a, aNull, aString := stringValue(first)
	if !aNull && !aString {
		return nil, stringTypeError("$strcasecmp", first)
	}

	b, bNull, bString := stringValue(second)
	if !bNull && !bString {
		return nil, stringTypeError("$strcasecmp", second)
	}

	switch res := strings.Compare(strings.ToUpper(a), strings.ToUpper(b)); {
	case res < 0:
		return int32(-1), nil
	case res > 0:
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
	strVal, err := evaluateExpression(o.args[0], doc)
	if err != nil {
		return nil, err
	}

	s, isNull, isString := stringValue(strVal)
	if isNull {
		return "", nil
	}

	if !isString {
		return nil, stringTypeError(o.name, strVal)
	}

	start, err := o.intArg(o.args[1], doc)
	if err != nil {
		return nil, err
	}

	length, err := o.intArg(o.args[2], doc)
	if err != nil {
		return nil, err
	}

	if start < 0 {
		return "", nil
	}

	if start > int64(len(s)) {
		return "", nil
	}

	if o.codePoints {
		return substrRunes(s, start, length), nil
	}

	return substrBytes(s, start, length), nil
}

// intArg evaluates arg and returns it as an int64, requiring a whole numeric value.
func (o *substr) intArg(arg any, doc *types.Document) (int64, error) {
	v, err := evaluateExpression(arg, doc)
	if err != nil {
		return 0, err
	}

	if isNullValue(v) {
		return 0, nil
	}

	n, err := handlerparams.GetWholeNumberParam(v)
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("%s requires numeric starting and length arguments, found: %s", o.name, handlerparams.AliasFromType(v)),
			o.name,
		)
	}

	return n, nil
}

// substrBytes returns the byte-offset substring of s starting at start with the
// given length; a negative length means the rest of the string.
func substrBytes(s string, start, length int64) string {
	if start >= int64(len(s)) {
		return ""
	}

	end := len(s)
	startInt, err := strconv.Atoi(strconv.FormatInt(start, 10))
	if err != nil {
		return ""
	}
	if length >= 0 && length < int64(end-startInt) {
		lengthInt, convErr := strconv.Atoi(strconv.FormatInt(length, 10))
		if convErr != nil {
			return s[startInt:]
		}

		end = startInt + lengthInt
	}

	return s[startInt:end]
}

// substrRunes returns the code-point-offset substring of s starting at start
// with the given length; a negative length means the rest of the string.
func substrRunes(s string, start, length int64) string {
	runes := []rune(s)

	if start >= int64(len(runes)) {
		return ""
	}

	end := len(runes)
	startInt, err := strconv.Atoi(strconv.FormatInt(start, 10))
	if err != nil {
		return ""
	}
	if length >= 0 && length < int64(end-startInt) {
		lengthInt, convErr := strconv.Atoi(strconv.FormatInt(length, 10))
		if convErr != nil {
			return string(runes[startInt:])
		}

		end = startInt + lengthInt
	}

	return string(runes[startInt:end])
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
	strVal, err := evaluateExpression(o.args[0], doc)
	if err != nil {
		return nil, err
	}

	delimVal, err := evaluateExpression(o.args[1], doc)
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

	parts := strings.Split(s, delim)

	res := types.MakeArray(len(parts))
	for _, p := range parts {
		res.Append(p)
	}

	return res, nil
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
func newTrimOp(name string, left, right bool) newOperatorFunc {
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
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				fmt.Sprintf("%s only supports an object as an argument, found %s", name, handlerparams.AliasFromType(args[0])),
				name,
			)
		}

		input, err := spec.Get("input")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrFailedToParse,
				fmt.Sprintf("%s requires an 'input' field", name),
				name,
			)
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
	return newTrimOp("$trim", true, true)(args...)
}

// newLtrim returns `$ltrim` operator.
func newLtrim(args ...any) (Operator, error) {
	return newTrimOp("$ltrim", true, false)(args...)
}

// newRtrim returns `$rtrim` operator.
func newRtrim(args ...any) (Operator, error) {
	return newTrimOp("$rtrim", false, true)(args...)
}

// asciiWhitespace is the default set of characters trimmed by the trim operators.
const asciiWhitespace = " \t\n\v\f\r"

// Process implements Operator interface.
func (o *trim) Process(doc *types.Document) (any, error) {
	inputVal, err := evaluateExpression(o.input, doc)
	if err != nil {
		return nil, err
	}

	s, isNull, isString := stringValue(inputVal)
	if isNull {
		return types.Null, nil
	}

	if !isString {
		return nil, stringTypeError(o.name, inputVal)
	}

	cutset := asciiWhitespace

	if o.chars != nil {
		charsVal, err := evaluateExpression(o.chars, doc)
		if err != nil {
			return nil, err
		}

		c, charsNull, charsString := stringValue(charsVal)

		switch {
		case charsNull:
			return types.Null, nil
		case charsString:
			cutset = c
		default:
			return nil, stringTypeError(o.name, charsVal)
		}
	}

	switch {
	case o.left && o.right:
		return strings.Trim(s, cutset), nil
	case o.left:
		return strings.TrimLeft(s, cutset), nil
	default:
		return strings.TrimRight(s, cutset), nil
	}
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
	strVal, err := evaluateExpression(o.args[0], doc)
	if err != nil {
		return nil, err
	}

	s, isNull, isString := stringValue(strVal)
	if isNull {
		return types.Null, nil
	}

	if !isString {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("%s requires a string as the first argument, found: %s", o.name, handlerparams.AliasFromType(strVal)),
			o.name,
		)
	}

	subVal, err := evaluateExpression(o.args[1], doc)
	if err != nil {
		return nil, err
	}

	sub, subNull, subString := stringValue(subVal)
	if subNull {
		return int32(-1), nil
	}

	if !subString {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("%s requires a string as the second argument, found: %s", o.name, handlerparams.AliasFromType(subVal)),
			o.name,
		)
	}

	if o.codePoints {
		return o.indexCP([]rune(s), []rune(sub), doc)
	}

	return o.indexBytes(s, sub, doc)
}

// bounds evaluates the optional start and end arguments, returning them clamped
// to [0, length].
func (o *indexOf) bounds(length int, doc *types.Document) (start, end int, err error) {
	start = 0
	end = length

	if len(o.args) >= 3 {
		v, err := evaluateExpression(o.args[2], doc)
		if err != nil {
			return 0, 0, err
		}

		if !isNullValue(v) {
			n, convErr := handlerparams.GetWholeNumberParam(v)
			if convErr != nil {
				return 0, 0, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					fmt.Sprintf("%s requires an integral starting index", o.name),
					o.name,
				)
			}

			switch {
			case n < 0:
				start = 0
			case n > int64(length):
				start = length
			default:
				start, convErr = strconv.Atoi(strconv.FormatInt(n, 10))
				if convErr != nil {
					return 0, 0, convErr
				}
			}
		}
	}

	if len(o.args) >= 4 {
		v, err := evaluateExpression(o.args[3], doc)
		if err != nil {
			return 0, 0, err
		}

		if !isNullValue(v) {
			n, convErr := handlerparams.GetWholeNumberParam(v)
			if convErr != nil {
				return 0, 0, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrTypeMismatch,
					fmt.Sprintf("%s requires an integral ending index", o.name),
					o.name,
				)
			}

			switch {
			case n < 0:
				end = 0
			case n > int64(length):
				end = length
			default:
				end, convErr = strconv.Atoi(strconv.FormatInt(n, 10))
				if convErr != nil {
					return 0, 0, convErr
				}
			}
		}
	}

	if start < 0 {
		start = 0
	}

	if start > length {
		start = length
	}

	if end > length {
		end = length
	}

	if end < start {
		end = start
	}

	return start, end, nil
}

// indexBytes returns the byte index of the first occurrence of sub in s within
// the requested bounds, or -1.
func (o *indexOf) indexBytes(s, sub string, doc *types.Document) (any, error) {
	start, end, err := o.bounds(len(s), doc)
	if err != nil {
		return nil, err
	}

	idx := strings.Index(s[start:end], sub)
	if idx < 0 {
		return int32(-1), nil
	}

	return int32(start + idx), nil
}

// indexCP returns the code-point index of the first occurrence of sub in s
// within the requested bounds, or -1.
func (o *indexOf) indexCP(s, sub []rune, doc *types.Document) (any, error) {
	start, end, err := o.bounds(len(s), doc)
	if err != nil {
		return nil, err
	}

	if len(sub) == 0 {
		return aggregationIndex(start), nil
	}

	for i := start; i+len(sub) <= end; i++ {
		if string(s[i:i+len(sub)]) == string(sub) {
			return aggregationIndex(i), nil
		}
	}

	return int32(-1), nil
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
func newReplaceOp(name string, all bool) newOperatorFunc {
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
	return newReplaceOp("$replaceOne", false)(args...)
}

// newReplaceAll returns `$replaceAll` operator.
func newReplaceAll(args ...any) (Operator, error) {
	return newReplaceOp("$replaceAll", true)(args...)
}

// Process implements Operator interface.
func (o *replace) Process(doc *types.Document) (any, error) {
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
		value, err := evaluateExpression(field.expr, doc)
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
				fmt.Sprintf("%s requires that '%s' be a string, found: %s", o.name, field.key, types.FormatAnyValue(values[i])),
			)
		}
		null = null || isNull
		texts[i] = text
	}
	if null {
		return types.Null, nil
	}

	input, find, replacement := texts[0], texts[1], texts[2]
	if !o.all {
		return strings.Replace(input, find, replacement, 1), nil
	}
	if find != "" || replacement == "" {
		return strings.ReplaceAll(input, find, replacement), nil
	}

	// MongoDB 8.0 inserts around individual bytes when the search is empty.
	var result strings.Builder
	for i := 0; i < len(input); i++ {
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
