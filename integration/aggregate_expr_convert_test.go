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
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprConvert covers the type-conversion and related aggregation
// expression operators added on top of FerretDB v1.24.2: $toString, $toInt,
// $toLong, $toDouble, $toBool, $toObjectId, $toDate, $convert, $isNumber,
// $literal, $let, $getField, $setField, $unsetField, $binarySize and $rand.
func TestAggregateExprConvert(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	oid, err := primitive.ObjectIDFromHex("5ab9cbfa31c2ab715d42129e")
	require.NoError(t, err)

	date := time.Date(2021, time.January, 2, 3, 4, 5, 0, time.UTC)

	doc := bson.D{
		{"_id", "doc1"},
		{"intField", int32(42)},
		{"longField", int64(9000000000)},
		{"doubleField", 3.75},
		{"strInt", "123"},
		{"strDouble", "2.5"},
		{"boolField", true},
		{"dateField", date},
		{"oid", oid},
		{"obj", bson.D{{"a", int32(1)}, {"b", int32(2)}}},
		{"str", "hello"},
		{"nullField", nil},
	}

	_, err = collection.InsertOne(ctx, doc)
	require.NoError(t, err)

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any    // computed expression for field "r"
			res  bson.D // expected single result document
		}{
			"ToStringFromInt": {
				expr: bson.D{{"$toString", "$intField"}},
				res:  bson.D{{"r", "42"}},
			},
			"ToStringFromDate": {
				expr: bson.D{{"$toString", "$dateField"}},
				res:  bson.D{{"r", "2021-01-02T03:04:05.000Z"}},
			},
			"ToStringFromObjectId": {
				expr: bson.D{{"$toString", "$oid"}},
				res:  bson.D{{"r", "5ab9cbfa31c2ab715d42129e"}},
			},
			"ToStringNull": {
				expr: bson.D{{"$toString", "$nullField"}},
				res:  bson.D{{"r", nil}},
			},
			"ToIntFromString": {
				expr: bson.D{{"$toInt", "$strInt"}},
				res:  bson.D{{"r", int32(123)}},
			},
			"ToIntFromDouble": {
				expr: bson.D{{"$toInt", "$doubleField"}},
				res:  bson.D{{"r", int32(3)}},
			},
			"ToLongFromString": {
				expr: bson.D{{"$toLong", "$strInt"}},
				res:  bson.D{{"r", int64(123)}},
			},
			"ToDoubleFromString": {
				expr: bson.D{{"$toDouble", "$strDouble"}},
				res:  bson.D{{"r", 2.5}},
			},
			"ToBoolFromInt": {
				expr: bson.D{{"$toBool", "$intField"}},
				res:  bson.D{{"r", true}},
			},
			"ToBoolFromZero": {
				expr: bson.D{{"$toBool", int32(0)}},
				res:  bson.D{{"r", false}},
			},
			"ToDateFromMillis": {
				expr: bson.D{{"$toDate", int64(1609556645000)}},
				res:  bson.D{{"r", primitive.NewDateTimeFromTime(date)}},
			},
			"ToObjectIdFromHex": {
				expr: bson.D{{"$toObjectId", "5ab9cbfa31c2ab715d42129e"}},
				res:  bson.D{{"r", oid}},
			},
			"ConvertToInt": {
				expr: bson.D{{"$convert", bson.D{{"input", "$strInt"}, {"to", "int"}}}},
				res:  bson.D{{"r", int32(123)}},
			},
			"ConvertOnError": {
				expr: bson.D{{"$convert", bson.D{
					{"input", "$str"},
					{"to", "int"},
					{"onError", "bad"},
				}}},
				res: bson.D{{"r", "bad"}},
			},
			"ConvertOnNull": {
				expr: bson.D{{"$convert", bson.D{
					{"input", "$nullField"},
					{"to", "int"},
					{"onNull", int32(-1)},
				}}},
				res: bson.D{{"r", int32(-1)}},
			},
			"IsNumberTrue": {
				expr: bson.D{{"$isNumber", "$intField"}},
				res:  bson.D{{"r", true}},
			},
			"IsNumberFalse": {
				expr: bson.D{{"$isNumber", "$str"}},
				res:  bson.D{{"r", false}},
			},
			"Literal": {
				expr: bson.D{{"$literal", "$str"}},
				res:  bson.D{{"r", "$str"}},
			},
			"LiteralNumber": {
				expr: bson.D{{"$literal", int32(1)}},
				res:  bson.D{{"r", int32(1)}},
			},
			"Let": {
				expr: bson.D{{"$let", bson.D{
					{"vars", bson.D{{"a", int32(2)}, {"b", int32(3)}}},
					{"in", bson.D{{"$add", bson.A{"$$a", "$$b"}}}},
				}}},
				res: bson.D{{"r", int32(5)}},
			},
			"LetWithField": {
				expr: bson.D{{"$let", bson.D{
					{"vars", bson.D{{"x", "$intField"}, {"y", int32(8)}}},
					{"in", bson.D{{"$multiply", bson.A{"$$x", "$$y"}}}},
				}}},
				res: bson.D{{"r", int32(336)}},
			},
			"GetField": {
				expr: bson.D{{"$getField", bson.D{{"field", "a"}, {"input", "$obj"}}}},
				res:  bson.D{{"r", int32(1)}},
			},
			"GetFieldShorthand": {
				expr: bson.D{{"$getField", "intField"}},
				res:  bson.D{{"r", int32(42)}},
			},
			"SetField": {
				expr: bson.D{{"$setField", bson.D{
					{"field", "c"},
					{"input", "$obj"},
					{"value", int32(3)},
				}}},
				res: bson.D{{"r", bson.D{{"a", int32(1)}, {"b", int32(2)}, {"c", int32(3)}}}},
			},
			"SetFieldOverwrite": {
				expr: bson.D{{"$setField", bson.D{
					{"field", "a"},
					{"input", "$obj"},
					{"value", int32(9)},
				}}},
				res: bson.D{{"r", bson.D{{"a", int32(9)}, {"b", int32(2)}}}},
			},
			"UnsetField": {
				expr: bson.D{{"$unsetField", bson.D{{"field", "b"}, {"input", "$obj"}}}},
				res:  bson.D{{"r", bson.D{{"a", int32(1)}}}},
			},
			"BinarySize": {
				expr: bson.D{{"$binarySize", "$str"}},
				res:  bson.D{{"r", int32(5)}},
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

	t.Run("PositiveRand", func(t *testing.T) {
		t.Parallel()

		pipeline := bson.A{
			bson.D{{"$project", bson.D{{"_id", false}, {"r", bson.D{{"$rand", bson.D{}}}}}}},
		}

		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		defer cursor.Close(ctx)

		var res []bson.D
		err = cursor.All(ctx, &res)
		require.NoError(t, err)
		require.Len(t, res, 1)

		v, ok := res[0].Map()["r"].(float64)
		require.True(t, ok, "$rand must return a double")
		require.GreaterOrEqual(t, v, 0.0)
		require.Less(t, v, 1.0)
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any // computed expression that must fail
		}{
			"ToIntUnparseable": {
				expr: bson.D{{"$toInt", "$str"}},
			},
			"ToObjectIdBadHex": {
				expr: bson.D{{"$toObjectId", "nothex"}},
			},
			"ConvertUnknownType": {
				expr: bson.D{{"$convert", bson.D{{"input", "$strInt"}, {"to", "widget"}}}},
			},
			"ConvertNoOnError": {
				expr: bson.D{{"$convert", bson.D{{"input", "$str"}, {"to", "int"}}}},
			},
			"SetFieldMissingValue": {
				expr: bson.D{{"$setField", bson.D{{"field", "c"}, {"input", "$obj"}}}},
			},
			"LetMissingIn": {
				expr: bson.D{{"$let", bson.D{{"vars", bson.D{{"a", int32(1)}}}}}},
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

// TestAggregateGetField verifies literal keys, computed names, and missing values.
func TestAggregateGetField(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", "doc"}, {"key", "a.b"}, {"nullValue", nil},
		{"obj", bson.D{{"null", nil}}},
	})
	require.NoError(t, err)

	get := func(field, input any) bson.D {
		return bson.D{{"$getField", bson.D{{"field", field}, {"input", input}}}}
	}
	for _, tc := range []struct {
		name string
		expr bson.D
		want bson.D
		code int32
	}{
		{name: "GetBeforeUnknown", expr: bson.D{{"$getField", bson.D{{"field", bson.D{{"$bad", 1}}}, {"other", 1}}}}, code: 168},
		{name: "UnknownBeforeSyntax", expr: bson.D{{"$getField", bson.D{{"other", 1}, {"field", bson.D{{"$bad", 1}}}}}}, code: 3041701},
		{name: "EmbeddedNull", expr: get("null\x00tail", "$obj"), want: bson.D{}},
		{name: "Computed", expr: get("$key", bson.D{{"$literal", bson.D{{"a.b", "dotted"}}}}), want: bson.D{{"r", "dotted"}}},
		{name: "Dollar", expr: get(bson.D{{"$literal", "$price"}}, bson.D{{"$literal", bson.D{{"$price", "dollar"}}}}), want: bson.D{{"r", "dollar"}}},
		{name: "MissingKey", expr: get("absent", "$obj"), want: bson.D{}},
		{name: "MissingInput", expr: get("absent", "$absent"), want: bson.D{}},
		{name: "ScalarInput", expr: get("absent", "$key"), want: bson.D{}},
		{name: "NullInput", expr: get("absent", "$nullValue"), want: bson.D{{"r", nil}}},
		{name: "NullKey", expr: get("null", "$obj"), want: bson.D{{"r", nil}}},
		{name: "MissingType", expr: bson.D{{"$type", get("absent", "$obj")}}, want: bson.D{{"r", "missing"}}},
		{name: "MissingName", expr: get("$absent", "$obj"), code: 3041704},
		{name: "NoInputOption", expr: bson.D{{"$getField", bson.D{{"field", "key"}}}}, code: 3041703},
		{name: "NoFieldOption", expr: bson.D{{"$getField", bson.D{{"input", "$obj"}}}}, code: 3041702},
		{name: "UnknownOption", expr: bson.D{{"$getField", bson.D{{"other", 1}}}}, code: 3041701},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
			})
			var res []bson.D
			if err == nil {
				defer cursor.Close(ctx)
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{tc.want}, res)
		})
	}
}

