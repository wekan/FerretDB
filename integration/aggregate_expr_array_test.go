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
	"fmt"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprArray covers the array aggregation expression operators
// added on top of FerretDB v1.24.2: $size, $arrayElemAt, $concatArrays,
// $isArray, $in, $reverseArray, $slice, $range, $indexOfArray, $arrayToObject,
// $filter, $reduce, $sortArray, $setUnion, $setIntersection, $setDifference,
// $setEquals, $setIsSubset and $zip.
func TestAggregateExprArray(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	doc := bson.D{
		{"_id", "doc1"},
		{"arr", bson.A{int32(1), int32(2), int32(3)}},
		{"setA", bson.A{int32(1), int32(2), int32(3)}},
		{"setB", bson.A{int32(2), int32(3), int32(4)}},
		{"pairs", bson.A{
			bson.D{{"k", "x"}, {"v", int32(1)}},
			bson.D{{"k", "y"}, {"v", int32(2)}},
		}},
		{"nested", bson.A{
			bson.D{{"n", "b"}, {"q", int32(2)}},
			bson.D{{"n", "a"}, {"q", int32(1)}},
		}},
		{"obj", bson.D{{"a", int32(1)}, {"b", int32(2)}}},
		{"str", "hello"},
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
			"Size": {
				expr: bson.D{{"$size", "$arr"}},
				res:  bson.D{{"r", int32(3)}},
			},
			"ArrayElemAt": {
				expr: bson.D{{"$arrayElemAt", bson.A{"$arr", int32(1)}}},
				res:  bson.D{{"r", int32(2)}},
			},
			"ArrayElemAtNegative": {
				expr: bson.D{{"$arrayElemAt", bson.A{"$arr", int32(-1)}}},
				res:  bson.D{{"r", int32(3)}},
			},
			"ConcatArrays": {
				expr: bson.D{{"$concatArrays", bson.A{"$arr", bson.A{int32(4), int32(5)}}}},
				res:  bson.D{{"r", bson.A{int32(1), int32(2), int32(3), int32(4), int32(5)}}},
			},
			"ConcatArraysNull": {
				expr: bson.D{{"$concatArrays", bson.A{"$arr", "$nullField"}}},
				res:  bson.D{{"r", nil}},
			},
			"IsArrayTrue": {
				expr: bson.D{{"$isArray", "$arr"}},
				res:  bson.D{{"r", true}},
			},
			"IsArrayFalse": {
				expr: bson.D{{"$isArray", "$str"}},
				res:  bson.D{{"r", false}},
			},
			"InTrue": {
				expr: bson.D{{"$in", bson.A{int32(2), "$arr"}}},
				res:  bson.D{{"r", true}},
			},
			"InFalse": {
				expr: bson.D{{"$in", bson.A{int32(9), "$arr"}}},
				res:  bson.D{{"r", false}},
			},
			"ReverseArray": {
				expr: bson.D{{"$reverseArray", "$arr"}},
				res:  bson.D{{"r", bson.A{int32(3), int32(2), int32(1)}}},
			},
			"Slice2": {
				expr: bson.D{{"$slice", bson.A{"$arr", int32(2)}}},
				res:  bson.D{{"r", bson.A{int32(1), int32(2)}}},
			},
			"Slice2Negative": {
				expr: bson.D{{"$slice", bson.A{"$arr", int32(-2)}}},
				res:  bson.D{{"r", bson.A{int32(2), int32(3)}}},
			},
			"Slice3": {
				expr: bson.D{{"$slice", bson.A{"$arr", int32(1), int32(2)}}},
				res:  bson.D{{"r", bson.A{int32(2), int32(3)}}},
			},
			"Range": {
				expr: bson.D{{"$range", bson.A{int32(0), int32(4)}}},
				res:  bson.D{{"r", bson.A{int32(0), int32(1), int32(2), int32(3)}}},
			},
			"RangeStep": {
				expr: bson.D{{"$range", bson.A{int32(0), int32(10), int32(2)}}},
				res:  bson.D{{"r", bson.A{int32(0), int32(2), int32(4), int32(6), int32(8)}}},
			},
			"RangeNegativeStep": {
				expr: bson.D{{"$range", bson.A{int32(5), int32(0), int32(-2)}}},
				res:  bson.D{{"r", bson.A{int32(5), int32(3), int32(1)}}},
			},
			"IndexOfArray": {
				expr: bson.D{{"$indexOfArray", bson.A{"$arr", int32(2)}}},
				res:  bson.D{{"r", int32(1)}},
			},
			"IndexOfArrayMiss": {
				expr: bson.D{{"$indexOfArray", bson.A{"$arr", int32(9)}}},
				res:  bson.D{{"r", int32(-1)}},
			},
			"ArrayToObject": {
				expr: bson.D{{"$arrayToObject", "$pairs"}},
				res:  bson.D{{"r", bson.D{{"x", int32(1)}, {"y", int32(2)}}}},
			},
			// $map builds an array of two-element [k, v] arrays at runtime, which
			// $arrayToObject then converts back to a document.
			"ArrayToObjectPairs": {
				expr: bson.D{{"$arrayToObject", bson.D{{"$map", bson.D{
					{"input", "$pairs"},
					{"in", bson.A{"$$this.k", "$$this.v"}},
				}}}}},
				res: bson.D{{"r", bson.D{{"x", int32(1)}, {"y", int32(2)}}}},
			},
			"ArrayToObjectRoundTrip": {
				expr: bson.D{{"$arrayToObject", bson.D{{"$objectToArray", "$obj"}}}},
				res:  bson.D{{"r", bson.D{{"a", int32(1)}, {"b", int32(2)}}}},
			},
			"Filter": {
				expr: bson.D{{"$filter", bson.D{
					{"input", "$arr"},
					{"cond", bson.D{{"$gt", bson.A{"$$this", int32(1)}}}},
				}}},
				res: bson.D{{"r", bson.A{int32(2), int32(3)}}},
			},
			"FilterAs": {
				expr: bson.D{{"$filter", bson.D{
					{"input", "$arr"},
					{"as", "num"},
					{"cond", bson.D{{"$gte", bson.A{"$$num", int32(2)}}}},
				}}},
				res: bson.D{{"r", bson.A{int32(2), int32(3)}}},
			},
			"FilterLimit": {
				expr: bson.D{{"$filter", bson.D{
					{"input", "$arr"},
					{"cond", bson.D{{"$gt", bson.A{"$$this", int32(0)}}}},
					{"limit", int32(2)},
				}}},
				res: bson.D{{"r", bson.A{int32(1), int32(2)}}},
			},
			"Reduce": {
				expr: bson.D{{"$reduce", bson.D{
					{"input", "$arr"},
					{"initialValue", int32(0)},
					{"in", bson.D{{"$add", bson.A{"$$value", "$$this"}}}},
				}}},
				res: bson.D{{"r", int32(6)}},
			},
			"ReduceConcat": {
				expr: bson.D{{"$reduce", bson.D{
					{"input", bson.A{"a", "b", "c"}},
					{"initialValue", ""},
					{"in", bson.D{{"$concat", bson.A{"$$value", "$$this"}}}},
				}}},
				res: bson.D{{"r", "abc"}},
			},
			"SortArrayWhole": {
				expr: bson.D{{"$sortArray", bson.D{{"input", "$setB"}, {"sortBy", int32(-1)}}}},
				res:  bson.D{{"r", bson.A{int32(4), int32(3), int32(2)}}},
			},
			"SortArrayField": {
				expr: bson.D{{"$sortArray", bson.D{{"input", "$nested"}, {"sortBy", bson.D{{"n", int32(1)}}}}}},
				res: bson.D{{"r", bson.A{
					bson.D{{"n", "a"}, {"q", int32(1)}},
					bson.D{{"n", "b"}, {"q", int32(2)}},
				}}},
			},
			"SetUnion": {
				expr: bson.D{{"$setUnion", bson.A{"$setA", "$setB"}}},
				res:  bson.D{{"r", bson.A{int32(1), int32(2), int32(3), int32(4)}}},
			},
			"SetIntersection": {
				expr: bson.D{{"$setIntersection", bson.A{"$setA", "$setB"}}},
				res:  bson.D{{"r", bson.A{int32(2), int32(3)}}},
			},
			"SetDifference": {
				expr: bson.D{{"$setDifference", bson.A{"$setA", "$setB"}}},
				res:  bson.D{{"r", bson.A{int32(1)}}},
			},
			"SetEqualsTrue": {
				expr: bson.D{{"$setEquals", bson.A{"$setA", bson.A{int32(3), int32(2), int32(1), int32(1)}}}},
				res:  bson.D{{"r", true}},
			},
			"SetEqualsFalse": {
				expr: bson.D{{"$setEquals", bson.A{"$setA", "$setB"}}},
				res:  bson.D{{"r", false}},
			},
			"SetIsSubsetTrue": {
				expr: bson.D{{"$setIsSubset", bson.A{bson.A{int32(1), int32(2)}, "$setA"}}},
				res:  bson.D{{"r", true}},
			},
			"SetIsSubsetFalse": {
				expr: bson.D{{"$setIsSubset", bson.A{"$setB", "$setA"}}},
				res:  bson.D{{"r", false}},
			},
			"Zip": {
				expr: bson.D{{"$zip", bson.D{{"inputs", bson.A{"$arr", bson.A{"a", "b", "c"}}}}}},
				res: bson.D{{"r", bson.A{
					bson.A{int32(1), "a"},
					bson.A{int32(2), "b"},
					bson.A{int32(3), "c"},
				}}},
			},
			"ZipLongest": {
				expr: bson.D{{"$zip", bson.D{
					{"inputs", bson.A{"$arr", bson.A{"a"}}},
					{"useLongestLength", true},
					{"defaults", bson.A{int32(0), "z"}},
				}}},
				res: bson.D{{"r", bson.A{
					bson.A{int32(1), "a"},
					bson.A{int32(2), "z"},
					bson.A{int32(3), "z"},
				}}},
			},
			"ZipDefaultExpressions": {
				expr: bson.D{{"$zip", bson.D{
					{"inputs", bson.A{bson.A{"first", "second"}, bson.A{"$str"}}},
					{"useLongestLength", true},
					{"defaults", bson.A{nil, bson.D{{"$concat", bson.A{"$str", "!"}}}}},
				}}},
				res: bson.D{{"r", bson.A{bson.A{"first", "hello"}, bson.A{"second", "hello!"}}}},
			},
			"ZipUnusedDefaults": {
				expr: bson.D{{"$zip", bson.D{
					{"inputs", bson.A{bson.A{"first"}, bson.A{"second"}}},
					{"useLongestLength", true},
					{"defaults", bson.A{bson.D{{"$size", "$str"}}, nil}},
				}}},
				res: bson.D{{"r", bson.A{bson.A{"first", "second"}}}},
			},
			"ZipNullFirst": {
				expr: bson.D{{"$zip", bson.D{{"inputs", bson.A{"$missing", bson.D{{"$size", "$str"}}}}}}},
				res:  bson.D{{"r", nil}},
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
			"SizeNonArray": {
				expr: bson.D{{"$size", "$str"}},
			},
			"RangeStepZero": {
				expr: bson.D{{"$range", bson.A{int32(0), int32(5), int32(0)}}},
			},
			"ReduceMissingIn": {
				expr: bson.D{{"$reduce", bson.D{{"input", "$arr"}, {"initialValue", int32(0)}}}},
			},
			"FilterMissingCond": {
				expr: bson.D{{"$filter", bson.D{{"input", "$arr"}}}},
			},
			"SetUnionNonArray": {
				expr: bson.D{{"$setUnion", bson.A{"$str"}}},
			},
			"ArrayElemAtWrongArgsLen": {
				expr: bson.D{{"$arrayElemAt", bson.A{"$arr"}}},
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

// TestAggregateSetWholeArrayEquality checks runtime and folded set expressions.
func TestAggregateSetWholeArrayEquality(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	one, two := int32(1), int32(2)
	nested := bson.A{bson.A{two}}
	left := bson.A{bson.A{one}, one, bson.A{one}, nested}
	right := bson.A{one, bson.A{two}}

	for _, tc := range []struct {
		name  string
		left  any
		right any
	}{
		{name: "Runtime", left: "$left", right: "$right"},
		{name: "Constant", left: left, right: right},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var project bson.D
			for _, name := range []string{"setUnion", "setIntersection", "setDifference", "setEquals", "setIsSubset"} {
				project = append(project, bson.E{Key: name, Value: bson.D{{"$" + name, bson.A{tc.left, tc.right}}}})
			}
			project = append(project,
				bson.E{Key: "numericEquality", Value: bson.D{{"$setEquals", bson.A{
					bson.A{bson.A{int32(7)}}, bson.A{bson.A{int64(7)}},
				}}}},
				bson.E{Key: "arraySubset", Value: bson.D{{"$setIsSubset", bson.A{
					bson.A{bson.A{one}}, bson.A{one},
				}}}},
				bson.E{Key: "arrayEquals", Value: bson.D{{"$setEquals", bson.A{
					bson.A{bson.A{one}}, bson.A{one},
				}}}},
			)
			cursor, err := collection.Database().Aggregate(ctx, bson.A{
				bson.D{{"$documents", bson.A{bson.D{{"left", left}, {"right", right}}}}},
				bson.D{{"$project", project}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			row := rows[0]
			require.ElementsMatch(t, bson.A{one, bson.A{one}, bson.A{two}, nested}, row["setUnion"])
			require.ElementsMatch(t, bson.A{one}, row["setIntersection"])
			require.ElementsMatch(t, bson.A{bson.A{one}, nested}, row["setDifference"])
			require.Equal(t, false, row["setEquals"])
			require.Equal(t, false, row["setIsSubset"])
			require.Equal(t, true, row["numericEquality"])
			require.Equal(t, false, row["arraySubset"])
			require.Equal(t, false, row["arrayEquals"])
		})
	}
}

func TestAggregateIndexOfConstantArray(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	values := bson.A{
		"first", int32(7), bson.A{1}, int64(7), math.NaN(),
		bson.D{{"key", 8}}, int64(9007199254740993), float64(9007199254740992), nil,
	}
	for i, tc := range []struct {
		needle           any
		start, end, want int32
	}{
		{float64(7), 0, 9, 1},
		{float64(7), 2, 9, 3},
		{float64(7), 2, 3, -1},
		{bson.A{float64(1)}, 0, 9, 2},
		{math.NaN(), 0, 9, 4},
		{bson.D{{"key", int64(8)}}, 0, 9, 5},
		{int64(9007199254740993), 0, 9, 6},
		{float64(9007199254740992), 0, 9, 7},
		{nil, 0, 9, 8},
		{"absent", 0, 9, -1},
		{float64(7), 5, 2, -1},
	} {
		_, err := collection.InsertOne(ctx, bson.D{
			{"_id", i}, {"values", values}, {"needle", tc.needle}, {"start", tc.start}, {"end", tc.end}, {"expected", tc.want},
		})
		require.NoError(t, err)
	}

	projection := bson.D{
		{"_id", false}, {"expected", true},
		{"indexed", bson.D{{"$indexOfArray", bson.A{values, "$needle", "$start", "$end"}}}},
		{"dynamic", bson.D{{"$indexOfArray", bson.A{"$values", "$needle", "$start", "$end"}}}},
	}
	assertResults := func(cursor *mongo.Cursor, err error) {
		t.Helper()
		require.NoError(t, err)
		var rows []struct {
			Expected int32
			Indexed  int32
			Dynamic  int32
		}
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 11)
		for _, row := range rows {
			require.Equal(t, row.Expected, row.Indexed)
			require.Equal(t, row.Expected, row.Dynamic)
		}
	}
	assertResults(collection.Aggregate(ctx, bson.A{bson.D{{"$project", projection}}}))
	assertResults(collection.Find(ctx, bson.D{}, options.Find().SetProjection(projection)))
}

// TestAggregateExprZipErrors checks option validation even when no documents reach the stage.
func TestAggregateExprZipErrors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		spec any
		code int32
	}{
		{"NonObject", bson.A{bson.D{{"inputs", bson.A{bson.A{}}}}}, 34460},
		{"DynamicInputs", bson.D{{"inputs", "$arrays"}}, 34461},
		{"NullDefaults", bson.D{{"inputs", bson.A{bson.A{}}}, {"defaults", nil}}, 34462},
		{"NonBool", bson.D{{"inputs", bson.A{bson.A{}}}, {"useLongestLength", 1}}, 34463},
		{"Unknown", bson.D{{"inputs", bson.A{bson.A{}}}, {"other", true}}, 34464},
		{"InputSyntaxFirst", bson.D{{"inputs", bson.A{bson.D{{"$size", bson.A{1, 2}}}}}, {"other", true}}, 16020},
		{"UnknownBeforeInputSyntax", bson.D{{"other", true}, {"inputs", bson.A{bson.D{{"$size", bson.A{1, 2}}}}}}, 34464},
		{"DefaultSyntaxBeforeMissingInputs", bson.D{{"defaults", bson.A{bson.D{{"$size", bson.A{1, 2}}}}}}, 16020},
		{"UnknownBeforeOperandError", bson.D{{"inputs", bson.A{bson.D{{"$divide", bson.A{1, 0}}}}}, {"other", true}}, 34464},
		{"InvalidInputsBeforeOperandError", bson.D{{"inputs", bson.D{{"$divide", bson.A{1, 0}}}}}, 34461},
		{"InvalidSpecBeforeOperandError", bson.D{{"$divide", bson.A{1, 0}}}, 34464},
		{"NoInputs", bson.D{{"inputs", bson.A{}}}, 34465},
		{"DefaultsWithoutPadding", bson.D{{"inputs", bson.A{bson.A{}}}, {"defaults", bson.A{nil}}}, 34466},
		{"WrongDefaultCount", bson.D{{"inputs", bson.A{bson.A{}}}, {"useLongestLength", true}, {"defaults", bson.A{nil, nil}}}, 34467},
		{"NonArrayInput", bson.D{{"inputs", bson.A{"$_id", "$missing"}}}, 34468},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var pipeline bson.A
			if tc.code != 34468 {
				pipeline = append(pipeline, bson.D{{"$match", bson.D{{"_id", "absent"}}}})
			}
			pipeline = append(pipeline, bson.D{{"$project", bson.D{{"result", bson.D{{"$zip", tc.spec}}}}}})
			cursor, err := collection.Aggregate(ctx, pipeline)
			if err == nil {
				defer cursor.Close(ctx)
				var result []bson.D
				err = cursor.All(ctx, &result)
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
			require.Equal(t, fmt.Sprintf("Location%d", tc.code), cmdErr.Name)
		})
	}
}

// TestAggregateExprZipConstantTiming checks constant ZIP expressions with no rows.
func TestAggregateExprZipConstantTiming(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}})
	require.NoError(t, err)

	for _, stage := range []string{"$project", "$set"} {
		for _, tc := range []struct {
			name string
			spec bson.D
			code int32
		}{
			{name: "InvalidInput", spec: bson.D{{"inputs", bson.A{bson.A{1}, 7}}}},
			{name: "NullFirst", spec: bson.D{{"inputs", bson.A{nil, 7}}}},
			{name: "Valid", spec: bson.D{{"inputs", bson.A{bson.A{1}, bson.A{2}}}}},
			{
				name: "OperandError",
				spec: bson.D{{"inputs", bson.A{bson.D{{"$divide", bson.A{1, 0}}}}}},
				code: 2,
			},
			{
				name: "InputsOptimizedBeforeDefaults",
				spec: bson.D{
					{"defaults", bson.A{bson.D{{"$pow", bson.A{0, -1}}}}},
					{"useLongestLength", true},
					{"inputs", bson.A{bson.D{{"$divide", bson.A{1, 0}}}}},
				},
				code: 2,
			},
		} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				pipeline := bson.A{
					bson.D{{"$match", bson.D{{"_id", "absent"}}}},
					bson.D{{stage, bson.D{{"result", bson.D{{"$zip", tc.spec}}}}}},
				}
				cursor, err := collection.Aggregate(ctx, pipeline)
				var rows []bson.D
				if err == nil {
					err = cursor.All(ctx, &rows)
				}
				if tc.code != 0 {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
					return
				}
				require.NoError(t, err)
				require.Empty(t, rows)
			})
		}
	}
}

