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
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateBucket covers the $bucket and $bucketAuto aggregation stages.
func TestAggregateBucket(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	docs := []any{
		bson.D{{"_id", "d0"}, {"value", int32(0)}, {"price", int32(10)}},
		bson.D{{"_id", "d1"}, {"value", int32(1)}, {"price", int32(20)}},
		bson.D{{"_id", "d2"}, {"value", int32(2)}, {"price", int32(30)}},
		bson.D{{"_id", "d3"}, {"value", int32(3)}, {"price", int32(40)}},
		bson.D{{"_id", "d4"}, {"value", int32(4)}, {"price", int32(50)}},
		bson.D{{"_id", "d5"}, {"value", int32(5)}, {"price", int32(60)}},
		bson.D{{"_id", "d6"}, {"value", int32(6)}, {"price", int32(70)}},
		bson.D{{"_id", "d7"}, {"value", int32(7)}, {"price", int32(80)}},
		bson.D{{"_id", "d8"}, {"value", int32(8)}, {"price", int32(90)}},
		bson.D{{"_id", "d9"}, {"value", int32(9)}, {"price", int32(100)}},
	}

	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)

	t.Run("BucketDefaultOutput", func(t *testing.T) {
		t.Parallel()

		// buckets [0,3), [3,6), [6,10); default output counts documents.
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucket", bson.D{
				{"groupBy", "$value"},
				{"boundaries", bson.A{int32(0), int32(3), int32(6), int32(10)}},
			}}},
		})
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		require.Len(t, res, 3)
		assert.Equal(t, bson.D{{"_id", int32(0)}, {"count", int32(3)}}, res[0])
		assert.Equal(t, bson.D{{"_id", int32(3)}, {"count", int32(3)}}, res[1])
		assert.Equal(t, bson.D{{"_id", int32(6)}, {"count", int32(4)}}, res[2])
	})

	t.Run("BucketDefaultBucket", func(t *testing.T) {
		t.Parallel()

		// values 6..9 fall outside the boundaries and go to the "Other" bucket.
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucket", bson.D{
				{"groupBy", "$value"},
				{"boundaries", bson.A{int32(0), int32(3), int32(6)}},
				{"default", "Other"},
			}}},
		})
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		require.Len(t, res, 3)
		assert.Equal(t, bson.D{{"_id", int32(0)}, {"count", int32(3)}}, res[0])
		assert.Equal(t, bson.D{{"_id", int32(3)}, {"count", int32(3)}}, res[1])
		// the default bucket is always last.
		assert.Equal(t, bson.D{{"_id", "Other"}, {"count", int32(4)}}, res[2])
	})

	t.Run("BucketExplicitOutput", func(t *testing.T) {
		t.Parallel()

		// explicit output summing the "price" field per bucket.
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucket", bson.D{
				{"groupBy", "$value"},
				{"boundaries", bson.A{int32(0), int32(5), int32(10)}},
				{"output", bson.D{
					{"total", bson.D{{"$sum", "$price"}}},
					{"count", bson.D{{"$sum", int32(1)}}},
				}},
			}}},
		})
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		require.Len(t, res, 2)
		// prices 10+20+30+40+50 = 150; 60+70+80+90+100 = 400.
		assert.Equal(t, bson.D{{"_id", int32(0)}, {"total", int32(150)}, {"count", int32(5)}}, res[0])
		assert.Equal(t, bson.D{{"_id", int32(5)}, {"total", int32(400)}, {"count", int32(5)}}, res[1])
	})

	t.Run("BucketAuto", func(t *testing.T) {
		t.Parallel()

		// 10 distinct values split into 4 buckets: sizes 3,3,3,1.
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucketAuto", bson.D{
				{"groupBy", "$value"},
				{"buckets", int32(4)},
			}}},
		})
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		require.Len(t, res, 4)

		assert.Equal(t, bson.D{{"_id", bson.D{{"min", int32(0)}, {"max", int32(3)}}}, {"count", int32(3)}}, res[0])
		assert.Equal(t, bson.D{{"_id", bson.D{{"min", int32(3)}, {"max", int32(6)}}}, {"count", int32(3)}}, res[1])
		assert.Equal(t, bson.D{{"_id", bson.D{{"min", int32(6)}, {"max", int32(9)}}}, {"count", int32(3)}}, res[2])
		assert.Equal(t, bson.D{{"_id", bson.D{{"min", int32(9)}, {"max", int32(9)}}}, {"count", int32(1)}}, res[3])
	})

	t.Run("BucketBoundariesTooFewError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucket", bson.D{
				{"groupBy", "$value"},
				{"boundaries", bson.A{int32(0)}},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})

	t.Run("BucketBoundariesNotAscendingError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucket", bson.D{
				{"groupBy", "$value"},
				{"boundaries", bson.A{int32(0), int32(5), int32(3)}},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})

	t.Run("BucketNoMatchingBucketError", func(t *testing.T) {
		t.Parallel()

		// value 9 falls outside [0,5) and no default is specified.
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucket", bson.D{
				{"groupBy", "$value"},
				{"boundaries", bson.A{int32(0), int32(5)}},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})

	t.Run("BucketAutoNonPositiveBucketsError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$bucketAuto", bson.D{
				{"groupBy", "$value"},
				{"buckets", int32(0)},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})
}

