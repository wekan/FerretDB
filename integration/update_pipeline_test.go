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
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestUpdatePipeline(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "first", "score": int32(2), "temporary": true},
		bson.M{"_id": "second", "score": int32(5), "temporary": true},
	})
	require.NoError(t, err)

	pipeline := mongo.Pipeline{
		{{"$set", bson.D{{"score", bson.M{"$add": bson.A{"$score", int32(1)}}}, {"previous", "$score"}}}},
		{{"$addFields", bson.M{"stats.new": "$score"}}},
		{{"$unset", "temporary"}},
	}
	result, err := collection.UpdateMany(ctx, bson.M{}, pipeline)
	require.NoError(t, err)
	require.EqualValues(t, 2, result.MatchedCount)
	require.EqualValues(t, 2, result.ModifiedCount)

	read := func(id string) bson.M {
		t.Helper()
		var doc bson.M
		require.NoError(t, collection.FindOne(ctx, bson.M{"_id": id}).Decode(&doc))
		return doc
	}
	require.Equal(t, bson.M{"_id": "first", "score": int32(3), "previous": int32(2), "stats": bson.M{"new": int32(3)}}, read("first"))
	require.Equal(t, bson.M{"_id": "second", "score": int32(6), "previous": int32(5), "stats": bson.M{"new": int32(6)}}, read("second"))

	var after bson.M
	err = collection.FindOneAndUpdate(ctx, bson.M{"_id": "first"}, mongo.Pipeline{
		{{"$replaceRoot", bson.M{"newRoot": "$stats"}}},
		{{"$project", bson.M{"new": 1}}},
	}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&after)
	require.NoError(t, err)
	require.Equal(t, bson.M{"_id": "first", "new": int32(3)}, after)

	result, err = collection.UpdateOne(ctx, bson.M{"_id": "upserted", "source": int32(7)}, mongo.Pipeline{
		{{"$replaceWith", bson.M{"value": "$source"}}},
	}, options.Update().SetUpsert(true))
	require.NoError(t, err)
	require.Equal(t, "upserted", result.UpsertedID)
	require.Equal(t, bson.M{"_id": "upserted", "value": int32(7)}, read("upserted"))

	result, err = collection.UpdateOne(ctx, bson.M{"_id": "first"}, mongo.Pipeline{})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.MatchedCount)
	require.Zero(t, result.ModifiedCount)

	for _, tc := range []struct {
		stage bson.D
		code  int
	}{
		{bson.D{{"$match", bson.M{}}}, 72},
		{bson.D{{"$set", bson.M{"_id": "changed"}}}, 66},
	} {
		_, err := collection.UpdateOne(ctx, bson.M{"_id": "first"}, mongo.Pipeline{tc.stage})
		var serverError mongo.ServerError
		require.ErrorAs(t, err, &serverError)
		require.True(t, serverError.HasErrorCode(tc.code), "%v", err)
		require.Equal(t, after, read("first"))
	}
}