func TestAggregateArrayIterationIndexes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("Array index variables require MongoDB 8.3 or later")
	}
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "values": bson.A{10, 20, 30}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		expression bson.M
		want       any
		code       int32
	}{
		{name: "MapDefaultIndex", expression: bson.M{"$map": bson.M{"input": "$values", "in": "$$IDX"}}, want: bson.A{int32(0), int32(1), int32(2)}},
		{name: "MapNamedIndex", expression: bson.M{"$map": bson.M{"input": "$values", "as": "n", "arrayIndexAs": "i", "in": bson.M{"$add": bson.A{"$$n", "$$i"}}}}, want: bson.A{int32(10), int32(21), int32(32)}},
		{name: "FilterOriginalIndex", expression: bson.M{"$filter": bson.M{"input": "$values", "arrayIndexAs": "i", "cond": bson.M{"$gte": bson.A{"$$i", 1}}, "limit": 1}}, want: bson.A{int32(20)}},
		{name: "FilterDefaultIndex", expression: bson.M{"$filter": bson.M{"input": "$values", "cond": bson.M{"$eq": bson.A{"$$IDX", 2}}}}, want: bson.A{int32(30)}},
		{name: "ReduceAliases", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 0, "as": "n", "valueAs": "sum", "arrayIndexAs": "i", "in": bson.M{"$add": bson.A{"$$sum", "$$n", "$$i"}}}}, want: int32(63)},
		{name: "ReduceDefaultIndex", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 0, "in": bson.M{"$add": bson.A{"$$value", "$$this", "$$IDX"}}}}, want: int32(63)},
		{name: "InnerDefaultIndexShadowsOuterInBody", expression: bson.M{"$map": bson.M{"input": "$values", "in": bson.M{"$map": bson.M{"input": bson.A{"$$IDX", 9}, "in": bson.A{"$$this", "$$IDX"}}}}}, want: bson.A{
			bson.A{bson.A{int32(0), int32(0)}, bson.A{int32(9), int32(1)}},
			bson.A{bson.A{int32(1), int32(0)}, bson.A{int32(9), int32(1)}},
			bson.A{bson.A{int32(2), int32(0)}, bson.A{int32(9), int32(1)}},
		}},
		{name: "InnerNamedIndexKeepsOuterDefault", expression: bson.M{"$map": bson.M{"input": "$values", "in": bson.M{"$map": bson.M{"input": bson.A{0, 0}, "arrayIndexAs": "j", "in": bson.A{"$$IDX", "$$j"}}}}}, want: bson.A{
			bson.A{bson.A{int32(0), int32(0)}, bson.A{int32(0), int32(1)}},
			bson.A{bson.A{int32(1), int32(0)}, bson.A{int32(1), int32(1)}},
			bson.A{bson.A{int32(2), int32(0)}, bson.A{int32(2), int32(1)}},
		}},
		{name: "IndexUnavailableInOwnInput", expression: bson.M{"$map": bson.M{"input": "$$IDX", "in": "$$this"}}, code: 17276},
		{name: "NamedIndexDoesNotDefineDefault", expression: bson.M{"$map": bson.M{"input": "$values", "arrayIndexAs": "i", "in": "$$IDX"}}, code: 17276},
		{name: "MapIndexConflictsWithThis", expression: bson.M{"$map": bson.M{"input": "$values", "arrayIndexAs": "this", "in": "$$this"}}, code: 9375801},
		{name: "FilterIndexConflictsWithThis", expression: bson.M{"$filter": bson.M{"input": "$values", "arrayIndexAs": "this", "cond": "$$this"}}, code: 9375802},
		{name: "ReduceIndexShadowsThis", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 0, "arrayIndexAs": "this", "in": "$$this"}}, want: int32(2)},
		{name: "ReduceIndexShadowsValue", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 5, "arrayIndexAs": "value", "in": "$$value"}}, want: int32(2)},
		{name: "ReduceValueShadowsThis", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 5, "valueAs": "this", "in": "$$this"}}, want: int32(5)},
		{name: "ReduceDefaultValueShadowsElement", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 5, "as": "value", "in": "$$value"}}, want: int32(5)},
		{name: "MapNumericAlias", expression: bson.M{"$map": bson.M{"input": "$values", "as": 1, "in": 1}}, code: 9},
		{name: "FilterNumericAlias", expression: bson.M{"$filter": bson.M{"input": "$values", "as": 1, "cond": true}}, code: 9},
		{name: "ReduceNumericAlias", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 5, "valueAs": 1, "in": 0}}, code: 9},
		{name: "MapNumericIndex", expression: bson.M{"$map": bson.M{"input": "$values", "arrayIndexAs": 1, "in": 1}}, code: 9},
		{name: "MapBooleanAlias", expression: bson.M{"$map": bson.M{"input": "$values", "as": true, "in": "$$true"}}, code: 9},
		{name: "FilterBooleanIndex", expression: bson.M{"$filter": bson.M{"input": "$values", "arrayIndexAs": false, "cond": "$$false"}}, code: 9},
		{name: "ReduceBooleanValue", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 5, "valueAs": true, "in": "$$true"}}, code: 9},
		{name: "MapNullAlias", expression: bson.M{"$map": bson.M{"input": "$values", "as": nil, "in": "$$null"}}, code: 9},
		{name: "MapArrayAlias", expression: bson.M{"$map": bson.M{"input": "$values", "as": bson.A{}, "in": 1}}, code: 9},
		{name: "MapObjectAlias", expression: bson.M{"$map": bson.M{"input": "$values", "as": bson.M{}, "in": 1}}, code: 9},
		{name: "ReduceNonStringDuplicate", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 5, "as": true, "valueAs": "true", "in": 1}}, code: 9},
		{name: "MapMissingInputBeforeAlias", expression: bson.M{"$map": bson.M{"as": 1, "in": 1}}, code: 16880},
		{name: "FilterMissingInputBeforeAlias", expression: bson.M{"$filter": bson.M{"as": 1, "cond": true}}, code: 28648},
		{name: "ReduceMissingInputBeforeAlias", expression: bson.M{"$reduce": bson.M{"initialValue": 0, "as": 1, "in": 1}}, code: 40077},
		{name: "MapInvalidInputBeforeAlias", expression: bson.M{"$map": bson.M{"input": bson.M{"$bad": 1}, "as": "Bad", "in": 1}}, code: 168},
		{name: "FilterInvalidInputBeforeAlias", expression: bson.M{"$filter": bson.M{"input": bson.M{"$bad": 1}, "as": "Bad", "cond": true}}, code: 168},
		{name: "ReduceInvalidAliasBeforeInput", expression: bson.M{"$reduce": bson.M{"input": bson.M{"$bad": 1}, "as": "Bad", "initialValue": 0, "in": 1}}, code: 9},
		{name: "NestedInvalidAlias", expression: bson.M{"$map": bson.M{"input": bson.A{}, "in": bson.M{"$filter": bson.M{"input": "$$this", "as": false, "cond": true}}}}, code: 9},
		{name: "MapMissingBodyBeforeAlias", expression: bson.M{"$map": bson.M{"input": "$values", "as": 1}}, code: 16882},
		{name: "FilterMissingBodyBeforeAlias", expression: bson.M{"$filter": bson.M{"input": "$values", "as": 1}}, code: 28650},
		{name: "ReduceMissingBodyBeforeAlias", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 0, "as": 1}}, code: 40079},
		{name: "ReduceMissingInitialBeforeAlias", expression: bson.M{"$reduce": bson.M{"input": "$values", "in": 1, "as": 1}}, code: 40078},
		{name: "MapUnknownBeforeMissing", expression: bson.M{"$map": bson.M{"other": 1}}, code: 16879},
		{name: "FilterUnknownBeforeMissing", expression: bson.M{"$filter": bson.M{"other": 1}}, code: 28647},
		{name: "ReduceUnknownBeforeMissing", expression: bson.M{"$reduce": bson.M{"other": 1}}, code: 40076},
		{name: "MapRejectsDuplicateNames", expression: bson.M{"$map": bson.M{"input": "$values", "as": "i", "arrayIndexAs": "i", "in": "$$i"}}, code: 9375801},
		{name: "FilterRejectsDuplicateNames", expression: bson.M{"$filter": bson.M{"input": "$values", "as": "i", "arrayIndexAs": "i", "cond": true}}, code: 9375802},
		{name: "ReduceRejectsDuplicateAliases", expression: bson.M{"$reduce": bson.M{"input": "$values", "initialValue": 0, "valueAs": "i", "arrayIndexAs": "i", "in": "$$i"}}, code: 9298401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "result": tc.expression}},
			})
			var rows []bson.M
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"result": tc.want}}, rows)
		})
	}
}