func TestAggregateBucketAutoGranularity(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.M{
		"preferred": bson.A{0, 0, 1.5, 1.6, 2.1, 3.8, 4, 9},
		"powers":    bson.A{1, 2, 3, 4, 5, 8},
		"decimal":   bson.A{decimal("0.8"), decimal("1.0"), decimal("1.55"), decimal("2.2")},
		"zero":      bson.A{0, 0, 10, 11},
		"negative":  bson.A{-1},
		"nan":       bson.A{math.NaN()},
		"infinity":  bson.A{math.Inf(1)},
		"string":    bson.A{"number"},
	})
	require.NoError(t, err)
	run := func(field string, count int, granularity any) ([]bson.M, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$unwind": "$" + field},
			bson.M{"$bucketAuto": bson.M{
				"groupBy": "$" + field, "buckets": count, "granularity": granularity,
				"output": bson.M{"count": bson.M{"$sum": 1}},
			}},
		})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}

	for _, tc := range []struct {
		field, series string
		buckets       int
		ranges        [][2]float64
		counts        []int
	}{
		{"preferred", "R5", 3, [][2]float64{{0, 1.6}, {1.6, 4}, {4, 10}}, []int{3, 3, 2}},
		{"powers", "POWERSOF2", 2, [][2]float64{{0.5, 4}, {4, 16}}, []int{3, 3}},
		{"zero", "1-2-5", 2, [][2]float64{{0, 5}, {5, 20}}, []int{2, 2}},
		{"powers", "E24", 1, [][2]float64{{0.91, 8.2}}, []int{6}},
	} {
		t.Run(tc.field+"/"+tc.series, func(t *testing.T) {
			rows, err := run(tc.field, tc.buckets, tc.series)
			require.NoError(t, err)
			require.Len(t, rows, len(tc.ranges))
			for i, row := range rows {
				bounds := row["_id"].(bson.M)
				require.InDelta(t, tc.ranges[i][0], bounds["min"], 1e-14)
				require.InDelta(t, tc.ranges[i][1], bounds["max"], 1e-14)
				require.EqualValues(t, tc.counts[i], row["count"])
			}
		})
	}

	rows, err := run("decimal", 2, "R5")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	want := [][2]string{{"0.63", "1.6"}, {"1.6", "2.5"}}
	for i, row := range rows {
		bounds := row["_id"].(bson.M)
		for j, key := range []string{"min", "max"} {
			d, ok := bounds[key].(primitive.Decimal128)
			require.True(t, ok)
			actual, ok := new(big.Rat).SetString(d.String())
			require.True(t, ok)
			expected, ok := new(big.Rat).SetString(want[i][j])
			require.True(t, ok)
			require.Equal(t, expected, actual)
		}
		require.EqualValues(t, 3-i*2, row["count"])
	}
	for _, tc := range []struct {
		field       string
		granularity any
		code        int32
	}{
		{"powers", "missing", 40257}, {"powers", 1, 40261},
		{"string", "R5", 40258}, {"nan", "E24", 40259}, {"negative", "R5", 40260},
	} {
		_, err := run(tc.field, 1, tc.granularity)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, tc.code, commandErr.Code)
	}
}

