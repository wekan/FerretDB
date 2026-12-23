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
	"fmt"
	"math"
	"slices"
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

func TestCollectionValidation(t *testing.T) {
	ctx, source := setup.Setup(t)
	db := source.Database()
	c := db.Collection("validated")
	validator := bson.M{"$jsonSchema": bson.M{"required": bson.A{"qty"}, "properties": bson.M{"qty": bson.M{"bsonType": "int", "minimum": 1}}}}
	run := func(cmd bson.D) error { return db.RunCommand(ctx, cmd).Err() }
	require.NoError(t, run(bson.D{{"create", c.Name()}, {"validator", validator}, {"validationLevel", "strict"}, {"validationAction", "error"}}))
	check := func() {
		t.Helper()
		cur, err := db.ListCollections(ctx, bson.M{"name": c.Name()})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 1)
		opts := rows[0]["options"].(bson.M)
		require.Equal(t, "strict", opts["validationLevel"])
		require.Equal(t, "error", opts["validationAction"])
		require.Contains(t, opts["validator"], "$jsonSchema")
	}
	check()
	invalid := func(err error) {
		t.Helper()
		var se mongo.ServerError
		require.ErrorAs(t, err, &se)
		require.True(t, se.HasErrorCode(121), "%v", err)
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "qty": 0})
	checkDetails := func(err error, id int32, rule string) {
		t.Helper()
		var write mongo.WriteException
		require.ErrorAs(t, err, &write)
		require.Len(t, write.WriteErrors, 1)
		info := write.WriteErrors[0].Details
		require.Equal(t, id, info.Lookup("failingDocumentId").Int32())
		require.Equal(t, "$jsonSchema", info.Lookup("details", "operatorName").StringValue())
		require.Equal(t, rule, info.Lookup("details", "schemaRulesNotSatisfied", "0", "operatorName").StringValue())
	}
	checkDetails(err, 1, "properties")
	invalid(err)
	_, err = c.InsertMany(ctx, []any{bson.M{"_id": 1, "qty": 1}, bson.M{"_id": 2}, bson.M{"_id": 3, "qty": 3}}, options.InsertMany().SetOrdered(false))
	invalid(err)
	n, err := c.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	bad := bson.M{"$set": bson.M{"qty": -1}}
	_, err = c.UpdateOne(ctx, bson.M{"_id": 1}, bad)
	invalid(err)
	checkDetails(err, 1, "properties")
	update := func(id, qty int32) mongo.WriteModel {
		return mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": id}).SetUpdate(bson.M{"$set": bson.M{"qty": qty}})
	}
	batch, err := c.BulkWrite(ctx, []mongo.WriteModel{update(1, 2), update(3, -1), update(1, 1)}, options.BulkWrite().SetOrdered(false))
	var bulk mongo.BulkWriteException
	require.ErrorAs(t, err, &bulk)
	require.Len(t, bulk.WriteErrors, 1)
	require.Equal(t, 1, bulk.WriteErrors[0].Index)
	require.Equal(t, int32(3), bulk.WriteErrors[0].Details.Lookup("failingDocumentId").Int32())
	require.EqualValues(t, 2, batch.ModifiedCount)
	err = c.FindOneAndUpdate(ctx, bson.M{"_id": 1}, bad).Err()
	invalid(err)
	var command mongo.CommandError
	require.ErrorAs(t, err, &command)
	require.Equal(t, int32(1), command.Raw.Lookup("errInfo", "failingDocumentId").Int32())
	require.Equal(t, "minimum", command.Raw.Lookup("errInfo", "details", "schemaRulesNotSatisfied", "0", "propertiesNotSatisfied", "0", "details", "0", "operatorName").StringValue())
	_, err = c.UpdateOne(ctx, bson.M{"_id": 4}, bad, options.Update().SetUpsert(true))
	invalid(err)
	_, err = c.InsertOne(ctx, bson.M{"_id": 2})
	checkDetails(err, 2, "required")
	_, err = c.InsertOne(ctx, bson.M{"_id": 2, "qty": "wrong"})
	checkDetails(err, 2, "properties")
	var mismatch mongo.WriteException
	require.ErrorAs(t, err, &mismatch)
	failed := mismatch.WriteErrors[0].Details.Lookup("details", "schemaRulesNotSatisfied", "0", "propertiesNotSatisfied", "0", "details", "0").Document()
	require.Equal(t, "string", failed.Lookup("consideredType").StringValue())
	require.Equal(t, "wrong", failed.Lookup("consideredValue").StringValue())
	_, err = c.InsertOne(ctx, bson.M{"_id": 2}, options.InsertOne().SetBypassDocumentValidation(true))
	require.NoError(t, err)
	mod := func(key string, value any) error { return run(bson.D{{"collMod", c.Name()}, {key, value}}) }
	require.NoError(t, mod("validationLevel", "moderate"))
	_, err = c.UpdateOne(ctx, bson.M{"_id": 2}, bad)
	require.NoError(t, err)
	_, err = c.UpdateOne(ctx, bson.M{"_id": 1}, bad)
	invalid(err)
	require.NoError(t, mod("validationLevel", "off"))
	_, err = c.InsertOne(ctx, bson.M{"_id": 4})
	require.NoError(t, err)
	require.NoError(t, mod("validationLevel", "strict"))
	require.NoError(t, mod("validationAction", "warn"))
	_, err = c.InsertOne(ctx, bson.M{"_id": 5})
	require.NoError(t, err)
	require.NoError(t, mod("validationAction", "error"))
	require.Error(t, mod("validationLevel", "unknown"))
	require.Error(t, mod("validator", bson.M{"$jsonSchema": bson.M{"unknown": true}}))
	check()
	_, err = source.InsertOne(ctx, bson.M{"_id": 6})
	require.NoError(t, err)
	for _, stage := range []string{"$out", "$merge"} {
		_, err = source.Aggregate(ctx, bson.A{bson.M{stage: c.Name()}})
		invalid(err)
		require.ErrorAs(t, err, &command)
		require.Equal(t, int32(6), command.Raw.Lookup("errInfo", "failingDocumentId").Int32())
		require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1, "qty": 1}).Err())
	}
	_, err = source.Aggregate(ctx, bson.A{bson.M{"$out": c.Name()}}, options.Aggregate().SetBypassDocumentValidation(true))
	require.NoError(t, err)
	check()
	_, err = c.InsertOne(ctx, bson.M{"_id": 7})
	invalid(err)
	require.NoError(t, mod("validator", bson.M{"qty": bson.M{"$gt": 10}}))
	_, err = c.InsertOne(ctx, bson.M{"qty": 3})
	invalid(err)
	require.NoError(t, mod("validator", bson.M{}))
	_, err = c.InsertOne(ctx, bson.M{"qty": 3})
	require.NoError(t, err)
}

func TestSchemaFailureDetails(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	failure := func(schema bson.M, value any) bson.Raw {
		t.Helper()
		validator := bson.M{"$jsonSchema": bson.M{"properties": bson.M{"v": schema}}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", validator}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"_id": 1, "v": value})
		var write mongo.WriteException
		require.ErrorAs(t, err, &write)
		require.Len(t, write.WriteErrors, 1)
		require.Equal(t, 121, write.WriteErrors[0].Code)
		rule, err := write.WriteErrors[0].Details.LookupErr("details", "schemaRulesNotSatisfied", "0", "propertiesNotSatisfied", "0", "details", "0")
		require.NoError(t, err)
		return rule.Document()
	}
	// Check the complete BSON payload, including integer widths and field order.
	for _, tc := range []struct {
		key    string
		limit  any
		value  any
		reason string
		fields bson.D
	}{
		{"pattern", "^a", "b", "regular expression did not match", bson.D{{"consideredValue", "b"}}},
		{"enum", bson.A{1, 2}, 3, "value was not found in enum", bson.D{{"consideredValue", 3}}},
		{"multipleOf", 2, 3, "considered value is not a multiple of the specified value", bson.D{{"consideredValue", 3}}},
		{"minimum", 3, 2, "comparison failed", bson.D{{"consideredValue", 2}}},
		{"maximum", 3, 4, "comparison failed", bson.D{{"consideredValue", 4}}},
		{"minLength", 3, "Åβ", "specified string length was not satisfied", bson.D{{"consideredValue", "Åβ"}}},
		{"maxLength", 1, "Åβ", "specified string length was not satisfied", bson.D{{"consideredValue", "Åβ"}}},
		{"minItems", 1, bson.A{}, "array did not match specified length", bson.D{{"consideredValue", bson.A{}}, {"numberOfItems", int32(0)}}},
		{"maxItems", 1, bson.A{1, bson.A{2, 3}}, "array did not match specified length", bson.D{{"consideredValue", bson.A{1, bson.A{2, 3}}}, {"numberOfItems", int32(2)}}},
		{"minProperties", 1, bson.M{}, "specified number of properties was not satisfied", bson.D{{"numberOfProperties", int32(0)}}},
		{"maxProperties", 1, bson.M{"a": 1, "b": bson.M{"c": 2}}, "specified number of properties was not satisfied", bson.D{{"numberOfProperties", int32(2)}}},
		{"type", "string", 2, "type did not match", bson.D{{"consideredValue", 2}, {"consideredType", "int"}}},
		{"bsonType", "int", "bad", "type did not match", bson.D{{"consideredValue", "bad"}, {"consideredType", "string"}}},
	} {
		rule := bson.M{tc.key: tc.limit}
		got := failure(rule, tc.value)
		want := bson.D{{"operatorName", tc.key}, {"specifiedAs", rule}, {"reason", tc.reason}}
		encoded, err := bson.Marshal(append(want, tc.fields...))
		require.NoError(t, err)
		require.Equal(t, bson.Raw(encoded), got, tc.key)
	}
	// A large property must not crowd its own count diagnostic out of the reply.
	countRule := failure(bson.M{"maxProperties": 0}, bson.M{"payload": strings.Repeat("x", 70000)})
	require.Equal(t, int32(1), countRule.Lookup("numberOfProperties").Int32())
	require.Zero(t, countRule.Lookup("consideredValue").Type)
	for _, bound := range []struct {
		key, exclusive string
		outside        int
	}{{"minimum", "exclusiveMinimum", 1}, {"maximum", "exclusiveMaximum", 3}} {
		inclusive := failure(bson.M{bound.key: 2, bound.exclusive: false}, bound.outside)
		require.Zero(t, inclusive.Lookup("specifiedAs", bound.exclusive).Type)
		strict := failure(bson.M{bound.key: 2, bound.exclusive: true}, 2)
		require.True(t, strict.Lookup("specifiedAs", bound.exclusive).Boolean())
	}
	branches := bson.A{bson.M{"minimum": 5}, bson.M{"maximum": 2, "title": "small"}}
	for _, op := range []string{"anyOf", "oneOf", "allOf"} {
		r := failure(bson.M{op: branches}, 3)
		require.Equal(t, op, r.Lookup("operatorName").StringValue())
		require.Equal(t, "small", r.Lookup("schemasNotSatisfied", "1", "title").StringValue())
		require.Equal(t, "maximum", r.Lookup("schemasNotSatisfied", "1", "details", "0", "operatorName").StringValue())
	}
	// Only the failing constraint should appear, even if a successful
	// alternative contains a failed branch.
	r := failure(bson.M{"anyOf": branches, "oneOf": branches, "maximum": 4}, 7)
	require.Equal(t, "maximum", r.Lookup("operatorName").StringValue())
	r = failure(bson.M{"allOf": branches}, 7)
	require.Equal(t, int32(1), r.Lookup("schemasNotSatisfied", "0", "index").Int32())
	r = failure(bson.M{"oneOf": bson.A{bson.M{}, bson.M{"minimum": 8}, bson.M{"maximum": 5}}}, 3)
	require.Equal(t, int32(2), r.Lookup("matchingSchemaIndexes", "1").Int32())
	require.Zero(t, r.Lookup("schemasNotSatisfied").Type)
	r = failure(bson.M{"not": bson.M{"minimum": 0}}, 3)
	require.Equal(t, "child expression matched", r.Lookup("reason").StringValue())
	r = failure(bson.M{"items": bson.M{"anyOf": branches}}, bson.A{1, 3, 4})
	require.Equal(t, int32(1), r.Lookup("itemIndex").Int32())
	require.Equal(t, "anyOf", r.Lookup("details", "0", "operatorName").StringValue())
	r = failure(bson.M{"items": branches}, bson.A{1, 3})
	require.Equal(t, int32(1), r.Lookup("details", "1", "itemIndex").Int32())
	r = failure(bson.M{"items": branches, "additionalItems": false}, bson.A{6, 1, 7, 9})
	require.False(t, r.Lookup("specifiedAs", "additionalItems").Boolean())
	require.Equal(t, int32(9), r.Lookup("additionalItems", "1").Int32())
	r = failure(bson.M{"items": branches, "additionalItems": bson.M{"maximum": 4}}, bson.A{6, 1, 2, 9})
	require.Contains(t, r.Lookup("reason").StringValue(), "additional item")
	require.Equal(t, int32(3), r.Lookup("itemIndex").Int32())
	require.Equal(t, "maximum", r.Lookup("details", "0", "operatorName").StringValue())

	r = failure(bson.M{"dependencies": bson.M{"x": bson.A{"a", "b"}, "inactive": bson.A{"c"}}}, bson.M{"x": nil, "a": 1})
	require.Equal(t, "x", r.Lookup("failingDependencies", "0", "conditionalProperty").StringValue())
	require.Equal(t, "b", r.Lookup("failingDependencies", "0", "missingProperties", "0").StringValue())
	require.Zero(t, r.Lookup("failingDependencies", "1").Type)
	r = failure(bson.M{"dependencies": bson.M{"x": bson.M{"required": bson.A{"a"}}}}, bson.M{"x": true})
	require.Equal(t, "a", r.Lookup("failingDependencies", "0", "details", "0", "missingProperties", "0").StringValue())
	patterns := bson.M{"^a": bson.M{"minimum": 5}, "b$": bson.M{"maximum": 1}}
	r = failure(bson.M{"patternProperties": patterns, "additionalProperties": false}, bson.M{"ab": 3})
	require.Equal(t, "patternProperties", r.Lookup("operatorName").StringValue())
	require.Equal(t, "ab", r.Lookup("details", "0", "propertyName").StringValue())
	require.ElementsMatch(t, []string{"^a", "b$"}, []string{r.Lookup("details", "0", "regexMatched").StringValue(), r.Lookup("details", "1", "regexMatched").StringValue()})
	r = failure(bson.M{"properties": bson.M{"known": bson.M{}}, "patternProperties": patterns, "additionalProperties": false}, bson.D{{"known", true}, {"a", 6}, {"extra", 1}, {"other", 2}})
	require.Equal(t, "extra", r.Lookup("additionalProperties", "0").StringValue())
	require.Equal(t, "other", r.Lookup("additionalProperties", "1").StringValue())
	require.Zero(t, r.Lookup("additionalProperties", "2").Type)
	r = failure(bson.M{"additionalProperties": bson.M{"minimum": 3}}, bson.D{{"ok", 4}, {"low", 1}})
	require.Equal(t, "low", r.Lookup("failingProperty").StringValue())
	require.Equal(t, "minimum", r.Lookup("details", "0", "operatorName").StringValue())

	// Multiple matching patterns can produce a diagnostic larger than
	// the document itself. Retain the ID when omitting oversized details.
	rule := bson.M{"bsonType": "int"}
	validator := bson.M{"$jsonSchema": bson.M{"patternProperties": bson.M{"^ab": rule, "ab$": rule, "^ab$": rule}}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", validator}}).Err())
	_, err = c.InsertOne(ctx, bson.M{"_id": 1, "ab": strings.Repeat("x", 33*1024)})
	var write mongo.WriteException
	require.ErrorAs(t, err, &write)
	require.Len(t, write.WriteErrors, 1)
	require.Equal(t, 121, write.WriteErrors[0].Code)
	info := write.WriteErrors[0].Details
	require.Equal(t, int32(1), info.Lookup("failingDocumentId").Int32())
	require.Zero(t, info.Lookup("details").Type)
}

func TestRegexSymbolPredicates(t *testing.T) {
	ctx, c := setup.Setup(t)
	pattern := primitive.Regex{Pattern: "^al", Options: "i"}
	symbol := primitive.Symbol("Alpha")
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "x": symbol},
		bson.M{"_id": 2, "x": bson.A{1, symbol}},
		bson.M{"_id": 3, "x": primitive.Symbol("Beta")},
		bson.M{"_id": 4, "x": "alpha"},
		bson.M{"_id": 5, "x": primitive.JavaScript("Alpha")},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		predicate any
		count     int64
	}{
		{pattern, 3},
		{bson.M{"$regex": "^al", "$options": "i"}, 3},
		{bson.M{"$in": bson.A{pattern}}, 3},
		{bson.M{"$nin": bson.A{pattern}}, 2},
		{bson.M{"$not": pattern}, 2},
	} {
		n, err := c.CountDocuments(ctx, bson.M{"x": tc.predicate})
		require.NoError(t, err)
		require.Equal(t, tc.count, n, "%v", tc.predicate)
	}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{"x": pattern}}}).Err())
	_, err = c.InsertOne(ctx, bson.M{"_id": 6, "x": symbol})
	require.NoError(t, err)
}

