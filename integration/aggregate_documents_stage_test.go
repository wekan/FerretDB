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
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateDocumentsStage(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()

	cursor, err := db.Aggregate(ctx, bson.A{
		bson.M{"$documents": "$$source"},
		bson.M{"$unionWith": bson.M{"pipeline": bson.A{bson.M{"$documents": bson.A{bson.M{"x": 2}}}}}},
		bson.M{"$sort": bson.M{"x": 1}},
	}, options.Aggregate().SetBatchSize(1).SetLet(bson.M{"source": bson.A{bson.M{"x": 3}, bson.M{"x": 1}}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"x": int32(1)}, {"x": int32(2)}, {"x": int32(3)}}, rows)

	cursor, err = db.Aggregate(ctx, bson.A{
		bson.M{"$documents": bson.M{"$ifNull": bson.A{"$missing", bson.A{bson.M{"x": 4}}}}},
	})
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"x": int32(4)}}, rows)

	for _, tc := range []struct {
		name     string
		pipeline bson.A
		code     int32
		message  string
	}{
		{"Object", bson.A{bson.M{"$documents": bson.M{"x": 1}}}, 5858203, "an array is expected"},
		{"ScalarElement", bson.A{bson.M{"$documents": bson.A{1}}}, 40228, "elements within the array passed to $documents must evaluate to an object"},
		{"MissingField", bson.A{bson.M{"$documents": "$x"}}, 5858203, "an array is expected"},
		{"Root", bson.A{bson.M{"$documents": "$$ROOT"}}, 5858203, "an array is expected"},
		{"Null", bson.A{bson.M{"$documents": nil}}, 5858203, "an array is expected"},
		{"Remove", bson.A{bson.M{"$documents": "$$REMOVE"}}, 5858203, "an array is expected"},
		{"RepeatedStage", bson.A{bson.M{"$documents": bson.A{}}, bson.M{"$documents": bson.A{}}}, 40602, "$documents is only valid as the first stage in a pipeline"},
		{"EmptyPipeline", bson.A{}, 73, "{aggregate: 1} is not valid for an empty pipeline."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.Aggregate(ctx, tc.pipeline)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}
	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$documents": bson.A{bson.M{"x": 1}}}})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(73), commandErr.Code)
	require.Equal(t, "'$documents' can only be run with {aggregate: 1}", commandErr.Message)
}

func TestAggregateDocumentsInLookup(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 1, "label": "first"}, bson.M{"_id": 2, "label": "second"}})
	require.NoError(t, err)

	lookup := bson.M{
		"as": "joined", "localField": "_id", "foreignField": "key",
		"let": bson.M{"outerLabel": "$label"},
		"pipeline": bson.A{
			bson.M{"$documents": bson.A{
				bson.M{"key": 1, "name": "$$outerLabel"},
				bson.M{"key": 2, "name": "$$outerLabel"},
			}},
			bson.M{"$unionWith": bson.M{"pipeline": bson.A{
				bson.M{"$documents": bson.A{bson.M{"kind": "union", "name": "$$outerLabel"}}},
			}}},
		},
	}
	cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$lookup": lookup}})
	require.NoError(t, err)
	var rows []struct{ Joined []bson.M }
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.Equal(t, []bson.M{{"key": int32(1), "name": "first"}, {"kind": "union", "name": "first"}}, rows[0].Joined)
	require.Equal(t, []bson.M{{"key": int32(2), "name": "second"}, {"kind": "union", "name": "second"}}, rows[1].Joined)

	lookup["from"] = collection.Name()
	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$lookup": lookup}})
	require.Error(t, err)
}

