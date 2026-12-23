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
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// defaultDateFormat is the default `$dateToString` format specifier string.
const defaultDateFormat = "%Y-%m-%dT%H:%M:%S.%LZ"

// dateError returns a MongoDB-style type mismatch error for the given operator.
func dateError(name, msg string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(
		handlererrors.ErrTypeMismatch,
		msg,
		name,
	)
}

// loadLocation resolves a MongoDB timezone identifier to a time.Location.
//
// It accepts IANA names (resolved via time.LoadLocation) and fixed UTC offsets
// such as "+05:30", "-0800" or "+05" (parsed manually to a time.FixedZone).
func loadLocation(name string) (*time.Location, error) {
	if name == "" {
		return time.UTC, nil
	}

	if loc, ok := parseFixedOffset(name); ok {
		return loc, nil
	}

	if loc, err := time.LoadLocation(name); err == nil {
		return loc, nil
	}

	return nil, fmt.Errorf("unrecognized time zone identifier: %q", name)
}

// parseFixedOffset parses a fixed UTC offset such as "+05:30", "-0800", "+05"
// into a time.Location, returning false when the string is not an offset.
func parseFixedOffset(s string) (*time.Location, bool) {
	if len(s) < 2 || (s[0] != '+' && s[0] != '-') {
		return nil, false
	}

	sign := 1
	if s[0] == '-' {
		sign = -1
	}

	body := strings.Replace(s[1:], ":", "", 1)

	var hh, mm int

	var err error

	switch len(body) {
	case 2:
		hh, err = strconv.Atoi(body)
	case 4:
		hh, err = strconv.Atoi(body[:2])
		if err == nil {
			mm, err = strconv.Atoi(body[2:])
		}
	default:
		return nil, false
	}

	if err != nil || hh > 23 || mm > 59 {
		return nil, false
	}

	return time.FixedZone(s, sign*(hh*3600+mm*60)), true
}

func isDateExtraction(name string) bool {
	switch name {
	case "$year", "$month", "$dayOfMonth", "$dayOfWeek", "$dayOfYear", "$hour", "$minute", "$second", "$millisecond", "$week", "$isoDayOfWeek", "$isoWeek", "$isoWeekYear":
		return true
	}
	return false
}

// parseDateExtraction normalizes the scalar and one-element array forms.
// A document inside an argument array is a date expression, not an option list.
func parseDateExtraction(name string, arg any) (*types.Document, error) {
	spec, ok := arg.(*types.Document)
	if !ok || IsOperator(spec) {
		if arr, ok := arg.(*types.Array); ok {
			if arr.Len() != 1 {
				return nil, handlererrors.NewCommandErrorMsg(40536, fmt.Sprintf("%s accepts exactly one argument if given an array, but was given %d", name, arr.Len()))
			}
			arg = must.NotFail(arr.Get(0))
		}
		spec = must.NotFail(types.NewDocument("date", arg))
	}
	for _, key := range spec.Keys() {
		if key != "date" && key != "timezone" {
			return nil, handlererrors.NewCommandErrorMsg(40535, fmt.Sprintf("unrecognized option to %s: %q", name, key))
		}
		if err := validateUnfoldedExpression(context.Background(), must.NotFail(spec.Get(key))); err != nil {
			return nil, err
		}
	}
	if !spec.Has("date") {
		return nil, handlererrors.NewCommandErrorMsg(40539, fmt.Sprintf("missing 'date' argument to %s, provided: %s: %s", name, name, types.FormatAnyValue(spec)))
	}
	return spec, nil
}

func extractionZone(name string, v any) (*time.Location, error) {
	if _, ok := v.(string); !ok {
		return nil, handlererrors.NewCommandErrorMsg(40533, fmt.Sprintf("%s requires a string for the timezone argument, but was given a %s (%s)", name, handlerparams.AliasFromType(v), types.FormatAnyValue(v)))
	}
	return dateArithmeticZone(v)
}

func resolveDate(ctx context.Context, name string, arg any, doc *types.Document) (t time.Time, isNull bool, err error) {
	dateExpr := arg
	var tzExpr any
	if d, ok := arg.(*types.Document); ok && !IsOperator(d) && d.Has("date") {
		dateExpr = must.NotFail(d.Get("date"))
		tzExpr, _ = d.Get("timezone")
	}
	dv, err := EvaluateExpressionContext(ctx, dateExpr, doc)
	if err != nil {
		return t, false, err
	}
	if isNullValue(dv) {
		return t, true, nil
	}
	switch dv.(type) {
	case time.Time, types.ObjectID, types.Timestamp:
	default:
		return t, false, handlererrors.NewCommandErrorMsg(16006, "can't convert from BSON type "+handlerparams.AliasFromType(dv)+" to Date")
	}
	converted, err := toDateValueConv(dv)
	if err != nil {
		return t, false, err
	}
	loc := time.UTC
	if tzExpr != nil {
		tz, err := EvaluateExpressionContext(ctx, tzExpr, doc)
		if err != nil {
			return t, false, err
		}
		if isNullValue(tz) {
			return t, true, nil
		}
		loc, err = extractionZone(name, tz)
		if err != nil {
			return t, false, err
		}
	}
	return converted.(time.Time).In(loc), false, nil
}

// weekNumber returns the MongoDB `$week` number: weeks start on Sunday and week
// 1 begins with the first Sunday of the year; earlier days are in week 0.
func weekNumber(t time.Time) int {
	return (t.YearDay() + 6 - int(t.Weekday())) / 7
}

// isoDayOfWeek returns the ISO 8601 day of week (Monday = 1 ... Sunday = 7).
func isoDayOfWeek(t time.Time) int {
	if wd := int(t.Weekday()); wd != 0 {
		return wd
	}

	return 7
}

// dateExtract represents the family of single-argument date extraction
// operators such as `$year`, `$month`, `$hour` and `$isoWeek`.
type dateExtract struct {
	name    string
	arg     any
	extract func(time.Time) int
}

