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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// millisPerDay is the number of milliseconds in a day.
const millisPerDay = int64(24 * 60 * 60 * 1000)

// dateTruncRefYear is the reference year used to align `$dateTrunc` bins,
// matching MongoDB's 2000-01-01 reference point.
const dateTruncRefYear = 2000

// floorDiv returns the floored quotient of a/b, correctly handling negatives.
func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}

	return q
}

// unitMillis returns the number of milliseconds in a fixed-length unit, and
// reports whether the unit is fixed-length (day and smaller).
func unitMillis(unit string) (int64, bool) {
	switch unit {
	case "day":
		return millisPerDay, true
	case "hour":
		return 60 * 60 * 1000, true
	case "minute":
		return 60 * 1000, true
	case "second":
		return 1000, true
	case "millisecond":
		return 1, true
	default:
		return 0, false
	}
}

// asInt coerces a numeric BSON value to int64 for the given operator.
func asInt(name, field string, v any) (int64, error) {
	n, err := handlerparams.GetWholeNumberParam(v)
	switch err {
	case nil:
		return n, nil
	case handlerparams.ErrUnexpectedType:
		return 0, dateError(name, fmt.Sprintf(
			"%s expects a number for %s, but got %s", name, field, handlerparams.AliasFromType(v),
		))
	default:
		return 0, dateError(name, fmt.Sprintf("%s expects an integer for %s", name, field))
	}
}

// nativeInt converts an int64 only after proving that it fits the platform's
// native int width. time.Date uses native ints even though BSON numbers are
// fixed-width values.
func nativeInt(name, field string, v int64) (int, error) {
	n, err := strconv.Atoi(strconv.FormatInt(v, 10))
	if err != nil {
		return 0, dateError(name, fmt.Sprintf("%s value for %s is out of range", name, field))
	}

	return n, nil
}

var dateToPartsKeys = []string{"date", "timezone", "iso8601"}
var dateFromPartsKeys = []string{"year", "month", "day", "hour", "minute", "second", "millisecond", "isoWeekYear", "isoWeek", "isoDayOfWeek", "timezone"}

func validateDateParts(spec *types.Document, keys []string, validate func(any) error) error {
	if validate == nil {
		return nil
	}
	for _, key := range keys {
		if arg, err := spec.Get(key); err == nil {
			if err := validate(arg); err != nil {
				return err
			}
		}
	}
	return nil
}

// dateToParts represents `$dateToParts` operator.
type dateToParts struct {
	date     any
	timezone any
	iso8601  any
}

// newDateToParts returns `$dateToParts` operator.
//
// The specification document has the shape
// `{date: <expr>, timezone?: <expr>, iso8601?: <expr>}`.
func newDateToParts(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$dateToParts",
			fmt.Sprintf("Expression $dateToParts takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseDateToParts(args[0], nil)
}

func parseDateToParts(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40524, "$dateToParts only supports an object as its argument")
	}
	for _, key := range spec.Keys() {
		if !slices.Contains(dateToPartsKeys, key) {
			return nil, handlererrors.NewCommandErrorMsg(40520, "Unrecognized argument to $dateToParts: "+key)
		}
	}
	date, err := spec.Get("date")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40522, "Missing 'date' parameter to $dateToParts")
	}
	if err := validateDateParts(spec, dateToPartsKeys, validate); err != nil {
		return nil, err
	}
	op := &dateToParts{date: date}

	if spec.Has("timezone") {
		op.timezone = must.NotFail(spec.Get("timezone"))
	}

	if spec.Has("iso8601") {
		op.iso8601 = must.NotFail(spec.Get("iso8601"))
	}

	return op, nil
}