func TestAggregateSystemNow(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"text", "$$NOW"}},
		bson.D{{"_id", 2}, {"text", "$$NOW"}},
		bson.D{{"_id", 3}, {"text", "other"}},
	})
	require.NoError(t, err)

	t.Run("LookupAndGetMore", func(t *testing.T) {
		pipeline := bson.A{
			bson.M{"$match": bson.M{"text": "$$NOW", "$expr": bson.M{"$gte": bson.A{"$$NOW", time.Unix(0, 0)}}}},
			bson.M{"$sort": bson.D{{"_id", 1}}},
			bson.M{"$lookup": bson.M{
				"from": collection.Name(), "as": "joined", "let": bson.M{"outerID": "$_id", "timestamp": "$$NOW"},
				"pipeline": bson.A{
					bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", "$$outerID"}}}},
					bson.M{"$project": bson.M{"now": "$$NOW", "outerNow": "$$timestamp"}},
				},
			}},
			bson.M{"$project": bson.M{"now": "$$NOW", "joined": 1, "literal": bson.M{"$literal": "$$NOW"}}},
		}
		cursor, err := collection.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		defer cursor.Close(ctx)
		require.NotZero(t, cursor.ID())

		var timestamp time.Time
		for _, id := range []int{1, 2} {
			var row struct {
				ID      int `bson:"_id"`
				Now     time.Time
				Literal string
				Joined  []struct {
					ID       int `bson:"_id"`
					Now      time.Time
					OuterNow time.Time `bson:"outerNow"`
				}
			}
			require.True(t, cursor.Next(ctx), "batch for document %d: %v", id, cursor.Err())
			require.NoError(t, cursor.Decode(&row))
			require.Equal(t, id, row.ID)
			require.False(t, row.Now.IsZero())
			require.Equal(t, "$$NOW", row.Literal)
			require.Len(t, row.Joined, 1)
			require.Equal(t, id, row.Joined[0].ID)
			require.Equal(t, row.Now, row.Joined[0].Now)
			require.Equal(t, row.Now, row.Joined[0].OuterNow)
			if id == 1 {
				timestamp = row.Now
				time.Sleep(20 * time.Millisecond)
			}
			require.Equal(t, timestamp, row.Now)
		}
		require.False(t, cursor.Next(ctx))
		require.NoError(t, cursor.Err())
	})

	t.Run("DocumentsUnionAndFacet", func(t *testing.T) {
		pipeline := bson.A{
			bson.M{"$documents": bson.A{bson.M{"now": "$$NOW"}}},
			bson.M{"$unionWith": bson.M{"pipeline": bson.A{bson.M{"$documents": bson.A{bson.M{"now": "$$NOW"}}}}}},
			bson.M{"$facet": bson.M{"records": bson.A{bson.M{"$addFields": bson.M{"again": "$$NOW"}}}}},
		}
		cursor, err := collection.Database().Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var records []struct {
			Records []struct {
				Now   time.Time
				Again time.Time
			}
		}
		require.NoError(t, cursor.All(ctx, &records))
		require.Len(t, records, 1)
		require.Len(t, records[0].Records, 2)
		timestamp := records[0].Records[0].Now
		require.False(t, timestamp.IsZero())
		for _, row := range records[0].Records {
			require.Equal(t, timestamp, row.Now)
			require.Equal(t, timestamp, row.Again)
		}
	})
}

