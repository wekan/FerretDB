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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateChangeStream(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("local change streams require SQLite or PostgreSQL")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	items := env.Collection
	_, err := items.InsertOne(ctx, bson.M{"_id": "existing"})
	require.NoError(t, err)

	connect := func() *mongo.Client {
		t.Helper()
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(env.MongoDBURI))
		require.NoError(t, err)
		return client
	}
	open := func(client *mongo.Client, opts *options.ChangeStreamOptions) *mongo.ChangeStream {
		t.Helper()
		opts.SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond).
			SetFullDocument(options.UpdateLookup).SetFullDocumentBeforeChange(options.WhenAvailable)
		collection := client.Database(items.Database().Name()).Collection(items.Name())
		stream, err := collection.Watch(ctx, mongo.Pipeline{
			bson.D{{"$match", bson.D{{"documentKey._id", bson.D{{"$ne", "filtered"}}}}}},
			bson.D{{"$changeStreamSplitLargeEvent", bson.D{}}},
		}, opts)
		require.NoError(t, err)
		return stream
	}
	next := func(stream *mongo.ChangeStream, operation, id string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, operation, event["operationType"])
		require.Equal(t, id, event["documentKey"].(bson.M)["_id"])
		require.NotEmpty(t, stream.ResumeToken())
		return event
	}

	client := connect()
	defer client.Disconnect(ctx)
	stream := open(client, options.ChangeStream())
	initialToken := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NotEmpty(t, initialToken, "an empty first batch has a resume token")
	require.False(t, stream.TryNext(ctx))
	require.NoError(t, stream.Err())
	require.Equal(t, initialToken, stream.ResumeToken())

	_, err = items.InsertOne(ctx, bson.M{"_id": "a", "data": bson.M{"value": 1, "remove": true}})
	require.NoError(t, err)
	insert := next(stream, "insert", "a")
	require.Equal(t, "a", insert["fullDocument"].(bson.M)["_id"])
	previousToken := append(bson.Raw(nil), stream.ResumeToken()...)

	_, err = items.InsertOne(ctx, bson.M{"_id": "filtered"})
	require.NoError(t, err)
	require.False(t, stream.TryNext(ctx))
	require.NoError(t, stream.Err())
	require.NotEqual(t, previousToken, stream.ResumeToken(), "scan position includes filtered events")

	resume := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NoError(t, client.Disconnect(ctx))
	_, err = items.UpdateOne(ctx, bson.M{"_id": "a"}, bson.M{
		"$set": bson.M{"data.value": 2}, "$unset": bson.M{"data.remove": ""},
	})
	require.NoError(t, err)
	_, err = items.InsertOne(ctx, bson.M{"_id": "b"})
	require.NoError(t, err)

	reconnected := connect()
	defer reconnected.Disconnect(ctx)
	stream = open(reconnected, options.ChangeStream().SetStartAfter(resume))
	defer stream.Close(ctx)
	update := next(stream, "update", "a")
	require.Equal(t, int32(2), update["fullDocument"].(bson.M)["data"].(bson.M)["value"])
	require.Equal(t, int32(1), update["fullDocumentBeforeChange"].(bson.M)["data"].(bson.M)["value"])
	delta := update["updateDescription"].(bson.M)
	require.Equal(t, bson.M{"data.value": int32(2)}, delta["updatedFields"])
	require.Equal(t, bson.A{"data.remove"}, delta["removedFields"])
	next(stream, "insert", "b")

	_, err = items.ReplaceOne(ctx, bson.M{"_id": "a"}, bson.M{"replacement": true})
	require.NoError(t, err)
	replaced := next(stream, "replace", "a")
	require.Equal(t, true, replaced["fullDocument"].(bson.M)["replacement"])
	lastToken := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NoError(t, stream.Close(ctx))

	_, err = items.DeleteOne(ctx, bson.M{"_id": "a"})
	require.NoError(t, err)
	resumed := open(reconnected, options.ChangeStream().SetResumeAfter(lastToken))
	defer resumed.Close(ctx)
	deleted := next(resumed, "delete", "a")
	require.NotContains(t, deleted, "fullDocument")
	require.Equal(t, true, deleted["fullDocumentBeforeChange"].(bson.M)["replacement"])
	timestamp := replaced["clusterTime"].(primitive.Timestamp)
	fromTime := open(reconnected, options.ChangeStream().SetStartAtOperationTime(&timestamp))
	defer fromTime.Close(ctx)
	next(fromTime, "replace", "a")
	next(fromTime, "delete", "a")

	_, err = items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(lastToken).
		SetStartAtOperationTime(&timestamp))
	require.ErrorContains(t, err, "mutually exclusive")

	_, err = items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().
		SetResumeAfter(bson.M{"_data": "different-incarnation:1"}))
	require.ErrorContains(t, err, "ChangeStreamHistoryLost")

	require.NoError(t, items.Drop(ctx))
	require.False(t, fromTime.Next(ctx))
	require.ErrorContains(t, fromTime.Err(), "ChangeStreamHistoryLost")

}