// Process implements Operator interface.
func (o *dateToParts) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateToParts) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	loc := time.UTC

	if o.timezone != nil {
		tz, err := EvaluateExpressionContext(ctx, o.timezone, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(tz) {
			return types.Null, nil
		}
		loc, err = dateArithmeticZone(tz)
		if err != nil {
			return nil, err
		}
	}
	iso := false

	if o.iso8601 != nil {
		v, err := EvaluateExpressionContext(ctx, o.iso8601, doc)
		if err != nil {
			return nil, err
		}

		if isNullValue(v) {
			return types.Null, nil
		}

		b, ok := v.(bool)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(40521, "iso8601 must evaluate to a bool, found "+handlerparams.AliasFromType(v))
		}

		iso = b
	}

	dv, err := EvaluateExpressionContext(ctx, o.date, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(dv) {
		return types.Null, nil
	}

	switch dv.(type) {
	case time.Time, types.Timestamp, types.ObjectID:
	default:
		return nil, handlererrors.NewCommandErrorMsg(16006, "can't convert from BSON type "+handlerparams.AliasFromType(dv)+" to Date")
	}
	converted, err := toDateValueConv(dv)
	if err != nil {
		return nil, err
	}
	t := converted.(time.Time).In(loc)
	if iso {
		isoYear, isoWeek := t.ISOWeek()

		return must.NotFail(types.NewDocument(
			"isoWeekYear", int32(isoYear),
			"isoWeek", int32(isoWeek),
			"isoDayOfWeek", int32(isoDayOfWeek(t)),
			"hour", int32(t.Hour()),
			"minute", int32(t.Minute()),
			"second", int32(t.Second()),
			"millisecond", int32(t.Nanosecond()/1e6),
		)), nil
	}

	return must.NotFail(types.NewDocument(
		"year", int32(t.Year()),
		"month", int32(t.Month()),
		"day", int32(t.Day()),
		"hour", int32(t.Hour()),
		"minute", int32(t.Minute()),
		"second", int32(t.Second()),
		"millisecond", int32(t.Nanosecond()/1e6),
	)), nil
}

// dateFromParts represents `$dateFromParts` operator.
type dateFromParts struct {
	spec *types.Document
}

// newDateFromParts returns `$dateFromParts` operator.
//
// The specification document accepts either calendar parts
// `{year, month?, day?, hour?, minute?, second?, millisecond?, timezone?}` or
// ISO week-date parts `{isoWeekYear, isoWeek?, isoDayOfWeek?, ...}`.
func newDateFromParts(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$dateFromParts",
			fmt.Sprintf("Expression $dateFromParts takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseDateFromParts(args[0], nil)
}

func parseDateFromParts(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40519, "$dateFromParts only supports an object as its argument")
	}
	for _, key := range spec.Keys() {
		if !slices.Contains(dateFromPartsKeys, key) {
			return nil, handlererrors.NewCommandErrorMsg(40518, "Unrecognized argument to $dateFromParts: "+key)
		}
	}
	switch {
	case !spec.Has("year") && !spec.Has("isoWeekYear"):
		return nil, handlererrors.NewCommandErrorMsg(40516, "$dateFromParts requires either 'year' or 'isoWeekYear' to be present")
	case spec.Has("year") && (spec.Has("isoWeekYear") || spec.Has("isoWeek") || spec.Has("isoDayOfWeek")):
		return nil, handlererrors.NewCommandErrorMsg(40489, "$dateFromParts does not allow mixing natural dates with ISO dates")
	case spec.Has("isoWeekYear") && (spec.Has("month") || spec.Has("day")):
		return nil, handlererrors.NewCommandErrorMsg(40525, "$dateFromParts does not allow mixing ISO dates with natural dates")
	}
	if err := validateDateParts(spec, dateFromPartsKeys, validate); err != nil {
		return nil, err
	}
	return &dateFromParts{spec: spec}, nil
}