func TestAggregateConstantExpressions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"literal", "$$unused"}})
	require.NoError(t, err)

	divide := bson.M{"$divide": bson.A{1, bson.M{"$subtract": bson.A{5, 5}}}}
	projection := bson.M{"$project": bson.M{"value": divide}}
	empty := bson.M{"$match": bson.M{"_id": -1}}
	for _, tc := range []struct {
		name    string
		stage   bson.M
		code    int32
		message string
	}{
		{"EmptySplitSeparator", bson.M{"$project": bson.M{"value": bson.M{"$split": bson.A{"input", ""}}}}, 40087, "$split requires a non-empty separator"},
		{"InvalidStringLength", bson.M{"$project": bson.M{"value": bson.M{"$strLenCP": 1}}}, 34471, "$strLenCP requires a string argument, found: int"},
		{"Project", projection, 2, "can't $divide by zero"},
		{"Set", bson.M{"$set": bson.M{"value": divide}}, 2, "can't $divide by zero"},
		{"Group", bson.M{"$group": bson.M{"_id": nil, "value": bson.M{"$sum": divide}}}, 2, "can't $divide by zero"},
		{"MatchExpression", bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", divide}}}}, 2, "can't $divide by zero"},
		{"Facet", bson.M{"$facet": bson.M{"items": bson.A{projection}}}, 2, "can't $divide by zero"},
		{"Union", bson.M{"$unionWith": bson.M{"coll": collection.Name(), "pipeline": bson.A{projection}}}, 2, "can't $divide by zero"},
		{"ModuloByZero", bson.M{"$project": bson.M{"value": bson.M{"$mod": bson.A{1, 0}}}}, 16610, "can't $mod by zero"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, bson.A{empty, tc.stage})
			var cmd mongo.CommandError
			require.ErrorAs(t, err, &cmd)
			require.Equal(t, tc.code, cmd.Code)
			require.Contains(t, cmd.Message, "Failed to optimize pipeline")
			require.Contains(t, cmd.Message, tc.message)
		})
	}

	t.Run("LookupStartsWithOuterDocument", func(t *testing.T) {
		lookup := bson.M{"$lookup": bson.M{"from": collection.Name(), "as": "items", "pipeline": bson.A{projection}}}
		cursor, err := collection.Aggregate(ctx, bson.A{empty, lookup})
		require.NoError(t, err)
		require.False(t, cursor.Next(ctx))
		require.NoError(t, cursor.Err())

		_, err = collection.Aggregate(ctx, bson.A{lookup})
		var cmd mongo.CommandError
		require.ErrorAs(t, err, &cmd)
		require.Equal(t, int32(2), cmd.Code)
		require.Contains(t, cmd.Message, "can't $divide by zero")
	})

	t.Run("DocumentDependentAndLiteralValues", func(t *testing.T) {
		dynamic := bson.M{"$project": bson.M{"value": bson.M{"$divide": bson.A{"$_id", 0}}}}
		cursor, err := collection.Aggregate(ctx, bson.A{empty, dynamic})
		require.NoError(t, err)
		require.False(t, cursor.Next(ctx))
		require.NoError(t, cursor.Err())

		cursor, err = collection.Aggregate(ctx, bson.A{
			bson.M{"$match": bson.M{"literal": "$$unused"}},
			bson.M{"$project": bson.D{{"_id", 0}, {"literal", 1}, {"sum", bson.M{"$add": bson.A{"$_id", bson.M{"$multiply": bson.A{2, 3}}}}}}},
		})
		require.NoError(t, err)
		var got []bson.M
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.M{{"literal": "$$unused", "sum": int32(7)}}, got)
	})
}

func TestAggregateCommandLet(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "n": 1, "tag": "$$label"},
		bson.M{"_id": 2, "n": 2, "tag": "$$label"},
		bson.M{"_id": 3, "n": 3, "tag": "$$label"},
		bson.M{"_id": 4, "n": 4, "tag": "discard"},
	})
	require.NoError(t, err)

	t.Run("MatchProjectAndGetMore", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$match": bson.M{"tag": "$$label", "$expr": bson.M{"$gte": bson.A{"$n", "$$minimum"}}}},
			bson.M{"$sort": bson.M{"_id": 1}},
			bson.M{"$project": bson.M{
				"_id": 0, "total": bson.M{"$add": bson.A{"$n", "$$minimum"}}, "label": "$$label",
				"literal": bson.M{"$literal": "$$label"}, "amount": "$$nested.amount",
			}},
		}, options.Aggregate().SetBatchSize(1).SetLet(bson.M{
			"minimum": bson.M{"$add": bson.A{1, 1}}, "label": bson.M{"$literal": "$tag"},
			"nested": bson.M{"amount": 7},
		}))
		require.NoError(t, err)
		require.NotZero(t, cursor.ID())
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{
			{"total": int32(4), "label": "$tag", "literal": "$$label", "amount": int32(7)},
			{"total": int32(5), "label": "$tag", "literal": "$$label", "amount": int32(7)},
		}, rows)
	})

	t.Run("FacetAndLookupShadowing", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$match": bson.M{"_id": 1}},
			bson.M{"$facet": bson.M{
				"grouped": bson.A{bson.M{"$group": bson.M{"_id": "$$offset", "total": bson.M{"$sum": bson.M{"$add": bson.A{"$n", "$$offset"}}}}}},
				"joined": bson.A{bson.M{"$lookup": bson.M{
					"from": collection.Name(), "as": "rows",
					"let": bson.M{"offset": bson.M{"$add": bson.A{"$n", "$$offset"}}},
					"pipeline": bson.A{
						bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$n", "$$offset"}}}},
						bson.M{"$project": bson.M{"_id": 0, "local": "$$offset", "global": "$$other"}},
					},
				}}},
			}},
		}, options.Aggregate().SetLet(bson.M{"offset": 1, "other": 9}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{{
			"grouped": bson.A{bson.M{"_id": int32(1), "total": int32(2)}},
			"joined": bson.A{bson.M{"_id": int32(1), "n": int32(1), "tag": "$$label", "rows": bson.A{
				bson.M{"local": int32(2), "global": int32(9)},
			}}},
		}}, rows)
	})
}