func TestAggregateVariableScope(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	project := func(expr any) bson.M {
		return bson.M{"$project": bson.M{"result": expr}}
	}
	for name, stage := range map[string]bson.M{
		"AfterEmptyMatch":    project("$$outside"),
		"UnchosenBranch":     project(bson.M{"$cond": bson.A{true, 1, "$$outside"}}),
		"EmptyMap":           project(bson.M{"$map": bson.M{"input": bson.A{}, "in": "$$outside"}}),
		"MapIndexInOwnInput": project(bson.M{"$map": bson.M{"input": "$$IDX", "in": "$$this"}}),
		"FacetBranch":        {"$facet": bson.M{"branch": bson.A{project("$$outside")}}},
		"LookupBinding": {"$lookup": bson.M{
			"from": collection.Name(), "let": bson.M{"local": "$$outside"}, "as": "joined", "pipeline": bson.A{},
		}},
		"LookupPipeline": {"$lookup": bson.M{
			"from": collection.Name(), "let": bson.M{"local": "$_id"}, "as": "joined", "pipeline": bson.A{project("$$outside")},
		}},
		"UnionPipeline": {"$unionWith": bson.M{"coll": collection.Name(), "pipeline": bson.A{project("$$outside")}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": "missing"}},
				stage,
			})
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 17276, cmdErr.Code)
		})
	}

	t.Run("LiteralAndOuterScope", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$match": bson.M{"_id": "missing"}},
			bson.M{"$lookup": bson.M{
				"from": collection.Name(), "let": bson.M{"local": "$_id"}, "as": "joined",
				"pipeline": bson.A{project(bson.A{"$$local", bson.M{"$literal": "$$outside"}})},
			}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Empty(t, rows)
	})
}

func TestAggregateSetEqualsEvaluation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{
		"_id": 1, "values": bson.A{1, bson.A{2}}, "different": bson.A{3}, "null": nil,
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		id    int
		args  bson.A
		code  int32
		value bool
	}{
		{"InvalidConstantOnEmptyInput", 0, bson.A{"$values", nil}, 5887502, false},
		{"LaterInvalidConstant", 0, bson.A{bson.A{}, "$values", 1}, 5887502, false},
		{"MissingRuntimeOperand", 1, bson.A{"$missing", "$values"}, 17044, false},
		{"NullRuntimeOperand", 1, bson.A{"$null", "$values"}, 17044, false},
		{"StopsAfterUnequalOperand", 1, bson.A{"$values", "$different", "$missing"}, 0, false},
		{"ConstantBaselineStopsAfterUnequalOperand", 1, bson.A{"$different", "$missing", bson.A{1}}, 0, false},
		{"ConstantBaselineDeduplicates", 1, bson.A{"$values", bson.A{bson.A{int64(2)}, int64(1), 1}}, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": tc.id}},
				bson.M{"$project": bson.M{"equal": bson.M{"$setEquals": tc.args}}},
			})
			var rows []bson.M
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				switch tc.name {
				case "MissingRuntimeOperand":
					require.Contains(t, cmdErr.Message, "is of type: missing")
				case "NullRuntimeOperand":
					require.Contains(t, cmdErr.Message, "is of type: null")
				}
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, tc.value, rows[0]["equal"])
		})
	}
}

func TestAggregateSetIsSubsetEvaluation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{
		"_id": 1, "values": bson.A{1, bson.A{2}}, "null": nil, "zero": 0,
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		id    int
		args  bson.A
		code  int32
		value bool
	}{
		{"InvalidConstantRightOnEmptyInput", 0, bson.A{"$values", nil}, 17311, false},
		{"BothConstantsInvalidRight", 0, bson.A{bson.A{}, nil}, 17042, false},
		{"BothConstantsInvalidLeft", 0, bson.A{nil, bson.A{}}, 17046, false},
		{"MissingLeftWithConstantRight", 1, bson.A{"$missing", bson.A{}}, 17310, false},
		{"MissingLeftWithDynamicRight", 1, bson.A{"$missing", "$values"}, 17046, false},
		{"NullRight", 1, bson.A{"$values", "$null"}, 17042, false},
		{"EvaluateRightBeforeCheckingLeft", 1, bson.A{"$missing", bson.M{"$divide": bson.A{1, "$zero"}}}, 2, false},
		{"NestedAndMixedNumericMembership", 1, bson.A{"$values", bson.A{bson.A{int64(2)}, int64(1), 1}}, 0, true},
		{"WholeArrayMembership", 1, bson.A{"$values", bson.A{1, 2}}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": tc.id}},
				bson.M{"$project": bson.M{"subset": bson.M{"$setIsSubset": tc.args}}},
			})
			var rows []bson.M
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, tc.value, rows[0]["subset"])
		})
	}
}

func TestAggregateSortArrayValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		spec any
		id   int
		code int32
	}{
		{"NonObject", bson.A{1}, 0, 2942500},
		{"UnknownArgument", bson.M{"input": "$values", "sortBy": 1, "extra": 1}, 0, 2942501},
		{"MissingInput", bson.M{"sortBy": 1}, 0, 2942502},
		{"MissingSortBy", bson.M{"input": "$values"}, 0, 2942503},
		{"RuntimeNonArrayInput", bson.M{"input": 1, "sortBy": 1}, 1, 2942504},
		{"ConstantInputWithNoRows", bson.M{"input": 1, "sortBy": 1}, 0, 0},
		{"EmptySortPattern", bson.M{"input": nil, "sortBy": bson.D{}}, 0, 2942505},
		{"EmptySortField", bson.M{"input": "$values", "sortBy": bson.M{"": 1}}, 0, 2942505},
		{"EmptyPathComponent", bson.M{"input": "$values", "sortBy": bson.M{"a..b": 1}}, 0, 2942505},
		{"InvalidFieldDirection", bson.M{"input": "$values", "sortBy": bson.M{"a": 0}}, 0, 2942505},
		{"InvalidWholeDirection", bson.M{"input": "$values", "sortBy": 0}, 0, 2942506},
		{"InputSyntaxFirst", bson.D{{"input", bson.D{{"$size", bson.A{1, 2}}}}, {"sortBy", 0}}, 0, 16020},
		{"SortPatternSyntaxFirst", bson.D{{"sortBy", 0}, {"input", bson.D{{"$size", bson.A{1, 2}}}}}, 0, 2942506},
		{"SortPatternBeforeInputOptimization", bson.D{{"input", bson.D{{"$divide", bson.A{1, 0}}}}, {"sortBy", 0}}, 0, 2942506},
		{"InvalidSortType", bson.M{"input": "$values", "sortBy": "$$unknown"}, 0, 2942507},
		{"FoldedInputError", bson.M{"input": bson.M{"$divide": bson.A{1, 0}}, "sortBy": 1}, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": tc.id}},
				bson.M{"$project": bson.M{"result": bson.M{"$sortArray": tc.spec}}},
			})
			if tc.code == 0 {
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cursor.All(ctx, &rows))
				require.Empty(t, rows)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}

	descending, err := primitive.ParseDecimal128("-1.0")
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$project": bson.M{
			"_id":    0,
			"result": bson.M{"$sortArray": bson.M{"input": bson.A{1, 3, 2}, "sortBy": descending}},
		}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"result": bson.A{int32(3), int32(2), int32(1)}}}, rows)
}