// partValue evaluates the numeric part with the given key, returning def when
// absent and reporting whether it resolved to null.
func (o *dateFromParts) partValue(ctx context.Context, key string, def int64, doc *types.Document) (int64, bool, error) {
	if !o.spec.Has(key) {
		return def, false, nil
	}

	v, err := EvaluateExpressionContext(ctx, must.NotFail(o.spec.Get(key)), doc)
	if err != nil {
		return 0, false, err
	}

	if isNullValue(v) {
		return 0, true, nil
	}

	n, err := exactIntegerOperand(v)
	if err != nil {
		return 0, false, handlererrors.NewCommandErrorMsg(40515, fmt.Sprintf("'%s' must evaluate to an integer, found %s with value %s", key, handlerparams.AliasFromType(v), types.FormatAnyValue(v)))
	}
	switch key {
	case "year", "isoWeekYear":
		if n < 1 || n > 9999 {
			code := handlererrors.ErrorCode(40523)
			if key == "isoWeekYear" {
				code = 31095
			}
			return 0, false, handlererrors.NewCommandErrorMsg(code, fmt.Sprintf("'%s' must evaluate to an integer in the range 1 to 9999, found %d", key, n))
		}
	case "second", "millisecond":
	default:
		if n < math.MinInt16 || n > math.MaxInt16 {
			return 0, false, handlererrors.NewCommandErrorMsg(31034, fmt.Sprintf("'%s' must evaluate to a value in the range [-32768, 32767]; value %d is not in range", key, n))
		}
	}
	return n, false, nil
}

// Process implements Operator interface.
func (o *dateFromParts) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateFromParts) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	var clock [4]int64
	for i, key := range []string{"hour", "minute", "second", "millisecond"} {
		n, null, err := o.partValue(ctx, key, 0, doc)
		if err != nil {
			return nil, err
		}
		if null {
			return types.Null, nil
		}
		clock[i] = n
	}
	loc := time.UTC
	if zone, err := o.spec.Get("timezone"); err == nil {
		v, err := EvaluateExpressionContext(ctx, zone, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			return types.Null, nil
		}
		loc, err = dateArithmeticZone(v)
		if err != nil {
			return nil, err
		}
	}
	iso := o.spec.Has("isoWeekYear")
	keys := []string{"year", "month", "day"}
	if iso {
		keys = []string{"isoWeekYear", "isoWeek", "isoDayOfWeek"}
	}
	var date [3]int
	for i, key := range keys {
		n, null, err := o.partValue(ctx, key, 1, doc)
		if err != nil {
			return nil, err
		}
		if null {
			return types.Null, nil
		}
		date[i], err = nativeInt("$dateFromParts", key, n)
		if err != nil {
			return nil, err
		}
	}
	hour, err := nativeInt("$dateFromParts", "hour", clock[0])
	if err != nil {
		return nil, err
	}
	minute, err := nativeInt("$dateFromParts", "minute", clock[1])
	if err != nil {
		return nil, err
	}
	// Normalize calendar fields before resolving the requested local time.
	var wall time.Time
	if iso {
		wall = isoPartsToTime(date[0], date[1], date[2], hour, minute, 0, 0, time.UTC)
	} else {
		wall = time.Date(date[0], time.Month(date[1]), date[2], hour, minute, 0, 0, time.UTC)
	}
	// Split milliseconds before conversion to avoid overflowing nanoseconds.
	overflow := func() error {
		return handlererrors.NewCommandErrorMsg(159, "Overflow casting from a lower-precision duration to a higher-precision duration")
	}
	if clock[2] > math.MaxInt64/1000 || clock[2] < math.MinInt64/1000 || clock[3] > math.MaxInt64/1000 || clock[3] < math.MinInt64/1000 {
		return nil, overflow()
	}
	wall = time.Unix(wall.Unix()+clock[2]+clock[3]/1000, clock[3]%1000*int64(time.Millisecond)).UTC()
	// The post-transition offset selects the later occurrence in an overlap.
	result := resolveCalendarTime(wall.Add(24*time.Hour).In(loc), wall)
	if !time.UnixMilli(result.UnixMilli()).Equal(result) {
		return nil, overflow()
	}
	return result.UTC(), nil
}

// isoPartsToTime builds a time.Time from ISO week-date parts in loc.
func isoPartsToTime(isoYear, isoWeek, isoDay, hour, minute, second, ms int, loc *time.Location) time.Time {
	// Jan 4 is always in ISO week 1.
	jan4 := time.Date(isoYear, time.January, 4, 0, 0, 0, 0, loc)

	wd := int(jan4.Weekday())
	if wd == 0 {
		wd = 7
	}

	week1Monday := jan4.AddDate(0, 0, -(wd - 1))
	target := week1Monday.AddDate(0, 0, (isoWeek-1)*7+(isoDay-1))

	return time.Date(
		target.Year(), target.Month(), target.Day(),
		hour, minute, second, ms*int(time.Millisecond), loc,
	)
}