// TestAggregateSetField validates constant keys and distinguishes null from deletion.
func TestAggregateSetField(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	obj := bson.D{{"a", int32(1)}, {"b", int32(2)}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"obj", obj}, {"key", "a"}})
	require.NoError(t, err)

	set := func(field, input, value any) bson.D {
		return bson.D{{"$setField", bson.D{{"field", field}, {"input", input}, {"value", value}}}}
	}
	for _, tc := range []struct {
		name string
		expr bson.D
		want any
		code int32
	}{
		{name: "EmbeddedNull", expr: set("a\x00b", "$obj", 1), code: 9534700},
		{name: "LiteralNullByte", expr: set(bson.D{{"$literal", "\x00"}}, "$obj", 1), code: 9534700},
		{name: "UnsetNullByte", expr: bson.D{{"$unsetField", bson.D{{"field", "a\x00b"}, {"input", "$obj"}}}}, code: 9534700},
		{name: "InvalidFieldSyntax", expr: set(bson.D{{"$bad", 1}}, "$obj", 1), code: 168},
		{name: "InputBeforeUnknown", expr: bson.D{{"$unsetField", bson.D{{"input", bson.D{{"$bad", 1}}}, {"other", 1}}}}, code: 168},
		{name: "ValueBeforeMissing", expr: bson.D{{"$setField", bson.D{{"value", bson.D{{"$bad", 1}}}}}}, code: 168},
		{name: "Remove", expr: set("a", "$obj", "$$REMOVE"), want: bson.D{{"b", int32(2)}}},
		{name: "MissingValue", expr: set("a", "$obj", "$absent"), want: bson.D{{"b", int32(2)}}},
		{name: "ExplicitNull", expr: set("a", "$obj", nil), want: bson.D{{"a", nil}, {"b", int32(2)}}},
		{name: "MissingInput", expr: set("a", "$absent", 1)},
		{name: "NullInput", expr: set("a", nil, 1)},
		{name: "DottedKey", expr: set("a.b", "$obj", 1), want: bson.D{{"a", int32(1)}, {"b", int32(2)}, {"a.b", int32(1)}}},
		{name: "DollarKey", expr: set(bson.D{{"$literal", "$a"}}, "$obj", 1), want: bson.D{{"a", int32(1)}, {"b", int32(2)}, {"$a", int32(1)}}},
		{name: "ScalarInput", expr: set("a", "$key", 1), code: 4161105},
		{name: "NonString", expr: set(nil, "$obj", 1), code: 4161107},
		{name: "FieldPath", expr: set("$key", "$obj", 1), code: 4161108},
		{name: "Computed", expr: set(bson.D{{"$concat", bson.A{"a", "b"}}}, "$obj", 1), code: 4161106},
		{name: "Variable", expr: bson.D{{"$let", bson.D{{"vars", bson.D{{"key", "a"}}}, {"in", set("$$key", "$obj", 1)}}}}, code: 4161108},
		{name: "MissingFieldOption", expr: bson.D{{"$setField", bson.D{{"input", "$obj"}, {"value", 1}}}}, code: 4161102},
		{name: "MissingValueOption", expr: bson.D{{"$setField", bson.D{{"input", "$obj"}, {"field", "a"}}}}, code: 4161103},
		{name: "MissingInputOption", expr: bson.D{{"$setField", bson.D{{"field", "a"}, {"value", 1}}}}, code: 4161109},
		{name: "UnsetValueOption", expr: bson.D{{"$unsetField", bson.D{{"field", "a"}, {"input", "$obj"}, {"value", 1}}}}, code: 4161101},
		{name: "InvalidSpec", expr: bson.D{{"$unsetField", bson.A{bson.D{{"field", "a"}, {"input", "$obj"}}}}}, code: 4161100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var pipeline bson.A
			if tc.code != 0 && tc.code != 4161105 {
				pipeline = append(pipeline, bson.D{{"$match", bson.D{{"_id", "unmatched"}}}})
			}
			pipeline = append(pipeline, bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}})
			cursor, err := collection.Aggregate(ctx, pipeline)
			var res []bson.D
			if err == nil {
				defer cursor.Close(ctx)
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"r", tc.want}}}, res)
		})
	}
}

// TestAggregateToUUID covers MongoDB 8.0 UUID conversions.
func TestAggregateToUUID(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	const text = "0e3b9063-8ABD-4eb3-9f9f-f4c59fd30a60"
	binary := primitive.Binary{Subtype: 4, Data: []byte{
		0x0e, 0x3b, 0x90, 0x63, 0x8a, 0xbd, 0x4e, 0xb3,
		0x9f, 0x9f, 0xf4, 0xc5, 0x9f, 0xd3, 0x0a, 0x60,
	}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"uuid", text}, {"binary", binary}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		input any
		want  any
		code  int32
	}{
		{name: "Constant", input: text, want: binary},
		{name: "Field", input: "$uuid", want: binary},
		{name: "Missing", input: "$missing"},
		{name: "Null"},
		{name: "Malformed", input: "invalid", code: 241},
		{name: "Undashed", input: "0e3b90638abd4eb39f9ff4c59fd30a60", code: 241},
		{name: "Number", input: int32(7), code: 241},
		{name: "Binary", input: "$binary", want: binary},
		{name: "GenericBinary", input: primitive.Binary{Subtype: 0, Data: binary.Data}, want: binary},
		{name: "ShortBinary", input: primitive.Binary{Subtype: 0, Data: []byte{1}}, want: primitive.Binary{Subtype: 4, Data: []byte{1}}},
		{name: "LegacyBinary", input: primitive.Binary{Subtype: 3, Data: binary.Data}, want: binary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"r", bson.D{{"$toUUID", tc.input}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"r", tc.want}}}, res)
		})
	}
}

// TestAggregateConvertUUID covers the UUID options of the $convert expression.
func TestAggregateConvertUUID(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	const text = "0e3b9063-8ABD-4eb3-9f9f-f4c59fd30a60"
	binary := primitive.Binary{Subtype: 4, Data: []byte{
		0x0e, 0x3b, 0x90, 0x63, 0x8a, 0xbd, 0x4e, 0xb3,
		0x9f, 0x9f, 0xf4, 0xc5, 0x9f, 0xd3, 0x0a, 0x60,
	}}
	decimalSubtype, err := primitive.ParseDecimal128("4.000")
	require.NoError(t, err)
	fractionalSubtype, err := primitive.ParseDecimal128("4.000000000000000000000000000000001")
	require.NoError(t, err)
	target := bson.D{{"type", "binData"}, {"subtype", 4}}
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"uuid", text}, {"binary", binary}, {"subtype", 4}, {"format", "uuid"}})
	require.NoError(t, err)

	var retagged any = primitive.Binary{Data: binary.Data}
	if setup.IsMongoDB(t) && mongoVersionAtLeast(t, ctx, collection, 8, 1) {
		retagged = "bad"
	}
	short := primitive.Binary{Data: []byte{0xfb, 0xfd}}
	for _, tc := range []struct {
		name                  string
		input, target, format any
		want                  any
		code                  int32
	}{
		{name: "String", input: "$uuid", target: target, format: "$format", want: binary},
		{name: "DefaultSubtype", input: "$uuid", target: "binData", format: "uuid", want: "bad"},
		{name: "NumericType", input: "$uuid", target: bson.D{{"type", 5}, {"subtype", "$subtype"}}, format: "uuid", want: binary},
		{name: "MissingFormat", input: "$uuid", target: target, code: 4341115},
		{name: "Missing", input: "$missing", target: target, format: "uuid", want: "nil"},
		{name: "Malformed", input: "invalid", target: target, format: "uuid", want: "bad"},
		{name: "BinaryToString", input: "$binary", target: "string", format: "uuid", want: "0e3b9063-8abd-4eb3-9f9f-f4c59fd30a60"},
		{name: "BinaryWithoutFormat", input: "$binary", target: "string", code: 4341115},
		{name: "BinaryWithoutSubtype", input: "$binary", target: "binData", want: retagged},
		{name: "BinaryWithSubtype", input: "$binary", target: bson.D{{"type", "binData"}, {"subtype", 0}}, want: retagged},
		{name: "FormatWithNumber", input: int32(7), target: "string", format: "hex", want: "7"},
		{name: "NumericFormat", input: "$uuid", target: target, format: 4, code: 4341114},
		{name: "UnknownFormat", input: "$uuid", target: target, format: "invalid", code: 4341125},
		{name: "BadSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", 10}}, format: "uuid", code: 4341107},
		{name: "StringSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", "4"}}, format: "uuid", code: 4341108},
		{name: "DecimalSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", decimalSubtype}}, format: "uuid", want: binary},
		{name: "FractionalDecimalSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", fractionalSubtype}}, format: "uuid", code: 4341106},
		{name: "FractionalDoubleSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", 4.5}}, format: "uuid", code: 4341106},
		{name: "OutOfRangeSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", int64(1) << 32}}, format: "uuid", code: 4341106},
		{name: "NullSubtype", input: "$uuid", target: bson.D{{"type", "binData"}, {"subtype", nil}}, format: "uuid", code: 4341108},
		{name: "DeprecatedSubtype", input: "$binary", target: bson.D{{"type", "binData"}, {"subtype", 2}}, code: 13016800},
		{name: "EncryptedSubtype", input: "00", target: bson.D{{"type", "binData"}, {"subtype", 6}}, format: "hex", code: 13016801},
		{name: "ColumnSubtype", input: "$binary", target: bson.D{{"type", "binData"}, {"subtype", 7}}, code: 12910300},
		{name: "HexInput", input: "FBFD", target: "binData", format: "hex", want: short},
		{name: "HexOutput", input: short, target: "string", format: "hex", want: "FBFD"},
		{name: "Base64Input", input: "+/0=", target: "binData", format: "base64", want: short},
		{name: "Base64Output", input: short, target: "string", format: "base64", want: "+/0="},
		{name: "Base64URLInput", input: "-_0", target: "binData", format: "base64url", want: short},
		{name: "Base64URLOutput", input: short, target: "string", format: "base64url", want: "-_0"},
		{name: "Base64UnusedBits", input: "Zh==", target: "binData", format: "base64", want: primitive.Binary{Data: []byte("f")}},
		{name: "Base64Newline", input: "Zg==\n", target: "binData", format: "base64", want: "bad"},
		{name: "Base64CarriageReturn", input: "Zg==\r", target: "binData", format: "base64", want: "bad"},
		{name: "Base64MissingPadding", input: "Zg", target: "binData", format: "base64", want: "bad"},
		{name: "Base64URLUnusedBits", input: "Zh", target: "binData", format: "base64url", want: primitive.Binary{Data: []byte("f")}},
		{name: "Base64URLPadding", input: "Zg==", target: "binData", format: "base64url", want: primitive.Binary{Data: []byte("f")}},
		{name: "Base64URLSinglePadding", input: "Zg=", target: "binData", format: "base64url", want: primitive.Binary{Data: []byte("f")}},
		{name: "Base64URLExtraPadding", input: "Zg===", target: "binData", format: "base64url", want: "bad"},
		{name: "Base64URLInternalPadding", input: "Zg==AAAA", target: "binData", format: "base64url", want: "bad"},
		{name: "Base64URLNewline", input: "Zg\n", target: "binData", format: "base64url", want: "bad"},
		{name: "UTF8Input", input: "é", target: "binData", format: "utf8", want: primitive.Binary{Data: []byte("é")}},
		{name: "UTF8Output", input: primitive.Binary{Data: []byte("é")}, target: "string", format: "utf8", want: "é"},
		{name: "InvalidUTF8", input: short, target: "string", format: "utf8", want: "bad"},
		{name: "AutoOutput", input: short, target: "string", format: "auto", want: "+/0="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"input", tc.input}, {"to", tc.target}, {"onNull", "nil"}, {"onError", "bad"}}
			if tc.format != nil {
				spec = append(spec, bson.E{Key: "format", Value: tc.format})
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"r", bson.D{{"$convert", spec}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"r", tc.want}}}, res)
		})
	}
}

