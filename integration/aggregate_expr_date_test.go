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

package integration

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprDate covers the date aggregation expression operators added
// on top of FerretDB v1.24.2: extraction operators ($year, $month, $dayOfMonth,
// $hour, $minute, $second, $millisecond, $dayOfWeek, $dayOfYear, $week,
// $isoDayOfWeek, $isoWeek, $isoWeekYear), $dateToString, $dateFromString,
// $dateToParts, $dateFromParts, $dateAdd, $dateSubtract, $dateDiff and
// $dateTrunc.
func TestAggregateExprDate(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	// A fixed instant: 2024-03-09 15:04:05.678 UTC (Saturday).
	date := time.Date(2024, time.March, 9, 15, 4, 5, 678*int(time.Millisecond), time.UTC)
	// A fixed end instant used for $dateDiff: 2024-03-14 10:00:00 UTC.
	endDate := time.Date(2024, time.March, 14, 10, 0, 0, 0, time.UTC)

	doc := bson.D{
		{"_id", "doc1"},
		{"dateField", date},
		{"endField", endDate},
		{"strField", "2024-03-09T15:04:05.678Z"},
		{"notDate", "hello"},
		{"nullField", nil},
	}

	_, err := collection.InsertOne(ctx, doc)
	require.NoError(t, err)

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any    // computed expression for field "r"
			res  bson.D // expected single result document
		}{
			"Year": {
				expr: bson.D{{"$year", "$dateField"}},
				res:  bson.D{{"r", int32(2024)}},
			},
			"Month": {
				expr: bson.D{{"$month", "$dateField"}},
				res:  bson.D{{"r", int32(3)}},
			},
			"DayOfMonth": {
				expr: bson.D{{"$dayOfMonth", "$dateField"}},
				res:  bson.D{{"r", int32(9)}},
			},
			"Hour": {
				expr: bson.D{{"$hour", "$dateField"}},
				res:  bson.D{{"r", int32(15)}},
			},
			"Minute": {
				expr: bson.D{{"$minute", "$dateField"}},
				res:  bson.D{{"r", int32(4)}},
			},
			"Second": {
				expr: bson.D{{"$second", "$dateField"}},
				res:  bson.D{{"r", int32(5)}},
			},
			"Millisecond": {
				expr: bson.D{{"$millisecond", "$dateField"}},
				res:  bson.D{{"r", int32(678)}},
			},
			"DayOfWeek": {
				// 2024-03-09 is a Saturday: 7 in MongoDB (Sunday = 1).
				expr: bson.D{{"$dayOfWeek", "$dateField"}},
				res:  bson.D{{"r", int32(7)}},
			},
			"DayOfYear": {
				expr: bson.D{{"$dayOfYear", "$dateField"}},
				res:  bson.D{{"r", int32(69)}},
			},
			"Week": {
				// Sunday-based week: week 1 begins the first Sunday (Jan 7 2024),
				// so 2024-03-09 is in week 9 (distinct from ISO week 10).
				expr: bson.D{{"$week", "$dateField"}},
				res:  bson.D{{"r", int32(9)}},
			},
			"IsoDayOfWeek": {
				// Saturday is 6 in ISO (Monday = 1).
				expr: bson.D{{"$isoDayOfWeek", "$dateField"}},
				res:  bson.D{{"r", int32(6)}},
			},
			"IsoWeek": {
				expr: bson.D{{"$isoWeek", "$dateField"}},
				res:  bson.D{{"r", int32(10)}},
			},
			"IsoWeekYear": {
				expr: bson.D{{"$isoWeekYear", "$dateField"}},
				res:  bson.D{{"r", int64(2024)}},
			},
			"HourTimezoneNewYork": {
				// 15:04 UTC is 10:04 (EST, UTC-5) on 2024-03-09.
				expr: bson.D{{"$hour", bson.D{
					{"date", "$dateField"},
					{"timezone", "America/New_York"},
				}}},
				res: bson.D{{"r", int32(10)}},
			},
			"HourTimezoneOffset": {
				// 15:04 UTC is 20:34 at +05:30.
				expr: bson.D{{"$hour", bson.D{
					{"date", "$dateField"},
					{"timezone", "+05:30"},
				}}},
				res: bson.D{{"r", int32(20)}},
			},
			"MinuteTimezoneOffset": {
				expr: bson.D{{"$minute", bson.D{
					{"date", "$dateField"},
					{"timezone", "+05:30"},
				}}},
				res: bson.D{{"r", int32(34)}},
			},
			"YearNull": {
				expr: bson.D{{"$year", "$nullField"}},
				res:  bson.D{{"r", nil}},
			},
			"DateToStringDefault": {
				expr: bson.D{{"$dateToString", bson.D{{"date", "$dateField"}}}},
				res:  bson.D{{"r", "2024-03-09T15:04:05.678Z"}},
			},
			"DateToStringCustom": {
				expr: bson.D{{"$dateToString", bson.D{
					{"date", "$dateField"},
					{"format", "%Y/%m/%d %H:%M:%S"},
				}}},
				res: bson.D{{"r", "2024/03/09 15:04:05"}},
			},
			"DateToStringTimezone": {
				expr: bson.D{{"$dateToString", bson.D{
					{"date", "$dateField"},
					{"format", "%H:%M %z"},
					{"timezone", "+05:30"},
				}}},
				res: bson.D{{"r", "20:34 +0530"}},
			},
			"DateToStringOnNull": {
				expr: bson.D{{"$dateToString", bson.D{
					{"date", "$nullField"},
					{"onNull", "missing"},
				}}},
				res: bson.D{{"r", "missing"}},
			},
			"DateFromString": {
				expr: bson.D{{"$dateFromString", bson.D{{"dateString", "$strField"}}}},
				res:  bson.D{{"r", primitive.NewDateTimeFromTime(date)}},
			},
			"DateFromStringFormat": {
				expr: bson.D{{"$dateFromString", bson.D{
					{"dateString", "2024-03-09 15:04:05"},
					{"format", "%Y-%m-%d %H:%M:%S"},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(
					time.Date(2024, time.March, 9, 15, 4, 5, 0, time.UTC),
				)}},
			},
			"DateFromStringOnError": {
				expr: bson.D{{"$dateFromString", bson.D{
					{"dateString", "not a date"},
					{"onError", "bad"},
				}}},
				res: bson.D{{"r", "bad"}},
			},
			"DateAddMonths": {
				expr: bson.D{{"$dateAdd", bson.D{
					{"startDate", "$dateField"},
					{"unit", "month"},
					{"amount", int64(2)},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(
					time.Date(2024, time.May, 9, 15, 4, 5, 678*int(time.Millisecond), time.UTC),
				)}},
			},
			"DateAddDays": {
				expr: bson.D{{"$dateAdd", bson.D{
					{"startDate", "$dateField"},
					{"unit", "day"},
					{"amount", int64(5)},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(
					time.Date(2024, time.March, 14, 15, 4, 5, 678*int(time.Millisecond), time.UTC),
				)}},
			},
			"DateSubtractDays": {
				expr: bson.D{{"$dateSubtract", bson.D{
					{"startDate", "$dateField"},
					{"unit", "day"},
					{"amount", int64(9)},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(
					time.Date(2024, time.February, 29, 15, 4, 5, 678*int(time.Millisecond), time.UTC),
				)}},
			},
			"DateDiffDays": {
				expr: bson.D{{"$dateDiff", bson.D{
					{"startDate", "$dateField"},
					{"endDate", "$endField"},
					{"unit", "day"},
				}}},
				res: bson.D{{"r", int64(5)}},
			},
			"DateDiffHours": {
				// 2024-03-09 15:04 -> 2024-03-14 10:00 crosses 115 hour boundaries.
				expr: bson.D{{"$dateDiff", bson.D{
					{"startDate", "$dateField"},
					{"endDate", "$endField"},
					{"unit", "hour"},
				}}},
				res: bson.D{{"r", int64(115)}},
			},
			"DateTruncMonth": {
				expr: bson.D{{"$dateTrunc", bson.D{
					{"date", "$dateField"},
					{"unit", "month"},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(
					time.Date(2024, time.March, 1, 0, 0, 0, 0, time.UTC),
				)}},
			},
			"DateTruncDay": {
				expr: bson.D{{"$dateTrunc", bson.D{
					{"date", "$dateField"},
					{"unit", "day"},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(
					time.Date(2024, time.March, 9, 0, 0, 0, 0, time.UTC),
				)}},
			},
			"DateToParts": {
				expr: bson.D{{"$dateToParts", bson.D{{"date", "$dateField"}}}},
				res: bson.D{{"r", bson.D{
					{"year", int32(2024)},
					{"month", int32(3)},
					{"day", int32(9)},
					{"hour", int32(15)},
					{"minute", int32(4)},
					{"second", int32(5)},
					{"millisecond", int32(678)},
				}}},
			},
			"DateFromParts": {
				expr: bson.D{{"$dateFromParts", bson.D{
					{"year", int32(2024)},
					{"month", int32(3)},
					{"day", int32(9)},
					{"hour", int32(15)},
					{"minute", int32(4)},
					{"second", int32(5)},
					{"millisecond", int32(678)},
				}}},
				res: bson.D{{"r", primitive.NewDateTimeFromTime(date)}},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
				}

				cursor, err := collection.Aggregate(ctx, pipeline)
				require.NoError(t, err)
				defer cursor.Close(ctx)

				var res []bson.D
				err = cursor.All(ctx, &res)
				require.NoError(t, err)
				require.Equal(t, []bson.D{tc.res}, res)
			})
		}
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any // computed expression that must fail
		}{
			"YearOnNonDate": {
				expr: bson.D{{"$year", "$notDate"}},
			},
			"HourInvalidTimezone": {
				expr: bson.D{{"$hour", bson.D{
					{"date", "$dateField"},
					{"timezone", "Mars/Phobos"},
				}}},
			},
			"DateAddInvalidUnit": {
				expr: bson.D{{"$dateAdd", bson.D{
					{"startDate", "$dateField"},
					{"unit", "fortnight"},
					{"amount", int64(1)},
				}}},
			},
			"DateDiffInvalidUnit": {
				expr: bson.D{{"$dateDiff", bson.D{
					{"startDate", "$dateField"},
					{"endDate", "$endField"},
					{"unit", "fortnight"},
				}}},
			},
			"DateFromStringNoOnError": {
				expr: bson.D{{"$dateFromString", bson.D{{"dateString", "not a date"}}}},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
				}

				cursor, err := collection.Aggregate(ctx, pipeline)
				if err == nil {
					// error may surface while draining the cursor
					err = cursor.All(ctx, &[]bson.D{})
					cursor.Close(ctx)
				}

				require.Error(t, err)
			})
		}
	})
}