func TestUpdatePipelineArraySelection(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{
		"_id": "item", "count": int32(3),
		"values": bson.A{int32(3), nil, "z", int32(-1), int32(3)},
	})
	require.NoError(t, err)

	pipeline := mongo.Pipeline{{{"$set", bson.M{
		"first": bson.M{"$firstN": bson.M{"input": "$values", "n": "$count"}},
		"last":  bson.M{"$lastN": bson.M{"input": "$values", "n": "$count"}},
		"min":   bson.M{"$minN": bson.M{"input": "$values", "n": "$count"}},
		"max":   bson.M{"$maxN": bson.M{"input": "$values", "n": "$count"}},
		"all":   bson.M{"$maxN": bson.M{"input": "$values", "n": int64(9007199254740993)}},
		"empty": bson.M{"$minN": bson.M{"input": bson.A{nil, nil}, "n": int32(1)}},
	}}}}
	result, err := collection.UpdateOne(ctx, bson.M{"_id": "item"}, pipeline)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	var updated bson.M
	require.NoError(t, collection.FindOne(ctx, bson.M{"_id": "item"}).Decode(&updated))
	require.Equal(t, bson.A{int32(3), nil, "z"}, updated["first"])
	require.Equal(t, bson.A{"z", int32(-1), int32(3)}, updated["last"])
	require.Equal(t, bson.A{int32(-1), int32(3), int32(3)}, updated["min"])
	require.Equal(t, bson.A{"z", int32(3), int32(3)}, updated["max"])
	require.Equal(t, bson.A{"z", int32(3), int32(3), int32(-1)}, updated["all"])
	require.Equal(t, bson.A{}, updated["empty"])

	minimum := bson.M{"$minN": bson.M{"input": "$values", "n": "$count"}}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		{{"$project", bson.M{"_id": false, "result": minimum, "size": bson.M{"$size": minimum}}}},
	})
	require.NoError(t, err)
	var projected []bson.M
	require.NoError(t, cursor.All(ctx, &projected))
	require.Equal(t, []bson.M{{"result": updated["min"], "size": int32(3)}}, projected)

	for _, spec := range []bson.M{
		{"input": bson.A{1}, "n": 0},
		{"input": bson.A{1}, "n": 1.5},
		{"input": bson.A{1}, "n": nil},
		{"input": 1, "n": 1},
		{"input": nil, "n": 1},
		{"input": "$missing", "n": 1},
		{"input": "$values"},
		{"input": "$values", "n": 1, "unknown": true},
	} {
		_, err := collection.UpdateOne(ctx, bson.M{"_id": "item"}, mongo.Pipeline{
			{{"$set", bson.M{"bad": bson.M{"$firstN": spec}}}},
		})
		require.Error(t, err, "%v", spec)
	}
}

func TestUpdatePipelineTopBottomExpressions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"buildInfo", 1}}).Decode(&build))
		if len(build.VersionArray) < 2 || build.VersionArray[0] < 8 ||
			build.VersionArray[0] == 8 && build.VersionArray[1] < 3 {
			t.Skip("array ranking expressions require MongoDB 8.3 or later")
		}
	}
	_, err := collection.InsertOne(ctx, bson.M{
		"_id": "item", "direction": -1, "n": 2, "values": bson.A{4, nil, 2, 8, 2},
		"items": bson.A{bson.M{"score": 6, "name": "b"}, bson.M{"score": 6, "name": "a"}, bson.M{"name": "c"}},
	})
	require.NoError(t, err)
	expr := func(name string, input, sortBy, n any) bson.M {
		spec := bson.M{"input": input, "sortBy": sortBy}
		if n != nil {
			spec["n"] = n
		}
		return bson.M{name: spec}
	}
	compound := bson.D{{"score", -1}, {"name", 1}}
	result, err := collection.UpdateOne(ctx, bson.M{"_id": "item"}, mongo.Pipeline{
		{{"$set", bson.M{
			"top":          expr("$top", "$values", -1, nil),
			"bottom":       expr("$bottom", "$values", -1, nil),
			"topN":         expr("$topN", "$values", -1, "$n"),
			"bottomN":      expr("$bottomN", "$values", -1, "$n"),
			"arraysTop":    expr("$top", bson.M{"$literal": bson.A{bson.A{4, 0}, bson.A{2, 9}, bson.A{3, 5}}}, 1, nil),
			"documents":    expr("$topN", "$items", compound, "$n"),
			"empty":        expr("$bottomN", bson.A{}, 1, 2),
			"zero":         expr("$topN", "$values", 1, 0),
			"emptyTop":     expr("$top", bson.A{}, 1, nil),
			"missingInput": expr("$top", "$unknown", 1, nil),
			"nullInput":    expr("$bottomN", nil, 1, 2),
			"all":          expr("$bottomN", "$values", 1, int64(9007199254740993)),
		}}},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	var updated bson.M
	require.NoError(t, collection.FindOne(ctx, bson.M{"_id": "item"}).Decode(&updated))
	require.Equal(t, int32(8), updated["top"])
	require.Contains(t, updated, "bottom")
	require.Nil(t, updated["bottom"])
	require.Equal(t, bson.A{int32(8), int32(4)}, updated["topN"])
	require.Equal(t, bson.A{int32(2), nil}, updated["bottomN"])
	require.Equal(t, bson.A{int32(2), int32(9)}, updated["arraysTop"])
	require.Equal(t, bson.A{bson.M{"score": int32(6), "name": "a"}, bson.M{"score": int32(6), "name": "b"}}, updated["documents"])
	require.Equal(t, bson.A{}, updated["empty"])
	require.Equal(t, bson.A{}, updated["zero"])
	require.Contains(t, updated, "emptyTop")
	require.Nil(t, updated["emptyTop"])
	require.Contains(t, updated, "missingInput")
	require.Nil(t, updated["missingInput"])
	require.Contains(t, updated, "nullInput")
	require.Nil(t, updated["nullInput"])
	require.Equal(t, bson.A{nil, int32(2), int32(2), int32(4), int32(8)}, updated["all"])

	projection := bson.M{"_id": false, "ranked": bson.M{"$size": expr("$topN", "$values", 1, "$n")}}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{{{"$project", projection}}})
	require.NoError(t, err)
	var projected []bson.M
	require.NoError(t, cursor.All(ctx, &projected))
	require.Equal(t, []bson.M{{"ranked": int32(2)}}, projected)

	for _, invalid := range []bson.M{
		expr("$topN", "$values", 1, -1),
		expr("$bottomN", "$values", 1, 1.5),
		expr("$top", "$values", 0, nil),
		expr("$top", "$values", "$direction", nil),
		expr("$bottom", "$values", bson.M{"score": 2}, nil),
		expr("$top", int32(7), 1, nil),
		expr("$bottomN", "$values", 1, nil),
		expr("$bottom", "$values", 1, 2),
	} {
		_, err := collection.UpdateOne(ctx, bson.M{"_id": "item"}, mongo.Pipeline{
			{{"$set", bson.M{"bad": invalid}}},
		})
		require.Error(t, err, "%v", invalid)
	}
}