// dateArith represents the `$dateAdd` and `$dateSubtract` operators.
type dateArith struct {
	name string
	spec *types.Document
	sign int64
}

// newDateAdd returns `$dateAdd` operator.
func newDateAdd(args ...any) (Operator, error) {
	return newDateArith("$dateAdd", 1, nil)(args...)
}

// newDateSubtract returns `$dateSubtract` operator.
func newDateSubtract(args ...any) (Operator, error) {
	return newDateArith("$dateSubtract", -1, nil)(args...)
}

// newDateArith returns a constructor for a date add/subtract operator.
//
// The specification document has the shape
// `{startDate: <expr>, unit: <expr>, amount: <expr>, timezone?: <expr>}`.
func newDateArith(name string, sign int64, validate func(any) error) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 arguments. %d were passed in.", name, len(args)),
			)
		}

		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(5166400, name+" expects an object as its argument")
		}
		for _, key := range spec.Keys() {
			switch key {
			case "startDate", "unit", "amount", "timezone":
				if validate != nil {
					if err := validate(must.NotFail(spec.Get(key))); err != nil {
						return nil, err
					}
				}
			default:
				return nil, handlererrors.NewCommandErrorMsg(5166401, "Unrecognized argument to "+name+": "+key+". Expected arguments are startDate, unit, amount, and optionally timezone.")
			}
		}
		if !spec.Has("startDate") || !spec.Has("unit") || !spec.Has("amount") {
			return nil, handlererrors.NewCommandErrorMsg(5166402, name+" requires startDate, unit, and amount to be present")
		}

		return &dateArith{name: name, spec: spec, sign: sign}, nil
	}
}

// Process implements Operator interface.
func (o *dateArith) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateArith) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	eval := func(key string) (any, error) {
		return EvaluateExpressionContext(ctx, must.NotFail(o.spec.Get(key)), doc)
	}
	start, err := eval("startDate")
	if err != nil {
		return nil, err
	}
	if isNullValue(start) {
		return types.Null, nil
	}
	u, err := eval("unit")
	if err != nil {
		return nil, err
	}
	if isNullValue(u) {
		return types.Null, nil
	}
	unit, err := dateArithmeticUnit(o.name, u)
	if err != nil {
		return nil, err
	}
	value, err := eval("amount")
	if err != nil {
		return nil, err
	}
	if isNullValue(value) {
		return types.Null, nil
	}
	loc := time.UTC
	if o.spec.Has("timezone") {
		tz, err := eval("timezone")
		if err != nil {
			return nil, err
		}
		if isNullValue(tz) {
			return types.Null, nil
		}
		loc, err = dateArithmeticZone(tz)
		if err != nil {
			return nil, err
		}
	}
	switch start.(type) {
	case time.Time, types.Timestamp, types.ObjectID:
	default:
		return nil, handlererrors.NewCommandErrorMsg(5166403, o.name+" requires startDate to be convertible to a date")
	}
	date, err := toDateValueConv(start)
	if err != nil {
		return nil, err
	}
	amount, err := exactIntegerOperand(value)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(5166405, o.name+" expects integer amount of time units")
	}
	if o.sign < 0 && amount == math.MinInt64 {
		return nil, handlererrors.NewCommandErrorMsg(6045000, "invalid $dateSubtract 'amount' parameter value: -9223372036854775808")
	}
	res, err := addTimeUnit(o.name, date.(time.Time).In(loc), unit, o.sign*amount)
	if err != nil {
		return nil, err
	}
	return res.UTC(), nil
}

// MongoDB 8.0 bounds the interval separately from the resulting BSON date.
var dateAmountLimits = map[string]int64{
	"year": 584942417, "quarter": 2339769671, "month": 7019309015,
	"week": 30500568904, "day": 213503982334, "hour": 5124095576039,
	"minute": 307445734562399, "second": 18446744073743999, "millisecond": math.MaxInt64,
}