func TestAggregateDateArithmetic(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"date", time.UnixMilli(0)}})
	require.NoError(t, err)
	instant := func(s string) time.Time { v, err := time.Parse(time.RFC3339Nano, s); require.NoError(t, err); return v }
	whole, err := primitive.ParseDecimal128("1.00")
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op, unit, zone string
		date, amount         any
		want                 time.Time
	}{
		{"NYGapAdd", "$dateAdd", "day", "America/New_York", instant("2024-03-09T07:30:00.123Z"), 1, instant("2024-03-10T07:30:00.123Z")},
		{"NYGapSubtract", "$dateSubtract", "day", "America/New_York", instant("2024-03-11T06:30:00.123Z"), 1, instant("2024-03-10T07:30:00.123Z")},
		{"NYOverlapAdd", "$dateAdd", "day", "America/New_York", instant("2024-11-02T05:30:00.123Z"), 1, instant("2024-11-03T05:30:00.123Z")},
		{"NYOverlapSubtract", "$dateSubtract", "day", "America/New_York", instant("2024-11-04T06:30:00.123Z"), 1, instant("2024-11-03T06:30:00.123Z")},
		{"HelsinkiGapAdd", "$dateAdd", "day", "Europe/Helsinki", instant("2024-03-30T01:30:00.123Z"), 1, instant("2024-03-31T01:30:00.123Z")},
		{"HelsinkiGapSubtract", "$dateSubtract", "day", "Europe/Helsinki", instant("2024-04-01T00:30:00.123Z"), 1, instant("2024-03-31T01:30:00.123Z")},
		{"HelsinkiOverlapAdd", "$dateAdd", "day", "Europe/Helsinki", instant("2024-10-26T00:30:00.123Z"), 1, instant("2024-10-27T00:30:00.123Z")},
		{"HelsinkiOverlapSubtract", "$dateSubtract", "day", "Europe/Helsinki", instant("2024-10-28T01:30:00.123Z"), 1, instant("2024-10-27T01:30:00.123Z")},
		{"LordHoweGapAdd", "$dateAdd", "day", "Australia/Lord_Howe", instant("2024-10-04T15:45:00.123Z"), 1, instant("2024-10-05T15:45:00.123Z")},
		{"LordHoweGapSubtract", "$dateSubtract", "day", "Australia/Lord_Howe", instant("2024-10-06T15:15:00.123Z"), 1, instant("2024-10-05T15:45:00.123Z")},
		{"LordHoweOverlapAdd", "$dateAdd", "day", "Australia/Lord_Howe", instant("2024-04-05T14:45:00.123Z"), 1, instant("2024-04-06T14:45:00.123Z")},
		{"LordHoweOverlapSubtract", "$dateSubtract", "day", "Australia/Lord_Howe", instant("2024-04-07T15:15:00.123Z"), 1, instant("2024-04-06T15:15:00.123Z")},
		{"WinterToOverlap", "$dateAdd", "month", "America/New_York", instant("2024-01-03T06:30:00Z"), 10, instant("2024-11-03T06:30:00Z")},
		{"SummerToOverlap", "$dateAdd", "month", "Europe/Helsinki", instant("2024-09-27T00:30:00Z"), 1, instant("2024-10-27T00:30:00Z")},
		{"OverlapIdentity", "$dateAdd", "week", "America/New_York", instant("2024-11-03T06:30:00Z"), 0, instant("2024-11-03T06:30:00Z")},
		{"SkippedDay", "$dateAdd", "day", "Pacific/Apia", instant("2011-12-29T22:00:00Z"), 1, instant("2011-12-30T22:00:00Z")},
		{"MaximumMillis", "$dateAdd", "millisecond", "UTC", "$date", int64(math.MaxInt64), time.UnixMilli(math.MaxInt64)},
		{"MinimumMillis", "$dateAdd", "millisecond", "UTC", "$date", int64(math.MinInt64), time.UnixMilli(math.MinInt64)},
		{"LastDay", "$dateAdd", "day", "UTC", time.UnixMilli(math.MaxInt64 - 86400000), 1, time.UnixMilli(math.MaxInt64)},
		{"FirstDay", "$dateSubtract", "day", "UTC", time.UnixMilli(math.MinInt64 + 86400000 + 808), 1, time.UnixMilli(math.MinInt64 + 808)},
		{"CalendarDay", "$dateAdd", "day", "America/New_York", instant("2024-03-09T17:00:00Z"), whole, instant("2024-03-10T16:00:00Z")},
		{"ElapsedHours", "$dateAdd", "hour", "America/New_York", instant("2024-03-09T17:00:00Z"), 24, instant("2024-03-10T17:00:00Z")},
		{"LeapFebruary", "$dateAdd", "month", "UTC", instant("2024-01-31T12:15:30.123Z"), 1, instant("2024-02-29T12:15:30.123Z")},
		{"PreviousFebruary", "$dateSubtract", "month", "UTC", instant("2023-03-31T00:00:00Z"), 1, instant("2023-02-28T00:00:00Z")},
		{"Quarter", "$dateAdd", "quarter", "UTC", instant("2024-01-31T00:00:00Z"), 1, instant("2024-04-30T00:00:00Z")},
		{"LeapYear", "$dateSubtract", "year", "UTC", instant("2024-02-29T00:00:00Z"), 1, instant("2023-02-28T00:00:00Z")},
		{"LocalDay", "$dateAdd", "month", "America/New_York", instant("2024-04-01T01:00:00Z"), -1, instant("2024-03-01T02:00:00Z")},
		{"WideMillis", "$dateAdd", "millisecond", "UTC", "$date", int64(10000000000000), time.UnixMilli(10000000000000)},
		{"WideHours", "$dateSubtract", "hour", "UTC", "$date", 3000000, time.UnixMilli(-10800000000000)},
		{"Timestamp", "$dateAdd", "second", "UTC", primitive.Timestamp{T: 10, I: 4}, 1, time.UnixMilli(11000)},
		{"ObjectID", "$dateSubtract", "second", "UTC", primitive.ObjectID{0, 0, 0, 10}, 1, time.UnixMilli(9000)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"startDate", tc.date}, {"unit", tc.unit}, {"amount", tc.amount}, {"timezone", tc.zone}}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"v", bson.D{{tc.op, spec}}}}}}})
			require.NoError(t, err)
			var rows []struct{ V time.Time }
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.want.UnixMilli(), rows[0].V.UnixMilli())
		})
	}
}