func TestAggregateBucketAutoBoundaryParity(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}

	for _, tc := range []struct {
		name, series string
		value        any
		min, max     any
	}{
		{"BelowE24Boundary", "E24", math.Nextafter(0.11, 0), 0.1, 0.11},
		{"OnE24Boundary", "E24", 0.11, 0.1, 0.12},
		{"AboveE24Boundary", "E24", math.Nextafter(0.11, math.Inf(1)), 0.11, 0.12},
		{"Int32", "1-2-5", int32(2000000000), 1e9, 5e9},
		{"Int64RoundsToBoundary", "R5", int64(1000000000000000001), 6.3e17, 1.6e18},
		{"DoubleOverflow", "R5", math.MaxFloat64, 1.5999999999999998e308, math.Inf(1)},
		{"PreferredSubnormal", "R5", math.SmallestNonzeroFloat64, float64(0), 20 * math.SmallestNonzeroFloat64},
		{"PowerSubnormal", "POWERSOF2", math.SmallestNonzeroFloat64, float64(0), 2 * math.SmallestNonzeroFloat64},
		{"DoubleBelowPower", "POWERSOF2", math.Nextafter(1<<30, 0), int32(1 << 29), int64(1 << 31)},
		{"DoubleAbovePower", "POWERSOF2", math.Nextafter(1<<30, math.Inf(1)), int32(1 << 29), int64(1 << 31)},
		{"Int32BelowPower", "POWERSOF2", int32(1<<30 - 1), int32(1 << 29), int32(1 << 30)},
		{"Int64AbovePower", "POWERSOF2", int64(1<<60 + 1), int64(1 << 60), int64(1 << 61)},
		{"DecimalAbovePower", "POWERSOF2", decimal("1073741824.000000000000000000000001"), "536870912", "2147483648"},
		{"DecimalBelowPower", "POWERSOF2", decimal("1073741823.999999999999999999999999"), "536870912", "2147483648"},
		{"PreferredDecimalUnderflow", "R5", decimal("1E-6176"), "1E-6176", "1E-6176"},
		{"PreferredDecimalOverflow", "R5", decimal("9.999999999999999999999999999999999E+6144"),
			"9.999999999999999999999999999999999E+6144", "9.999999999999999999999999999999999E+6144"},
		{"PreferredDecimalFiniteLimit", "R5", decimal("1E+308"), "6.3E+307", "1.6E+308"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$bucketAuto": bson.M{
					"groupBy": bson.M{"$literal": tc.value}, "buckets": 1, "granularity": tc.series,
				}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			bounds := rows[0]["_id"].(bson.M)
			for key, expected := range (bson.M{"min": tc.min, "max": tc.max}) {
				if want, ok := expected.(string); ok {
					value, ok := bounds[key].(primitive.Decimal128)
					require.True(t, ok)
					actual, ok := new(big.Rat).SetString(value.String())
					require.True(t, ok)
					expected, ok := new(big.Rat).SetString(want)
					require.True(t, ok)
					require.Equal(t, expected, actual)
					continue
				}
				require.Equal(t, expected, bounds[key])
			}
		})
	}
}