func dateArithmeticUnit(name string, v any) (string, error) {
	unit, ok := v.(string)
	if !ok {
		return "", handlererrors.NewCommandErrorMsg(5439013, name+" requires 'unit' to be a string, but got "+handlerparams.AliasFromType(v))
	}
	if _, ok := dateAmountLimits[unit]; !ok {
		return "", handlererrors.NewCommandErrorMsg(9, name+" parameter 'unit' value parsing failed :: caused by :: unknown time unit value: "+unit)
	}
	return unit, nil
}

func dateArithmeticZone(v any) (*time.Location, error) {
	zone, ok := v.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40517, "timezone must evaluate to a string, found "+handlerparams.AliasFromType(v))
	}
	if zone == "" || zone == "Local" {
		return nil, handlererrors.NewCommandErrorMsg(40485, fmt.Sprintf("unrecognized time zone identifier: %q", zone))
	}
	loc, err := loadLocation(zone)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(40485, err.Error())
	}
	return loc, nil
}

// resolveCalendarTime interprets a target wall clock encoded in UTC.
// Prefer the starting offset in an overlap, including for a zero interval.
// In a gap, time.Date can normalize in either direction. MongoDB advances
// by the gap, which need not be a whole hour.
func resolveCalendarTime(start, wall time.Time) time.Time {
	loc := start.Location()
	_, offset := start.Zone()
	candidate := wall.Add(-time.Duration(offset) * time.Second).In(loc)
	if _, actual := candidate.Zone(); actual == offset {
		return candidate
	}
	resolved := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), loc)
	_, actual := resolved.Zone()
	local := resolved.Add(time.Duration(actual) * time.Second)
	if local.Before(wall) {
		return resolved.Add(wall.Sub(local))
	}
	return resolved
}

func addTimeUnit(name string, t time.Time, unit string, amount int64) (time.Time, error) {
	if max := dateAmountLimits[unit]; unit != "millisecond" && (amount > max || amount < -max) {
		return time.Time{}, handlererrors.NewCommandErrorMsg(5976500, fmt.Sprintf("invalid dateAdd 'amount' parameter value: %d %s", amount, unit))
	}
	var result time.Time
	switch unit {
	case "year", "quarter", "month":
		months := amount
		if unit == "year" {
			months *= 12
		} else if unit == "quarter" {
			months *= 3
		}
		// Resolve the target month before applying the original local day.
		target := int64(t.Month()) - 1 + months
		year := int64(t.Year()) + floorDiv(target, 12)
		month := time.Month((target%12+12)%12 + 1)
		last := time.Date(int(year), month+1, 0, 0, 0, 0, 0, time.UTC).Day()
		wall := time.Date(int(year), month, min(t.Day(), last), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
		result = resolveCalendarTime(t, wall)
	case "week", "day":
		if unit == "week" {
			amount *= 7
		}
		// Split whole Gregorian cycles to keep day counts within native int range.
		wall := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
		result = resolveCalendarTime(t, wall.AddDate(int(amount/146097)*400, 0, int(amount%146097)))
	case "hour", "minute", "second":
		scale, _ := unitMillis(unit)
		result = time.Unix(t.Unix()+amount*(scale/1000), int64(t.Nanosecond()))
	case "millisecond":
		ms := t.UnixMilli()
		sum := ms + amount
		if amount > 0 && sum < ms || amount < 0 && sum > ms {
			return time.Time{}, handlererrors.NewCommandErrorMsg(159, fmt.Sprintf("Overflow while adding %dms to %dms", amount, ms))
		}
		return time.UnixMilli(sum), nil
	default:
		return time.Time{}, invalidUnitError(name, unit)
	}
	// MongoDB 8.0 checks whole seconds before restoring milliseconds.
	// At the lowest representable whole second, only an exact second
	// survives this check. Millisecond arithmetic bypasses it above.
	const minSecond = math.MinInt64 / 1000
	if result.Unix() < minSecond || (result.Unix() == minSecond && result.Nanosecond() != 0) || !time.UnixMilli(result.UnixMilli()).Equal(result) {
		return time.Time{}, handlererrors.NewCommandErrorMsg(5166406, "dateAdd overflowed")
	}
	return result, nil
}

// invalidUnitError returns a MongoDB-style error for an unknown time unit.
func invalidUnitError(name, unit string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(
		handlererrors.ErrBadValue,
		fmt.Sprintf("unknown time unit value: %s", unit),
		name,
	)
}

// dateDiff represents `$dateDiff` operator.
type dateDiff struct {
	spec *types.Document
}

// newDateDiff returns `$dateDiff` operator.
//
// The specification document has the shape
// `{startDate: <expr>, endDate: <expr>, unit: <expr>, timezone?: <expr>}`.
func newDateDiff(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$dateDiff",
			fmt.Sprintf("Expression $dateDiff takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseDateDiff(args[0], nil)
}

func parseDateDiff(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(5166301, "$dateDiff only supports an object as its argument")
	}
	for _, key := range spec.Keys() {
		switch key {
		case "startDate", "endDate", "unit", "timezone", "startOfWeek":
		default:
			return nil, handlererrors.NewCommandErrorMsg(5166302, "Unrecognized argument to $dateDiff: "+key)
		}
	}
	for i, key := range []string{"startDate", "endDate", "unit"} {
		if !spec.Has(key) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(5166303+i), "Missing '"+key+"' parameter to $dateDiff")
		}
	}
	if validate != nil {
		for _, key := range []string{"startDate", "endDate", "unit", "timezone", "startOfWeek"} {
			if arg, err := spec.Get(key); err == nil {
				if err := validate(arg); err != nil {
					return nil, err
				}
			}
		}
	}
	return &dateDiff{spec: spec}, nil
}