// TestAggregateToStringBinary covers the automatic binary conversion format.
func TestAggregateToStringBinary(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	uuidBytes := []byte{0x0e, 0x3b, 0x90, 0x63, 0x8a, 0xbd, 0x4e, 0xb3, 0x9f, 0x9f, 0xf4, 0xc5, 0x9f, 0xd3, 0x0a, 0x60}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"uuid", primitive.Binary{Subtype: 4, Data: uuidBytes}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		input any
		want  string
	}{
		{"UUID", "$uuid", "0e3b9063-8abd-4eb3-9f9f-f4c59fd30a60"},
		{"Binary", primitive.Binary{Data: []byte{0xfb, 0xfd}}, "+/0="},
		{"LegacyUUID", primitive.Binary{Subtype: 3, Data: uuidBytes}, "DjuQY4q9TrOfn/TFn9MKYA=="},
		{"Empty", primitive.Binary{Data: []byte{}}, ""},
		{"ShortUUID", primitive.Binary{Subtype: 4, Data: []byte{1}}, "AQ=="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{
					{"_id", 0},
					{"short", bson.D{{"$toString", tc.input}}},
					{"explicit", bson.D{{"$convert", bson.D{{"input", tc.input}, {"to", "string"}, {"format", "auto"}}}}},
				}}},
			})
			require.NoError(t, err)
			var res []bson.D
			require.NoError(t, cursor.All(ctx, &res))
			require.Equal(t, []bson.D{{{"short", tc.want}, {"explicit", tc.want}}}, res)
		})
	}
}

// TestAggregateConvertBinaryNumber covers numeric BSON conversion and byte order.
func TestAggregateConvertBinaryNumber(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 1) {
		t.Skip("Numeric binary conversions require MongoDB 8.1 or later")
	}

	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"number", int64(42)}, {"order", "big"}})
	require.NoError(t, err)
	bin := func(data ...byte) primitive.Binary { return primitive.Binary{Data: data} }
	for _, tc := range []struct {
		name  string
		in    any
		to    any
		order any
		want  any
		code  int32
		alias string
	}{
		{name: "IntLittle", in: int32(-2), to: "binData", want: bin(254, 255, 255, 255)},
		{name: "EncodeLongBig", in: "$number", to: "binData", order: "$order", want: bin(0, 0, 0, 0, 0, 0, 0, 42)},
		{name: "DoubleLittle", in: 42.0, to: "binData", want: bin(0, 0, 0, 0, 0, 0, 69, 64)},
		{name: "IntOneByte", in: bin(255), to: "int", want: int32(-1)},
		{name: "IntBig", in: bin(255, 254), to: "int", order: "big", want: int32(-2)},
		{name: "LongLittle", in: bin(254, 255, 255, 255), to: "long", want: int64(-2)},
		{name: "LongBig", in: bin(0, 0, 0, 0, 0, 0, 0, 42), to: "long", order: "big", want: int64(42)},
		{name: "FloatBig", in: bin(0x3f, 0xc0, 0, 0), to: "double", order: "big", want: 1.5},
		{name: "DoubleToNumber", in: bin(0, 0, 0, 0, 0, 0, 69, 64), to: "double", want: 42.0},
		{name: "BadLength", in: bin(1, 2, 3), to: "long", want: "bad length"},
		{name: "TooWide", in: bin(1, 2, 3, 4, 5, 6, 7, 8), to: "int", want: "bad length"},
		{name: "Subtype", in: int32(7), to: bson.D{{"type", "binData"}, {"subtype", 128}}, want: primitive.Binary{Subtype: 128, Data: []byte{7, 0, 0, 0}}},
		{name: "BadOrder", in: int32(7), to: "binData", order: "middle", code: 9130002},
		{name: "NumericOrder", in: int32(7), to: "binData", order: 2, code: 9130001},
		{name: "ToInt", in: bin(254, 255), alias: "$toInt", want: int32(-2)},
		{name: "ToLong", in: bin(0, 0, 0, 0, 1, 0, 0, 0), alias: "$toLong", want: int64(4294967296)},
		{name: "ToDouble", in: bin(0, 0, 0xc0, 0x3f), alias: "$toDouble", want: 1.5},
		{name: "ToIntBadLength", in: bin(1, 2, 3), alias: "$toInt", code: 241},
		{name: "ToDoubleBadLength", in: bin(1, 2), alias: "$toDouble", code: 241},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"input", tc.in}, {"to", tc.to}, {"onError", "bad length"}}
			if tc.order != nil {
				spec = append(spec, bson.E{Key: "byteOrder", Value: tc.order})
			}
			expr := bson.D{{"$convert", spec}}
			if tc.alias != "" {
				expr = bson.D{{tc.alias, tc.in}}
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"r", expr}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"r", tc.want}}}, res)
		})
	}
}

// TestDecimal128RoundTrip verifies BSON storage and decimal type inspection.
func TestDecimal128RoundTrip(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	amount, err := primitive.ParseDecimal128("123456789012345678901234.5678901234")
	require.NoError(t, err)
	zero, err := primitive.ParseDecimal128("-0.000")
	require.NoError(t, err)
	one, err := primitive.ParseDecimal128("1.00")
	require.NoError(t, err)

	doc := bson.D{{"_id", "decimal"}, {"amount", amount}, {"nested", bson.A{bson.D{{"d", zero}}}}, {"one", one}}
	_, err = collection.InsertOne(ctx, doc)
	require.NoError(t, err)

	var read bson.D
	require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", "decimal"}}).Decode(&read))
	require.Equal(t, doc, read)

	for _, kind := range []any{"decimal", "number", int32(19)} {
		count, err := collection.CountDocuments(ctx, bson.D{{"amount", bson.D{{"$type", kind}}}})
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
	}

	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.D{{"$project", bson.D{
			{"_id", 0},
			{"kind", bson.D{{"$type", "$amount"}}},
			{"number", bson.D{{"$isNumber", "$amount"}}},
			{"text", bson.D{{"$toString", "$amount"}}},
			{"equal", bson.D{{"$eq", bson.A{"$one", int32(1)}}}},
		}}},
	})
	require.NoError(t, err)
	var projected []bson.D
	require.NoError(t, cursor.All(ctx, &projected))
	require.Equal(t, []bson.D{{{"kind", "decimal"}, {"number", true}, {"text", amount.String()}, {"equal", true}}}, projected)
}