func TestNestedArrayElementMatch(t *testing.T) {
	ctx, c := setup.Setup(t)
	pair := bson.A{1, 9}
	_, err := c.InsertOne(ctx, bson.M{"_id": 0, "x": bson.A{pair, bson.A{"apple"}}})
	require.NoError(t, err)
	bounds := bson.D{{"$gte", 3}, {"$lte", 6}}
	for _, tc := range []struct {
		expr  any
		count int64
	}{
		{bounds, 0},
		{bson.M{"$eq": 1}, 0},
		{bson.M{"$eq": pair}, 1},
		{bson.M{"$in": bson.A{1, "apple"}}, 0},
		{bson.M{"$in": bson.A{pair}}, 1},
		{bson.M{"$nin": bson.A{1, "apple"}}, 1},
		{bson.M{"$type": "number"}, 0},
		{bson.M{"$type": "array"}, 1},
		{bson.M{"$regex": "^a"}, 0},
		{bson.M{"$mod": bson.A{2, 1}}, 0},
		{bson.M{"$bitsAllSet": 1}, 0},
		{bson.M{"$not": bson.M{"$in": bson.A{1, "apple"}}}, 1},
		{bson.M{"$size": 2}, 1},
		{bson.M{"$elemMatch": bson.M{"$gt": 5}}, 1},
	} {
		n, err := c.CountDocuments(ctx, bson.M{"x": bson.M{"$elemMatch": tc.expr}})
		require.NoError(t, err)
		require.Equal(t, tc.count, n, "%v", tc.expr)
	}
	_, err = c.CountDocuments(ctx, bson.M{"x": bson.M{"$elemMatch": bson.M{"$in": bson.A{bson.M{"$gt": 1}}}}})
	require.Error(t, err)
	_, err = c.InsertOne(ctx, bson.M{"_id": 1, "x": bson.A{pair, 4}})
	require.NoError(t, err)
	var projected bson.M
	filter := bson.M{"x": bson.M{"$elemMatch": bounds}}
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(filter)).Decode(&projected))
	require.Equal(t, bson.A{int32(4)}, projected["x"])
}

// TestQueryValidationSamples distinguishes the diagnostic sample from the
// complete set of values used when deciding whether to accept the write.
func TestQueryValidationSamples(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	set := func(filter bson.M) {
		t.Helper()
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
	}
	failure := func(filter bson.M, values bson.A) bson.M {
		t.Helper()
		set(filter)
		_, err := c.InsertOne(ctx, bson.M{"x": values})
		var write mongo.WriteException
		require.ErrorAs(t, err, &write)
		require.Len(t, write.WriteErrors, 1)
		require.Equal(t, 121, write.WriteErrors[0].Code)
		var detail bson.M
		require.NoError(t, write.WriteErrors[0].Details.Lookup("details").Unmarshal(&detail))
		return detail
	}
	var values, rows, arrays bson.A
	for i := int32(0); i < 15; i++ {
		values = append(values, i)
		rows = append(rows, bson.M{"y": bson.A{i}})
		arrays = append(arrays, bson.A{i})
	}
	for _, n := range []int{9, 10, 11, 15} {
		detail := failure(bson.M{"x": 50}, values[:n])
		require.Equal(t, values[:min(n, 10)], detail["consideredValues"])
		if n > 10 {
			require.Equal(t, true, detail["consideredValuesTruncated"])
		} else {
			require.NotContains(t, detail, "consideredValuesTruncated")
		}
	}
	set(bson.M{"x": 12})
	_, err = c.InsertOne(ctx, bson.M{"x": values})
	require.NoError(t, err)
	detail := failure(bson.M{"x": bson.M{"$ne": 12}}, values)
	require.Equal(t, "comparison succeeded", detail["reason"])
	require.Equal(t, values[:10], detail["consideredValues"])
	require.Equal(t, true, detail["consideredValuesTruncated"])
	detail = failure(bson.M{"x.y": 50}, rows)
	require.Equal(t, values[:10], detail["consideredValues"])
	require.Equal(t, true, detail["consideredValuesTruncated"])
	detail = failure(bson.M{"x.y": bson.M{"$size": 2}}, rows)
	require.Equal(t, arrays[:10], detail["consideredValues"])
	require.Equal(t, true, detail["consideredValuesTruncated"])
	detail = failure(bson.M{"x": bson.M{"$size": 2}}, values)
	require.Equal(t, values, detail["consideredValue"])
	require.NotContains(t, detail, "consideredValuesTruncated")
	mixed := append(values, "match")
	detail = failure(bson.M{"x": bson.M{"$not": bson.M{"$regex": "match"}}}, mixed)
	nested := detail["details"].(bson.M)
	require.Equal(t, "type did not match", nested["reason"])
	require.Equal(t, "int", nested["consideredType"])
	require.Equal(t, true, nested["consideredValuesTruncated"])
	detail = failure(bson.M{"x": bson.M{"$type": "bool"}}, mixed)
	require.Equal(t, "int", detail["consideredType"])
	require.NotContains(t, detail, "consideredTypes")
	detail = failure(bson.M{"x": bson.M{"$regex": "x"}}, bson.A{})
	require.Equal(t, "type did not match", detail["reason"])
	require.Equal(t, bson.A{"regex", "string", "symbol"}, detail["expectedTypes"])
	require.Equal(t, bson.A{}, detail["consideredValues"])
	require.NotContains(t, detail, "consideredTypes")
	empty := make(bson.A, 15)
	for i := range empty {
		empty[i] = bson.M{"y": bson.A{}}
	}
	detail = failure(bson.M{"x.y": 50}, append(empty, bson.M{"y": 2}))
	require.Equal(t, int32(2), detail["consideredValue"])
	require.NotContains(t, detail, "consideredValuesTruncated")
	invalid := make(bson.A, 10)
	for i := range invalid {
		invalid[i] = "s"
	}
	detail = failure(bson.M{"x": bson.M{"$geoWithin": bson.M{"$box": bson.A{bson.A{0, 0}, bson.A{1, 1}}}}}, append(invalid, bson.A{5, 5}))
	require.Equal(t, "could not find a valid geometry at the given path", detail["reason"])
	require.Equal(t, true, detail["consideredValuesTruncated"])
}