func dateWeekday(name string, value any) (int, error) {
	s, ok := value.(string)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsg(5439015, name+" requires 'startOfWeek' to be a string, but got "+handlerparams.AliasFromType(value))
	}
	day, err := parseStartOfWeek(s)
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(5439016, name+" parameter 'startOfWeek' value cannot be recognized as a day of a week: "+s)
	}
	return day, nil
}

func dateDiffEndpoint(key string, value any) (time.Time, error) {
	switch value.(type) {
	case time.Time, types.Timestamp, types.ObjectID:
		v, err := toDateValueConv(value)
		if err != nil {
			return time.Time{}, err
		}
		return v.(time.Time), nil
	default:
		return time.Time{}, handlererrors.NewCommandErrorMsg(5166307, "$dateDiff requires '"+key+"' to be a date, but got "+handlerparams.AliasFromType(value))
	}
}

// Process implements Operator interface.
func (o *dateDiff) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateDiff) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	eval := func(key string) (any, error) {
		return EvaluateExpressionContext(ctx, must.NotFail(o.spec.Get(key)), doc)
	}
	startVal, err := eval("startDate")
	if err != nil {
		return nil, err
	}
	if isNullValue(startVal) {
		return types.Null, nil
	}
	endVal, err := eval("endDate")
	if err != nil {
		return nil, err
	}
	if isNullValue(endVal) {
		return types.Null, nil
	}
	u, err := eval("unit")
	if err != nil {
		return nil, err
	}
	if isNullValue(u) {
		return types.Null, nil
	}
	unit, err := dateArithmeticUnit("$dateDiff", u)
	if err != nil {
		return nil, err
	}
	first := 0
	if unit == "week" && o.spec.Has("startOfWeek") {
		v, err := eval("startOfWeek")
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			return types.Null, nil
		}
		first, err = dateWeekday("$dateDiff", v)
		if err != nil {
			return nil, err
		}
	}
	loc := time.UTC
	if o.spec.Has("timezone") {
		tz, err := eval("timezone")
		if err != nil {
			return nil, err
		}
		if isNullValue(tz) {
			return types.Null, nil
		}
		loc, err = dateArithmeticZone(tz)
		if err != nil {
			return nil, err
		}
	}
	start, err := dateDiffEndpoint("startDate", startVal)
	if err != nil {
		return nil, err
	}
	end, err := dateDiffEndpoint("endDate", endVal)
	if err != nil {
		return nil, err
	}
	return diffTimeUnit("$dateDiff", start.In(loc), end.In(loc), unit, first)
}

