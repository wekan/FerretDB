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