func TestAggregateSortArrayCompleteValues(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	nestedPaths, explicitIndexes := bson.A{"array", "object", "literal"}, bson.A{"literal", "object", "array"}
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		require.GreaterOrEqual(t, len(build.VersionArray), 2)
		if build.VersionArray[0] < 8 || build.VersionArray[0] == 8 && build.VersionArray[1] < 3 {
			nestedPaths, explicitIndexes = bson.A{"array", "literal", "object"}, bson.A{"object", "array", "literal"}
		}
	}

	literal := func(value any) bson.M { return bson.M{"$literal": value} }
	tagged := func(id string, fields bson.D) bson.D { return append(bson.D{{"id", id}}, fields...) }
	whole := bson.A{bson.A{3, 0}, bson.A{1, 8}, 9, bson.A{}, bson.A{2, 0}, bson.A{1, 2}}
	asc := bson.A{int32(9), bson.A{}, bson.A{int32(1), int32(2)}, bson.A{int32(1), int32(8)}, bson.A{int32(2), int32(0)}, bson.A{int32(3), int32(0)}}
	nested := bson.A{
		tagged("literal", bson.D{{"a.b", 1}, {"a", bson.D{{"b", 9}}}}),
		tagged("object", bson.D{{"a", bson.D{{"b", 2}}}}),
		tagged("array", bson.D{{"a", bson.A{bson.D{{"b", 3}}}}}),
	}
	indexes := bson.A{
		tagged("array", bson.D{{"a", bson.A{2}}}),
		tagged("object", bson.D{{"a", bson.D{{"0", 1}}}}),
		tagged("literal", bson.D{{"a.0", 3}, {"a", bson.A{0}}}),
	}
	nonCanonicalIndexes := bson.A{
		tagged("object", bson.D{{"a", bson.D{{"00", 1}}}}),
		tagged("array", bson.D{{"a", bson.A{2}}}),
	}
	compound := bson.A{
		tagged("scalar", bson.D{{"first", 1}, {"second", 9}}),
		tagged("first", bson.D{{"first", 1}, {"second", bson.A{1, 9}}}),
		tagged("second", bson.D{{"first", 1}, {"second", bson.A{1, 3}}}),
		tagged("last", bson.D{{"first", 2}, {"second", bson.A{3}}}),
	}
	fieldArrays := bson.A{
		tagged("two", bson.D{{"key", bson.A{2, 0}}}),
		tagged("empty", bson.D{{"key", bson.A{}}}),
		tagged("one", bson.D{{"key", bson.A{1, 8}}}),
		tagged("scalar", bson.D{{"key", 9}}),
	}

	for _, tc := range []struct {
		name      string
		values    bson.A
		direction any
		want      bson.A
	}{
		{"WholeAscending", whole, 1, asc},
		{"WholeDescending", whole, -1, bson.A{asc[5], asc[4], asc[3], asc[2], asc[1], asc[0]}},
		{"FieldArrays", fieldArrays, bson.D{{"key", 1}}, bson.A{"scalar", "empty", "one", "two"}},
		{"DottedKeyAndNoImplicitTraversal", nested, bson.D{{"a.b", 1}}, nestedPaths},
		{"ExplicitArrayIndex", indexes, bson.D{{"a.0", 1}}, explicitIndexes},
		{"NonCanonicalIndex", nonCanonicalIndexes, bson.D{{"a.00", 1}}, bson.A{"array", "object"}},
		{"CompoundDirection", compound, bson.D{{"first", 1}, {"second", -1}}, bson.A{"first", "second", "scalar", "last"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sorted any = bson.M{"$sortArray": bson.M{"input": literal(tc.values), "sortBy": tc.direction}}
			if _, byFields := tc.direction.(bson.D); byFields {
				sorted = bson.M{"$map": bson.M{"input": sorted, "in": "$$this.id"}}
			}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"_id": 0, "sorted": sorted}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"sorted": tc.want}}, rows)
		})
	}
}

func TestAggregateArrayRankingExpressions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		if len(build.VersionArray) < 2 || build.VersionArray[0] < 8 ||
			build.VersionArray[0] == 8 && build.VersionArray[1] < 3 {
			t.Skip("Array ranking expressions require MongoDB 8.3 or later")
		}
	}
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "zero": 0})
	require.NoError(t, err)
	two, err := primitive.ParseDecimal128("2.0")
	require.NoError(t, err)

	for _, tc := range []struct {
		name, op string
		spec     any
		code     int32
		want     any
	}{
		{"DefaultTop", "$top", bson.M{"input": bson.A{3, 1, 2}}, 0, int32(1)},
		{"DefaultBottom", "$bottom", bson.M{"input": bson.A{3, 1, 2}}, 0, int32(3)},
		{"DefaultTopN", "$topN", bson.M{"input": bson.A{3, 1, 2}, "n": two}, 0, bson.A{int32(1), int32(2)}},
		{"DefaultBottomN", "$bottomN", bson.M{"input": bson.A{3, 1, 2}, "n": 2}, 0, bson.A{int32(2), int32(3)}},
		{"ZeroN", "$bottomN", bson.M{"input": bson.A{3, 1, 2}, "n": 0}, 0, bson.A{}},
		{"NullN", "$topN", bson.M{"input": bson.A{1}, "n": nil}, 0, nil},
		{"MissingNValue", "$bottomN", bson.M{"input": bson.A{1}, "n": "$missing"}, 0, nil},
		{"NullInput", "$topN", bson.M{"input": nil, "n": "bad"}, 0, nil},
		{"MissingInputOption", "$top", bson.M{"sortBy": 1}, 7212115, nil},
		{"MissingNOption", "$bottomN", bson.M{"input": bson.A{1}}, 7212119, nil},
		{"UnknownArgument", "$bottom", bson.M{"input": bson.A{1}, "n": 1}, 7212123, nil},
		{"NonObjectArgument", "$topN", bson.A{1}, 721218, nil},
		{"InputErrorBeforeNTypeCheck", "$topN", bson.M{"input": bson.M{"$divide": bson.A{1, "$zero"}}, "n": "bad"}, 2, nil},
		{"NTypeBeforeInputTypeCheck", "$bottomN", bson.M{"input": 1, "n": "bad"}, 721214, nil},
		{"InputTypeBeforeNSignCheck", "$topN", bson.M{"input": 1, "n": -1}, 721211, nil},
		{"NegativeN", "$bottomN", bson.M{"input": bson.A{1}, "n": -1}, 721216, nil},
		{"InvalidSortPattern", "$top", bson.M{"input": nil, "sortBy": bson.D{}}, 2942505, nil},
		{"NestedPathOverLiteralDottedKey", "$top", bson.M{
			"input": bson.M{"$literal": bson.A{
				bson.D{{"a.b", 1}, {"a", bson.D{{"b", 9}}}},
				bson.D{{"a", bson.D{{"b", 2}}}},
			}},
			"sortBy": bson.D{{"a.b", 1}},
		}, 0, bson.M{"a": bson.M{"b": int32(2)}}},
		{"WholeArraySort", "$bottom", bson.M{"input": bson.A{bson.A{1, 9}, bson.A{2, 0}}}, 0, bson.A{int32(2), int32(0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "result": bson.M{tc.op: tc.spec}}},
			})
			var rows []bson.M
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"result": tc.want}}, rows)
		})
	}
}

func TestAggregateArraySelectionCompatibility(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	count, err := primitive.ParseDecimal128("2.00")
	require.NoError(t, err)
	nearInteger, err := primitive.ParseDecimal128("2.000000000000000000000000000000001")
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op   string
		spec, want any
		code       int32
	}{
		{"Min", "$minN", bson.D{{"input", bson.A{nil, "a", 3, 1}}, {"n", count}}, bson.A{int32(1), int32(3)}, 0},
		{"Last", "$lastN", bson.D{{"input", bson.A{3, nil, 1}}, {"n", count}}, bson.A{nil, int32(1)}, 0},
		{"MaxReverseTies", "$maxN", bson.D{{"input", bson.A{int32(2), int64(2), 2.0}}, {"n", 2}}, bson.A{int64(2), int32(2)}, 0},
		{"MaxEvictOldestTie", "$maxN", bson.D{{"input", bson.A{int32(2), int64(2), 3}}, {"n", 2}}, bson.A{int32(3), int64(2)}, 0},
		{"MinEvictNewestTie", "$minN", bson.D{{"input", bson.A{int32(2), int64(2), 1}}, {"n", 2}}, bson.A{int32(1), int32(2)}, 0},
		{"NearInteger", "$firstN", bson.D{{"input", bson.A{1, 2, 3}}, {"n", nearInteger}}, bson.A{int32(1), int32(2)}, 0},
		{"ArraySpec", "$minN", bson.A{bson.D{{"input", bson.A{}}, {"n", 1}}}, nil, 5787900},
		{"InvalidMinSpec", "$minN", 1, nil, 5787900},
		{"InvalidFirstSpec", "$firstN", 1, nil, 5787801},
		{"Unknown", "$maxN", bson.D{{"extra", 1}}, nil, 5787901},
		{"MissingCount", "$lastN", bson.D{{"input", bson.A{}}}, nil, 5787906},
		{"MissingInput", "$minN", bson.D{{"n", 1}}, nil, 5787907},
		{"Nonnumeric", "$maxN", bson.D{{"input", nil}, {"n", "2"}}, nil, 5787902},
		{"Fractional", "$maxN", bson.D{{"input", bson.A{}}, {"n", 1.5}}, nil, 5787903},
		{"Nonpositive", "$firstN", bson.D{{"input", bson.A{}}, {"n", 0}}, nil, 5787908},
		{"OutOfRange", "$firstN", bson.D{{"input", bson.A{}}, {"n", 1e20}}, nil, 31109},
		{"Nonarray", "$lastN", bson.D{{"input", nil}, {"n", 1}}, nil, 5788200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Database().Aggregate(ctx, bson.A{
				bson.D{{"$documents", bson.A{bson.D{}}}},
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.op, tc.spec}}}}}},
			})
			var rows []bson.M
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"result": tc.want}}, rows)
		})
	}
}

func TestAggregateArraySelectionRankedAccumulatorTies(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", int32(2)}},
		bson.D{{"_id", 2}, {"value", int64(2)}},
		bson.D{{"_id", 3}, {"value", int32(3)}},
	})
	require.NoError(t, err)
	maxN := bson.D{{"$maxN", bson.D{{"input", "$value"}, {"n", 2}}}}
	want := bson.A{int32(3), int64(2)}
	for _, tc := range []struct {
		name     string
		pipeline bson.A
	}{
		{"Group", bson.A{
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
			bson.D{{"$group", bson.D{{"_id", nil}, {"result", maxN}}}},
		}},
		{"Window", bson.A{
			bson.D{{"$setWindowFields", bson.D{{"sortBy", bson.D{{"_id", 1}}}, {"output", bson.D{{"result", maxN}}}}}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, tc.pipeline)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.NotEmpty(t, rows)
			for _, row := range rows {
				require.Equal(t, want, row["result"])
			}
		})
	}
}