// newDateExtract returns a constructor for the extraction operator with the
// given name and extraction function.
func newDateExtract(name string, extract func(time.Time) int) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 arguments. %d were passed in.", name, len(args)),
			)
		}

		return &dateExtract{name: name, arg: args[0], extract: extract}, nil
	}
}

// Process implements Operator interface.
func (o *dateExtract) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateExtract) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	t, isNull, err := resolveDate(ctx, o.name, o.arg, doc)
	if err != nil {
		return nil, err
	}

	if isNull {
		return types.Null, nil
	}

	if o.name == "$isoWeekYear" {
		return int64(o.extract(t)), nil
	}
	return int32(o.extract(t)), nil
}

// newYear returns `$year` operator.
func newYear(args ...any) (Operator, error) {
	return newDateExtract("$year", func(t time.Time) int { return t.Year() })(args...)
}

// newMonth returns `$month` operator.
func newMonth(args ...any) (Operator, error) {
	return newDateExtract("$month", func(t time.Time) int { return int(t.Month()) })(args...)
}

// newDayOfMonth returns `$dayOfMonth` operator.
func newDayOfMonth(args ...any) (Operator, error) {
	return newDateExtract("$dayOfMonth", func(t time.Time) int { return t.Day() })(args...)
}

// newHour returns `$hour` operator.
func newHour(args ...any) (Operator, error) {
	return newDateExtract("$hour", func(t time.Time) int { return t.Hour() })(args...)
}

// newMinute returns `$minute` operator.
func newMinute(args ...any) (Operator, error) {
	return newDateExtract("$minute", func(t time.Time) int { return t.Minute() })(args...)
}

// newSecond returns `$second` operator.
func newSecond(args ...any) (Operator, error) {
	return newDateExtract("$second", func(t time.Time) int { return t.Second() })(args...)
}

// newMillisecond returns `$millisecond` operator.
func newMillisecond(args ...any) (Operator, error) {
	return newDateExtract("$millisecond", func(t time.Time) int { return t.Nanosecond() / 1e6 })(args...)
}

// newDayOfWeek returns `$dayOfWeek` operator (Sunday = 1 ... Saturday = 7).
func newDayOfWeek(args ...any) (Operator, error) {
	return newDateExtract("$dayOfWeek", func(t time.Time) int { return int(t.Weekday()) + 1 })(args...)
}

// newDayOfYear returns `$dayOfYear` operator.
func newDayOfYear(args ...any) (Operator, error) {
	return newDateExtract("$dayOfYear", func(t time.Time) int { return t.YearDay() })(args...)
}

// newWeek returns `$week` operator.
func newWeek(args ...any) (Operator, error) {
	return newDateExtract("$week", weekNumber)(args...)
}

// newIsoDayOfWeek returns `$isoDayOfWeek` operator.
func newIsoDayOfWeek(args ...any) (Operator, error) {
	return newDateExtract("$isoDayOfWeek", isoDayOfWeek)(args...)
}

// newIsoWeek returns `$isoWeek` operator.
func newIsoWeek(args ...any) (Operator, error) {
	return newDateExtract("$isoWeek", func(t time.Time) int {
		_, w := t.ISOWeek()
		return w
	})(args...)
}

// newIsoWeekYear returns `$isoWeekYear` operator.
func newIsoWeekYear(args ...any) (Operator, error) {
	return newDateExtract("$isoWeekYear", func(t time.Time) int {
		y, _ := t.ISOWeek()
		return y
	})(args...)
}

// dateToString represents `$dateToString` operator.
type dateToString struct {
	date     any
	format   any
	timezone any
	onNull   any
	hasNull  bool
}

// newDateToString returns `$dateToString` operator.
//
// The specification document has the shape
// `{date: <expr>, format?: <expr>, timezone?: <expr>, onNull?: <expr>}`.
func newDateToString(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, handlererrors.NewCommandErrorMsg(18629, "$dateToString only supports an object as its argument")
	}
	return parseDateToString(args[0], func(any) error { return nil })
}

func parseDateToString(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(18629, "$dateToString only supports an object as its argument")
	}
	for _, key := range spec.Keys() {
		switch key {
		case "date", "format", "timezone", "onNull":
			if err := validate(must.NotFail(spec.Get(key))); err != nil {
				return nil, err
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(18534, "Unrecognized argument to $dateToString: "+key)
		}
	}
	date, err := spec.Get("date")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(18628, "Missing 'date' parameter to $dateToString")
	}
	op := &dateToString{date: date}

	if spec.Has("format") {
		op.format = must.NotFail(spec.Get("format"))
	}

	if spec.Has("timezone") {
		op.timezone = must.NotFail(spec.Get("timezone"))
	}

	if spec.Has("onNull") {
		op.onNull = must.NotFail(spec.Get("onNull"))
		op.hasNull = true
	}

	return op, nil
}

// Process implements Operator interface.
func (o *dateToString) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateToString) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	dv, err := EvaluateExpressionContext(ctx, o.date, doc)
	if err != nil {
		return nil, err
	}
	format := defaultDateFormat
	nullOption := false
	if o.format != nil {
		v, err := EvaluateExpressionContext(ctx, o.format, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			nullOption = true
		} else {
			var ok bool
			format, ok = v.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(18533, fmt.Sprintf("$dateToString requires that 'format' be a string, found: %s with value %s", handlerparams.AliasFromType(v), types.FormatAnyValue(v)))
			}
			if err := validateDateFormat(format, "bBYmdHMSLjwUGVuzZ%"); err != nil {
				return nil, err
			}
		}
	}
	loc := time.UTC
	if o.timezone != nil {
		tz, err := EvaluateExpressionContext(ctx, o.timezone, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(tz) {
			nullOption = true
		} else {
			loc, err = dateArithmeticZone(tz)
			if err != nil {
				return nil, err
			}
			// Named zones use local formatting even when their current offset is zero.
			if o.format == nil && loc != time.UTC {
				_, fixed := parseFixedOffset(tz.(string))
				if _, offset := time.Unix(0, 0).In(loc).Zone(); !fixed || offset != 0 {
					format = strings.TrimSuffix(format, "Z")
				}
			}
		}
	}
	if isNullValue(dv) {
		return o.nullResult(ctx, doc)
	}
	if nullOption {
		return types.Null, nil
	}
	switch dv.(type) {
	case time.Time, types.ObjectID, types.Timestamp:
	default:
		return nil, handlererrors.NewCommandErrorMsg(16006, "can't convert from BSON type "+handlerparams.AliasFromType(dv)+" to Date")
	}
	converted, err := toDateValueConv(dv)
	if err != nil {
		return nil, err
	}
	return formatMongoDate(converted.(time.Time).In(loc), format), nil
}