// diffTimeUnit counts local boundaries, correcting sub-day units for
// skipped or repeated intervals. Unix seconds leave room for zone offsets
// even at the limits of signed BSON milliseconds.
func diffTimeUnit(name string, start, end time.Time, unit string, first int) (int64, error) {
	_, so := start.Zone()
	_, eo := end.Zone()
	s, e := start.Unix()+int64(so), end.Unix()+int64(eo)
	switch unit {
	case "year":
		return int64(end.Year() - start.Year()), nil
	case "quarter":
		sq := int64(start.Year())*4 + int64((int(start.Month())-1)/3)
		eq := int64(end.Year())*4 + int64((int(end.Month())-1)/3)

		return eq - sq, nil
	case "month":
		sm := int64(start.Year())*12 + int64(int(start.Month())-1)
		em := int64(end.Year())*12 + int64(int(end.Month())-1)

		return em - sm, nil
	case "week":
		// Epoch day zero is Thursday, four days after Sunday.
		shift := int64(4 - first)
		return floorDiv(floorDiv(e, 86400)+shift, 7) - floorDiv(floorDiv(s, 86400)+shift, 7), nil
	case "day":
		return floorDiv(e, 86400) - floorDiv(s, 86400), nil
	case "millisecond":
		a, b := start.UnixMilli(), end.UnixMilli()
		delta := b - a
		if b > a && delta < 0 || b < a && delta > 0 {
			return 0, handlererrors.NewCommandErrorMsg(5166308, "dateDiff overflowed")
		}
		return delta, nil
	default:
		ms, ok := unitMillis(unit)
		if !ok {
			return 0, invalidUnitError(name, unit)
		}
		scale := ms / 1000
		return floorDiv(e, scale) - floorDiv(s, scale) - int64(eo-so)/scale, nil
	}
}

// dateTrunc represents `$dateTrunc` operator.
type dateTrunc struct {
	spec *types.Document
}

// newDateTrunc returns `$dateTrunc` operator.
//
// The specification document has the shape
// `{date: <expr>, unit: <expr>, binSize?: <expr>, timezone?: <expr>, startOfWeek?: <expr>}`.
func newDateTrunc(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$dateTrunc",
			fmt.Sprintf("Expression $dateTrunc takes exactly 1 arguments. %d were passed in.", len(args)),
		)
	}

	return parseDateTrunc(args[0], nil)
}

var dateTruncKeys = []string{"date", "unit", "binSize", "timezone", "startOfWeek"}

func parseDateTrunc(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(5439007, "$dateTrunc only supports an object as its argument")
	}
	for _, key := range spec.Keys() {
		if !slices.Contains(dateTruncKeys, key) {
			return nil, handlererrors.NewCommandErrorMsg(5439008, "Unrecognized argument to $dateTrunc: "+key+". Expected arguments are date, unit, and optionally, binSize, timezone, startOfWeek")
		}
	}
	for i, key := range dateTruncKeys[:2] {
		if !spec.Has(key) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(5439009+i), "Missing '"+key+"' parameter to $dateTrunc")
		}
	}
	if validate != nil {
		for _, key := range dateTruncKeys {
			if arg, err := spec.Get(key); err == nil {
				if err := validate(arg); err != nil {
					return nil, err
				}
			}
		}
	}
	return &dateTrunc{spec: spec}, nil
}

func dateBinSize(v any) (int64, error) {
	n, err := exactIntegerOperand(v)
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(5439017, fmt.Sprintf("$dateTrunc requires 'binSize' to be a 64-bit integer, but got value %s of type %s", quoteDiagnostic(types.FormatAnyValue(v)), handlerparams.AliasFromType(v)))
	}
	if n < 1 {
		return 0, handlererrors.NewCommandErrorMsg(5439018, fmt.Sprintf("$dateTrunc requires 'binSize' to be greater than 0, but got value %d", n))
	}
	return n, nil
}