func TestAggregateSimpleCollation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	strength, err := primitive.ParseDecimal128("3.9")
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		collation any
		code      int32
	}{
		{"Simple", bson.D{{"locale", "simple"}}, 0},
		{"SimpleOptions", bson.D{{"locale", "simple"}, {"strength", 1}}, 0},
		{"SimpleOutOfRangeStrength", bson.D{{"locale", "simple"}, {"strength", 9}}, 2},
		{"SimpleUnknownCaseFirst", bson.D{{"locale", "simple"}, {"caseFirst", "invalid"}}, 2},
		{"SimpleUnknownAlternate", bson.D{{"locale", "simple"}, {"alternate", "invalid"}}, 2},
		{"SimpleUnknownMaxVariable", bson.D{{"locale", "simple"}, {"maxVariable", "invalid"}}, 2},
		{"DecimalStrength", bson.D{{"locale", "simple"}, {"strength", strength}}, 0},
		{"Empty", bson.D{}, 0},
		{"WrongType", "simple", 14},
		{"MissingLocale", bson.D{{"strength", 1}}, 40414},
		{"UnknownOption", bson.D{{"locale", "simple"}, {"unexpected", true}}, 40415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := bson.D{
				{"aggregate", 1},
				{"pipeline", bson.A{
					bson.D{{"$documents", bson.A{bson.D{}}}},
					bson.D{{"$project", bson.D{{"result", bson.D{{"$minN", bson.D{
						{"input", bson.A{"a", "Z", "A"}}, {"n", 2},
					}}}}}}},
				}},
				{"cursor", bson.D{}},
				{"collation", tc.collation},
			}
			var reply struct {
				Cursor struct {
					FirstBatch []bson.M
				}
			}
			err := collection.Database().RunCommand(ctx, cmd).Decode(&reply)
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"result": bson.A{"A", "Z"}}}, reply.Cursor.FirstBatch)
		})
	}
}

func TestAggregateArraySelectionConstantTiming(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"values", bson.A{1}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op string
		spec     bson.D
		code     int32
	}{
		{"ConstantBadCount", "$firstN", bson.D{{"input", bson.A{1}}, {"n", 0}}, 0},
		{"ConstantBadInput", "$minN", bson.D{{"input", 1}, {"n", 1}}, 0},
		{"DynamicInput", "$maxN", bson.D{{"input", "$values"}, {"n", 0}}, 0},
		{"InvalidChildExpression", "$firstN", bson.D{{"input", bson.A{1}}, {"n", bson.D{{"$divide", bson.A{1, 0}}}}}, 0},
		{"DynamicCount", "$lastN", bson.D{{"input", 1}, {"n", "$count"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := bson.A{
				bson.D{{"$match", bson.D{{"_id", "absent"}}}},
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.op, tc.spec}}}}}},
			}
			cursor, err := collection.Aggregate(ctx, pipeline)
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code == 0 {
				require.NoError(t, err)
				require.Empty(t, rows)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestAggregateExprDeferredOperandValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"values", bson.A{1}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		expression bson.D
		code       int32
	}{
		{"Merge", bson.D{{"$mergeObjects", bson.A{1, "$values"}}}, 40400},
		{"ArraySelection", bson.D{{"$firstN", bson.D{{"input", "$values"}, {"n", 0}}}}, 5787908},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, id := range []int{0, 1} {
				pipeline := bson.A{
					bson.D{{"$match", bson.D{{"_id", id}}}},
					bson.D{{"$limit", 1}},
					bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{tc.expression, bson.D{}}}}}}}},
				}
				cursor, err := collection.Aggregate(ctx, pipeline)
				var rows []bson.D
				if err == nil {
					err = cursor.All(ctx, &rows)
				}
				if id == 0 {
					require.NoError(t, err)
					require.Empty(t, rows)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
			}
		})
	}
}

func TestHigherOrderArrayExpressionTiming(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1, "zero": 0})
	require.NoError(t, err)
	decimalOne, err := primitive.ParseDecimal128("1.0")
	require.NoError(t, err)
	decimalFraction, err := primitive.ParseDecimal128("1.5")
	require.NoError(t, err)
	decimalNearOne, err := primitive.ParseDecimal128("1.000000000000000000000000000001")
	require.NoError(t, err)

	filter := func(input, limit any) bson.M {
		return bson.M{"$filter": bson.M{"input": input, "cond": true, "limit": limit}}
	}
	array := bson.A{1, 2}
	constantDivide := bson.M{"$divide": bson.A{1, 0}}
	constantMod := bson.M{"$mod": bson.A{1, 0}}
	for _, tc := range []struct {
		name       string
		expression bson.M
		id         int
		want       any
		code       int32
	}{
		{"EmptyArraySkipsZeroLimit", filter(bson.A{}, 0), 1, bson.A{}, 0},
		{"EmptyArraySkipsDocumentDependentLimit", filter(bson.A{}, bson.M{"$divide": bson.A{1, "$zero"}}), 1, bson.A{}, 0},
		{"EmptyArrayOptimizesConstantLimit", filter(bson.A{}, constantDivide), 1, nil, 2},
		{"NullInputSkipsLimit", filter(nil, 0), 1, nil, 0},
		{"DecimalIntegralLimit", filter(array, decimalOne), 1, bson.A{int32(1)}, 0},
		{"DecimalNearIntegralLimit", filter(array, decimalNearOne), 1, nil, 327391},
		{"DecimalFractionalLimit", filter(array, decimalFraction), 1, nil, 327391},
		{"DoubleIntegralLimit", filter(array, 1.0), 1, bson.A{int32(1)}, 0},
		{"DoubleFractionalLimit", filter(array, 1.5), 1, nil, 327391},
		{"MaximumIntegralLimit", filter(array, int64(math.MaxInt32)), 1, bson.A{int32(1), int32(2)}, 0},
		{"OversizedLimit", filter(array, int64(math.MaxInt32)+1), 1, nil, 327391},
		{"UndersizedLimit", filter(array, int64(math.MinInt32)-1), 1, nil, 327391},
		{"MinimumIntLimit", filter(array, int32(math.MinInt32)), 1, nil, 327392},
		{"ZeroLimit", filter(array, 0), 1, nil, 327392},
		{"InvalidLimitWithNoDocuments", filter(array, 0), 2, nil, 0},
		{"InvalidFilterInput", filter(1, 0), 1, nil, 28651},
		{"InvalidMapInput", bson.M{"$map": bson.M{"input": 1, "in": "$$this"}}, 1, nil, 16883},
		{"InvalidReduceInput", bson.M{"$reduce": bson.M{"input": 1, "initialValue": 0, "in": "$$value"}}, 1, nil, 40080},
		{"FilterOptimizesConditionBeforeLimit", bson.M{"$filter": bson.D{{"limit", constantMod}, {"input", array}, {"cond", constantDivide}}}, 2, nil, 2},
		{"MapOptimizesInputBeforeBody", bson.M{"$map": bson.D{{"in", constantMod}, {"input", constantDivide}}}, 2, nil, 2},
		{"ReduceOptimizesInitialBeforeBody", bson.M{"$reduce": bson.D{{"in", constantMod}, {"input", array}, {"initialValue", constantDivide}}}, 2, nil, 2},
		{"FilterRejectsArraySpec", bson.M{"$filter": bson.A{bson.M{"input": array, "cond": true}}}, 2, nil, 28646},
		{"MapRejectsArraySpec", bson.M{"$map": bson.A{bson.M{"input": array, "in": "$$this"}}}, 2, nil, 16878},
		{"ReduceRejectsArraySpec", bson.M{"$reduce": bson.A{bson.M{"input": array, "initialValue": 0, "in": "$$value"}}}, 2, nil, 40075},
		{"FilterRequiresCondition", bson.M{"$filter": bson.M{"input": array}}, 2, nil, 28650},
		{"MapRequiresBody", bson.M{"$map": bson.M{"input": array}}, 2, nil, 16882},
		{"ReduceRequiresInitialValue", bson.M{"$reduce": bson.M{"input": array, "in": "$$value"}}, 2, nil, 40078},
		{"FilterRejectsUnknownOption", bson.M{"$filter": bson.M{"input": array, "cond": true, "extra": constantDivide}}, 2, nil, 28647},
		{"MapRejectsUnknownOption", bson.M{"$map": bson.M{"input": array, "in": "$$this", "extra": constantDivide}}, 2, nil, 16879},
		{"ReduceRejectsUnknownOption", bson.M{"$reduce": bson.M{"input": array, "initialValue": 0, "in": "$$value", "extra": constantDivide}}, 2, nil, 40076},
	} {
		t.Run(tc.name, func(t *testing.T) {
			match := bson.M{"_id": tc.id}
			projection := bson.M{"_id": false, "value": tc.expression}
			for _, aggregate := range []bool{false, true} {
				var cursor *mongo.Cursor
				var err error
				if aggregate {
					cursor, err = coll.Aggregate(ctx, bson.A{bson.M{"$match": match}, bson.M{"$project": projection}})
				} else {
					cursor, err = coll.Find(ctx, match, options.Find().SetProjection(projection))
				}
				var rows []bson.M
				if err == nil {
					err = cursor.All(ctx, &rows)
				}
				if tc.code != 0 {
					var commandError mongo.CommandError
					require.ErrorAs(t, err, &commandError, "aggregate=%t", aggregate)
					require.Equal(t, tc.code, commandError.Code, "aggregate=%t", aggregate)
					continue
				}
				require.NoError(t, err, "aggregate=%t", aggregate)
				if tc.id == 2 {
					require.Empty(t, rows)
				} else {
					require.Equal(t, []bson.M{{"value": tc.want}}, rows)
				}
			}
		})
	}
}

// TestAggregateExprReduceValidation separates BSON option order during parsing
// from semantic operand order during optimization, even with no matching rows.
func TestAggregateExprReduceValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", "present"}})
	require.NoError(t, err)
	invalid := bson.D{{"$divide", bson.A{1}}}
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	power := bson.D{{"$pow", bson.A{0, -1}}}
	for _, stage := range []string{"$project", "$set"} {
		for _, tc := range []struct {
			name string
			spec any
			code int32
		}{
			{"Array", bson.A{}, 40075},
			{"InputBeforeUnknown", bson.D{{"input", invalid}, {"other", true}}, 16020},
			{"UnknownBeforeInput", bson.D{{"other", true}, {"input", invalid}}, 40076},
			{"BodyBeforeMissingInput", bson.D{{"in", invalid}}, 16020},
			{"InitialBeforeMissingBody", bson.D{{"input", bson.A{}}, {"initialValue", invalid}}, 16020},
			{"UnknownBeforeFolding", bson.D{{"input", divide}, {"other", true}}, 40076},
			{"InitialBeforeBodyFolding", bson.D{{"in", divide}, {"initialValue", power}, {"input", bson.A{}}}, 28764},
			{"InputBeforeInitialFolding", bson.D{{"initialValue", power}, {"input", divide}, {"in", 1}}, 2},
		} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				cursor, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", "absent"}}}}, bson.D{{stage, bson.D{{"v", bson.D{{"$reduce", tc.spec}}}}}}})
				if err == nil {
					var rows []bson.D
					err = cursor.All(ctx, &rows)
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	}
}