func (o *dateToString) nullResult(ctx context.Context, doc *types.Document) (any, error) {
	if o.hasNull {
		return EvaluateExpressionContext(ctx, o.onNull, doc)
	}

	return types.Null, nil
}

// formatMongoDate formats t according to the MongoDB `$dateToString` format
// specifiers.
func formatMongoDate(t time.Time, format string) string {
	_, offsetSec := t.Zone()

	sign := "+"
	if offsetSec < 0 {
		sign = "-"
		offsetSec = -offsetSec
	}

	offHH := offsetSec / 3600
	offMM := (offsetSec % 3600) / 60

	isoYear, isoWeek := t.ISOWeek()

	var b strings.Builder

	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 >= len(format) {
			b.WriteByte(format[i])
			continue
		}

		i++

		switch format[i] {
		case 'b':
			b.WriteString(t.Month().String()[:3])
		case 'B':
			b.WriteString(t.Month().String())
		case 'Y':
			fmt.Fprintf(&b, "%04d", t.Year())
		case 'm':
			fmt.Fprintf(&b, "%02d", int(t.Month()))
		case 'd':
			fmt.Fprintf(&b, "%02d", t.Day())
		case 'H':
			fmt.Fprintf(&b, "%02d", t.Hour())
		case 'M':
			fmt.Fprintf(&b, "%02d", t.Minute())
		case 'S':
			fmt.Fprintf(&b, "%02d", t.Second())
		case 'L':
			fmt.Fprintf(&b, "%03d", t.Nanosecond()/1e6)
		case 'j':
			fmt.Fprintf(&b, "%03d", t.YearDay())
		case 'w':
			fmt.Fprintf(&b, "%d", int(t.Weekday())+1)
		case 'U':
			fmt.Fprintf(&b, "%02d", weekNumber(t))
		case 'G':
			fmt.Fprintf(&b, "%04d", isoYear)
		case 'V':
			fmt.Fprintf(&b, "%02d", isoWeek)
		case 'u':
			fmt.Fprintf(&b, "%d", isoDayOfWeek(t))
		case 'z':
			fmt.Fprintf(&b, "%s%02d%02d", sign, offHH, offMM)
		case 'Z':
			_, offset := t.Zone()
			fmt.Fprintf(&b, "%d", offset/60)
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte('%')
			b.WriteByte(format[i])
		}
	}

	return b.String()
}

// dateFromString represents `$dateFromString` operator.
type dateFromString struct {
	dateString any
	format     any
	timezone   any
	onError    any
	onNull     any
	hasError   bool
	hasNull    bool
}

// newDateFromString returns `$dateFromString` operator.
//
// The specification document has the shape
// `{dateString: <expr>, format?: <expr>, timezone?: <expr>, onError?: <expr>, onNull?: <expr>}`.
func newDateFromString(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$dateFromString",
			fmt.Sprintf("Expression $dateFromString takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseDateFromString(args[0], func(any) error { return nil })
}

func parseDateFromString(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40540, "$dateFromString only supports an object as an argument, found: "+handlerparams.AliasFromType(expr))
	}
	for _, key := range spec.Keys() {
		switch key {
		case "dateString", "timezone", "format", "onNull", "onError":
			if err := validate(must.NotFail(spec.Get(key))); err != nil {
				return nil, err
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(40541, "Unrecognized argument to $dateFromString: "+key)
		}
	}
	dateString, err := spec.Get("dateString")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40542, "Missing 'dateString' parameter to $dateFromString")
	}
	op := &dateFromString{dateString: dateString}

	if spec.Has("format") {
		op.format = must.NotFail(spec.Get("format"))
	}

	if spec.Has("timezone") {
		op.timezone = must.NotFail(spec.Get("timezone"))
	}

	if spec.Has("onError") {
		op.onError = must.NotFail(spec.Get("onError"))
		op.hasError = true
	}

	if spec.Has("onNull") {
		op.onNull = must.NotFail(spec.Get("onNull"))
		op.hasNull = true
	}

	return op, nil
}

// Process implements Operator interface.
func (o *dateFromString) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateFromString) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	sv, err := EvaluateExpressionContext(ctx, o.dateString, doc)
	if err != nil {
		return nil, err
	}

	var format string
	nullOption := false
	if o.format != nil {
		v, err := EvaluateExpressionContext(ctx, o.format, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			nullOption = true
		} else {
			var ok bool
			format, ok = v.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(40684, fmt.Sprintf("$dateFromString requires that 'format' be a string, found: %s with value %s", handlerparams.AliasFromType(v), types.FormatAnyValue(v)))
			}
			if err := validateDateFormat(format, "bBYmdHMSLjGVuzZ%"); err != nil {
				return nil, err
			}
		}
	}
	loc := time.UTC
	if o.timezone != nil {
		v, err := EvaluateExpressionContext(ctx, o.timezone, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			nullOption = true
		} else {
			loc, err = dateArithmeticZone(v)
			if err != nil {
				return nil, err
			}
			if _, fixed := parseFixedOffset(v.(string)); fixed {
				if _, offset := time.Unix(0, 0).In(loc).Zone(); offset == 0 {
					loc = time.UTC
				}
			}
		}
	}
	if isNullValue(sv) {
		if o.hasNull {
			return EvaluateExpressionContext(ctx, o.onNull, doc)
		}
		return types.Null, nil
	}
	s, ok := sv.(string)
	if !ok {
		return o.errorResult(ctx, doc, handlererrors.NewCommandErrorMsg(conversionFailure, fmt.Sprintf("$dateFromString requires that 'dateString' be a string, found: %s with value %s", handlerparams.AliasFromType(sv), types.FormatAnyValue(sv))))
	}
	if nullOption {
		return types.Null, nil
	}
	var t time.Time
	if o.format != nil {
		t, err = parseFormattedDate(s, format, loc)
	} else {
		t, err = parseDateString(s, loc)
	}
	if err != nil {
		return o.errorResult(ctx, doc, handlererrors.NewCommandErrorMsg(conversionFailure, err.Error()))
	}
	return t.UTC(), nil
}