func TestAggregateDateArithmeticErrors(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	power := bson.D{{"$pow", bson.A{0, -1}}}
	fraction, err := primitive.ParseDecimal128("1.2")
	require.NoError(t, err)
	epoch := time.UnixMilli(0)
	for _, op := range []string{"$dateAdd", "$dateSubtract"} {
		edge := int64(math.MaxInt64)
		minCode := int32(159)
		if op == "$dateSubtract" {
			edge = math.MinInt64
			minCode = 6045000
		}
		for _, tc := range []struct {
			name string
			spec any
			code int32
		}{
			{"Array", bson.A{bson.D{}}, 5166400},
			{"Unknown", bson.D{{"other", 1}}, 5166401},
			{"Missing", bson.D{{"unit", "day"}}, 5166402},
			{"Syntax", bson.D{{"unit", bson.D{{"$divide", 1}}}, {"other", 1}}, 16020},
			{"StartFirst", bson.D{{"amount", power}, {"unit", "day"}, {"startDate", divide}}, 2},
			{"UnitFirst", bson.D{{"amount", divide}, {"unit", power}, {"startDate", epoch}}, 28764},
			{"BadDate", bson.D{{"startDate", 1}, {"unit", "day"}, {"amount", 1}}, 5166403},
			{"BadAmount", bson.D{{"startDate", epoch}, {"unit", "day"}, {"amount", 1.5}}, 5166405},
			{"BadUnit", bson.D{{"startDate", "$date"}, {"unit", "bad"}, {"amount", 1}}, 9},
			{"UnitType", bson.D{{"startDate", "$date"}, {"unit", 1}, {"amount", 1}}, 5439013},
			{"TimeZone", bson.D{{"startDate", "$date"}, {"unit", "day"}, {"amount", 1}, {"timezone", "bad"}}, 40485},
			{"TimeZoneType", bson.D{{"startDate", "$date"}, {"unit", "day"}, {"amount", 1}, {"timezone", 1}}, 40517},
			{"DecimalFraction", bson.D{{"startDate", epoch}, {"unit", "day"}, {"amount", fraction}}, 5166405},
			{"EmptyZone", bson.D{{"startDate", epoch}, {"unit", "day"}, {"amount", 1}, {"timezone", ""}}, 40485},
			{"LowPartialSecond", bson.D{{"startDate", time.UnixMilli(math.MinInt64)}, {"unit", "day"}, {"amount", 0}}, 5166406},
			{"LowFraction", bson.D{{"startDate", time.UnixMilli(math.MinInt64 + 809)}, {"unit", "second"}, {"amount", 0}}, 5166406},
			{"PastEdge", bson.D{{"startDate", time.UnixMilli(edge)}, {"unit", "day"}, {"amount", 1}}, 5166406},
			{"MillisOverflow", bson.D{{"startDate", time.UnixMilli(edge)}, {"unit", "millisecond"}, {"amount", 1}}, 159},
			{"MinimumAmount", bson.D{{"startDate", time.UnixMilli(-1)}, {"unit", "millisecond"}, {"amount", int64(math.MinInt64)}}, minCode},
			{"DateOverflow", bson.D{{"startDate", epoch}, {"unit", "year"}, {"amount", 300000000}}, 5166406},
			{"IntervalOverflow", bson.D{{"startDate", epoch}, {"unit", "year"}, {"amount", 584942418}}, 5976500},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", 0}}}}, bson.D{{"$project", bson.D{{"v", bson.D{{op, tc.spec}}}}}}})
				if err == nil {
					var rows []bson.D
					err = cur.All(ctx, &rows)
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	}
}

func TestAggregateDateDiffBoundaries(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"weekday", "mOn"}})
	require.NoError(t, err)
	instant := func(s string) time.Time { v, err := time.Parse(time.RFC3339, s); require.NoError(t, err); return v }
	sunday := instant("2024-03-10T00:00:00Z")
	monday := instant("2024-03-11T00:00:00Z")
	for _, tc := range []struct {
		name, unit, zone  string
		start, end, first any
		want              int64
	}{
		{"DefaultSunday", "week", "UTC", sunday, monday, nil, 0},
		{"FieldMonday", "week", "UTC", sunday, monday, "$weekday", 1},
		{"ReverseMonday", "week", "UTC", monday, sunday, "MONDAY", -1},
		{"BeforeEpoch", "week", "UTC", time.UnixMilli(-1), time.UnixMilli(0), "thu", 1},
		{"LocalWeek", "week", "America/New_York", sunday, monday, "sunday", 1},
		{"SpringHour", "hour", "America/New_York", instant("2024-03-10T06:30:00Z"), instant("2024-03-10T07:30:00Z"), nil, 1},
		{"FallHour", "hour", "America/New_York", instant("2024-11-03T05:30:00Z"), instant("2024-11-03T06:30:00Z"), nil, 1},
		{"HalfHour", "minute", "Australia/Lord_Howe", instant("2024-04-06T14:45:00Z"), instant("2024-04-06T15:15:00Z"), nil, 30},
		{"LocalHour", "hour", "Asia/Kathmandu", instant("2024-01-01T00:10:00Z"), instant("2024-01-01T00:20:00Z"), nil, 1},
		{"CivilDay", "day", "America/New_York", instant("2024-03-09T17:00:00Z"), instant("2024-03-10T16:00:00Z"), nil, 1},
		{"IgnoreWeekday", "day", "UTC", sunday, monday, 1, 1},
		{"BSONDates", "second", "UTC", primitive.Timestamp{T: 10, I: 1}, primitive.ObjectID{0, 0, 0, 20}, nil, 10},
		{"NegativeMillis", "second", "UTC", time.UnixMilli(-1), time.UnixMilli(0), nil, 1},
		{"FullRange", "second", "UTC", time.UnixMilli(math.MinInt64), time.UnixMilli(math.MaxInt64), nil, 18446744073709551},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"startDate", tc.start}, {"endDate", tc.end}, {"unit", tc.unit}, {"timezone", tc.zone}}
			if tc.first != nil {
				spec = append(spec, bson.E{"startOfWeek", tc.first})
			}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"v", bson.D{{"$dateDiff", spec}}}}}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0]["v"])
		})
	}
}

func TestAggregateDateDiffValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	epoch := time.UnixMilli(0)
	for _, tc := range []struct {
		name string
		spec any
		code int32
	}{
		{"Array", bson.A{}, 5166301},
		{"Unknown", bson.D{{"other", 1}}, 5166302},
		{"MissingStart", bson.D{}, 5166303},
		{"MissingEnd", bson.D{{"startDate", epoch}}, 5166304},
		{"MissingUnit", bson.D{{"startDate", epoch}, {"endDate", epoch}}, 5166305},
		{"UnknownFirst", bson.D{{"unit", bson.D{{"$divide", 1}}}, {"other", 1}}, 5166302},
		{"MissingFirst", bson.D{{"unit", bson.D{{"$divide", 1}}}}, 5166303},
		{"StartSyntaxFirst", bson.D{{"unit", bson.D{{"$bad", 1}}}, {"startDate", bson.D{{"$divide", 1}}}, {"endDate", epoch}}, 16020},
		{"ZoneSyntaxBeforeWeekday", bson.D{{"startOfWeek", bson.D{{"$divide", 1}}}, {"timezone", bson.D{{"$bad", 1}}}, {"startDate", epoch}, {"endDate", epoch}, {"unit", "week"}}, 168},
		{"StartType", bson.D{{"startDate", 1}, {"endDate", epoch}, {"unit", "year"}}, 5166307},
		{"EndType", bson.D{{"startDate", epoch}, {"endDate", 1}, {"unit", "day"}}, 5166307},
		{"Unit", bson.D{{"startDate", "$d"}, {"endDate", epoch}, {"unit", "days"}}, 9},
		{"UnitType", bson.D{{"startDate", "$d"}, {"endDate", epoch}, {"unit", 1}}, 5439013},
		{"Zone", bson.D{{"startDate", "$d"}, {"endDate", epoch}, {"unit", "week"}, {"timezone", "bad"}}, 40485},
		{"Weekday", bson.D{{"startDate", "$d"}, {"endDate", epoch}, {"unit", "week"}, {"startOfWeek", "abc"}}, 5439016},
		{"WeekdayType", bson.D{{"startDate", "$d"}, {"endDate", epoch}, {"unit", "day"}, {"startOfWeek", 1}}, 5439015},
		{"Overflow", bson.D{{"startDate", time.UnixMilli(math.MinInt64)}, {"endDate", epoch}, {"unit", "millisecond"}}, 5166308},
		{"Underflow", bson.D{{"startDate", time.UnixMilli(math.MaxInt64)}, {"endDate", time.UnixMilli(-2)}, {"unit", "millisecond"}}, 5166308},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", 0}}}}, bson.D{{"$project", bson.D{{"v", bson.D{{"$dateDiff", tc.spec}}}}}}})
			if err == nil {
				var rows []bson.D
				err = cur.All(ctx, &rows)
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestAggregateDateTruncBoundaries(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"first", "Mon"}})
	require.NoError(t, err)
	instant := func(s string) time.Time { v, err := time.Parse(time.RFC3339, s); require.NoError(t, err); return v }
	two, err := primitive.ParseDecimal128("2.00")
	require.NoError(t, err)
	for _, tc := range []struct {
		name, unit, zone  string
		date, size, first any
		want              string
	}{
		{"SummerHours", "hour", "America/New_York", instant("2024-07-01T16:30:00Z"), two, nil, "2024-07-01T15:00:00Z"},
		{"FirstOverlap", "hour", "America/New_York", instant("2024-11-03T05:30:00Z"), 1, nil, "2024-11-03T05:00:00Z"},
		{"SecondOverlap", "hour", "America/New_York", instant("2024-11-03T06:30:00Z"), 1, nil, "2024-11-03T06:00:00Z"},
		{"SpringDay", "day", "America/New_York", instant("2024-03-11T12:00:00Z"), 1, nil, "2024-03-11T04:00:00Z"},
		{"BeforeReference", "week", "UTC", instant("1999-12-31T12:00:00Z"), 2, nil, "1999-12-19T00:00:00Z"},
		{"Sunday", "week", "UTC", instant("2000-01-10T00:00:00Z"), 2, nil, "2000-01-02T00:00:00Z"},
		{"Monday", "week", "UTC", instant("2000-01-10T00:00:00Z"), 2, "$first", "2000-01-03T00:00:00Z"},
		{"Saturday", "week", "UTC", instant("2000-01-10T00:00:00Z"), 2, "sat", "2000-01-01T00:00:00Z"},
		{"IgnoreWeekday", "day", "UTC", time.UnixMilli(-1), 1, 1, "1969-12-31T00:00:00Z"},
		{"Timestamp", "second", "UTC", primitive.Timestamp{T: 13, I: 5}, 5, nil, "1970-01-01T00:00:10Z"},
		{"ObjectID", "second", "UTC", primitive.ObjectID{0, 0, 0, 13}, 5, nil, "1970-01-01T00:00:10Z"},
		{"NegativeQuarter", "quarter", "UTC", instant("1999-12-31T00:00:00Z"), 2, nil, "1999-07-01T00:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"date", tc.date}, {"unit", tc.unit}, {"binSize", tc.size}, {"timezone", tc.zone}}
			if tc.first != nil {
				spec = append(spec, bson.E{"startOfWeek", tc.first})
			}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"v", bson.D{{"$dateTrunc", spec}}}}}}})
			require.NoError(t, err)
			var rows []struct{ V time.Time }
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, instant(tc.want), rows[0].V.UTC())
		})
	}
}

func TestAggregateDateTruncValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	epoch := time.UnixMilli(0)
	for _, tc := range []struct {
		name string
		spec any
		code int32
	}{
		{"Array", bson.A{}, 5439007},
		{"Unknown", bson.D{{"unit", bson.D{{"$divide", 1}}}, {"other", 1}}, 5439008},
		{"MissingDate", bson.D{}, 5439009},
		{"MissingUnit", bson.D{{"date", epoch}}, 5439010},
		{"InvalidDate", bson.D{{"date", 1}, {"unit", "hour"}}, 5439012},
		{"BadUnit", bson.D{{"date", "$d"}, {"unit", "hours"}}, 9},
		{"BadZone", bson.D{{"date", "$d"}, {"unit", "hour"}, {"timezone", "bad"}}, 40485},
		{"Weekday", bson.D{{"date", "$d"}, {"unit", "week"}, {"startOfWeek", "abc"}}, 5439016},
		{"WeekdayType", bson.D{{"date", "$d"}, {"unit", "day"}, {"startOfWeek", 1}}, 5439015},
		{"Fraction", bson.D{{"date", epoch}, {"unit", "day"}, {"binSize", 1.5}}, 5439017},
		{"Zero", bson.D{{"date", "$date"}, {"unit", "day"}, {"binSize", 0}}, 5439018},
		{"CalendarLimit", bson.D{{"date", epoch}, {"unit", "day"}, {"binSize", int64(100000000001)}}, 5439006},
		{"WidthOverflow", bson.D{{"date", epoch}, {"unit", "hour"}, {"binSize", int64(1 << 61)}}, 5439002},
		{"ResultOverflow", bson.D{{"date", time.UnixMilli(math.MinInt64 + 1_000_000_000_000)}, {"unit", "millisecond"}, {"binSize", int64(5_000_000_000_000_000_000)}}, 5439001},
		{"DistanceOverflow", bson.D{{"date", time.UnixMilli(math.MinInt64)}, {"unit", "hour"}}, 5439000},
		{"UnitBeforeSize", bson.D{{"date", epoch}, {"binSize", bson.D{{"$pow", bson.A{0, -1}}}}, {"unit", bson.D{{"$divide", bson.A{1, 0}}}}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", 0}}}}, bson.D{{"$project", bson.D{{"v", bson.D{{"$dateTrunc", tc.spec}}}}}}})
			if err == nil {
				var rows []bson.D
				err = cur.All(ctx, &rows)
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestAggregateDateParts(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"y", 2024}})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("2.0")
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		spec bson.D
		want string
	}{
		{"LeapDay", bson.D{{"year", "$y"}, {"month", decimal}, {"day", 29}}, "2024-02-29T00:00:00Z"},
		{"ISOYear", bson.D{{"isoWeekYear", 2020}, {"isoWeek", 1}, {"isoDayOfWeek", 1}}, "2019-12-30T00:00:00Z"},
		{"ISOOverflow", bson.D{{"isoWeekYear", 2020}, {"isoWeek", 53}, {"isoDayOfWeek", 8}}, "2021-01-04T00:00:00Z"},
		{"Millis", bson.D{{"year", 1970}, {"millisecond", int64(10000000000000)}}, "2286-11-20T17:46:40Z"},
		{"NegativeMillis", bson.D{{"year", 1970}, {"millisecond", -1}}, "1969-12-31T23:59:59.999Z"},
		{"Gap", bson.D{{"year", 2024}, {"month", 3}, {"day", 10}, {"hour", 2}, {"minute", 30}, {"timezone", "America/New_York"}}, "2024-03-10T07:30:00Z"},
		{"Overlap", bson.D{{"year", 2024}, {"month", 11}, {"day", 3}, {"hour", 1}, {"minute", 30}, {"timezone", "America/New_York"}}, "2024-11-03T06:30:00Z"},
		{"Offset", bson.D{{"year", 2024}, {"timezone", "+05:30"}}, "2023-12-31T18:30:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"v", bson.D{{"$dateFromParts", tc.spec}}}}}}})
			require.NoError(t, err)
			var rows []struct{ V time.Time }
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0].V.UTC().Format(time.RFC3339Nano))
		})
	}
	for _, v := range []any{primitive.Timestamp{T: 10, I: 2}, primitive.ObjectID{0, 0, 0, 10}} {
		cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"v", bson.D{{"$dateToParts", bson.D{{"date", v}, {"iso8601", true}, {"timezone", "-01:00"}}}}}}}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.Equal(t, bson.M{"isoWeekYear": int32(1970), "isoWeek": int32(1), "isoDayOfWeek": int32(3), "hour": int32(23), "minute": int32(0), "second": int32(10), "millisecond": int32(0)}, rows[0]["v"])
	}
}

func TestAggregateDatePartsValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	const from = "$dateFromParts"
	const to = "$dateToParts"
	for _, tc := range []struct {
		name, op string
		spec     any
		code     int32
	}{
		{"FromArray", from, bson.A{}, 40519},
		{"Unknown", from, bson.D{{"other", 1}}, 40518},
		{"MissingYear", from, bson.D{{"month", 2}}, 40516},
		{"Mixed", from, bson.D{{"year", 2024}, {"isoWeek", 1}}, 40489},
		{"MixedISO", from, bson.D{{"isoWeekYear", 2024}, {"day", 1}}, 40525},
		{"YearLow", from, bson.D{{"year", 0}}, 40523},
		{"ISOHigh", from, bson.D{{"isoWeekYear", 10000}}, 31095},
		{"MonthHigh", from, bson.D{{"year", 1}, {"month", 32768}}, 31034},
		{"HourLow", from, bson.D{{"year", 1}, {"hour", -32769}}, 31034},
		{"Fraction", from, bson.D{{"year", 1}, {"day", 1.5}}, 40515},
		{"ClockFirst", from, bson.D{{"year", 0}, {"hour", 1.5}, {"timezone", "bad"}}, 40515},
		{"FromZone", from, bson.D{{"year", "$y"}, {"timezone", "bad"}}, 40485},
		{"Overflow", from, bson.D{{"year", 1970}, {"millisecond", int64(math.MaxInt64)}}, 159},
		{"ToArray", to, bson.A{}, 40524},
		{"UnknownTo", to, bson.D{{"other", 1}}, 40520},
		{"MissingDate", to, bson.D{}, 40522},
		{"ToZone", to, bson.D{{"date", "$d"}, {"timezone", "bad"}}, 40485},
		{"ISOType", to, bson.D{{"date", nil}, {"iso8601", 1}}, 40521},
		{"DateType", to, bson.D{{"date", 1}}, 16006},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", 0}}}}, bson.D{{"$project", bson.D{{"v", bson.D{{tc.op, tc.spec}}}}}}})
			if err == nil {
				var rows []bson.D
				err = cur.All(ctx, &rows)
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestAggregateDateExtraction(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	// January 1, 2021 UTC belongs to ISO week 53 of 2020.
	stamp := primitive.Timestamp{T: 1609459200, I: 123}
	id := primitive.NewObjectIDFromTimestamp(time.Unix(1609459200, 0))
	_, err := c.InsertOne(ctx, bson.D{{"_id", id}, {"ts", stamp}, {"zone", "-01:00"}})
	require.NoError(t, err)
	for _, tc := range []struct {
		op        string
		utc, west any
	}{
		{"$year", int32(2021), int32(2020)}, {"$month", int32(1), int32(12)},
		{"$dayOfMonth", int32(1), int32(31)}, {"$dayOfWeek", int32(6), int32(5)},
		{"$dayOfYear", int32(1), int32(366)}, {"$hour", int32(0), int32(23)},
		{"$minute", int32(0), int32(0)}, {"$second", int32(0), int32(0)},
		{"$millisecond", int32(0), int32(0)}, {"$week", int32(0), int32(52)},
		{"$isoDayOfWeek", int32(5), int32(4)}, {"$isoWeek", int32(53), int32(53)},
		{"$isoWeekYear", int64(2020), int64(2020)},
	} {
		t.Run(tc.op, func(t *testing.T) {
			projection := bson.D{{"_id", 0}, {"timestamp", bson.D{{tc.op, "$ts"}}}, {"id", bson.D{{tc.op, bson.D{{"date", "$_id"}, {"timezone", "$zone"}}}}}, {"literal", bson.D{{tc.op, bson.A{bson.D{{"$literal", id}}}}}}, {"missing", bson.D{{tc.op, "$absent"}}}}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", projection}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, []bson.M{{"timestamp": tc.utc, "id": tc.west, "literal": tc.utc, "missing": nil}}, rows)
		})
	}
}

func TestAggregateDateExtractionValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		arg  any
		code int32
	}{
		{"EmptyArray", bson.A{}, 40536},
		{"TwoArgs", bson.A{1, 2}, 40536},
		{"ArrayObject", bson.A{bson.D{{"date", time.UnixMilli(0)}}}, 16006},
		{"MissingDate", bson.D{{"timezone", "UTC"}}, 40539},
		{"Unknown", bson.D{{"date", "$x"}, {"other", 1}}, 40535},
		{"NestedSyntax", bson.D{{"date", bson.D{{"$divide", 1}}}, {"other", 1}}, 16020},
		{"TimezoneSyntax", bson.D{{"timezone", bson.D{{"$divide", 1}}}}, 16020},
		{"InvalidDate", bson.D{{"date", 1}, {"timezone", "bad"}}, 16006},
		{"InvalidTimezone", bson.D{{"date", "$d"}, {"timezone", "bad"}}, 40485},
		{"TimezoneType", bson.D{{"date", "$d"}, {"timezone", 1}}, 40533},
		{"FoldDateFirst", bson.D{{"timezone", bson.D{{"$pow", bson.A{0, -1}}}}, {"date", bson.D{{"$divide", bson.A{1, 0}}}}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", 0}}}}, bson.D{{"$project", bson.D{{"v", bson.D{{"$year", tc.arg}}}}}}})
			if err == nil {
				var rows []bson.D
				err = cur.All(ctx, &rows)
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestAggregateDateToString(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	id := primitive.NewObjectIDFromTimestamp(time.Unix(1609459200, 0))
	_, err := c.InsertOne(ctx, bson.D{{"_id", id}, {"ts", primitive.Timestamp{T: 1609459200, I: 2}}, {"zone", "+05:30"}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		spec any
		want any
		code int32
	}{
		{"MonthNames", bson.D{{"date", "$ts"}, {"format", "%b %B %% %Z %z"}, {"timezone", "$zone"}}, "Jan January % 330 +0530", 0},
		{"Local", bson.D{{"date", "$_id"}, {"timezone", "$zone"}}, "2021-01-01T05:30:00.000", 0},
		{"London", bson.D{{"date", "$_id"}, {"timezone", "Europe/London"}}, "2021-01-01T00:00:00.000", 0},
		{"UTC", bson.D{{"date", "$_id"}, {"timezone", "+00:00"}}, "2021-01-01T00:00:00.000Z", 0},
		{"West", bson.D{{"date", "$_id"}, {"timezone", "-03:30"}, {"format", "%B %Z"}}, "December -210", 0},
		{"MissingZone", bson.D{{"date", "$ts"}, {"timezone", "$missing"}, {"onNull", 2}}, nil, 0},
		{"NullDate", bson.D{{"date", nil}, {"format", nil}, {"onNull", "absent"}}, "absent", 0},
		{"Array", bson.A{bson.D{{"date", "$_id"}}}, nil, 18629},
		{"Missing", bson.D{}, nil, 18628},
		{"Unknown", bson.D{{"other", 1}}, nil, 18534},
		{"Percent", bson.D{{"date", "$ts"}, {"format", "%%%"}}, nil, 18535},
		{"Invalid", bson.D{{"date", "$ts"}, {"format", "%q"}}, nil, 18536},
		{"Type", bson.D{{"date", "$ts"}, {"format", 1}}, nil, 18533},
		{"ZoneType", bson.D{{"date", "$ts"}, {"timezone", 1}}, nil, 40517},
		{"DateType", bson.D{{"date", 1}}, nil, 16006},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"_id", 0}, {"v", bson.D{{"$dateToString", tc.spec}}}}}}})
			var rows []bson.M
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"v": tc.want}}, rows)
		})
	}
}