// TestAggregateDecimalConversions checks Decimal128 numeric conversions.
func TestAggregateDecimalConversions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"double", 2.5}})
	require.NoError(t, err)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	for _, tc := range []struct {
		name, op string
		input    any
		want     any
		code     int32
	}{
		{name: "Double", op: "$toDecimal", input: "$double", want: decimal("2.50000000000000")},
		{name: "Zero", op: "$toDecimal", input: float64(0), want: decimal("0")},
		{name: "NegativeZero", op: "$toDecimal", input: math.Copysign(0, -1), want: decimal("-0")},
		{name: "Infinity", op: "$toDecimal", input: math.Inf(1), want: decimal("Infinity")},
		{name: "NaN", op: "$toDecimal", input: math.NaN(), want: decimal("NaN")},
		{name: "Long", op: "$toDecimal", input: int64(math.MaxInt64), want: decimal("9223372036854775807")},
		{name: "True", op: "$toDecimal", input: true, want: decimal("1")},
		{name: "Date", op: "$toDecimal", input: primitive.DateTime(-1234), want: decimal("-1234")},
		{name: "Text", op: "$toDecimal", input: "-42.0100", want: decimal("-42.0100")},
		{name: "WideText", op: "$toDecimal", input: "12345678901234567890123456789012345", want: decimal("1.234567890123456789012345678901234E+34")},
		{name: "WideTextTruncates", op: "$toDecimal", input: "12345678901234567890123456789012355", want: decimal("1.234567890123456789012345678901235E+34")},
		{name: "Malformed", op: "$toDecimal", input: " 1", code: 241},
		{name: "Missing", op: "$toDecimal", input: "$missing"},
		{name: "IntTruncate", op: "$toInt", input: decimal("-2147483648.9"), want: int32(math.MinInt32)},
		{name: "LongTruncate", op: "$toLong", input: decimal("9223372036854775807.9"), want: int64(math.MaxInt64)},
		{name: "LongOverflow", op: "$toLong", input: decimal("9223372036854775808"), code: 241},
		{name: "IntInfinity", op: "$toInt", input: decimal("Infinity"), code: 241},
		{name: "DoubleOverflow", op: "$toDouble", input: decimal("1E+400"), code: 241},
		{name: "DoubleUnderflow", op: "$toDouble", input: decimal("1E-400"), code: 241},
		{name: "DoubleSubnormal", op: "$toDouble", input: decimal("1E-320"), code: 241},
		{name: "DoubleNegativeZero", op: "$toDouble", input: decimal("-0.000"), want: math.Copysign(0, -1)},
		{name: "BoolZero", op: "$toBool", input: decimal("-0.000"), want: false},
		{name: "BoolNaN", op: "$toBool", input: decimal("NaN"), want: true},
		{name: "DateTruncate", op: "$toDate", input: decimal("-1234.99"), want: primitive.DateTime(-1234)},
		{
			name: "NumericTarget", op: "$convert",
			input: bson.D{{"input", int32(7)}, {"to", 19}}, want: decimal("7"),
		},
		{
			name: "BadTextFallback", op: "$convert",
			input: bson.D{{"input", "bad"}, {"to", "decimal"}, {"onError", "fallback"}}, want: "fallback",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{tc.op, tc.input}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			if want, ok := tc.want.(primitive.Decimal128); ok && want.IsNaN() {
				require.Len(t, res, 1)
				require.Len(t, res[0], 1)
				require.IsType(t, want, res[0][0].Value)
				require.True(t, res[0][0].Value.(primitive.Decimal128).IsNaN())
				return
			}
			require.Equal(t, []bson.D{{{"result", tc.want}}}, res)
			if want, ok := tc.want.(float64); ok {
				require.Equal(t, math.Float64bits(want), math.Float64bits(res[0][0].Value.(float64)))
			}
		})
	}
}

// TestAggregateDecimalArithmetic checks decimal promotion and result precision.
func TestAggregateDecimalArithmetic(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"price", decimal("1.20")}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, op string
		args     bson.A
		want     any
		code     int32
	}{
		{name: "Add", op: "$add", args: bson.A{"$price", decimal("0.03"), int32(2)}, want: decimal("3.23")},
		{name: "PromoteDouble", op: "$add", args: bson.A{0.1, 0.2, decimal("0.01")}, want: decimal("0.310000000000000")},
		{name: "Subtract", op: "$subtract", args: bson.A{"$price", decimal("0.03")}, want: decimal("1.17")},
		{name: "Multiply", op: "$multiply", args: bson.A{int32(2), "$price", decimal("0.30")}, want: decimal("0.7200")},
		{name: "ExactDivide", op: "$divide", args: bson.A{decimal("1"), int32(2)}, want: decimal("0.5")},
		{name: "InexactDivide", op: "$divide", args: bson.A{decimal("1"), int32(3)}, want: decimal("0.3333333333333333333333333333333333")},
		{name: "DivideByZero", op: "$divide", args: bson.A{"$price", decimal("-0.00")}, code: 2},
		{name: "Overflow", op: "$multiply", args: bson.A{decimal("9.99E+6144"), int32(10)}, want: decimal("Infinity")},
		{name: "Underflow", op: "$divide", args: bson.A{decimal("1E-6176"), int32(10)}, want: decimal("0E-6176")},
		{name: "InfinityCancellation", op: "$subtract", args: bson.A{decimal("Infinity"), decimal("Infinity")}, want: decimal("NaN")},
		{name: "DateAdd", op: "$add", args: bson.A{primitive.DateTime(1000), decimal("2.5")}, want: primitive.DateTime(1002)},
		{name: "DateLast", op: "$add", args: bson.A{decimal("2.5"), int32(1), primitive.DateTime(1000)}, want: primitive.DateTime(1004)},
		{name: "DateSubtract", op: "$subtract", args: bson.A{primitive.DateTime(1000), decimal("2.5")}, want: primitive.DateTime(998)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{tc.op, tc.args}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"result", tc.want}}}, res)
		})
	}
}

// TestAggregateDecimalMixedPrecision checks the exact BSON scale of mixed totals.
func TestAggregateDecimalMixedPrecision(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	values := bson.A{decimal("2"), 1.1, 2.2}
	for i, v := range values {
		_, err := collection.InsertOne(ctx, bson.M{"_id": i, "v": v})
		require.NoError(t, err)
	}
	totals := bson.M{"sum": bson.M{"$sum": "$v"}, "avg": bson.M{"$avg": "$v"}}
	literal := bson.M{"$literal": values}
	for name, stage := range map[string]bson.M{
		"group":      {"$group": bson.M{"_id": nil, "sum": totals["sum"], "avg": totals["avg"]}},
		"window":     {"$setWindowFields": bson.M{"output": totals}},
		"expression": {"$project": bson.M{"sum": bson.M{"$sum": literal}, "avg": bson.M{"$avg": literal}}},
	} {
		t.Run(name, func(t *testing.T) {
			cur, err := collection.Aggregate(ctx, bson.A{bson.M{"$sort": bson.M{"_id": 1}}, stage})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			count := len(values)
			if name == "group" {
				count = 1
			}
			require.Len(t, rows, count)
			for _, row := range rows {
				require.Equal(t, decimal("5.300000000000000266453525910037570"), row["sum"])
				require.Equal(t, decimal("1.766666666666666755484508636679190"), row["avg"])
			}
		})
	}
}

// TestAggregateDecimalSumAverage verifies decimal accumulation across stages.
func TestAggregateDecimalSumAverage(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", decimal("1.20")}},
		bson.D{{"_id", 2}, {"value", int64(9007199254740993)}},
		bson.D{{"_id", 3}, {"value", int64(-9007199254740991)}},
		bson.D{{"_id", 4}, {"value", "ignored"}},
		bson.D{{"_id", 5}, {"value", 0.1}},
		bson.D{{"_id", 6}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		pipeline bson.A
		avg      primitive.Decimal128
	}{
		{
			"Group",
			bson.A{bson.D{{"$group", bson.D{
				{"_id", nil}, {"sum", bson.D{{"$sum", "$value"}}}, {"avg", bson.D{{"$avg", "$value"}}},
				{"constantSum", bson.D{{"$sum", decimal("0.10")}}}, {"constantAvg", bson.D{{"$avg", decimal("0.10")}}},
			}}}},
			decimal("0.8250000000000000013877787807814455"),
		},
		{
			"Window",
			bson.A{
				bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"_id", 1}}},
					{"output", bson.D{{"sum", bson.D{{"$sum", "$value"}}}, {"avg", bson.D{{"$avg", "$value"}}}}},
				}}},
				bson.D{{"$match", bson.D{{"_id", 1}}}},
			},
			decimal("0.8250000000000000013877787807814455"),
		},
		{
			"Expression",
			bson.A{
				bson.D{{"$match", bson.D{{"_id", 1}}}},
				bson.D{{"$project", bson.D{
					{"sum", bson.D{{"$sum", bson.D{{"$literal", bson.A{decimal("1.20"), "ignored", int32(2), 0.1}}}}}},
					{"avg", bson.D{{"$avg", bson.A{"$value", "$missing", int32(2), 0.1}}}},
				}}},
			},
			decimal("1.100000000000000001850371707708594"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, tc.pipeline)
			require.NoError(t, err)
			var res []bson.D
			require.NoError(t, cursor.All(ctx, &res))
			require.Len(t, res, 1)
			fields := res[0].Map()
			require.Equal(t, decimal("3.300000000000000005551115123125782"), fields["sum"])
			require.Equal(t, tc.avg, fields["avg"])
			if tc.name == "Group" {
				require.Equal(t, decimal("0.60"), fields["constantSum"])
				require.Equal(t, decimal("0.10"), fields["constantAvg"])
			}
		})
	}
}

// TestAggregateDecimalRounding checks Decimal128 rounding and remainder.
func TestAggregateDecimalRounding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"negative", decimal("-0.12")}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op string
		args     bson.A
		want     string
		code     int32
	}{
		{name: "Abs", op: "$abs", args: bson.A{decimal("-0.000")}, want: "0.000"},
		{name: "Ceil", op: "$ceil", args: bson.A{"$negative"}, want: "-0"},
		{name: "Floor", op: "$floor", args: bson.A{"$negative"}, want: "-1"},
		{name: "CeilWide", op: "$ceil", args: bson.A{decimal("1E+100")}, want: "NaN"},
		{name: "FloorIntegral", op: "$floor", args: bson.A{decimal("1E+4")}, want: "10000"},
		{name: "RoundTie", op: "$round", args: bson.A{decimal("2.345"), 2}, want: "2.34"},
		{name: "RoundPad", op: "$round", args: bson.A{decimal("2.3"), 3}, want: "2.300"},
		{name: "RoundNaN", op: "$round", args: bson.A{decimal("NaN"), 2}, want: "NaN"},
		{name: "RoundWide", op: "$round", args: bson.A{decimal("1E+100"), 2}, want: "1.000000000000000000000000000000000E+100"},
		{name: "RoundPlace", op: "$round", args: bson.A{decimal("2.345"), decimal("2.00")}, want: "2.34"},
		{name: "TruncNegZero", op: "$trunc", args: bson.A{"$negative", 0}, want: "-0"},
		{name: "TruncInteger", op: "$trunc", args: bson.A{decimal("-149"), -2}, want: "-1E+2"},
		{name: "Mod", op: "$mod", args: bson.A{decimal("-3.45"), 2}, want: "-1.45"},
		{name: "ModLarge", op: "$mod", args: bson.A{decimal("1E+100"), 3}, want: "1"},
		{name: "ModZero", op: "$mod", args: bson.A{decimal("1"), decimal("-0")}, code: 5733415},
		{name: "ModSignedZero", op: "$mod", args: bson.A{decimal("-4.00"), 2}, want: "-0.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{tc.op, tc.args}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"result", decimal(tc.want)}}}, res)
		})
	}
}

