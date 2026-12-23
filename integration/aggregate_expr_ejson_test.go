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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprEJSON(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("Extended JSON expressions require MongoDB 8.3")
	}
	id := int32(7)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", id}, {"relaxed", false}, {"fallback", "invalid"}})
	require.NoError(t, err)

	evaluate := func(t *testing.T, expression bson.D) (bson.D, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
			bson.D{{"$project", bson.D{{"_id", 0}, {"result", expression}}}},
		})
		if err != nil {
			return nil, err
		}
		var docs []bson.D
		if err := cursor.All(ctx, &docs); err != nil {
			return nil, err
		}
		require.Len(t, docs, 1)
		return docs[0], nil
	}
	literal := func(value any) bson.D { return bson.D{{"$literal", value}} }

	decimal, err := primitive.ParseDecimal128("1.2340")
	require.NoError(t, err)
	oid := primitive.ObjectID{1, 2, 3}
	uuid := primitive.Binary{Subtype: 4, Data: []byte{1, 2, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}}
	date := primitive.DateTime(1609459200120)
	pointer := bson.D{{"$dbPointer", bson.D{{"$ref", "db.items"}, {"$id", bson.D{{"$oid", oid.Hex()}}}}}}
	for _, tc := range []struct {
		name                      string
		value, canonical, relaxed any
	}{
		{"Int", int32(42), bson.D{{"$numberInt", "42"}}, int32(42)},
		{"Long", int64(42), bson.D{{"$numberLong", "42"}}, int64(42)},
		{"Double", 42.5, bson.D{{"$numberDouble", "42.5"}}, 42.5},
		{"IntegralDouble", 1.0, bson.D{{"$numberDouble", "1"}}, 1.0},
		{"MediumDouble", 1e12, bson.D{{"$numberDouble", "1000000000000"}}, 1e12},
		{"FractionDouble", 1e-5, bson.D{{"$numberDouble", "1e-05"}}, 1e-5},
		{"LargeDouble", 1e30, bson.D{{"$numberDouble", "1e+30"}}, 1e30},
		{"Infinity", math.Inf(-1), bson.D{{"$numberDouble", "-Infinity"}}, bson.D{{"$numberDouble", "-Infinity"}}},
		{"Decimal", decimal, bson.D{{"$numberDecimal", "1.2340"}}, bson.D{{"$numberDecimal", "1.2340"}}},
		{"Date", date, bson.D{{"$date", bson.D{{"$numberLong", "1609459200120"}}}}, bson.D{{"$date", "2021-01-01T00:00:00.120Z"}}},
		{"BeforeEpoch", primitive.DateTime(-1), bson.D{{"$date", bson.D{{"$numberLong", "-1"}}}}, bson.D{{"$date", bson.D{{"$numberLong", "-1"}}}}},
		{"Epoch", primitive.DateTime(0), bson.D{{"$date", bson.D{{"$numberLong", "0"}}}}, bson.D{{"$date", "1970-01-01T00:00:00.000Z"}}},
		{"ObjectID", oid, bson.D{{"$oid", oid.Hex()}}, bson.D{{"$oid", oid.Hex()}}},
		{"UUID", uuid, bson.D{{"$uuid", "01020300-0000-0000-0000-000000000000"}}, bson.D{{"$uuid", "01020300-0000-0000-0000-000000000000"}}},
		{"Binary", primitive.Binary{Subtype: 0, Data: []byte{1, 2}}, bson.D{{"$binary", bson.D{{"base64", "AQI="}, {"subType", "0"}}}}, bson.D{{"$binary", bson.D{{"base64", "AQI="}, {"subType", "0"}}}}},
		{"Timestamp", primitive.Timestamp{T: 4000000000, I: 7}, bson.D{{"$timestamp", bson.D{{"t", int64(4000000000)}, {"i", int64(7)}}}}, bson.D{{"$timestamp", bson.D{{"t", int64(4000000000)}, {"i", int64(7)}}}}},
		{"Regex", primitive.Regex{Pattern: "a+", Options: "im"}, bson.D{{"$regularExpression", bson.D{{"pattern", "a+"}, {"options", "im"}}}}, bson.D{{"$regularExpression", bson.D{{"pattern", "a+"}, {"options", "im"}}}}},
		{"Nested", bson.D{{"a", bson.A{int32(1), true, nil}}}, bson.D{{"a", bson.A{bson.D{{"$numberInt", "1"}}, true, nil}}}, bson.D{{"a", bson.A{int32(1), true, nil}}}},
		{"EmptyKey", bson.D{{"", "value"}}, bson.D{{"", "value"}}, bson.D{{"", "value"}}},
		{"DBPointer", primitive.DBPointer{DB: "db.items", Pointer: oid}, pointer, pointer},
		{"CodeWithScope", primitive.CodeWithScope{Code: "return amount", Scope: bson.D{{"amount", int32(7)}}},
			bson.D{{"$code", "return amount"}, {"$scope", bson.D{{"amount", bson.D{{"$numberInt", "7"}}}}}},
			bson.D{{"$code", "return amount"}, {"$scope", bson.D{{"amount", int32(7)}}}}},
		{"Code", primitive.JavaScript("return 1"), bson.D{{"$code", "return 1"}}, bson.D{{"$code", "return 1"}}},
		{"Symbol", primitive.Symbol("name"), bson.D{{"$symbol", "name"}}, bson.D{{"$symbol", "name"}}},
		{"MinKey", primitive.MinKey{}, bson.D{{"$minKey", int32(1)}}, bson.D{{"$minKey", int32(1)}}},
		{"MaxKey", primitive.MaxKey{}, bson.D{{"$maxKey", int32(1)}}, bson.D{{"$maxKey", int32(1)}}},
		{"NestedUndefined", bson.A{primitive.Undefined{}}, bson.A{bson.D{{"$undefined", true}}}, bson.A{bson.D{{"$undefined", true}}}},
		{"Null", nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canonical, err := evaluate(t, bson.D{{"$serializeEJSON", bson.D{{"input", literal(tc.value)}, {"relaxed", "$relaxed"}}}})
			require.NoError(t, err)
			require.Equal(t, bson.D{{"result", tc.canonical}}, canonical)
			relaxed, err := evaluate(t, bson.D{{"$serializeEJSON", bson.D{{"input", literal(tc.value)}}}})
			require.NoError(t, err)
			require.Equal(t, bson.D{{"result", tc.relaxed}}, relaxed)
			for _, encoded := range []any{tc.canonical, tc.relaxed} {
				deserialized, err := evaluate(t, bson.D{{"$deserializeEJSON", bson.D{{"input", literal(encoded)}}}})
				require.NoError(t, err)
				require.Equal(t, bson.D{{"result", tc.value}}, deserialized)
			}
		})
	}

	for _, tc := range []struct {
		name       string
		expression bson.D
		want       bson.D
		code       int32
	}{
		{name: "MalformedDBPointer", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$dbPointer", bson.D{{"$ref", "db.items"}, {"$id", bson.D{{"$oid", "bad"}}}}}})}}}}, code: 241},
		{name: "MalformedScope", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$code", "return 1"}, {"$scope", 7}})}}}}, code: 241},
		{name: "MalformedSymbol", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$symbol", 7}})}}}}, code: 241},
		{name: "MalformedUndefined", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$undefined", false}})}}}}, code: 241},
		{name: "Missing", expression: bson.D{{"$serializeEJSON", bson.D{{"input", "$absent"}}}}, want: bson.D{{"result", nil}}},
		{name: "MalformedWrapper", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$oid", "bad"}})}}}}, code: 241},
		{name: "MisplacedWrapper", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"a", 1}, {"$numberInt", "1"}})}}}}, code: 241},
		{name: "BareDateNumber", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$date", int64(1)}})}}}}, code: 241},
		{name: "OctalNumber", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$numberInt", "010"}})}}}}, want: bson.D{{"result", int32(8)}}},
		{name: "InvalidNumberSeparator", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$numberInt", "1_0"}})}}}}, code: 241},
		{name: "HexDouble", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$numberDouble", "0x1p0"}})}}}}, want: bson.D{{"result", 1.0}}},
		{name: "RawBSON", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", oid}}}}, code: 241},
		{name: "Fallback", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", literal(bson.D{{"$numberInt", "bad"}})}, {"onError", "$fallback"}}}}, want: bson.D{{"result", "invalid"}}},
		{name: "MissingFallback", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", oid}, {"onError", "$absent"}}}}, want: bson.D{}},
		{name: "RelaxedType", expression: bson.D{{"$serializeEJSON", bson.D{{"input", "$absent"}, {"relaxed", nil}, {"onError", "unused"}}}}, code: 2},
		{name: "MissingInput", expression: bson.D{{"$serializeEJSON", bson.D{}}}, code: 9},
		{name: "ExtraOption", expression: bson.D{{"$deserializeEJSON", bson.D{{"input", nil}, {"relaxed", false}}}}, code: 9},
		{name: "RawArray", expression: bson.D{{"$serializeEJSON", bson.A{bson.D{{"input", true}}}}}, code: 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			actual, err := evaluate(t, tc.expression)
			if tc.code != 0 {
				var commandError mongo.CommandError
				require.ErrorAs(t, err, &commandError)
				require.Equal(t, tc.code, commandError.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, actual)
		})
	}

	oversized := bson.D{{"$map", bson.D{
		{"input", bson.D{{"$range", bson.A{0, 100}}}},
		{"in", literal(primitive.Binary{Data: make([]byte, 128*1024)})},
	}}}
	fallback, err := evaluate(t, bson.D{{"$serializeEJSON", bson.D{{"input", oversized}, {"onError", "$fallback"}}}})
	require.NoError(t, err)
	require.Equal(t, bson.D{{"result", "invalid"}}, fallback)

	wrapper := bson.D{{"$numberLong", "7"}}
	_, err = collection.UpdateOne(ctx, bson.D{{"_id", id}}, mongo.Pipeline{
		bson.D{{"$set", bson.D{{"number", bson.D{{"$deserializeEJSON", bson.D{{"input", literal(wrapper)}}}}}}}},
	})
	require.NoError(t, err)
	var stored bson.M
	require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", id}}).Decode(&stored))
	require.Equal(t, int64(7), stored["number"])
}

// TestBSONMinMaxKey specifies the wire round trip and ordering needed by the native backend.
func TestBSONMinMaxKey(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	low, high := primitive.MinKey{}, primitive.MaxKey{}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "high"}, {"value", high}},
		bson.D{{"_id", "number"}, {"value", int32(7)}},
		bson.D{{"_id", "low"}, {"value", low}},
	})
	require.NoError(t, err)
	for _, test := range []struct {
		queryType any
		id        string
	}{{"minKey", "low"}, {int32(127), "high"}} {
		var row bson.M
		require.NoError(t, collection.FindOne(ctx, bson.D{{"value", bson.D{{"$type", test.queryType}}}}).Decode(&row))
		require.Equal(t, test.id, row["_id"])
	}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$sort", bson.D{{"value", 1}}}},
		bson.D{{"$project", bson.D{{"_id", 1}, {"value", 1}, {"type", bson.D{{"$type", "$value"}}}}}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{
		{"_id": "low", "value": low, "type": "minKey"},
		{"_id": "number", "value": int32(7), "type": "int"},
		{"_id": "high", "value": high, "type": "maxKey"},
	}, rows)
}

func TestBSONMinMaxKeyStringConversion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"value", primitive.MinKey{}}},
		bson.D{{"value", primitive.MaxKey{}}},
	})
	require.NoError(t, err)
	fallback := bson.D{{"$convert", bson.D{{"input", "$value"}, {"to", "string"}, {"onError", "unsupported"}}}}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$project", bson.D{{"_id", 0}, {"result", fallback}}}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"result": "unsupported"}, {"result": "unsupported"}}, rows)

	_, err = collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$project", bson.D{{"result", bson.D{{"$toString", "$value"}}}}}},
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 241, commandErr.Code)
}