func TestQueryValidationDetails(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	failure := func(filter any, doc bson.M) bson.Raw {
		t.Helper()
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
		_, err := c.InsertOne(ctx, doc)
		var write mongo.WriteException
		require.ErrorAs(t, err, &write)
		require.Len(t, write.WriteErrors, 1)
		require.Equal(t, 121, write.WriteErrors[0].Code)
		details, err := write.WriteErrors[0].Details.LookupErr("details")
		require.NoError(t, err)
		return details.Document()
	}
	nested := bson.M{"x": bson.A{bson.A{1, 9}}}
	detail := failure(bson.M{"x": bson.M{"$elemMatch": bson.D{{"$gte", 3}, {"$lte", 6}}}}, nested)
	require.Equal(t, "array did not satisfy the child predicate", detail.Lookup("reason").StringValue())
	require.Equal(t, int32(9), detail.Lookup("consideredValue", "0", "1").Int32())
	rows := bson.M{"x": bson.A{bson.M{"items": bson.A{bson.M{"n": 2}}}}}
	child := bson.M{"$elemMatch": bson.M{"items": bson.M{"$elemMatch": bson.M{"n": bson.M{"$lt": 0}}}}}
	detail = failure(bson.M{"x": child}, rows)
	require.Equal(t, int32(2), detail.Lookup("consideredValue", "0", "items", "0", "n").Int32())
	detail = failure(bson.M{"x": bson.M{"$all": bson.A{bson.M{"$elemMatch": bson.M{"items.n": 2}}, child}}}, rows)
	require.Equal(t, "array did not contain all specified values", detail.Lookup("reason").StringValue())
	require.Equal(t, int32(2), detail.Lookup("consideredValue", "0", "items", "0", "n").Int32())
	for _, doc := range []bson.M{nested, {}} {
		detail = failure(bson.M{"x": bson.M{"$all": bson.A{}}}, doc)
		require.Equal(t, "expression always evaluates to false", detail.Lookup("reason").StringValue())
		require.Zero(t, detail.Lookup("consideredValue").Type)
	}
	point := func(x int) bson.M { return bson.M{"type": "Point", "coordinates": bson.A{x, x}} }
	for _, tc := range []struct {
		op              string
		shape           bson.M
		outside, inside string
	}{
		{"$geoWithin", bson.M{"$centerSphere": bson.A{bson.A{0, 0}, 0.01}},
			"none of the considered geometries were contained within the expression’s geometry",
			"at least one of considered geometries was contained within the expression’s geometry"},
		{"$geoIntersects", bson.M{"$geometry": point(0)},
			"none of the considered geometries intersected the expression’s geometry",
			"at least one of considered geometries intersected the expression’s geometry"},
	} {
		predicate := bson.M{tc.op: tc.shape}
		filter := bson.M{"loc": predicate}
		d := failure(filter, bson.M{"loc": point(5)})
		require.Equal(t, tc.op, d.Lookup("operatorName").StringValue())
		require.Equal(t, tc.outside, d.Lookup("reason").StringValue())
		require.Equal(t, "Point", d.Lookup("consideredValue", "type").StringValue())
		require.Equal(t, bson.TypeEmbeddedDocument, d.Lookup("specifiedAs", "loc", tc.op).Type)
		d = failure(filter, bson.M{"loc": bson.A{5, 5}})
		require.Equal(t, tc.outside, d.Lookup("reason").StringValue())
		require.Equal(t, int32(5), d.Lookup("consideredValues", "1").Int32())
		d = failure(filter, bson.M{"loc": bson.A{"invalid", point(5)}})
		require.Equal(t, tc.outside, d.Lookup("reason").StringValue())
		for _, bad := range []any{2, bson.A{"a", "b"}, bson.M{"type": "Point", "coordinates": bson.A{1}}} {
			d = failure(filter, bson.M{"loc": bad})
			require.Equal(t, "could not find a valid geometry at the given path", d.Lookup("reason").StringValue())
		}
		d = failure(filter, bson.M{})
		require.Equal(t, "field was missing", d.Lookup("reason").StringValue())
		d = failure(bson.M{"loc": bson.M{"$not": predicate}}, bson.M{"loc": point(0)})
		require.Equal(t, tc.inside, d.Lookup("details", "reason").StringValue())
	}

	r := failure(bson.M{"qty": bson.M{"$gt": 10}}, bson.M{"qty": 3})
	require.Equal(t, "$gt", r.Lookup("operatorName").StringValue())
	require.Equal(t, int32(10), r.Lookup("specifiedAs", "qty", "$gt").Int32())
	require.Equal(t, int32(3), r.Lookup("consideredValue").Int32())
	r = failure(bson.M{"qty": 2}, bson.M{})
	require.Equal(t, "$eq", r.Lookup("operatorName").StringValue())
	require.Equal(t, "field was missing", r.Lookup("reason").StringValue())
	require.Zero(t, r.Lookup("consideredValue").Type)
	r = failure(bson.M{"lines.qty": bson.M{"$gte": 4}}, bson.M{"lines": bson.A{bson.M{"qty": 1}, bson.M{"qty": 2}}})
	require.Equal(t, int32(2), r.Lookup("consideredValues", "1").Int32())
	r = failure(bson.M{"v.0": 9}, bson.M{"v": bson.A{bson.A{1, 2}}})
	require.Equal(t, int32(2), r.Lookup("consideredValue", "1").Int32())
	require.Zero(t, r.Lookup("consideredValues").Type)
	r = failure(bson.M{"v.1": 9}, bson.M{"v": bson.A{bson.M{"1": bson.A{1, 2}}, bson.A{3}, bson.M{"1": 4}}})
	var candidates bson.A
	require.NoError(t, r.Lookup("consideredValues").Unmarshal(&candidates))
	require.Equal(t, bson.A{int32(1), int32(2), bson.A{int32(3)}, int32(4)}, candidates)
	r = failure(bson.M{"v.0.qty": 9}, bson.M{"v": bson.A{bson.M{"0": bson.M{"qty": 1}, "qty": 2}}})
	require.Equal(t, int32(1), r.Lookup("consideredValues", "0").Int32())
	require.Equal(t, int32(2), r.Lookup("consideredValues", "1").Int32())
	r = failure(bson.M{"v.01": 9}, bson.M{"v": bson.A{bson.M{"01": 5}, 6}})
	require.Equal(t, int32(5), r.Lookup("consideredValue").Int32())
	r = failure(bson.M{"v.3": 9}, bson.M{"v": bson.A{1}})
	require.Equal(t, "field was missing", r.Lookup("reason").StringValue())
	r = failure(bson.D{{"ok", true}, {"qty", bson.M{"$type": "string"}}}, bson.M{"ok": true, "qty": 2})
	require.Equal(t, "$and", r.Lookup("operatorName").StringValue())
	require.Equal(t, int32(1), r.Lookup("clausesNotSatisfied", "0", "index").Int32())
	require.Equal(t, "int", r.Lookup("clausesNotSatisfied", "0", "details", "consideredType").StringValue())
	// Each operator contributes one clause to the enclosing implicit AND.
	// An explicit logical array keeps its original child indexes.
	group := bson.D{
		{"ok", true},
		{"qty", bson.D{{"$exists", true}, {"$gte", 5}, {"$lt", 1}}},
		{"name", bson.D{{"$regex", "^a"}, {"$options", "i"}}},
		{"active", true},
	}
	r = failure(bson.M{"$or": bson.A{bson.M{"skip": true}, group}}, bson.M{"ok": true, "qty": 2, "name": "Bob"})
	require.Equal(t, int32(1), r.Lookup("clausesNotSatisfied", "1", "index").Int32())
	groupDetail := r.Lookup("clausesNotSatisfied", "1", "details").Document()
	require.Equal(t, "$and", groupDetail.Lookup("operatorName").StringValue())
	clauses, err := groupDetail.Lookup("clausesNotSatisfied").Array().Values()
	require.NoError(t, err)
	require.Len(t, clauses, 4)
	for i, op := range []string{"$gte", "$lt", "$regex", "$eq"} {
		clause := clauses[i].Document()
		require.Equal(t, int32(i+2), clause.Lookup("index").Int32())
		require.Equal(t, op, clause.Lookup("details", "operatorName").StringValue())
	}
	require.Equal(t, "i", clauses[2].Document().Lookup("details", "specifiedAs", "name", "$options").StringValue())
	r = failure(bson.M{"$or": bson.A{bson.M{"x": bson.M{"$exists": true}}, bson.M{"$jsonSchema": bson.M{"required": bson.A{"y"}}}}}, bson.M{})
	require.Equal(t, "path does not exist", r.Lookup("clausesNotSatisfied", "0", "details", "reason").StringValue())
	require.Equal(t, "y", r.Lookup("clausesNotSatisfied", "1", "details", "schemaRulesNotSatisfied", "0", "missingProperties", "0").StringValue())
	r = failure(bson.M{"$nor": bson.A{bson.M{"x": 1}, bson.M{"x": 2}}}, bson.M{"x": 2})
	require.Equal(t, int32(1), r.Lookup("clausesSatisfied", "0", "index").Int32())
	require.Equal(t, "comparison succeeded", r.Lookup("clausesSatisfied", "0", "details", "reason").StringValue())
	r = failure(bson.M{"x": bson.M{"$not": bson.M{"$lt": 4}}}, bson.M{"x": 2})
	require.Equal(t, "$lt", r.Lookup("details", "operatorName").StringValue())
	r = failure(bson.M{"x": bson.M{"$in": bson.A{3, 4}}}, bson.M{"x": bson.A{1, 2}})
	require.Equal(t, int32(1), r.Lookup("consideredValues", "0").Int32())

	r = failure(bson.M{"x": bson.M{"$ne": 2}}, bson.M{"x": 2})
	require.Equal(t, "comparison succeeded", r.Lookup("reason").StringValue())
	r = failure(bson.M{"x": bson.M{"$nin": bson.A{1, 2}}}, bson.M{"x": 2})
	require.Equal(t, "matching value found in array", r.Lookup("reason").StringValue())
	r = failure(bson.M{"x": bson.M{"$regex": "^a"}}, bson.M{"x": 1})
	require.Equal(t, "type did not match", r.Lookup("reason").StringValue())
	require.Equal(t, "int", r.Lookup("consideredType").StringValue())
	var expected []string
	require.NoError(t, r.Lookup("expectedTypes").Unmarshal(&expected))
	require.Equal(t, []string{"regex", "string", "symbol"}, expected)
	pattern := primitive.Regex{Pattern: "^a"}
	r = failure(bson.M{"x": pattern}, bson.M{"x": bson.A{2, false, 1}})
	require.Equal(t, "bool", r.Lookup("consideredTypes", "0").StringValue())
	require.Equal(t, "int", r.Lookup("consideredTypes", "1").StringValue())
	for _, v := range []any{"bee", primitive.Symbol("bee"), primitive.Regex{Pattern: "b"}} {
		r = failure(bson.M{"x": pattern}, bson.M{"x": bson.A{2, v}})
		require.Equal(t, "regular expression did not match", r.Lookup("reason").StringValue())
		require.Zero(t, r.Lookup("expectedTypes").Type)
	}
	r = failure(bson.M{"x": bson.D{{"$exists", true}, {"$regex", "^a"}, {"$options", "i"}}}, bson.M{"x": "bee"})
	require.Equal(t, int32(1), r.Lookup("clausesNotSatisfied", "0", "index").Int32())
	require.Equal(t, "i", r.Lookup("clausesNotSatisfied", "0", "details", "specifiedAs", "x", "$options").StringValue())
	r = failure(bson.M{"$and": bson.A{bson.M{"x": true}, bson.M{"y": true}}}, bson.M{"x": true})
	require.Equal(t, int32(1), r.Lookup("clausesNotSatisfied", "0", "index").Int32())

	for _, tc := range []struct {
		op     string
		arg    any
		reason string
	}{
		{"$size", 3, "array length was not equal to given size"},
		{"$all", bson.A{1, 3}, "array did not contain all specified values"},
		{"$elemMatch", bson.M{"$gt": 3}, "array did not satisfy the child predicate"},
	} {
		r = failure(bson.M{"x": bson.M{tc.op: tc.arg}}, bson.M{"x": bson.A{1, 2}})
		require.Equal(t, tc.reason, r.Lookup("reason").StringValue())
		require.Equal(t, int32(2), r.Lookup("consideredValue", "1").Int32())
		require.Zero(t, r.Lookup("consideredValues").Type)
	}
	r = failure(bson.M{"x": bson.M{"$all": bson.A{1, 2}}}, bson.M{"x": 1})
	require.Equal(t, "array did not contain all specified values", r.Lookup("reason").StringValue())
	require.Zero(t, r.Lookup("expectedType").Type)
	r = failure(bson.M{"x": bson.M{"$size": 2}}, bson.M{"x": 1})
	require.Equal(t, "array", r.Lookup("expectedType").StringValue())
	require.Equal(t, "int", r.Lookup("consideredType").StringValue())
	r = failure(bson.M{"x": bson.M{"$not": bson.M{"$size": 2}}}, bson.M{"x": bson.A{1, 2}})
	require.Equal(t, "array length was equal to given size", r.Lookup("details", "reason").StringValue())
	for op, v := range map[string]int{"$bitsAllSet": 1, "$bitsAnySet": 0, "$bitsAllClear": 1, "$bitsAnyClear": 3} {
		r = failure(bson.M{"x": bson.M{op: 3}}, bson.M{"x": v})
		require.Equal(t, "bitwise operator failed to match", r.Lookup("reason").StringValue())
	}
	r = failure(bson.M{"x": bson.M{"$bitsAllSet": 3}}, bson.M{"x": "text"})
	require.Equal(t, "binData", r.Lookup("expectedTypes", "0").StringValue())
	r = failure(bson.M{"x": bson.M{"$mod": bson.A{2, 1}}}, bson.M{"x": bson.A{2, 4, "text"}})
	require.Equal(t, "$mod did not evaluate to expected remainder", r.Lookup("reason").StringValue())
	require.Equal(t, "text", r.Lookup("consideredValues", "2").StringValue())
	r = failure(bson.M{"x": bson.M{"$mod": bson.A{2, 1}}}, bson.M{"x": "text"})
	require.Equal(t, "decimal", r.Lookup("expectedTypes", "0").StringValue())
	r = failure(bson.M{"x": bson.M{"$type": "bool"}}, bson.M{"x": bson.A{"v", 1, 2}})
	require.Equal(t, "int", r.Lookup("consideredTypes", "0").StringValue())
	require.Equal(t, "string", r.Lookup("consideredTypes", "1").StringValue())
	require.Zero(t, r.Lookup("consideredTypes", "2").Type)
}

func TestExpressionValidationDetails(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	failure := func(filter any) bson.Raw {
		t.Helper()
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"_id": 1, "qty": 0, "limit": 5, "empty": nil})
		var write mongo.WriteException
		require.ErrorAs(t, err, &write)
		require.Len(t, write.WriteErrors, 1)
		require.Equal(t, 121, write.WriteErrors[0].Code)
		details, err := write.WriteErrors[0].Details.LookupErr("details")
		require.NoError(t, err)
		return details.Document()
	}
	r := failure(bson.M{"$expr": bson.M{"$gt": bson.A{"$qty", "$limit"}}})
	require.Equal(t, "$expr", r.Lookup("operatorName").StringValue())
	require.False(t, r.Lookup("expressionResult").Boolean())
	require.Equal(t, "$qty", r.Lookup("specifiedAs", "$expr", "$gt", "0").StringValue())
	r = failure(bson.M{"$expr": "$qty"})
	require.Equal(t, int32(0), r.Lookup("expressionResult").Int32())
	r = failure(bson.M{"$expr": "$empty"})
	require.Equal(t, bson.TypeNull, r.Lookup("expressionResult").Type)
	r = failure(bson.M{"$expr": "$absent"})
	require.Zero(t, r.Lookup("expressionResult").Type)
	r = failure(bson.M{"$nor": bson.A{bson.M{"$expr": "$limit"}}})
	require.Equal(t, int32(5), r.Lookup("clausesSatisfied", "0", "details", "expressionResult").Int32())
	r = failure(bson.M{"$or": bson.A{bson.M{"$expr": "$qty"}, bson.M{"$sampleRate": 0}}})
	require.Equal(t, int32(0), r.Lookup("clausesNotSatisfied", "0", "details", "expressionResult").Int32())
	require.False(t, r.Lookup("clausesNotSatisfied", "1", "details", "expressionResult").Boolean())
	r = failure(bson.D{{"qty", bson.D{{"$gte", 0}, {"$lt", 3}}}, {"$expr", "$qty"}})
	require.Equal(t, int32(2), r.Lookup("clausesNotSatisfied", "0", "index").Int32())
	require.Equal(t, int32(0), r.Lookup("clausesNotSatisfied", "0", "details", "expressionResult").Int32())
	r = failure(bson.D{{"qty", 0}, {"$expr", "$qty"}})
	require.Equal(t, int32(0), r.Lookup("clausesNotSatisfied", "0", "details", "expressionResult").Int32())
	r = failure(bson.M{"$expr": bson.M{"$divide": bson.A{"$limit", "$qty"}}})
	require.Equal(t, "failed to evaluate aggregation expression", r.Lookup("reason").StringValue())
	require.Zero(t, r.Lookup("expressionResult").Type)

	r = failure(bson.M{"$and": bson.A{bson.M{"$expr": bson.M{"$divide": bson.A{"$limit", "$qty"}}}, bson.M{"$sampleRate": 0}}})
	require.Equal(t, "failed to evaluate aggregation expression", r.Lookup("clausesNotSatisfied", "0", "details", "reason").StringValue())
	require.Zero(t, r.Lookup("clausesNotSatisfied", "1").Type)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	decimalZero, err := primitive.ParseDecimal128("0")
	require.NoError(t, err)
	for _, tc := range []struct {
		expr    bson.M
		code    int32
		name    string
		message string
	}{
		{bson.M{"$divide": bson.A{"$limit", "$qty"}}, 2, "BadValue", "can't $divide by zero"},
		{bson.M{"$divide": bson.A{"$limit", "text"}}, 14, "TypeMismatch", "$divide only supports numeric types, not int and string"},
		{bson.M{"$mod": bson.A{"$limit", "$qty"}}, 16610, "Location16610", "can't $mod by zero"},
		{bson.M{"$mod": bson.A{"$limit", decimalZero}}, 5733415, "Location5733415", "can't $mod by zero"},
		{bson.M{"$mod": bson.A{"$limit", "text"}}, 16611, "Location16611", "$mod only supports numeric types, not int and string"},
		{bson.M{"$toInt": "invalid"}, 241, "ConversionFailure", ""},
		{bson.M{"$ln": decimalZero}, 28766, "Location28766", "$ln's argument must be a positive number, but is 0"},
		{bson.M{"$log10": decimal("-1.50")}, 28761, "Location28761", "$log10's argument must be a positive number, but is -1.5"},
		{bson.M{"$log": bson.A{decimal("-2"), 3}}, 28758, "Location28758", "$log's argument must be a positive number, but is -2"},
		{bson.M{"$log": bson.A{"$limit", decimal("1.00")}}, 28759, "Location28759", "$log's base must be a positive number not equal to 1, but is 1"},
		{bson.M{"$log": bson.A{"$qty", decimal("NaN")}}, 28758, "Location28758", "$log's argument must be a positive number, but is 0"},
		{bson.M{"$log": bson.A{decimal("NaN"), 1}}, 28759, "Location28759", "$log's base must be a positive number not equal to 1, but is 1"},
		{bson.M{"$sqrt": decimal("-1")}, 28714, "Location28714", "$sqrt's argument must be greater than or equal to 0"},
		{bson.M{"$abs": int64(math.MinInt64)}, 28680, "Location28680", "can't take $abs of long long min"},
	} {
		r = failure(bson.M{"$expr": tc.expr})
		d := r.Lookup("details").Document()
		require.Equal(t, tc.code, d.Lookup("code").Int32())
		require.Equal(t, tc.name, d.Lookup("codeName").StringValue())
		require.NotEmpty(t, d.Lookup("errmsg").StringValue())
		if tc.message != "" {
			require.Equal(t, tc.message, d.Lookup("errmsg").StringValue())
		}
	}
	err = c.Database().RunCommand(ctx, bson.D{{"aggregate", c.Name()}, {"pipeline", bson.A{
		bson.M{"$project": bson.M{"value": bson.M{"$mod": bson.A{1, "$_id"}}}},
	}}, {"cursor", bson.M{}}}).Err()
	var command mongo.CommandError
	require.ErrorAs(t, err, &command)
	require.Equal(t, int32(16610), command.Code)
	require.Equal(t, "Location16610", command.Name)

	divide := bson.M{"$expr": bson.M{"$divide": bson.A{"$limit", "$qty"}}}
	negated := bson.M{"$nor": bson.A{bson.M{"qty": 1}, divide, bson.M{"$sampleRate": 1}}}
	r = failure(negated)
	checkNegated := func(r bson.Raw) {
		t.Helper()
		require.Equal(t, int32(1), r.Lookup("clausesSatisfied", "0", "index").Int32())
		detail := r.Lookup("clausesSatisfied", "0", "details").Document()
		require.Equal(t, "$expr", detail.Lookup("operatorName").StringValue())
		require.Equal(t, "failed to evaluate aggregation expression", detail.Lookup("reason").StringValue())
		require.Zero(t, detail.Lookup("expressionResult").Type)
		require.Zero(t, r.Lookup("clausesSatisfied", "1").Type)
	}
	checkNegated(r)
	r = failure(bson.M{"$nor": bson.A{negated}})
	inner := r.Lookup("clausesSatisfied", "0", "details").Document()
	require.Equal(t, "failed to evaluate aggregation expression", inner.Lookup("clausesNotSatisfied", "1", "details", "reason").StringValue())
	r = failure(bson.M{"$and": bson.A{negated}})
	checkNegated(r.Lookup("clausesNotSatisfied", "0", "details").Document())
	r = failure(bson.M{"$nor": bson.A{bson.M{"$sampleRate": 1}}})
	require.True(t, r.Lookup("clausesSatisfied", "0", "details", "expressionResult").Boolean())
}