// errorResult returns the configured onError value, or the given error.
func (o *dateFromString) errorResult(ctx context.Context, doc *types.Document, err error) (any, error) {
	if o.hasError {
		return EvaluateExpressionContext(ctx, o.onError, doc)
	}

	return nil, err
}

// Normalize ISO calendar and week notation before resolving the wall
// clock. Week dates must first be mapped to a calendar day in UTC so a
// local offset cannot move them into the previous day.
var automaticISO = regexp.MustCompile(
	`^([0-9]{4})(?:-?W([0-9]{2})(?:-?([0-7]))?|-([0-9]{1,2})-([0-9]{1,2})|([0-9]{2})([0-9]{1,2})|-([0-9]{3}))` +
		`(?:[Tt ]([0-9]{1,2}:[0-9]{1,2}(?::[0-9]{1,2}(?:[.,][0-9]*)?)?|[0-9]+(?:[. ][0-9]+)?))?` +
		`([Zz]|[+-][0-9]{1,2}(?::?[0-9]{2})?| UTC| GMT)?$`)
var weekToken = regexp.MustCompile(`^[0-9]{4}-?([Ww])([0-9]{1,2})(-?[0-9])?([Tt][0-9]{2}:[0-9]{2}(?::[0-9]{2})?)?([Zz])?$`)

// When a week token fails, the scanner treats W as a zone and a
// separated weekday as a second offset. Offset warnings come last.
func malformedWeek(input string) error {
	m := weekToken.FindStringSubmatch(input)
	if m == nil {
		return nil
	}
	week, _ := strconv.Atoi(m[2])
	if m[1] == "W" && len(m[2]) == 2 && week >= 1 && week <= 53 {
		return nil
	}
	var issues dateParseIssues
	i := 4
	if input[i] == '-' {
		issues.add(i, "Unexpected character", input[i])
		i++
	}
	i++
	for end := i + len(m[2]); i < end; i++ {
		issues.add(i, "Unexpected character", input[i])
	}
	offset := i
	if len(m[3]) == 1 {
		issues.add(i, "Unexpected character", input[i])
	}
	i += len(m[3])
	if m[4] != "" {
		issues.add(i, "Double time specification", input[i])
		i += len(m[4])
	}
	if m[5] != "" {
		issues.add(i, "Double timezone specification", input[i])
	}
	if len(m[3]) == 2 {
		issues.add(offset, "Double timezone specification", '-')
	}
	return issues.finish(input, len(input), false, false)
}

var automaticMonth = regexp.MustCompile(`^([0-9]{4})-([0-9]{1,2})([Zz]?)$`)

// A compact calendar date may be followed directly by a compact clock.
// Preserve the original byte offsets for conversion diagnostics.
var joinedCalendarClock = regexp.MustCompile(`^[0-9]{9}`)

// compactCalendarLength returns the longest lexical calendar token.
// Zero months and days are consumed here and validated after scanning.
func compactCalendarLength(s string) int {
	n := 0
	for n < len(s) && n < 8 && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	switch {
	case n == 8 && s[4:6] <= "12" && s[6:8] <= "31":
		return 8
	case n >= 7 && s[4:7] >= "001" && s[4:7] <= "366":
		return 7
	default:
		return 0
	}
}

var shortCompactToken = regexp.MustCompile(`^([0-9]{4,8})(?:([Tt ]+)[0-9:]+)?(?:[Zz]|[+-][0-9]{2}:?[0-9]{2})?$`)

// When there is no calendar token, a clock takes precedence over a
// four-digit year. Neither can supply a complete date by itself.
func incompleteCompactDate(input, digits, separator string) error {
	var issues dateParseIssues
	used := 4
	clock := digits[:2] <= "24" && digits[2:4] <= "59"
	badTime := clock && digits[:2] == "24"
	if clock && len(digits) >= 6 && digits[4:6] <= "60" {
		used = 6
		badTime = badTime || digits[4:6] == "60"
	}
	if len(digits)-used == 4 {
		used += 4
	}
	for i := used; i < len(digits); i++ {
		issues.add(i, "Unexpected character", digits[i])
	}
	if clock && separator != "" {
		pos := len(digits)
		if separator[0] == ' ' {
			pos += len(separator)
		}
		if separator[0] != ' ' || len(input)-pos >= 6 {
			issues.add(pos, "Double time specification", input[pos])
		}
	}
	if err := issues.finish(input, len(input)+1, badTime, false); err != nil {
		return err
	}
	return fmt.Errorf("an incomplete date/time string has been found, with elements missing: %q", input)
}