func TestAggregateBucketAutoBucketSizes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{
		"uneven": bson.A{0, 1, 2, 3, 4, 5, 6},
		"ties":   bson.A{0, 1, 1, 1, 2, 3, 4, 5, 6, 7},
		"few":    bson.A{1, 1, 2},
		"arrays": bson.A{bson.A{1}, 1, bson.A{1}, bson.A{2}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		field   string
		buckets int
		want    []int32
	}{
		{"uneven", 3, []int32{2, 2, 3}},
		{"ties", 4, []int32{4, 3, 3}},
		{"few", 10, []int32{2, 1}},
		{"arrays", 4, []int32{1, 2, 1}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$unwind": "$" + tc.field},
				bson.M{"$bucketAuto": bson.M{"groupBy": "$" + tc.field, "buckets": tc.buckets}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []struct{ Count int32 }
			require.NoError(t, cursor.All(ctx, &rows))
			var counts []int32
			for _, row := range rows {
				counts = append(counts, row.Count)
			}
			require.Equal(t, tc.want, counts)
		})
	}
}

func TestAggregateBucketAutoArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}, bson.M{"v": 3}})
	require.NoError(t, err)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	run := func(spec any) ([]bson.M, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$bucketAuto": spec}})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	for _, spec := range []any{
		bson.D{{"groupBy", "$v"}, {"buckets", decimal("2.00")}},
		bson.D{{"groupBy", bson.D{{"$add", bson.A{"$v", 0}}}}, {"buckets", float64(2)}, {"output", bson.D{}}},
	} {
		rows, err := run(spec)
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.EqualValues(t, 2, rows[0]["count"])
		require.EqualValues(t, 1, rows[1]["count"])
	}
	for _, tc := range []struct {
		spec any
		code int32
	}{
		{0, 40240},
		{bson.D{{"groupBy", "v"}, {"buckets", 2}}, 40239},
		{bson.D{{"groupBy", bson.D{{"v", "$v"}}}, {"buckets", 2}}, 40239},
		{bson.D{{"groupBy", "$v"}, {"buckets", "two"}}, 40241},
		{bson.D{{"groupBy", "$v"}, {"buckets", decimal("2.01")}}, 40242},
		{bson.D{{"groupBy", "$v"}, {"buckets", int64(1) << 31}}, 40242},
		{bson.D{{"groupBy", "$v"}, {"buckets", decimal("NaN")}}, 40242},
		{bson.D{{"groupBy", "$v"}, {"buckets", decimal("-1")}}, 40243},
		{bson.D{{"groupBy", "$v"}, {"buckets", 2}, {"output", false}}, 40244},
		{bson.D{{"groupBy", "$v"}, {"buckets", 2}, {"extra", true}}, 40245},
		{bson.D{{"groupBy", "$v"}}, 40246},
	} {
		_, err := run(tc.spec)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, tc.code, commandErr.Code, "%v", tc.spec)
	}
}

func TestAggregateBucketArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"v": -1}, bson.M{"v": 1}, bson.M{"v": 2}, bson.M{"v": 3}})
	require.NoError(t, err)
	run := func(spec any, empty bool) ([]bson.M, error) {
		t.Helper()
		pipeline := bson.A{}
		if empty {
			pipeline = append(pipeline, bson.M{"$match": bson.M{"v": 42}})
		}
		pipeline = append(pipeline, bson.M{"$bucket": spec})
		cursor, err := collection.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	rows, err := run(bson.D{
		{"groupBy", "$v"},
		{"boundaries", bson.A{0, bson.M{"$add": bson.A{1, 1}}, 4}},
		{"default", bson.M{"$subtract": bson.A{0, 5}}},
	}, false)
	require.NoError(t, err)
	require.Equal(t, []bson.M{
		{"_id": int32(-5), "count": int32(1)},
		{"_id": int32(0), "count": int32(1)},
		{"_id": int32(2), "count": int32(2)},
	}, rows)

	rows, err = run(bson.D{
		{"groupBy", bson.M{"$literal": bson.A{1}}},
		{"boundaries", bson.A{bson.A{0}, bson.A{1}, bson.A{2}}},
		{"output", bson.D{}},
	}, false)
	require.NoError(t, err)
	require.Equal(t, []bson.M{{"_id": bson.A{int32(1)}}}, rows)

	for _, tc := range []struct {
		spec any
		code int32
	}{
		{0, 40201},
		{bson.D{{"groupBy", "v"}, {"boundaries", bson.A{0, 2}}}, 40202},
		{bson.D{{"groupBy", "$v"}, {"boundaries", 1}}, 40200},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, "$v"}}}, 40191},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0}}}, 40192},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, "two"}}}, 40193},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, 0}}}, 40194},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, 2}}, {"default", "$v"}}, 40195},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, 2}}, {"output", 1}}, 40196},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, 2}}, {"extra", true}}, 40197},
		{bson.D{{"groupBy", "$v"}}, 40198},
		{bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, 2}}, {"default", 1}}, 40199},
	} {
		_, err := run(tc.spec, true)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, tc.code, commandErr.Code, "%v", tc.spec)
	}
	_, err = run(bson.D{{"groupBy", "$v"}, {"boundaries", bson.A{0, 2}}}, false)
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 7158303, commandErr.Code)
}