// A small command can produce much larger replies when every failure
// includes the same schema description.
func TestValidationBatchDetails(t *testing.T) {
	ctx, c := setup.Setup(t)
	const count = 20
	docs := make([]any, count)
	updates := make([]mongo.WriteModel, count)
	for i := range count {
		docs[i] = bson.M{"_id": i, "qty": 1}
		updates[i] = mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": i}).SetUpdate(bson.M{"$set": bson.M{"qty": 0}})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	validator := bson.M{"$jsonSchema": bson.M{"description": strings.Repeat("x", 60*1024), "properties": bson.M{"qty": bson.M{"minimum": 1}}}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", validator}}).Err())
	check := func(err error, offset int) {
		t.Helper()
		var bulk mongo.BulkWriteException
		require.ErrorAs(t, err, &bulk)
		require.Len(t, bulk.WriteErrors, count)
		total := 0
		for i, we := range bulk.WriteErrors {
			require.Equal(t, i, we.Index)
			require.Equal(t, 121, we.Code)
			require.Equal(t, int32(offset+i), we.Details.Lookup("failingDocumentId").Int32())
			if detail, ok := we.Details.Lookup("details").DocumentOK(); ok {
				total += len(detail)
			}
		}
		require.Greater(t, total, 900*1024)
		require.LessOrEqual(t, total, 1024*1024)
		require.Zero(t, bulk.WriteErrors[count-1].Details.Lookup("details").Type)
	}
	_, err = c.BulkWrite(ctx, updates, options.BulkWrite().SetOrdered(false))
	check(err, 0)
	for i := range count {
		docs[i] = bson.M{"_id": i + count, "qty": 0}
	}
	docs = append(docs, bson.M{"_id": 2 * count, "qty": 1})
	_, err = c.InsertMany(ctx, docs, options.InsertMany().SetOrdered(false))
	check(err, count)
	n, err := c.CountDocuments(ctx, bson.M{"qty": 1})
	require.NoError(t, err)
	require.EqualValues(t, count+1, n)

	// A mismatched filter forces an upsert with an already present _id.
	model := func(filter bson.M, qty int) mongo.WriteModel {
		return mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(bson.M{"$set": bson.M{"qty": qty}}).SetUpsert(true)
	}
	result, err := c.BulkWrite(ctx, []mongo.WriteModel{
		model(bson.M{"_id": 0}, 0),
		model(bson.M{"_id": "new"}, 1),
		model(bson.M{"_id": 1, "other": true}, 1),
		model(bson.M{"_id": "after"}, 1),
	}, options.BulkWrite().SetOrdered(false))
	var mixed mongo.BulkWriteException
	require.ErrorAs(t, err, &mixed)
	require.Len(t, mixed.WriteErrors, 2)
	require.Equal(t, 0, mixed.WriteErrors[0].Index)
	require.Equal(t, 121, mixed.WriteErrors[0].Code)
	require.Equal(t, int32(0), mixed.WriteErrors[0].Details.Lookup("failingDocumentId").Int32())
	require.Equal(t, 2, mixed.WriteErrors[1].Index)
	require.Equal(t, 11000, mixed.WriteErrors[1].Code)
	require.Equal(t, "new", result.UpsertedIDs[1])
	require.Equal(t, "after", result.UpsertedIDs[3])

	result, err = c.BulkWrite(ctx, []mongo.WriteModel{
		model(bson.M{"_id": "before"}, 1),
		model(bson.M{"_id": 1, "other": true}, 1),
		model(bson.M{"_id": "skipped"}, 1),
	}, options.BulkWrite().SetOrdered(true))
	require.ErrorAs(t, err, &mixed)
	require.Len(t, mixed.WriteErrors, 1)
	require.Equal(t, 1, mixed.WriteErrors[0].Index)
	require.Equal(t, 11000, mixed.WriteErrors[0].Code)
	require.Equal(t, "before", result.UpsertedIDs[0])
	n, err = c.CountDocuments(ctx, bson.M{"_id": "skipped"})
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestJSONSchemaNumeric(t *testing.T) {
	ctx, c := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		t.Helper()
		n, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return n
	}
	schema := func(rule bson.M) bson.M { return bson.M{"$jsonSchema": bson.M{"properties": bson.M{"n": rule}}} }
	cases := []struct {
		value any
		rule  bson.M
		match bool
	}{
		{0.3, bson.M{"multipleOf": 0.1}, true},
		{-0.3, bson.M{"multipleOf": decimal("0.1")}, true},
		{decimal("0.3"), bson.M{"multipleOf": 0.1}, true},
		{0.300000000000001, bson.M{"multipleOf": 0.1}, false},
		{decimal("0.3000000000000000000000000000000001"), bson.M{"multipleOf": 0.1}, false},
		{int64(9007199254740993), bson.M{"multipleOf": 2}, false},
		{int64(9007199254740993), bson.M{"minimum": float64(9007199254740992), "exclusiveMinimum": true}, true},
		{decimal("3E-6176"), bson.M{"multipleOf": decimal("1E-6176")}, true},
		{math.NaN(), bson.M{"maximum": 1}, false},
		{1, bson.M{"minimum": decimal("NaN")}, false},
		{decimal("NaN"), bson.M{"minimum": math.NaN()}, true},
		{math.NaN(), bson.M{"maximum": math.NaN(), "exclusiveMaximum": true}, false},
		{math.Inf(1), bson.M{"multipleOf": 1}, false},
		{math.Inf(-1), bson.M{"minimum": math.Inf(-1)}, true},
	}
	for i, tc := range cases {
		_, err := c.InsertOne(ctx, bson.M{"_id": i, "n": tc.value})
		require.NoError(t, err)
		filter := schema(tc.rule)
		filter["_id"] = i
		n, err := c.CountDocuments(ctx, filter)
		require.NoError(t, err, "case %d", i)
		require.Equal(t, tc.match, n == 1, "case %d", i)
	}
	for _, bad := range []struct {
		value any
		code  int32
	}{{0, 9}, {-1, 9}, {math.Inf(1), 2}, {decimal("NaN"), 2}} {
		_, err := c.Find(ctx, schema(bson.M{"multipleOf": bad.value}))
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, bad.code, ce.Code)
	}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", schema(bson.M{"multipleOf": 0.1})}}).Err())
	_, err := c.InsertOne(ctx, bson.M{"n": 0.3})
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.M{"n": 0.31})
	var write mongo.WriteException
	require.ErrorAs(t, err, &write)
	require.Len(t, write.WriteErrors, 1)
	require.Equal(t, 121, write.WriteErrors[0].Code)
	detail := write.WriteErrors[0].Details.Lookup("details", "schemaRulesNotSatisfied", "0", "propertiesNotSatisfied", "0", "details", "0").Document()
	require.Equal(t, "multipleOf", detail.Lookup("operatorName").StringValue())
	require.Equal(t, 0.31, detail.Lookup("consideredValue").Double())
}

func TestJSONSchemaSetEquality(t *testing.T) {
	ctx, c := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("9007199254740993")
	require.NoError(t, err)
	original := bson.D{{"n", int64(9007199254740993)}, {"items", bson.A{1, 2}}}
	repeated := bson.D{{"items", bson.A{int64(1), float64(2)}}, {"n", decimal}}
	reordered := bson.D{{"items", bson.A{2, 1}}, {"n", decimal}}
	rounded := bson.D{{"items", bson.A{1, 2}}, {"n", float64(9007199254740992)}}
	_, err = c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "v": bson.A{original, repeated}},
		bson.M{"_id": 2, "v": bson.A{original, reordered}},
		bson.M{"_id": 3, "v": bson.A{original, rounded}},
	})
	require.NoError(t, err)
	schema := func(rule bson.M) bson.M { return bson.M{"$jsonSchema": bson.M{"properties": bson.M{"v": rule}}} }
	unique := schema(bson.M{"uniqueItems": true})
	n, err := c.CountDocuments(ctx, unique)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	n, err = c.CountDocuments(ctx, schema(bson.M{"enum": bson.A{bson.A{repeated, original}}}))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	_, err = c.Find(ctx, schema(bson.M{"enum": bson.A{original, repeated}}))
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 9, ce.Code)
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", unique}}).Err())
	duplicate := func(items bson.A) bson.RawValue {
		t.Helper()
		_, err := c.InsertOne(ctx, bson.M{"v": items})
		var write mongo.WriteException
		require.ErrorAs(t, err, &write)
		require.Len(t, write.WriteErrors, 1)
		require.Equal(t, 121, write.WriteErrors[0].Code)
		rule := write.WriteErrors[0].Details.Lookup("details", "schemaRulesNotSatisfied", "0", "propertiesNotSatisfied", "0", "details", "0").Document()
		require.Equal(t, "uniqueItems", rule.Lookup("operatorName").StringValue())
		require.Equal(t, bson.TypeArray, rule.Lookup("consideredValue").Type)
		value, err := rule.LookupErr("duplicatedValue")
		require.NoError(t, err)
		return value
	}
	got := duplicate(bson.A{original, 1, repeated, 1})
	raw, err := bson.Marshal(repeated)
	require.NoError(t, err)
	require.Equal(t, bson.Raw(raw), got.Document())
	require.Equal(t, int64(9), duplicate(bson.A{1, 9, int64(9), 1}).Int64())
	require.Equal(t, bson.TypeNull, duplicate(bson.A{nil, 2, nil}).Type)
	require.True(t, math.IsNaN(duplicate(bson.A{math.NaN(), math.NaN()}).Double()))
}

func TestSchemaFailureOrder(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	for _, tc := range []struct {
		schema bson.D
		value  any
		want   []string
	}{
		{bson.D{{"minimum", 10}, {"maximum", 1}, {"multipleOf", 2}, {"enum", bson.A{6}}}, 5,
			[]string{"multipleOf", "maximum", "minimum", "enum"}},
		{bson.D{{"minLength", 5}, {"pattern", "^a"}, {"maxLength", 1}}, "xyz",
			[]string{"pattern", "maxLength", "minLength"}},
		{bson.D{{"items", bson.A{bson.M{"minimum": 3}}}, {"additionalItems", false}, {"uniqueItems", true}, {"maxItems", 1}, {"minItems", 3}}, bson.A{1, 1},
			[]string{"minItems", "maxItems", "uniqueItems", "items", "additionalItems"}},
		{bson.D{{"dependencies", bson.M{"n": bson.A{"missing"}}}, {"maxProperties", 1}, {"minProperties", 5}, {"required", bson.A{"absent"}}, {"patternProperties", bson.M{"^p": bson.M{"minimum": 2}}}, {"additionalProperties", false}, {"properties", bson.M{"n": bson.M{"minimum": 2}}}}, bson.M{"p": 1, "n": 1, "extra": 1},
			[]string{"properties", "additionalProperties", "patternProperties", "required", "minProperties", "maxProperties", "dependencies"}},
		{bson.D{{"bsonType", "int"}, {"enum", bson.A{1}}, {"not", bson.M{"type": "string"}}, {"oneOf", bson.A{bson.M{"type": "number"}}}, {"anyOf", bson.A{bson.M{"type": "array"}}}, {"allOf", bson.A{bson.M{"type": "object"}}}}, "abc",
			[]string{"allOf", "anyOf", "oneOf", "not", "enum", "bsonType"}},
	} {
		for range 2 {
			validator := bson.M{"$jsonSchema": bson.M{"properties": bson.M{"v": tc.schema}}}
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", validator}}).Err())
			_, err = c.InsertOne(ctx, bson.M{"_id": 1, "v": tc.value})
			var write mongo.WriteException
			require.ErrorAs(t, err, &write)
			require.Len(t, write.WriteErrors, 1)
			require.Equal(t, 121, write.WriteErrors[0].Code)
			rules, err := write.WriteErrors[0].Details.Lookup("details", "schemaRulesNotSatisfied", "0", "propertiesNotSatisfied", "0", "details").Array().Values()
			require.NoError(t, err)
			var got []string
			for _, rule := range rules {
				got = append(got, rule.Document().Lookup("operatorName").StringValue())
			}
			require.Equal(t, tc.want, got)
			slices.Reverse(tc.schema)
		}
	}
}