// TestBSONUndefined verifies that deprecated undefined values survive storage
// and remain distinct from BSON null.
func TestBSONUndefined(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	undefined := primitive.Undefined{}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", nil}},
		bson.D{{"_id", 2}, {"value", undefined}, {"nested", bson.A{undefined}}},
	})
	require.NoError(t, err)

	var stored bson.D
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", bson.D{{"$type", "undefined"}}}}).Decode(&stored))
	require.Equal(t, bson.D{{"_id", int32(2)}, {"value", undefined}, {"nested", bson.A{undefined}}}, stored)

	count, err := collection.CountDocuments(ctx, bson.D{{"value", nil}})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.D{{"$sort", bson.D{{"value", 1}}}},
		bson.D{{"$project", bson.D{
			{"kind", bson.D{{"$type", "$value"}}},
			{"value", bson.D{{"$ifNull", bson.A{"$value", "fallback"}}}},
		}}},
	})
	require.NoError(t, err)
	var rows []bson.D
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.D{
		{{"_id", int32(2)}, {"kind", "undefined"}, {"value", "fallback"}},
		{{"_id", int32(1)}, {"kind", "null"}, {"value", "fallback"}},
	}, rows)
}

func TestBSONUndefinedAggregation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"value", primitive.Undefined{}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		expr bson.D
		want any
	}{
		{"BinarySize", bson.D{{"$binarySize", "$value"}}, nil},
		{"BinarySizeConstant", bson.D{{"$binarySize", primitive.Undefined{}}}, nil},
		{"ObjectToArray", bson.D{{"$objectToArray", "$value"}}, nil},
		{"ObjectToArrayConstant", bson.D{{"$objectToArray", primitive.Undefined{}}}, nil},
		{"ObjectValue", bson.D{{"$objectToArray", bson.D{{"key", "$value"}}}}, bson.A{bson.D{{"k", "key"}, {"v", primitive.Undefined{}}}}},
		{"AllUndefined", bson.D{{"$allElementsTrue", bson.A{bson.A{true, "$value"}}}}, false},
		{"AnyUndefined", bson.D{{"$anyElementTrue", bson.A{bson.A{false, "$value"}}}}, false},
		{"NestedUndefined", bson.D{{"$allElementsTrue", bson.A{bson.A{bson.A{"$value"}}}}}, true},
		{"Map", bson.D{{"$map", bson.M{"input": "$value", "in": "$$this"}}}, nil},
		{"MapLiteral", bson.D{{"$map", bson.M{"input": primitive.Undefined{}, "in": "$$this"}}}, nil},
		{"MapElement", bson.D{{"$map", bson.M{"input": bson.A{"$value"}, "in": "$$this"}}}, bson.A{primitive.Undefined{}}},
		{"Filter", bson.D{{"$filter", bson.M{"input": "$value", "cond": true}}}, nil},
		{"FilterLimit", bson.D{{"$filter", bson.M{"input": bson.A{1, 2}, "cond": true, "limit": "$value"}}}, bson.A{int32(1), int32(2)}},
		{"Reduce", bson.D{{"$reduce", bson.M{"input": "$value", "initialValue": 0, "in": "$$this"}}}, nil},
		{"ReduceInitial", bson.D{{"$reduce", bson.M{"input": bson.A{}, "initialValue": "$value", "in": "$$this"}}}, primitive.Undefined{}},
		{"Zip", bson.D{{"$zip", bson.M{"inputs": bson.A{"$value", bson.A{1}}}}}, nil},
		{"SortArray", bson.D{{"$sortArray", bson.M{"input": "$value", "sortBy": 1}}}, nil},
		{"Concat", bson.D{{"$concat", bson.A{"$value", "x"}}}, nil},
		{"ToUpper", bson.D{{"$toUpper", "$value"}}, ""},
		{"ToLower", bson.D{{"$toLower", "$value"}}, ""},
		{"Split", bson.D{{"$split", bson.A{"abc", "$value"}}}, nil},
		{"TsSecond", bson.D{{"$tsSecond", "$value"}}, nil},
		{"TsIncrement", bson.D{{"$tsIncrement", "$value"}}, nil},
		{"RegexInput", bson.D{{"$regexMatch", bson.D{{"input", "$value"}, {"regex", "a"}}}}, false},
		{"RegexPattern", bson.D{{"$regexFind", bson.D{{"input", "a"}, {"regex", "$value"}}}}, nil},
		{"RegexOptions", bson.D{{"$regexMatch", bson.D{{"input", "a"}, {"regex", "a"}, {"options", "$value"}}}}, true},
		{"BsonSize", bson.D{{"$bsonSize", "$value"}}, nil},
		{"MergeObjects", bson.D{{"$mergeObjects", bson.A{"$value", bson.D{{"a", int32(1)}}}}}, bson.D{{"a", int32(1)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", tc.expr}}}},
			})
			require.NoError(t, err)
			var rows []bson.D
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
		})
	}
	for _, tc := range []struct {
		name string
		code int32
	}{
		{"$allElementsTrue", 17040}, {"$anyElementTrue", 17041}, {"$objectToArray", 40390},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, arg := range []any{1, "$value", "$missing", nil, primitive.Undefined{}} {
				if tc.name == "$objectToArray" && arg != 1 {
					continue
				}
				for _, empty := range []bool{false, true} {
					pipeline := bson.A{}
					if empty {
						pipeline = append(pipeline, bson.D{{"$match", bson.D{{"value", 1}}}})
					}
					pipeline = append(pipeline, bson.D{{"$project", bson.D{{"result", bson.D{{tc.name, bson.A{arg}}}}}}})
					cursor, err := collection.Aggregate(ctx, pipeline)
					if err == nil {
						var rows []bson.D
						err = cursor.All(ctx, &rows)
					}
					if _, dynamic := arg.(string); empty && dynamic {
						require.NoError(t, err)
						continue
					}
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce, "%v empty=%v", arg, empty)
					require.Equal(t, tc.code, ce.Code, ce.Message)
				}
			}
		})
	}

}