// TestAggregateBucketAutoInputOrder distinguishes incoming order from the
// grouping sort and from the explicit sort used by ranked accumulators.
func TestAggregateBucketAutoInputOrder(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	var docs []any
	for i, v := range []int{6, 3, 4, 1, 5, 2} {
		docs = append(docs, bson.M{"_id": i, "v": v, "a": bson.A{v}, "obj": bson.M{"v": v}})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	concat := !setup.IsMongoDB(t) || mongoVersionAtLeast(t, ctx, c, 8, 1)
	for _, direction := range []int{1, -1} {
		out := bson.M{
			"first": bson.M{"$first": "$v"}, "last": bson.M{"$last": "$v"},
			"head": bson.M{"$firstN": bson.M{"input": "$v", "n": 2}},
			"tail": bson.M{"$lastN": bson.M{"input": "$v", "n": 2}},
			"all":  bson.M{"$push": "$v"}, "merged": bson.M{"$mergeObjects": "$obj"},
			"rank": bson.M{"$top": bson.M{"sortBy": bson.M{"v": 1}, "output": "$v"}},
		}
		if concat {
			out["concat"] = bson.M{"$concatArrays": "$a"}
		}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{
			{{"$sort", bson.M{"_id": direction}}},
			{{"$bucketAuto", bson.M{"groupBy": "$v", "buckets": 2, "output": out}}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		row := func(lo, hi, x, y, z int32) bson.M {
			if direction < 0 {
				x, z = z, x
			}
			r := bson.M{"_id": bson.M{"min": lo, "max": hi}, "first": x, "last": z, "head": bson.A{x, y}, "tail": bson.A{y, z}, "all": bson.A{x, y, z}, "merged": bson.M{"v": z}, "rank": lo}
			if concat {
				r["concat"] = bson.A{x, y, z}
			}
			return r
		}
		require.Equal(t, []bson.M{row(1, 4, 3, 1, 2), row(4, 6, 6, 4, 5)}, rows)
	}
}

func TestAggregateBucketSelectionCounts(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := func(stage, op string, n any, code int32, rows int) {
		t.Helper()
		spec := bson.M{"input": "$v", "n": n}
		if op == "$topN" || op == "$bottomN" {
			spec = bson.M{"sortBy": bson.M{"v": 1}, "output": "$v", "n": n}
		}
		arg := bson.M{"groupBy": "$v", "output": bson.M{"result": bson.M{op: spec}}}
		if stage == "$bucket" {
			arg["boundaries"] = bson.A{1, 4}
		} else {
			arg["buckets"] = 1
		}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{{{stage, arg}}})
		var got []bson.M
		if err == nil {
			err = cur.All(ctx, &got)
		}
		if code != 0 {
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce, "%s %s %v", stage, op, n)
			require.Equal(t, code, ce.Code, "%s %s %v", stage, op, n)
			return
		}
		require.NoError(t, err)
		require.Len(t, got, rows)
		if rows > 0 {
			require.Len(t, got[0]["result"], 2)
		}
	}
	ops := []string{"$firstN", "$lastN", "$minN", "$maxN", "$topN", "$bottomN"}
	for _, op := range ops {
		check("$bucketAuto", op, "$min", 4544714, 0)
		check("$bucketAuto", op, bson.M{"$add": bson.A{"$max", 1}}, 4544714, 0)
		check("$bucketAuto", op, 0, 0, 0)
		check("$bucket", op, 0, 0, 0)
		check("$bucket", op, "$min", 0, 0)
	}
	require.NoError(t, c.Database().CreateCollection(ctx, c.Name()))
	for _, op := range ops {
		check("$bucket", op, 0, 7548606, 0)
		check("$bucket", op, "$min", 0, 0)
		check("$bucketAuto", op, 0, 0, 0)
	}
	_, err := c.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}, bson.M{"v": 3}})
	require.NoError(t, err)
	for _, op := range ops {
		check("$bucketAuto", op, "$min", 4544714, 0)
		check("$bucketAuto", op, 0, 5787908, 0)
		check("$bucketAuto", op, 1.5, 5787903, 0)
		check("$bucketAuto", op, "bad", 5787902, 0)
		check("$bucketAuto", op, bson.M{"$cond": bson.A{true, 2, "$max"}}, 0, 1)
		check("$bucket", op, 0, 7548606, 0)
		check("$bucket", op, "$min", 7548607, 0)
		check("$bucket", op, bson.M{"$add": bson.A{1, 1}}, 0, 1)
	}
}