func TestAggregateNowScope(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}})
	require.NoError(t, err)

	t.Run("CommandInitializer", func(t *testing.T) {
		_, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$project": bson.M{"started": "$$started"}},
		}, options.Aggregate().SetLet(bson.M{"started": "$$NOW"}))
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.EqualValues(t, 51144, cmdErr.Code)
	})

	t.Run("NestedPipelineAndGetMore", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$sort": bson.M{"_id": 1}},
			bson.M{"$project": bson.M{"beforeFacet": "$$NOW"}},
			bson.M{"$facet": bson.M{"samples": bson.A{
				bson.M{"$project": bson.M{
					"beforeFacet": 1, "now": "$$NOW", "missing": "$$NOW.field",
					"type":    bson.M{"$type": "$$NOW.field"},
					"nested":  bson.A{"$$NOW.field", "$$NOW"},
					"literal": bson.M{"$literal": "$$NOW.field"},
				}},
			}}},
			bson.M{"$unwind": "$samples"},
			bson.M{"$replaceWith": "$samples"},
		}, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		require.NotZero(t, cursor.ID())
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
		now := rows[0]["now"]
		require.IsType(t, primitive.DateTime(0), now)
		for _, row := range rows {
			require.Equal(t, now, row["beforeFacet"])
			require.Equal(t, now, row["now"])
			require.NotContains(t, row, "missing")
			require.Equal(t, "missing", row["type"])
			require.Equal(t, bson.A{nil, now}, row["nested"])
			require.Equal(t, "$$NOW.field", row["literal"])
		}
	})

	t.Run("DocumentsSource", func(t *testing.T) {
		cursor, err := collection.Database().Aggregate(ctx, bson.A{
			bson.M{"$documents": bson.A{bson.M{"started": "$$NOW"}}},
			bson.M{"$project": bson.M{"started": 1, "now": "$$NOW"}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.IsType(t, primitive.DateTime(0), rows[0]["started"])
		require.Equal(t, rows[0]["started"], rows[0]["now"])
	})
}

func TestAggregateUnwindOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "tag": "array", "nested": bson.M{"items": bson.A{"one", "two"}, "kept": true}, "meta": "old"},
		bson.M{"_id": 2, "tag": "empty", "nested": bson.M{"items": bson.A{}, "kept": true}},
		bson.M{"_id": 3, "tag": "null", "nested": bson.M{"items": nil}},
		bson.M{"_id": 4, "tag": "missing"},
		bson.M{"_id": 5, "tag": "scalar", "nested": bson.M{"items": 7}},
	})
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$sort": bson.M{"_id": 1}},
		bson.M{"$project": bson.M{"_id": 0, "tag": 1, "nested": 1, "meta": 1}},
		bson.M{"$unwind": bson.M{"path": "$nested.items", "includeArrayIndex": "meta.index", "preserveNullAndEmptyArrays": true}},
	}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	require.NotZero(t, cursor.ID())
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{
		{"tag": "array", "nested": bson.M{"items": "one", "kept": true}, "meta": bson.M{"index": int64(0)}},
		{"tag": "array", "nested": bson.M{"items": "two", "kept": true}, "meta": bson.M{"index": int64(1)}},
		{"tag": "empty", "nested": bson.M{"kept": true}, "meta": bson.M{"index": nil}},
		{"tag": "null", "nested": bson.M{"items": nil}, "meta": bson.M{"index": nil}},
		{"tag": "missing", "meta": bson.M{"index": nil}},
		{"tag": "scalar", "nested": bson.M{"items": int32(7)}, "meta": bson.M{"index": nil}},
	}, rows)

	for name, tc := range map[string]struct {
		spec bson.M
		code int32
	}{
		"MissingPath":        {bson.M{"includeArrayIndex": "i"}, 28812},
		"NonStringPath":      {bson.M{"path": 3}, 28808},
		"NonBooleanPreserve": {bson.M{"path": "$nested.items", "preserveNullAndEmptyArrays": 1}, 28809},
		"EmptyIndex":         {bson.M{"path": "$nested.items", "includeArrayIndex": ""}, 28810},
		"DollarIndex":        {bson.M{"path": "$nested.items", "includeArrayIndex": "$i"}, 28822},
		"UnknownOption":      {bson.M{"path": "$nested.items", "index": "i"}, 28811},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, bson.A{bson.M{"$unwind": tc.spec}})
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestAggregateFirstLastArrayExpressions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "values": bson.A{"start", "end"}, "empty": bson.A{}, "null": nil})
	require.NoError(t, err)

	for _, tc := range []struct {
		operator string
		want     string
	}{
		{"$first", "start"},
		{"$last", "end"},
	} {
		t.Run(tc.operator, func(t *testing.T) {
			expr := func(operand any) bson.M { return bson.M{tc.operator: operand} }
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{
					"_id": 0, "value": expr("$values"), "empty": expr("$empty"),
					"constantEmpty": expr(bson.A{bson.A{}}),
					"missing":       expr("$absent"), "null": expr("$null"),
					"constant": expr(bson.A{bson.A{"start", "end"}}),
				}},
			})
			require.NoError(t, err)
			var results []bson.M
			require.NoError(t, cursor.All(ctx, &results))
			require.Equal(t, []bson.M{{"value": tc.want, "constant": tc.want, "missing": nil, "null": nil}}, results)

			_, err = collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": -1}},
				bson.M{"$project": bson.M{"value": expr(42)}},
			})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, int32(28689), commandErr.Code)
			require.Contains(t, commandErr.Message, "Failed to optimize pipeline")
			require.Contains(t, commandErr.Message, tc.operator+"'s argument must be an array, but is int")
		})
	}
}