// TestExpressionOperatorFailures checks the exception embedded in error 121.
func TestExpressionOperatorFailures(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	for _, tc := range []struct {
		op      string
		arg     any
		code    int32
		message string
	}{
		{"$year", "$qty", 16006, "can't convert from BSON type int to Date"},
		{"$dateToString", bson.M{"date": "$qty"}, 16006, "can't convert from BSON type int to Date"},
		{"$dateToParts", bson.M{"date": "$qty"}, 16006, "can't convert from BSON type int to Date"},
		{"$dateFromString", bson.M{"dateString": "$qty"}, 241, "$dateFromString requires that 'dateString' be a string, found: int with value 0"},
		{"$dateAdd", bson.M{"startDate": "$qty", "unit": "day", "amount": 1}, 5166403, "$dateAdd requires startDate to be convertible to a date"},
		{"$dateSubtract", bson.M{"startDate": "$qty", "unit": "day", "amount": 1}, 5166403, "$dateSubtract requires startDate to be convertible to a date"},
		{"$dateDiff", bson.M{"startDate": "$qty", "endDate": "$_id", "unit": "day"}, 5166307, "$dateDiff requires 'startDate' to be a date, but got int"},
		{"$dateDiff", bson.M{"endDate": "$qty", "startDate": "$_id", "unit": "day"}, 5166307, "$dateDiff requires 'endDate' to be a date, but got int"},
		{"$dateTrunc", bson.M{"date": "$qty", "unit": "day"}, 5439012, "$dateTrunc requires 'date' to be a date, but got int"},
		{"$dateFromParts", bson.M{"year": "bad"}, 40515, "'year' must evaluate to an integer, found string with value \"bad\""},
		{"$dateAdd", bson.M{"startDate": "$_id", "unit": "bogus", "amount": "$limit"}, 9, "$dateAdd parameter 'unit' value parsing failed :: caused by :: unknown time unit value: bogus"},
		{"$dateTrunc", bson.M{"date": "$_id", "unit": "day", "binSize": "$qty"}, 5439018, "$dateTrunc requires 'binSize' to be greater than 0, but got value 0"},
		{"$dateDiff", bson.M{"startDate": "$_id", "endDate": "$_id", "unit": "$qty"}, 5439013, "$dateDiff requires 'unit' to be a string, but got int"},
		{"$dateToString", bson.M{"date": "$_id", "timezone": "$qty"}, 40517, "timezone must evaluate to a string, found int"},
		{"$year", bson.M{"date": "$_id", "timezone": "bad"}, 40485, "unrecognized time zone identifier: \"bad\""},
		{"$dateFromString", bson.M{"dateString": "2024-01-02T03:04:05Z", "timezone": "Europe/Helsinki"}, 241, "you cannot pass in a date/time string with time zone information ('Z') together with a timezone argument"},
		{"$dateFromString", bson.M{"dateString": "2024-01-02T03:04:05Z", "format": "%Y-%m-%dT%H:%M:%S%z", "timezone": "Europe/Helsinki"}, 241, "you cannot pass in a date/time string with time zone information ('Z') together with a timezone argument"},
		{"$dateFromString", bson.M{"dateString": "2024-01-02T03:04:05+0200", "format": "%Y-%m-%dT%H:%M:%S%z", "timezone": "Europe/Helsinki"}, 241, "you cannot pass in a date/time string with GMT offset together with a timezone argument"},
		{"$dateFromString", bson.M{"dateString": "2024-01-02T03:04:05+02:00", "timezone": "Europe/Helsinki"}, 241, "you cannot pass in a date/time string with GMT offset together with a timezone argument"},
		{"$dateFromString", bson.M{"dateString": "2024-01-02 UTC", "timezone": "Europe/Helsinki"}, 241, "you cannot pass in a date/time string with time zone information ('UTC') together with a timezone argument"},
		{"$dateFromString", bson.M{"dateString": "", "timezone": "Europe/Helsinki"}, 241, "Error parsing date string ''; 0: Empty string '\u0000'"},
		{"$size", "$missing", 17124, "The argument to $size must be an array, but was of type: missing"},
		{"$size", nil, 17124, "The argument to $size must be an array, but was of type: null"},
		{"$in", bson.A{1, "$missing"}, 40081, "$in requires an array as a second argument, found: missing"},
		{"$in", bson.A{1, nil}, 40081, "$in requires an array as a second argument, found: null"},
		{"$arrayElemAt", bson.A{bson.A{}, "text"}, 28690, "$arrayElemAt's second argument must be a numeric value, but is string"},
		{"$arrayElemAt", bson.A{bson.A{}, 1.5}, 28691, "$arrayElemAt's second argument must be representable as a 32-bit integer: 1.5"},
		{"$arrayElemAt", bson.A{bson.A{}, int64(1) << 32}, 28691, "$arrayElemAt's second argument must be representable as a 32-bit integer: 4.29497e+09"},
		{"$range", bson.A{"bad", 1}, 34443, "$range requires a numeric starting value, found value of type: string"},
		{"$range", bson.A{1.5, 2}, 34444, "$range requires a starting value that can be represented as a 32-bit integer, found value: 1.5"},
		{"$range", bson.A{1, "bad"}, 34445, "$range requires a numeric ending value, found value of type: string"},
		{"$range", bson.A{0, 1.5}, 34446, "$range requires an ending value that can be represented as a 32-bit integer, found value: 1.5"},
		{"$range", bson.A{0, 1, "bad"}, 34447, "$range requires a numeric step value, found value of type:string"},
		{"$range", bson.A{0, 1, 1.5}, 34448, "$range requires a step value that can be represented as a 32-bit integer, found value: 1.5"},
		{"$setDifference", bson.A{"$limit", bson.A{}}, 17048, "both operands of $setDifference must be arrays. First argument is of type: int"},
		{"$size", "$limit", 17124, "The argument to $size must be an array, but was of type: int"},
		{"$arrayElemAt", bson.A{"$limit", 0}, 28689, "$arrayElemAt's first argument must be an array, but is int"},
		{"$first", "$limit", 28689, "$first's argument must be an array, but is int"},
		{"$last", "$limit", 28689, "$last's argument must be an array, but is int"},
		{"$in", bson.A{1, "$limit"}, 40081, "$in requires an array as a second argument, found: int"},
		{"$concatArrays", bson.A{bson.A{}, "$limit"}, 28664, "$concatArrays only supports arrays, not int"},
		{"$reverseArray", "$limit", 34435, "The argument to $reverseArray must be an array, but was of type: int"},
		{"$indexOfArray", bson.A{"$limit", 0}, 40090, "$indexOfArray requires an array as a first argument, found: int"},
		{"$slice", bson.A{"$limit", 0}, 28724, "First argument to $slice must be an array, but is of type: int"},
		{"$range", bson.A{0, 1, "$qty"}, 34449, "$range requires a non-zero step value"},
		{"$zip", bson.M{"inputs": bson.A{"$limit"}}, 34468, "$zip found a non-array expression in input: 5"},
		{"$arrayToObject", "$limit", 40386, "$arrayToObject requires an array input, found: int"},
		{"$objectToArray", "$limit", 40390, "$objectToArray requires a document input, found: int"},
		{"$map", bson.M{"input": "$limit", "in": "$$this"}, 16883, "input to $map must be an array not int"},
		{"$filter", bson.M{"input": "$limit", "cond": true}, 28651, "input to $filter must be an array not int"},
		{"$reduce", bson.M{"input": "$limit", "initialValue": 0, "in": "$$this"}, 40080, "$reduce requires that 'input' be an array, found: 5"},
		{"$sortArray", bson.M{"input": "$limit", "sortBy": 1}, 2942504, "The input argument to $sortArray must be an array, but was of type: int"},
		{"$setUnion", bson.A{bson.A{}, "$limit"}, 17043, "All operands of $setUnion must be arrays. One argument is of type: int"},
		{"$setIntersection", bson.A{bson.A{}, "$limit"}, 17047, "All operands of $setIntersection must be arrays. One argument is of type: int"},
		{"$setDifference", bson.A{bson.A{}, "$limit"}, 17049, "both operands of $setDifference must be arrays. Second argument is of type: int"},
		{"$setEquals", bson.A{bson.A{}, "$limit"}, 17044, "All operands of $setEquals must be arrays. 2-th argument is of type: int"},
		{"$setIsSubset", bson.A{bson.A{}, "$limit"}, 17042, "both operands of $setIsSubset must be arrays. Second argument is of type: int"},
		{"$allElementsTrue", "$limit", 17040, "$allElementsTrue's argument must be an array, but is int"},
		{"$anyElementTrue", "$limit", 17041, "$anyElementTrue's argument must be an array, but is int"},
		{"$concat", "$limit", 16702, "$concat only supports strings, not int"},
		{"$strLenCP", "$limit", 34471, "$strLenCP requires a string argument, found: int"},
		{"$strLenBytes", "$limit", 34473, "$strLenBytes requires a string argument, found: int"},
		{"$split", bson.A{"$limit", "a"}, 40085, "$split requires an expression that evaluates to a string as a first argument, found: int"},
		{"$add", bson.A{"$limit", "text"}, 14, "$add only supports numeric or date types, not string"},
		{"$subtract", bson.A{"$limit", "text"}, 14, "can't $subtract string from int"},
		{"$multiply", bson.A{"$limit", "text"}, 14, "$multiply only supports numeric types, not string"},
		{"$pow", bson.A{"$limit", "text"}, 28763, "$pow's exponent must be numeric, not string"},
		{"$round", bson.A{"$limit", 101}, 51083, "cannot apply $round with precision value 101 value must be in [-20, 100]"},
		{"$trunc", bson.A{"$limit", 101}, 51083, "cannot apply $trunc with precision value 101 value must be in [-20, 100]"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			filter := bson.M{"$expr": bson.M{tc.op: tc.arg}}
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
			_, err := c.InsertOne(ctx, bson.M{"qty": 0, "limit": 5})
			var write mongo.WriteException
			require.ErrorAs(t, err, &write)
			require.Len(t, write.WriteErrors, 1)
			failure := write.WriteErrors[0]
			require.Equal(t, 121, failure.Code)
			d := failure.Details.Lookup("details", "details")
			require.Equal(t, bson.TypeEmbeddedDocument, d.Type, failure.Details.String())
			name := fmt.Sprintf("Location%d", tc.code)
			switch tc.code {
			case 9:
				name = "FailedToParse"
			case 241:
				name = "ConversionFailure"
			case 14:
				name = "TypeMismatch"
			}
			require.Equal(t, tc.code, d.Document().Lookup("code").Int32(), d.String())
			require.Equal(t, name, d.Document().Lookup("codeName").StringValue())
			require.Equal(t, tc.message, d.Document().Lookup("errmsg").StringValue())
		})
	}

	// Field-dependent operands must not be evaluated against an empty document.
	valid := bson.M{"$expr": bson.M{"$and": bson.A{
		bson.M{"$strLenCP": "$label"}, bson.M{"$setEquals": bson.A{"$values", bson.A{1, 2}}}, bson.M{"$allElementsTrue": "$values"},
	}}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", valid}}).Err())
	_, err = c.InsertOne(ctx, bson.M{"label": "ok", "values": bson.A{1, 2}})
	require.NoError(t, err)
}

func TestSchemaLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "tags": bson.A{"a", "A"}},
		bson.M{"_id": 2, "name": "ecole", "tags": bson.A{"a", "a"}},
		bson.M{"_id": 3, "name": "ECOLE", "tags": bson.A{bson.M{"v": "a"}, bson.M{"v": "A"}}},
		bson.M{"_id": 4, "name": "other", "tags": bson.A{"a", "A"}},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1}
	filter := func(props bson.M) bson.M {
		return bson.M{"$and": bson.A{bson.M{"name": "ecole"}, bson.M{"$jsonSchema": bson.M{"properties": props}}}}
	}
	for _, tc := range []struct {
		name, field string
		rule        bson.M
		want        []int32
	}{
		{"Enum", "name", bson.M{"enum": bson.A{"ecole"}}, []int32{2}},
		{"DistinctSpellings", "name", bson.M{"enum": bson.A{"École", "ecole"}}, []int32{1, 2}},
		{"UniqueItems", "tags", bson.M{"uniqueItems": true}, []int32{1, 3}},
		{"ArrayOrder", "tags", bson.M{"enum": bson.A{bson.A{"A", "a"}}}, []int32{}},
		{"Nested", "tags", bson.M{"enum": bson.A{bson.A{bson.M{"v": "a"}, bson.M{"v": "A"}}}}, []int32{3}},
		{"Pattern", "name", bson.M{"pattern": "^E"}, []int32{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := filter(bson.M{tc.field: tc.rule})
			cur, err := c.Find(ctx, q, options.Find().SetSort(bson.D{{"_id", 1}}).SetBatchSize(1).SetCollation(locale))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			ids := make([]int32, len(rows))
			for i, r := range rows {
				ids[i] = r["_id"].(int32)
			}
			require.Equal(t, tc.want, ids)
			n, err := c.CountDocuments(ctx, q, options.Count().SetCollation(locale))
			require.NoError(t, err)
			require.EqualValues(t, len(tc.want), n)
			values, err := c.Distinct(ctx, "name", q, options.Distinct().SetCollation(locale))
			require.NoError(t, err)
			require.Len(t, values, min(1, len(tc.want)))
		})
	}
	dup := filter(bson.M{"name": bson.M{"enum": bson.A{"ecole", "ecole"}}})
	_, err = c.Find(ctx, dup, options.Find().SetCollation(locale))
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 9, ce.Code)
	q := filter(bson.M{"tags": bson.M{"uniqueItems": true}})
	res, err := c.UpdateMany(ctx, q, bson.M{"$set": bson.M{"selected": true}}, options.Update().SetCollation(locale))
	require.NoError(t, err)
	require.EqualValues(t, 2, res.ModifiedCount)
}

func calendarValidator(t *testing.T, ctx context.Context, c *mongo.Collection) func(bson.M, string, string) {
	t.Helper()
	check := conversionValidator(t, ctx, c)
	return func(expr bson.M, input, message string) {
		t.Helper()
		check(expr, input, "Error parsing date string '"+input+"'; "+message)
	}
}

func conversionValidator(t *testing.T, ctx context.Context, c *mongo.Collection) func(bson.M, string, string) {
	t.Helper()
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	return func(expr bson.M, input, message string) {
		t.Helper()
		checkConversionFailure(t, ctx, c, expr, input, 241, message)
	}
}

func checkConversionFailure(t *testing.T, ctx context.Context, c *mongo.Collection, expr bson.M, input any, code int32, message string) {
	t.Helper()
	filter := bson.M{"$expr": expr}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
	_, err := c.InsertOne(ctx, bson.M{"s": input})
	var write mongo.WriteException
	require.ErrorAs(t, err, &write)
	require.Len(t, write.WriteErrors, 1)
	failure := write.WriteErrors[0]
	require.Equal(t, 121, failure.Code)
	d := failure.Details.Lookup("details", "details")
	require.Equal(t, bson.TypeEmbeddedDocument, d.Type, failure.Details.String())
	require.Equal(t, code, d.Document().Lookup("code").Int32())
	name := fmt.Sprintf("Location%d", code)
	if code == 2 {
		name = "BadValue"
	} else if code == 241 {
		name = "ConversionFailure"
	}
	require.Equal(t, name, d.Document().Lookup("codeName").StringValue())
	require.Equal(t, message, d.Document().Lookup("errmsg").StringValue())
}

func TestExpressionBinaryFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := conversionValidator(t, ctx, c)
	const mismatch = "Only the 'uuid' format is allowed with the UUID subtype"
	for _, tc := range []struct {
		format, input, reason string
		subtype               int
	}{
		{"hex", "xyz", "Hex blob with odd digit count", 0},
		{"hex", "0z", `The character \x7a failed to parse from hex.`, 0},
		{"hex", "á", `The character \xc3 failed to parse from hex.`, 0},
		{"base64", "ab", "invalid base64", 0},
		{"base64", "AB=C", "Invalid base64 character", 0},
		{"base64url", "/", "invalid base64", 0},
		{"base64url", "++//", "Invalid base64 character", 0},
		{"base64url", "a=b", "Invalid base64 character", 0},
		{"uuid", "bad", "Invalid UUID string: bad", 4},
		{"uuid", "abc", mismatch, 0},
		{"hex", "abc", mismatch, 4},
		{"auto", "abc", "Invalid format 'auto'", 0},
	} {
		spec := bson.M{"input": "$s", "to": bson.M{"type": "binData", "subtype": tc.subtype}, "format": tc.format}
		check(bson.M{"$convert": spec}, tc.input, fmt.Sprintf("Failed to parse BinData '%s' in $convert with no onError value: %s", tc.input, tc.reason))
		spec["onError"] = true
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{"$expr": bson.M{"$convert": spec}}}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"s": tc.input})
		require.NoError(t, err, tc.format)
	}
	data := primitive.Binary{Data: []byte{0xff}}
	target := func(subtype any) bson.M { return bson.M{"type": "binData", "subtype": subtype} }
	type failure struct {
		input, to, format, order any
		code                     int32
		message                  string
	}
	cases := []failure{
		{data, "string", "utf8", nil, 241, `Failed to convert 'BinData(0, "FF")' to string in $convert with no onError value: BinData does not represent a valid UTF-8 string`},
		{data, "string", "uuid", nil, 241, `Failed to convert 'BinData(0, "FF")' to string in $convert with no onError value: BinData does not represent a valid UUID`},
		{data, "string", nil, nil, 4341115, "Format must be speficied when converting from 'binData' to 'string'"},
		{"ab", "binData", nil, nil, 4341115, "Format must be speficied when converting from 'string' to 'binData'"},
		{"ab", "binData", 1, nil, 4341114, "$convert requires that 'format' be a string, found: int with value 1"},
		{"ab", "binData", "bad", nil, 4341125, "Invalid 'format' argument for $convert: bad"},
		{"ab", target("bad"), "hex", nil, 4341108, "For BinData, $convert's 'subtype' argument must be a number, but is string"},
		{"ab", target(1.5), "hex", nil, 4341106, "In $convert, numeric 'subtype' argument is not an integer"},
		{"ab", target(10), "hex", nil, 4341107, "In $convert, numeric value for 'subtype' does not correspond to a BinData type: 10"},
	}
	numeric := true
	if setup.IsMongoDB(t) {
		var build struct{ Version string }
		require.NoError(t, c.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		numeric = !strings.HasPrefix(build.Version, "8.0.")
	}
	if numeric {
		short := primitive.Binary{Data: []byte{1, 2, 3}}
		for _, to := range []string{"int", "long", "double"} {
			cases = append(cases, failure{short, to, nil, nil, 241, `Failed to convert 'BinData(0, "010203")' to number in $convert because of invalid length: 3`})
		}
		cases = append(cases,
			failure{data, "int", nil, 1, 9130001, "$convert requires that 'byteOrder' be a string, found: int with value 1"},
			failure{data, "int", nil, "bad", 9130002, "Invalid 'byteOrder' argument for $convert: bad"})
	}
	for _, tc := range cases {
		spec := bson.M{"input": "$s", "to": tc.to}
		if tc.format != nil {
			spec["format"] = tc.format
		}
		if tc.order != nil {
			spec["byteOrder"] = tc.order
		}
		if tc.code != 241 {
			spec["onError"] = true
		}
		checkConversionFailure(t, ctx, c, bson.M{"$convert": spec}, tc.input, tc.code, tc.message)
	}
}

