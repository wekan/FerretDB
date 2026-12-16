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
	"testing"

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

func TestQueryElementCompatExist(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"IDExistsTrue": {
			filter: bson.D{{"_id", bson.D{{"$exists", true}}}},
		},
		"IDExistsFalse": {
			filter:     bson.D{{"_id", bson.D{{"$exists", false}}}},
			resultType: emptyResult,
		},
		"ExistsSecondField": {
			filter: bson.D{{"v", bson.D{{"$exists", true}}}},
		},
		"NonExistentField": {
			filter:     bson.D{{"non-existent", bson.D{{"$exists", true}}}},
			resultType: emptyResult,
		},
		"ExistsFalse": {
			filter: bson.D{{"field", bson.D{{"$exists", false}}}},
		},
		"NonBool": {
			filter: bson.D{{"_id", bson.D{{"$exists", -123}}}},
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryElementCompatElementType(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"Document": {
			filter: bson.D{{"v", bson.D{{"$type", "object"}}}},
		},
		"Array": {
			filter: bson.D{{"v", bson.D{{"$type", "array"}}}},
		},
		"Double": {
			filter: bson.D{{"v", bson.D{{"$type", "double"}}}},
		},
		"String": {
			filter: bson.D{{"v", bson.D{{"$type", "string"}}}},
		},
		"Binary": {
			filter: bson.D{{"v", bson.D{{"$type", "binData"}}}},
		},
		"ObjectID": {
			filter: bson.D{{"v", bson.D{{"$type", "objectId"}}}},
		},
		"Bool": {
			filter: bson.D{{"v", bson.D{{"$type", "bool"}}}},
		},
		"Datetime": {
			filter: bson.D{{"v", bson.D{{"$type", "date"}}}},
		},
		"Null": {
			filter: bson.D{{"v", bson.D{{"$type", "null"}}}},
		},
		"Regex": {
			filter: bson.D{{"v", bson.D{{"$type", "regex"}}}},
		},
		"Integer": {
			filter: bson.D{{"v", bson.D{{"$type", "int"}}}},
		},
		"Timestamp": {
			filter: bson.D{{"v", bson.D{{"$type", "timestamp"}}}},
		},
		"Long": {
			filter: bson.D{{"v", bson.D{{"$type", "long"}}}},
		},
		"Number": {
			filter: bson.D{{"v", bson.D{{"$type", "number"}}}},
		},
		"BadTypeCode": {
			filter:     bson.D{{"v", bson.D{{"$type", 42}}}},
			resultType: emptyResult,
		},
		"BadTypeName": {
			filter:     bson.D{{"v", bson.D{{"$type", "float"}}}},
			resultType: emptyResult,
		},
		"IntegerNumericalInput": {
			filter: bson.D{{"v", bson.D{{"$type", 16}}}},
		},
		"FloatTypeCode": {
			filter: bson.D{{"v", bson.D{{"$type", 16.0}}}},
		},
		"TypeArrayAliases": {
			filter: bson.D{{"v", bson.D{{"$type", []any{"bool", "binData"}}}}},
		},
		"TypeArrayCodes": {
			filter: bson.D{{"v", bson.D{{"$type", []any{5, 8}}}}},
		},
		"TypeArrayAliasAndCodeMixed": {
			filter: bson.D{{"v", bson.D{{"$type", []any{5, "binData"}}}}},
		},
		"TypeArrayBadValue": {
			filter:     bson.D{{"v", bson.D{{"$type", []any{"binData", -123}}}}},
			resultType: emptyResult,
		},
		"TypeArrayBadValuePlusInf": {
			filter:     bson.D{{"v", bson.D{{"$type", []any{"binData", math.Inf(+1)}}}}},
			resultType: emptyResult,
		},
		"TypeArrayBadValueMinusInf": {
			filter:     bson.D{{"v", bson.D{{"$type", []any{"binData", math.Inf(-1)}}}}},
			resultType: emptyResult,
		},
		"TypeArrayBadValueNegativeFloat": {
			filter:     bson.D{{"v", bson.D{{"$type", []any{"binData", -1.123}}}}},
			resultType: emptyResult,
		},
		"TypeArrayFloat": {
			filter: bson.D{{"v", bson.D{{"$type", []any{5, 8.0}}}}},
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryTypeMixedOperands(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "int", "v": int32(7)},
		bson.M{"_id": "string", "v": "seven"},
		bson.M{"_id": "null", "v": nil},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("16.0")
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		operand any
		ids     []string
	}{
		{"Mixed", bson.A{"string", int32(16), int64(10)}, []string{"string", "int", "null"}},
		{"MixedReverse", bson.A{float64(16), "string"}, []string{"string", "int"}},
		{"LongCode", int64(16), []string{"int"}},
		{"DecimalCode", decimal, []string{"int"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Find(ctx, bson.D{{"v", bson.D{{"$type", tc.operand}}}})
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}

	empty := collection.Database().Collection(collection.Name() + "_empty")
	for _, tc := range []struct {
		name, message string
		operand       any
		code          int32
	}{
		{"EmptyList", "must match at least one type", bson.A{}, 9},
		{"UnknownAlias", "Unknown type name alias", bson.A{"string", "unknown"}, 2},
		{"InvalidMember", "type must be represented as a number or a string", bson.A{"string", true}, 14},
		{"Overflow", "Invalid numerical type code", int64(1<<32) + 16, 2},
		{"Zero", "Instead use {$exists:false}", 0, 2},
		{"MissingAlias", "'missing' is not a legal type name", "missing", 2},
		{"InternalNumberCode", "Invalid numerical type code", -128, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{"v", bson.D{{"$type", tc.operand}}}}
			for _, coll := range []*mongo.Collection{collection, empty} {
				err := coll.FindOne(ctx, filter).Err()
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				require.Contains(t, commandErr.Message, tc.message)
			}
			_, err := empty.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}