func TestAggregateDateFromString(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"text", "2021-01-01"}, {"bad", "Bad/Zone"}})
	require.NoError(t, err)
	parse := func(s, format string) bson.D { return bson.D{{"dateString", s}, {"format", format}} }
	jan := primitive.NewDateTimeFromTime(time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))
	zoned := func(s, zone string) bson.D { return bson.D{{"dateString", s}, {"timezone", zone}} }
	utc := func(s string) primitive.DateTime {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return primitive.NewDateTimeFromTime(v)
	}
	for _, tc := range []struct {
		name string
		spec any
		want any
		code int32
	}{
		{"YearOnly", parse("2020", "%G"), utc("2019-12-30T00:00:00Z"), 0},
		{"WeekOnly", parse("2020-53", "%G-%V"), utc("2020-12-28T00:00:00Z"), 0},
		{"DayOnly", parse("2020-5", "%G-%u"), utc("2020-01-03T00:00:00Z"), 0},
		{"AutomaticOffsetMinutes", bson.D{{"dateString", "2021-01-02T12:34:56+05:60"}}, nil, 241},
		{"AutomaticOffsetCompact", bson.D{{"dateString", "2021-01-02T12:34:56+2360"}}, nil, 241},
		{"AutomaticComma", bson.D{{"dateString", "2021-01-02T12:34:56,123Z"}}, nil, 241},
		{"AutomaticZeroWeek", bson.D{{"dateString", "2021W00"}}, nil, 241},
		{"AutomaticInvalidWeek", bson.D{{"dateString", "2021-W54-1"}}, nil, 241},
		{"AutomaticInvalidMonth", bson.D{{"dateString", "2024-13"}, {"onError", "fallback"}}, "fallback", 0},
		{"AbbreviationUTC", zoned("2021-07-01 12:00:00 PST", "UTC"), utc("2021-07-01T20:00:00Z"), 0},
		{"AbbreviationZero", zoned("2021-07-01 12:00:00 PST", "+00:00"), utc("2021-07-01T20:00:00Z"), 0},
		{"AbbreviationConflict", zoned("2021-07-01 12:00:00 PST", "America/New_York"), nil, 241},
		{"AbbreviationFallback", bson.D{{"dateString", "2021-07-01 12:00:00 PST"}, {"timezone", "+02:00"}, {"onError", "fallback"}}, "fallback", 0},
		{"UnknownAbbreviation", bson.D{{"dateString", "2021-07-01 12:00:00 XYZ"}}, nil, 241},
		{"InvalidMilitaryZone", bson.D{{"dateString", "2021-07-01 12:00:00 J"}}, nil, 241},
		{"DoubleZone", bson.D{{"dateString", "2021-07-01 12:00:00Z PST"}}, nil, 241},
		{"AutomaticWeekZone", zoned("2021W012T12:30", "America/New_York"), utc("2021-01-05T17:30:00Z"), 0},
		{"AutomaticWeekConflict", bson.D{{"dateString", "2021W012T12:30Z"}, {"timezone", "+02:00"}, {"onError", "fallback"}}, "fallback", 0},
		{"ZeroWeek", parse("2020-00", "%G-%V"), nil, 241},
		{"GapNY", zoned("2021-03-14T02:30:00", "America/New_York"), utc("2021-03-14T07:30:00Z"), 0},
		{"OverlapNY", zoned("2021-11-07 01:30", "America/New_York"), utc("2021-11-07T06:30:00Z"), 0},
		{"OverlapBerlin", zoned("2021-10-31T02:30:00", "Europe/Berlin"), utc("2021-10-31T01:30:00Z"), 0},
		{"GapHalfHour", zoned("2021-10-03 02:15", "Australia/Lord_Howe"), utc("2021-10-02T15:45:00Z"), 0},
		{"OverlapHalfHour", zoned("2021-04-04 01:45", "Australia/Lord_Howe"), utc("2021-04-03T15:15:00Z"), 0},
		{"ExplicitGap", append(zoned("2021-03-14 02:30", "America/New_York"), bson.E{"format", "%Y-%m-%d %H:%M"}), utc("2021-03-14T07:30:00Z"), 0},
		{"ZeroOffset", zoned("2021-01-01T00:00:00Z", "+00:00"), jan, 0},
		{"ShortMonth", parse("1 jAn 2021", "%d %b %Y"), jan, 0},
		{"FullMonth", parse("01 January 2021", "%d %B %Y"), jan, 0},
		{"Week", parse("2020-53-5", "%G-%V-%u"), jan, 0},
		{"Ordinal", parse("2021-001", "%Y-%j"), jan + 86400000, 0},
		{"Minutes", parse("2021-01-01 +330", "%Y-%m-%d %Z"), jan - 19800000, 0},
		{"Offset", parse("2021-01-01 +05:30", "%Y-%m-%d %z"), jan - 19800000, 0},
		{"Fraction", parse("2021-1-1 00:00:00.1", "%Y-%m-%d %H:%M:%S.%L"), jan + 100, 0},
		{"Percent", parse("2021%01%01", "%Y%%%m%%%d"), jan, 0},
		{"InvalidDate", parse("2021-02-29", "%Y-%m-%d"), nil, 241},
		{"Incomplete", parse("2021", "%Y"), nil, 241},
		{"EmptyFormat", parse("$text", ""), nil, 241},
		{"Conflict", bson.D{{"dateString", "2021-01-01T00:00:00Z"}, {"timezone", "+02:00"}, {"onError", "fallback"}}, "fallback", 0},
		{"InvalidZone", bson.D{{"dateString", "$text"}, {"timezone", "$bad"}, {"onError", 1}}, nil, 40485},
		{"NullWithInvalidZone", bson.D{{"dateString", nil}, {"timezone", "Bad/Zone"}, {"onNull", 1}}, nil, 40485},
		{"NullFormat", bson.D{{"dateString", "$text"}, {"format", nil}, {"onNull", 1}}, nil, 0},
		{"Type", bson.D{{"dateString", 1}}, nil, 241},
		{"Array", bson.A{}, nil, 40540},
		{"Missing", bson.D{}, nil, 40542},
		{"Unknown", bson.D{{"other", 1}}, nil, 40541},
		{"InvalidFormat", bson.D{{"dateString", "$text"}, {"format", "%q"}, {"onError", 1}}, nil, 18536},
		{"FormatType", bson.D{{"dateString", "$text"}, {"format", 1}}, nil, 40684},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"_id", 0}, {"v", bson.D{{"$dateFromString", tc.spec}}}}}}})
			var rows []bson.M
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"v": tc.want}}, rows)
		})
	}
}