// TestAggregateExprIterationValidation checks syntax errors before any rows reach the projection.
func TestAggregateExprIterationValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", "present"}})
	require.NoError(t, err)
	invalid := bson.D{{"$divide", bson.A{1}}}
	unknown := bson.D{{"$bad", 1}}
	for _, stage := range []string{"$project", "$set"} {
		for _, tc := range []struct {
			name, op string
			spec     bson.D
			code     int32
		}{
			{"MapInputBeforeBody", "$map", bson.D{{"in", invalid}, {"input", unknown}}, 168},
			{"MapInputBeforeAlias", "$map", bson.D{{"as", "Bad"}, {"input", invalid}, {"in", 1}}, 16020},
			{"MapAliasBeforeBody", "$map", bson.D{{"as", "Bad"}, {"input", bson.A{}}, {"in", invalid}}, 9},
			{"MapMissingBody", "$map", bson.D{{"input", invalid}}, 16882},
			{"FilterInputBeforeCondition", "$filter", bson.D{{"cond", invalid}, {"input", unknown}}, 168},
			{"FilterInputBeforeAlias", "$filter", bson.D{{"as", "Bad"}, {"input", invalid}, {"cond", true}}, 16020},
			{"FilterAliasBeforeCondition", "$filter", bson.D{{"as", "Bad"}, {"input", bson.A{}}, {"cond", invalid}}, 9},
			{"FilterConditionBeforeLimit", "$filter", bson.D{{"limit", unknown}, {"cond", invalid}, {"input", bson.A{}}}, 16020},
			{"FilterUnknownBeforeInput", "$filter", bson.D{{"input", invalid}, {"other", 1}}, 28647},
		} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				cursor, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", "absent"}}}}, bson.D{{stage, bson.D{{"v", bson.D{{tc.op, tc.spec}}}}}}})
				if err == nil {
					var rows []bson.D
					err = cursor.All(ctx, &rows)
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	}
}

// TestAggregateExprLetValidation checks initializer syntax before variable
// declarations and body syntax, independently of BSON option order.
func TestAggregateExprLetValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", "present"}})
	require.NoError(t, err)
	invalid := bson.D{{"$divide", bson.A{1}}}
	unknown := bson.D{{"$bad", 1}}
	for _, stage := range []string{"$project", "$set"} {
		for _, tc := range []struct {
			name string
			spec bson.D
			code int32
		}{
			{"InitializerBeforeBody", bson.D{{"in", unknown}, {"vars", bson.D{{"x", invalid}}}}, 16020},
			{"InitializerBeforeName", bson.D{{"vars", bson.D{{"Bad", invalid}}}, {"in", 1}}, 16020},
			{"AllInitializersBeforeNames", bson.D{{"vars", bson.D{{"Bad", 1}, {"x", invalid}}}, {"in", 1}}, 16020},
			{"NameBeforeBody", bson.D{{"in", unknown}, {"vars", bson.D{{"Bad", 1}}}}, 9},
			{"ArrayInitializerBeforeName", bson.D{{"vars", bson.A{invalid}}, {"in", 1}}, 16020},
			{"MissingBodyFirst", bson.D{{"vars", bson.D{{"x", invalid}}}}, 16877},
			{"UnknownOptionFirst", bson.D{{"vars", bson.D{{"x", invalid}}}, {"other", true}}, 16875},
			{"BodyBeforeFolding", bson.D{{"vars", bson.D{{"x", bson.D{{"$divide", bson.A{1, 0}}}}}}, {"in", unknown}}, 168},
		} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				cursor, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", "absent"}}}}, bson.D{{stage, bson.D{{"v", bson.D{{"$let", tc.spec}}}}}}})
				if err == nil {
					var rows []bson.D
					err = cursor.All(ctx, &rows)
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	}
}

func TestAggregateArraySelectionParsing(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	unknown := bson.D{{"$unknownExpression", 1}}
	for _, op := range []string{"$firstN", "$lastN", "$minN", "$maxN"} {
		for _, tc := range []struct {
			name string
			args bson.D
			code int32
		}{
			{"InvalidInputFirst", bson.D{{"input", unknown}, {"extra", 1}}, 168},
			{"UnknownOptionFirst", bson.D{{"extra", 1}, {"input", unknown}}, 5787901},
			{"InvalidCountBeforeMissingInput", bson.D{{"n", unknown}}, 168},
			{"InvalidInputBeforeMissingCount", bson.D{{"input", unknown}}, 168},
			{"MissingBoth", bson.D{}, 5787906},
		} {
			expr := bson.D{{op, tc.args}}
			for _, stage := range []bson.D{
				{{"$project", bson.D{{"x", expr}}}},
				{{"$group", bson.D{{"_id", nil}, {"x", expr}}}},
				{{"$setWindowFields", bson.D{{"output", bson.D{{"x", expr}}}}}},
			} {
				t.Run(op+"/"+stage[0].Key+"/"+tc.name, func(t *testing.T) {
					cursor, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", bson.D{{"absent", 1}}}}, stage})
					if err == nil {
						var rows []bson.D
						err = cursor.All(ctx, &rows)
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, tc.code, ce.Code)
				})
			}
		}
	}
}

func TestAggregateArraySelectionAccumulatorTiming(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	sqrt := bson.D{{"$sqrt", -1}}
	mongo9 := setup.IsMongoDB(t) && mongoVersionAtLeast(t, ctx, c, 9, 0)
	for _, op := range []string{"$firstN", "$lastN", "$minN", "$maxN", "$topN", "$bottomN"} {
		fractional := int32(7548606)
		// MongoDB 9.0.9 defers fractional positional counts on empty groups.
		ranked := op == "$topN" || op == "$bottomN"
		if mongo9 && (ranked || op == "$firstN" || op == "$lastN") {
			fractional = 0
		}
		for _, tc := range []struct {
			name          string
			args          bson.D
			group, window int32
			populated     bool
		}{
			{"CountListedFirst", bson.D{{"n", divide}, {"input", sqrt}}, 2, 28714, false},
			{"InputListedFirst", bson.D{{"input", divide}, {"n", sqrt}}, 28714, 2, false},
			{"FoldBeforeValidation", bson.D{{"input", divide}, {"n", 0}}, 2, 2, false},
			{"Zero", bson.D{{"input", "$x"}, {"n", 0}}, 7548606, 5787908, false},
			{"Fractional", bson.D{{"input", 1}, {"n", 1.2}}, fractional, 5787903, false},
			{"ComputedZero", bson.D{{"input", 1}, {"n", bson.D{{"$subtract", bson.A{1, 1}}}}}, 7548606, 5787908, false},
			{"String", bson.D{{"input", 1}, {"n", "x"}}, 7548606, 5787902, false},
			{"DynamicEmpty", bson.D{{"input", 1}, {"n", "$n"}}, 0, 5787902, false},
			{"DynamicMissing", bson.D{{"input", 1}, {"n", "$n"}}, 7548607, 5787902, true},
			{"Valid", bson.D{{"input", 1}, {"n", bson.D{{"$add", bson.A{1, 1}}}}}, 0, 0, true},
		} {
			if ranked {
				for i := range tc.args {
					if tc.args[i].Key == "input" {
						tc.args[i].Key = "output"
					}
				}
				tc.args = append(tc.args, bson.E{Key: "sortBy", Value: bson.D{{"_id", 1}}})
			}
			x := bson.D{{op, tc.args}}
			for _, stage := range []bson.D{
				{{"$group", bson.D{{"_id", nil}, {"x", x}}}},
				{{"$setWindowFields", bson.D{{"output", bson.D{{"x", x}}}}}},
			} {
				t.Run(op+"/"+stage[0].Key+"/"+tc.name, func(t *testing.T) {
					code := tc.group
					if stage[0].Key == "$setWindowFields" {
						code = tc.window
					}
					pipeline := mongo.Pipeline{stage}
					if !tc.populated {
						pipeline = append(mongo.Pipeline{bson.D{{"$match", bson.D{{"absent", 1}}}}}, stage)
					}
					cursor, err := c.Aggregate(ctx, pipeline)
					var rows []bson.M
					if err == nil {
						err = cursor.All(ctx, &rows)
					}
					if code == 0 {
						require.NoError(t, err)
						if tc.populated {
							require.Len(t, rows, 1)
							require.Equal(t, bson.A{int32(1)}, rows[0]["x"])
						} else {
							require.Empty(t, rows)
						}
						return
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, code, ce.Code)
				})
			}
		}
	}
}

func TestAggregateTopBottomAccumulatorParsing(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, op := range []string{"$top", "$bottom", "$topN", "$bottomN"} {
		multiple := op == "$topN" || op == "$bottomN"
		spec := func(fields ...bson.E) bson.D {
			if multiple {
				fields = append(fields, bson.E{Key: "n", Value: 1})
			}
			return bson.D(fields)
		}
		sort := bson.E{Key: "sortBy", Value: bson.D{{"_id", 1}}}
		output := bson.E{Key: "output", Value: 1}
		missing := int32(5788004)
		if multiple {
			missing = 5788003
		}
		for _, tc := range []struct {
			name string
			args any
			code int32
		}{
			{"Scalar", 1, 5788001},
			{"Unknown", spec(sort, output, bson.E{Key: "extra", Value: 1}), 5788002},
			{"Empty", bson.D{}, missing},
			{"MissingOutput", spec(sort), 5788004},
			{"MissingSort", spec(output), 5788005},
			{"ScalarSort", spec(output, bson.E{Key: "sortBy", Value: 1}), 10065},
			{"FoldOutput", spec(sort, bson.E{Key: "output", Value: bson.D{{"$divide", bson.A{1, 0}}}}), 2},
		} {
			x := bson.D{{op, tc.args}}
			for _, stage := range []bson.D{
				{{"$group", bson.D{{"_id", nil}, {"x", x}}}},
				{{"$setWindowFields", bson.D{{"output", bson.D{{"x", x}}}}}},
			} {
				t.Run(op+"/"+stage[0].Key+"/"+tc.name, func(t *testing.T) {
					cursor, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", bson.D{{"absent", 1}}}}, stage})
					if err == nil {
						var rows []bson.D
						err = cursor.All(ctx, &rows)
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, tc.code, ce.Code)
				})
			}
		}
	}
}

func TestAggregateArraySelectionDecimalGroupCount(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}, bson.D{{"_id", 3}}})
	require.NoError(t, err)
	mongo9 := setup.IsMongoDB(t) && mongoVersionAtLeast(t, ctx, c, 9, 0)
	for _, op := range []string{"$firstN", "$lastN", "$minN", "$maxN", "$topN", "$bottomN"} {
		for _, tc := range []struct {
			name, value string
			size        int
		}{
			{"Integral", "2.00", 2},
			{"MaxInt64", "9223372036854775807", 3},
			{"HiddenFraction", "1.00000000000000000001", 0},
			{"BelowHalf", "1.49", 0},
			{"Half", "1.5", 0},
			{"Fraction", "1.9", 0},
			{"Overflow", "9223372036854775808", 0},
			{"Negative", "-1", 0},
		} {
			for _, dynamic := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/dynamic=%v", op, tc.name, dynamic), func(t *testing.T) {
					d, err := primitive.ParseDecimal128(tc.value)
					require.NoError(t, err)
					var key any
					var n any = d
					code := int32(7548606)
					want := tc.size
					if dynamic {
						key = bson.D{{"count", bson.D{{"$literal", d}}}}
						n = "$count"
						code = 7548607
					} else if mongo9 && op != "$minN" && op != "$maxN" {
						switch tc.name {
						case "HiddenFraction", "BelowHalf":
							want = 1
						case "Overflow":
							code = 31109
						}
					}
					spec := bson.D{{"input", "$_id"}, {"n", n}}
					if op == "$topN" || op == "$bottomN" {
						spec = bson.D{{"output", "$_id"}, {"sortBy", bson.D{{"_id", 1}}}, {"n", n}}
					}
					cursor, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$group", bson.D{{"_id", key}, {"values", bson.D{{op, spec}}}}}}})
					var rows []bson.M
					if err == nil {
						err = cursor.All(ctx, &rows)
					}
					if want > 0 {
						require.NoError(t, err)
						require.Len(t, rows, 1)
						require.Len(t, rows[0]["values"], want)
						return
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, code, ce.Code)
				})
			}
		}
	}
}