func TestUpdatePipelineVariables(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "first", "score": int32(3), "label": "$$label"},
		bson.M{"_id": "second", "score": int32(5), "label": "literal"},
		bson.M{"_id": "untouched", "score": int32(9), "label": "literal"},
	})
	require.NoError(t, err)

	step := mongo.Pipeline{
		{{"$replaceWith", "$$ROOT"}},
		{{"$set", bson.M{
			"score": bson.M{"$add": bson.A{"$score", "$$delta", "$$base"}},
			"copy":  "$$ROOT.score", "source": "$$CURRENT._id", "label": "$$label",
			"literal": "$$literalValue",
		}}},
	}
	statement := func(target string, delta int32) bson.M {
		return bson.M{
			"q": bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", "$$target"}}},
			"u": step, "c": bson.M{"target": target, "delta": delta, "literalValue": "$$base"},
		}
	}
	var reply bson.M
	err = collection.Database().RunCommand(ctx, bson.D{
		{"update", collection.Name()}, {"let", bson.M{"label": bson.M{"$literal": "$score"}, "base": int32(1)}},
		{"updates", bson.A{statement("first", 1), statement("second", 6)}},
	}).Decode(&reply)
	require.NoError(t, err)
	require.NotContains(t, reply, "writeErrors")
	require.EqualValues(t, 2, reply["nModified"])

	read := func(id string) bson.M {
		t.Helper()
		var doc bson.M
		require.NoError(t, collection.FindOne(ctx, bson.M{"_id": id}).Decode(&doc))
		return doc
	}
	require.Equal(t, bson.M{"_id": "first", "score": int32(5), "label": "$score", "copy": int32(3), "source": "first", "literal": "$$base"}, read("first"))
	require.Equal(t, bson.M{"_id": "second", "score": int32(12), "label": "$score", "copy": int32(5), "source": "second", "literal": "$$base"}, read("second"))
	require.Equal(t, int32(9), read("untouched")["score"])

	var after bson.M
	err = collection.FindOneAndUpdate(ctx,
		bson.M{"$and": bson.A{
			bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", "$$target"}}},
			bson.M{"label": "$score", "literal": "$$base"},
		}},
		mongo.Pipeline{{{"$set", bson.M{"score": "$$replacement"}}}},
		options.FindOneAndUpdate().
			SetLet(bson.M{"target": "second", "replacement": int32(42)}).
			SetReturnDocument(options.After),
	).Decode(&after)
	require.NoError(t, err)
	require.Equal(t, int32(42), after["score"])

	// Command variables also apply to selectors for traditional modifiers.
	result, err := collection.UpdateOne(ctx,
		bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", "$$target"}}},
		bson.M{"$set": bson.M{"marked": true}},
		options.Update().SetLet(bson.M{"target": "first"}),
	)
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	require.Equal(t, true, read("first")["marked"])
	require.NotContains(t, read("second"), "marked")

	// Bindings are evaluated before reading or writing any matched document.
	_, err = collection.UpdateOne(ctx, bson.M{"_id": "untouched"},
		mongo.Pipeline{{{"$set", bson.M{"score": "$$delta"}}}},
		options.Update().SetLet(bson.M{"delta": "$score"}),
	)
	require.Error(t, err)
	require.Equal(t, int32(9), read("untouched")["score"])
}

