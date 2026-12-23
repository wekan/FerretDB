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

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprStdDev(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "values": bson.A{1, 3, "ignored", bson.A{100}}})
	require.NoError(t, err)

	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	for _, tc := range []struct {
		name       string
		input      any
		population any
		sample     any
	}{
		{"SingleArray", "$values", float64(1), math.Sqrt(2)},
		{"MultipleOperands", bson.A{"$values", 4, 8}, float64(2), math.Sqrt(8)},
		{"SingleOperandList", bson.A{"$values"}, float64(1), math.Sqrt(2)},
		{"ConstantList", bson.A{4, 8}, float64(2), math.Sqrt(8)},
		{"DecimalOperands", bson.A{decimal("4.00"), 8}, float64(2), math.Sqrt(8)},
		{"DecimalSingleton", bson.A{decimal("4.00")}, float64(0), nil},
		{"DecimalNaN", bson.A{decimal("NaN"), 1}, math.NaN(), math.NaN()},
		{"DecimalInfinity", bson.A{decimal("Infinity"), 1}, math.NaN(), math.NaN()},
		{"Empty", bson.A{}, nil, nil},
		{"Missing", "$missing", nil, nil},
		{"Singleton", bson.A{4}, float64(0), nil},
		{"SingletonInfinity", bson.A{math.Inf(1)}, math.NaN(), nil},
		{"SingletonNaN", bson.A{math.NaN()}, math.NaN(), nil},
		{"MixedInfinity", bson.A{math.Inf(1), 1}, math.NaN(), math.NaN()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{
				"population": bson.M{"$stdDevPop": tc.input}, "sample": bson.M{"$stdDevSamp": tc.input},
			}}})
			require.NoError(t, err)
			var docs []bson.M
			require.NoError(t, cursor.All(ctx, &docs))
			require.Len(t, docs, 1)
			for field, want := range map[string]any{"population": tc.population, "sample": tc.sample} {
				got, exists := docs[0][field]
				require.True(t, exists, "missing %s", field)
				if value, ok := want.(float64); ok && math.IsNaN(value) {
					require.IsType(t, float64(0), got)
					require.True(t, math.IsNaN(got.(float64)))
				} else {
					require.Equal(t, want, got, field)
				}
			}
		})
	}
	t.Run("GroupAccumulatorIgnoresArray", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$group": bson.M{
			"_id":        nil,
			"population": bson.M{"$stdDevPop": "$values"},
			"sample":     bson.M{"$stdDevSamp": "$values"},
		}}})
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		require.Equal(t, []bson.M{{"_id": nil, "population": nil, "sample": nil}}, docs)
	})
}

func TestWindowStdDevNonFinite(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "n": 2},
		bson.M{"_id": 2, "n": 4},
		bson.M{"_id": 3, "n": math.Inf(1)},
		bson.M{"_id": 4, "n": 8},
		bson.M{"_id": 5, "n": 10},
		bson.M{"_id": 6, "n": math.NaN()},
		bson.M{"_id": 7, "n": 14},
		bson.M{"_id": 8, "n": 16},
	})
	require.NoError(t, err)
	frame := bson.M{"documents": bson.A{-1, "current"}}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{
			"sortBy": bson.M{"_id": 1},
			"output": bson.M{
				"population": bson.M{"$stdDevPop": "$n", "window": frame},
				"sample":     bson.M{"$stdDevSamp": "$n", "window": frame},
			},
		}},
		bson.M{"$sort": bson.M{"_id": 1}},
		bson.M{"$project": bson.M{"_id": 0, "population": 1, "sample": 1}},
	})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cursor.All(ctx, &docs))
	require.Len(t, docs, 8)
	require.InDelta(t, 0, docs[0]["population"], 0)
	require.Contains(t, docs[0], "sample")
	require.Nil(t, docs[0]["sample"])

	nonfinite := bson.M{"population": nil, "sample": nil}
	for _, i := range []int{2, 3, 5, 6} {
		require.Equal(t, nonfinite, docs[i], "row %d", i+1)
	}

	finiteRows := []int{1, 4, 7}
	if setup.IsMongoDB(t) {
		var build struct{ Version string }
		require.NoError(t, collection.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		if strings.HasPrefix(build.Version, "8.0.") {
			// MongoDB 8.0 can retain incorrect moments after non-finite rows leave the frame.
			finiteRows = finiteRows[:1]
		}
	}
	for _, i := range finiteRows {
		require.InDelta(t, 1, docs[i]["population"], 1e-14, "row %d", i+1)
		require.InDelta(t, math.Sqrt2, docs[i]["sample"], 1e-14, "row %d", i+1)
	}
}

