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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprBSON(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("$createObjectId and $subtype require MongoDB 8.3")
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"payload", primitive.Binary{Subtype: 0xff, Data: []byte{1, 2}}}},
		bson.D{{"_id", int32(2)}, {"payload", nil}},
		bson.D{{"_id", int32(3)}},
		bson.D{{"_id", int32(4)}, {"payload", primitive.Undefined{}}},
	})
	require.NoError(t, err)

	createID := bson.D{{"$createObjectId", bson.D{}}}
	projection := bson.D{
		{"_id", 1},
		{"generated", createID},
		{"second", createID},
		{"subtype", bson.D{{"$subtype", "$payload"}}},
		{"undefined", bson.D{{"$subtype", primitive.Undefined{}}}},
		{"wrapped", bson.D{{"$subtype", bson.A{"$payload"}}}},
		{"digestSubtype", bson.D{{"$subtype", bson.D{{"$hash", bson.D{{"input", "test"}, {"algorithm", "sha256"}}}}}}},
	}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$sort", bson.D{{"_id", 1}}}},
		bson.D{{"$project", projection}},
	})
	require.NoError(t, err)
	var results []bson.M
	require.NoError(t, cursor.All(ctx, &results))
	require.Len(t, results, 4)

	generated := make(map[primitive.ObjectID]bool)
	rememberID := func(value any) {
		t.Helper()
		id, ok := value.(primitive.ObjectID)
		require.True(t, ok)
		require.False(t, id.IsZero())
		require.False(t, generated[id], "duplicate generated ObjectId")
		generated[id] = true
	}
	var expectedSubtypes = []any{int32(255), nil, nil, nil}
	for i, doc := range results {
		rememberID(doc["generated"])
		rememberID(doc["second"])
		require.Equal(t, expectedSubtypes[i], doc["subtype"])
		require.Contains(t, doc, "undefined")
		require.Nil(t, doc["undefined"])
		require.Contains(t, doc, "wrapped")
		require.Equal(t, expectedSubtypes[i], doc["wrapped"])
		require.Equal(t, int32(0), doc["digestSubtype"])
		require.Contains(t, doc, "subtype")
	}

	_, err = collection.UpdateMany(ctx, bson.D{}, mongo.Pipeline{
		bson.D{{"$set", bson.D{{"generated", createID}, {"subtype", bson.D{{"$subtype", "$payload"}}}}}},
	})
	require.NoError(t, err)
	cursor, err = collection.Find(ctx, bson.D{})
	require.NoError(t, err)
	require.NoError(t, cursor.All(ctx, &results))
	require.Len(t, results, 4)
	for _, doc := range results {
		rememberID(doc["generated"])
		require.Equal(t, expectedSubtypes[doc["_id"].(int32)-1], doc["subtype"])
		require.Contains(t, doc, "subtype")
	}

	for _, tc := range []struct {
		name       string
		expression bson.D
		code       int32
	}{
		{"ObjectIDArray", bson.D{{"$createObjectId", bson.A{bson.D{}}}}, 9},
		{"ObjectIDNonempty", bson.D{{"$createObjectId", bson.D{{"unused", 1}}}}, 9},
		{"ObjectIDNull", bson.D{{"$createObjectId", nil}}, 9},
		{"SubtypeWrongArity", bson.D{{"$subtype", bson.A{}}}, 16020},
		{"SubtypeWrongType", bson.D{{"$subtype", "not binary"}}, 10389300},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$project", bson.D{{"result", tc.expression}}}},
			})
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, tc.code, commandError.Code)
		})
	}
}

// TestAggregateExprBSONSubtypeFolding checks constant validation without input rows.
func TestAggregateExprBSONSubtypeFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("$subtype requires MongoDB 8.3")
	}
	for _, tc := range []struct {
		name  string
		input any
		code  int
	}{
		{"Undefined", primitive.Undefined{}, 0},
		{"Invalid", "wrong", 10389300},
		{"LiteralNumber", bson.M{"$literal": 12}, 10389300},
		{"ConstantDivision", bson.M{"$divide": bson.A{1, 0}}, 2},
		{"DynamicDivision", bson.M{"$divide": bson.A{1, "$z"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"v": bson.M{"$subtype": tc.input}}}})
			if tc.code == 0 {
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cur.All(ctx, &rows))
				require.Empty(t, rows)
				return
			}
			var ce mongo.ServerError
			require.ErrorAs(t, err, &ce)
			require.True(t, ce.HasErrorCode(tc.code), "%v", err)
		})
	}
}