// TestAggregateDecimalTranscendentals checks precision and domains for Decimal128.
func TestAggregateDecimalTranscendentals(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"two", decimal("2")}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op string
		args     bson.A
		want     string
		code     int32
	}{
		{name: "Sqrt", op: "$sqrt", args: bson.A{"$two"}, want: "1.414213562373095048801688724209698"},
		{name: "ExactSqrt", op: "$sqrt", args: bson.A{decimal("4.00")}, want: "2.0"},
		{name: "SqrtNegative", op: "$sqrt", args: bson.A{decimal("-1")}, code: 28714},
		{name: "SqrtNegativeZero", op: "$sqrt", args: bson.A{decimal("-0.000")}, want: "-0.00"},
		{name: "Exp", op: "$exp", args: bson.A{decimal("1")}, want: "2.718281828459045235360287471352662"},
		{name: "ExpOverflow", op: "$exp", args: bson.A{decimal("1E+100")}, want: "Infinity"},
		{name: "ExpUnderflow", op: "$exp", args: bson.A{decimal("-1E+100")}, want: "0E-6176"},
		{name: "Ln", op: "$ln", args: bson.A{"$two"}, want: "0.6931471805599453094172321214581766"},
		{name: "LnOne", op: "$ln", args: bson.A{decimal("1.00")}, want: "0"},
		{name: "LnZero", op: "$ln", args: bson.A{decimal("0")}, code: 28766},
		{name: "Log10", op: "$log10", args: bson.A{"$two"}, want: "0.3010299956639811952137388947244930"},
		{name: "Log10Tiny", op: "$log10", args: bson.A{decimal("1E-6176")}, want: "-6176"},
		{name: "Log10Negative", op: "$log10", args: bson.A{decimal("-1")}, code: 28761},
		{name: "MixedLog", op: "$log", args: bson.A{int32(8), "$two"}, want: "3"},
		{name: "LogFraction", op: "$log", args: bson.A{decimal("2"), int32(3)}, want: "0.6309297535714574370995271143427607"},
		{name: "LogBadBase", op: "$log", args: bson.A{"$two", decimal("1.00")}, code: 28759},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{tc.op, tc.args}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"result", decimal(tc.want)}}}, res)
		})
	}
}

func TestDecimalLogNaN(t *testing.T) {
	ctx, c := setup.Setup(t)
	nan, err := primitive.ParseDecimal128("NaN")
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.M{"v": nan})
	require.NoError(t, err)
	cursor, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{
		"ln": bson.M{"$ln": "$v"}, "log10": bson.M{"$log10": "$v"},
		"log": bson.M{"$log": bson.A{"$v", 2}}, "base": bson.M{"$log": bson.A{2, "$v"}},
	}}})
	require.NoError(t, err)
	var rows []bson.Raw
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	for _, key := range []string{"ln", "log10", "log", "base"} {
		value := rows[0].Lookup(key)
		require.Equal(t, bson.TypeDouble, value.Type, key)
		require.True(t, math.IsNaN(value.Double()), key)
	}
}

// TestAggregateDecimalPower verifies Decimal128 power promotion and special values.
func TestAggregateDecimalPower(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "doc"}, {"two", decimal("2.00")}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name           string
		base, exponent any
		want           string
		code           int32
	}{
		{name: "Integer", base: "$two", exponent: int32(3), want: "8.000000000000000000000000000000000"},
		{name: "NegativeInteger", base: decimal("-2"), exponent: decimal("-3"), want: "-0.1250000000000000000000000000000000"},
		{name: "Fractional", base: int32(2), exponent: decimal("0.5"), want: "1.414213562373095048801688724209698"},
		{name: "NegativeFractional", base: decimal("-2"), exponent: decimal("0.5"), want: "NaN"},
		{name: "ZeroToNegative", base: decimal("-0"), exponent: int32(-1), code: 28764},
		{name: "ZeroToZero", base: decimal("0"), exponent: decimal("0"), want: "1.000000000000000000000000000000000"},
		{name: "NaNToZero", base: decimal("NaN"), exponent: decimal("0"), want: "1.000000000000000000000000000000000"},
		{name: "OneToNaN", base: decimal("1"), exponent: decimal("NaN"), want: "1.000000000000000000000000000000000"},
		{name: "NegativeZero", base: decimal("-0.00"), exponent: int32(3), want: "0E-6176"},
		{name: "NegativeInfinityFractional", base: decimal("-Infinity"), exponent: decimal("0.5"), want: "Infinity"},
		{name: "NegativeInfinityOdd", base: decimal("-Infinity"), exponent: int32(3), want: "-Infinity"},
		{name: "NegativeOneInfinity", base: decimal("-1"), exponent: decimal("Infinity"), want: "1.000000000000000000000000000000000"},
		{name: "Overflow", base: decimal("2"), exponent: decimal("1E+100"), want: "Infinity"},
		{name: "Underflow", base: decimal("2"), exponent: decimal("-1E+100"), want: "0E-6176"},
		{name: "CloseToOne", base: decimal("1.000000000000000000000000000000001"), exponent: decimal("1E+30"), want: "1.001000500166708341668055753993058"},
		{
			name: "TinyBase", base: decimal("1E-6176"), exponent: decimal("0.5"),
			want: "9.999999999999999999999999999999999E-3089",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{"$pow", bson.A{tc.base, tc.exponent}}}}}}},
			})
			var res []bson.D
			if err == nil {
				err = cursor.All(ctx, &res)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"result", decimal(tc.want)}}}, res)
		})
	}
}

func TestAggregateConvertEvaluationOrder(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "zero": 0, "input": "42", "invalidTarget": false})
	require.NoError(t, err)

	decimalTarget, err := primitive.ParseDecimal128("16.000")
	require.NoError(t, err)
	fractionalTarget, err := primitive.ParseDecimal128("16.00000000000000000000000000000001")
	require.NoError(t, err)

	divideByZero := bson.M{"$divide": bson.A{1, "$zero"}}
	for _, tc := range []struct {
		name                  string
		input, target, format any
		want                  any
		code                  int32
	}{
		{name: "NullInputAndTarget", input: "$missing", want: "no input"},
		{name: "NullTarget", input: "$input", format: false},
		{name: "InvalidFormatWithNullInput", input: "$missing", target: "int", format: false, want: "no input"},
		{name: "FormatExpressionErrorWithNullInput", input: "$missing", target: "int", format: divideByZero, code: 2},
		{name: "InputExpressionErrorWithNullTarget", input: divideByZero, code: 2},
		{name: "InputExpressionErrorBeforeTargetValidation", input: divideByZero, target: "$invalidTarget", code: 2},
		{name: "TargetValidationBeforeFormatValidation", input: "$input", target: "$invalidTarget", format: "invalid", code: 9},
		{name: "TargetObjectWithoutType", input: "$input", target: bson.M{"subtype": 4}, code: 9},
		{name: "InvalidFormatWithoutBinaryConversion", input: "$input", target: "int", format: "invalid", code: 4341125},
		{name: "InvalidFormatTypeWithoutBinaryConversion", input: "$input", target: "int", format: false, code: 4341114},
		{name: "DecimalTarget", input: "$input", target: decimalTarget, want: int32(42)},
		{name: "DecimalObjectTarget", input: "$input", target: bson.M{"type": decimalTarget}, want: int32(42)},
		{name: "FractionalDecimalTarget", input: "$input", target: fractionalTarget, code: 9},
		{name: "OutOfRangeTarget", input: "$input", target: int64(1) << 32, code: 9},
		{name: "UnknownNumericTarget", input: "$input", target: 20, code: 9},
		{name: "UnknownNamedTarget", input: "$input", target: "doesNotExist", code: 2},
		{name: "QueryOnlyTargetAlias", input: "$input", target: "number", code: 2},
		{name: "ValidUnsupportedNamedTarget", input: "$input", target: "array", want: "conversion failed"},
		{name: "ValidUnsupportedNumericTarget", input: "$input", target: 4, want: "conversion failed"},
		{name: "ValidUnsupportedTargetWithoutInput", input: "$missing", target: "timestamp", want: "no input"},
		{name: "JavascriptTarget", input: "$input", target: "javascript", want: "conversion failed"},
		{name: "MissingNamedTarget", input: "$input", target: "missing", want: "conversion failed"},
		{name: "MissingNumericTarget", input: "$input", target: 0, want: "conversion failed"},
		{name: "RecoverableConversionError", input: "invalid", target: "int", format: "$missing", want: "conversion failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{
				"input": tc.input, "to": tc.target, "format": tc.format,
				"onNull": "no input", "onError": "conversion failed",
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"result": bson.M{"$convert": spec}}},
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
			require.Contains(t, rows[0], "result")
			require.Equal(t, tc.want, rows[0]["result"])
		})
	}
}

func TestAggregateConvertProjectionPreparation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "key": "42", "zero": 0})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		emptyInput bool
		expression bson.M
		want       any
		code       int32
	}{
		{name: "ReadsOnlyActualDocuments", expression: bson.M{"$convert": bson.M{"input": "$key", "to": "int"}}, want: int32(42)},
		{name: "NestedShortcutReadsActualDocument", expression: bson.M{"$eq": bson.A{42, bson.M{"$toInt": "$key"}}}, want: true},
		{name: "EmptyInputDefersDependentError", emptyInput: true, expression: bson.M{"$convert": bson.M{"input": "$key", "to": false}}},
		{name: "EmptyInputStillFoldsConstants", emptyInput: true, expression: bson.M{"$convert": bson.M{"input": "42", "to": false}}, code: 9},
		{name: "EmptyInputStillRejectsUnknownOption", emptyInput: true, expression: bson.M{"$convert": bson.M{"input": "$key", "to": "int", "unknown": true}}, code: 9},
		{name: "EmptyInputStillRejectsNestedUnknownOption", emptyInput: true, expression: bson.M{"$eq": bson.A{42, bson.M{"$convert": bson.M{"input": "$key", "to": "int", "unknown": true}}}}, code: 9},
		{name: "RuntimeErrorBeforeTargetValidation", expression: bson.M{"$convert": bson.M{"input": bson.M{"$divide": bson.A{1, "$zero"}}, "to": false}}, code: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := bson.A{}
			if tc.emptyInput {
				pipeline = append(pipeline, bson.M{"$match": bson.M{"_id": 0}})
			}
			pipeline = append(pipeline, bson.M{"$project": bson.M{"result": tc.expression}})
			cursor, err := collection.Aggregate(ctx, pipeline)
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
			if tc.emptyInput {
				require.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0]["result"])
		})
	}
}