func TestSystemClusterTimeStandalone(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	var hello bson.M
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
	if hello["setName"] != nil {
		t.Skip("Requires standalone server")
	}
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	projection := bson.M{"stamp": "$$CLUSTER_TIME"}
	_, err = coll.Aggregate(ctx, bson.A{bson.M{"$project": projection}})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 51144, cmdErr.Code)
	err = coll.FindOne(ctx, bson.M{}, options.FindOne().SetProjection(projection)).Err()
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 51144, cmdErr.Code)
	var row bson.M
	require.NoError(t, coll.FindOne(ctx, bson.M{}, options.FindOne().SetProjection(bson.M{"stamp": bson.M{"$literal": "$$CLUSTER_TIME"}})).Decode(&row))
	require.Equal(t, "$$CLUSTER_TIME", row["stamp"])
}

func TestSystemClusterTime(t *testing.T) {
	t.Parallel()
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, coll := s.Ctx, s.Collection
	if setup.IsMongoDB(t) {
		var hello bson.M
		require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
		if hello["setName"] == nil {
			t.Skip("Requires replica set")
		}
	}
	const stamp = "$$CLUSTER_TIME"
	_, err := coll.InsertMany(ctx, []any{bson.M{"_id": 1, "text": stamp}, bson.M{"_id": 2, "text": stamp}})
	require.NoError(t, err)
	filter := bson.M{"text": stamp, "$expr": bson.M{"$eq": bson.A{bson.M{"$type": stamp}, "timestamp"}}}
	projection := bson.M{"a": stamp, "b": stamp, "literal": bson.M{"$literal": stamp}, "path": stamp + ".x"}
	check := func(cursor *mongo.Cursor) primitive.Timestamp {
		t.Helper()
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
		require.IsType(t, primitive.Timestamp{}, rows[0]["a"])
		ts := rows[0]["a"].(primitive.Timestamp)
		require.NotZero(t, ts.T)
		for _, row := range rows {
			require.Equal(t, ts, row["a"])
			require.Equal(t, ts, row["b"])
			require.Equal(t, stamp, row["literal"])
			require.NotContains(t, row, "path")
		}
		return ts
	}
	cursor, err := coll.Find(ctx, filter, options.Find().SetProjection(projection).SetBatchSize(1))
	require.NoError(t, err)
	first := check(cursor)
	pipeline := bson.A{
		bson.M{"$match": filter},
		bson.M{"$set": bson.M{"before": stamp}},
		bson.M{"$facet": bson.M{"rows": bson.A{bson.M{"$project": bson.M{"a": "$before", "b": stamp, "literal": bson.M{"$literal": stamp}, "path": stamp + ".x"}}}}},
		bson.M{"$unwind": "$rows"}, bson.M{"$replaceWith": "$rows"},
	}
	cursor, err = coll.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	next := check(cursor)
	require.True(t, next.T > first.T || next.T == first.T && next.I >= first.I)
	_, err = coll.UpdateMany(ctx, filter, bson.A{bson.M{"$set": bson.M{"a": stamp, "literal": bson.M{"$literal": stamp}}}, bson.M{"$set": bson.M{"b": stamp}}})
	require.NoError(t, err)
	cursor, err = coll.Find(ctx, bson.M{})
	require.NoError(t, err)
	check(cursor)
	for _, variable := range []string{stamp, "$$NOW"} {
		query := bson.M{"$expr": bson.M{"$eq": bson.A{variable, variable}}}
		for _, command := range []bson.D{
			{{"count", coll.Name()}, {"query", query}},
			{{"distinct", coll.Name()}, {"key", "_id"}, {"query", query}},
		} {
			t.Run(command[0].Key+"/"+variable, func(t *testing.T) {
				err := coll.Database().RunCommand(ctx, command).Err()
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.EqualValues(t, 51144, cmdErr.Code)
			})
		}
	}
	cursor, err = coll.Aggregate(ctx, bson.A{
		bson.M{"$lookup": bson.M{"from": coll.Name(), "as": "joined", "pipeline": bson.A{
			bson.M{"$limit": 1}, bson.M{"$project": bson.M{"stamp": stamp}},
		}}},
		bson.M{"$project": bson.M{"a": stamp, "b": bson.M{"$first": "$joined.stamp"}, "literal": bson.M{"$literal": stamp}}},
	})
	require.NoError(t, err)
	check(cursor)
	for _, command := range []bson.D{
		{{"find", coll.Name()}, {"filter", filter}, {"projection", projection}},
		{{"aggregate", coll.Name()}, {"pipeline", bson.A{bson.M{"$project": projection}}}, {"cursor", bson.M{}}},
	} {
		require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Err())
	}
	var modified bson.M
	err = coll.FindOneAndUpdate(ctx, filter, bson.A{bson.M{"$set": bson.M{"modified": stamp}}}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&modified)
	require.NoError(t, err)
	require.IsType(t, primitive.Timestamp{}, modified["modified"])
	deleted, err := coll.DeleteOne(ctx, filter)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.DeletedCount)
	_, err = coll.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"x": "$$v"}}}, options.Aggregate().SetLet(bson.M{"v": stamp}))
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 51144, cmdErr.Code)
}