func TestMatchUndefinedOperands(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	u := primitive.Undefined{}
	for _, tc := range []struct {
		name  string
		query bson.D
		code  int32
	}{
		{"ImplicitEq", bson.D{{"a", u}}, 2},
		{"Eq", bson.D{{"a", bson.D{{"$eq", u}}}}, 2},
		{"Ne", bson.D{{"a", bson.D{{"$ne", u}}}}, 2},
		{"Lt", bson.D{{"a", bson.D{{"$lt", u}}}}, 2},
		{"Lte", bson.D{{"a", bson.D{{"$lte", u}}}}, 2},
		{"Gt", bson.D{{"a", bson.D{{"$gt", u}}}}, 2},
		{"Gte", bson.D{{"a", bson.D{{"$gte", u}}}}, 2},
		{"In", bson.D{{"a", bson.D{{"$in", bson.A{1, u}}}}}, 2},
		{"Nin", bson.D{{"a", bson.D{{"$nin", bson.A{u}}}}}, 2},
		{"All", bson.D{{"a", bson.D{{"$all", bson.A{u}}}}}, 2},
		{"AllElemMatch", bson.D{{"a", bson.D{{"$all", bson.A{bson.D{{"$elemMatch", bson.D{{"b", u}}}}}}}}}, 2},
		{"Not", bson.D{{"a", bson.D{{"$not", bson.D{{"$eq", u}}}}}}, 2},
		{"ElemMatchValue", bson.D{{"a", bson.D{{"$elemMatch", bson.D{{"$eq", u}}}}}}, 2},
		{"ElemMatchDocument", bson.D{{"a", bson.D{{"$elemMatch", bson.D{{"b", u}}}}}}, 2},
		{"LogicalBranch", bson.D{{"$or", bson.A{bson.D{{"a", 1}}, bson.D{{"b", u}}}}}, 2},
		{"NestedLiteralDocument", bson.D{{"a", bson.D{{"b", u}}}}, 0},
		{"NestedLiteralArray", bson.D{{"a", bson.A{u}}}, 0},
		{"InNestedLiteral", bson.D{{"a", bson.D{{"$in", bson.A{bson.D{{"b", u}}}}}}}, 0},
		{"Expression", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$a", u}}}}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(cursor *mongo.Cursor, err error) {
				t.Helper()
				if err == nil {
					var rows []bson.D
					err = cursor.All(ctx, &rows)
					require.Empty(t, rows)
				}
				if tc.code == 0 {
					require.NoError(t, err)
					return
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			}
			check(collection.Find(ctx, tc.query))
			check(collection.Aggregate(ctx, bson.A{bson.D{{"$match", tc.query}}}))
		})
	}
}