func TestAggregateBucketSelectionOrder(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}})
	require.NoError(t, err)
	mongo9 := setup.IsMongoDB(t) && mongoVersionAtLeast(t, ctx, c, 9, 0)
	div := bson.M{"$divide": bson.A{1, 0}}
	sqrt := bson.M{"$sqrt": -1}
	for _, op := range []string{"$firstN", "$lastN", "$minN", "$maxN", "$topN", "$bottomN"} {
		fractional := int32(7548606)
		if mongo9 && op != "$minN" && op != "$maxN" {
			fractional = 0
		}
		for _, tc := range []struct {
			n, input    any
			fixed, auto int32
		}{
			{div, sqrt, 2, 2},
			{sqrt, div, 28714, 28714},
			{"$min", div, 2, 4544714},
			{0, div, 2, 2},
			{1.9, "$v", fractional, 5787903},
			{2.1, "$v", 7548606, 5787903},
		} {
			for _, first := range []bool{false, true} {
				args := bson.D{{"input", tc.input}, {"n", tc.n}}
				if op == "$topN" || op == "$bottomN" {
					args[0].Key = "output"
					args = append(args, bson.E{Key: "sortBy", Value: bson.M{"v": 1}})
				}
				if first {
					args[0], args[1] = args[1], args[0]
				}
				for _, stage := range []string{"$bucket", "$bucketAuto"} {
					spec := bson.M{"groupBy": "$v", "output": bson.M{"selected": bson.M{op: args}}}
					code := tc.fixed
					if stage == "$bucket" {
						spec["boundaries"] = bson.A{1, 3}
					} else {
						spec["buckets"] = 1
						code = tc.auto
					}
					cur, err := c.Aggregate(ctx, mongo.Pipeline{{{stage, spec}}})
					var rows []bson.M
					if err == nil {
						err = cur.All(ctx, &rows)
					}
					if code == 0 {
						require.NoError(t, err)
						require.Len(t, rows, 1)
						require.Len(t, rows[0]["selected"], 1)
						continue
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce, "%s %s %v", stage, op, args)
					require.Equal(t, code, ce.Code, "%s %s %v", stage, op, args)
				}
			}
		}
	}
}