func TestRepeatedSelectionOptions(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}})
	require.NoError(t, err)
	check := func(t *testing.T, stage bson.M, want any, code int32) {
		t.Helper()
		cur, err := c.Aggregate(ctx, []bson.M{{"$sort": bson.M{"v": 1}}, stage})
		var rows []bson.M
		if err == nil {
			err = cur.All(ctx, &rows)
		}
		if code != 0 {
			var cmd mongo.CommandError
			require.ErrorAs(t, err, &cmd, "%v", stage)
			require.Equal(t, code, cmd.Code, "%v: %v", stage, err)
			return
		}
		require.NoError(t, err, "%v", stage)
		require.NotEmpty(t, rows)
		for _, row := range rows {
			require.Equal(t, want, row["k"], "%v", stage)
		}
	}
	for _, op := range []string{"$firstN", "$lastN", "$minN", "$maxN", "$top", "$bottom", "$topN", "$bottomN"} {
		t.Run(op, func(t *testing.T) {
			both := func(spec bson.D, group, window any, code int32) {
				t.Helper()
				expr := bson.M{op: spec}
				check(t, bson.M{"$group": bson.M{"_id": nil, "k": expr}}, group, code)
				check(t, bson.M{"$setWindowFields": bson.M{"output": bson.M{"k": expr}}}, window, code)
			}
			asc, desc := bson.M{"v": 1}, bson.M{"v": -1}
			one, two := int32(1), int32(2)
			switch op {
			case "$top", "$bottom", "$topN", "$bottomN":
				wrap := func(v int32) any {
					if op == "$topN" || op == "$bottomN" {
						return bson.A{v}
					}
					return v
				}
				spec := bson.D{{"output", "$v"}, {"sortBy", asc}, {"sortBy", desc}}
				if op == "$topN" || op == "$bottomN" {
					spec = append(spec, bson.E{"n", 2}, bson.E{"n", 1})
				}
				if op == "$bottom" || op == "$bottomN" {
					one, two = two, one
				}
				both(spec, wrap(two), wrap(one), 0)
				both(append(spec, bson.E{"output", 3}), wrap(3), wrap(3), 0)
				both(bson.D{{"sortBy", 1}, {"sortBy", asc}, {"output", 1}, {"n", 1}}, nil, nil, 10065)
			default:
				want := bson.A{one, two}
				if op == "$maxN" {
					want = bson.A{two, one}
				}
				both(bson.D{{"input", 0}, {"input", "$v"}, {"n", 1}, {"n", 2}}, want, want, 0)
				both(bson.D{{"input", bson.M{"$unknown": 1}}, {"input", "$v"}, {"n", 1}}, nil, nil, 168)
				check(t, bson.M{"$project": bson.M{"k": bson.M{op: bson.D{{"input", 1}, {"input", bson.A{1, 2}}, {"n", 1}, {"n", 2}}}}}, want, 0)
			}
		})
	}
}

// TestAggregateArraySelectionDecimalBounds covers expression counts, which
// MongoDB 8.0.40 validates differently from group initializers.
func TestAggregateArraySelectionDecimalBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for _, op := range []string{"$firstN", "$lastN", "$minN", "$maxN"} {
		for _, tc := range []struct {
			n    string
			size int
			code int32
		}{
			{"9223372036854775807", 3, 0}, {"9223372036854775808", 0, 5787903},
			{"-9223372036854775809", 0, 5787908}, {"1E+400", 0, 5787903},
			{"Infinity", 0, 5787903}, {"-Infinity", 0, 5787903}, {"NaN", 0, 5787903},
			{"1E-400", 0, 5787908}, {"2.00000000000000001", 2, 0}, {"0.1", 0, 5787903},
		} {
			t.Run(op+"/"+tc.n, func(t *testing.T) {
				n, err := primitive.ParseDecimal128(tc.n)
				require.NoError(t, err)
				cursor, err := c.Database().Aggregate(ctx, bson.A{
					bson.M{"$documents": bson.A{bson.M{"n": n}}},
					bson.M{"$project": bson.M{"v": bson.M{op: bson.M{"input": bson.A{1, 2, 3}, "n": "$n"}}}},
				})
				var rows []bson.M
				if err == nil {
					err = cursor.All(ctx, &rows)
				}
				if tc.code != 0 {
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, tc.code, ce.Code)
					return
				}
				require.NoError(t, err)
				require.Len(t, rows, 1)
				require.Len(t, rows[0]["v"], tc.size)
			})
		}
	}
}

// TestAggregateSliceOperands distinguishes expression validation from numeric find projections.
func TestAggregateSliceOperands(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	t.Run("EmptyCollection", func(t *testing.T) {
		for _, tc := range []struct {
			args bson.A
			code int
		}{
			{bson.A{bson.A{1}, 1.2}, 28726},
			{bson.A{"$a", 1.2}, 0},
			{bson.A{nil, nil, bson.M{"$divide": bson.A{1, 0}}}, 2},
			{bson.A{"$a", 0, 0}, 0},
			{bson.A{bson.A{1}, 0, 0}, 28729},
		} {
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"v": bson.M{"$slice": tc.args}}}})
			if err == nil {
				require.NoError(t, cur.Close(ctx))
			}
			if tc.code == 0 {
				require.NoError(t, err)
				continue
			}
			var ce mongo.ServerError
			require.ErrorAs(t, err, &ce, "%v", tc.args)
			require.True(t, ce.HasErrorCode(tc.code), "%v", err)
		}
	})
	all := bson.A{"a", "b", "c"}
	_, err := c.InsertOne(ctx, bson.M{"a": all, "zero": 0})
	require.NoError(t, err)
	bad := bson.M{"$divide": bson.A{1, "$zero"}}
	whole, err := primitive.ParseDecimal128("2.00")
	require.NoError(t, err)
	fraction, err := primitive.ParseDecimal128("1.000000000000000000001")
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		args bson.A
		want any
		code int
	}{
		{"NullSecond", bson.A{1, nil}, nil, 0},
		{"MissingSecond", bson.A{"$a", "$missing"}, nil, 0},
		{"NullThird", bson.A{"$a", 0, nil}, nil, 0},
		{"MissingThird", bson.A{"$a", 0, "$missing"}, nil, 0},
		{"EvaluateSecond", bson.A{nil, bad}, nil, 2},
		{"SkipThird", bson.A{"$a", nil, bad}, nil, 0},
		{"CheckFirst", bson.A{1, 1, bad}, nil, 28724},
		{"CheckSecond", bson.A{"$a", 1.5, bad}, nil, 28726},
		{"PastEnd", bson.A{"$a", 9, bad}, nil, 2},
		{"DecimalCount", bson.A{"$a", whole}, all[:2], 0},
		{"DecimalPosition", bson.A{"$a", whole, whole}, all[2:], 0},
		{"DecimalFraction", bson.A{"$a", fraction}, nil, 28726},
		{"MinPosition", bson.A{"$a", int32(math.MinInt32), 1}, all[:1], 0},
		{"MinCount", bson.A{"$a", int32(math.MinInt32)}, all, 0},
		{"MaxCount", bson.A{"$a", 1, int32(math.MaxInt32)}, all[1:], 0},
		{"ZeroCount", bson.A{"$a", 0}, all[:0], 0},
		{"BadSecond", bson.A{"$a", "s"}, nil, 28725},
		{"Overflow", bson.A{"$a", int64(math.MaxInt64)}, nil, 28726},
		{"Infinity", bson.A{"$a", math.Inf(1)}, nil, 28726},
		{"BadThird", bson.A{"$a", 0, "s"}, nil, 28727},
		{"NaN", bson.A{"$a", 0, math.NaN()}, nil, 28728},
		{"ThirdOverflow", bson.A{"$a", 0, int64(math.MaxInt32) + 1}, nil, 28728},
		{"ThirdFraction", bson.A{"$a", 0, fraction}, nil, 28728},
		{"ThirdZero", bson.A{"$a", 0, 0}, nil, 28729},
		{"ThirdNegative", bson.A{"$a", 0, -1}, nil, 28729},
		{"Arity", bson.A{"$a"}, nil, 28667},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"v": bson.M{"$slice": tc.args}}}})
			var rows []bson.M
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.ServerError
				require.ErrorAs(t, err, &ce)
				require.True(t, ce.HasErrorCode(tc.code), "%v", err)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Contains(t, rows[0], "v")
			require.Equal(t, tc.want, rows[0]["v"])
		})
	}
}

func TestAggregateArrayToObjectPairs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	pair := bson.A{"x", 1}
	obj := bson.D{{"v", 2}, {"k", "y"}}
	for _, tc := range []struct {
		name  string
		input any
		want  any
		code  int
	}{
		{"MixedArrays", bson.A{pair, obj}, nil, 40396},
		{"MixedObjects", bson.A{obj, pair}, nil, 40391},
		{"ArrayThenNull", bson.A{pair, nil}, nil, 40396},
		{"ObjectThenScalar", bson.A{obj, 1}, nil, 40391},
		{"BadFirst", bson.A{nil}, nil, 40398},
		{"ObjectLength", bson.A{bson.M{"k": "x"}}, nil, 40392},
		{"ExtraField", bson.A{bson.M{"k": "x", "v": 1, "extra": 2}}, nil, 40392},
		{"WrongFields", bson.A{bson.M{"x": 1, "y": 2}}, nil, 40393},
		{"ObjectKey", bson.A{bson.M{"k": nil, "v": 1}}, nil, 40394},
		{"ArrayKey", bson.A{bson.A{1, 2}}, nil, 40395},
		{"ArrayLength", bson.A{bson.A{"x"}}, nil, 40397},
		{"ArrayNUL", bson.A{bson.A{"a\x00b", 1}}, nil, 4940400},
		{"ObjectNUL", bson.A{bson.M{"k": "a\x00b", "v": 1}}, nil, 4940401},
		{"NotArray", "s", nil, 40386},
		{"Empty", bson.A{}, bson.D{}, 0},
		{"Null", nil, nil, 0},
		{"Duplicates", bson.A{pair, bson.A{"y", 2}, bson.A{"x", 3}}, bson.D{{"x", int32(3)}, {"y", int32(2)}}, 0},
		{"ReversedFields", bson.A{obj, bson.M{"k": "y", "v": nil}}, bson.D{{"y", nil}}, 0},
		{"LiteralKeys", bson.A{bson.A{"", 1}, bson.A{"a.b", 2}, bson.A{"$key", 3}}, bson.D{{"", int32(1)}, {"a.b", int32(2)}, {"$key", int32(3)}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"_id": tc.name}
			run := func(input any, empty bool) {
				t.Helper()
				pipeline := bson.A{bson.M{"$match": filter}, bson.M{"$project": bson.M{"_id": 0, "result": bson.M{"$arrayToObject": input}}}}
				cur, err := c.Aggregate(ctx, pipeline)
				var rows []bson.D
				if err == nil {
					err = cur.All(ctx, &rows)
				}
				if tc.code != 0 {
					var ce mongo.ServerError
					require.ErrorAs(t, err, &ce)
					require.True(t, ce.HasErrorCode(tc.code), "%v", err)
					return
				}
				require.NoError(t, err)
				if empty {
					require.Empty(t, rows)
					return
				}
				require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
			}
			literal := bson.M{"$literal": tc.input}
			run(literal, true)
			_, err := c.InsertOne(ctx, bson.M{"_id": tc.name, "pairs": tc.input})
			require.NoError(t, err)
			run("$pairs", false)
			if tc.code == 0 {
				run(literal, false)
			}
		})
	}
}