func mongoVersionAtLeast(t *testing.T, ctx context.Context, collection *mongo.Collection, major, minor int) bool {
	t.Helper()
	var info struct {
		VersionArray []int `bson:"versionArray"`
	}
	require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"buildInfo", 1}}).Decode(&info))
	require.GreaterOrEqual(t, len(info.VersionArray), 2)
	return info.VersionArray[0] > major || info.VersionArray[0] == major && info.VersionArray[1] >= minor
}

func TestAggregateConvertBase(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("Explicit bases require MongoDB 8.3 or later")
	}
	decimalBase, err := primitive.ParseDecimal128("16.0")
	require.NoError(t, err)
	decimalResult, err := primitive.ParseDecimal128("255")
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.M{"_id": 1, "digits": "ff", "base": decimalBase})
	require.NoError(t, err)

	for _, tc := range []struct {
		name        string
		input, base any
		target      string
		want        any
		code        int32
	}{
		{name: "DynamicHex", input: "$digits", target: "int", base: "$base", want: int32(255)},
		{name: "SignedBinaryLong", input: "-101", target: "long", base: 2, want: int64(-5)},
		{name: "OctalDouble", input: "17", target: "double", base: 8, want: 15.0},
		{name: "HexDecimal", input: "FF", target: "decimal", base: 16, want: decimalResult},
		{name: "FormatHex", input: int64(-4294967295), target: "string", base: 16, want: "-FFFFFFFF"},
		{name: "FormatBinary", input: 5.0, target: "string", base: 2, want: "101"},
		{name: "FormatDecimal128", input: decimalResult, target: "string", base: 8, want: "377"},
		{name: "NullBase", input: "1.25", target: "double", want: 1.25},
		{name: "ExplicitDecimalBaseRejectsFraction", input: "1.25", target: "double", base: 10, want: "bad"},
		{name: "FractionalNumber", input: 1.25, target: "string", base: 16, want: "bad"},
		{name: "DoubleOutsideInt32", input: float64(2147483648), target: "string", base: 16, want: "bad"},
		{name: "UnsignedPrefix", input: "0xff", target: "int", base: 16, want: "bad"},
		{name: "SignedPrefix", input: "-0xff", target: "int", base: 16, want: int32(-255)},
		{name: "InvalidDigit", input: "19", target: "long", base: 8, want: "bad"},
		{name: "LongOverflow", input: "8000000000000000", target: "decimal", base: 16, want: "bad"},
		{name: "IntOverflow", input: "80000000", target: "int", base: 16, want: "bad"},
		{name: "IntOverflowWithoutFallback", input: "80000000", target: "int", base: 16, code: 241},
		{name: "UnsupportedBase", input: true, target: "string", base: 4, code: 3501301},
		{name: "NonintegerBase", input: true, target: "string", base: 2.5, code: 3501300},
		{name: "StringBase", input: "$digits", target: "string", base: "16", code: 3501300},
		{name: "IgnoredBase", input: true, target: "string", base: 16, want: "true"},
		{name: "NullInputSkipsValidation", input: "$missing", target: "int", base: "16", want: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{"input": tc.input, "to": tc.target, "base": tc.base, "onError": "bad", "onNull": "missing"}
			if tc.code == 241 {
				delete(spec, "onError")
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"result": bson.M{"$convert": spec}}},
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
			require.Equal(t, tc.want, rows[0]["result"])
		})
	}
}

func TestAggregateConvertCompositeString(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("Composite string conversions require MongoDB 8.3 or later")
	}
	decimal, err := primitive.ParseDecimal128("1.2300")
	require.NoError(t, err)
	id, err := primitive.ObjectIDFromHex("507f1f77bcf86cd799439011")
	require.NoError(t, err)
	date := time.Date(2024, 1, 2, 3, 4, 5, 6000000, time.UTC)
	timestamp := primitive.Timestamp{T: 4294967295, I: 42}
	pattern := primitive.Regex{Pattern: "a/b", Options: "im"}
	_, err = collection.InsertOne(ctx, bson.D{
		{"_id", 1},
		{"object", bson.D{{"z", bson.A{1, "x", nil, bson.D{{"flag", true}}}}, {"a b", "a\"b"}}},
		{"array", bson.A{id, date, decimal, primitive.Binary{Subtype: 128, Data: []byte{0xab, 0x0c}}, pattern, timestamp}},
		{"floats", bson.A{1.234567890123, 1234567.0, math.Inf(1), math.Inf(-1), math.NaN(), math.Copysign(0, -1)}},
		{"regex", pattern},
		{"escaped", bson.A{"<a>\n\t\\\"é\x00\x7f\u0085"}},
		{"timestamp", timestamp},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		input any
		want  string
	}{
		{name: "OrderedDocument", input: "$object", want: `{"z":[1,"x",null,{"flag":true}],"a b":"a\"b"}`},
		{name: "NestedBSONTypes", input: "$array", want: `["507f1f77bcf86cd799439011","2024-01-02T03:04:05.006Z",1.2300,"qww=","/a/b/im","Timestamp(4294967295, 42)"]`},
		{name: "NestedFloats", input: "$floats", want: `[1.234567890123,1234567,"Infinity","-Infinity","NaN",-0]`},
		{name: "EscapedStrings", input: "$escaped", want: `["<a>\n\t\\\"é\u0000\u007f\u0085"]`},
		{name: "RegularExpression", input: "$regex", want: "/a/b/im"},
		{name: "Timestamp", input: "$timestamp", want: "Timestamp(4294967295, 42)"},
		{name: "ConstantEmptyDocument", input: bson.D{}, want: "{}"},
		{name: "ConstantEmptyArray", input: bson.M{"$literal": bson.A{}}, want: "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{
					"short":    bson.M{"$toString": tc.input},
					"explicit": bson.M{"$convert": bson.M{"input": tc.input, "to": "string"}},
				}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0]["short"])
			require.Equal(t, tc.want, rows[0]["explicit"])
		})
	}
}

func TestAggregateConvertJSONContainer(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("JSON container conversions require MongoDB 8.3 or later")
	}
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "json": `{"z":0,"a":2,"z":3,"$oid":"text"}`})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, input string
		target      any
		want        any
		code        int32
	}{
		{name: "PreserveOrderAndKeepLastDuplicate", input: "$json", target: "object", want: bson.D{{"z", int32(3)}, {"a", int32(2)}, {"$oid", "text"}}},
		{name: "NumbersAndNestedContainers", input: `[1,2147483648,1.0,1e2,9223372036854775808,-9223372036854775808,null,true,{"x":["é"]}]`, target: 4, want: bson.A{int32(1), int64(2147483648), 1.0, 100.0, float64(9223372036854775808), int64(math.MinInt64), nil, true, bson.D{{"x", bson.A{"é"}}}}},
		{name: "EmptyArray", input: " [] ", target: "array", want: bson.A{}},
		{name: "EmptyObject", input: "\uFEFF{}", target: "object", want: bson.D{}},
		{name: "WrongRoot", input: `{}`, target: "array", want: "bad"},
		{name: "ScalarRoot", input: `1`, target: "array", want: "bad"},
		{name: "EmbeddedNullKey", input: `{"a\u0000b":1}`, target: "object", want: "bad"},
		{name: "DuplicateEscapedKey", input: `{"a":1,"\u0061":2}`, target: "object", want: bson.D{{"a", int32(2)}}},
		{name: "InvalidSurrogate", input: `["\uD800"]`, target: "array", want: "bad"},
		{name: "ValidSurrogate", input: `["\uD83D\uDE00"]`, target: "array", want: bson.A{"😀"}},
		{name: "NumberOverflow", input: `[1e999]`, target: "array", want: "bad"},
		{name: "DepthLimit", input: strings.Repeat("[", 201) + strings.Repeat("]", 201), target: "array", want: "bad"},
		{name: "TrailingContent", input: `[] []`, target: "array", want: "bad"},
		{name: "TrailingCommaWithoutFallback", input: `{"x":1,}`, target: "object", code: 241},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{"input": tc.input, "to": tc.target}
			if tc.code == 0 {
				spec["onError"] = "bad"
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "result": bson.M{"$convert": spec}}},
			})
			var rows []bson.D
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
			require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
		})
	}
}

func TestAggregateConvertVectorBinary(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("Vector conversion requires MongoDB 8.3 or later")
	}
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "values": bson.A{1.5, 1, -2}, "order": "big"})
	require.NoError(t, err)
	vector := func(data ...byte) primitive.Binary {
		return primitive.Binary{Subtype: 9, Data: data}
	}
	for _, tc := range []struct {
		name                       string
		input, target, order, want any
		code                       int32
	}{
		{name: "EncodePacked", input: bson.A{true, 0, 1, false}, target: "binData", want: vector(0x10, 4, 0xa0)},
		{name: "EncodeInt8", input: bson.A{1, -2, 127}, target: "binData", want: vector(3, 0, 1, 0xfe, 127)},
		{name: "IntegralDoubleUsesInt8", input: bson.A{1.0, 0.0}, target: "binData", want: vector(3, 0, 1, 0)},
		{name: "EncodeFloatBig", input: "$values", target: "binData", order: "$order", want: vector(0x27, 0, 0x3f, 0xc0, 0, 0, 0x3f, 0x80, 0, 0, 0xc0, 0, 0, 0)},
		{name: "EncodeFloatLittle", input: bson.A{1.5}, target: bson.M{"type": "binData", "subtype": 9}, want: vector(0x27, 0, 0, 0, 0xc0, 0x3f)},
		{name: "EmptyArray", input: bson.A{}, target: "binData", want: vector(0x10, 0)},
		{name: "DecodeEmptyBinary", input: vector(), target: "array", want: bson.A{}},
		{name: "DecodePacked", input: vector(0x10, 4, 0xaf), target: "array", want: bson.A{true, false, true, false}},
		{name: "DecodeInt8", input: vector(3, 0, 0x80, 0xfe, 0x7f), target: "array", want: bson.A{int32(-128), int32(-2), int32(127)}},
		{name: "DecodeBigEndian", input: vector(0x27, 0, 0x3f, 0xc0, 0, 0), target: "array", order: "big", want: bson.A{1.5}},
		{name: "DecodeInfinity", input: vector(0x27, 0, 0, 0, 0x80, 0x7f), target: "array", want: bson.A{math.Inf(1)}},
		{name: "RejectBooleanInInt8Vector", input: bson.A{true, -2}, target: "binData", code: 16003},
		{name: "RejectBooleanInFloatVector", input: bson.A{true, 1.5}, target: "binData", code: 16005},
		{name: "RejectLargeInteger", input: bson.A{128}, target: "binData", want: "bad"},
		{name: "RejectInt64", input: bson.A{int64(1)}, target: "binData", want: "bad"},
		{name: "RejectWrongSubtype", input: primitive.Binary{Data: []byte{3, 0, 1}}, target: "array", want: "bad"},
		{name: "InvalidHeader", input: vector(3), target: "array", code: 10506601},
		{name: "InvalidElementType", input: vector(1, 0, 1), target: "array", code: 10506600},
		{name: "InvalidPadding", input: vector(3, 1, 1), target: "array", code: 10506606},
		{name: "IncompleteFloat", input: vector(0x27, 0, 1), target: "array", code: 10506602},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{"input": tc.input, "to": tc.target, "byteOrder": tc.order, "onError": "bad"}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "result": bson.M{"$convert": spec}}},
			})
			var rows []bson.D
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
			require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
		})
	}
}