func normalizeAutomaticISO(s, original string) (string, error) {
	if m := shortCompactToken.FindStringSubmatch(s); m != nil && compactCalendarLength(m[1]) == 0 && !automaticMonth.MatchString(s) {
		return "", incompleteCompactDate(original, m[1], m[2])
	}
	if month := automaticMonth.FindStringSubmatch(s); month != nil {
		s = month[1] + "-" + month[2] + "-01" + month[3]
	}
	joined := joinedCalendarClock.MatchString(s)
	if joined {
		s = s[:8] + " " + s[8:]
	}
	m := automaticISO.FindStringSubmatch(s)
	if m == nil {
		return s, nil
	}
	var date string
	switch {
	case m[2] != "":
		year, _ := strconv.Atoi(m[1])
		week, _ := strconv.Atoi(m[2])
		if week < 1 || week > 53 {
			return "", fmt.Errorf("invalid ISO week in %q", s)
		}
		day := 1
		if m[3] != "" {
			day, _ = strconv.Atoi(m[3])
		}
		date = isoPartsToTime(year, week, day, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	case m[8] != "":
		// Like YYYYDDD, automatic YYYY-DDD sets the January day.
		// Outside 001..366 the scanner falls back to a month token.
		ordinal, _ := strconv.Atoi(m[8])
		date = m[1] + "-01-" + m[8][1:]
		if ordinal == 0 || ordinal > 31 {
			var issues dateParseIssues
			if ordinal == 0 {
				issues.add(7, "Unexpected character", s[7])
			} else if ordinal > 366 {
				issues.add(6, "Unexpected character", s[6])
				issues.add(7, "Unexpected character", s[7])
			}
			badTime := false
			if strings.Contains(m[9], ":") {
				_, badTime = issues.automaticClock(m[9], len(s)-len(m[10])-len(m[9]), &date)
			}
			return "", issues.finish(original, len(original)+1, badTime, ordinal <= 366)
		}
	case m[4] != "":
		date = fmt.Sprintf("%s-%02s-%02s", m[1], m[4], m[5])
	default:
		// A seven-digit token is read as a year and a day in January.
		// An invalid MMDD can leave that token followed by one stray digit.
		if len(m[7]) == 1 || m[6] > "12" || m[7] > "31" {
			ordinal, _ := strconv.Atoi(m[6] + m[7][:1])
			if ordinal >= 1 && ordinal <= 366 {
				var issues dateParseIssues
				if len(m[7]) == 2 {
					issues.add(7, "Unexpected character", m[7][1])
				}
				if err := issues.finish(original, len(original)+1, false, ordinal > 31); err != nil {
					return "", err
				}
				date = fmt.Sprintf("%s-01-%02d", m[1], ordinal)
				break
			}
			return "", incompleteCompactDate(original, m[1]+m[6]+m[7], "")
		}
		date = m[1] + "-" + m[6] + "-" + m[7]
	}
	clock, zone := m[9], m[10]
	if strings.Contains(clock, ":") {
		var issues dateParseIssues
		start := len(s) - len(zone) - len(clock)
		var badTime bool
		clock, badTime = issues.automaticClock(clock, start, &date)
		if badTime || issues.Len() != 0 {
			_, dayErr := time.Parse("2006-01-02", date)
			return "", issues.finish(original, len(original)+1, badTime, dayErr != nil)
		}
	} else if clock != "" {
		start := len(s) - len(zone) - len(clock)
		hasT := s[start-1] != ' '
		if joined {
			start--
		}
		var issues dateParseIssues
		var badTime bool
		clock, badTime = issues.compactClock(clock, start, hasT, &date)
		_, dayErr := time.Parse("2006-01-02", date)
		if err := issues.finish(original, len(original)+1, badTime, dayErr != nil); err != nil {
			return "", err
		}
		// MongoDB's four-digit automatic clock is ten seconds before
		// HH:MM:00. Adjust wall time before resolving a zone or offset.
		if len(clock) == 4 {
			wall, err := time.Parse("2006-01-02T1504", date+"T"+clock)
			if err == nil {
				adjusted := wall.Add(-10 * time.Second)
				date, clock = adjusted.Format("2006-01-02"), adjusted.Format("15:04:05")
			} else {
				clock = clock[:2] + ":" + clock[2:]
			}
		}
	}
	if clock == "" && zone != "" {
		clock = "00:00"
	}
	if clock != "" {
		date += "T" + clock
	}
	switch zone {
	case "z", " UTC", " GMT":
		zone = "Z"
	case "", "Z":
	default:
		digits := strings.ReplaceAll(zone[1:], ":", "")
		if len(digits) <= 2 {
			digits += "00"
		}
		if len(digits) == 3 {
			digits = "0" + digits
		}
		if digits[2:] > "59" {
			return "", fmt.Errorf("invalid time zone minutes in %q", s)
		}
		zone = zone[:1] + digits[:2] + ":" + digits[2:]
	}
	return date + zone, nil
}

// dateZoneConflict distinguishes numeric offsets from named zones in conversion errors.
func dateZoneConflict(zone string) error {
	if zone == "" {
		return fmt.Errorf("you cannot pass in a date/time string with GMT offset together with a timezone argument")
	}
	return fmt.Errorf("you cannot pass in a date/time string with time zone information ('%s') together with a timezone argument", zone)
}

// parseDateString implements the automatic formats shared by $dateFromString,
// $toDate and $convert. Parse wall times in UTC first to retain skipped hours.
func parseDateString(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, fmt.Errorf("Error parsing date string ''; 0: Empty string '\x00'")
	}
	original := strings.TrimSpace(s)
	if strings.ContainsAny(original, "Ww") {
		if err := malformedWeek(original); err != nil {
			return time.Time{}, err
		}
	}
	s, loc, err := splitDateZone(original, loc)
	if err != nil {
		return time.Time{}, err
	}
	s, err = normalizeAutomaticISO(s, original)
	if err != nil {
		return time.Time{}, err
	}
	for _, layout := range []string{
		time.RFC3339Nano, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04Z07:00",
		"2006-01-02 15:04:05Z07:00", "2006-01-02 15:04:05Z0700",
		"2006-01-02 15:04:05 -0700", time.RFC1123Z,
	} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			if loc != time.UTC {
				if strings.HasSuffix(s, "Z") {
					return time.Time{}, dateZoneConflict("Z")
				}
				return time.Time{}, dateZoneConflict("")
			}
			return t, nil
		}
	}
	if strings.HasSuffix(s, " UTC") || strings.HasSuffix(s, " GMT") {
		if loc != time.UTC {
			return time.Time{}, dateZoneConflict(s[len(s)-3:])
		}
		s = s[:len(s)-4]
	}
	for _, layout := range []string{
		"2006-1-2", "2006-1-2T15:04:05", "2006-1-2T15:04",
		"2006-1-2 15:04:05", "2006-1-2 15:04",
		"20060102", "2006/1/2", "1/2/2006", "2-1-2006",
		"Jan 2, 2006", "January 2, 2006", "Jan 2 2006", "January 2 2006",
		"2 Jan 2006", "2 January 2006", "Jan 2 2006 3:04pm", "January 2 2006 3:04pm",
		"Mon, 02 Jan 2006 15:04:05",
	} {
		if wall, err := time.Parse(layout, s); err == nil {
			return parsedWallTime(wall, loc), nil
		}
	}
	if m := automaticISO.FindStringSubmatch(original); m != nil {
		var issues dateParseIssues
		badDay := false
		if m[2] == "" {
			year, _ := strconv.Atoi(m[1])
			month, _ := strconv.Atoi(m[4] + m[6])
			day, _ := strconv.Atoi(m[5] + m[7])
			// The automatic parser leaves the last digit of an oversized
			// calendar token for the next scan.
			if month > 12 && m[4] != "" {
				issues.add(6, "Unexpected character", m[4][1])
				month /= 10
			}
			if day > 31 && m[5] != "" {
				issues.add(7+len(m[4]), "Unexpected character", m[5][1])
				day /= 10
			}
			badDay = !validCalendarDay(year, time.Month(month), day)
		}
		if err := issues.finish(original, len(original)+1, false, badDay); err != nil {
			return time.Time{}, err
		}
	}
	if err := malformedClock(original); err != nil {
		return time.Time{}, err
	}
	return time.Time{}, fmt.Errorf("Error parsing date string %s; unsupported format", quoteDiagnostic(original))
}