func TestSystemUserRoles(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	var status struct {
		AuthInfo struct {
			Roles bson.A `bson:"authenticatedUserRoles"`
		} `bson:"authInfo"`
	}
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"connectionStatus", 1}}).Decode(&status))
	if len(status.AuthInfo.Roles) > 0 {
		t.Skip("Requires a connection without assigned roles")
	}
	const roles = "$$USER_ROLES"
	_, err := coll.InsertMany(ctx, []any{bson.M{"_id": 1, "text": roles}, bson.M{"_id": 2, "text": roles}})
	require.NoError(t, err)
	filter := bson.M{"text": roles, "$expr": bson.M{"$eq": bson.A{bson.M{"$size": roles}, 0}}}
	projection := bson.M{"_id": 0, "roles": roles, "names": roles + ".role", "literal": bson.M{"$literal": roles}}
	check := func(t *testing.T, c *mongo.Cursor, err error) {
		t.Helper()
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, c.All(ctx, &rows))
		require.Len(t, rows, 2)
		for _, row := range rows {
			require.Equal(t, bson.M{"roles": bson.A{}, "names": bson.A{}, "literal": roles}, row)
		}
	}
	t.Run("Find", func(t *testing.T) {
		c, err := coll.Find(ctx, filter, options.Find().SetProjection(projection).SetBatchSize(1))
		check(t, c, err)
	})
	t.Run("Aggregate", func(t *testing.T) {
		c, err := coll.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$facet": bson.M{"docs": bson.A{bson.M{"$project": projection}}}}, bson.M{"$unwind": "$docs"}, bson.M{"$replaceWith": "$docs"}}, options.Aggregate().SetBatchSize(1))
		check(t, c, err)
	})
	unavailable := func(t *testing.T, err error) {
		t.Helper()
		var cmd mongo.CommandError
		require.ErrorAs(t, err, &cmd)
		require.EqualValues(t, 51144, cmd.Code)
	}
	t.Run("Let", func(t *testing.T) {
		_, err := coll.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"roles": "$$bound"}}}, options.Aggregate().SetLet(bson.M{"bound": roles}))
		unavailable(t, err)
	})
	t.Run("Write", func(t *testing.T) {
		_, err := coll.UpdateMany(ctx, filter, bson.A{bson.M{"$set": bson.M{"roles": roles, "names": roles + ".role", "literal": bson.M{"$literal": roles}}}})
		require.NoError(t, err)
		c, err := coll.Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"_id": 0, "text": 0}))
		check(t, c, err)
		var row bson.M
		err = coll.FindOneAndUpdate(ctx, filter, bson.A{bson.M{"$set": bson.M{"result": roles}}}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&row)
		require.NoError(t, err)
		require.Equal(t, bson.A{}, row["result"])
	})
	t.Run("Count", func(t *testing.T) {
		err := coll.Database().RunCommand(ctx, bson.D{{"count", coll.Name()}, {"query", filter}}).Err()
		unavailable(t, err)
	})
	t.Run("Distinct", func(t *testing.T) {
		_, err := coll.Distinct(ctx, "text", filter)
		unavailable(t, err)
	})
}