func TestBSONSymbol(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	symbol := primitive.Symbol("name")
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "symbol"}, {"value", symbol}, {"array", bson.A{symbol}}},
		bson.D{{"_id", "string"}, {"value", "name"}},
	})
	require.NoError(t, err)
	var row bson.M
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", bson.D{{"$type", "symbol"}}}}).Decode(&row))
	require.Equal(t, bson.M{"_id": "symbol", "value": symbol, "array": bson.A{symbol}}, row)
	count, err := collection.CountDocuments(ctx, bson.D{{"value", "name"}})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
}

func TestBSONCode(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	code := primitive.JavaScript("return 1")
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "code"}, {"value", code}, {"array", bson.A{code}}},
		bson.D{{"_id", "string"}, {"value", string(code)}},
	})
	require.NoError(t, err)
	var row bson.M
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", bson.D{{"$type", "javascript"}}}}).Decode(&row))
	require.Equal(t, bson.M{"_id": "code", "value": code, "array": bson.A{code}}, row)
	count, err := collection.CountDocuments(ctx, bson.D{{"value", string(code)}})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func TestBSONCodeWithScope(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	scoped := primitive.CodeWithScope{
		Code:  "return amount",
		Scope: bson.D{{"amount", int32(7)}, {"nested", bson.A{primitive.MinKey{}}}},
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"value", scoped}, {"nested", bson.A{scoped}}})
	require.NoError(t, err)
	var result bson.D
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", scoped}}).Decode(&result))
	require.Equal(t, bson.D{{"_id", int32(1)}, {"value", scoped}, {"nested", bson.A{scoped}}}, result)
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", bson.D{{"$type", "javascriptWithScope"}}}}).Decode(&result))
	require.Equal(t, scoped, result[1].Value)

	// Comparisons of scoped code must use BSON semantics even when the
	// storage planner has no native predicate for the type.
	_, err = collection.InsertOne(ctx, bson.D{{"_id", 2}, {"value", scoped.Code}})
	require.NoError(t, err)
	for _, filter := range []any{scoped, bson.D{{"$eq", scoped}}, bson.D{{"$in", bson.A{scoped}}}} {
		count, err := collection.CountDocuments(ctx, bson.D{{"value", filter}})
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
	}
	var different bson.D
	require.NoError(t, collection.FindOne(ctx, bson.D{{"value", bson.D{{"$ne", scoped}}}}).Decode(&different))
	require.Equal(t, bson.D{{"_id", int32(2)}, {"value", scoped.Code}}, different)
}

func TestBSONDBPointer(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	short := primitive.DBPointer{DB: "z", Pointer: primitive.ObjectID{1, 2, 3}}
	long := primitive.DBPointer{DB: "aa", Pointer: primitive.ObjectID{1, 2, 3}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "long"}, {"value", long}},
		bson.D{{"_id", "short"}, {"value", short}},
		bson.D{{"_id", "id"}, {"value", short.Pointer}},
	})
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$match", bson.D{{"value", bson.D{{"$type", "dbPointer"}}}}}},
		bson.D{{"$sort", bson.D{{"value", 1}}}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"_id": "short", "value": short}, {"_id": "long", "value": long}}, rows)
}

func TestBSONSymbolAggregationEquality(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	symbol := primitive.Symbol("name")
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"value", symbol}},
		bson.D{{"value", "name"}},
		bson.D{{"value", primitive.JavaScript("name")}},
	})
	require.NoError(t, err)

	groups, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$group", bson.D{{"_id", "$value"}, {"count", bson.D{{"$sum", 1}}}}}},
		bson.D{{"$sort", bson.D{{"count", -1}}}},
	})
	require.NoError(t, err)
	var rows []struct {
		Count int `bson:"count"`
	}
	require.NoError(t, groups.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.Equal(t, 2, rows[0].Count)
	require.Equal(t, 1, rows[1].Count)

	values := bson.D{{"$literal", bson.A{symbol, "name", primitive.JavaScript("name")}}}
	unique := bson.D{{"$setUnion", bson.A{values, bson.A{}}}}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$limit", 1}},
		bson.D{{"$project", bson.D{{"count", bson.D{{"$size", unique}}}}}},
	})
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, 2, rows[0].Count)
}