// Collect scanner errors before reporting time and calendar validation.
// Automatic parsing advances past the terminator. Explicit formats stop
// at the first unconsumed byte.
const maxDateDiagnosticBytes = 64 * 1024

type dateParseIssues struct{ strings.Builder }

func (d *dateParseIssues) add(pos int, reason string, ch byte) {
	// A long sequence of mismatched literals can generate one diagnostic
	// per byte. Bound the expansion to the validation details budget.
	if d.Len() >= maxDateDiagnosticBytes {
		return
	}
	fmt.Fprintf(&d.Builder, "; %d: %s '%c'", pos, reason, ch)
}

func (d *dateParseIssues) finish(input string, pos int, badTime, badDay bool) error {
	var ch byte
	if pos < len(input) {
		ch = input[pos]
		d.add(pos, "Trailing data", ch)
	}
	if badTime {
		d.add(pos, "The parsed time was invalid", ch)
	}
	if badDay {
		d.add(pos, "The parsed date was invalid", ch)
	}
	if d.Len() == 0 {
		return nil
	}
	return fmt.Errorf("Error parsing date string '%s'%s", input, d.String())
}

// A second compact calendar token wins over a shorter clock unless
// an explicit T introduced the clock. Continue scanning for more dates.
func (d *dateParseIssues) repeatedCalendar(clock string, start int) bool {
	pos := 0
	for pos < len(clock) && d.Len() < maxDateDiagnosticBytes {
		n := compactCalendarLength(clock[pos:])
		if n == 0 {
			break
		}
		d.add(start+pos, "Double date specification", clock[pos])
		pos += n
		for pos < len(clock) && clock[pos] == ' ' {
			pos++
		}
	}
	if pos == 0 {
		return false
	}
	// A complete trailing clock or year consumes digits without another
	// calendar diagnostic. Report any remaining unmatched bytes.
	rest := clock[pos:]
	if len(rest) >= 6 && rest[:2] <= "24" && rest[2:4] <= "59" && rest[4:6] <= "60" {
		pos += 6
	} else if len(rest) >= 4 {
		pos += 4
	}
	for ; pos < len(clock) && d.Len() < maxDateDiagnosticBytes; pos++ {
		d.add(start+pos, "Unexpected character", clock[pos])
	}
	return true
}

// compactClock consumes the longest recognized compact time token.
// The five-digit token matches HMMSS but is read as HHMM followed by
// one second digit. A four-digit token needs a separate wall adjustment.
func (d *dateParseIssues) compactClock(clock string, start int, hasT bool, date *string) (string, bool) {
	if !hasT && d.repeatedCalendar(clock, start) {
		return "", false
	}
	digits := clock
	if i := strings.IndexAny(clock, ". "); i >= 0 {
		digits = clock[:i]
	}
	two := func(i int) int { return int(digits[i]-'0')*10 + int(digits[i+1]-'0') }
	n := len(digits)
	used := 0
	var normalized string
	switch {
	case n >= 6 && two(0) <= 24 && two(2) < 60 && two(4) <= 60:
		used = 6
		normalized = digits[:2] + ":" + digits[2:4] + ":" + digits[4:6]
	case hasT && n >= 5 && two(1) < 60 && two(3) <= 60:
		used = 5
		normalized = digits[:2] + ":" + digits[2:4] + ":0" + digits[4:5]
	case n >= 4 && two(0) <= 24 && two(2) < 60:
		used = 4
		normalized = digits[:4]
	case hasT && n >= 2 && two(0) <= 24:
		used = 2
		normalized = digits[:2] + ":00"
	case hasT:
		used = 1
		normalized = "0" + digits[:1] + ":00"
	}
	badTime := used >= 2 && two(0) > 23 || used >= 4 && two(2) > 59 || used == 6 && two(4) > 59
	// Without T an invalid HHMM token can instead supply a year.
	// Once a clock has been consumed a second four-digit token
	// also replaces the year, even when it follows a period.
	pos := used
	if pos < len(clock) && (clock[pos] == '.' || clock[pos] == ' ') {
		pos++
	}
	rest := clock[pos:]
	if used == 6 && d.repeatedCalendar(rest, start+pos) {
		return normalized, badTime
	}
	if len(rest) >= 4 && (used == 0 || used == 6) && !strings.ContainsAny(rest[:4], ". ") {
		if used == 6 && len(rest) >= 6 && rest[:2] <= "24" && rest[2:4] <= "59" && rest[4:6] <= "60" {
			d.add(start+pos, "Double time specification", rest[0])
			pos += 6
		} else {
			*date = rest[:4] + (*date)[4:]
			pos += 4
		}
	}
	for i := pos; i < len(clock) && d.Len() < maxDateDiagnosticBytes; i++ {
		if clock[i] != '.' && clock[i] != ' ' {
			d.add(start+i, "Unexpected character", clock[i])
		}
	}
	return normalized, badTime
}