// Process implements Operator interface.
func (o *dateTrunc) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *dateTrunc) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	var date any
	var unit string
	size := int64(1)
	loc := time.UTC
	first := 0
	for _, key := range []string{"date", "binSize", "unit", "startOfWeek", "timezone"} {
		if key == "startOfWeek" && unit != "week" {
			continue
		}
		expr, err := o.spec.Get(key)
		if err != nil {
			continue
		}
		v, err := EvaluateExpressionContext(ctx, expr, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			return types.Null, nil
		}
		switch key {
		case "date":
			date = v
		case "binSize":
			size, err = dateBinSize(v)
		case "unit":
			unit, err = dateArithmeticUnit("$dateTrunc", v)
		case "startOfWeek":
			first, err = dateWeekday("$dateTrunc", v)
		case "timezone":
			loc, err = dateArithmeticZone(v)
		}
		if err != nil {
			return nil, err
		}
	}
	switch date.(type) {
	case time.Time, types.Timestamp, types.ObjectID:
	default:
		return nil, handlererrors.NewCommandErrorMsg(5439012, "$dateTrunc requires 'date' to be a date, but got "+handlerparams.AliasFromType(date))
	}
	v, err := toDateValueConv(date)
	if err != nil {
		return nil, err
	}
	result, err := truncateTimeUnit(v.(time.Time).In(loc), unit, size, first)
	if err != nil {
		return nil, err
	}
	return result.UTC(), nil
}

// Sub-day bins measure elapsed time from local midnight on the reference
// date. Calendar bins count local boundaries and preserve wall-clock time.
func truncateTimeUnit(t time.Time, unit string, size int64, first int) (time.Time, error) {
	ref := time.Date(dateTruncRefYear, time.January, 1, 0, 0, 0, 0, t.Location())
	if ms, fixed := unitMillis(unit); fixed && unit != "day" {
		if size > math.MaxInt64/ms {
			return time.Time{}, handlererrors.NewCommandErrorMsg(5439002, "dateTrunc overflowed")
		}
		width := size * ms
		stamp := t.UnixMilli()
		if stamp < math.MinInt64+ref.UnixMilli() {
			return time.Time{}, handlererrors.NewCommandErrorMsg(5439000, "dateTrunc overflowed")
		}
		remainder := (stamp - ref.UnixMilli()) % width
		if remainder < 0 {
			remainder += width
		}
		if stamp < math.MinInt64+remainder {
			return time.Time{}, handlererrors.NewCommandErrorMsg(5439001, "dateTrunc overflowed")
		}
		return time.UnixMilli(stamp - remainder), nil
	}
	if size > 100_000_000_000 {
		return time.Time{}, handlererrors.NewCommandErrorMsg(5439006, "dateTrunc unsupported binSize value")
	}
	if unit == "week" {
		ref = ref.AddDate(0, 0, (first-int(ref.Weekday())+7)%7)
	}
	distance, err := diffTimeUnit("$dateTrunc", ref, t, unit, first)
	if err != nil {
		return time.Time{}, err
	}
	return addTimeUnit("$dateTrunc", ref, unit, floorDiv(distance, size)*size)
}

// parseStartOfWeek maps a MongoDB startOfWeek name to a weekday index
// (Sunday = 0 ... Saturday = 6).
func parseStartOfWeek(s string) (int, error) {
	switch strings.ToLower(s) {
	case "sunday", "sun":
		return 0, nil
	case "monday", "mon":
		return 1, nil
	case "tuesday", "tue":
		return 2, nil
	case "wednesday", "wed":
		return 3, nil
	case "thursday", "thu":
		return 4, nil
	case "friday", "fri":
		return 5, nil
	case "saturday", "sat":
		return 6, nil
	default:
		return 0, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf("unknown startOfWeek value: %s", s),
			"$dateTrunc",
		)
	}
}

// check interfaces
var (
	_ Operator = (*dateToParts)(nil)
	_ Operator = (*dateFromParts)(nil)
	_ Operator = (*dateArith)(nil)
	_ Operator = (*dateDiff)(nil)
	_ Operator = (*dateTrunc)(nil)
)