func TestBSONLegacyStringConversion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"symbol", primitive.Symbol("text")},
		{"code", primitive.JavaScript("return 1")},
		{"scoped", primitive.CodeWithScope{Code: "return n", Scope: bson.D{{"n", 1}}}},
		{"pointer", primitive.DBPointer{DB: "db.items", Pointer: primitive.ObjectID{1}}},
	})
	require.NoError(t, err)
	for _, key := range []string{"symbol", "code", "scoped", "pointer"} {
		t.Run(key, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$project", bson.D{{"result", bson.D{{"$toString", "$" + key}}}}}},
			})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 241, commandErr.Code)

			fallback := bson.D{{"$convert", bson.D{{"input", "$" + key}, {"to", "string"}, {"onError", "unsupported"}}}}
			cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", fallback}}}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"result": "unsupported"}}, rows)
		})
	}
}

func TestBSONSymbolConversion(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	symbol := primitive.Symbol("AbC")
	scaled, err := primitive.ParseDecimal128("1.2300")
	require.NoError(t, err)
	_, err = coll.InsertOne(ctx, bson.D{{"s", symbol}})
	require.NoError(t, err)
	mongo9 := setup.IsMongoDB(t) && mongoVersionAtLeast(t, ctx, coll, 9, 0)
	for _, tc := range []struct {
		name string
		expr bson.D
		want any
		code int32
	}{
		{"Int", bson.D{{"$toInt", "$s"}}, nil, 241},
		{"Long", bson.D{{"$toLong", "$s"}}, nil, 241},
		{"Double", bson.D{{"$toDouble", "$s"}}, nil, 241},
		{"SymbolToDecimal", bson.D{{"$toDecimal", "$s"}}, nil, 241},
		{"Date", bson.D{{"$toDate", "$s"}}, nil, 241},
		{"ObjectID", bson.D{{"$toObjectId", "$s"}}, nil, 241},
		{"DateFromString", bson.D{{"$dateFromString", bson.M{"dateString": "$s"}}}, nil, 241},
		{"Trim", bson.D{{"$trim", bson.M{"input": "$s"}}}, nil, 50699},
		{"IndexBytes", bson.D{{"$indexOfBytes", bson.A{"$s", "b"}}}, nil, 40091},
		{"IndexCP", bson.D{{"$indexOfCP", bson.A{"$s", "b"}}}, nil, 40093},
		{"Split", bson.D{{"$split", bson.A{"$s", "b"}}}, nil, 40085},
		{"RegexMatch", bson.D{{"$regexMatch", bson.M{"input": "$s", "regex": "b"}}}, nil, 51104},
		{"RegexFind", bson.D{{"$regexFind", bson.M{"input": "$s", "regex": "b"}}}, nil, 51104},
		{"RegexFindAll", bson.D{{"$regexFindAll", bson.M{"input": "$s", "regex": "b"}}}, nil, 51104},
		{"ReplaceOne", bson.D{{"$replaceOne", bson.M{"input": "$s", "find": "b", "replacement": "B"}}}, nil, 51746},
		{"ReplaceAll", bson.D{{"$replaceAll", bson.M{"input": "$s", "find": "b", "replacement": "B"}}}, nil, 51746},
		{"GetField", bson.D{{"$getField", bson.M{"field": "$s", "input": "$$ROOT"}}}, nil, 3041704},
		{"SetField", bson.D{{"$setField", bson.M{"field": symbol, "input": "$$ROOT", "value": 2}}}, nil, 4161107},
		{"NumericSymbol", bson.D{{"$toInt", primitive.Symbol("123")}}, nil, 241},
		{"SymbolTarget", bson.D{{"$convert", bson.M{"input": "$s", "to": "symbol", "onError": "fallback"}}}, "fallback", 0},
		{"SymbolType", bson.D{{"$type", "$s"}}, "symbol", 0},
		{"SymbolNumber", bson.D{{"$isNumber", "$s"}}, false, 0},
		{"Upper", bson.D{{"$toUpper", "$s"}}, "ABC", 0},
		{"Lower", bson.D{{"$toLower", symbol}}, "abc", 0},
		{"Compare", bson.D{{"$strcasecmp", bson.A{"$s", "ABC"}}}, int32(0), 0},
		{"Substring", bson.D{{"$substrCP", bson.A{"$s", 1, 2}}}, "bC", 0},
		{"Bytes", bson.D{{"$substrBytes", bson.A{symbol, 0, 2}}}, "Ab", 0},
		{"String", bson.D{{"$toString", "$s"}}, nil, 241},
		{"Boolean", bson.D{{"$toBool", "$s"}}, true, 0},
		{"EmptyBoolean", bson.D{{"$toBool", primitive.Symbol("")}}, true, 0},
		{"Fallback", bson.D{{"$convert", bson.D{{"input", "$s"}, {"to", "string"}, {"onError", "fallback"}}}}, "fallback", 0},
		{"Concat", bson.D{{"$concat", bson.A{"$s", "!"}}}, nil, 16702},
		{"Length", bson.D{{"$strLenCP", "$s"}}, nil, 34471},
		{"BinarySize", bson.D{{"$binarySize", "$s"}}, nil, 51276},
		{"NullBeforeSymbol", bson.D{{"$concat", bson.A{"$missing", "$s"}}}, nil, 0},
		{"SymbolBeforeNull", bson.D{{"$concat", bson.A{"$s", nil}}}, nil, 16702},
		{"ConstantNullFirst", bson.D{{"$concat", bson.A{nil, symbol}}}, nil, 0},
		{"ScaledDecimal", bson.D{{"$substrCP", bson.A{scaled, 0, 10}}}, "1.2300", 0},
		{"Decimal", bson.D{{"$toUpper", primitive.NewDecimal128(0x3040000000000000, 123)}}, "123", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if mongo9 {
				switch tc.name {
				case "String", "Fallback":
					tc.want, tc.code = "AbC", 0
				case "ReplaceOne", "ReplaceAll":
					tc.code = 10503904
				}
			}
			cursor, err := coll.Aggregate(ctx, mongo.Pipeline{bson.D{{"$project", bson.D{{"_id", 0}, {"v", tc.expr}}}}})
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code, ce.Message)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"v", tc.want}}}, rows)
		})
	}
}

func TestAggregateExprEJSONFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("Extended JSON expressions require MongoDB 8.3")
	}
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	sqrt := bson.D{{"$sqrt", -1}}
	unknown := bson.D{{"$unknownExpression", 1}}
	for _, tc := range []struct {
		name, op string
		args     bson.D
		code     int32
	}{
		{"InputFirst", "$serializeEJSON", bson.D{{"onError", sqrt}, {"relaxed", sqrt}, {"input", divide}}, 2},
		{"RelaxedBeforeFallback", "$serializeEJSON", bson.D{{"onError", divide}, {"relaxed", sqrt}, {"input", "$x"}}, 28714},
		{"UnusedFallback", "$deserializeEJSON", bson.D{{"input", "$x"}, {"onError", divide}}, 2},
		{"DeserializeInputFirst", "$deserializeEJSON", bson.D{{"onError", sqrt}, {"input", divide}}, 2},
		{"InvalidExpressionFirst", "$serializeEJSON", bson.D{{"input", unknown}, {"extra", 1}}, 168},
		{"InvalidOptionFirst", "$deserializeEJSON", bson.D{{"extra", 1}, {"input", unknown}}, 9},
		{"DeferredRelaxed", "$serializeEJSON", bson.D{{"input", 1}, {"relaxed", 1}}, 0},
		{"DeferredConversion", "$deserializeEJSON", bson.D{{"input", bson.D{{"$literal", bson.D{{"$oid", "bad"}}}}}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkEmptyExpression(t, ctx, c, tc.op, tc.args, tc.code)
		})
	}
}