// TestExpressionConversionFailures checks errors propagated from nested
// expressions through collection validation, including fallback scope.
func TestExpressionConversionFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := conversionValidator(t, ctx, c)
	invalid, partial := "Did not consume any digits", "Did not consume whole string."
	if setup.IsMongoDB(t) {
		var build struct{ Version string }
		require.NoError(t, c.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		if strings.HasPrefix(build.Version, "9.") {
			invalid, partial = "Invalid number", "Did not consume whole string"
		}
	}
	const trailing = "Did not consume whole string."
	for _, tc := range []struct{ op, input, reason string }{
		{"$toInt", "", "No digits"},
		{"$toInt", "+", "No digits"},
		{"$toInt", "2147483648", "Overflow"},
		{"$toInt", "-2147483649", "Overflow"},
		{"$toInt", "2147483648z", trailing},
		{"$toInt", "9999999999999999999999z", "Overflow"},
		{"$toInt", " 1", trailing},
		{"$toLong", "-", "No digits"},
		{"$toLong", "9223372036854775808", "Overflow"},
		{"$toLong", "-9223372036854775809", "Overflow"},
		{"$toLong", "1.5", trailing},
		{"$toLong", "-0x10", trailing},
		{"$toDouble", "", "Empty string"},
		{"$toDouble", " 1", "Leading whitespace"},
		{"$toDouble", "-x", invalid},
		{"$toDouble", "1e", partial},
		{"$toDouble", "1_2", partial},
		{"$toDouble", "1e999z", "Out of range"},
		{"$toDouble", "1e-500", "Out of range"},
		{"$toDecimal", "", "Empty string"},
		{"$toDecimal", "1x", "Failed to parse string to decimal"},
		{"$toDecimal", "1e9999", "Conversion from string to decimal would overflow"},
		{"$toDecimal", "1e-9999", "Conversion from string to decimal would underflow"},
		{"$toObjectId", "bad", "Invalid string length for parsing to OID, expected 24 but found 3"},
		{"$toObjectId", "0123456789abcdef0123456g", "Invalid character found in hex string: g"},
		{"$toObjectId", "G1234567890123456789012z", "Invalid character found in hex string: G"},
	} {
		kind := "number"
		if tc.op == "$toObjectId" {
			kind = "objectId"
		}
		msg := fmt.Sprintf("Failed to parse %s '%s' in $convert with no onError value: %s", kind, tc.input, tc.reason)
		input := bson.M{"$concat": bson.A{"$s", ""}}
		check(bson.M{"$eq": bson.A{bson.M{tc.op: input}, nil}}, tc.input, msg)
	}
	for _, target := range []string{"int", "long", "decimal", "double"} {
		check(bson.M{"$convert": bson.M{"to": target, "input": "$s"}}, "0x10", "Illegal hexadecimal input in $convert with no onError value: 0x10")
	}
	outer := bson.M{"$convert": bson.M{"to": "string", "onError": true, "input": bson.M{"$toInt": "$s"}}}
	check(outer, "bad", "Failed to parse number 'bad' in $convert with no onError value: "+trailing)
	for _, target := range []string{"int", "long", "double", "decimal", "objectId"} {
		expr := bson.M{"$convert": bson.M{"input": "$s", "to": target, "onError": bson.M{"$eq": bson.A{"$s", "bad"}}}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{"$expr": expr}}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"s": "bad"})
		require.NoError(t, err, target)
	}
}

func TestExpressionCalendarFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	checkFailure := calendarValidator(t, ctx, c)
	for _, tc := range []struct {
		expr           bson.M
		input, message string
	}{
		{bson.M{"$toDate": "$s"}, "2023-02-29", "11: The parsed date was invalid '\x00'"},
		{bson.M{"$toDate": "$s"}, "20240230", "9: The parsed date was invalid '\x00'"},
		{bson.M{"$toDate": "$s"}, "", "0: Empty string '\x00'"},
		{bson.M{"$convert": bson.M{"to": "date", "input": "$s"}}, "2024-02-30T12:34:56.123+02:00", "30: The parsed date was invalid '\x00'"},
		{bson.M{"$year": bson.M{"$toDate": "$s"}}, "2024-04-31", "11: The parsed date was invalid '\x00'"},
		{bson.M{"$dateFromString": bson.M{"dateString": "$s"}}, "2024-13-01", "6: Unexpected character '3'"},
		{bson.M{"$dateFromString": bson.M{"dateString": "$s"}}, "2024-01-32", "9: Unexpected character '2'"},
		{bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": "%Y-%m-%d"}}, "2024-02-30", "10: The parsed date was invalid '\x00'"},
		{bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": "%Y-%m-%d"}}, "2024-02-29X", "10: Trailing data 'X'"},
		{bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": "%Y-%m-%d"}}, "2024-02-30T12:34:56Z", "10: Trailing data 'T'; 10: The parsed date was invalid 'T'"},
	} {
		checkFailure(tc.expr, tc.input, tc.message)
		_, err := c.InsertOne(ctx, bson.M{"s": "2024-02-29"})
		require.NoError(t, err)
	}
	for _, expr := range []bson.M{
		{"$convert": bson.M{"input": "$s", "to": "date", "onError": true}},
		{"$dateFromString": bson.M{"dateString": "$s", "format": "%Y-%m-%d", "onError": true}},
	} {
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{"$expr": expr}}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"s": "1900-02-29"})
		require.NoError(t, err)
	}
}

func TestExpressionAutomaticClocks(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := calendarValidator(t, ctx, c)
	const unknown = "passing a time zone identifier as part of the string is not allowed"
	const day = "2024-01-02"
	for _, tc := range []struct{ clock, message string }{
		{"Txx:12:34Z", "10: " + unknown + " 'T'; 13: Unexpected character ':'; 19: Double timezone specification 'Z'"},
		{"Txx:34:56", "10: " + unknown + " 'T'; 13: Unexpected character ':'; 14: Unexpected character '3'"},
		{"T12:xx:56Z", "13: Unexpected character ':'; 14: " + unknown + " 'x'; 16: Unexpected character ':'; 17: Unexpected character '5'; 18: Unexpected character '6'; 19: Double timezone specification 'Z'"},
		{"T12:34:xxZ", "16: Unexpected character ':'; 17: " + unknown + " 'x'"},
		{" 12:34:SS", "16: Unexpected character ':'; 17: " + unknown + " 'S'"},
		{"T12:34:xx+02:00", "16: Unexpected character ':'; 17: " + unknown + " 'x'; 19: Double timezone specification '+'"},
		{"T12:34:56.abc", "20: " + unknown + " 'a'"},
		{"T12:34:56.123bad", "23: " + unknown + " 'b'"},
		{"T12:34:56 XYZ", "20: " + unknown + " 'X'"},
		{"T12:34:x5", "16: Unexpected character ':'; 18: Unexpected character '5'"},
		{"T12:x3:45", "13: Unexpected character ':'; 15: Double time specification '3'"},
		{"T12::56", "13: Unexpected character ':'; 14: Unexpected character ':'; 15: Unexpected character '5'; 16: Unexpected character '6'"},
		{"T12:34:", "16: Unexpected character ':'"},
		{"T1:2:3.4", "17: Unexpected character '4'"},
		{"T12:34:56,123", "20: Unexpected character '1'; 21: Unexpected character '2'; 22: Unexpected character '3'"},
		{"T1:2:60", "18: The parsed time was invalid '\x00'"},
		{"T24:0:0", "18: The parsed time was invalid '\x00'"},
		{"T1:61:01", "14: Double time specification '1'"},
		{"T1:2:62", "16: Unexpected character '2'"},
	} {
		check(bson.M{"$toDate": "$s"}, day+tc.clock, tc.message)
	}
	for _, tc := range []struct{ clock, utc string }{
		{"T1:2", "01:02:00"},
		{" 1:2:3", "01:02:03"},
		{"T12:3:4Z", "12:03:04"},
		{"T1:2:3x", "12:02:03"},
		{"T12:34:5x", "23:34:05"},
		{"T12:34:56.Z", "12:34:56"},
		{"T1:2:3.", "01:02:03"},
		{"T12:34:56.1234", "12:34:56.123"},
		{"T12:34:xx", ""},
	} {
		var want any = "fallback"
		if tc.utc != "" {
			parsed, err := time.Parse(time.RFC3339, day+"T"+tc.utc+"Z")
			require.NoError(t, err)
			want = primitive.NewDateTimeFromTime(parsed)
		}
		var checks bson.A
		for _, expr := range []bson.M{
			{"$convert": bson.M{"input": "$s", "to": "date", "onError": "fallback"}},
			{"$dateFromString": bson.M{"dateString": "$s", "onError": "fallback"}},
		} {
			checks = append(checks, bson.M{"$eq": bson.A{expr, want}})
		}
		filter := bson.M{"$expr": bson.M{"$and": checks}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"s": day + tc.clock})
		require.NoError(t, err, tc.clock)
	}
}

func TestExpressionClockFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := calendarValidator(t, ctx, c)
	auto := bson.M{"$toDate": "$s"}
	formatted := bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": "%Y-%m-%dT%H:%M:%SZ"}}
	for _, tc := range []struct {
		input, automatic, explicit string
	}{
		{"2024-02-29T23:59:60Z", "21: The parsed time was invalid '\x00'", "20: The parsed time was invalid '\x00'"},
		{"2024-02-29T25:22:00Z", "12: Double time specification '5'", "20: The parsed time was invalid '\x00'"},
		{"2024-02-29T12:61:00Z", "15: Double time specification '1'", "20: The parsed time was invalid '\x00'"},
		{"2024-02-29T12:34:62Z", "18: Unexpected character '2'", "20: The parsed time was invalid '\x00'"},
		{"2024-02-30T24:00:00Z", "21: The parsed time was invalid '\x00'; 21: The parsed date was invalid '\x00'", "20: The parsed time was invalid '\x00'; 20: The parsed date was invalid '\x00'"},
		{"2024-02-29T24:00", "17: The parsed time was invalid '\x00'", "16: Not enough data available to satisfy format '\x00'; 16: The parsed time was invalid '\x00'"},
	} {
		check(auto, tc.input, tc.automatic)
		check(formatted, tc.input, tc.explicit)
	}
	check(formatted, "2024/02/30T24:00:00ZX", "4: Format literal not found '/'; 7: Format literal not found '/'; 20: Trailing data 'X'; 20: The parsed time was invalid 'X'; 20: The parsed date was invalid 'X'")
	_, err := c.InsertOne(ctx, bson.M{"s": "2024-02-29T23:59:59Z"})
	require.NoError(t, err)
	expr := bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": "%Y-%m-%dT%H:%M:%SZ", "onError": "fallback"}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{"$expr": bson.M{"$eq": bson.A{expr, "fallback"}}}}}).Err())
	_, err = c.InsertOne(ctx, bson.M{"s": "2024-02-29T23:59:60Z"})
	require.NoError(t, err)
}

func TestExpressionDateDigits(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := calendarValidator(t, ctx, c)
	const clock = "%Y-%m-%dT%H:%M:%S"
	for _, tc := range []struct{ format, input, message string }{
		{"%Y-%m-%d", "xx", "0: Unexpected data found. 'x'; 0: A four digit year could not be found 'x'; 2: Not enough data available to satisfy format '\x00'"},
		{"%Y-%m-%d", "2024-xx-02", "5: Unexpected data found. 'x'; 10: Not enough data available to satisfy format '\x00'"},
		{"%Y-%m-%d", "2024-01-xx", "8: Unexpected data found. 'x'; 8: A two digit day could not be found 'x'"},
		{"%Y-%m-%d", "2024-01-x02", "8: Unexpected data found. 'x'"},
		{"%j-%Y", "001-2024", "0: A 'day of year' can only come after a year has been found '0'"},
		{"%Y-%j", "2024-xx", "5: Unexpected data found. 'x'; 5: A three digit day-of-year could not be found 'x'"},
		{"%G-%V-%u", "2024-01-x", "8: A single digit day of week could not be found 'x'"},
		{clock, "2024-01-02T1:2:3", "13: A two digit minute could not be found '2'; 15: A two digit second could not be found '3'"},
		{clock, "2024-01-02T12:xx:59", "14: Unexpected data found. 'x'; 19: Not enough data available to satisfy format '\x00'"},
		{clock, "2024-01-02T12:00:x9", "17: Unexpected data found. 'x'; 17: A two digit second could not be found 'x'"},
		{clock + ".%L", "2024-01-02T12:00:00.xxx", "20: Unexpected data found. 'x'; 20: A three digit millisecond could not be found 'x'"},
	} {
		check(bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": tc.format}}, tc.input, tc.message)
	}
	for _, tc := range []struct {
		format, input string
		want          any
	}{
		{clock + ".%L", "2024-01-02T1:02:03.4", primitive.DateTime(1704157323400)},
		{"%G-%V-%u", "x2024-x01-x2", primitive.DateTime(1704153600000)},
		{clock, "2024-01-02T12:30:1", "fallback"},
	} {
		expr := bson.M{"$dateFromString": bson.M{"dateString": "$s", "format": tc.format, "onError": "fallback"}}
		filter := bson.M{"$expr": bson.M{"$eq": bson.A{expr, tc.want}}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"s": tc.input})
		require.NoError(t, err, tc.input)
	}
}