func TestUpdateSystemNow(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	past := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	future := time.Date(2300, time.January, 1, 0, 0, 0, 0, time.UTC)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"date", past}, {"tag", "$$NOW"}},
		bson.D{{"_id", 2}, {"date", past}, {"tag", "$$NOW"}},
		bson.D{{"_id", 3}, {"date", past}, {"tag", "$$NOW"}},
		bson.D{{"_id", 4}, {"date", future}, {"tag", "$$NOW"}},
	})
	require.NoError(t, err)

	type row struct {
		ID      int `bson:"_id"`
		First   time.Time
		Second  time.Time
		Literal string
	}
	pipeline := mongo.Pipeline{
		{{"$set", bson.M{"first": "$$NOW", "literal": bson.M{"$literal": "$$NOW"}}}},
		{{"$addFields", bson.M{"second": "$$NOW"}}},
	}
	dateFilter := bson.M{"$lte": bson.A{"$date", "$$NOW"}}
	command := bson.D{
		{"update", collection.Name()}, {"let", bson.M{"split": 2}},
		{"updates", bson.A{
			bson.M{"q": bson.M{"tag": "$$NOW", "$expr": bson.M{"$and": bson.A{dateFilter, bson.M{"$lte": bson.A{"$_id", "$$split"}}}}}, "u": pipeline, "multi": true},
			bson.M{"q": bson.M{"tag": "$$NOW", "$expr": bson.M{"$and": bson.A{dateFilter, bson.M{"$gt": bson.A{"$_id", "$$split"}}}}}, "u": pipeline, "multi": true},
		}},
	}
	var result struct {
		Modified int      `bson:"nModified"`
		Errors   []bson.M `bson:"writeErrors"`
	}
	require.NoError(t, collection.Database().RunCommand(ctx, command).Decode(&result))
	require.Empty(t, result.Errors)
	require.Equal(t, 3, result.Modified)

	cursor, err := collection.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"_id", 1}}))
	require.NoError(t, err)
	var rows []row
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 4)
	require.False(t, rows[0].First.IsZero())
	for _, got := range rows[:3] {
		require.Equal(t, rows[0].First, got.First)
		require.Equal(t, got.First, got.Second)
		require.Equal(t, "$$NOW", got.Literal)
	}
	require.True(t, rows[3].First.IsZero())

	var modified row
	require.NoError(t, collection.FindOneAndUpdate(ctx, bson.M{"_id": 2, "$expr": dateFilter}, pipeline,
		options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&modified))
	require.Equal(t, 2, modified.ID)
	require.False(t, modified.First.IsZero())
	require.Equal(t, modified.First, modified.Second)
	require.Equal(t, "$$NOW", modified.Literal)

	command = bson.D{
		{"delete", collection.Name()}, {"let", bson.M{"target": 3}},
		{"deletes", bson.A{bson.M{
			"q": bson.M{"tag": "$$NOW", "$expr": bson.M{"$and": bson.A{dateFilter, bson.M{"$eq": bson.A{"$_id", "$$target"}}}}}, "limit": 1,
		}}},
	}
	var deleted struct {
		Count  int      `bson:"n"`
		Errors []bson.M `bson:"writeErrors"`
	}
	require.NoError(t, collection.Database().RunCommand(ctx, command).Decode(&deleted))
	require.Empty(t, deleted.Errors)
	require.Equal(t, 1, deleted.Count)
	require.ErrorIs(t, collection.FindOne(ctx, bson.M{"_id": 3}).Err(), mongo.ErrNoDocuments)
}