func TestBSONSentinelRanges(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	minKey, maxKey := primitive.MinKey{}, primitive.MaxKey{}
	docs := []any{bson.M{"_id": 0}}
	for i, v := range []any{nil, minKey, maxKey, bson.A{}, bson.A{minKey}, bson.A{maxKey}, "a", bson.A{1}, bson.D{}} {
		docs = append(docs, bson.M{"_id": i + 1, "v": v})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	for _, tc := range []struct {
		op    string
		bound any
		ids   []int
	}{
		{"$gt", minKey, []int{0, 1, 3, 4, 5, 6, 7, 8, 9}},
		{"$gte", minKey, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}},
		{"$lt", minKey, nil}, {"$lte", minKey, []int{2, 5}},
		{"$gt", maxKey, nil}, {"$gte", maxKey, []int{3, 6}},
		{"$lt", maxKey, []int{0, 1, 2, 4, 5, 6, 7, 8, 9}},
		{"$lte", maxKey, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}},
	} {
		t.Run(fmt.Sprintf("%s_%T", tc.op, tc.bound), func(t *testing.T) {
			cursor, err := c.Find(ctx, bson.M{"v": bson.M{tc.op: tc.bound}})
			require.NoError(t, err)
			var rows []struct {
				ID int `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []int
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestBSONUndefinedSeries(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	u := primitive.Undefined{}
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1, "v": 2}, bson.M{"_id": 2, "v": u}, bson.M{"_id": 3, "v": 6}})
	require.NoError(t, err)
	order := bson.M{"_id": 1}
	run := func(t *testing.T, stage string, spec any) []bson.M {
		t.Helper()
		cursor, err := c.Aggregate(ctx, mongo.Pipeline{{{"$sort", order}}, {{stage, spec}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	ordered := bson.A{int32(2), u, int32(6)}
	for _, tc := range []struct {
		name string
		want any
	}{
		{"$min", int32(2)}, {"$max", int32(6)}, {"$minN", bson.A{int32(2), int32(6)}}, {"$maxN", bson.A{int32(6), int32(2)}},
		{"$firstN", ordered}, {"$lastN", ordered}, {"$push", ordered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input any = "$v"
			switch tc.name {
			case "$minN", "$maxN", "$firstN", "$lastN":
				input = bson.M{"input": "$v", "n": 4}
			}
			expr := bson.M{tc.name: input}
			group := run(t, "$group", bson.M{"_id": nil, "r": expr})
			require.Len(t, group, 1)
			require.Equal(t, tc.want, group[0]["r"])
			window := run(t, "$setWindowFields", bson.M{"sortBy": order, "output": bson.M{"r": expr}})
			require.Len(t, window, 3)
			for _, row := range window {
				require.Equal(t, tc.want, row["r"])
			}
		})
	}
	for _, tc := range []struct {
		name, op string
		spec     bson.M
		want     any
	}{
		{"locf", "$locf", bson.M{"method": "locf"}, int32(2)},
		{"linear", "$linearFill", bson.M{"method": "linear"}, float64(4)},
		{"constant", "", bson.M{"value": 7}, int32(7)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := run(t, "$fill", bson.M{"sortBy": order, "output": bson.M{"v": tc.spec}})
			require.Len(t, rows, 3)
			require.Equal(t, tc.want, rows[1]["v"])
			if tc.op != "" {
				rows = run(t, "$setWindowFields", bson.M{"sortBy": order, "output": bson.M{"r": bson.M{tc.op: "$v"}}})
				require.Len(t, rows, 3)
				require.Equal(t, tc.want, rows[1]["r"])
			}
		})
	}
	t.Run("sliding extrema", func(t *testing.T) {
		for _, op := range []string{"$min", "$max", "$minN", "$maxN"} {
			var input any = "$v"
			var want any
			if op == "$minN" || op == "$maxN" {
				input = bson.M{"input": "$v", "n": 2}
				want = bson.A{}
			}
			expr := bson.M{op: input, "window": bson.M{"documents": bson.A{"current", "current"}}}
			rows := run(t, "$setWindowFields", bson.M{"sortBy": order, "output": bson.M{"r": expr}})
			require.Len(t, rows, 3)
			require.Contains(t, rows[1], "r", op)
			require.Equal(t, want, rows[1]["r"], op)
		}
	})
	t.Run("unwind", func(t *testing.T) {
		rows := run(t, "$unwind", "$v")
		require.Len(t, rows, 2)
		require.Equal(t, int32(6), rows[1]["v"])
		rows = run(t, "$unwind", bson.M{"path": "$v", "preserveNullAndEmptyArrays": true, "includeArrayIndex": "idx"})
		require.Len(t, rows, 3)
		require.Equal(t, u, rows[1]["v"])
		require.Contains(t, rows[1], "idx")
		require.Nil(t, rows[1]["idx"])
	})
}

func TestBSONLegacyCompositeStrings(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("Composite string conversions require MongoDB 8.3 or later")
	}
	values := bson.A{
		primitive.Symbol("x\"y"), primitive.JavaScript("a"), primitive.MinKey{}, primitive.MaxKey{}, primitive.Undefined{},
		primitive.DBPointer{DB: "test.a", Pointer: primitive.ObjectID{1}},
		primitive.CodeWithScope{Code: "abc", Scope: bson.D{{"v", 1}}},
		primitive.CodeWithScope{Code: "empty", Scope: bson.D{}},
		primitive.CodeWithScope{Code: "c", Scope: bson.D{{"x", "a\"b"}, {"y", bson.A{1, true}}, {"f", 1.23456789}, {"obj", bson.D{}}}},
		bson.D{{"label", primitive.Symbol("abc")}, {"other", primitive.Undefined{}}},
	}
	const want = `["x\"y","a","MinKey","MaxKey",null,"DBRef(\"test.a\", 010000000000000000000000)","CodeWScope(\"abc\", { v: 1 })","CodeWScope(\"empty\", {})","CodeWScope(\"c\", { x: \"a\"b\", y: [ 1, true ], f: 1.23456789, obj: {} })",{"label":"abc","other":null}]`
	_, err := c.InsertOne(ctx, bson.M{"v": values})
	require.NoError(t, err)
	cursor, err := c.Aggregate(ctx, mongo.Pipeline{
		{{"$project", bson.M{"_id": 0, "stored": bson.M{"$toString": "$v"}, "constant": bson.M{"$convert": bson.M{"input": bson.M{"$literal": values}, "to": "string", "onError": "unexpected"}}}}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"stored": want, "constant": want}}, rows)
}

func TestBSONScopeDisplay(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("Composite string conversions require MongoDB 8.3 or later")
	}
	_, err := c.InsertOne(ctx, bson.M{"v": 1})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("1.2300")
	require.NoError(t, err)
	x := strings.Repeat("x", 160)
	for _, tc := range []struct {
		name  string
		value any
		want  string
	}{
		{"string159", x[:159], `\"` + x[:159] + `\"`},
		{"string160", x, `\"` + x[:150] + `...\"`},
		{"symbol", primitive.Symbol(x), `\"` + x[:150] + `...\"`},
		{"utf8", x[:149] + "€€€€", `\"` + x[:149] + `\ufffd...\"`},
		{"code79", primitive.JavaScript(x[:79]), x[:79]},
		{"code80", primitive.JavaScript(x[:80]), x[:70] + "..."},
		{"binary80", primitive.Binary{Data: []byte(x[:80])}, "BinData(0, " + strings.Repeat("78", 80) + ")"},
		{"binary81", primitive.Binary{Data: []byte(x[:81])}, "BinData(0, " + strings.Repeat("78", 70) + "...)"},
		{"uuid", primitive.Binary{Subtype: 4, Data: []byte("abcdefghijklmnop")}, `UUID(\"61626364-6566-6768-696a-6b6c6d6e6f70\")`},
		{"pointer", primitive.DBPointer{DB: "foo"}, "DBRef('foo',000000000000000000000000)"},
		{"nested", primitive.CodeWithScope{Code: "x", Scope: bson.M{"v": 1}}, "CodeWScope( x, { v: 1 })"},
		{"decimal", decimal, "1.2300"},
		{"special", bson.A{math.NaN(), math.Inf(1), math.Inf(-1), math.Copysign(0, -1)}, "[ nan, inf, -inf, -0.0 ]"},
		{"extreme", bson.A{math.SmallestNonzeroFloat64, math.MaxFloat64, 1e15, 1e16, 1e-5, 1.2345678901234567}, "[ 4.940656458412465e-324, 1.797693134862316e+308, 1000000000000000.0, 1e+16, 1e-05, 1.234567890123457 ]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := primitive.CodeWithScope{Code: "abc", Scope: bson.M{"v": tc.value}}
			cursor, err := c.Aggregate(ctx, mongo.Pipeline{{{"$project", bson.M{"_id": 0, "r": bson.M{"$toString": bson.M{"$literal": bson.A{v}}}}}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"r": `["CodeWScope(\"abc\", { v: ` + tc.want + ` })"]`}}, rows)
		})
	}
}

func TestBSONGroupKeys(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	u := primitive.Undefined{}
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1, "v": u}, bson.M{"_id": 2, "v": nil}, bson.M{"_id": 3}, bson.M{"_id": 4, "v": bson.A{}}})
	require.NoError(t, err)
	group := func(t *testing.T, key any, want ...bson.D) {
		t.Helper()
		cursor, err := c.Aggregate(ctx, mongo.Pipeline{{{"$group", bson.D{{"_id", key}, {"n", bson.M{"$sum": 1}}}}}})
		require.NoError(t, err)
		var rows []bson.D
		require.NoError(t, cursor.All(ctx, &rows))
		require.ElementsMatch(t, want, rows)
	}
	row := func(key any, n int32) bson.D { return bson.D{{"_id", key}, {"n", n}} }
	for _, v := range []any{u, primitive.MinKey{}, primitive.MaxKey{}, primitive.NewDecimal128(0x3040000000000000, 123), primitive.Symbol("key"), primitive.JavaScript("v"), primitive.CodeWithScope{Code: "x", Scope: bson.D{{"x", int32(2)}}}, primitive.DBPointer{DB: "test.items"}} {
		t.Run(fmt.Sprintf("%T", v), func(t *testing.T) { group(t, v, row(v, 4)) })
	}
	t.Run("field", func(t *testing.T) { group(t, "$v", row(u, 1), row(nil, 2), row(bson.A{}, 1)) })
	t.Run("array", func(t *testing.T) {
		group(t, bson.A{"$v", bson.M{"$literal": "$name"}}, row(bson.A{u, "$name"}, 1), row(bson.A{nil, "$name"}, 2), row(bson.A{bson.A{}, "$name"}, 1))
	})
	t.Run("nested", func(t *testing.T) {
		key := func(v any) bson.D { return bson.D{{"pair", bson.A{v, bson.A{v}}}} }
		group(t, key("$v"), row(key(u), 1), row(key(nil), 2), row(key(bson.A{}), 1))
	})
	t.Run("literal", func(t *testing.T) {
		group(t, bson.M{"$literal": bson.A{"$v", u}}, row(bson.A{"$v", u}, 4))
		literal := bson.A{bson.D{{"$notAnOperator", int32(1)}}}
		group(t, bson.M{"$literal": literal}, row(literal, 4))
	})
}

