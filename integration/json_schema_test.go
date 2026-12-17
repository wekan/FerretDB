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

	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestJSONSchemaPredicate(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "qty": int32(4), "item": bson.M{"name": "Åβ"}, "tags": bson.A{"a", "b"}},
		bson.M{"_id": 2, "qty": int64(6), "item": bson.M{"name": "aa"}, "tags": bson.A{"a", "a"}},
		bson.M{"_id": 3, "qty": 2.5, "tags": bson.A{"a", 1}},
		bson.M{"_id": 4, "qty": nil, "tags": bson.A{}},
	})
	require.NoError(t, err)
	property := func(key string, value any) bson.M { return bson.M{"properties": bson.M{key: value}} }
	for _, tc := range []struct {
		schema bson.M
		ids    []int32
	}{
		{bson.M{"bsonType": "object", "required": bson.A{"item"}, "properties": bson.M{"item": bson.M{"required": bson.A{"name"}, "properties": bson.M{"name": bson.M{"type": "string", "pattern": "^Å", "minLength": 2, "maxLength": 2}}}}}, []int32{1}},
		{bson.M{"dependencies": bson.M{"tags": bson.A{"item"}, "item": property("qty", bson.M{"maximum": 4})}}, []int32{1}},
		{bson.M{"patternProperties": bson.M{"^(_id|qty)$": bson.M{"type": "number"}, "^tags$": bson.M{"type": "array"}}, "additionalProperties": false}, []int32{3}},
		{property("qty", bson.M{"bsonType": bson.A{"int", "long"}, "minimum": 4, "maximum": 6, "exclusiveMaximum": true}), []int32{1}},
		{property("qty", bson.M{"type": "number", "multipleOf": 2}), []int32{1, 2}},
		{property("tags", bson.M{"items": bson.M{"type": "string"}, "uniqueItems": true, "minItems": 1}), []int32{1}},
		{property("tags", bson.M{"items": bson.A{bson.M{"enum": bson.A{"a"}}, bson.M{"bsonType": "int"}}, "additionalItems": false}), []int32{3, 4}},
		{bson.M{"properties": bson.M{"_id": bson.M{}, "qty": bson.M{}, "tags": bson.M{}}, "additionalProperties": false}, []int32{3, 4}},
		{bson.M{"oneOf": bson.A{bson.M{"required": bson.A{"item"}}, property("qty", bson.M{"type": "number"})}}, []int32{3}},
		{bson.M{"allOf": bson.A{bson.M{"not": bson.M{"required": bson.A{"item"}}}, bson.M{"anyOf": bson.A{property("qty", bson.M{"type": "null"}), property("qty", bson.M{"type": "string"})}}}}, []int32{4}},
	} {
		filter := bson.M{"$jsonSchema": tc.schema}
		cur, err := c.Find(ctx, filter)
		require.NoError(t, err, "%v", tc.schema)
		var docs []bson.M
		require.NoError(t, cur.All(ctx, &docs))
		var ids []int32
		for _, doc := range docs {
			ids = append(ids, doc["_id"].(int32))
		}
		require.ElementsMatch(t, tc.ids, ids, "%v", tc.schema)
		cur, err = c.Aggregate(ctx, bson.A{bson.M{"$match": filter}})
		require.NoError(t, err)
		require.NoError(t, cur.All(ctx, &docs))
		require.Len(t, docs, len(tc.ids))
	}
	for _, bad := range []struct {
		schema any
		code   int32
	}{
		{bson.M{"patternProperties": bson.M{"[": bson.M{}}}, 2}, {bson.M{"dependencies": bson.M{"missing": bson.A{}}}, 9}, {1, 14}, {bson.M{"unknown": true}, 9}, {bson.M{"type": "integer"}, 9}, {bson.M{"bsonType": "bad"}, 2}, {bson.M{"required": bson.A{"x", "x"}}, 9}, {property("missing", 1), 14}, {bson.M{"anyOf": bson.A{}}, 2}, {bson.M{"enum": bson.A{1, int64(1)}}, 9},
	} {
		_, err := c.Find(ctx, bson.M{"_id": -1, "$jsonSchema": bad.schema})
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, "%v", bad.schema)
		require.Equal(t, bad.code, ce.Code, "%v", bad.schema)
	}
}