// TestUpdatePipelineMissingParents checks dotted assignments that remove only the leaf.
func TestUpdatePipelineMissingParents(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for _, stage := range []string{"$set", "$addFields"} {
		t.Run(stage, func(t *testing.T) {
			filter := bson.M{"_id": stage}
			_, err := c.InsertOne(ctx, bson.M{"_id": stage, "scalar": 1, "null": nil, "rows": bson.A{1, nil, bson.A{false}, bson.M{"x": 1, "keep": true}}, "gone": 1})
			require.NoError(t, err)
			fields := bson.M{
				"absent.inner.x": "$$REMOVE",
				"scalar.x":       "$missing",
				"null.x":         bson.M{"$cond": bson.A{true, "$$REMOVE", 1}},
				"rows.x":         "$$REMOVE",
				"gone":           "$$REMOVE",
				"explicit.x":     nil,
			}
			pipeline := mongo.Pipeline{{{stage, fields}}}
			var after bson.M
			err = c.FindOneAndUpdate(ctx, filter, pipeline, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&after)
			require.NoError(t, err)
			require.Equal(t, bson.M{"_id": stage, "absent": bson.M{"inner": bson.M{}}, "scalar": bson.M{}, "null": bson.M{}, "rows": bson.A{bson.M{}, bson.M{}, bson.A{bson.M{}}, bson.M{"keep": true}}, "explicit": bson.M{"x": nil}}, after)
			result, err := c.UpdateOne(ctx, filter, pipeline)
			require.NoError(t, err)
			require.Zero(t, result.ModifiedCount)
		})
	}
}

// TestUpdatePipelineArrayDestinations checks per-element expression evaluation
// while field references continue to read the original document.
func TestUpdatePipelineArrayDestinations(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for _, stage := range []string{"$set", "$addFields", "$project"} {
		for _, nested := range []bool{false, true} {
			name := stage + "/dotted"
			if nested {
				name = stage + "/nested"
			}
			t.Run(name, func(t *testing.T) {
				filter := bson.M{"_id": name}
				_, err := c.InsertOne(ctx, bson.M{"_id": name, "rows": bson.A{bson.M{"v": 1}, bson.M{"v": 2}, bson.A{3}}, "empty": bson.A{bson.A{}, bson.A{}}, "zero": 0})
				require.NoError(t, err)
				sample := bson.M{"$rand": bson.M{}}
				divide := bson.M{"$divide": bson.A{1, "$zero"}}
				fields := bson.M{"rows.sample": sample, "rows.values": "$rows.v", "empty.x": divide}
				if nested {
					fields = bson.M{"rows": bson.M{"sample": sample, "values": "$rows.v"}, "empty": bson.M{"x": divide}}
				}
				if stage == "$project" {
					fields["zero"] = 1
				}
				var result bson.M
				err = c.FindOneAndUpdate(ctx, filter, mongo.Pipeline{{{stage, fields}}}, options.FindOneAndUpdate().SetReturnDocument(options.After)).Decode(&result)
				require.NoError(t, err)
				require.Equal(t, bson.A{bson.A{}, bson.A{}}, result["empty"])
				rows := result["rows"].(bson.A)
				samples := make(map[float64]bool)
				for _, item := range []any{rows[0], rows[1], rows[2].(bson.A)[0]} {
					row := item.(bson.M)
					require.Equal(t, bson.A{int32(1), int32(2)}, row["values"])
					samples[row["sample"].(float64)] = true
				}
				require.Len(t, samples, 3)
				_, err = c.UpdateOne(ctx, filter, mongo.Pipeline{{{stage, bson.M{"rows.x": divide}}}})
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(2))
			})
		}
	}
}