func TestAggregateDecimalStdDev(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "n": decimal("2.00")},
		bson.M{"_id": 2, "n": 4},
		bson.M{"_id": 3, "n": decimal("NaN")},
		bson.M{"_id": 4, "n": decimal("Infinity")},
		bson.M{"_id": 5, "n": decimal("1E+400")},
		bson.M{"_id": 6, "n": 8},
	})
	require.NoError(t, err)

	t.Run("Group", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$match": bson.M{"_id": bson.M{"$lte": 2}}},
			bson.M{"$group": bson.M{
				"_id":        nil,
				"population": bson.M{"$stdDevPop": "$n"},
				"sample":     bson.M{"$stdDevSamp": "$n"},
				"constant":   bson.M{"$stdDevPop": decimal("2.50")},
			}},
		})
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		require.Equal(t, []bson.M{{"_id": nil, "population": float64(1), "sample": math.Sqrt2, "constant": float64(0)}}, docs)
	})
	t.Run("Window", func(t *testing.T) {
		frame := bson.M{"documents": bson.A{-1, "current"}}
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$setWindowFields": bson.M{
				"sortBy": bson.M{"_id": 1},
				"output": bson.M{
					"population": bson.M{"$stdDevPop": "$n", "window": frame},
					"sample":     bson.M{"$stdDevSamp": "$n", "window": frame},
				},
			}},
			bson.M{"$sort": bson.M{"_id": 1}},
			bson.M{"$project": bson.M{"_id": 0, "population": 1, "sample": 1}},
		})
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		require.Len(t, docs, 6)
		require.InDelta(t, 0, docs[0]["population"], 0)
		require.Contains(t, docs[0], "sample")
		require.Nil(t, docs[0]["sample"])
		require.Equal(t, bson.M{"population": float64(1), "sample": math.Sqrt2}, docs[1])
		for _, row := range docs[2:5] {
			require.Equal(t, bson.M{"population": nil, "sample": nil}, row)
		}
		require.Equal(t, bson.M{"population": math.Inf(1), "sample": math.Inf(1)}, docs[5])
	})
}

// TestWindowStdDevSingletonType distinguishes removable and unbounded frames.
func TestWindowStdDevSingletonType(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("2.50")
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "n": decimal},
		bson.M{"_id": 2, "n": "ignored"},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		frame bson.D
		want  any
	}{
		{name: "Default", want: float64(0)},
		{name: "LeftUnbounded", frame: bson.D{{"documents", bson.A{"unbounded", "current"}}}, want: float64(0)},
		{name: "RightUnbounded", frame: bson.D{{"documents", bson.A{0, "unbounded"}}}, want: int32(0)},
		{name: "Sliding", frame: bson.D{{"documents", bson.A{-1, "current"}}}, want: int32(0)},
		{name: "DefaultRange", frame: bson.D{{"range", bson.A{"unbounded", "unbounded"}}}, want: float64(0)},
		{name: "SlidingRange", frame: bson.D{{"range", bson.A{-1, "current"}}}, want: int32(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pop := bson.D{{"$stdDevPop", "$n"}}
			samp := bson.D{{"$stdDevSamp", "$n"}}
			if tc.frame != nil {
				pop = append(pop, bson.E{Key: "window", Value: tc.frame})
				samp = append(samp, bson.E{Key: "window", Value: tc.frame})
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"_id", 1}}},
					{"output", bson.D{{"population", pop}, {"sample", samp}}},
				}}},
				bson.D{{"$match", bson.D{{"_id", 1}}}},
				bson.D{{"$project", bson.D{{"_id", 0}, {"n", 0}}}},
			})
			require.NoError(t, err)
			var docs []bson.M
			require.NoError(t, cursor.All(ctx, &docs))
			require.Equal(t, []bson.M{{"population": tc.want, "sample": nil}}, docs)
		})
	}
}

func TestWindowStdDevUnboundedNonFinite(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	infinite, err := primitive.ParseDecimal128("Infinity")
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", 1}, {"n", infinite}})
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.D{{"$setWindowFields", bson.D{
			{"sortBy", bson.D{{"_id", 1}}},
			{"output", bson.D{
				{"population", bson.D{{"$stdDevPop", "$n"}}},
				{"sample", bson.D{{"$stdDevSamp", "$n"}}},
				{"bounded", bson.D{{"$stdDevPop", "$n"}, {"window", bson.D{{"documents", bson.A{0, 0}}}}}},
			}},
		}}},
	})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cursor.All(ctx, &docs))
	require.Len(t, docs, 1)
	require.IsType(t, float64(0), docs[0]["population"])
	require.True(t, math.IsNaN(docs[0]["population"].(float64)))
	require.Contains(t, docs[0], "sample")
	require.Nil(t, docs[0]["sample"])
	require.Contains(t, docs[0], "bounded")
	require.Nil(t, docs[0]["bounded"])
}

// TestWindowStdDevRolling checks the second moment after each removal,
// including a negative rounding residue followed by an exact zero.
func TestWindowStdDevRolling(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for i, n := range []int{1, 2, 3, 3, 3, 3} {
		_, err := c.InsertOne(ctx, bson.M{"_id": i, "n": n})
		require.NoError(t, err)
	}
	for _, kind := range []string{"documents", "range"} {
		t.Run(kind, func(t *testing.T) {
			frame := bson.M{kind: bson.A{-2, 0}}
			cursor, err := c.Aggregate(ctx, bson.A{
				bson.M{"$setWindowFields": bson.M{
					"sortBy": bson.M{"_id": 1},
					"output": bson.M{
						"population": bson.M{"$stdDevPop": "$n", "window": frame},
						"sample":     bson.M{"$stdDevSamp": "$n", "window": frame},
					},
				}},
				bson.M{"$sort": bson.M{"_id": 1}},
				bson.M{"$project": bson.M{"_id": 0, "population": 1, "sample": 1}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{
				{"population": int32(0), "sample": nil},
				{"population": 0.5, "sample": 0.7071067811865476},
				{"population": 0.816496580927726, "sample": 1.0},
				{"population": 0.4714045207910316, "sample": 0.5773502691896257},
				{"population": int32(0), "sample": int32(0)},
				{"population": 0.0, "sample": 0.0},
			}, rows)
		})
	}
}