func TestExpressionCompactCalendarTokens(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := conversionValidator(t, ctx, c)
	for _, input := range []string{"2024", "202401", "20246100", "20249999Z", "99999999"} {
		check(bson.M{"$toDate": "$s"}, input, fmt.Sprintf("an incomplete date/time string has been found, with elements missing: %q", input))
	}
	for _, tc := range []struct{ input, message string }{
		{"20240", "4: Unexpected character '0'"},
		{"202460", "7: The parsed time was invalid '\x00'"},
		{"202499", "4: Unexpected character '9'; 5: Unexpected character '9'"},
		{"2024000", "6: Unexpected character '0'"},
		{"2024367", "6: Unexpected character '7'"},
		{"2024367T120000", "6: Unexpected character '7'; 7: Double time specification 'T'"},
		{"2024367 120000", "6: Unexpected character '7'; 8: Double time specification '1'"},
		{"20246000", "6: Unexpected character '0'; 7: Unexpected character '0'; 9: The parsed time was invalid '\x00'"},
		{"2024999", "4: Unexpected character '9'; 5: Unexpected character '9'; 6: Unexpected character '9'"},
		{"2500367", "4: Unexpected character '3'; 5: Unexpected character '6'; 6: Unexpected character '7'"},
		{"20243670Z", "6: Unexpected character '7'; 7: Unexpected character '0'"},
		{"2024010120250101", "8: Double date specification '2'"},
		{"20240101 2025001", "9: Double date specification '2'"},
		{"2024010120251301", "8: Double date specification '2'; 15: Unexpected character '1'"},
		{"20240101T12345620250101", "15: Double date specification '2'"},
		{"202401011234562025001", "14: Double date specification '2'"},
		{"202401012025010120260101", "8: Double date specification '2'; 16: Double date specification '2'"},
		{"20240101 20250101 20260101", "9: Double date specification '2'; 18: Double date specification '2'"},
		{"2024023020250101", "8: Double date specification '2'; 17: The parsed date was invalid '\x00'"},
	} {
		check(bson.M{"$dateFromString": bson.M{"dateString": "$s"}}, tc.input, "Error parsing date string '"+tc.input+"'; "+tc.message)
	}
}

func TestExpressionJoinedTimestamps(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := calendarValidator(t, ctx, c)
	for _, tc := range []struct{ input, message string }{
		{"202401011", "8: Unexpected character '1'"},
		{"20240101123", "8: Unexpected character '1'; 9: Unexpected character '2'; 10: Unexpected character '3'"},
		{"2024010112345", "12: Unexpected character '5'"},
		{"20240101123461", "12: Unexpected character '6'; 13: Unexpected character '1'"},
		{"202401011234567", "14: Unexpected character '7'"},
		{"20240101123456.123Z", "15: Unexpected character '1'; 16: Unexpected character '2'; 17: Unexpected character '3'"},
		{"202401012400", "13: The parsed time was invalid '\x00'"},
		{"20240101235960", "15: The parsed time was invalid '\x00'"},
		{"20240230123456", "15: The parsed date was invalid '\x00'"},
		{"202402292500", "13: The parsed date was invalid '\x00'"},
		{"20240615123456121212", "14: Double time specification '1'"},
	} {
		check(bson.M{"$toDate": "$s"}, tc.input, tc.message)
	}
	for _, tc := range []struct{ input, utc string }{
		{"202401010000", "2023-12-31T23:59:50Z"},
		{"202401011234Z", "2024-01-01T12:33:50Z"},
		{"20240101123456", "2024-01-01T12:34:56Z"},
		{"20240101123456+0530", "2024-01-01T07:04:56Z"},
		{"202406152500", "2500-06-15T00:00:00Z"},
		{"20240615 2025", "2024-06-15T20:24:50Z"},
		{"2024-06-15 2500", "2500-06-15T00:00:00Z"},
		{"202406151234562025", "2025-06-15T12:34:56Z"},
		{"20240615T1234562025", "2025-06-15T12:34:56Z"},
		{"20240615 123456 2025", "2025-06-15T12:34:56Z"},
		{"20240615123456.1234", "1234-06-15T12:34:56Z"},
	} {
		want, err := time.Parse(time.RFC3339, tc.utc)
		require.NoError(t, err)
		var checks bson.A
		for _, expr := range []bson.M{
			{"$toDate": "$s"},
			{"$dateFromString": bson.M{"dateString": "$s"}},
			{"$convert": bson.M{"input": "$s", "to": "date"}},
		} {
			checks = append(checks, bson.M{"$eq": bson.A{expr, primitive.NewDateTimeFromTime(want)}})
		}
		filter := bson.M{"$expr": bson.M{"$and": checks}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
		_, err = c.InsertOne(ctx, bson.M{"s": tc.input})
		require.NoError(t, err, tc.input)
	}
}

func TestExpressionCompactTimestamps(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := calendarValidator(t, ctx, c)
	for _, tc := range []struct{ input, message string }{
		{"20240101T2400", "14: The parsed time was invalid '\x00'"},
		{"20240101T235960Z", "17: The parsed time was invalid '\x00'"},
		{"20240101T250000", "14: Unexpected character '0'; 16: The parsed time was invalid '\x00'"},
		{"20240101T126100", "14: Unexpected character '0'; 16: The parsed time was invalid '\x00'"},
		{"20240101T123461", "14: Unexpected character '1'"},
		{"20240101T123456.123Z", "16: Unexpected character '1'; 17: Unexpected character '2'; 18: Unexpected character '3'"},
		{"20240230T240000Z", "17: The parsed time was invalid '\x00'; 17: The parsed date was invalid '\x00'"},
		{"2024032", "8: The parsed date was invalid '\x00'"},
		{"20240132", "7: Unexpected character '2'"},
		{"20241301", "7: Unexpected character '1'; 9: The parsed date was invalid '\x00'"},
	} {
		check(bson.M{"$toDate": "$s"}, tc.input, tc.message)
	}
	const midnight = 1704067200000
	for _, tc := range []struct {
		input   string
		seconds int64
	}{
		{"2024031T010000", 30*86400 + 3600},
		{"20240101T1", 3600},
		{"20240101T12Z", 12 * 3600},
		{"20240101T0000Z", -10},
		{"20240101T0000+05:30", -19810},
		{"2024-01-01t1234", 12*3600 + 34*60 - 10},
		{"20240101T1234+02:00", 10*3600 + 34*60 - 10},
		{"20240101T12:34", 12*3600 + 34*60},
		{"20240101T12345Z", 12*3600 + 34*60 + 5},
		{"20240101T123456Z", 12*3600 + 34*60 + 56},
	} {
		expr := bson.M{"$dateFromString": bson.M{"dateString": "$s"}}
		filter := bson.M{"$expr": bson.M{"$eq": bson.A{expr, primitive.DateTime(midnight + tc.seconds*1000)}}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", filter}}).Err())
		_, err := c.InsertOne(ctx, bson.M{"s": tc.input})
		require.NoError(t, err, tc.input)
	}
}

func TestExpressionISOWeekFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := conversionValidator(t, ctx, c)
	for _, tc := range []struct{ input, message string }{
		{"2024W00", "5: Unexpected character '0'; 6: Unexpected character '0'"},
		{"2024W541", "5: Unexpected character '5'; 6: Unexpected character '4'; 7: Unexpected character '1'"},
		{"2024-W1-1", "4: Unexpected character '-'; 6: Unexpected character '1'; 7: Double timezone specification '-'"},
		{"2024-w01-1", "4: Unexpected character '-'; 6: Unexpected character '0'; 7: Unexpected character '1'; 8: Double timezone specification '-'"},
		{"2024-W54-1T12:00Z", "4: Unexpected character '-'; 6: Unexpected character '5'; 7: Unexpected character '4'; 10: Double time specification 'T'; 16: Double timezone specification 'Z'; 8: Double timezone specification '-'"},
	} {
		for _, expr := range []bson.M{{"$toDate": "$s"}, {"$dateFromString": bson.M{"dateString": "$s"}}} {
			check(expr, tc.input, "Error parsing date string '"+tc.input+"'; "+tc.message)
		}
	}
}

func TestExpressionOrdinalDates(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	check := conversionValidator(t, ctx, c)
	for _, tc := range []struct{ input, message string }{
		{"2024-032T256100", "14: Unexpected character '0'; 16: The parsed date was invalid '\x00'"},
		{"2024032T256100", "13: Unexpected character '0'; 15: The parsed date was invalid '\x00'"},
		{"2024-366T240000", "16: The parsed time was invalid '\x00'; 16: The parsed date was invalid '\x00'"},
		{"2024-000T235960", "7: Unexpected character '0'; 16: The parsed time was invalid '\x00'; 16: The parsed date was invalid '\x00'"},
		{"2024-367T250000", "6: Unexpected character '6'; 7: Unexpected character '7'; 14: Unexpected character '0'"},
		{"2024-032T12345Z", "13: Unexpected character '5'; 16: The parsed date was invalid '\x00'"},
		{"2024-032 999999", "13: Unexpected character '9'; 14: Unexpected character '9'; 16: The parsed date was invalid '\x00'"},
		{"2024060T25:00Z", "9: Double time specification '5'; 15: The parsed date was invalid '\x00'"},
		{"2024-01-01T12345", "15: Unexpected character '5'"},
		{"2024-W01-1T12345", "15: Unexpected character '5'"},
		{"2024-000", "7: Unexpected character '0'; 9: The parsed date was invalid '\x00'"},
		{"2024-032T25:00Z", "10: Double time specification '5'; 16: The parsed date was invalid '\x00'"},
		{"2024-032", "9: The parsed date was invalid '\x00'"},
		{"2024-060T12:23Z", "16: The parsed date was invalid '\x00'"},
		{"2024-366", "9: The parsed date was invalid '\x00'"},
		{"2024-367", "6: Unexpected character '6'; 7: Unexpected character '7'"},
	} {
		for _, expr := range []bson.M{{"$toDate": "$s"}, {"$dateFromString": bson.M{"dateString": "$s"}}} {
			check(expr, tc.input, "Error parsing date string '"+tc.input+"'; "+tc.message)
		}
	}
}

// TestExpressionValueFailures checks the exception inside write error 121.
func TestExpressionValueFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("1.2300")
	require.NoError(t, err)
	value := bson.D{{"name", "hello"}, {"items", bson.A{decimal, 1.23456789, nil}}}
	id, err := primitive.ObjectIDFromHex("123456789012345678901234")
	require.NoError(t, err)
	special := bson.A{id, primitive.MinKey{}, primitive.MaxKey{}, math.NaN(), math.Inf(1), math.Inf(-1), math.Copysign(0, -1)}
	const rendered = `{name: "hello", items: [1.2300, 1.23457, null]}`
	for _, tc := range []struct {
		op         string
		arg, input any
		code       int32
		message    string
	}{
		{"$replaceOne", bson.M{"input": "$s", "find": "a", "replacement": "b"}, primitive.CodeWithScope{Code: "return x", Scope: bson.D{{"x", 123}}}, 51746, `$replaceOne requires that 'input' be a string, found: CodeWScope("return x", { x: 123 })`},
		{"$replaceOne", bson.M{"input": "$s", "find": "a", "replacement": "b"}, special, 51746, "$replaceOne requires that 'input' be a string, found: [123456789012345678901234, MinKey, MaxKey, nan, inf, -inf, -0]"},
		{"$replaceOne", bson.M{"input": "$s", "find": "a", "replacement": "b"}, value, 51746, "$replaceOne requires that 'input' be a string, found: " + rendered},
		{"$replaceAll", bson.M{"input": "a", "find": "$s", "replacement": "b"}, primitive.DateTime(0), 51745, "$replaceAll requires that 'find' be a string, found: 1970-01-01T00:00:00.000Z"},
		{"$replaceAll", bson.M{"input": "a", "find": "a", "replacement": "$s"}, primitive.Binary{Data: []byte{0, 255}}, 51744, `$replaceAll requires that 'replacement' be a string, found: BinData(0, "00FF")`},
		{"$trim", bson.M{"input": "a", "chars": "$s"}, 1.23456789, 50700, "$trim requires 'chars' to be a string, got 1.23457 (of type double) instead."},
		{"$rtrim", bson.M{"input": "$s"}, decimal, 50699, "$rtrim requires its input to be a string, got 1.2300 (of type decimal) instead."},
		{"$substrCP", bson.A{"abc", "$s", 1}, 1.23456789, 34451, "$substrCP: starting index cannot be represented as a 32-bit integral value: 1.23457"},
		{"$zip", bson.M{"inputs": bson.A{"$s"}}, value, 34468, "$zip found a non-array expression in input: " + rendered},
		{"$reduce", bson.M{"input": "$s", "initialValue": 0, "in": 0}, value, 40080, "$reduce requires that 'input' be an array, found: " + rendered},
		{"$filter", bson.M{"input": bson.A{1}, "cond": true, "limit": "$s"}, value, 327391, "$filter: limit must be represented as a 32-bit integral value: " + rendered},
		{"$mergeObjects", bson.A{"$s"}, 1.23456789, 40400, "$mergeObjects requires object inputs, but input 1.23457 is of type double"},
		{"$dateFromParts", bson.M{"year": "$s"}, value, 40515, "'year' must evaluate to an integer, found object with value " + rendered},
		{"$dateFromString", bson.M{"dateString": "$s"}, value, 241, "$dateFromString requires that 'dateString' be a string, found: object with value " + rendered},
		{"$ltrim", bson.M{"input": "$s"}, bson.A{primitive.Binary{Subtype: 8, Data: []byte{1, 2}}}, 50699, "$ltrim requires its input to be a string, got [BinData(8, <redacted>)] (of type array) instead."},
	} {
		t.Run(tc.op, func(t *testing.T) {
			expr := bson.M{"$eq": bson.A{bson.M{tc.op: tc.arg}, "ok"}}
			checkConversionFailure(t, ctx, c, expr, tc.input, tc.code, tc.message)
		})
	}
}

func TestExpressionOptionFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	d, err := primitive.ParseDecimal128("-2.000")
	require.NoError(t, err)
	inf, err := primitive.ParseDecimal128("Infinity")
	require.NoError(t, err)
	obj := bson.M{"a": "xyz"}
	for _, tc := range []struct {
		op         string
		arg, input any
		code       int32
		msg        string
	}{
		{"$dateToString", bson.M{"date": "$_id", "format": "$s"}, obj, 18533, `$dateToString requires that 'format' be a string, found: object with value {a: "xyz"}`},
		{"$dateFromString", bson.M{"dateString": "2020-01-01", "format": "$s"}, 1.23456789, 40684, "$dateFromString requires that 'format' be a string, found: double with value 1.23457"},
		{"$dateTrunc", bson.M{"date": "$_id", "unit": "day", "binSize": "$s"}, 1.23456789, 5439017, "$dateTrunc requires 'binSize' to be a 64-bit integer, but got value '1.23457' of type double"},
		{"$year", bson.M{"date": "$_id", "timezone": "$s"}, obj, 40533, `$year requires a string for the timezone argument, but was given a object ({a: "xyz"})`},
		{"$convert", bson.M{"input": "abcd", "to": "binData", "format": "$s"}, obj, 4341114, `$convert requires that 'format' be a string, found: object with value {a: "xyz"}`},
		{"$convert", bson.M{"input": "abcd", "to": "binData", "format": "$s"}, bson.A{primitive.Binary{Subtype: 8, Data: []byte{123}}}, 4341114, "$convert requires that 'format' be a string, found: array with value [BinData(8, <redacted>)]"},
		{"$acos", "$s", 1.23456789, 50989, "cannot apply $acos to 1.23457, value must be in [-1,1]"},
		{"$asin", "$s", d, 50989, "cannot apply $asin to -2.000, value must be in [-1,1]"},
		{"$acosh", "$s", d, 50989, "cannot apply $acosh to -2.000, value must be in [1,inf]"},
		{"$atanh", "$s", d, 50989, "cannot apply $atanh to -2.000, value must be in [-1,1]"},
		{"$sin", "$s", inf, 50989, "cannot apply $sin to Infinity, value must be in (-inf,inf)"},
		{"$tan", "$s", math.Inf(-1), 50989, "cannot apply $tan to -inf, value must be in (-inf,inf)"},
		{"$ln", "$s", -1.23456789, 28766, "$ln's argument must be a positive number, but is -1.23457"},
		{"$log10", "$s", math.Inf(-1), 28761, "$log10's argument must be a positive number, but is -inf"},
		{"$log", bson.A{2, "$s"}, -1.23456789, 28759, "$log's base must be a positive number not equal to 1, but is -1.23457"},
		{"$round", bson.A{1, "$s"}, 1.25, 51082, "precision argument to  $round must be a integral value"},
		{"$trunc", bson.A{1, "$s"}, math.Inf(1), 31109, "Can't coerce out of range value inf to long"},
		{"$firstN", bson.M{"input": bson.A{1}, "n": "$absent"}, nil, 5787902, "Value for 'n' must be of integral type, but found MISSING"},
		{"$firstN", bson.M{"input": bson.A{1}, "n": "$s"}, nil, 5787902, "Value for 'n' must be of integral type, but found null"},
		{"$firstN", bson.M{"input": bson.A{1}, "n": "$s"}, obj, 5787902, `Value for 'n' must be of integral type, but found {a: "xyz"}`},
		{"$minN", bson.M{"input": bson.A{1}, "n": "$s"}, inf, 5787903, "Value for 'n' must be of integral type, but found Infinity"},
	} {
		t.Run(tc.op, func(t *testing.T) {
			checkConversionFailure(t, ctx, c, bson.M{"$eq": bson.A{bson.M{tc.op: tc.arg}, "ok"}}, tc.input, tc.code, tc.msg)
		})
	}
}