func TestAggregateConvertVectorLimits(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("Vector conversion requires MongoDB 8.3 or later")
	}
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		count    int
		onlySize bool
		getMore  bool
		code     int32
	}{
		{name: "AboveSearchDimensionLimit", count: 4104, onlySize: true},
		{name: "OverBSONLimit", count: 2000000, code: 10334},
		{name: "OverBSONLimitOnGetMore", count: 2000000, getMore: true, code: 10334},
		{name: "LargeIntermediate", count: 2000000, onlySize: true},
		{name: "AboveFormerMemoryLimit", count: 6553601, onlySize: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := collection.Database().Client().StartSession()
			require.NoError(t, err)
			defer session.EndSession(ctx)
			ctx := mongo.NewSessionContext(ctx, session)
			data := make([]byte, 2+(tc.count+7)/8)
			data[0], data[1] = 0x10, byte((8-tc.count%8)%8)
			var value any = bson.M{"$convert": bson.M{
				"input": primitive.Binary{Subtype: 9, Data: data}, "to": "array", "onError": "fallback",
			}}
			if tc.onlySize {
				value = bson.M{"$size": value}
			}
			opts := options.Aggregate()
			if tc.getMore {
				opts.SetBatchSize(0)
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "result": value}},
			}, opts)
			var rows []bson.M
			if tc.getMore {
				require.NoError(t, err)
				require.NotZero(t, cursor.ID())
				defer cursor.Close(ctx)
				command := bson.D{{"getMore", cursor.ID()}, {"collection", collection.Name()}, {"batchSize", 1}}
				_, err = collection.Database().RunCommand(ctx, command).Raw()
			} else if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.M{{"result": int32(tc.count)}}, rows)
		})
	}
}

func TestAggregateConvertNaNPayload(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name              string
		double            uint64
		high, low         uint64
		wantHigh, wantLow uint64
		wantDouble        uint64
	}{
		{"Quiet", 0x7ff8000000000042, 0x7c00000000840000, 0x4000000000000000,
			0x7c00000000000002, 0x1000000000000000, 0x7ff8000010800008},
		{"NegativeQuiet", 0xfff923456789abcd, 0xfc00123456789abc, 0xdeadbeef12345678,
			0xfc00091a2b3c4d5e, 0x6800000000000000, 0xfffa468acf13579b},
		{"Signaling", 0x7ff0000000000042, 0x7e00123456789abc, 0xdeadbeef12345678,
			0x7c00000000000002, 0x1000000000000000, 0},
		{"NoncanonicalDecimal", 0xfff8000000000000, 0xfc003fffffffffff, 0xffffffffffffffff,
			0xfc00000000000000, 0, 0xfff8000000000000},
		{"MaximumBinaryPayload", 0x7fffffffffffffff, 0x7c00314dc6448d93, 0x38c15b09ffffffff,
			0x7c00000000000000, 0, 0x7ffe29b8c891b267},
		{"MaximumConvertiblePayload", 0x7ffe29b8c891b267, 0x7c00314dc6448d93, 0x3800000000000000,
			0x7c00314dc6448d93, 0x3800000000000000, 0x7ffe29b8c891b267},
		{"FirstNoncanonicalPayload", 0x7ff8000000000000, 0x7c00314dc6448d93, 0x38c15b0a00000000,
			0x7c00000000000000, 0, 0x7ff8000000000000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Database().Aggregate(ctx, bson.A{
				bson.M{"$documents": bson.A{bson.M{
					"double": math.Float64frombits(tc.double), "decimal": primitive.NewDecimal128(tc.high, tc.low),
				}}},
				bson.M{"$project": bson.M{
					"asDecimal": bson.M{"$toDecimal": "$double"},
					"asDouble":  bson.M{"$convert": bson.M{"input": "$decimal", "to": "double", "onError": "invalid"}},
				}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			high, low := rows[0]["asDecimal"].(primitive.Decimal128).GetBytes()
			require.Equal(t, tc.wantHigh, high)
			require.Equal(t, tc.wantLow, low)
			if tc.wantDouble == 0 {
				require.Equal(t, "invalid", rows[0]["asDouble"])
			} else {
				require.Equal(t, tc.wantDouble, math.Float64bits(rows[0]["asDouble"].(float64)))
			}
		})
	}
}

func TestAggregateDecimalPowerExtremeRounding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	for _, tc := range []struct {
		name, base, exponent, want string
	}{
		{"NearOneSeries", "1.00000000368934881", "1000000000.1", "40.01877838444152712136334668719346"},
		{"NearOneFixedPoint", "0.9999999963106511920637369", "3820000000000.75", "2.249891290439264990856011573551527E-6121"},
		{"SubnormalScale", "7", "-7269.0974409269", "7.94328234773180183210981121183602E-6144"},
		{"NearOneAbove", "1.000000000000000000000000000000001", "1000000000000000000000000000000.1", "1.001000500166708341668055753993058"},
		{"NearOneBelow", "0.9999999999999999999999999999999999", "-10000000000000000000000000000000.1", "1.001000500166708341668055753993058"},
		{"MaximumDecadeRoot", "1E+6144", "0.5", "1.000000000000000000000000000000000E+3072"},
		{"HugeBaseCubeRoot", "9.999999999999999999999999999999999E+6144", "0.3333333333333333333333333333333333", "2.154434690031883721759293566518335E+2048"},
		{"NearUpperLimit", "2", "20409.25", "6.258049659895684165843448134050175E+6143"},
		{"NearLowerLimit", "2", "-20513.25", "8E-6176"},
		{"SubnormalRoundedUp", "10", "-6176.25", "1E-6176"},
		{"SubnormalRoundedDown", "10", "-6176.5", "0E-6176"},
		{"HugeFractionalExponent", "2", "1000000000000000000000000000000.1", "Infinity"},
		{"HugeNegativeFractionalExponent", "2", "-1000000000000000000000000000000.1", "0E-6176"},
		{"TinyFractionalExponent", "2", "1E-6176", "1.000000000000000000000000000000000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Database().Aggregate(ctx, bson.A{
				bson.M{"$documents": bson.A{bson.M{}}},
				bson.M{"$project": bson.M{"result": bson.M{"$pow": bson.A{decimal(tc.base), decimal(tc.exponent)}}}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, decimal(tc.want), rows[0]["result"])
		})
	}
}

func TestFieldExpressionsDeferEvaluation(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	divide := bson.M{"$divide": bson.A{1, 0}}
	for _, tc := range []struct {
		name       string
		expression bson.M
		id         int
		want       []bson.M
		code       int32
	}{
		{"GetFieldNameOnEmptyInput", bson.M{"$getField": bson.M{"field": divide, "input": bson.M{"key": 1}}}, 2, nil, 0},
		{"GetFieldShorthandOnEmptyInput", bson.M{"$getField": divide}, 2, nil, 0},
		{"GetFieldNameOnDocument", bson.M{"$getField": bson.M{"field": divide, "input": bson.M{"key": 1}}}, 1, nil, 2},
		{"GetFieldChecksNameBeforeInput", bson.M{"$getField": bson.M{"field": 1, "input": divide}}, 1, nil, 3041704},
		{"GetFieldNestedSyntaxOnEmptyInput", bson.M{"$getField": bson.M{"field": "key", "input": bson.M{"$nope": 1}}}, 2, nil, 168},
		{"SetFieldValueOnEmptyInput", bson.M{"$setField": bson.M{"field": "key", "input": bson.M{}, "value": divide}}, 2, nil, 0},
		{"SetFieldValueOnDocument", bson.M{"$setField": bson.M{"field": "key", "input": bson.M{}, "value": divide}}, 1, nil, 2},
		{"SetFieldNullSkipsValue", bson.M{"$setField": bson.M{"field": "key", "input": nil, "value": divide}}, 1, []bson.M{{"value": nil}}, 0},
		{"SetFieldMissingSkipsValue", bson.M{"$setField": bson.M{"field": "key", "input": "$missing", "value": divide}}, 1, []bson.M{{"value": nil}}, 0},
		{"SetFieldChecksInputBeforeValue", bson.M{"$setField": bson.M{"field": "key", "input": 1, "value": divide}}, 1, nil, 4161105},
		{"SetFieldNestedSyntaxOnEmptyInput", bson.M{"$setField": bson.M{"field": "key", "input": nil, "value": bson.M{"$nope": 1}}}, 2, nil, 168},
		{"UnsetFieldInputOnEmptyInput", bson.M{"$unsetField": bson.M{"field": "key", "input": divide}}, 2, nil, 0},
		{"UnsetFieldInputOnDocument", bson.M{"$unsetField": bson.M{"field": "key", "input": divide}}, 1, nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"_id": tc.id}
			projection := bson.M{"_id": false, "value": tc.expression}
			for _, aggregate := range []bool{false, true} {
				var cursor *mongo.Cursor
				var err error
				if aggregate {
					cursor, err = coll.Aggregate(ctx, bson.A{
						bson.M{"$match": filter}, bson.M{"$project": projection},
					})
				} else {
					cursor, err = coll.Find(ctx, filter, options.Find().SetProjection(projection))
				}
				var docs []bson.M
				if err == nil {
					err = cursor.All(ctx, &docs)
				}
				if tc.code != 0 {
					var commandError mongo.CommandError
					require.ErrorAs(t, err, &commandError, "aggregate=%t", aggregate)
					require.Equal(t, tc.code, commandError.Code, "aggregate=%t", aggregate)
					continue
				}
				require.NoError(t, err, "aggregate=%t", aggregate)
				require.ElementsMatch(t, tc.want, docs)
			}
		})
	}
}