func TestGroupKeyEvaluation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	aggregate := func(key any) ([]bson.M, error) {
		cursor, err := c.Aggregate(ctx, mongo.Pipeline{{{"$group", bson.M{"_id": key}}}})
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	size := bson.M{"$size": "$items"}
	keys := []any{
		size,
		bson.M{"n": size},
		bson.A{size},
		bson.M{"$size": bson.M{"$ifNull": bson.A{"$items", 1}}},
		bson.M{"$cond": bson.A{"$ok", size, bson.M{"$size": "$other"}}},
	}
	for _, key := range keys {
		rows, err := aggregate(key)
		require.NoError(t, err, "%v", key)
		require.Empty(t, rows)
	}
	for _, key := range []any{bson.M{"$size": 1}, bson.A{bson.M{"$size": 1}}, bson.M{"n": bson.M{"$size": 1}}} {
		_, err := aggregate(key)
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, "%v", key)
		require.EqualValues(t, 17124, ce.Code)
	}
	_, err := c.InsertOne(ctx, bson.M{"ok": true, "items": bson.A{1, 2}})
	require.NoError(t, err)
	for i, key := range keys {
		rows, err := aggregate(key)
		require.NoError(t, err)
		want := []any{int32(2), bson.M{"n": int32(2)}, bson.A{int32(2)}, int32(2), int32(2)}
		require.Equal(t, []bson.M{{"_id": want[i]}}, rows)
	}
	_, err = aggregate(bson.M{"$size": "$other"})
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 17124, ce.Code)
}

func TestMissingComputedFields(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "items": bson.A{1}})
	require.NoError(t, err)
	absent := bson.M{"$arrayElemAt": bson.A{"$items", 5}}
	for _, tc := range []struct {
		name              string
		expr, group, root bson.M
	}{
		{"path", bson.M{"v": "$absent"}, bson.M{"v": nil}, bson.M{}},
		{"computed", bson.M{"v": absent}, bson.M{"v": nil}, bson.M{}},
		{"compound", bson.M{"v": absent, "n": "$_id"}, bson.M{"n": int32(1)}, bson.M{"n": int32(1)}},
		{"nested", bson.M{"sub": bson.M{"v": absent}}, bson.M{"sub": bson.M{}}, bson.M{"sub": bson.M{}}},
		{"null", bson.M{"v": nil}, bson.M{"v": nil}, bson.M{"v": nil}},
		{"array", bson.M{"v": bson.A{absent}}, bson.M{"v": bson.A{nil}}, bson.M{"v": bson.A{nil}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stage := range []string{"$group", "$replaceRoot", "$replaceWith"} {
				arg, want := tc.expr, tc.root
				switch stage {
				case "$group":
					arg, want = bson.M{"_id": tc.expr}, bson.M{"_id": tc.group}
				case "$replaceRoot":
					arg = bson.M{"newRoot": tc.expr}
				}
				cursor, err := c.Aggregate(ctx, mongo.Pipeline{{{stage, arg}}})
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cursor.All(ctx, &rows))
				require.Equal(t, []bson.M{want}, rows, stage)
			}
		})
	}
}

// TestBSONMissingComparisons separates a missing operand from a missing
// array element, which becomes BSON null during array construction.
func TestBSONMissingComparisons(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	u := primitive.Undefined{}
	values := bson.A{nil, u, "text", u}
	_, err := c.InsertOne(ctx, bson.M{"u": u, "n": nil, "values": values})
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		value any
		null  bool
	}{
		{"Missing", "$absent", false},
		{"Remove", "$$REMOVE", false},
		{"OutOfBounds", bson.M{"$arrayElemAt": bson.A{"$values", 9}}, false},
		{"Undefined", "$u", false},
		{"Null", "$n", true},
		{"LiteralNull", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := func(name string, args ...any) bson.M { return bson.M{name: bson.A(args)} }
			x := tc.value
			fields := bson.M{
				"_id": 0, "eq": op("$eq", x, "$u"), "ne": op("$ne", nil, x),
				"lt": op("$lt", x, nil), "lte": op("$lte", x, "$u"),
				"gt": op("$gt", x, "$u"), "gte": op("$gte", x, nil),
				"cmp":    op("$cmp", x, nil),
				"inNull": op("$in", x, bson.A{nil}), "inMissing": op("$in", x, bson.A{"$absent"}),
				"inUndefined": op("$in", x, bson.A{"$u"}), "inStored": op("$in", x, "$values"),
				"position": op("$indexOfArray", "$values", x),
				"constant": op("$indexOfArray", values, x),
				"bounded":  op("$indexOfArray", "$values", x, 2, 4),
				"excluded": op("$indexOfArray", "$values", x, 2, 3),
			}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": fields}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			pos, bounded, cmp := int32(1), int32(3), int32(-1)
			if tc.null {
				pos, bounded, cmp = 0, -1, 0
			}
			require.Equal(t, []bson.M{{
				"eq": !tc.null, "ne": !tc.null, "lt": !tc.null, "lte": !tc.null, "gt": tc.null, "gte": tc.null, "cmp": cmp,
				"inNull": tc.null, "inMissing": tc.null, "inUndefined": !tc.null, "inStored": true,
				"position": pos, "constant": pos, "bounded": bounded, "excluded": int32(-1),
			}}, rows)
		})
	}
	t.Run("Find", func(t *testing.T) {
		for _, tc := range []struct {
			filter bson.M
			match  bool
		}{
			{bson.M{"absent": nil}, true},
			{bson.M{"absent": bson.M{"$in": bson.A{nil}}}, true},
			{bson.M{"$expr": bson.M{"$eq": bson.A{"$absent", nil}}}, false},
			{bson.M{"$expr": bson.M{"$in": bson.A{"$absent", bson.A{nil}}}}, false},
			{bson.M{"$expr": bson.M{"$eq": bson.A{"$absent", "$u"}}}, true},
			{bson.M{"$expr": bson.M{"$in": bson.A{"$absent", "$values"}}}, true},
		} {
			err := c.FindOne(ctx, tc.filter).Err()
			if tc.match {
				require.NoError(t, err, "%v", tc.filter)
			} else {
				require.ErrorIs(t, err, mongo.ErrNoDocuments, "%v", tc.filter)
			}
		}
	})
	for _, bad := range []any{nil, "$absent", 1} {
		_, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"bad": bson.M{"$in": bson.A{"$absent", bad}}}}})
		var ce mongo.ServerError
		require.ErrorAs(t, err, &ce)
		require.True(t, ce.HasErrorCode(40081), "%v", err)
	}
}