func TestAggregateDateFromStringAutomatic(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct{ input, want string }{
		{"2024-001T25000", "5000-01-01T02:00:00Z"},
		{"2024-01-01T236000", "6000-01-01T23:00:00Z"},
		{"20240101T12345", "2024-01-01T12:34:05Z"},
		{"2024-001", "2024-01-01T00:00:00Z"},
		{"2024-031", "2024-01-31T00:00:00Z"},
		{"2024-015T12:23Z", "2024-01-15T12:23:00Z"},
		{"2024-001T15:00:00+0200", "2024-01-01T13:00:00Z"},
		{"Jan 1, 2021", "2021-01-01T00:00:00Z"},
		{"1 January 2021", "2021-01-01T00:00:00Z"},
		{"01/02/2021", "2021-01-02T00:00:00Z"},
		{"01-02-2021", "2021-02-01T00:00:00Z"},
		{"20210102", "2021-01-02T00:00:00Z"},
		{"2021/01/02", "2021-01-02T00:00:00Z"},
		{"2021-01-02 14:15:16.123", "2021-01-02T14:15:16.123Z"},
		{"2021-01-02T14:15:16+0200", "2021-01-02T12:15:16Z"},
		{"Fri, 01 Jan 2021 00:00:00 GMT", "2021-01-01T00:00:00Z"},
		{"Oct 20 2020 11:20am", "2020-10-20T11:20:00Z"},
		{"2021-01-02T12:34:56+530", "2021-01-02T07:04:56Z"},
		{"2021-01-02T12:34:56+5:30", "2021-01-02T07:04:56Z"},
		{"2021-1-2T12:34:56+0530", "2021-01-02T07:04:56Z"},
		{"2021-W01-2 UTC", "2021-01-05T00:00:00Z"},
		{"2021-07-01 12:00:00 pst", "2021-07-01T20:00:00Z"},
		{"2021-07-01T12:00:00PDT", "2021-07-01T19:00:00Z"},
		{"2021-07-01 12:00:00 (PST)", "2021-07-01T20:00:00Z"},
		{"2021-07-01 12:00:00 NDT", "2021-07-01T14:30:52Z"},
		{"2021-07-01 12:00:00 IST", "2021-07-01T10:00:00Z"},
		{"2021-07-01 12:00:00 ACDT", "2021-07-01T01:30:00Z"},
		{"2021-07-01 12:00:00 WITA", "2021-07-01T04:00:00Z"},
		{"2021-07-01 12:00:00 K", "2021-07-01T02:00:00Z"},
		{"2021-07-01 12:00:00 GMT+05:30", "2021-07-01T06:30:00Z"},
		{"2021-07-01 PST", "2021-07-01T08:00:00Z"},
		{"2021W01", "2021-01-04T00:00:00Z"},
		{"2020W537", "2021-01-03T00:00:00Z"},
		{"2021-W012", "2021-01-05T00:00:00Z"},
		{"2021W01-2", "2021-01-05T00:00:00Z"},
		{"2021-W01-0", "2021-01-03T00:00:00Z"},
		{"2021-W01 09:20", "2021-01-04T09:20:00Z"},
		{"2021W012T15:04:05.321+0530", "2021-01-05T09:34:05.321Z"},
		{"2021-W01-2T12:00:00-03:30", "2021-01-05T15:30:00Z"},
		{"2021W012T123456Z", "2021-01-05T12:34:56Z"},
		{"20210102T123456Z", "2021-01-02T12:34:56Z"},
		{"2021-01-02t12:34:56z", "2021-01-02T12:34:56Z"},
		{"2021-01-02T12:34+05", "2021-01-02T07:34:00Z"},
		{"2021-01-02 12:34+0530", "2021-01-02T07:04:00Z"},
		{"2024-02Z", "2024-02-01T00:00:00Z"},
		{"2021-02-01+05:00", "2021-01-31T19:00:00Z"},
		{"2021-W01", "2021-01-04T00:00:00Z"},
		{"2021-W01-2", "2021-01-05T00:00:00Z"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			date, err := time.Parse(time.RFC3339, tc.want)
			require.NoError(t, err)
			want := primitive.NewDateTimeFromTime(date)
			project := bson.D{{"_id", 0},
				{"parsed", bson.D{{"$dateFromString", bson.D{{"dateString", tc.input}}}}},
				{"cast", bson.D{{"$toDate", tc.input}}},
				{"converted", bson.D{{"$convert", bson.D{{"input", tc.input}, {"to", "date"}}}}},
			}
			cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", project}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, []bson.M{{"parsed": want, "cast": want, "converted": want}}, rows)
		})
	}
}

// TestAggregateDateFromStringAbbreviations checks field evaluation against
// fixed UTC offsets observed on MongoDB 8.0.29, including historical seconds.
func TestAggregateDateFromStringAbbreviations(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	var docs []any
	expected := map[string]primitive.DateTime{}
	wall := time.Date(2022, 1, 3, 17, 23, 41, 0, time.UTC)
	for _, group := range []struct {
		seconds int
		names   string
	}{
		{-43200, "Y"},
		{-39600, "SST X"},
		{-36000, "AHST BDT HST W"},
		{-34200, "HDT HPT HWT"},
		{-32400, "AHDT AKST V YST"},
		{-28800, "AKDT PST U YDT YPT YWT"},
		{-26248, "EMT"},
		{-25200, "MST PDT PPT PWT T YDDT"},
		{-21600, "CST MDT MPT MWT PDDT S"},
		{-20173, "SJMT"},
		{-19776, "HMT"},
		{-18840, "QMT"},
		{-18000, "CDT CPT CWT EST MDDT R"},
		{-17340, "PPMT"},
		{-16800, "SDMT"},
		{-15408, "CMT"},
		{-14660, "FFMT"},
		{-14400, "AST CDDT EDT EPT EWT Q"},
		{-14309, "BMT"},
		{-13884, "SMT"},
		{-13840, "AMT"},
		{-13236, "PMT"},
		{-12600, "NST"},
		{-10800, "ADT APT AWT EDDT P"},
		{-9052, "NDT"},
		{-9000, "NPT NWT"},
		{-7200, "ADDT O"},
		{-5400, "NDDT"},
		{-4056, "FMT"},
		{-3600, "N"},
		{-1521, "DMT"},
		{0, "GMT UCT UTC WET Z"},
		{3600, "A BST CET MET WAT WEST"},
		{5040, "WMT"},
		{5736, "KMT"},
		{5794, "RMT"},
		{7200, "B BDST CAT CEST EET IST MEST SAST WAST WEMT"},
		{8440, "JMT"},
		{9017, "MMT"},
		{9394, "LST"},
		{10751, "TBMT"},
		{10800, "C CEMT EAT EEST IDT MSK"},
		{12344, "TMT"},
		{14400, "D IDDT MSD"},
		{16279, "MDST"},
		{18000, "E PKT"},
		{21600, "F PKST"},
		{25025, "IMT"},
		{25200, "G WIB"},
		{25590, "PLMT"},
		{28800, "AWST H HKT WITA"},
		{30600, "KST"},
		{32400, "AWDT HKST I JST WIT"},
		{34200, "ACST CAST"},
		{36000, "AEST CHST GST JDT K KDT"},
		{37800, "ACDT"},
		{39600, "AEDT GDT L"},
		{41400, "NZMT"},
		{43200, "M NZST"},
		{46800, "NZDT"},
	} {
		for _, name := range strings.Fields(group.names) {
			docs = append(docs, bson.D{{"_id", name}, {"s", "2022-01-03 17:23:41 " + name}})
			expected[name] = primitive.NewDateTimeFromTime(wall.Add(-time.Duration(group.seconds) * time.Second))
		}
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	project := bson.D{
		{"parsed", bson.D{{"$dateFromString", bson.D{{"dateString", "$s"}}}}},
		{"cast", bson.D{{"$toDate", "$s"}}},
		{"converted", bson.D{{"$convert", bson.D{{"input", "$s"}, {"to", "date"}}}}},
	}
	cur, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", project}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, len(expected))
	for _, row := range rows {
		name := row["_id"].(string)
		require.Contains(t, expected, name)
		for _, field := range []string{"parsed", "cast", "converted"} {
			require.Equal(t, expected[name], row[field], "%s %s", name, field)
		}
		delete(expected, name)
	}
	require.Empty(t, expected)
}