// TestExpressionIndexBounds checks exact bounds in projections and the
// exception embedded in a document validation failure.
func TestExpressionIndexBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "start": decimal("1.00"), "end": decimal("2.0")})
	require.NoError(t, err)
	for _, op := range []string{"$indexOfArray", "$indexOfBytes", "$indexOfCP"} {
		var input any = "aa"
		if op == "$indexOfArray" {
			input = bson.A{"a", "a"}
		}
		t.Run(op+"/Decimal", func(t *testing.T) {
			projection := bson.M{
				"_id":       0,
				"dynamic":   bson.M{op: bson.A{input, "a", "$start", "$end"}},
				"zero":      bson.M{op: bson.A{input, "a", decimal("-0.00")}},
				"max":       bson.M{op: bson.A{input, "a", decimal("2147483647")}},
				"exclusive": bson.M{op: bson.A{input, "a", "$start", decimal("1.00")}},
			}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": projection}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, []bson.M{{"dynamic": int32(1), "zero": int32(0), "max": int32(-1), "exclusive": int32(-1)}}, rows)
		})
		for _, bound := range []string{"starting", "ending"} {
			for _, tc := range []struct {
				name          string
				value         any
				kind, display string
			}{
				{"Fraction", decimal("1.00000000000000000001"), "decimal", "1.00000000000000000001"},
				{"Wide", decimal("2147483648"), "decimal", "2147483648"},
				{"Negative", decimal("-1.0"), "decimal", "-1.0"},
				{"String", "abc", "string", `"abc"`},
				{"Nested", bson.D{{"k", bson.A{"abc", 1.23456789}}}, "object", `{k: ["abc", 1.23457]}`},
				{"Redacted", bson.A{primitive.Binary{Subtype: 8, Data: []byte{1, 2}}}, "array", "[BinData(8, <redacted>)]"},
				{"Null", nil, "null", "null"},
				{"Missing", nil, "missing", "MISSING"},
			} {
				t.Run(op+"/"+bound+"/"+tc.name, func(t *testing.T) {
					args := bson.A{input, "a"}
					if bound == "ending" {
						args = append(args, 0)
					}
					path := "$s"
					if tc.kind == "missing" {
						path = "$absent"
					}
					args = append(args, path)
					expr := bson.M{"$eq": bson.A{bson.M{op: args}, 1}}
					code := int32(40096)
					msg := fmt.Sprintf("%srequires an integral %s index, found a value of type: %s, with value: %s", op, bound, tc.kind, tc.display)
					if tc.name == "Negative" {
						code = 40097
						msg = fmt.Sprintf("%s requires a nonnegative %s index, found: %s", op, bound, tc.display)
					}
					checkConversionFailure(t, ctx, c, expr, tc.value, code, msg)
				})
			}
		}
	}
}

// TestExpressionRangeBounds checks when bounds are read and how malformed
// numbers appear in a validator's nested error.
func TestExpressionRangeBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	step, err := primitive.ParseDecimal128("2.00")
	require.NoError(t, err)
	fraction, err := primitive.ParseDecimal128("1.00000000000000000001")
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.M{"_id": 1, "lo": 1, "hi": 6, "step": step, "zero": 0, "bad": "a"})
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		args  bson.A
		want  bson.A
		code  int
		early bool
	}{
		{"Ascending", bson.A{"$lo", "$hi", "$step"}, bson.A{int32(1), int32(3), int32(5)}, 0, false},
		{"Descending", bson.A{"$hi", "$lo", -2}, bson.A{int32(6), int32(4), int32(2)}, 0, false},
		{"Default", bson.A{0, "$lo"}, bson.A{int32(0)}, 0, false},
		{"Direction", bson.A{"$hi", "$lo"}, bson.A{}, 0, false},
		{"Missing", bson.A{"$missing", 2}, nil, 34443, false},
		{"Zero", bson.A{"$lo", 5, 0}, nil, 34449, false},
		{"StepType", bson.A{1, "$hi", "bad"}, nil, 34447, false},
		{"Fraction", bson.A{"$lo", fraction}, nil, 34446, false},
		{"EndBeforeStartType", bson.A{"$bad", bson.M{"$divide": bson.A{1, "$zero"}}}, nil, 2, false},
		{"EndBeforeStartFraction", bson.A{fraction, bson.M{"$divide": bson.A{1, "$zero"}}}, nil, 2, false},
		{"StartExpressionFirst", bson.A{bson.M{"$size": "$bad"}, bson.M{"$divide": bson.A{1, "$zero"}}}, nil, 17124, false},
		{"StartTypeBeforeEndType", bson.A{"$bad", "$missing"}, nil, 34443, false},
		{"EndTypeBeforeStep", bson.A{"$lo", "$bad", bson.M{"$divide": bson.A{1, "$zero"}}}, nil, 34445, false},
		{"StartFirst", bson.A{"$bad", 2, bson.M{"$divide": bson.A{1, "$zero"}}}, nil, 34443, false},
		{"ConstantChild", bson.A{"$lo", 1, bson.M{"$divide": bson.A{1, 0}}}, nil, 2, true},
		{"ConstantZero", bson.A{1, 2, 0}, nil, 34449, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, empty := range []bool{true, false} {
				pipeline := bson.A{}
				if empty {
					pipeline = append(pipeline, bson.M{"$match": bson.M{"_id": -1}})
				}
				pipeline = append(pipeline, bson.M{"$project": bson.M{"_id": 0, "v": bson.M{"$range": tc.args}}})
				cur, err := c.Aggregate(ctx, pipeline)
				var rows []bson.M
				if err == nil {
					err = cur.All(ctx, &rows)
				}
				if tc.code != 0 && (!empty || tc.early) {
					var ce mongo.ServerError
					require.ErrorAs(t, err, &ce)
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
	t.Run("Validator/EndpointOrder", func(t *testing.T) {
		divide := bson.M{"$divide": bson.A{1, "$s"}}
		expr := bson.M{"$eq": bson.A{bson.M{"$range": bson.A{"$missing", divide}}, 0}}
		checkConversionFailure(t, ctx, c, expr, 0, 2, "can't $divide by zero")
		expr = bson.M{"$eq": bson.A{bson.M{"$range": bson.A{0, "$missing", divide}}, 0}}
		checkConversionFailure(t, ctx, c, expr, 0, 34445, "$range requires a numeric ending value, found value of type: missing")
	})
	for _, tc := range []struct {
		name           string
		input          any
		exact, rounded string
	}{
		{"Long", int64(1) << 32, "4294967296", "4.29497e+09"},
		{"Decimal", fraction, "1.00000000000000000001", "1"},
		{"NaN", math.NaN(), "nan", "nan"},
		{"Infinity", math.Inf(1), "inf", "inf"},
		{"NegativeInfinity", math.Inf(-1), "-inf", "-inf"},
	} {
		t.Run("Validator/"+tc.name, func(t *testing.T) {
			for i, label := range []string{"a starting", "an ending", "a step"} {
				args := bson.A{0, 1, 1}
				args[i] = "$s"
				expr := bson.M{"$eq": bson.A{bson.M{"$range": args}, 0}}
				msg := "$range requires " + label + " value that can be represented as a 32-bit integer, found value: " + tc.exact
				checkConversionFailure(t, ctx, c, expr, tc.input, int32(34444+2*i), msg)
			}
			expr := bson.M{"$eq": bson.A{bson.M{"$arrayElemAt": bson.A{bson.A{1}, "$s"}}, 0}}
			checkConversionFailure(t, ctx, c, expr, tc.input, 28691, "$arrayElemAt's second argument must be representable as a 32-bit integer: "+tc.rounded)
			expr = bson.M{"$eq": bson.A{bson.M{"$slice": bson.A{bson.A{1}, "$s"}}, 0}}
			checkConversionFailure(t, ctx, c, expr, tc.input, 28726, "Second argument to $slice can't be represented as a 32-bit integer: "+tc.rounded)
		})
	}
}

// TestExpressionEncodingFailures checks dynamic operand precedence and the
// exception returned by a collection validator for each encoding operator.
func TestExpressionEncodingFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("Extended JSON and digest expressions require MongoDB 8.3")
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	divide := bson.M{"$divide": bson.A{1, "$s"}}
	for _, op := range []string{"$hash", "$hexHash", "$serializeEJSON", "$deserializeEJSON"} {
		t.Run(op, func(t *testing.T) {
			check := func(args bson.D, input any, code int32, msg string) {
				t.Helper()
				checkConversionFailure(t, ctx, c, bson.M{"$eq": bson.A{bson.M{op: args}, "ok"}}, input, code, msg)
			}
			switch op {
			case "$hash", "$hexHash":
				check(bson.D{{"algorithm", divide}, {"input", "$s"}}, 0, 10754000, "$hash requires that 'input' be a valid UTF-8 string or binData, found: int with value 0")
				for _, tc := range []struct {
					arg   string
					input any
					want  string
				}{
					{"$missing", nil, "missing with value MISSING"},
					{"$s", nil, "null with value null"},
					{"$s", bson.A{1, 2}, "array with value [1, 2]"},
				} {
					check(bson.D{{"input", "abc"}, {"algorithm", tc.arg}}, tc.input, 10754001, "$hash requires that 'algorithm' be a string, found: "+tc.want)
				}
				// FerretDB redacts sensitive binary data even when nested in a value.
				if !setup.IsMongoDB(t) {
					check(bson.D{{"input", "abc"}, {"algorithm", "$s"}}, bson.A{primitive.Binary{Subtype: 8, Data: []byte{123}}}, 10754001,
						"$hash requires that 'algorithm' be a string, found: array with value [BinData(8, <redacted>)]")
				}
			case "$serializeEJSON":
				check(bson.D{{"onError", divide}, {"relaxed", "$missing"}, {"input", nil}}, nil, 2, "Unexpected value for relaxed: MISSING")
				check(bson.D{{"input", "$missing"}, {"relaxed", "$s"}}, nil, 2, "Unexpected value for relaxed: null")
				check(bson.D{{"input", 1}, {"relaxed", "$s"}}, bson.M{"a": "xyz"}, 2, `Unexpected value for relaxed: {a: "xyz"}`)
			case "$deserializeEJSON":
				check(bson.D{{"onError", divide}, {"input", bson.M{"$literal": bson.M{"$oid": "bad"}}}}, 0, 2, "can't $divide by zero")
			}
		})
	}
}

// TestExpressionBSONFailures verifies the nested exception in error 121
// when a field supplies an invalid BSON value or key-value pair.
func TestExpressionBSONFailures(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	pair := bson.D{{"k", "a"}, {"v", 1}}
	tuple := bson.A{"a", 1}
	for _, tc := range []struct {
		op    string
		input any
		code  int32
		msg   string
	}{
		{"$binarySize", 2, 51276, "$binarySize requires a string or BinData argument, found: int"},
		{"$bsonSize", tuple, 31393, "$bsonSize requires a document input, found: array"},
		{"$objectToArray", 2, 40390, "$objectToArray requires a document input, found: int"},
		{"$arrayToObject", 2, 40386, "$arrayToObject requires an array input, found: int"},
		{"$arrayToObject", bson.A{pair, tuple}, 40391, "$arrayToObject requires a consistent input format. Elements mustall be arrays or all be objects. Object was detected, now found: array"},
		{"$arrayToObject", bson.A{bson.M{"k": "q"}}, 40392, "$arrayToObject requires an object keys of 'k' and 'v'. Found incorrect number of keys:1"},
		{"$arrayToObject", bson.A{bson.D{{"k", "q"}, {"x", bson.A{1.23456789}}}}, 40393, `$arrayToObject requires an object with keys 'k' and 'v'. Missing either or both keys from: {k: "q", x: [1.23457]}`},
		{"$arrayToObject", bson.A{bson.D{{"k", 1}, {"v", 2}}}, 40394, "$arrayToObject requires an object with keys 'k' and 'v', where the value of 'k' must be of type string. Found type: int"},
		{"$arrayToObject", bson.A{bson.A{1, 2}}, 40395, "$arrayToObject requires an array of key-value pairs, where the key must be of type string. Found key type: int"},
		{"$arrayToObject", bson.A{tuple, pair}, 40396, "$arrayToObject requires a consistent input format. Elements mustall be arrays or all be objects. Array was detected, now found: object"},
		{"$arrayToObject", bson.A{bson.A{1, 2, 3}}, 40397, "$arrayToObject requires an array of size 2 arrays,found array of size: 3"},
		{"$arrayToObject", bson.A{1}, 40398, "Unrecognised input type format for $arrayToObject: int"},
		{"$arrayToObject", bson.A{bson.A{"a\x00b", 1}}, 4940400, "Key field cannot contain an embedded null byte"},
		{"$arrayToObject", bson.A{bson.M{"k": "a\x00b", "v": 1}}, 4940401, "Key field cannot contain an embedded null byte"},
		{"$subtype", 1.23456789, 10389300, "Provided value: 1.23457, does not have a subtype, but $subtype was used."},
		{"$subtype", bson.M{"a": "xyz"}, 10389300, `Provided value: {a: "xyz"}, does not have a subtype, but $subtype was used.`},
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.op, tc.code), func(t *testing.T) {
			if tc.op == "$subtype" && setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
				t.Skip("$subtype requires MongoDB 8.3")
			}
			checkConversionFailure(t, ctx, c, bson.M{"$eq": bson.A{bson.M{tc.op: "$s"}, "ok"}}, tc.input, tc.code, tc.msg)
		})
	}
}