// Normalize a colon clock only after recording positions in the original text.
func (d *dateParseIssues) automaticClock(clock string, start int, date *string) (string, bool) {
	whole, fraction, _ := strings.Cut(clock, ".")
	if i := strings.IndexByte(clock, ','); i >= 0 {
		whole, fraction = clock[:i], clock[i+1:]
	}
	fields := strings.Split(whole, ":")
	h, _ := strconv.Atoi(fields[0])
	m, _ := strconv.Atoi(fields[1])
	if h > 24 {
		d.add(start+1, "Double time specification", fields[0][1])
	}
	minute := start + len(fields[0]) + 1
	if m > 59 {
		reason := "Unexpected character"
		if len(fields) == 3 {
			reason = "Double time specification"
		}
		d.add(minute+1, reason, fields[1][1])
	}
	bad := h == 24
	if len(fields) == 3 {
		sec, _ := strconv.Atoi(fields[2])
		if sec > 60 || sec == 60 && m > 59 {
			d.add(start+len(whole)-1, "Unexpected character", fields[2][1])
		} else if sec == 60 && h <= 24 {
			bad = true
		}
	}
	for i, f := range fields {
		if len(f) == 1 {
			fields[i] = "0" + f
		}
	}
	normalized := strings.Join(fields, ":")
	if fraction != "" {
		if len(whole) == 8 && clock[8] == '.' {
			normalized += "." + fraction
		} else if len(fraction) == 4 {
			*date = fraction + (*date)[4:]
		} else {
			for i := 0; i < len(fraction) && d.Len() < maxDateDiagnosticBytes; i++ {
				d.add(start+len(whole)+1+i, "Unexpected character", fraction[i])
			}
		}
	}
	return normalized, bad
}

var (
	calendarPrefix = regexp.MustCompile(`^([0-9]{4})-?([0-9]{2})-?([0-9]{2})([Tt ])`)
	clockToken     = regexp.MustCompile(`^[0-9]{1,2}:[0-9]{1,2}(?::[0-9]{1,2}(?:[.][0-9]*)?)?`)
	zoneToken      = regexp.MustCompile(`^[a-zA-Z]+`)
)

// On a malformed clock the automatic parser still recognizes complete
// clock prefixes and timezone abbreviations. Keep the unconsumed bytes
// in input order, including a second zone after an unknown identifier.
func malformedClock(input string) error {
	prefix := calendarPrefix.FindStringSubmatch(input)
	if prefix == nil || !strings.Contains(input[len(prefix[0]):], ":") {
		return nil
	}
	var d dateParseIssues
	pos := len(prefix[0])
	hasTime, hasZone := false, false
	if prefix[4] != " " {
		if pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
			if clockToken.FindString(input[pos:]) == "" {
				hasTime = true
				pos++
				if pos < len(input) && input[pos] >= '0' && input[pos] <= '9' {
					pos++
				}
			}
		} else {
			pos--
		}
	}
	for pos < len(input) && d.Len() < maxDateDiagnosticBytes {
		rest := input[pos:]
		if token := clockToken.FindString(rest); token != "" {
			hour, _, _ := strings.Cut(token, ":")
			if len(hour) == 1 || hour <= "24" {
				if hasTime {
					d.add(pos, "Double time specification", rest[0])
				}
				hasTime = true
				pos += len(token)
				continue
			}
		}
		if zone := zoneToken.FindString(rest); zone != "" {
			if hasZone {
				d.add(pos, "Double timezone specification", rest[0])
			} else if _, ok := dateZoneSeconds[strings.ToUpper(zone)]; !ok {
				d.add(pos, "passing a time zone identifier as part of the string is not allowed", rest[0])
			}
			hasZone = true
			pos += len(zone)
			continue
		}
		switch rest[0] {
		case '+', '-':
			if hasZone {
				d.add(pos, "Double timezone specification", rest[0])
			}
			pos = len(input)
			continue
		case ' ', '.', ',':
		default:
			d.add(pos, "Unexpected character", rest[0])
		}
		pos++
	}
	y, _ := strconv.Atoi(prefix[1])
	m, _ := strconv.Atoi(prefix[2])
	day, _ := strconv.Atoi(prefix[3])
	return d.finish(input, len(input)+1, false, !validCalendarDay(y, time.Month(m), day))
}

func validCalendarDay(year int, month time.Month, day int) bool {
	return month >= 1 && month <= 12 && day >= 1 && day <= time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// MongoDB picks the later instant in a repeated hour. Seed calendar
// resolution with the offset after the transition, including half-hour shifts.
func parsedWallTime(wall time.Time, loc *time.Location) time.Time {
	if loc == time.UTC {
		return wall
	}
	return resolveCalendarTime(wall.Add(24*time.Hour).In(loc), wall)
}

// check interfaces
var (
	_ Operator = (*dateExtract)(nil)
	_ Operator = (*dateToString)(nil)
	_ Operator = (*dateFromString)(nil)
)

func validateDateFormat(format, allowed string) error {
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		i++
		if i == len(format) {
			return handlererrors.NewCommandErrorMsg(18535, "Unmatched '%' at end of format string")
		}
		if !strings.ContainsRune(allowed, rune(format[i])) {
			return handlererrors.NewCommandErrorMsg(18536, fmt.Sprintf("Invalid format character '%%%c' in format string", format[i]))
		}
	}
	return nil
}