func TestAggregateSetDifferenceOperands(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	left := bson.A{"Z", int64(3), "z", int32(1), float64(3), bson.A{"A"}, "b", "Z"}
	right := bson.A{int64(1), bson.A{"a"}}
	_, err := c.InsertOne(ctx, bson.M{"left": left, "right": right, "n": nil, "scalar": 1, "zero": 0})
	require.NoError(t, err)
	bad := bson.M{"$divide": bson.A{1, "$zero"}}
	want := bson.A{"Z", int64(3), "z", bson.A{"A"}, "b"}
	for _, tc := range []struct {
		name              string
		left, right, want any
		code              int
		locale            bool
	}{
		{"Prepared", "$left", right, want, 0, false},
		{"PreparedCollated", "$left", right, bson.A{"Z", int64(3), "b"}, 0, true},
		{"PreparedEmpty", "$left", bson.A{}, bson.A{"Z", int64(3), "z", int32(1), bson.A{"A"}, "b"}, 0, false},
		{"PreparedNullLeft", "$n", right, nil, 0, false},
		{"PreparedBadLeft", "$scalar", right, nil, 17048, false},
		{"InvalidConstantAfterNull", "$n", 1, nil, 0, false},
		{"InvalidConstantAfterError", bad, 1, nil, 2, false},
		{"Dynamic", "$left", "$right", want, 0, false},
		{"Constant", left, right, want, 0, false},
		{"Collated", "$left", "$right", bson.A{"Z", int64(3), "b"}, 0, true},
		{"EmptyRight", bson.A{3, 1, 2, 1}, bson.A{}, bson.A{int32(3), int32(1), int32(2)}, 0, false},
		{"EmptyLeft", bson.A{}, "$right", bson.A{}, 0, false},
		{"NullSecond", "$scalar", "$n", nil, 0, false},
		{"MissingSecond", 1, "$absent", nil, 0, false},
		{"ConstantNull", 1, nil, nil, 0, false},
		{"NullFirst", "$n", "$scalar", nil, 0, false},
		{"ValidateLeft", "$scalar", "$right", nil, 17048, false},
		{"ValidateRight", "$left", "$scalar", nil, 17049, false},
		{"EvaluateAfterNull", "$n", bad, nil, 2, false},
		{"EvaluateAfterInvalid", "$scalar", bad, nil, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Aggregate()
			if tc.locale {
				opts.SetCollation(&options.Collation{Locale: "en", Strength: 2})
			}
			expr := bson.M{"$setDifference": bson.A{tc.left, tc.right}}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"_id": 0, "v": expr}}}, opts)
			var rows []bson.M
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.ServerError
				require.ErrorAs(t, err, &ce)
				require.True(t, ce.HasErrorCode(tc.code), "%v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"v": tc.want}}, rows)
		})
	}
}

func TestAggregateSetOperandFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"a": bson.A{1}, "s": 1, "n": nil, "z": 0})
	require.NoError(t, err)
	bad := bson.M{"$divide": bson.A{1, "$z"}}
	for _, op := range []string{"$setIntersection", "$setUnion"} {
		invalid := 17047
		if op == "$setUnion" {
			invalid = 17043
		}
		nested := func(v any) bson.M { return bson.M{op: bson.A{"$a", v}} }
		for _, tc := range []struct {
			name  string
			args  bson.A
			want  any
			code  int
			early bool
		}{
			{"DynamicNull", bson.A{1, "$n"}, nil, 0, false},
			{"DynamicScalar", bson.A{nil, "$s"}, nil, invalid, false},
			{"ExpressionFirst", bson.A{nil, bad}, nil, 2, false},
			{"DynamicOrder", bson.A{"$n", bad}, nil, 0, false},
			{"InvalidConstants", bson.A{1, "$a", bson.A{}}, nil, invalid, true},
			{"ConstantsBeforeNull", bson.A{1, "$n", nil}, nil, invalid, true},
			{"NullBeforeInvalid", bson.A{nil, "$a", 1}, nil, 0, false},
			{"NestedNull", bson.A{nested(nil), bad}, nil, 2, false},
			{"NestedScalar", bson.A{nested(1), "$n"}, nil, 0, false},
			{"NestedConstants", bson.A{"$n", nested(1), bson.A{}}, nil, invalid, true},
			{"CombinedNumericTypes", bson.A{bson.A{int64(1)}, "$a", bson.A{float64(1)}}, bson.A{int32(1)}, 0, false},
			{"RepeatedDynamic", bson.A{"$a", bson.A{int64(1), float64(1)}, "$a"}, bson.A{int32(1)}, 0, false},
			{"DynamicNumericType", bson.A{bson.A{int64(1)}, "$a"}, bson.A{int32(1)}, 0, false},
			{"AllConstant", bson.A{bson.A{int64(1)}, bson.A{1}}, bson.A{int64(1)}, 0, false},
			{"Empty", bson.A{}, bson.A{}, 0, false},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				for _, empty := range []bool{true, false} {
					pipeline := bson.A{}
					if empty {
						pipeline = append(pipeline, bson.M{"$match": bson.M{"s": 2}})
					}
					pipeline = append(pipeline, bson.M{"$project": bson.M{"_id": 0, "v": bson.M{op: tc.args}}})
					cur, err := c.Aggregate(ctx, pipeline)
					var rows []bson.M
					if err == nil {
						err = cur.All(ctx, &rows)
					}
					if tc.code != 0 && (!empty || tc.early) {
						var ce mongo.ServerError
						require.ErrorAs(t, err, &ce, "empty=%v", empty)
						require.True(t, ce.HasErrorCode(tc.code), "%v", err)
						continue
					}
					require.NoError(t, err, "empty=%v", empty)
					if empty {
						require.Empty(t, rows)
					} else {
						require.Equal(t, []bson.M{{"v": tc.want}}, rows)
					}
				}
			})
		}
	}
}

func TestAggregateConcatFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"a": bson.A{1}, "s": "x", "n": nil})
	require.NoError(t, err)
	for _, op := range []string{"$concat", "$concatArrays"} {
		field := "$s"
		var part, emptyValue, ordered any = "A", "", "xAAx"
		invalid := 16702
		if op == "$concatArrays" {
			field = "$a"
			part, emptyValue, ordered = bson.A{2}, bson.A{}, bson.A{int32(1), int32(2), int32(2), int32(1)}
			invalid = 28664
		}
		nested := func(args ...any) bson.M { return bson.M{op: append(bson.A{}, args...)} }
		for _, tc := range []struct {
			name  string
			args  bson.A
			want  any
			code  int
			early bool
		}{
			{"Empty", bson.A{}, emptyValue, 0, false},
			{"Ordered", bson.A{field, part, part, field}, ordered, 0, false},
			{"Nested", bson.A{nested(field, part), nested(part, field)}, ordered, 0, false},
			{"Separated", bson.A{1, field, part}, nil, invalid, false},
			{"SingleInvalid", bson.A{field, 1}, nil, invalid, false},
			{"Prefix", bson.A{1, part, field}, nil, invalid, true},
			{"Suffix", bson.A{field, 1, part}, nil, invalid, true},
			{"Middle", bson.A{field, part, 1, field}, nil, invalid, true},
			{"AdjacentNull", bson.A{field, nil, 1}, nil, 0, false},
			{"InvalidBeforeNull", bson.A{1, nil, field}, nil, invalid, true},
			{"DynamicNull", bson.A{"$n", 1, part}, nil, invalid, true},
			{"NestedPrefix", bson.A{1, nested(part, field)}, nil, invalid, true},
			{"NestedSuffix", bson.A{nested(field, 1), part}, nil, invalid, true},
			{"NestedEmpty", bson.A{field, nested(), 1}, nil, invalid, true},
			{"NestedValidation", bson.A{nil, nested(1, part, field)}, nil, invalid, true},
			{"NestedShortCircuit", bson.A{nil, nested(1, field)}, nil, 0, false},
			{"ChildErrorFirst", bson.A{1, part, field, bson.M{"$divide": bson.A{1, 0}}}, nil, 2, true},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				for _, empty := range []bool{true, false} {
					pipeline := bson.A{}
					if empty {
						pipeline = append(pipeline, bson.M{"$match": bson.M{"s": "absent"}})
					}
					pipeline = append(pipeline, bson.M{"$project": bson.M{"_id": 0, "v": bson.M{op: tc.args}}})
					cur, err := c.Aggregate(ctx, pipeline)
					var rows []bson.M
					if err == nil {
						err = cur.All(ctx, &rows)
					}
					if tc.code != 0 && (!empty || tc.early) {
						var ce mongo.ServerError
						require.ErrorAs(t, err, &ce, "empty=%v", empty)
						require.True(t, ce.HasErrorCode(tc.code), "%v", err)
						continue
					}
					require.NoError(t, err, "empty=%v", empty)
					if empty {
						require.Empty(t, rows)
					} else {
						require.Equal(t, []bson.M{{"v": tc.want}}, rows)
					}
				}
			})
		}
	}
}

// TestAggregateSummaryFolding distinguishes multi-operand summaries from
// single-operand expressions that traverse one level of an array.
func TestAggregateSummaryFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"v": 3, "l": int64(3), "a": bson.A{5, 6}, "b": bson.A{bson.A{5, 6}, bson.A{1, 2}}, "h": 1e20, "neg": -1e20, "one": 1})
	require.NoError(t, err)
	for _, op := range []string{"$min", "$max", "$sum"} {
		nested := func(args ...any) bson.M { return bson.M{op: args} }
		for _, tc := range []struct {
			name                  string
			args                  bson.A
			minimum, maximum, sum any
		}{
			{"ConstantTie", bson.A{int64(3), "$v"}, int32(3), int32(3), int64(6)},
			{"NestedTie", bson.A{nested(int64(3), "$v"), "$l"}, int32(3), int32(3), int64(9)},
			{"DynamicTie", bson.A{"$l", "$v"}, int64(3), int64(3), int64(6)},
			{"ArrayChild", bson.A{nested("$a"), "$v"}, int32(3), int32(6), int32(14)},
			{"Shorthand", bson.A{bson.M{op: "$a"}, "$v"}, int32(3), int32(6), int32(14)},
			{"ArrayParent", bson.A{nested("$a", nil)}, int32(5), int32(6), int32(0)},
			{"TwoLevels", bson.A{nested("$b")}, int32(1), int32(6), int32(0)},
			{"WholeArrays", bson.A{nested("$b"), nil}, bson.A{int32(1), int32(2)}, bson.A{int32(5), int32(6)}, int32(0)},
			{"ArrayConstants", bson.A{"$v", bson.A{1, 2}, bson.A{3, 4}}, int32(3), bson.A{int32(3), int32(4)}, int32(3)},
			{"GroupConstants", bson.A{"$h", 1, -1e20}, -1e20, 1e20, 0.0},
			{"MoveConstant", bson.A{"$h", 1, "$neg"}, -1e20, 1e20, 1.0},
			{"Flatten", bson.A{nested("$h", 1), "$neg"}, -1e20, 1e20, 1.0},
			{"KeepFieldOrder", bson.A{"$h", "$one", "$neg"}, -1e20, 1e20, 0.0},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"_id": 0, "answer": bson.M{op: tc.args}}}})
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cur.All(ctx, &rows))
				want := map[string]any{"$min": tc.minimum, "$max": tc.maximum, "$sum": tc.sum}[op]
				require.Equal(t, []bson.M{{"answer": want}}, rows)
			})
		}
	}
}