func TestAggregateSwitchValidation(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	spec := func(branches ...any) bson.D { return bson.D{{"branches", bson.A(branches)}} }
	branch := func(condition, result any) bson.D { return bson.D{{"case", condition}, {"then", result}} }
	bad := bson.D{{"$unknownOperator", 1}}
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	yes := branch(true, 1)
	check := func(name string, operand any, code int32) {
		t.Run(name, func(t *testing.T) {
			cursor, err := coll.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", 0}, {"key", bson.D{{"$literal", "value"}}}}}},
				bson.D{{"$project", bson.D{{"result", bson.D{{"$switch", operand}}}}}},
			})
			if err == nil {
				defer cursor.Close(ctx)
				var rows []bson.M
				err = cursor.All(ctx, &rows)
			}
			if code == 0 {
				require.NoError(t, err)
				return
			}
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, code, ce.Code, ce.Message)
		})
	}
	check("array", bson.A{spec(yes)}, 40060)
	check("branchesType", bson.D{{"branches", 1}}, 40061)
	check("branchType", spec(1), 40062)
	check("branchOption", spec(append(yes, bson.E{"extra", 1})), 40063)
	check("missingCase", spec(bson.D{{"then", 1}}), 40064)
	check("missingThen", spec(bson.D{{"case", true}}), 40065)
	check("option", append(spec(yes), bson.E{"extra", 1}), 40067)
	check("missing", bson.D{}, 40068)
	check("empty", bson.D{{"branches", bson.A{}}}, 40068)
	check("constantMiss", spec(branch(false, 1)), 40069)
	check("unreachableSyntax", spec(yes, branch(false, bad)), 168)
	check("defaultFirst", bson.D{{"default", bad}, {"branches", 1}}, 168)
	check("thenFirst", spec(bson.D{{"then", bad}, {"extra", 1}}), 168)
	check("unusedThen", spec(branch(false, divide), yes), 0)
	check("unusedCase", spec(yes, branch(divide, 1)), 0)
	check("unusedDefault", append(spec(yes), bson.E{"default", divide}), 2)
	dynamic := spec(branch("$missing", 1))
	check("emptyInput", dynamic, 0)
	_, err := coll.InsertOne(ctx, bson.D{{"x", 1}})
	require.NoError(t, err)
	check("runtimeMiss", dynamic, 40066)
}