func TestAggregateDoubleString(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	for _, tc := range []struct {
		name, input string
		want        any
	}{
		{"Fraction", "+.25e+2", 25.0},
		{"TrailingPoint", "1.", 1.0},
		{"NegativeZero", "-0e-500", math.Copysign(0, -1)},
		{"MinimumNormal", "2.2250738585072014e-308", 0x1p-1022},
		{"ExactSubnormal", strconv.FormatFloat(math.SmallestNonzeroFloat64, 'f', 1074, 64), nil},
		{"RoundedHex", "+0x1.8p-1074", nil},
		{"HexUnderflow", "-0x1p-1075", nil},
		{"TextNaNPayload", "nan(bad!)", math.Float64frombits(0x7ff8000000000000)},
		{"UnclosedNaN", "nan(42", nil},
		{"NaNTrailing", "nan(42)xyz", nil},
		{"NaNPayloadWithSpace", "nan( )", math.Float64frombits(0x7ff8000000000000)},
		{"HexNaNPayload", "nan(0x2a)", math.Float64frombits(0x7ff800000000002a)},
		{"Subnormal", "1e-320", nil},
		{"Underflow", "-1e-500", nil},
		{"Overflow", "1e309", nil},
		{"Infinity", "+Infinity", math.Inf(1)},
		{"ShortInfinity", "-inf", math.Inf(-1)},
		{"NaN", "NaN", math.Float64frombits(0x7ff8000000000000)},
		{"SignedNaN", "-NaN", math.Float64frombits(0xfff8000000000000)},
		{"Hex", "0x1p2", nil},
		{"NegativeHex", "-0x1p2", -4.0},
		{"PositiveHex", "+0x1p2", 4.0},
		{"UpperHex", "0X1p2", 4.0},
		{"SignedHexInteger", "-0x10", -16.0},
		{"SignedHexFraction", "+0x1.8", 1.5},
		{"SignedHexSubnormal", "+0x1p-1074", math.SmallestNonzeroFloat64},
		{"NaNPayload", "nan(42)", math.Float64frombits(0x7ff800000000002a)},
		{"PlusNaN", "+nan", math.Float64frombits(0x7ff8000000000000)},
		{"ZeroExponent", "0.00e-9999", 0.0},
		{"ZeroExponentPositive", "0e+9999", 0.0},
		{"NegativeSubnormal", "-2.225073858507201e-308", nil},
		{"Separator", "1_000.0", nil},
		{"LeadingSpace", " 2", nil},
		{"TrailingSpace", "2 ", nil},
		{"Empty", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := coll.InsertOne(ctx, bson.M{"_id": tc.name, "s": tc.input})
			require.NoError(t, err)
			for _, input := range []any{tc.input, "$s"} {
				expr := bson.M{"$convert": bson.M{"input": input, "to": "double", "onError": "invalid"}}
				var got bson.M
				err := coll.FindOne(ctx, bson.M{"_id": tc.name}, options.FindOne().SetProjection(bson.M{"v": expr})).Decode(&got)
				require.NoError(t, err)
				if tc.want == nil {
					require.Equal(t, "invalid", got["v"])
					continue
				}
				require.IsType(t, float64(0), got["v"])
				v := got["v"].(float64)
				require.Equal(t, math.Float64bits(tc.want.(float64)), math.Float64bits(v))
			}
			if tc.want != nil {
				return
			}
			_, err = coll.Aggregate(ctx, bson.A{bson.M{"$match": bson.M{"_id": "absent"}}, bson.M{"$project": bson.M{"v": bson.M{"$toDouble": tc.input}}}})
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, int32(241), cmdErr.Code)
		})
	}
}

// TestAggregateConvertOptionOrder uses two different errors to expose the
// order of optimization and evaluation independently of BSON field order.
func TestAggregateConvertOptionOrder(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, coll, 8, 3) {
		t.Skip("Explicit bases require MongoDB 8.3 or later")
	}
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1, "zero": 0, "bad": "wrong"})
	require.NoError(t, err)
	check := func(t *testing.T, spec bson.D, id int, code int32) {
		t.Helper()
		projection := bson.M{"v": bson.M{"$convert": spec}}
		filter := bson.M{"_id": id}
		for _, aggregate := range []bool{false, true} {
			var cursor *mongo.Cursor
			var err error
			if aggregate {
				cursor, err = coll.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$project": projection}})
			} else {
				cursor, err = coll.Find(ctx, filter, options.Find().SetProjection(projection))
			}
			if err == nil {
				err = cursor.All(ctx, &[]bson.M{})
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, code, cmdErr.Code, "aggregate=%t, spec=%v: %s", aggregate, spec, cmdErr.Message)
		}
	}
	for _, phase := range []struct {
		name      string
		keys      []string
		zero, bad any
		id        int
	}{
		{"Optimize", []string{"input", "to", "base", "format", "onError", "onNull", "byteOrder"}, 0, "wrong", 2},
		{"Evaluate", []string{"to", "input", "base", "format", "byteOrder"}, "$zero", "$bad", 1},
	} {
		for i, first := range phase.keys {
			for _, second := range phase.keys[i+1:] {
				t.Run(phase.name+"/"+first+"Before"+second, func(t *testing.T) {
					for _, reverse := range []bool{false, true} {
						spec := bson.D{{second, bson.M{"$divide": bson.A{1, phase.zero}}}, {first, bson.M{"$toInt": phase.bad}}}
						if reverse {
							spec[0], spec[1] = spec[1], spec[0]
						}
						if first != "input" && second != "input" {
							spec = append(spec, bson.E{Key: "input", Value: 1})
						}
						if first != "to" && second != "to" {
							spec = append(spec, bson.E{Key: "to", Value: "int"})
						}
						check(t, spec, phase.id, 241)
					}
				})
			}
		}
	}

	for _, tc := range []struct {
		name string
		spec bson.D
		code int32
	}{
		{"TargetBeforeBase", bson.D{{"input", 1}, {"to", "unknown"}, {"base", 3}}, 2},
		{"BaseBeforeFormat", bson.D{{"input", 1}, {"to", "int"}, {"format", "unknown"}, {"base", 3}}, 3501301},
		{"FormatBeforeByteOrder", bson.D{{"input", 1}, {"to", "int"}, {"byteOrder", "unknown"}, {"format", "unknown"}}, 4341125},
		{"ByteOrderBeforeTargetValidation", bson.D{{"input", 1}, {"to", "unknown"}, {"byteOrder", bson.M{"$toInt": "$bad"}}}, 241},
	} {
		t.Run("Validate/"+tc.name, func(t *testing.T) { check(t, tc.spec, 1, tc.code) })
	}
}

// TestAggregateSlidingTotals verifies scale and type transitions as rows expire.
func TestAggregateSlidingTotals(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	d := func(v string) primitive.Decimal128 {
		n, err := primitive.ParseDecimal128(v)
		require.NoError(t, err)
		return n
	}
	cases := []struct{ values, sums, avgs bson.A }{
		{
			bson.A{d("1.20"), 1, 2, d("1")},
			bson.A{d("1.20"), d("2.20"), int32(3), d("3.00")},
			bson.A{d("1.20"), d("1.10"), 1.5, d("1.50")},
		},
		{
			bson.A{int64(1), int64(3000000000), int64(1), int64(2)},
			bson.A{int32(1), int64(3000000001), int64(3000000001), int32(3)},
			bson.A{1.0, 1500000000.5, 1500000000.5, 1.5},
		},
		{
			bson.A{d("Infinity"), d("1.2"), 1, 2},
			bson.A{d("Infinity"), d("Infinity"), d("2.2"), int32(3)},
			bson.A{d("Infinity"), d("Infinity"), d("1.1"), 1.5},
		},
		{
			bson.A{d("1.20"), "x", "y", d("1")},
			bson.A{d("1.20"), d("1.20"), int32(0), d("1.00")},
			bson.A{d("1.20"), d("1.20"), nil, d("1.00")},
		},
		{
			bson.A{int64(math.MinInt64), int64(7), 0.5, 2},
			bson.A{int64(math.MinInt64), int64(math.MinInt64 + 7), 7.5, 2.5},
			bson.A{float64(math.MinInt64), float64(math.MinInt64) / 2, 3.75, 1.25},
		},
	}
	for p, tc := range cases {
		for i, v := range tc.values {
			_, err := c.InsertOne(ctx, bson.M{"_id": p*10 + i, "p": p, "i": i, "v": v})
			require.NoError(t, err)
		}
	}
	for _, kind := range []string{"documents", "range"} {
		t.Run(kind, func(t *testing.T) {
			w := bson.M{kind: bson.A{-1, 0}}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": bson.M{
				"partitionBy": "$p", "sortBy": bson.M{"i": 1}, "output": bson.M{
					"s": bson.M{"$sum": "$v", "window": w}, "a": bson.M{"$avg": "$v", "window": w},
				},
			}}, bson.M{"$sort": bson.M{"_id": 1}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, len(cases)*4)
			for p, tc := range cases {
				for i := range tc.values {
					row := rows[p*4+i]
					require.Equal(t, tc.sums[i], row["s"], "partition %d row %d", p, i)
					require.Contains(t, row, "a")
					require.Equal(t, tc.avgs[i], row["a"], "partition %d row %d", p, i)
				}
			}
		})
	}
}