// The width is the maximum digit count. Only minutes and seconds
// require the full width even when the next character is a separator.
var formattedDateNumbers = map[byte]struct {
	width   int
	iso     bool
	missing string
}{
	'Y': {4, false, "A four digit year could not be found"},
	'm': {2, false, "A two digit month could not be found"},
	'd': {2, false, "A two digit day could not be found"},
	'H': {2, false, "A two digit hour could not be found"},
	'M': {2, false, "A two digit minute could not be found"},
	'S': {2, false, "A two digit second could not be found"},
	'L': {3, false, "A three digit millisecond could not be found"},
	'j': {3, false, "A three digit day-of-year could not be found"},
	'G': {4, true, "A four digit ISO year could not be found"},
	'V': {2, true, "A two digit ISO week could not be found"},
	'u': {1, true, "A single digit day of week could not be found"},
}

// parseFormattedDate reads a validated format directly so literal digits,
// zero-based day numbers and ISO week dates retain their MongoDB meanings.
func parseFormattedDate(s, format string, loc *time.Location) (time.Time, error) {
	original := s
	invalid := fmt.Errorf("Error parsing date string %q with format %q", s, format)
	parts := make(map[byte]int)
	zoneSeen := false
	explicitZone := loc != time.UTC
	var issues dateParseIssues
	for i := 0; i < len(format); i++ {
		if len(s) == 0 {
			issues.add(len(original), "Not enough data available to satisfy format", 0)
			break
		}
		if format[i] != '%' {
			if s[0] != format[i] {
				issues.add(len(original)-len(s), "Format literal not found", s[0])
			}
			s = s[1:]
			continue
		}
		i++
		code := format[i]
		switch code {
		case '%':
			if !strings.HasPrefix(s, "%") {
				return time.Time{}, invalid
			}
			s = s[1:]
		case 'b', 'B':
			matched := false
			for month := time.January; month <= time.December; month++ {
				name := month.String()
				if code == 'b' {
					name = name[:3]
				}
				if len(s) >= len(name) && strings.EqualFold(s[:len(name)], name) {
					parts['m'] = int(month)
					s = s[len(name):]
					matched = true
					break
				}
			}
			if !matched {
				return time.Time{}, invalid
			}
		case 'z', 'Z':
			if zoneSeen {
				return time.Time{}, invalid
			}
			zoneSeen = true
			if code == 'z' && strings.HasPrefix(s, "Z") {
				if explicitZone {
					return time.Time{}, dateZoneConflict("Z")
				}
				s = s[1:]
				continue
			}
			if len(s) < 2 || (s[0] != '+' && s[0] != '-') {
				return time.Time{}, invalid
			}
			if code == 'Z' {
				n := 1
				for n < len(s) && n < 5 && s[n] >= '0' && s[n] <= '9' {
					n++
				}
				minutes, err := strconv.Atoi(s[:n])
				if err != nil || minutes > 1439 || minutes < -1439 {
					return time.Time{}, invalid
				}
				if explicitZone {
					return time.Time{}, dateZoneConflict("")
				}
				loc = time.FixedZone(s[:n], minutes*60)
				s = s[n:]
				continue
			}
			n := 3
			if len(s) > 3 && s[3] == ':' {
				n = 6
			} else if len(s) > 3 && s[3] >= '0' && s[3] <= '9' {
				n = 5
			}
			if len(s) < n {
				return time.Time{}, invalid
			}
			var ok bool
			loc, ok = parseFixedOffset(s[:n])
			if !ok {
				return time.Time{}, invalid
			}
			if explicitZone {
				return time.Time{}, dateZoneConflict("")
			}
			s = s[n:]
		default:
			field := formattedDateNumbers[code]
			pos, first := len(original)-len(s), s[0]
			// The scanner resumes at the next digit. ISO week fields
			// allow this prefix without an unexpected-data diagnostic.
			for len(s) > 0 && (s[0] < '0' || s[0] > '9') {
				s = s[1:]
			}
			if len(original)-len(s) != pos && !field.iso {
				issues.add(pos, "Unexpected data found.", first)
			}
			if code == 'j' {
				if _, ok := parts['Y']; !ok {
					issues.add(pos, "A 'day of year' can only come after a year has been found", first)
				}
			}
			n, v := 0, 0
			for n < len(s) && n < field.width && s[n] >= '0' && s[n] <= '9' {
				v = v*10 + int(s[n]-'0')
				n++
			}
			if n == 0 || n < 2 && (code == 'M' || code == 'S') {
				issues.add(pos, field.missing, first)
				s = s[n:]
				continue
			}
			if code == 'L' {
				for k := n; k < 3; k++ {
					v *= 10
				}
			}
			parts[code] = v
			s = s[n:]
		}
	}
	h, m, sec, ms := parts['H'], parts['M'], parts['S'], parts['L']
	year, calendar := parts['Y']
	isoYear, iso := parts['G']
	ordinal, hasOrdinal := parts['j']
	week, hasWeek := parts['V']
	day, hasDay := parts['u']
	month, hasMonth := parts['m']
	dom, hasDOM := parts['d']
	badDay := calendar && hasMonth && hasDOM && !validCalendarDay(year, time.Month(month), dom)
	if err := issues.finish(original, len(original)-len(s), h > 23 || m > 59 || sec > 59, badDay); err != nil {
		return time.Time{}, err
	}
	if iso {
		if !hasWeek {
			week = 1
		}
		if !hasDay {
			day = 1
		}
		if calendar || hasOrdinal || parts['m'] != 0 || parts['d'] != 0 || week < 1 || week > 53 || day < 1 || day > 7 {
			return time.Time{}, invalid
		}
		return parsedWallTime(isoPartsToTime(isoYear, week, day, h, m, sec, ms, time.UTC), loc), nil
	}
	if !calendar || hasWeek || hasDay {
		return time.Time{}, invalid
	}
	if hasOrdinal {
		if ordinal > 365 {
			return time.Time{}, invalid
		}
		return parsedWallTime(time.Date(year, 1, 1+ordinal, h, m, sec, ms*1e6, time.UTC), loc), nil
	}
	if !hasMonth || !hasDOM {
		return time.Time{}, invalid
	}
	return parsedWallTime(time.Date(year, time.Month(month), dom, h, m, sec, ms*1e6, time.UTC), loc), nil
}
