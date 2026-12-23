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

func TestAggregateChangeStreamSharedClock(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires a local change journal")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	items := env.Collection
	db := items.Database()
	watch, err := db.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetMaxAwaitTime(50*time.Millisecond))
	require.NoError(t, err)
	defer watch.Close(ctx)
	other := db.Collection(items.Name() + "_other")
	_, err = other.InsertOne(ctx, bson.M{"_id": "unrelated"})
	require.NoError(t, err)
	stream, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetMaxAwaitTime(50*time.Millisecond))
	require.NoError(t, err)
	defer stream.Close(ctx)
	next := func(c *mongo.ChangeStream, id string) primitive.Timestamp {
		t.Helper()
		require.True(t, c.Next(ctx), "%v", c.Err())
		var event bson.M
		require.NoError(t, c.Decode(&event))
		require.Equal(t, bson.M{"_id": id}, event["documentKey"])
		return event["clusterTime"].(primitive.Timestamp)
	}
	prev := next(watch, "unrelated")
	for _, id := range []string{"first", "second"} {
		_, err = items.InsertOne(ctx, bson.M{"_id": id})
		require.NoError(t, err)
		stamp := next(watch, id)
		require.Equal(t, stamp, next(stream, id))
		require.True(t, stamp.T > prev.T || stamp.T == prev.T && stamp.I > prev.I)
		prev = stamp
	}
	replay, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetStartAtOperationTime(&prev).SetMaxAwaitTime(50*time.Millisecond))
	require.NoError(t, err)
	defer replay.Close(ctx)
	require.Equal(t, prev, next(replay, "second"))
	require.NoError(t, items.Drop(ctx))
	drop := func(c *mongo.ChangeStream) primitive.Timestamp {
		t.Helper()
		require.True(t, c.Next(ctx), "%v", c.Err())
		var event bson.M
		require.NoError(t, c.Decode(&event))
		require.Equal(t, "drop", event["operationType"])
		return event["clusterTime"].(primitive.Timestamp)
	}
	require.Equal(t, drop(watch), drop(stream))
}

func TestAggregateChangeStreamOperationTime(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires a local change journal")
	}
	t.Run("Collection", func(t *testing.T) { testChangeStreamOperationTime(t, false) })
	t.Run("Database", func(t *testing.T) { testChangeStreamOperationTime(t, true) })
}

func testChangeStreamOperationTime(t *testing.T, databaseWide bool) {
	t.Helper()
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	items := env.Collection
	db := items.Database()
	var aggregateTarget any = items.Name()
	cursorCollection := items.Name()
	if databaseWide {
		aggregateTarget = int32(1)
		cursorCollection = "$cmd.aggregate"
	}

	type reply struct {
		OperationTime *primitive.Timestamp `bson:"operationTime"`
		Cursor        struct {
			ID         int64
			FirstBatch []bson.M `bson:"firstBatch"`
			NextBatch  []bson.M `bson:"nextBatch"`
		}
	}
	open := func(start *primitive.Timestamp, filter bson.D) reply {
		t.Helper()
		stage := bson.M{}
		if start != nil {
			stage["startAtOperationTime"] = *start
		}
		pipeline := mongo.Pipeline{bson.D{{"$changeStream", stage}}}
		if len(filter) != 0 {
			pipeline = append(pipeline, bson.D{{"$match", filter}})
		}
		var response reply
		require.NoError(t, db.RunCommand(ctx, bson.D{
			{"aggregate", aggregateTarget}, {"pipeline", pipeline}, {"cursor", bson.M{"batchSize": 1}},
		}).Decode(&response))
		require.NotZero(t, response.Cursor.ID)
		t.Cleanup(func() {
			_ = db.RunCommand(env.Ctx, bson.D{{"killCursors", cursorCollection}, {"cursors", bson.A{response.Cursor.ID}}}).Err()
		})
		return response
	}
	getMore := func(cursorID int64) reply {
		t.Helper()
		var response reply
		require.NoError(t, db.RunCommand(ctx, bson.D{
			{"getMore", cursorID}, {"collection", cursorCollection}, {"batchSize", 1}, {"maxTimeMS", 20},
		}).Decode(&response))
		return response
	}
	checkpoint := func(response reply, batch []bson.M, id string) *primitive.Timestamp {
		t.Helper()
		require.NotNil(t, response.OperationTime)
		require.Len(t, batch, 1)
		require.Equal(t, *response.OperationTime, batch[0]["clusterTime"])
		require.Equal(t, bson.M{"_id": id}, batch[0]["documentKey"])
		return response.OperationTime
	}

	live := open(nil, nil)
	require.Empty(t, live.Cursor.FirstBatch)
	require.Nil(t, live.OperationTime)
	_, err := items.InsertOne(ctx, bson.M{"_id": "first"})
	require.NoError(t, err)
	next := getMore(live.Cursor.ID)
	first := checkpoint(next, next.Cursor.NextBatch, "first")
	idle := getMore(live.Cursor.ID)
	require.Empty(t, idle.Cursor.NextBatch)
	require.Equal(t, first, idle.OperationTime)

	filtered := open(nil, bson.D{{"documentKey._id", "other"}})
	_, err = items.InsertOne(ctx, bson.M{"_id": "second"})
	require.NoError(t, err)
	next = getMore(live.Cursor.ID)
	second := checkpoint(next, next.Cursor.NextBatch, "second")
	require.True(t, second.T > first.T || (second.T == first.T && second.I > first.I))
	filteredBatch := getMore(filtered.Cursor.ID)
	require.Empty(t, filteredBatch.Cursor.NextBatch)
	require.Equal(t, second, filteredBatch.OperationTime)

	replay := open(filteredBatch.OperationTime, nil)
	checkpoint(replay, replay.Cursor.FirstBatch, "second")
}

func TestAggregateChangeStream(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("local change streams require SQLite or PostgreSQL")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	items := env.Collection
	require.NoError(t, items.Database().RunCommand(ctx, bson.D{
		{"create", items.Name()},
		{"changeStreamPreAndPostImages", bson.D{{"enabled", true}}},
	}).Err())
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
	require.ErrorContains(t, err, "Only one type of resume option is allowed")

	_, err = items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().
		SetResumeAfter(bson.M{"_data": "different-incarnation:1"}))
	require.ErrorContains(t, err, "ChangeStreamHistoryLost")

	require.NoError(t, items.Drop(ctx))
	for _, operation := range []string{"drop", "invalidate"} {
		require.True(t, fromTime.Next(ctx), "%v", fromTime.Err())
		var event bson.M
		require.NoError(t, fromTime.Decode(&event))
		require.Equal(t, operation, event["operationType"])
	}
	require.False(t, fromTime.Next(ctx))
	require.NoError(t, fromTime.Err())
	require.Zero(t, fromTime.ID())

}

func TestAggregateChangeStreamSplitLargeEvent(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("local change streams require SQLite or PostgreSQL")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 60*time.Second)
	defer cancel()

	const size = 9 * 1024 * 1024
	before := strings.Repeat("a", size)
	after := strings.Repeat("b", size)
	items := env.Collection
	require.NoError(t, items.Database().RunCommand(ctx, bson.D{
		{"create", items.Name()},
		{"changeStreamPreAndPostImages", bson.D{{"enabled", true}}},
	}).Err())
	_, err := items.InsertOne(ctx, bson.M{"_id": "large", "payload": before})
	require.NoError(t, err)
	opts := func() *options.ChangeStreamOptions {
		return options.ChangeStream().SetBatchSize(1).
			SetFullDocumentBeforeChange(options.WhenAvailable)
	}
	pipeline := mongo.Pipeline{bson.D{{"$changeStreamSplitLargeEvent", bson.D{}}}}
	stream, err := items.Watch(ctx, pipeline, opts())
	require.NoError(t, err)
	defer stream.Close(ctx)
	unsplit, err := items.Watch(ctx, mongo.Pipeline{}, opts())
	require.NoError(t, err)
	defer unsplit.Close(ctx)

	_, err = items.ReplaceOne(ctx, bson.M{"_id": "large"}, bson.M{"payload": after})
	require.NoError(t, err)
	require.False(t, unsplit.Next(ctx))
	require.ErrorContains(t, unsplit.Err(), "BSONObjectTooLarge")

	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var first bson.M
	require.NoError(t, stream.Decode(&first))
	require.Equal(t, bson.M{"fragment": int32(1), "of": int32(2)}, first["splitEvent"])
	require.Equal(t, "replace", first["operationType"])
	token := append(bson.Raw(nil), stream.ResumeToken()...)
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var continued bson.M
	require.NoError(t, stream.Decode(&continued))
	require.Equal(t, bson.M{"fragment": int32(2), "of": int32(2)}, continued["splitEvent"])

	aggregate := bson.D{{"aggregate", items.Name()}, {"cursor", bson.D{}},
		{"pipeline", mongo.Pipeline{
			{{"$changeStream", bson.D{{"resumeAfter", token}, {"fullDocumentBeforeChange", "whenAvailable"}}}},
			pipeline[0],
		}}}
	var explain struct {
		Stages []bson.M `bson:"stages"`
	}
	require.NoError(t, items.Database().RunCommand(ctx,
		bson.D{{"explain", aggregate}, {"verbosity", "executionStats"}}).Decode(&explain))
	require.Len(t, explain.Stages, 2)
	require.EqualValues(t, 1, explain.Stages[0]["nReturned"])
	require.EqualValues(t, 1, explain.Stages[1]["nReturned"])

	require.NoError(t, stream.Close(ctx))

	client, err := mongo.Connect(ctx, options.Client().ApplyURI(env.MongoDBURI))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	onReconnect := client.Database(items.Database().Name()).Collection(items.Name())
	differentLayout := mongo.Pipeline{bson.D{{"$project", bson.D{{"wallTime", 0}}}}, pipeline[0]}
	_, err = onReconnect.Watch(ctx, differentLayout, opts().SetResumeAfter(token))
	require.ErrorContains(t, err, "ChangeStreamHistoryLost")

	resumed, err := onReconnect.Watch(ctx, pipeline, opts().SetResumeAfter(token))
	require.NoError(t, err)
	defer resumed.Close(ctx)
	require.True(t, resumed.Next(ctx), "%v", resumed.Err())
	var second bson.M
	require.NoError(t, resumed.Decode(&second))
	require.Equal(t, bson.M{"fragment": int32(2), "of": int32(2)}, second["splitEvent"])
	require.NotEqual(t, token, resumed.ResumeToken())
	for field, expected := range map[string]string{
		"fullDocument": after, "fullDocumentBeforeChange": before,
	} {
		image, ok := first[field]
		if ok {
			require.NotContains(t, second, field)
		} else {
			image = second[field]
		}
		doc, ok := image.(bson.M)
		require.True(t, ok, "missing %s", field)
		payload, ok := doc["payload"].(string)
		require.True(t, ok && payload == expected, "incorrect %s payload", field)
	}
	finalToken := append(bson.Raw(nil), resumed.ResumeToken()...)
	require.NoError(t, resumed.Close(ctx))
	_, err = items.InsertOne(ctx, bson.M{"_id": "next"})
	require.NoError(t, err)
	next, err := onReconnect.Watch(ctx, pipeline, opts().SetStartAfter(finalToken))
	require.NoError(t, err)
	defer next.Close(ctx)
	require.True(t, next.Next(ctx), "%v", next.Err())
	var ordinary bson.M
	require.NoError(t, next.Decode(&ordinary))
	require.NotContains(t, ordinary, "splitEvent")
	require.Equal(t, "next", ordinary["documentKey"].(bson.M)["_id"])
}

func TestAggregateChangeStreamUpdateDescription(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}

	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 20*time.Second)
	defer cancel()

	items := env.Collection
	filter := bson.M{"_id": "item"}
	_, err := items.InsertOne(ctx, bson.M{
		"_id": "item", "scores": bson.A{}, "tags": bson.A{}, "slots": bson.A{"first", "second"},
		"rows":    bson.A{bson.M{"0": "old"}},
		"padding": strings.Repeat("x", 1024),
	})
	require.NoError(t, err)

	stream, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true))
	require.NoError(t, err)
	defer stream.Close(ctx)
	update := func(spec any) bson.M {
		t.Helper()
		_, err := items.UpdateOne(ctx, filter, spec)
		require.NoError(t, err)
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "update", event["operationType"])
		return event["updateDescription"].(bson.M)
	}

	added := update(bson.M{"$addToSet": bson.M{"tags": bson.M{"$each": bson.A{"one", "one", "two"}}}})
	require.Equal(t, bson.M{"tags.0": "one", "tags.1": "two"}, added["updatedFields"])
	require.Empty(t, added["truncatedArrays"])

	created := update(bson.M{"$addToSet": bson.M{"newTags": "one"}})
	require.Equal(t, bson.M{"newTags": bson.A{"one"}}, created["updatedFields"])
	empty := update(bson.M{"$addToSet": bson.M{"emptyTags": bson.M{"$each": bson.A{}}}})
	require.Equal(t, bson.M{"emptyTags": bson.A{}}, empty["updatedFields"])

	unset := update(bson.M{"$unset": bson.M{"slots.0": ""}})
	require.Equal(t, bson.M{"slots.0": nil}, unset["updatedFields"])
	require.Empty(t, unset["removedFields"])
	require.Empty(t, unset["truncatedArrays"])
	var stored struct{ Slots bson.A }
	require.NoError(t, items.FindOne(ctx, filter).Decode(&stored))
	require.Equal(t, bson.A{nil, "second"}, stored.Slots)

	initial := update(bson.M{"$push": bson.M{"scores": int32(7)}})
	require.Equal(t, bson.M{"scores": bson.A{int32(7)}}, initial["updatedFields"])
	appended := update(bson.M{"$push": bson.M{"scores": int32(8)}})
	require.Equal(t, bson.M{"scores.1": int32(8)}, appended["updatedFields"])

	indexed := update(bson.M{"$set": bson.M{"rows.0.0": "new"}})
	require.Equal(t, bson.M{"rows.0.0": "new"}, indexed["updatedFields"])
	require.Equal(t, bson.M{"rows.0.0": bson.A{"rows", int32(0), "0"}}, indexed["disambiguatedPaths"])

	update(bson.M{"$push": bson.M{"scores": int32(9)}})
	shifted := update(bson.M{"$pull": bson.M{"scores": int32(7)}})
	require.Equal(t, bson.M{"scores": bson.A{int32(8), int32(9)}}, shifted["updatedFields"])
	require.Empty(t, shifted["truncatedArrays"])

	prefix := bson.A{int32(8), int32(9)}
	for i := int32(10); i < 28; i++ {
		prefix = append(prefix, i)
	}
	appendedValues := append(append(bson.A(nil), prefix[2:]...), int32(28))
	update(bson.M{"$push": bson.M{"scores": bson.M{"$each": appendedValues}}})

	for _, spec := range []bson.M{
		{"$pop": bson.M{"scores": int32(1)}},
		{"$pull": bson.M{"scores": int32(28)}},
		{"$pullAll": bson.M{"scores": bson.A{int32(28)}}},
	} {
		shortened := update(spec)
		require.Equal(t, bson.M{"scores": prefix}, shortened["updatedFields"])
		require.Empty(t, shortened["truncatedArrays"])
		update(bson.M{"$push": bson.M{"scores": int32(28)}})
	}

	sliced := update(bson.M{"$push": bson.M{"scores": bson.M{"$each": bson.A{}, "$slice": len(prefix)}}})
	require.Equal(t, bson.M{"scores": prefix}, sliced["updatedFields"])
	require.Empty(t, sliced["truncatedArrays"])

	positioned := update(bson.M{"$push": bson.M{"scores": bson.M{"$each": bson.A{int32(28)}, "$position": len(prefix)}}})
	withLast := append(append(bson.A(nil), prefix...), int32(28))
	require.Equal(t, bson.M{"scores": withLast}, positioned["updatedFields"])

	reordered := update(bson.M{"$push": bson.M{"scores": bson.M{"$each": bson.A{}, "$sort": -1}}})
	reversed := append(bson.A(nil), withLast...)
	slices.Reverse(reversed)
	require.Equal(t, bson.M{"scores": reversed}, reordered["updatedFields"])
	update(bson.M{"$set": bson.M{"scores": withLast}})

	shortened := update(mongo.Pipeline{bson.D{{"$set", bson.M{"scores": prefix}}}})
	require.Empty(t, shortened["updatedFields"])
	require.Equal(t, bson.A{bson.M{"field": "scores", "newSize": int32(len(prefix))}}, shortened["truncatedArrays"])
}

func TestAggregateChangeStreamModifierSetDescription(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	items := env.Collection
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)

	_, err := items.InsertOne(ctx, bson.M{
		"_id": "item", "nested": bson.M{"old": true}, "scores": bson.A{int32(1), int32(2)},
		"padding": strings.Repeat("x", 1024),
	})
	require.NoError(t, err)
	database, err := db.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer database.Close(ctx)
	collection, err := items.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer collection.Close(ctx)
	token := append(bson.Raw(nil), collection.ResumeToken()...)
	require.NoError(t, collection.Close(ctx))

	set := bson.M{"nested": bson.M{"new": true}, "scores": bson.A{int32(1)}}
	_, err = items.UpdateOne(ctx, bson.M{"_id": "item"}, bson.M{"$set": set})
	require.NoError(t, err)
	collection, err = items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(token))
	require.NoError(t, err)
	defer collection.Close(ctx)
	for _, stream := range []*mongo.ChangeStream{database, collection} {
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "update", event["operationType"])
		description := event["updateDescription"].(bson.M)
		require.Equal(t, set, description["updatedFields"])
		require.Empty(t, description["removedFields"])
		require.Empty(t, description["truncatedArrays"])
	}
}

func TestAggregateChangeStreamModifierRenameDescription(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	items := env.Collection
	requireChangeStreamTopology(t, ctx, items.Database())

	object := bson.M{"shared": true, "added": 1}
	array := bson.A{1}
	_, err := items.InsertOne(ctx, bson.M{
		"_id": "item", "sourceObject": object, "sourceArray": array,
		"target":  bson.M{"object": bson.M{"shared": true, "old": 1}, "array": bson.A{1, 2}},
		"padding": strings.Repeat("x", 1024),
	})
	require.NoError(t, err)
	stream, err := items.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer stream.Close(ctx)
	_, err = items.UpdateOne(ctx, bson.M{"_id": "item"}, bson.M{"$rename": bson.M{
		"sourceObject": "target.object", "sourceArray": "target.array", "missing": "target.unmodified",
	}})
	require.NoError(t, err)
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var event struct {
		OperationType     string `bson:"operationType"`
		UpdateDescription struct {
			UpdatedFields   bson.M   `bson:"updatedFields"`
			RemovedFields   []string `bson:"removedFields"`
			TruncatedArrays []bson.M `bson:"truncatedArrays"`
		} `bson:"updateDescription"`
	}
	require.NoError(t, stream.Decode(&event))
	require.Equal(t, "update", event.OperationType)
	require.Equal(t, bson.M{"target.object": bson.M{"shared": true, "added": int32(1)}, "target.array": bson.A{int32(1)}}, event.UpdateDescription.UpdatedFields)
	require.ElementsMatch(t, []string{"sourceObject", "sourceArray"}, event.UpdateDescription.RemovedFields)
	require.Empty(t, event.UpdateDescription.TruncatedArrays)
}

func TestAggregateDatabaseChangeStream(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("database change streams require SQLite, PostgreSQL, or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()

	db := env.Collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	existing := db.Collection("existing")
	future := db.Collection("later's items")
	_, err := existing.InsertOne(ctx, bson.M{"_id": "before", "value": 0})
	require.NoError(t, err)

	connect := func() *mongo.Client {
		t.Helper()
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(env.MongoDBURI))
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
		return client
	}
	open := func(client *mongo.Client, opts *options.ChangeStreamOptions) *mongo.ChangeStream {
		t.Helper()
		opts.SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond).SetFullDocument(options.UpdateLookup)
		stream, err := client.Database(db.Name()).Watch(ctx, mongo.Pipeline{}, opts)
		require.NoError(t, err)
		return stream
	}
	next := func(stream *mongo.ChangeStream, collection, operation, id string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, bson.M{"db": db.Name(), "coll": collection}, event["ns"])
		require.Equal(t, operation, event["operationType"])
		require.Equal(t, bson.M{"_id": id}, event["documentKey"])
		return event
	}

	client := connect()
	stream := open(client, options.ChangeStream())
	require.NotEmpty(t, stream.ResumeToken())
	_, err = existing.InsertOne(ctx, bson.M{"_id": "first"})
	require.NoError(t, err)
	next(stream, existing.Name(), "insert", "first")
	token := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NoError(t, client.Disconnect(ctx))

	_, err = future.InsertOne(ctx, bson.M{"_id": "second", "value": 1})
	require.NoError(t, err)
	_, err = existing.ReplaceOne(ctx, bson.M{"_id": "first"}, bson.M{"value": 3})
	require.NoError(t, err)
	_, err = future.UpdateOne(ctx, bson.M{"_id": "second"}, bson.M{"$set": bson.M{"value": 2}})
	require.NoError(t, err)

	stream = open(connect(), options.ChangeStream().SetResumeAfter(token))
	defer stream.Close(ctx)
	next(stream, future.Name(), "insert", "second")
	next(stream, existing.Name(), "replace", "first")
	event := next(stream, future.Name(), "update", "second")
	require.Equal(t, bson.M{"_id": "second", "value": int32(2)}, event["fullDocument"])

	_, err = future.DeleteOne(ctx, bson.M{"_id": "second"})
	require.NoError(t, err)
	next(stream, future.Name(), "delete", "second")
}

func requireChangeStreamTopology(t *testing.T, ctx context.Context, db *mongo.Database) {
	t.Helper()
	if setup.IsMongoDB(t) {
		var topology struct {
			SetName string `bson:"setName"`
			Message string `bson:"msg"`
		}
		require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&topology))
		if topology.SetName == "" && topology.Message != "isdbgrid" {
			t.Skip("MongoDB change streams require a replica set or sharded cluster")
		}
	}
}

func TestAggregateChangeStreamBeforeCollectionCreation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("collection change streams require SQLite, PostgreSQL, or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	db := env.Collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	items := db.Collection("future_items")

	connect := func() *mongo.Client {
		t.Helper()
		client, err := mongo.Connect(ctx, options.Client().ApplyURI(env.MongoDBURI))
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Disconnect(context.Background()) })
		return client
	}
	open := func(collection *mongo.Collection, resume bson.Raw) *mongo.ChangeStream {
		t.Helper()
		opts := options.ChangeStream().SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond)
		if resume != nil {
			opts.SetResumeAfter(resume)
		}
		stream, err := collection.Watch(ctx, mongo.Pipeline{}, opts)
		require.NoError(t, err)
		return stream
	}
	next := func(stream *mongo.ChangeStream, id string) {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "insert", event["operationType"])
		require.Equal(t, bson.M{"db": db.Name(), "coll": items.Name()}, event["ns"])
		require.Equal(t, bson.M{"_id": id}, event["documentKey"])
	}

	live := open(items, nil)
	defer live.Close(ctx)
	require.False(t, live.TryNext(ctx))
	require.NoError(t, live.Err())
	names, err := db.ListCollectionNames(ctx, bson.M{"name": items.Name()})
	require.NoError(t, err)
	require.Empty(t, names, "watching an absent collection must not register the collection")

	client := connect()
	offline := open(client.Database(db.Name()).Collection(items.Name()), nil)
	token := append(bson.Raw(nil), offline.ResumeToken()...)
	require.NotEmpty(t, token)
	require.NoError(t, client.Disconnect(ctx))
	_, err = items.InsertOne(ctx, bson.M{"_id": "first"})
	require.NoError(t, err)
	next(live, "first")

	client = connect()
	resumed := open(client.Database(db.Name()).Collection(items.Name()), token)
	defer resumed.Close(ctx)
	next(resumed, "first")
	_, err = items.InsertOne(ctx, bson.M{"_id": "second"})
	require.NoError(t, err)
	next(live, "second")
	next(resumed, "second")

	if !setup.IsMongoDB(t) {
		require.NoError(t, items.Drop(ctx))
		require.True(t, live.Next(ctx), "%v", live.Err())
		var dropped bson.M
		require.NoError(t, live.Decode(&dropped))
		require.Equal(t, "drop", dropped["operationType"])
		require.True(t, live.Next(ctx), "%v", live.Err())
		require.Zero(t, live.ID())
	}
}

func TestAggregateDatabaseCollectionLifecycle(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("database change streams require SQLite, PostgreSQL, or MongoDB")
	}

	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()

	db := env.Collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	original, renamed := "lifecycle_original", "lifecycle_renamed"
	open := func(expanded bool, resume bson.Raw) *mongo.ChangeStream {
		t.Helper()
		opts := options.ChangeStream().SetShowExpandedEvents(expanded).SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond)
		if resume != nil {
			opts.SetResumeAfter(resume)
		}
		stream, err := db.Watch(ctx, mongo.Pipeline{
			bson.D{{"$match", bson.M{"ns.coll": bson.M{"$in": bson.A{original, renamed}}}}},
		}, opts)
		require.NoError(t, err)
		return stream
	}
	next := func(stream *mongo.ChangeStream, operation, collection string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, operation, event["operationType"])
		require.Equal(t, bson.M{"db": db.Name(), "coll": collection}, event["ns"])
		switch operation {
		case "create", "rename", "drop":
			require.NotContains(t, event, "documentKey")
			require.NotContains(t, event, "fullDocument")
		}
		return event
	}

	expanded, plain := open(true, nil), open(false, nil)
	defer expanded.Close(ctx)
	defer plain.Close(ctx)
	require.NoError(t, db.CreateCollection(ctx, original))
	_, err := db.Collection(original).InsertOne(ctx, bson.M{"_id": "before rename"})
	require.NoError(t, err)
	created := next(expanded, "create", original)
	require.Equal(t, "collection", created["nsType"])
	uuid, ok := created["collectionUUID"].(primitive.Binary)
	require.True(t, ok)
	require.EqualValues(t, 4, uuid.Subtype)
	require.Len(t, uuid.Data, 16)
	key := created["operationDescription"].(bson.M)["idIndex"].(bson.M)
	require.Equal(t, "_id_", key["name"])
	require.Equal(t, bson.M{"_id": int32(1)}, key["key"])
	require.Equal(t, uuid, next(expanded, "insert", original)["collectionUUID"])
	require.NotContains(t, next(plain, "insert", original), "collectionUUID")
	token := append(bson.Raw(nil), expanded.ResumeToken()...)
	require.NoError(t, expanded.Close(ctx))

	admin := db.Client().Database("admin")
	target := db.Name() + "." + renamed
	err = admin.RunCommand(ctx, bson.D{{"renameCollection", db.Name() + "." + original}, {"to", target}}).Err()
	require.NoError(t, err)
	_, err = db.Collection(renamed).InsertOne(ctx, bson.M{"_id": "after rename"})
	require.NoError(t, err)
	filter := bson.M{"_id": "after rename"}
	_, err = db.Collection(renamed).UpdateOne(ctx, filter, bson.M{"$set": bson.M{"value": 1}})
	require.NoError(t, err)
	_, err = db.Collection(renamed).ReplaceOne(ctx, filter, bson.M{"value": 2})
	require.NoError(t, err)
	_, err = db.Collection(renamed).DeleteOne(ctx, filter)
	require.NoError(t, err)
	require.NoError(t, db.Collection(renamed).Drop(ctx))
	require.NoError(t, db.CreateCollection(ctx, renamed))
	_, err = db.Collection(renamed).InsertOne(ctx, bson.M{"_id": "recreated"})
	require.NoError(t, err)

	expanded = open(true, token)
	defer expanded.Close(ctx)
	observedRename := next(expanded, "rename", original)
	to := bson.M{"db": db.Name(), "coll": renamed}
	require.Equal(t, to, observedRename["to"])
	require.Equal(t, to, observedRename["operationDescription"].(bson.M)["to"])
	require.Equal(t, uuid, observedRename["collectionUUID"])
	for _, operation := range []string{"insert", "update", "replace", "delete", "drop"} {
		require.Equal(t, uuid, next(expanded, operation, renamed)["collectionUUID"])
	}
	recreatedUUID := next(expanded, "create", renamed)["collectionUUID"]
	require.NotEqual(t, uuid, recreatedUUID)
	require.Equal(t, recreatedUUID, next(expanded, "insert", renamed)["collectionUUID"])

	require.Equal(t, to, next(plain, "rename", original)["to"])
	for _, operation := range []string{"insert", "update", "replace", "delete", "drop", "insert"} {
		require.NotContains(t, next(plain, operation, renamed), "collectionUUID")
	}
}

func TestAggregateDatabaseDropChangeStreams(t *testing.T) {
	t.Parallel()
	if !setup.IsMongoDB(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("database-drop change streams require SQLite, PostgreSQL, or MongoDB")
	}

	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 20*time.Second)
	defer cancel()
	items := env.Collection
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)

	streamOptions := func() *options.ChangeStreamOptions {
		return options.ChangeStream().SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond)
	}
	database, err := db.Watch(ctx, mongo.Pipeline{}, streamOptions())
	require.NoError(t, err)
	defer database.Close(ctx)
	require.NoError(t, db.Drop(ctx))
	_, err = items.InsertOne(ctx, bson.M{"_id": "existing"})
	require.NoError(t, err)
	collection, err := items.Watch(ctx, mongo.Pipeline{}, streamOptions())
	require.NoError(t, err)
	defer collection.Close(ctx)
	missing := db.Collection("created_after_database_drop")
	pending, err := missing.Watch(ctx, mongo.Pipeline{}, streamOptions())
	require.NoError(t, err)
	defer pending.Close(ctx)

	next := func(stream *mongo.ChangeStream, op string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event["operationType"])
		return event
	}
	exhausted := func(stream *mongo.ChangeStream) {
		t.Helper()
		require.False(t, stream.Next(ctx))
		require.NoError(t, stream.Err())
		require.Zero(t, stream.ID())
	}

	_, err = items.InsertOne(ctx, bson.M{"_id": "before drop"})
	require.NoError(t, err)
	require.Equal(t, bson.M{"_id": "existing"}, next(database, "insert")["documentKey"])
	next(database, "insert")
	next(collection, "insert")
	token := append(bson.Raw(nil), database.ResumeToken()...)
	require.NoError(t, db.Drop(ctx))

	collNS := bson.M{"db": db.Name(), "coll": items.Name()}
	require.Equal(t, collNS, next(collection, "drop")["ns"])
	require.NotContains(t, next(collection, "invalidate"), "ns")
	exhausted(collection)
	checkDatabaseDrop := func(stream *mongo.ChangeStream) bson.Raw {
		t.Helper()
		require.Equal(t, collNS, next(stream, "drop")["ns"])
		require.Equal(t, bson.M{"db": db.Name()}, next(stream, "dropDatabase")["ns"])
		require.NotContains(t, next(stream, "invalidate"), "ns")
		terminal := append(bson.Raw(nil), stream.ResumeToken()...)
		exhausted(stream)
		return terminal
	}
	terminal := checkDatabaseDrop(database)
	replay, err := db.Watch(ctx, mongo.Pipeline{}, streamOptions().SetResumeAfter(token))
	require.NoError(t, err)
	defer replay.Close(ctx)
	require.Equal(t, terminal, checkDatabaseDrop(replay))
	_, err = db.Watch(ctx, mongo.Pipeline{}, streamOptions().SetResumeAfter(terminal))
	var invalidToken mongo.CommandError
	require.ErrorAs(t, err, &invalidToken)
	require.EqualValues(t, 260, invalidToken.Code)
	require.Equal(t, "InvalidResumeToken", invalidToken.Name)
	require.Empty(t, invalidToken.Labels)

	names, err := db.Client().ListDatabaseNames(ctx, bson.M{"name": db.Name()})
	require.NoError(t, err)
	require.Empty(t, names)
	require.NoError(t, db.Drop(ctx))
	_, err = items.InsertOne(ctx, bson.M{"_id": "after recreation"})
	require.NoError(t, err)
	restarted, err := db.Watch(ctx, mongo.Pipeline{}, streamOptions().SetStartAfter(terminal))
	require.NoError(t, err)
	defer restarted.Close(ctx)
	require.Equal(t, bson.M{"_id": "after recreation"}, next(restarted, "insert")["documentKey"])

	_, err = missing.InsertOne(ctx, bson.M{"_id": "first document"})
	require.NoError(t, err)
	require.Equal(t, bson.M{"_id": "first document"}, next(pending, "insert")["documentKey"])
}

func TestAggregateDatabaseIndexLifecycle(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("database change streams require SQLite, PostgreSQL, or MongoDB")
	}

	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()

	collection := env.Collection
	db := collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "duplicate": 1},
		bson.M{"_id": 2, "duplicate": 1},
	})
	require.NoError(t, err)

	open := func(expanded bool, resume bson.Raw) *mongo.ChangeStream {
		t.Helper()
		opts := options.ChangeStream().SetShowExpandedEvents(expanded).SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond)
		if resume != nil {
			opts.SetResumeAfter(resume)
		}
		stream, err := db.Watch(ctx, mongo.Pipeline{bson.D{{"$match", bson.M{"ns.coll": collection.Name()}}}}, opts)
		require.NoError(t, err)
		return stream
	}
	indexEvent := func(stream *mongo.ChangeStream, op string, want ...string) []bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event struct {
			Operation   string                     `bson:"operationType"`
			Namespace   bson.M                     `bson:"ns"`
			UUID        primitive.Binary           `bson:"collectionUUID"`
			Description struct{ Indexes []bson.M } `bson:"operationDescription"`
		}
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event.Operation)
		require.Equal(t, bson.M{"db": db.Name(), "coll": collection.Name()}, event.Namespace)
		require.EqualValues(t, 4, event.UUID.Subtype)
		require.Len(t, event.UUID.Data, 16)
		var names []string
		for _, index := range event.Description.Indexes {
			names = append(names, index["name"].(string))
		}
		if len(want) > 0 {
			require.ElementsMatch(t, want, names)
		}
		return event.Description.Indexes
	}

	expanded, plain := open(true, nil), open(false, nil)
	defer expanded.Close(ctx)
	defer plain.Close(ctx)

	indexes := collection.Indexes()
	_, err = indexes.CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{"temporary", 1}}, Options: options.Index().SetName("temporary")},
		{Keys: bson.D{{"duplicate", 1}}, Options: options.Index().SetName("duplicate_unique").SetUnique(true)},
	})
	require.Error(t, err)

	models := []mongo.IndexModel{
		{Keys: bson.D{{"rank", -1}, {"name", 1}}, Options: options.Index().SetName("rank_name").SetHidden(true).SetCollation(&options.Collation{Locale: "en", Strength: 2})},
		{Keys: bson.D{{"enabled", 1}}, Options: options.Index().SetName("enabled")},
	}
	_, err = indexes.CreateMany(ctx, models)
	require.NoError(t, err)
	created := indexEvent(expanded, "createIndexes", "rank_name", "enabled")
	for _, index := range created {
		if index["name"] == "rank_name" {
			require.Equal(t, bson.M{"rank": int32(-1), "name": int32(1)}, index["key"])
			require.Equal(t, true, index["hidden"])
			require.Equal(t, "en", index["collation"].(bson.M)["locale"])
		}
	}
	_, err = indexes.CreateMany(ctx, models)
	require.NoError(t, err)

	token := append(bson.Raw(nil), expanded.ResumeToken()...)
	require.NoError(t, expanded.Close(ctx))
	_, err = indexes.DropAll(ctx)
	require.NoError(t, err)

	expanded = open(true, token)
	defer expanded.Close(ctx)
	first, second := indexEvent(expanded, "dropIndexes"), indexEvent(expanded, "dropIndexes")
	require.Len(t, first, 1)
	require.Len(t, second, 1)
	require.ElementsMatch(t, []any{"rank_name", "enabled"}, []any{first[0]["name"], second[0]["name"]})

	for _, index := range []bson.M{first[0], second[0]} {
		if index["name"] == "rank_name" {
			require.Equal(t, true, index["hidden"])
			require.Equal(t, "en", index["collation"].(bson.M)["locale"])
		}
	}

	_, err = collection.InsertOne(ctx, bson.M{"_id": 3})
	require.NoError(t, err)
	require.True(t, plain.Next(ctx), "change stream error: %v", plain.Err())
	var event bson.M
	require.NoError(t, plain.Decode(&event))
	require.Equal(t, "insert", event["operationType"])
}

func TestAggregateCollectionStreamInvalidation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("collection change streams require SQLite, PostgreSQL, or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 20*time.Second)
	defer cancel()
	db := env.Collection.Database()
	requireChangeStreamTopology(t, ctx, db)

	for _, operation := range []string{"drop", "rename"} {
		t.Run(operation, func(t *testing.T) {
			items := db.Collection("invalidate_" + operation)
			target := db.Collection(items.Name() + "_destination")
			_, err := items.InsertOne(ctx, bson.M{"_id": "existing"})
			require.NoError(t, err)

			open := func(opts *options.ChangeStreamOptions, pipeline mongo.Pipeline) *mongo.ChangeStream {
				t.Helper()
				stream, err := items.Watch(ctx, pipeline, opts.SetBatchSize(1).SetMaxAwaitTime(60*time.Millisecond))
				require.NoError(t, err)
				t.Cleanup(func() { _ = stream.Close(ctx) })
				return stream
			}
			next := func(stream *mongo.ChangeStream, op string) bson.M {
				t.Helper()
				require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
				var event bson.M
				require.NoError(t, stream.Decode(&event))
				require.Equal(t, op, event["operationType"])
				return event
			}
			live := open(options.ChangeStream(), mongo.Pipeline{})
			token := append(bson.Raw(nil), live.ResumeToken()...)
			require.NotEmpty(t, token)
			filtered := open(options.ChangeStream(), mongo.Pipeline{
				bson.D{{"$match", bson.M{"operationType": "insert"}}},
			})

			_, err = items.InsertOne(ctx, bson.M{"_id": "queued"})
			require.NoError(t, err)
			switch operation {
			case "drop":
				require.NoError(t, items.Drop(ctx))
			case "rename":
				cmd := bson.D{{"renameCollection", db.Name() + "." + items.Name()}, {"to", db.Name() + "." + target.Name()}}
				require.NoError(t, db.Client().Database("admin").RunCommand(ctx, cmd).Err())
				_, err = target.InsertOne(ctx, bson.M{"_id": "renamed collection"})
				require.NoError(t, err)
			}

			next(live, "insert")
			last := next(live, operation)
			require.Equal(t, bson.M{"db": db.Name(), "coll": items.Name()}, last["ns"])
			if operation == "rename" {
				require.Equal(t, bson.M{"db": db.Name(), "coll": target.Name()}, last["to"])
			}
			invalidate := next(live, "invalidate")
			require.NotContains(t, invalidate, "ns")
			terminal := append(bson.Raw(nil), live.ResumeToken()...)
			require.NotEmpty(t, terminal)
			require.False(t, live.Next(ctx))
			require.NoError(t, live.Err())
			require.Zero(t, live.ID())

			next(filtered, "insert")
			require.False(t, filtered.Next(ctx))
			require.NoError(t, filtered.Err())
			require.Zero(t, filtered.ID())

			replay := open(options.ChangeStream().SetResumeAfter(token), mongo.Pipeline{})
			next(replay, "insert")
			next(replay, operation)
			next(replay, "invalidate")
			require.False(t, replay.Next(ctx))
			require.NoError(t, replay.Err())
			require.Zero(t, replay.ID())
			_, err = items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(terminal))
			var invalidToken mongo.CommandError
			require.ErrorAs(t, err, &invalidToken)
			require.EqualValues(t, 260, invalidToken.Code)
			require.Equal(t, "InvalidResumeToken", invalidToken.Name)
			require.Empty(t, invalidToken.Labels)

			_, err = items.InsertOne(ctx, bson.M{"_id": "next incarnation"})
			require.NoError(t, err)
			restarted := open(options.ChangeStream().SetStartAfter(terminal), mongo.Pipeline{})
			first := next(restarted, "insert")
			require.Equal(t, bson.M{"_id": "next incarnation"}, first["documentKey"])
		})
	}
}

func TestAggregateCollectionStreamExpandedDDL(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("collection change streams require SQLite, PostgreSQL, or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	db := env.Collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	items := db.Collection("expanded_ddl")

	open := func(expanded bool) *mongo.ChangeStream {
		t.Helper()
		opts := options.ChangeStream().SetShowExpandedEvents(expanded).SetBatchSize(1).SetMaxAwaitTime(60 * time.Millisecond)
		stream, err := items.Watch(ctx, mongo.Pipeline{}, opts)
		require.NoError(t, err)
		t.Cleanup(func() { _ = stream.Close(ctx) })
		return stream
	}
	next := func(stream *mongo.ChangeStream, op string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event["operationType"])
		require.Equal(t, bson.M{"db": db.Name(), "coll": items.Name()}, event["ns"])
		return event
	}
	checkIndex := func(event bson.M, name string) {
		t.Helper()
		indexes := event["operationDescription"].(bson.M)["indexes"].(bson.A)
		require.Len(t, indexes, 1)
		require.Equal(t, name, indexes[0].(bson.M)["name"])
	}

	expanded, plain := open(true), open(false)
	require.NoError(t, db.CreateCollection(ctx, items.Name()))
	name, err := items.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"category", 1}}})
	require.NoError(t, err)
	_, err = items.InsertOne(ctx, bson.M{"_id": "first"})
	require.NoError(t, err)
	_, err = items.Indexes().DropOne(ctx, name)
	require.NoError(t, err)

	create := next(expanded, "create")
	require.Equal(t, "collection", create["nsType"])
	checkIndex(next(expanded, "createIndexes"), name)
	next(expanded, "insert")
	checkIndex(next(expanded, "dropIndexes"), name)
	next(plain, "insert")
	require.False(t, plain.TryNext(ctx))
	require.NoError(t, plain.Err())
}

func TestAggregateChangeStreamModifierExtremumDescription(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	_, err := c.InsertOne(ctx, bson.M{"_id": 1,
		"minObject": bson.D{{"a", 9}, {"old", 1}}, "maxObject": bson.D{{"a", 1}, {"old", 1}},
		"minArray": bson.A{1, 2, 3}, "maxArray": bson.A{1}, "slots": bson.A{1}, "empty": bson.A{},
		"padding": strings.Repeat("x", 1024),
	})
	require.NoError(t, err)
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true))
	require.NoError(t, err)
	token := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NoError(t, stream.Close(ctx))
	tests := []struct {
		update        bson.M
		updatedFields bson.M
	}{
		{
			bson.M{"$min": bson.M{"minObject": bson.D{{"a", 1}}, "minArray": bson.A{1, 2}}},
			bson.M{"minObject": bson.M{"a": int32(1)}, "minArray": bson.A{int32(1), int32(2)}},
		},
		{
			bson.M{"$max": bson.M{"maxObject": bson.D{{"a", 9}}, "maxArray": bson.A{1, 2}}},
			bson.M{"maxObject": bson.M{"a": int32(9)}, "maxArray": bson.A{int32(1), int32(2)}},
		},
		{
			bson.M{"$set": bson.M{"slots.3": "x", "slots.5": nil, "empty.2.y": "z"}},
			bson.M{"slots.3": "x", "slots.5": nil, "empty.2": bson.M{"y": "z"}},
		},
		{
			bson.M{"$inc": bson.M{"empty.4": 2}},
			bson.M{"empty.4": int32(2)},
		},
	}
	for _, tc := range tests {
		result, err := c.UpdateOne(ctx, bson.M{"_id": 1}, tc.update)
		require.NoError(t, err)
		require.EqualValues(t, 1, result.ModifiedCount)
	}
	stream, err = c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true).SetResumeAfter(token))
	require.NoError(t, err)
	defer stream.Close(ctx)
	for _, tc := range tests {
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "update", event["operationType"])
		desc := event["updateDescription"].(bson.M)
		require.Equal(t, tc.updatedFields, desc["updatedFields"])
		require.Empty(t, desc["removedFields"])
		require.Empty(t, desc["truncatedArrays"])
		require.Equal(t, bson.M{}, desc["disambiguatedPaths"])
	}
	var stored bson.M
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}).Decode(&stored))
	require.Equal(t, bson.A{int32(1), nil, nil, "x", nil, nil}, stored["slots"])
	require.Equal(t, bson.A{nil, nil, bson.M{"y": "z"}, nil, int32(2)}, stored["empty"])
}

func TestAggregateChangeStreamPipelineDocumentDescription(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	original := bson.D{{"a", int32(1)}, {"b", int32(2)}, {"c", int32(3)}, {"notes", strings.Repeat("x", 256)}}
	initial := bson.D{
		{"_id", 1}, {"data", original}, {"padding", strings.Repeat("x", 1024)},
		{"rows", bson.A{bson.D{{"keep", true}}, "scalar"}},
	}
	_, err := c.InsertOne(ctx, initial)
	require.NoError(t, err)
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true))
	require.NoError(t, err)
	defer stream.Close(ctx)
	filter := bson.M{"_id": 1}
	update := func(fields bson.D) int64 {
		t.Helper()
		result, err := c.UpdateOne(ctx, filter, mongo.Pipeline{bson.D{{"$set", fields}}})
		require.NoError(t, err)
		return result.ModifiedCount
	}
	require.EqualValues(t, 1, update(bson.D{{"createdParent.inner.x", "$$REMOVE"}}))
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var created bson.M
	require.NoError(t, stream.Decode(&created))
	require.Equal(t, "update", created["operationType"])
	change := created["updateDescription"].(bson.M)
	require.Equal(t, bson.M{"createdParent": bson.M{"inner": bson.M{}}}, change["updatedFields"])
	require.Empty(t, change["removedFields"])
	require.Zero(t, update(bson.D{{"createdParent.inner.x", "$$REMOVE"}}))

	require.Zero(t, update(bson.D{{"data", bson.D{{"b", 2}, {"a", 1}}}}))
	require.EqualValues(t, 1, update(bson.D{{"data", bson.D{
		{"a", 9}, {"originalA", "$data.a"}, {"b", "$$REMOVE"},
	}}}))
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var event bson.M
	require.NoError(t, stream.Decode(&event))
	require.Equal(t, "update", event["operationType"])
	description := event["updateDescription"].(bson.M)
	require.Equal(t, bson.M{"data.a": int32(9), "data.originalA": int32(1)}, description["updatedFields"])
	require.Equal(t, bson.A{"data.b"}, description["removedFields"])
	require.Empty(t, description["truncatedArrays"])

	require.EqualValues(t, 1, update(bson.D{
		{"data", bson.D{{"$literal", bson.D{{"replacement", 1}}}}},
		{"rows", bson.D{{"added", "$data.a"}}},
		{"new", bson.D{{"nested", bson.D{{"absent", "$missing"}}}}},
	}))
	var stored struct {
		Data bson.D
		Rows []bson.D
		New  bson.D
	}
	require.NoError(t, c.FindOne(ctx, filter).Decode(&stored))
	require.Equal(t, bson.D{{"replacement", int32(1)}}, stored.Data)
	require.Equal(t, []bson.D{{{"keep", true}, {"added", int32(9)}}, {{"added", int32(9)}}}, stored.Rows)
	require.Equal(t, bson.D{{"nested", bson.D{}}}, stored.New)
}

func TestAggregateChangeStreamPipelineCompactDelta(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	readings := make(bson.A, 24)
	for i := range readings {
		readings[i] = int32(i)
	}
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", "wide"}, {"profile", bson.D{{"a", 1}, {"b", 2}, {"c", 3}}}, {"readings", readings}, {"small", bson.A{1, 2}}, {"padding", strings.Repeat("x", 1024)}},
		bson.D{{"_id", "small"}, {"v", 1}},
	})
	require.NoError(t, err)
	initial, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true))
	require.NoError(t, err)
	token := append(bson.Raw(nil), initial.ResumeToken()...)
	require.NoError(t, initial.Close(ctx))

	shortened := append(bson.A(nil), readings[:23]...)
	shortened[1] = int32(-2)
	smallProfile := bson.D{{"c", 3}}
	for _, update := range []struct {
		id     string
		fields bson.D
	}{
		{"wide", bson.D{{"profile", bson.D{{"$literal", smallProfile}}}, {"readings", shortened}, {"small", bson.A{3, 4}}}},
		{"small", bson.D{{"v", 2}}},
	} {
		result, err := c.UpdateOne(ctx, bson.M{"_id": update.id}, mongo.Pipeline{bson.D{{"$set", update.fields}}})
		require.NoError(t, err)
		require.EqualValues(t, 1, result.ModifiedCount)
	}
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true).SetResumeAfter(token))
	require.NoError(t, err)
	defer stream.Close(ctx)
	next := func() bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		return event
	}
	wide := next()
	require.Equal(t, "update", wide["operationType"])
	require.Equal(t, bson.M{
		"profile": bson.M{"c": int32(3)}, "readings.1": int32(-2), "small": bson.A{int32(3), int32(4)},
	}, wide["updateDescription"].(bson.M)["updatedFields"])
	require.Empty(t, wide["updateDescription"].(bson.M)["removedFields"])
	require.Equal(t, bson.A{bson.M{"field": "readings", "newSize": int32(23)}}, wide["updateDescription"].(bson.M)["truncatedArrays"])
	small := next()
	require.Equal(t, "replace", small["operationType"])
	require.Equal(t, bson.M{"_id": "small", "v": int32(2)}, small["fullDocument"])
	require.NotContains(t, small, "updateDescription")
}

func TestAggregateChangeStreamPipelineNaN(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	filter := bson.M{"_id": 1}
	values := func(nan, zero float64) bson.A {
		return bson.A{bson.D{{"nan", nan}, {"zero", zero}, {"note", strings.Repeat("x", 256)}}}
	}
	originalNaN, otherNaN := math.NaN(), math.Float64frombits(0x7ff8000000000034)
	negativeZero := math.Copysign(0, -1)
	_, err := c.InsertOne(ctx, bson.M{
		"_id": 1, "values": values(originalNaN, 0), "marker": 0, "padding": strings.Repeat("x", 1024),
	})
	require.NoError(t, err)
	stream, err := c.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer stream.Close(ctx)
	apply := func(fields bson.M, modified int64) {
		t.Helper()
		result, err := c.UpdateOne(ctx, filter, mongo.Pipeline{bson.D{{"$set", fields}}})
		require.NoError(t, err)
		require.Equal(t, modified, result.ModifiedCount)
	}
	next := func() bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "update", event["operationType"])
		return event["updateDescription"].(bson.M)["updatedFields"].(bson.M)
	}

	apply(bson.M{"marker": 0}, 0)
	apply(bson.M{"values": values(originalNaN, 0)}, 0)
	apply(bson.M{"marker": 1}, 1)
	require.Equal(t, bson.M{"marker": int32(1)}, next())

	apply(bson.M{"values": values(otherNaN, 0)}, 1)
	changed := next()
	require.Len(t, changed, 1)
	require.Equal(t, math.Float64bits(otherNaN), math.Float64bits(changed["values.0.nan"].(float64)))
	apply(bson.M{"values": values(otherNaN, 0)}, 0)

	apply(bson.M{"values": values(otherNaN, negativeZero)}, 1)
	changed = next()
	require.Len(t, changed, 1)
	require.Equal(t, math.Float64bits(negativeZero), math.Float64bits(changed["values.0.zero"].(float64)))
	apply(bson.M{"values": values(otherNaN, negativeZero)}, 0)

	var stored struct {
		Values []struct {
			NaN  float64
			Zero float64
		}
	}
	require.NoError(t, c.FindOne(ctx, filter).Decode(&stored))
	require.Len(t, stored.Values, 1)
	require.Equal(t, math.Float64bits(otherNaN), math.Float64bits(stored.Values[0].NaN))
	require.Equal(t, math.Float64bits(negativeZero), math.Float64bits(stored.Values[0].Zero))

	result, err := c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"marker": 2}})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	require.Equal(t, bson.M{"marker": int32(2)}, next())
}

func TestAggregateChangeStreamFilteredPositionalUpdates(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	filter := bson.M{"_id": 1}
	rows := func(a, b int32) bson.A {
		return bson.A{bson.M{"id": int32(1), "score": a}, bson.M{"id": int32(2), "score": b}}
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "rows": rows(1, 2), "padding": strings.Repeat("x", 1024)})
	require.NoError(t, err)
	initial, err := c.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	token := append(bson.Raw(nil), initial.ResumeToken()...)
	require.NoError(t, initial.Close(ctx))

	_, err = c.UpdateOne(ctx, filter, bson.M{"$inc": bson.M{"rows.$[].score": 1}})
	require.NoError(t, err)
	opts := func(condition bson.M) *options.UpdateOptions {
		return options.Update().SetArrayFilters(options.ArrayFilters{Filters: []any{condition}})
	}
	_, err = c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"rows.$[r].score": 4}}, opts(bson.M{"r.id": 2}))
	require.NoError(t, err)
	_, err = c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"rows.$[r].score": 4}}, opts(bson.M{"r.id": bson.M{"$gte": 1}}))
	require.NoError(t, err)
	result, err := c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"rows.$[r].score": 5}}, opts(bson.M{"r.id": 9}))
	require.NoError(t, err)
	require.EqualValues(t, 1, result.MatchedCount)
	require.Zero(t, result.ModifiedCount)
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(token))
	require.NoError(t, err)
	defer stream.Close(ctx)
	for _, want := range []bson.M{
		{"rows": rows(2, 3)}, {"rows.1.score": int32(4)}, {"rows.0": bson.M{"id": int32(1), "score": int32(4)}},
	} {
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "update", event["operationType"])
		require.Equal(t, want, event["updateDescription"].(bson.M)["updatedFields"])
	}

	found := c.FindOneAndUpdate(ctx, filter, bson.M{"$inc": bson.M{"rows.$[r].score": 1}},
		options.FindOneAndUpdate().SetArrayFilters(options.ArrayFilters{Filters: []any{bson.M{"$or": bson.A{bson.M{"r.id": 1}, bson.M{"r.id": 2}}}}}).SetReturnDocument(options.After))
	var stored struct{ Rows []bson.M }
	require.NoError(t, found.Decode(&stored))
	require.Equal(t, []bson.M{rows(5, 5)[0].(bson.M), rows(5, 5)[1].(bson.M)}, stored.Rows)

	operator := bson.M{"$inc": bson.M{"rows.$[r].score": 1}}
	_, err = c.UpdateOne(ctx, filter, operator)
	require.Error(t, err)
	_, err = c.UpdateOne(ctx, filter, bson.M{"$inc": bson.M{"rows.$[].score": 1}}, opts(bson.M{"r.id": 2}))
	require.Error(t, err)
	_, err = c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"rows.$[].score": 8, "rows.$[r].score": 7}}, opts(bson.M{"r.id": 2}))
	require.Error(t, err)
	require.NoError(t, c.FindOne(ctx, filter).Decode(&stored))
	require.Equal(t, []bson.M{rows(5, 5)[0].(bson.M), rows(5, 5)[1].(bson.M)}, stored.Rows)

	inserted, err := c.UpdateOne(ctx, bson.M{"_id": 2, "numbers": bson.A{4, 5}}, bson.M{"$inc": bson.M{"numbers.$[r]": 1}},
		opts(bson.M{"r": bson.M{"$gt": 4}}).SetUpsert(true))
	require.NoError(t, err)
	require.EqualValues(t, 1, inserted.UpsertedCount)
	var upserted struct{ Numbers bson.A }
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 2}).Decode(&upserted))
	require.Equal(t, bson.A{int32(4), int32(6)}, upserted.Numbers)
	_, err = c.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$inc": bson.M{"numbers.$[]": 1}}, options.Update().SetUpsert(true))
	require.Error(t, err)

	_, err = c.InsertOne(ctx, bson.M{"_id": 4, "groups": bson.A{
		bson.M{"scores": bson.A{1, 3}}, bson.M{"scores": bson.A{3, 5}},
	}})
	require.NoError(t, err)
	_, err = c.UpdateOne(ctx, bson.M{"_id": 4}, bson.M{"$inc": bson.M{"groups.$[].scores.$[score]": 2}},
		options.Update().SetArrayFilters(options.ArrayFilters{Filters: []any{bson.M{"score": bson.M{"$gte": 3}}}}))
	require.NoError(t, err)
	var nested struct{ Groups []struct{ Scores []int32 } }
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 4}).Decode(&nested))
	require.Len(t, nested.Groups, 2)
	require.Equal(t, []int32{1, 5}, nested.Groups[0].Scores)
	require.Equal(t, []int32{5, 7}, nested.Groups[1].Scores)

	_, err = c.UpdateOne(ctx, filter, mongo.Pipeline{bson.D{{"$set", bson.M{"invalid": true}}}}, opts(bson.M{"r.id": 1}))
	require.Error(t, err)
}

func TestAggregateChangeStreamPositionalUpsertEquality(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream insert events require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	initial, err := c.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	token := append(bson.Raw(nil), initial.ResumeToken()...)
	require.NoError(t, initial.Close(ctx))

	all := bson.M{"$inc": bson.M{"numbers.$[]": 1}}
	for _, tc := range []struct {
		filter bson.D
		update bson.M
		code   int
	}{
		{bson.D{{"_id", 1}}, bson.M{"$setOnInsert": bson.M{"numbers.$[]": 10}}, 2},
		{bson.D{{"$and", bson.A{bson.M{"_id": 3}, bson.M{"numbers": bson.A{1, 2}}, bson.M{"numbers": bson.A{3, 4}}}}}, all, 54},
		{bson.D{{"$and", bson.A{bson.M{"_id": 4}, bson.M{"numbers": bson.A{1, 2}}, bson.M{"numbers": bson.A{1, 2}}}}}, all, 54},
		{bson.D{{"_id", 6}, {"numbers", bson.A{1, 2}}, {"numbers.0", 1}}, all, 54},
		{bson.D{{"_id", 7}, {"$or", bson.A{bson.M{"numbers": bson.A{1, 2}}, bson.M{"numbers": bson.A{2, 3}}}}}, all, 2},
	} {
		_, err := c.UpdateOne(ctx, tc.filter, tc.update, options.Update().SetUpsert(true))
		var writeErr mongo.WriteException
		require.ErrorAs(t, err, &writeErr)
		require.Len(t, writeErr.WriteErrors, 1)
		require.Equal(t, tc.code, writeErr.WriteErrors[0].Code)
	}

	first := bson.M{"$and": bson.A{bson.M{"_id": 2}, bson.M{"$and": bson.A{
		bson.M{"numbers": bson.M{"$eq": bson.A{1, 2}}}, bson.M{"state": "new"},
	}}}}
	second := bson.M{"_id": 5, "numbers": bson.M{"$eq": bson.A{1, 2}, "$exists": true}}
	for _, filter := range []bson.M{first, second} {
		result, err := c.UpdateOne(ctx, filter, all, options.Update().SetUpsert(true))
		require.NoError(t, err)
		require.EqualValues(t, 1, result.UpsertedCount)
	}
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(token))
	require.NoError(t, err)
	defer stream.Close(ctx)
	for _, want := range []bson.M{
		{"_id": int32(2), "numbers": bson.A{int32(2), int32(3)}, "state": "new"},
		{"_id": int32(5), "numbers": bson.A{int32(2), int32(3)}},
	} {
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "insert", event["operationType"])
		require.Equal(t, want, event["fullDocument"])
	}
}

func TestAggregateChangeStreamCrossArrayPositionalUpdate(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("change stream update descriptions require a supported change journal or MongoDB")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 15*time.Second)
	defer cancel()
	c := env.Collection
	requireChangeStreamTopology(t, ctx, c.Database())
	filter := bson.M{"_id": 1, "selector": 30}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "selector": bson.A{10, 20, 30}, "target": bson.A{bson.M{"score": 1}}, "padding": strings.Repeat("x", 1024)})
	require.NoError(t, err)
	initial, err := c.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	token := append(bson.Raw(nil), initial.ResumeToken()...)
	require.NoError(t, initial.Close(ctx))

	_, err = c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"target.$.score": 9}})
	require.NoError(t, err)
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(token))
	require.NoError(t, err)
	defer stream.Close(ctx)
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var event bson.M
	require.NoError(t, stream.Decode(&event))
	require.Equal(t, "update", event["operationType"])
	require.Equal(t, bson.M{"target.2": bson.M{"score": int32(9)}}, event["updateDescription"].(bson.M)["updatedFields"])
	var stored bson.M
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}).Decode(&stored))
	require.Equal(t, bson.A{bson.M{"score": int32(1)}, nil, bson.M{"score": int32(9)}}, stored["target"])
}

func TestAggregateChangeStreamRenameDropTarget(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite or PostgreSQL rename with dropTarget")
	}
	ctx, source := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := source.Database()
	target := db.Collection("replacement")
	_, err := source.InsertOne(ctx, bson.D{{"_id", "source"}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", "target"}})
	require.NoError(t, err)

	open := func(coll *mongo.Collection, opts *options.ChangeStreamOptions) *mongo.ChangeStream {
		t.Helper()
		stream, err := coll.Watch(ctx, mongo.Pipeline{}, opts.SetBatchSize(1).SetMaxAwaitTime(60*time.Millisecond))
		require.NoError(t, err)
		t.Cleanup(func() { _ = stream.Close(ctx) })
		return stream
	}
	next := func(stream *mongo.ChangeStream, op string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event["operationType"])
		return event
	}
	sourceWatch := open(source, options.ChangeStream())
	targetWatch := open(target, options.ChangeStream())
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + source.Name()},
		{"to", db.Name() + "." + target.Name()},
		{"dropTarget", true},
	}).Err())

	next(sourceWatch, "rename")
	next(sourceWatch, "invalidate")
	targetRename := next(targetWatch, "rename")
	require.Equal(t, bson.M{"db": db.Name(), "coll": source.Name()}, targetRename["ns"])
	require.Equal(t, bson.M{"db": db.Name(), "coll": target.Name()}, targetRename["to"])
	next(targetWatch, "invalidate")
	token := append(bson.Raw(nil), targetWatch.ResumeToken()...)
	restarted := open(target, options.ChangeStream().SetStartAfter(token))
	_, err = target.InsertOne(ctx, bson.D{{"_id", "after"}})
	require.NoError(t, err)
	require.Equal(t, bson.M{"_id": "after"}, next(restarted, "insert")["fullDocument"])
}

func TestAggregateChangeStreamRenameIntoAbsentTarget(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite or PostgreSQL collection change streams")
	}
	ctx, source := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := source.Database()
	target := db.Collection("replacement")
	_, err := source.InsertOne(ctx, bson.D{{"_id", "source"}})
	require.NoError(t, err)

	open := func(coll *mongo.Collection, opts *options.ChangeStreamOptions) *mongo.ChangeStream {
		t.Helper()
		stream, err := coll.Watch(ctx, mongo.Pipeline{}, opts.SetShowExpandedEvents(true).SetBatchSize(1).SetMaxAwaitTime(60*time.Millisecond))
		require.NoError(t, err)
		t.Cleanup(func() { _ = stream.Close(ctx) })
		return stream
	}
	next := func(stream *mongo.ChangeStream, op string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event["operationType"])
		return event
	}
	sourceWatch := open(source, options.ChangeStream())
	targetWatch := open(target, options.ChangeStream())
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + source.Name()},
		{"to", db.Name() + "." + target.Name()},
	}).Err())

	next(sourceWatch, "rename")
	next(sourceWatch, "invalidate")
	targetRename := next(targetWatch, "rename")
	require.Equal(t, bson.M{"db": db.Name(), "coll": source.Name()}, targetRename["ns"])
	require.Equal(t, bson.M{"db": db.Name(), "coll": target.Name()}, targetRename["to"])
	next(targetWatch, "invalidate")
	token := append(bson.Raw(nil), targetWatch.ResumeToken()...)
	restarted := open(target, options.ChangeStream().SetStartAfter(token))
	_, err = target.InsertOne(ctx, bson.D{{"_id", "after"}})
	require.NoError(t, err)
	insert := next(restarted, "insert")
	require.Equal(t, bson.M{"_id": "after"}, insert["fullDocument"])
	require.NotNil(t, targetRename["collectionUUID"])
	require.Equal(t, targetRename["collectionUUID"], insert["collectionUUID"])
}

func TestAggregateChangeStreamRenameDropTargetExpanded(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires change streams and rename with dropTarget")
	}
	ctx, source := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := source.Database()
	target := db.Collection("replacement")

	stream, err := db.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true).SetBatchSize(1))
	require.NoError(t, err)
	defer stream.Close(ctx)
	next := func(op string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event["operationType"])
		return event
	}

	require.NoError(t, db.CreateCollection(ctx, source.Name()))
	sourceUUID := next("create")["collectionUUID"]
	require.NotNil(t, sourceUUID)
	require.NoError(t, db.CreateCollection(ctx, target.Name()))
	targetUUID := next("create")["collectionUUID"]
	require.NotNil(t, targetUUID)
	require.NotEqual(t, sourceUUID, targetUUID)

	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + source.Name()},
		{"to", db.Name() + "." + target.Name()},
		{"dropTarget", true},
	}).Err())
	_, err = target.InsertOne(ctx, bson.D{{"_id", "after"}})
	require.NoError(t, err)

	event := next("rename")
	to := bson.M{"db": db.Name(), "coll": target.Name()}
	require.Equal(t, sourceUUID, event["collectionUUID"])
	require.Equal(t, to, event["to"])
	description := event["operationDescription"].(bson.M)
	require.Equal(t, to, description["to"])
	require.Equal(t, targetUUID, description["dropTarget"])
	require.Equal(t, to, next("insert")["ns"])
}

func TestAggregateChangeStreamScopeOptions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	admin := db.Client().Database("admin")
	open := func(db *mongo.Database, target, cluster any) (*mongo.Cursor, error) {
		t.Helper()
		return db.RunCommandCursor(ctx, bson.D{
			{"aggregate", target},
			{"pipeline", mongo.Pipeline{{{"$changeStream", bson.D{{"allChangesForCluster", cluster}}}}}},
			{"cursor", bson.D{}},
		})
	}
	for _, target := range []any{items.Name(), int32(1)} {
		cursor, err := open(db, target, false)
		require.NoError(t, err)
		require.NotZero(t, cursor.ID())
		require.NoError(t, cursor.Close(ctx))

		_, err = open(db, target, true)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 72, commandErr.Code)
	}
	for _, tc := range []struct {
		db      *mongo.Database
		target  any
		cluster any
		code    int32
	}{
		{admin, items.Name(), true, 72},
		{admin, int32(1), false, 73},
		{db, "system.views", false, 73},
		{db, items.Name(), "false", 14},
	} {
		_, err := open(tc.db, tc.target, tc.cluster)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, tc.code, commandErr.Code, "%v", err)
	}
}

func TestAggregateChangeStreamUpdateLookupAfterRename(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	key := bson.M{"_id": "item"}
	_, err := items.InsertOne(ctx, key)
	require.NoError(t, err)
	stream, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetFullDocument(options.UpdateLookup).SetBatchSize(1))
	require.NoError(t, err)
	defer stream.Close(ctx)

	for _, value := range []int{1, 2} {
		_, err = items.UpdateOne(ctx, key, bson.M{"$set": bson.M{"value": value}})
		require.NoError(t, err)
	}
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + items.Name()},
		{"to", db.Name() + ".renamed"},
	}).Err())

	next := func(operation string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, operation, event["operationType"])
		return event
	}
	absent := next("update")
	require.Contains(t, absent, "fullDocument")
	require.Nil(t, absent["fullDocument"])

	_, err = items.InsertOne(ctx, bson.M{"_id": "item", "value": "new collection"})
	require.NoError(t, err)
	require.Equal(t, bson.M{"_id": "item", "value": "new collection"}, next("update")["fullDocument"])
	next("rename")
	next("invalidate")
}

func TestAggregateChangeStreamPipelineStages(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	requireChangeStreamTopology(t, ctx, items.Database())

	change := bson.D{{"$changeStream", bson.D{}}}
	match := bson.D{{"$match", bson.D{}}}
	for _, pipeline := range []mongo.Pipeline{{match, change}, {change, change}} {
		_, err := items.Aggregate(ctx, pipeline)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 40602, commandErr.Code, "%v", err)
	}

	redaction := bson.D{{"$cond", bson.A{
		bson.D{{"$eq", bson.A{"$private", true}}}, "$$PRUNE", "$$DESCEND",
	}}}
	stream, err := items.Watch(ctx, mongo.Pipeline{{{"$redact", redaction}}}, options.ChangeStream().SetBatchSize(1))
	require.NoError(t, err)
	defer stream.Close(ctx)
	_, err = items.InsertOne(ctx, bson.M{
		"_id": "redacted", "public": bson.M{"value": "visible"}, "secret": bson.M{"private": true},
	})
	require.NoError(t, err)
	require.True(t, stream.Next(ctx), "change stream error: %v", stream.Err())
	var event bson.M
	require.NoError(t, stream.Decode(&event))
	require.Equal(t, "insert", event["operationType"])
	require.Equal(t, bson.M{"_id": "redacted", "public": bson.M{"value": "visible"}}, event["fullDocument"])
	require.NotEmpty(t, stream.ResumeToken())
}

func TestAggregateChangeStreamSplitStageValidation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	requireChangeStreamTopology(t, ctx, items.Database())

	change := bson.D{{"$changeStream", bson.D{}}}
	match := bson.D{{"$match", bson.D{}}}
	split := bson.D{{"$changeStreamSplitLargeEvent", bson.D{}}}
	for _, tc := range []struct {
		name     string
		pipeline mongo.Pipeline
		code     int32
		codeName string
	}{
		{"without stream", mongo.Pipeline{split}, 20, "IllegalOperation"},
		{"before final", mongo.Pipeline{change, split, match}, 7182802, "Location7182802"},
		{"repeated", mongo.Pipeline{change, split, split}, 7182802, "Location7182802"},
		{"nonempty", mongo.Pipeline{change, bson.D{{"$changeStreamSplitLargeEvent", bson.D{{"limit", 1}}}}}, 7182800, "Location7182800"},
		{"wrong type", mongo.Pipeline{change, bson.D{{"$changeStreamSplitLargeEvent", true}}}, 7182800, "Location7182800"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := items.Aggregate(ctx, tc.pipeline)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code, "%v", err)
			require.Equal(t, tc.codeName, commandErr.Name)
		})
	}
}

func TestAggregateChangeStreamModifiedResumeToken(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	requireChangeStreamTopology(t, ctx, items.Database())

	for _, tc := range []struct {
		name  string
		stage bson.D
	}{
		{"removed", bson.D{{"$unset", "_id"}}},
		{"replaced", bson.D{{"$set", bson.D{{"_id", bson.D{{"_data", "replacement"}}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := items.Watch(ctx, mongo.Pipeline{tc.stage})
			require.NoError(t, err)
			defer stream.Close(ctx)
			_, err = items.InsertOne(ctx, bson.M{"_id": tc.name})
			require.NoError(t, err)
			require.False(t, stream.Next(ctx))
			var commandErr mongo.CommandError
			require.ErrorAs(t, stream.Err(), &commandErr)
			require.EqualValues(t, 280, commandErr.Code, "%+v labels=%v", commandErr, commandErr.Labels)
			require.Equal(t, "ChangeStreamFatalError", commandErr.Name)
			require.Equal(t, []string{"NonResumableChangeStreamError"}, commandErr.Labels)
		})
	}
}

func TestAggregateChangeStreamMalformedResumeToken(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	requireChangeStreamTopology(t, ctx, items.Database())

	for _, tc := range []struct {
		name     string
		token    bson.D
		code     int32
		codeName string
	}{
		{"missing data", bson.D{}, 40647, "Location40647"},
		{"wrong type", bson.D{{"_data", 1}}, 40647, "Location40647"},
		{"null", bson.D{{"_data", nil}}, 40647, "Location40647"},
		{"empty string", bson.D{{"_data", ""}}, 40649, "Location40649"},
		{"nonhex string", bson.D{{"_data", "invalid"}}, 9, "FailedToParse"},
		{"empty binary", bson.D{{"_data", primitive.Binary{}}}, 40647, "Location40647"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(tc.token))
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Equal(t, tc.codeName, commandErr.Name)
			require.Empty(t, commandErr.Labels)
		})
	}
}

func TestAggregateChangeStreamRetainedHistoryBoundary(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires a local change journal with a bounded event count")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	open := func(opts *options.ChangeStreamOptions) *mongo.ChangeStream {
		t.Helper()
		stream, err := items.Watch(ctx, mongo.Pipeline{}, opts.SetBatchSize(1))
		require.NoError(t, err)
		t.Cleanup(func() { _ = stream.Close(context.Background()) })
		return stream
	}
	live := open(options.ChangeStream())
	boundary := open(options.ChangeStream())
	_, err := items.InsertMany(ctx, []any{bson.M{"_id": -2}, bson.M{"_id": -1}})
	require.NoError(t, err)
	require.True(t, live.Next(ctx), "%v", live.Err())
	staleToken := append(bson.Raw(nil), live.ResumeToken()...)
	for range 2 {
		require.True(t, boundary.Next(ctx), "%v", boundary.Err())
	}
	boundaryToken := append(bson.Raw(nil), boundary.ResumeToken()...)

	batch := make([]any, 250)
	for first := 0; first < 10000; first += len(batch) {
		for i := range batch {
			batch[i] = bson.M{"_id": first + i}
		}
		_, err = items.InsertMany(ctx, batch)
		require.NoError(t, err)
	}

	checkHistoryLost := func(err error) {
		t.Helper()
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 286, commandErr.Code)
		require.Equal(t, "ChangeStreamHistoryLost", commandErr.Name)
		require.Equal(t, []string{"NonResumableChangeStreamError"}, commandErr.Labels)
	}
	_, err = items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(staleToken))
	checkHistoryLost(err)
	require.False(t, live.Next(ctx))
	checkHistoryLost(live.Err())

	resumed := open(options.ChangeStream().SetResumeAfter(boundaryToken))
	require.True(t, resumed.Next(ctx), "%v", resumed.Err())
	var event struct {
		DocumentKey bson.M `bson:"documentKey"`
	}
	require.NoError(t, resumed.Decode(&event))
	require.Equal(t, bson.M{"_id": int32(0)}, event.DocumentKey)
}

func TestAggregateChangeStreamImageOptionValidation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	for _, tc := range []struct {
		name    string
		command bson.D
		code    int32
	}{
		{"create scalar", bson.D{{"create", "images"}, {"changeStreamPreAndPostImages", true}}, 14},
		{"create missing enabled", bson.D{{"create", "images"}, {"changeStreamPreAndPostImages", bson.D{}}}, 40414},
		{"create wrong enabled type", bson.D{{"create", "images"}, {"changeStreamPreAndPostImages", bson.D{{"enabled", "true"}}}}, 14},
		{"create unknown field", bson.D{{"create", "images"}, {"changeStreamPreAndPostImages", bson.D{{"enabled", true}, {"unknown", true}}}}, 40415},
		{"create null", bson.D{{"create", "images_null"}, {"changeStreamPreAndPostImages", nil}}, 0},
		{"create enabled", bson.D{{"create", "images_enabled"}, {"changeStreamPreAndPostImages", bson.D{{"enabled", true}}}}, 0},
		{"create disabled", bson.D{{"create", "images_disabled"}, {"changeStreamPreAndPostImages", bson.D{{"enabled", false}}}}, 0},
		{"create null enabled", bson.D{{"create", "images"}, {"changeStreamPreAndPostImages", bson.D{{"enabled", nil}}}}, 40414},
		{"time series null", bson.D{{"create", "images_ts_null"}, {"timeseries", bson.D{{"timeField", "when"}}}, {"changeStreamPreAndPostImages", nil}}, 0},
		{"time series enabled", bson.D{{"create", "images_ts_enabled"}, {"timeseries", bson.D{{"timeField", "when"}}}, {"changeStreamPreAndPostImages", bson.D{{"enabled", true}}}}, 72},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "time series null" && setup.IsPostgreSQL(t) {
				t.Skip("time-series creation requires SQLite or MongoDB")
			}
			err := db.RunCommand(ctx, tc.command).Err()
			if tc.code == 0 {
				require.NoError(t, err)
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code, "%v", commandErr)
		})
	}
}

func TestAggregateChangeStreamImageCollectionOptions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{"enabled", true},
		{"disabled", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := mongo.Pipeline{{{"$match", bson.M{"operationType": "create", "ns.coll": tc.name}}}}
			opts := options.ChangeStream().SetShowExpandedEvents(true)
			watch, err := db.Watch(ctx, pipeline, opts)
			require.NoError(t, err)
			defer watch.Close(ctx)
			collection, err := db.Collection(tc.name).Watch(ctx, pipeline, opts)
			require.NoError(t, err)
			defer collection.Close(ctx)
			settings := bson.M{"enabled": tc.enabled}
			require.NoError(t, db.RunCommand(ctx, bson.D{
				{"create", tc.name}, {"changeStreamPreAndPostImages", settings},
			}).Err())
			for _, stream := range []*mongo.ChangeStream{watch, collection} {
				require.True(t, stream.Next(ctx), "%v", stream.Err())
				var event bson.M
				require.NoError(t, stream.Decode(&event))
				description := event["operationDescription"].(bson.M)
				if tc.enabled {
					require.Equal(t, settings, description["changeStreamPreAndPostImages"], "%v", description)
				} else {
					require.NotContains(t, description, "changeStreamPreAndPostImages")
				}
			}
			read := func(name string) bson.M {
				t.Helper()
				specs, err := db.ListCollectionSpecifications(ctx, bson.M{"name": name})
				require.NoError(t, err)
				require.Len(t, specs, 1)
				var opts bson.M
				require.NoError(t, bson.Unmarshal(specs[0].Options, &opts))
				return opts
			}
			check := func(name string) {
				t.Helper()
				opts := read(name)
				if tc.enabled {
					require.Equal(t, settings, opts["changeStreamPreAndPostImages"])
				} else {
					require.NotContains(t, opts, "changeStreamPreAndPostImages")
				}
			}
			check(tc.name)
			target := tc.name + "_renamed"
			require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
				{"renameCollection", db.Name() + "." + tc.name},
				{"to", db.Name() + "." + target},
			}).Err())
			check(target)
		})
	}
}

func TestAggregateChangeStreamDisabledImages(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires write-time collection image settings")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	items = db.Collection("disabled_images")
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", items.Name()},
		{"changeStreamPreAndPostImages", bson.D{{"enabled", false}}},
	}).Err())
	_, err := items.InsertOne(ctx, bson.M{"_id": "item", "v": 0})
	require.NoError(t, err)

	pipeline := mongo.Pipeline{{{"$match", bson.M{"operationType": "update"}}}}
	available, err := items.Watch(ctx, pipeline, options.ChangeStream().
		SetFullDocument(options.WhenAvailable).SetFullDocumentBeforeChange(options.WhenAvailable))
	require.NoError(t, err)
	defer available.Close(ctx)
	database, err := db.Watch(ctx, pipeline, options.ChangeStream().
		SetFullDocument(options.WhenAvailable).SetFullDocumentBeforeChange(options.WhenAvailable))
	require.NoError(t, err)
	defer database.Close(ctx)

	for _, tc := range []struct {
		name string
		opts *options.ChangeStreamOptions
	}{
		{"pre-image", options.ChangeStream().SetFullDocumentBeforeChange(options.Required)},
		{"post-image", options.ChangeStream().SetFullDocument(options.Required)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := items.Watch(ctx, pipeline, tc.opts)
			require.NoError(t, err)
			defer stream.Close(ctx)
			_, err = items.UpdateOne(ctx, bson.M{"_id": "item"}, bson.M{"$inc": bson.M{"v": 1}})
			require.NoError(t, err)
			require.False(t, stream.Next(ctx))
			var commandErr mongo.CommandError
			require.ErrorAs(t, stream.Err(), &commandErr)
			require.EqualValues(t, 47, commandErr.Code, "%v", commandErr)
			require.Equal(t, "NoMatchingDocument", commandErr.Name)
		})
	}

	for _, stream := range []*mongo.ChangeStream{available, database} {
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Contains(t, event, "fullDocument")
		require.Nil(t, event["fullDocument"])
		require.Contains(t, event, "fullDocumentBeforeChange")
		require.Nil(t, event["fullDocumentBeforeChange"])
		require.Equal(t, bson.M{"v": int32(1)}, event["updateDescription"].(bson.M)["updatedFields"])
	}
}

func TestAggregateChangeStreamToggleImages(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires change stream image settings")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	items = db.Collection("toggle_images")
	_, err := items.InsertOne(ctx, bson.M{"_id": "item", "v": 0})
	require.NoError(t, err)
	pipeline := mongo.Pipeline{{{"$match", bson.M{"operationType": "update"}}}}
	opts := options.ChangeStream().SetFullDocument(options.WhenAvailable).SetFullDocumentBeforeChange(options.WhenAvailable)
	collection, err := items.Watch(ctx, pipeline, opts)
	require.NoError(t, err)
	defer collection.Close(ctx)
	database, err := db.Watch(ctx, pipeline, opts)
	require.NoError(t, err)
	defer database.Close(ctx)

	toggle := func(name string, enabled bool) error {
		return db.RunCommand(ctx, bson.D{
			{"collMod", name},
			{"changeStreamPreAndPostImages", bson.D{{"enabled", enabled}}},
		}).Err()
	}
	var commandErr mongo.CommandError
	require.ErrorAs(t, toggle("missing_images", true), &commandErr)
	require.EqualValues(t, 26, commandErr.Code)
	for i, enabled := range []bool{false, true, false} {
		if i != 0 {
			require.NoError(t, toggle(items.Name(), enabled))
		}
		specs, err := db.ListCollectionSpecifications(ctx, bson.M{"name": items.Name()})
		require.NoError(t, err)
		require.Len(t, specs, 1)
		var options bson.M
		require.NoError(t, bson.Unmarshal(specs[0].Options, &options))
		if enabled {
			require.Equal(t, bson.M{"enabled": true}, options["changeStreamPreAndPostImages"])
		} else {
			require.NotContains(t, options, "changeStreamPreAndPostImages")
		}
		_, err = items.UpdateOne(ctx, bson.M{"_id": "item"}, bson.M{"$inc": bson.M{"v": 1}})
		require.NoError(t, err)
	}
	for _, stream := range []*mongo.ChangeStream{collection, database} {
		for _, v := range []int32{1, 2, 3} {
			require.True(t, stream.Next(ctx), "%v", stream.Err())
			var event bson.M
			require.NoError(t, stream.Decode(&event))
			require.Contains(t, event, "fullDocument")
			require.Contains(t, event, "fullDocumentBeforeChange")
			if v == 2 {
				require.Equal(t, bson.M{"_id": "item", "v": int32(1)}, event["fullDocumentBeforeChange"])
				require.Equal(t, bson.M{"_id": "item", "v": int32(2)}, event["fullDocument"])
			} else {
				require.Nil(t, event["fullDocumentBeforeChange"])
				require.Nil(t, event["fullDocument"])
			}
		}
	}
}

func TestAggregateChangeStreamModifyImages(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change stream image settings")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	items = db.Collection("modify_images")
	require.NoError(t, db.CreateCollection(ctx, items.Name()))
	opts := options.ChangeStream().SetShowExpandedEvents(true).SetBatchSize(1)
	collection, err := items.Watch(ctx, mongo.Pipeline{}, opts)
	require.NoError(t, err)
	defer collection.Close(ctx)
	database, err := db.Watch(ctx, mongo.Pipeline{}, opts)
	require.NoError(t, err)
	defer database.Close(ctx)
	plain, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetBatchSize(1))
	require.NoError(t, err)
	defer plain.Close(ctx)

	for _, enabled := range []bool{true, true, false} {
		require.NoError(t, db.RunCommand(ctx, bson.D{
			{"collMod", items.Name()},
			{"changeStreamPreAndPostImages", bson.D{{"enabled", enabled}}},
		}).Err())
	}
	_, err = items.InsertOne(ctx, bson.M{"_id": "after"})
	require.NoError(t, err)
	for _, stream := range []*mongo.ChangeStream{collection, database} {
		for _, enabled := range []bool{true, true, false} {
			require.True(t, stream.Next(ctx), "%v", stream.Err())
			var event bson.M
			require.NoError(t, stream.Decode(&event))
			require.Equal(t, "modify", event["operationType"], "%v", event)
			require.Equal(t, bson.M{"db": db.Name(), "coll": items.Name()}, event["ns"])
			require.Equal(t, bson.M{"changeStreamPreAndPostImages": bson.M{"enabled": enabled}}, event["operationDescription"], "%v", event)
			uuid, ok := event["collectionUUID"].(primitive.Binary)
			require.True(t, ok)
			require.EqualValues(t, 4, uuid.Subtype)
			require.Len(t, uuid.Data, 16)
		}
	}
	require.True(t, plain.Next(ctx), "%v", plain.Err())
	var event bson.M
	require.NoError(t, plain.Decode(&event))
	require.Equal(t, "insert", event["operationType"])
}

func TestAggregateChangeStreamRequiredImagesWithFilter(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires change stream image settings")
	}
	ctx, items := setup.Setup(t)
	requireChangeStreamTopology(t, ctx, items.Database())
	var id any = "ignored"
	_, err := items.InsertOne(ctx, bson.M{"_id": id, "v": 0})
	require.NoError(t, err)

	check := func(name string, filter bson.D, skip bool, prefix mongo.Pipeline, expanded bool) {
		t.Run(name, func(t *testing.T) {
			// Each stream polls independently. Earlier filters must not consume
			// the deadline of later cases when the suite runs under load.
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()

			pipeline := append(prefix, bson.D{{"$match", filter}})
			stream, err := items.Watch(ctx, pipeline, options.ChangeStream().
				SetShowExpandedEvents(expanded).SetMaxAwaitTime(60*time.Millisecond).SetFullDocument(options.Required).SetFullDocumentBeforeChange(options.Required))
			require.NoError(t, err)
			defer stream.Close(ctx)
			_, err = items.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$inc": bson.M{"v": 1}})
			require.NoError(t, err)
			for range 6 {
				require.False(t, stream.TryNext(ctx))
				if stream.Err() != nil {
					break
				}
			}
			if skip {
				require.NoError(t, stream.Err())
				require.NotZero(t, stream.ID())
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, stream.Err(), &commandErr)
			require.EqualValues(t, 47, commandErr.Code)
		})
	}

	// FerretDB follows MongoDB 8 for these optimizer decisions.
	// Run the same pipelines on MongoDB 9 with its observed expectations.
	mongo9 := false
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, items.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		require.NotEmpty(t, build.VersionArray)
		mongo9 = build.VersionArray[0] >= 9
	}

	redactStage := bson.D{{"$redact", "$$KEEP"}}
	kindStage := bson.D{{"$project", bson.M{"kind": "$$ROOT.operationType"}}}
	repeatedRedaction := mongo.Pipeline{redactStage, kindStage, redactStage}
	check("dotted output between redactions", bson.D{{"sub.kind", "insert"}}, !mongo9, mongo.Pipeline{
		redactStage, {{"$project", bson.M{"sub.kind": "$$ROOT.operationType"}}}, redactStage,
	}, false)
	for _, source := range []string{"$ns.db", "$$ROOT.ns.db", "$$CURRENT.ns.coll", "$documentKey._id", "$updateDescription.updatedFields.v"} {
		check("dotted input "+source, bson.D{{"kind", "never"}}, mongo9, mongo.Pipeline{
			{{"$project", bson.M{"kind": source}}},
		}, false)
	}
	check("dotted expression input", bson.D{{"$expr", bson.M{"$eq": bson.A{"$kind", "never"}}}}, mongo9, mongo.Pipeline{
		{{"$project", bson.M{"kind": "$ns.db"}}},
	}, false)
	check("update description child", bson.D{{"info.updatedFields.v", -1}}, true, mongo.Pipeline{
		{{"$project", bson.M{"info": "$updateDescription"}}},
	}, false)
	check("redacted root alias", bson.D{{"kind", "insert"}}, true, repeatedRedaction, false)
	check("redacted matching alias", bson.D{{"kind", "update"}}, false, repeatedRedaction, false)
	check("redacted nested conjunctions", bson.D{{"$or", bson.A{
		bson.M{"kind": "insert", "x": nil}, bson.M{"kind": "delete", "y": nil},
	}}}, true, repeatedRedaction, false)
	check("redacted unsafe disjunct", bson.D{{"$or", bson.A{
		bson.M{"kind": "insert"}, bson.M{"kind": bson.M{"$ne": "update"}},
	}}}, false, repeatedRedaction, false)
	check("redacted alias chain", bson.D{{"alias", "insert"}}, true, mongo.Pipeline{
		redactStage, kindStage, redactStage, {{"$set", bson.M{"alias": "$$CURRENT.kind"}}},
	}, false)
	check("redacted current alias", bson.D{{"kind", "insert"}}, true, mongo.Pipeline{
		redactStage, {{"$addFields", bson.M{"kind": "$$CURRENT.operationType"}}}, redactStage,
	}, false)
	check("redacted image alias", bson.D{{"kind", "insert"}}, false, mongo.Pipeline{
		redactStage, {{"$project", bson.M{"kind": "$$ROOT.fullDocument.v"}}}, redactStage,
	}, false)
	for _, stage := range []string{"$project", "$set", "$addFields"} {
		check(stage+" dotted output", bson.D{{"sub.kind", "insert"}}, true, mongo.Pipeline{
			{{stage, bson.M{"sub.kind": "$operationType"}}},
		}, false)
		check(stage+" embedded output", bson.D{{"sub.kind", "insert"}}, true, mongo.Pipeline{
			{{stage, bson.M{"sub": bson.M{"kind": "$operationType"}}}},
		}, false)
	}
	check("nested namespace alias", bson.D{{"sub.namespace.db", "different"}}, true, mongo.Pipeline{
		{{"$set", bson.M{"sub.namespace": "$ns"}}},
	}, false)
	check("whole root alias", bson.D{{"event.operationType", "insert"}}, false, mongo.Pipeline{
		{{"$set", bson.M{"event": "$$ROOT"}}},
	}, false)

	for _, tc := range []struct {
		name   string
		filter bson.D
		skip   bool
		prefix mongo.Pipeline
	}{
		{"operation", bson.D{{"operationType", "insert"}}, true, nil},
		{"namespace", bson.D{{"ns.coll", "different"}}, true, nil},
		{"document key", bson.D{{"documentKey._id", "visible"}}, true, nil},
		{"independent conjunction", bson.D{{"documentKey._id", "visible"}, {"fullDocument.v", 1}}, true, nil},
		{"explicit conjunction", bson.D{{"$and", bson.A{bson.D{{"documentKey._id", "visible"}}, bson.D{{"fullDocument.v", 1}}}}}, true, nil},
		{"metadata disjunction", bson.D{{"$or", bson.A{bson.D{{"documentKey._id", "visible"}}, bson.D{{"operationType", "insert"}}}}}, true, nil},
		{"whole namespace", bson.D{{"ns", bson.D{{"db", "different"}, {"coll", "different"}}}}, true, nil},
		{"whole document key", bson.D{{"documentKey", bson.D{{"_id", "visible"}}}}, true, nil},
		{"matching whole document key", bson.D{{"documentKey", bson.D{{"_id", "ignored"}}}}, false, nil},
		{"resume token existence", bson.D{{"_id", bson.D{{"$exists", false}}}}, true, nil},
		{"resume token data presence", bson.D{{"_id._data", bson.D{{"$exists", false}}}}, true, nil},
		{"resume token data type", bson.D{{"_id._data", bson.D{{"$type", "string"}}}}, false, nil},
		{"plain stream collection UUID", bson.D{{"collectionUUID", bson.D{{"$exists", true}}}}, true, nil},
		{"matching metadata", bson.D{{"documentKey._id", "ignored"}}, false, nil},
		{"image dependency", bson.D{{"fullDocument.v", 1}}, false, nil},
		{"cluster timestamp", bson.D{{"clusterTime", bson.D{{"$lt", primitive.Timestamp{T: 1}}}}}, true, nil},
		{"cluster timestamp expression", bson.D{{"$expr", bson.D{{"$lt", bson.A{"$clusterTime", primitive.Timestamp{T: 1}}}}}}, true, nil},
		{"wall time", bson.D{{"wallTime", bson.D{{"$lt", primitive.DateTime(0)}}}}, true, nil},
		{"wall time expression", bson.D{{"$expr", bson.D{{"$lt", bson.A{"$wallTime", primitive.DateTime(0)}}}}}, true, nil},
		{"updated field value", bson.D{{"updateDescription.updatedFields.v", -1}}, true, nil},
		{"updated field absent", bson.D{{"updateDescription.updatedFields.unused", 1}}, true, nil},
		{"removed field", bson.D{{"updateDescription.removedFields", "unused"}}, true, nil},
		{"removed field membership", bson.D{{"updateDescription.removedFields", bson.D{{"$in", bson.A{"unused"}}}}}, true, nil},
		{"removed nested field", bson.D{{"updateDescription.removedFields", "unused.child"}}, true, nil},
		{"matching updated field", bson.D{{"updateDescription.updatedFields.v", bson.D{{"$exists", true}}}}, false, nil},
		{"nested updated field", bson.D{{"updateDescription.updatedFields.v.child", 1}}, true, nil},
		{"update description expression", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$updateDescription.updatedFields.v", -1}}}}}, true, nil},
		{"mixed nor", bson.D{{"$nor", bson.A{
			bson.D{{"operationType", "update"}}, bson.D{{"fullDocument.v", 1}},
		}}}, true, nil},
		{"expression mixed nor", bson.D{{"$expr", bson.D{{"$not", bson.A{bson.D{{"$or", bson.A{
			bson.D{{"$eq", bson.A{"$operationType", "update"}}},
			bson.D{{"$eq", bson.A{"$fullDocument.v", 1}}},
		}}}}}}}}, true, nil},
		{"expression literal string", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$operationType", bson.D{{"$literal", "$update"}}}}}}}, true, nil},
		{"expression constant string", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$operationType", bson.D{{"$const", "update"}}}}}}}, false, nil},
		{"expression literal membership", bson.D{{"$expr", bson.D{{"$in", bson.A{"$operationType", bson.D{{"$literal", bson.A{"$update", "insert"}}}}}}}}, true, nil},
		{"expression literal document", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$documentKey", bson.D{{"$literal", bson.D{{"_id", "visible"}}}}}}}}}, true, nil},
		{"expression false literal", bson.D{{"$expr", false}}, true, nil},
		{"expression false constant", bson.D{{"$expr", bson.D{{"$literal", false}}}}, true, nil},
		{"expression true constant", bson.D{{"$expr", bson.D{{"$const", true}}}}, false, nil},
		{"expression absent metadata", bson.D{{"$expr", "$updateDescription.updatedFields.missing"}}, true, nil},
		{"expression present metadata", bson.D{{"$expr", "$operationType"}}, false, nil},
		{"expression not metadata", bson.D{{"$expr", bson.D{{"$not", bson.A{"$operationType"}}}}}, true, nil},
		{"expression mixed boolean conjunction", bson.D{{"$expr", bson.D{{"$and", bson.A{"$updateDescription.updatedFields.missing", "$fullDocument.v"}}}}}, mongo9, nil},
		{"expression cmp zero", bson.D{{"$expr", bson.D{{"$cmp", bson.A{"$operationType", "update"}}}}}, true, nil},
		{"expression cmp nonzero", bson.D{{"$expr", bson.D{{"$cmp", bson.A{"$operationType", "insert"}}}}}, false, nil},
		{"expression letVar", bson.D{{"$expr", bson.M{"$let": bson.M{"vars": bson.M{"op": "$operationType"}, "in": bson.M{"$eq": bson.A{"$$op", "insert"}}}}}}, true, nil},
		{"expression mapVar", bson.D{{"$expr", bson.M{"$in": bson.A{"insert", bson.M{"$map": bson.M{"input": bson.A{"$operationType"}, "as": "op", "in": "$$op"}}}}}}, true, nil},
		{"expression implicit", bson.D{{"$expr", bson.M{"$in": bson.A{"insert", bson.M{"$map": bson.M{"input": bson.A{"$operationType"}, "in": "$$this"}}}}}}, true, nil},
		{"expression filterVar", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$filter": bson.M{"input": bson.A{"$operationType"}, "cond": bson.M{"$eq": bson.A{"$$this", "insert"}}}}, bson.A{"update"}}}}}, true, nil},
		{"expression reduceVar", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$reduce": bson.M{"input": bson.A{"$operationType"}, "initialValue": "", "in": bson.M{"$concat": bson.A{"$$value", "$$this"}}}}, "insert"}}}}, true, nil},
		{"expression year", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$year": "$wallTime"}, 1900}}}}, true, nil},
		{"expression fmt", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$dateToString": bson.M{"date": "$wallTime", "format": "%Y"}}, "1900"}}}}, true, nil},
		{"expression diff", bson.D{{"$expr", bson.M{"$gt": bson.A{bson.M{"$dateDiff": bson.M{"startDate": "$wallTime", "endDate": "$wallTime", "unit": "day"}}, 0}}}}, true, nil},
		{"expression image", bson.D{{"$expr", bson.M{"$let": bson.M{"vars": bson.M{"op": "$fullDocument.v"}, "in": bson.M{"$eq": bson.A{"$$op", 0}}}}}}, false, nil},
		{"expression nested", bson.D{{"$expr", bson.M{"$let": bson.M{"vars": bson.M{"op": "$operationType"}, "in": bson.M{"$in": bson.A{"insert", bson.M{"$map": bson.M{"input": bson.A{"$$op"}, "in": "$$this"}}}}}}}}, true, nil},
		{"expression matching", bson.D{{"$expr", bson.M{"$let": bson.M{"vars": bson.M{"op": "$operationType"}, "in": bson.M{"$eq": bson.A{"$$op", "update"}}}}}}, false, nil},
		{"expression upper case", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$toUpper": "$operationType"}, "INSERT"}}}}, true, nil},
		{"expression projected length", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$strLenBytes": "$kind"}, 5}}}}, true, mongo.Pipeline{{{"$project", bson.M{"kind": "$operationType"}}}}},
		{"expression regex", bson.D{{"$expr", bson.M{"$regexMatch": bson.M{"input": "$operationType", "regex": "insert"}}}}, true, nil},
		{"expression matching regex", bson.D{{"$expr", bson.M{"$regexMatch": bson.M{"input": "$operationType", "regex": "update"}}}}, false, nil},
		{"expression type", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$type": "$documentKey._id"}, "int"}}}}, true, nil},
		{"expression conditional", bson.D{{"$expr", bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$operationType", "update"}}, false, true}}}}, true, nil},
		{"expression image conditional", bson.D{{"$expr", bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$operationType", "insert"}}, "$fullDocument.v", false}}}}, false, nil},
		{"expression fallback", bson.D{{"$expr", bson.M{"$ifNull": bson.A{"$documentKey._id.missing", false}}}}, true, nil},
		{"expression arithmetic", bson.D{{"$expr", bson.M{"$lt": bson.A{bson.M{"$add": bson.A{"$updateDescription.updatedFields.v", 2}}, 0}}}}, true, nil},
		{"expression array", bson.D{{"$expr", bson.M{"$eq": bson.A{"$updateDescription.removedFields", bson.A{"v"}}}}}, true, nil},
		{"expression nested equality", bson.D{{"$expr", bson.M{"$eq": bson.A{bson.M{"$eq": bson.A{"$operationType", "update"}}, false}}}}, true, nil},
		{"expression root field", bson.D{{"$expr", bson.M{"$eq": bson.A{"$$ROOT.operationType", "insert"}}}}, true, nil},
		{"expression null", bson.D{{"$expr", nil}}, true, nil},
		{"expression zero", bson.D{{"$expr", 0}}, true, nil},
		{"expression bare conjunction", bson.D{{"$expr", bson.M{"$and": bson.A{"$updateDescription.updatedFields.missing", "$operationType"}}}}, true, nil},
		{"expression nested cmp", bson.D{{"$expr", bson.D{{"$eq", bson.A{bson.D{{"$cmp", bson.A{"$operationType", "insert"}}}, 0}}}}}, true, nil},
		{"expression operation", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$operationType", "insert"}}}}}, true, nil},
		{"expression ne", bson.D{{"$expr", bson.D{{"$ne", bson.A{"$operationType", "update"}}}}}, true, nil},
		{"expression lt", bson.D{{"$expr", bson.D{{"$lt", bson.A{"$operationType", "insert"}}}}}, true, nil},
		{"expression lte", bson.D{{"$expr", bson.D{{"$lte", bson.A{"$operationType", "insert"}}}}}, true, nil},
		{"expression gt", bson.D{{"$expr", bson.D{{"$gt", bson.A{"$documentKey._id", "visible"}}}}}, true, nil},
		{"expression gte", bson.D{{"$expr", bson.D{{"$gte", bson.A{"$ns.coll", "zzzz"}}}}}, true, nil},
		{"expression not", bson.D{{"$expr", bson.D{{"$not", bson.A{bson.D{{"$eq", bson.A{"$operationType", "update"}}}}}}}}, true, nil},
		{"expression membership", bson.D{{"$expr", bson.D{{"$in", bson.A{"$operationType", bson.A{"insert", "delete"}}}}}}, true, nil},
		{"redaction then membership", bson.D{{"operationType", bson.D{{"$in", bson.A{"insert", "delete"}}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then regex", bson.D{{"operationType", primitive.Regex{Pattern: "^insert$"}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then regex options", bson.D{{"operationType", bson.D{{"$regex", "^INSERT$"}, {"$options", "i"}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then regex membership", bson.D{{"operationType", bson.D{{"$in", bson.A{"delete", primitive.Regex{Pattern: "^INSERT$", Options: "i"}}}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then regex membership with null", bson.D{{"operationType", bson.D{{"$in", bson.A{nil, primitive.Regex{Pattern: "^insert$"}}}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then mixed same field", bson.D{{"operationType", bson.D{{"$lt", "insert"}, {"$ne", "delete"}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then mixed regex options", bson.D{{"operationType", bson.D{{"$regex", "^INSERT$"}, {"$options", "i"}, {"$ne", "delete"}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then mixed matching regex", bson.D{{"operationType", bson.D{{"$regex", "^UPDATE$"}, {"$options", "i"}, {"$ne", "update"}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then exact negation", bson.D{{"$nor", bson.A{bson.D{{"operationType", "update"}}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then mixed negation", bson.D{{"$nor", bson.A{bson.D{{"operationType", bson.D{{"$gte", "insert"}, {"$ne", "update"}}}}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then DBPointer", bson.D{{"operationType", primitive.DBPointer{DB: "test.a"}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then minimum", bson.D{{"operationType", primitive.MinKey{}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then maximum", bson.D{{"operationType", primitive.MaxKey{}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then below minimum", bson.D{{"operationType", bson.M{"$lt": primitive.MinKey{}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then above minimum", bson.D{{"operationType", bson.M{"$gt": primitive.MinKey{}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then above maximum", bson.D{{"operationType", bson.M{"$gt": primitive.MaxKey{}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then below maximum", bson.D{{"operationType", bson.M{"$lt": primitive.MaxKey{}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then minimum membership", bson.D{{"operationType", bson.M{"$in": bson.A{primitive.MinKey{}}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then maximum with null", bson.D{{"operationType", bson.M{"$in": bson.A{primitive.MaxKey{}, nil}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then all maximum", bson.D{{"operationType", bson.M{"$all": bson.A{primitive.MaxKey{}}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then symbol", bson.D{{"operationType", primitive.Symbol("insert")}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then matching symbol", bson.D{{"operationType", primitive.Symbol("update")}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then code", bson.D{{"operationType", primitive.JavaScript("x")}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then scoped code", bson.D{{"operationType", primitive.CodeWithScope{Code: "x", Scope: bson.M{"y": 1}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then empty membership", bson.D{{"operationType", bson.M{"$in": bson.A{}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then empty all", bson.D{{"operationType", bson.M{"$all": bson.A{}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then empty object", bson.D{{"operationType", bson.D{}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then empty array", bson.D{{"operationType", bson.A{}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then missing exists", bson.D{{"documentKey._id.absent", bson.M{"$exists": true}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then missing nonnull", bson.D{{"documentKey._id.absent", bson.M{"$ne": nil}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then array size", bson.D{{"updateDescription.removedFields", bson.M{"$size": 1}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then all element", bson.D{{"updateDescription.removedFields", bson.M{"$all": bson.A{bson.M{"$elemMatch": bson.M{"x": 1}}}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then type", bson.D{{"operationType", bson.D{{"$type", "int"}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then exists", bson.D{{"operationType", bson.D{{"$exists", false}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then comparison", bson.D{{"operationType", bson.D{{"$lt", "insert"}}}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then ne", bson.D{{"operationType", bson.D{{"$ne", "update"}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"expression document key", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$documentKey._id", "visible"}}}}}, true, nil},
		{"expression namespace", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$ns.coll", "different"}}}}}, true, nil},
		{"expression mixed conjunction", bson.D{{"$expr", bson.D{{"$and", bson.A{
			bson.D{{"$eq", bson.A{"$operationType", "insert"}}},
			bson.D{{"$eq", bson.A{"$fullDocument.v", 1}}},
		}}}}}, true, nil},
		{"expression mixed disjunction", bson.D{{"$expr", bson.D{{"$or", bson.A{
			bson.D{{"$eq", bson.A{"$operationType", "insert"}}},
			bson.D{{"$eq", bson.A{"$fullDocument.v", 1}}},
		}}}}}, false, nil},
		{"redaction then operation", bson.D{{"operationType", "insert"}}, true, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"redaction then image filter", bson.D{{"fullDocument.v", 1}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"expression alias", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$kind", "insert"}}}}}, true, mongo.Pipeline{{{"$project", bson.D{{"kind", "$operationType"}}}}}},
		{"redaction then null equality", bson.D{{"documentKey._id", nil}}, false, mongo.Pipeline{{{"$redact", "$$DESCEND"}}}},
		{"redaction then expression", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$operationType", "insert"}}}}}, false, mongo.Pipeline{{{"$redact", "$$KEEP"}}}},
		{"inclusion projection", bson.D{{"operationType", "insert"}}, true, mongo.Pipeline{{{"$project", bson.D{{"operationType", 1}}}}}},
		{"exclusion projection", bson.D{{"operationType", "insert"}}, true, mongo.Pipeline{{{"$project", bson.D{{"wallTime", 0}}}}}},
		{"alias projection", bson.D{{"kind", "insert"}}, true, mongo.Pipeline{{{"$project", bson.D{{"kind", "$operationType"}}}}}},
		{"alias assignment", bson.D{{"kind", "insert"}}, true, mongo.Pipeline{{{"$set", bson.D{{"kind", "$operationType"}}}}}},
		{"ancestor alias", bson.D{{"namespace.coll", "different"}}, true, mongo.Pipeline{{{"$project", bson.D{{"namespace", "$ns"}}}}}},
		{"untouched by unset", bson.D{{"operationType", "insert"}}, true, mongo.Pipeline{{{"$unset", "wallTime"}}}},
		{"chained aliases", bson.D{{"kind", "insert"}}, true, mongo.Pipeline{
			{{"$project", bson.D{{"type", "$operationType"}}}},
			{{"$addFields", bson.D{{"kind", "$type"}}}},
		}},
		{"replace namespace root", bson.D{{"coll", "different"}}, mongo9, mongo.Pipeline{{{"$replaceWith", "$ns"}}}},
		{"replace namespace root matching", bson.D{{"coll", items.Name()}}, false, mongo.Pipeline{{{"$replaceRoot", bson.D{{"newRoot", "$ns"}}}}}},
		{"replace document key root", bson.D{{"_id", "visible"}}, mongo9, mongo.Pipeline{{{"$replaceWith", "$documentKey"}}}},
		{"replace image root", bson.D{{"v", 1}}, false, mongo.Pipeline{{{"$replaceWith", "$fullDocument"}}}},
		{"computed root alias", bson.D{{"kind", "insert"}}, false, mongo.Pipeline{{{"$replaceWith", bson.D{{"kind", "$operationType"}}}}}},
		{"computed field", bson.D{{"kind", "not-update"}}, mongo9, mongo.Pipeline{{{"$set", bson.D{{"kind", bson.D{{"$toUpper", "$operationType"}}}}}}}},
		{"removed metadata", bson.D{{"operationType", "insert"}}, false, mongo.Pipeline{{{"$unset", "operationType"}}}},
		{"overwritten metadata", bson.D{{"operationType", "delete"}}, false, mongo.Pipeline{{{"$set", bson.D{{"operationType", "insert"}}}}}},
		{"image alias", bson.D{{"snapshot.v", 1}}, false, mongo.Pipeline{{{"$project", bson.D{{"snapshot", "$fullDocument"}}}}}},
		{"mixed disjunction", bson.D{{"$or", bson.A{bson.D{{"documentKey._id", "visible"}}, bson.D{{"fullDocument.v", 1}}}}}, false, nil},
	} {
		check(tc.name, tc.filter, tc.skip, tc.prefix, false)
	}

	missingUUID := primitive.Binary{Subtype: 4, Data: make([]byte, 16)}
	check("expanded stream UUID mismatch", bson.D{{"collectionUUID", missingUUID}}, true, nil, true)
	check("expanded stream UUID present", bson.D{{"collectionUUID", bson.D{{"$exists", true}}}}, false, nil, true)
	check("expanded stream UUID expression mismatch", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$collectionUUID", missingUUID}}}}}, true, nil, true)
	check("expanded stream UUID expression match", bson.D{{"$expr", bson.D{{"$ne", bson.A{"$collectionUUID", missingUUID}}}}}, false, nil, true)
	check("expanded stream UUID expression membership", bson.D{{"$expr", bson.D{{"$in", bson.A{"$collectionUUID", bson.A{missingUUID}}}}}}, true, nil, true)

	id = bson.D{{"tenant", bson.D{{"name", "alpha"}}}}
	_, err = items.InsertOne(ctx, bson.M{"_id": id, "v": 0})
	require.NoError(t, err)
	check("embedded document key mismatch", bson.D{{"documentKey._id.tenant.name", "beta"}}, true, nil, false)
	check("embedded document key match", bson.D{{"documentKey._id.tenant.name", "alpha"}}, false, nil, false)
	check("embedded document key expression", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$documentKey._id.tenant.name", "beta"}}}}}, true, nil, false)
	check("whole document key alias", bson.D{{"key._id.tenant.name", "beta"}}, true, mongo.Pipeline{{{"$project", bson.M{"key": "$documentKey"}}}}, false)
	check("embedded document key alias", bson.D{{"key.tenant.name", "beta"}}, mongo9, mongo.Pipeline{{{"$project", bson.D{{"key", "$documentKey._id"}}}}}, false)
	id = bson.D{{"tenants", bson.A{bson.D{{"name", "alpha"}}}}, {"01", "alpha"}}
	_, err = items.InsertOne(ctx, bson.M{"_id": id, "v": 0})
	require.NoError(t, err)
	redact := mongo.Pipeline{{{"$redact", "$$DESCEND"}}}
	check("redaction then positional document key", bson.D{{"documentKey._id.tenants.0.name", "beta"}}, false, redact, false)
	check("redaction then numeric document field", bson.D{{"documentKey._id.01", "beta"}}, false, redact, false)
	check("redaction then nonpositional document key", bson.D{{"documentKey._id.tenants.name", "beta"}}, true, redact, false)
	check("positional document key without redaction", bson.D{{"documentKey._id.tenants.0.name", "beta"}}, true, nil, false)
	check("redaction then all regex mismatch", bson.D{{"operationType", bson.D{{"$all", bson.A{primitive.Regex{Pattern: "^INSERT$", Options: "i"}, nil}}}}}, true, redact, false)
	check("redaction then all regex match", bson.D{{"operationType", bson.D{{"$all", bson.A{primitive.Regex{Pattern: "^UPDATE$", Options: "i"}, nil}}}}}, false, redact, false)
	check("redaction then scalar all", bson.D{{"operationType", bson.D{{"$all", bson.A{nil, "insert"}}}}}, true, redact, false)
	check("redaction then null only all", bson.D{{"operationType", bson.D{{"$all", bson.A{nil}}}}}, false, redact, false)
	check("redaction then object element match", bson.D{{"documentKey._id.tenants", bson.D{{"$elemMatch", bson.D{{"name", "beta"}, {"missing", bson.D{{"$exists", false}}}}}}}}, true, redact, false)
	check("redaction then matching object element portion", bson.D{{"documentKey._id.tenants", bson.D{{"$elemMatch", bson.D{{"name", "alpha"}, {"missing", bson.D{{"$exists", true}}}}}}}}, false, redact, false)
	check("redaction then scalar element match", bson.D{{"documentKey._id.tenants", bson.D{{"$elemMatch", bson.D{{"$type", "string"}, {"$ne", "beta"}}}}}}, true, redact, false)
	check("redaction then modulo", bson.D{{"operationType", bson.D{{"$mod", bson.A{2, 0}}}}}, true, redact, false)
	elementField := "documentKey._id.tenants"
	branch := bson.D{{"name", "beta"}}
	dependsOnRedaction := bson.D{{"missing", bson.D{{"$exists", false}}}}
	for _, logic := range []struct {
		operator string
		skip     bool
	}{{"$and", true}, {"$or", false}} {
		predicate := bson.D{
			{"name", bson.D{{"$exists", true}}},
			{logic.operator, bson.A{branch, dependsOnRedaction}},
		}
		check("redaction then element "+logic.operator,
			bson.D{{elementField, bson.D{{"$elemMatch", predicate}}}}, logic.skip, redact, false)
	}
	id = bson.D{{"mask", primitive.Binary{Data: []byte{1}}}}
	_, err = items.InsertOne(ctx, bson.M{"_id": id, "v": 0})
	require.NoError(t, err)
	check("redaction then binary bit mismatch", bson.D{{"documentKey._id.mask", bson.D{{"$bitsAllSet", bson.A{73}}}}}, true, redact, false)
	check("redaction then binary bit match", bson.D{{"documentKey._id.mask", bson.D{{"$bitsAllClear", bson.A{73}}}}}, false, redact, false)

}

func TestAggregateChangeStreamUUIDLookupOption(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	key := bson.M{"_id": "item"}
	_, err := items.InsertOne(ctx, key)
	require.NoError(t, err)
	pipeline := mongo.Pipeline{
		{{"$changeStream", bson.D{{"fullDocument", "updateLookup"}, {"matchCollectionUUIDForUpdateLookup", true}}}},
	}
	cursor, err := items.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	database, err := db.RunCommandCursor(ctx, bson.D{
		{"aggregate", int32(1)}, {"pipeline", pipeline}, {"cursor", bson.D{{"batchSize", 1}}},
	})
	require.NoError(t, err)
	defer database.Close(ctx)

	update := func(value string) {
		t.Helper()
		_, err := items.UpdateOne(ctx, key, bson.M{"$set": bson.M{"value": value}})
		require.NoError(t, err)
	}
	next := func(cursor *mongo.Cursor) bson.M {
		t.Helper()
		require.True(t, cursor.Next(ctx), "%v", cursor.Err())
		var event bson.M
		require.NoError(t, cursor.Decode(&event))
		require.Equal(t, "update", event["operationType"])
		require.Contains(t, event, "fullDocument")
		return event
	}
	update("current")
	for _, stream := range []*mongo.Cursor{cursor, database} {
		require.Equal(t, bson.M{"_id": "item", "value": "current"}, next(stream)["fullDocument"])
	}
	update("before rename")
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + items.Name()},
		{"to", db.Name() + ".renamed"},
	}).Err())
	_, err = items.InsertOne(ctx, bson.M{"_id": "item", "value": "replacement collection"})
	require.NoError(t, err)
	for _, stream := range []*mongo.Cursor{cursor, database} {
		require.Nil(t, next(stream)["fullDocument"])
	}
}

func TestAggregateChangeStreamZeroBatchSize(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	type response struct {
		Cursor struct {
			ID                   int64
			FirstBatch           []bson.M `bson:"firstBatch"`
			NextBatch            []bson.M `bson:"nextBatch"`
			PostBatchResumeToken bson.Raw `bson:"postBatchResumeToken"`
		}
	}
	open := func(spec bson.D) response {
		t.Helper()
		var result response
		require.NoError(t, db.RunCommand(ctx, bson.D{
			{"aggregate", items.Name()},
			{"pipeline", mongo.Pipeline{{{"$changeStream", spec}}}},
			{"cursor", bson.D{{"batchSize", 0}}},
		}).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		require.Empty(t, result.Cursor.FirstBatch)
		require.NotEmpty(t, result.Cursor.PostBatchResumeToken)
		t.Cleanup(func() {
			_ = db.RunCommand(context.Background(), bson.D{
				{"killCursors", items.Name()}, {"cursors", bson.A{result.Cursor.ID}},
			}).Err()
		})
		return result
	}
	initial := open(bson.D{})
	const count = 300
	writes := make([]any, count)
	for i := range writes {
		writes[i] = bson.M{"_id": i}
	}
	_, err := items.InsertMany(ctx, writes)
	require.NoError(t, err)
	replay := open(bson.D{{"resumeAfter", initial.Cursor.PostBatchResumeToken}})
	shortAwait := open(bson.D{{"resumeAfter", initial.Cursor.PostBatchResumeToken}})

	for _, tc := range []struct {
		id      int64
		awaitMS int
		options bson.D
	}{
		{initial.Cursor.ID, 1000, bson.D{{"batchSize", 0}}},
		{replay.Cursor.ID, 1000, nil},
		{shortAwait.Cursor.ID, 1, nil},
	} {
		var result response
		cmd := append(bson.D{{"getMore", tc.id}, {"collection", items.Name()}, {"maxTimeMS", tc.awaitMS}}, tc.options...)
		require.NoError(t, db.RunCommand(ctx, cmd).Decode(&result))
		require.Equal(t, count, len(result.Cursor.NextBatch), "getMore with maxTimeMS=%d", tc.awaitMS)
		require.Equal(t, bson.M{"_id": int32(0)}, result.Cursor.NextBatch[0]["documentKey"])
		require.Equal(t, bson.M{"_id": int32(count - 1)}, result.Cursor.NextBatch[count-1]["documentKey"])
	}
}

func TestAggregateChangeStreamZeroMaxTimeMS(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	var initial struct {
		Cursor struct{ ID int64 }
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"aggregate", items.Name()},
		{"pipeline", mongo.Pipeline{{{"$changeStream", bson.D{}}}}},
		{"cursor", bson.D{{"batchSize", 0}}},
	}).Decode(&initial))
	require.NotZero(t, initial.Cursor.ID)
	defer func() {
		_ = db.RunCommand(ctx, bson.D{{"killCursors", items.Name()}, {"cursors", bson.A{initial.Cursor.ID}}}).Err()
	}()

	more := func() []bson.M {
		t.Helper()
		var response struct {
			Cursor struct {
				NextBatch []bson.M `bson:"nextBatch"`
			}
		}
		require.NoError(t, db.RunCommand(ctx, bson.D{
			{"getMore", initial.Cursor.ID}, {"collection", items.Name()}, {"maxTimeMS", 0},
		}).Decode(&response))
		return response.Cursor.NextBatch
	}
	require.Empty(t, more())
	_, err := items.InsertOne(ctx, bson.M{"_id": "available"})
	require.NoError(t, err)
	batch := more()
	require.Len(t, batch, 1)
	require.Equal(t, bson.M{"_id": "available"}, batch[0]["documentKey"])
}

func TestAggregateChangeStreamSymbolTypeChange(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires a supported change journal or MongoDB")
	}

	ctx, collection := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	filter := bson.D{{"_id", 1}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"value", "name"}})
	require.NoError(t, err)
	stream, err := collection.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer stream.Close(ctx)

	symbol := primitive.Symbol("name")
	result, err := collection.UpdateOne(ctx, filter, bson.D{{"$set", bson.D{{"value", symbol}}}})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var event struct {
		OperationType     string `bson:"operationType"`
		UpdateDescription struct {
			UpdatedFields bson.M `bson:"updatedFields"`
		} `bson:"updateDescription"`
	}
	require.NoError(t, stream.Decode(&event))
	require.Equal(t, "update", event.OperationType)
	require.Equal(t, bson.M{"value": symbol}, event.UpdateDescription.UpdatedFields)
}

func TestExplainChangeStreamOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	watch, err := collection.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer watch.Close(ctx)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "resume"}})
	require.NoError(t, err)
	require.True(t, watch.Next(ctx), "%v", watch.Err())
	token := watch.ResumeToken()
	for _, tc := range []struct {
		name      string
		spec      bson.D
		code      int32
		verbosity string
	}{
		{"valid", bson.D{}, 0, "queryPlanner"},
		{"executionStats", bson.D{}, 0, "executionStats"},
		{"allPlansExecution", bson.D{}, 0, "allPlansExecution"},
		{"unknownOption", bson.D{{"unknown", true}}, 40415, "queryPlanner"},
		{"invalidImageMode", bson.D{{"fullDocument", "wrong"}}, 2, "queryPlanner"},
		{"invalidBeforeMode", bson.D{{"fullDocumentBeforeChange", "wrong"}}, 2, "queryPlanner"},
		{"invalidExpandedType", bson.D{{"showExpandedEvents", "true"}}, 14, "queryPlanner"},
		{"invalidBoolean", bson.D{{"allChangesForCluster", "true"}}, 14, "queryPlanner"},
		{"invalidScope", bson.D{{"allChangesForCluster", true}}, 72, "queryPlanner"},
		{"twoTokens", bson.D{{"resumeAfter", token}, {"startAfter", token}}, 50865, "queryPlanner"},
		{"tokenAndTime", bson.D{{"resumeAfter", token}, {"startAtOperationTime", primitive.Timestamp{T: 1}}}, 40674, "queryPlanner"},
		{"timeAndToken", bson.D{{"startAtOperationTime", primitive.Timestamp{T: 1}}, {"startAfter", token}}, 40674, "queryPlanner"},
		{"emptyResumeToken", bson.D{{"resumeAfter", bson.D{{"_data", ""}}}}, 40649, "queryPlanner"},
		{"malformedTokenAndTime", bson.D{{"resumeAfter", bson.D{}}, {"startAtOperationTime", primitive.Timestamp{T: 1}}}, 40647, "queryPlanner"},
		{"invalidResumeTokenType", bson.D{{"startAfter", bson.D{{"_data", 9}}}}, 40647, "queryPlanner"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := bson.D{{"aggregate", collection.Name()}, {"cursor", bson.D{}},
				{"pipeline", mongo.Pipeline{{{"$changeStream", tc.spec}}}}}
			var result bson.M
			err := db.RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", tc.verbosity}}).Decode(&result)
			if tc.code == 0 {
				require.NoError(t, err)
				require.NotEmpty(t, result["stages"])
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestExplainChangeStreamPosition(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	requireChangeStreamTopology(t, ctx, db)
	stream := bson.D{{"$changeStream", bson.D{}}}
	match := bson.D{{"$match", bson.D{}}}
	split := bson.D{{"$changeStreamSplitLargeEvent", bson.D{}}}
	for _, test := range []struct {
		pipeline mongo.Pipeline
		code     int32
	}{
		{mongo.Pipeline{match, stream}, 40602},
		{mongo.Pipeline{stream, stream}, 40602},
		{mongo.Pipeline{stream, split, match}, 7182802},
		{mongo.Pipeline{stream, bson.D{{"$changeStreamSplitLargeEvent", bson.D{{"invalid", true}}}}}, 7182800},
	} {
		cmd := bson.D{{"aggregate", collection.Name()}, {"cursor", bson.D{}}, {"pipeline", test.pipeline}}
		for _, verbosity := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
			err := db.RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", verbosity}}).Err()
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, test.code, commandErr.Code)
		}
	}
}

func TestExplainChangeStreamJournalStats(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires a native change journal")
	}
	ctx, collection := setup.Setup(t)
	watch, err := collection.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer watch.Close(ctx)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "marker"}})
	require.NoError(t, err)
	require.True(t, watch.Next(ctx), "%v", watch.Err())
	token := watch.ResumeToken()
	_, err = collection.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}, bson.D{{"_id", 3}}})
	require.NoError(t, err)
	aggregate := bson.D{{"aggregate", collection.Name()}, {"cursor", bson.D{}},
		{"pipeline", mongo.Pipeline{
			{{"$changeStream", bson.D{{"resumeAfter", token}}}},
			{{"$project", bson.D{{"documentKey", 1}}}},
			{{"$match", bson.D{{"documentKey._id", bson.D{{"$gte", 2}}}}}},
		}}}
	for _, test := range []struct {
		name               string
		cursor             bson.D
		examined, returned int
	}{
		{"default", bson.D{}, 3, 2},
		{"empty", bson.D{{"batchSize", 0}}, 0, 0},
		{"one", bson.D{{"batchSize", 1}}, 2, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			aggregate[1].Value = test.cursor
			var result struct {
				Stages         []bson.M `bson:"stages"`
				ExecutionStats struct {
					Success  bool `bson:"executionSuccess"`
					Returned int  `bson:"nReturned"`
					Examined int  `bson:"nJournalRecordsExamined"`
				} `bson:"executionStats"`
			}
			require.NoError(t, collection.Database().RunCommand(ctx,
				bson.D{{"explain", aggregate}, {"verbosity", "executionStats"}}).Decode(&result))
			require.True(t, result.ExecutionStats.Success)
			require.Equal(t, test.returned, result.ExecutionStats.Returned)
			require.Equal(t, test.examined, result.ExecutionStats.Examined)
			require.Len(t, result.Stages, 3)
			require.EqualValues(t, test.examined, result.Stages[0]["nReturned"])
			require.EqualValues(t, test.examined, result.Stages[1]["nReturned"])
			require.EqualValues(t, test.returned, result.Stages[2]["nReturned"])
			require.Contains(t, result.Stages[1], "executionTimeMillisEstimate")
		})
	}
}

func TestExplainDatabaseChangeStreamJournalStats(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires a native database change journal")
	}
	ctx, first := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	db := first.Database()
	second := db.Collection("other")
	_, err := first.InsertOne(ctx, bson.D{{"_id", "setup"}})
	require.NoError(t, err)
	_, err = second.InsertOne(ctx, bson.D{{"_id", "setup"}})
	require.NoError(t, err)

	watch, err := db.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer watch.Close(ctx)
	_, err = first.InsertOne(ctx, bson.D{{"_id", "marker"}})
	require.NoError(t, err)
	require.True(t, watch.Next(ctx), "%v", watch.Err())
	token := watch.ResumeToken()

	_, err = first.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	_, err = second.InsertOne(ctx, bson.D{{"_id", 2}})
	require.NoError(t, err)
	aggregate := bson.D{{"aggregate", 1}, {"cursor", bson.D{}},
		{"pipeline", mongo.Pipeline{
			{{"$changeStream", bson.D{{"resumeAfter", token}}}},
			{{"$match", bson.D{{"ns.coll", second.Name()}}}},
		}}}
	var result struct {
		Stages         []bson.M `bson:"stages"`
		ExecutionStats struct {
			Returned int `bson:"nReturned"`
			Examined int `bson:"nJournalRecordsExamined"`
		} `bson:"executionStats"`
	}
	require.NoError(t, db.RunCommand(ctx,
		bson.D{{"explain", aggregate}, {"verbosity", "allPlansExecution"}}).Decode(&result))
	require.Equal(t, 2, result.ExecutionStats.Examined)
	require.Equal(t, 1, result.ExecutionStats.Returned)
	require.Len(t, result.Stages, 2)
	require.EqualValues(t, 2, result.Stages[0]["nReturned"])
	require.EqualValues(t, 1, result.Stages[1]["nReturned"])
}

func TestAggregateChangeStreamEquivalentReplacementID(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	requireChangeStreamTopology(t, ctx, items.Database())

	_, err := items.InsertOne(ctx, bson.D{{"_id", int32(7)}, {"v", "before"}})
	require.NoError(t, err)
	stream, err := items.Watch(ctx, mongo.Pipeline{})
	require.NoError(t, err)
	defer stream.Close(ctx)

	_, err = items.InsertOne(ctx, bson.D{{"_id", "marker"}})
	require.NoError(t, err)
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	marker := append(bson.Raw(nil), stream.ResumeToken()...)

	result, err := items.ReplaceOne(ctx, bson.D{{"_id", int32(7)}}, bson.D{{"_id", int64(7)}, {"v", "after"}})
	require.NoError(t, err)
	require.EqualValues(t, 1, result.ModifiedCount)
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	event := stream.Current
	require.Equal(t, "replace", event.Lookup("operationType").StringValue())
	require.Equal(t, bson.TypeInt32, event.Lookup("documentKey", "_id").Type)
	require.Equal(t, bson.TypeInt64, event.Lookup("fullDocument", "_id").Type)
	require.Equal(t, "after", event.Lookup("fullDocument", "v").StringValue())

	resumed, err := items.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetResumeAfter(stream.ResumeToken()))
	require.NoError(t, err)
	defer resumed.Close(ctx)
	_, err = items.UpdateOne(ctx, bson.D{{"_id", int64(7)}}, bson.D{{"$set", bson.D{{"v", "resumed"}}}})
	require.NoError(t, err)
	require.True(t, resumed.Next(ctx), "%v", resumed.Err())
	require.Equal(t, "update", resumed.Current.Lookup("operationType").StringValue())
	require.Equal(t, bson.TypeInt64, resumed.Current.Lookup("documentKey", "_id").Type)
	require.Equal(t, "resumed", resumed.Current.Lookup("updateDescription", "updatedFields", "v").StringValue())

	if !setup.IsMongoDB(t) {
		aggregate := bson.D{
			{"aggregate", items.Name()},
			{"cursor", bson.D{}},
			{"pipeline", mongo.Pipeline{
				{{"$changeStream", bson.D{{"resumeAfter", marker}}}},
				{{"$match", bson.D{{"documentKey._id", bson.D{{"$type", "int"}}}}}},
			}},
		}
		var result struct {
			Stages         []bson.M `bson:"stages"`
			ExecutionStats struct {
				Returned int `bson:"nReturned"`
				Examined int `bson:"nJournalRecordsExamined"`
			} `bson:"executionStats"`
		}
		require.NoError(t, items.Database().RunCommand(ctx,
			bson.D{{"explain", aggregate}, {"verbosity", "executionStats"}}).Decode(&result))
		require.Equal(t, 2, result.ExecutionStats.Examined)
		require.Equal(t, 1, result.ExecutionStats.Returned)
		require.Len(t, result.Stages, 2)
		require.EqualValues(t, 2, result.Stages[0]["nReturned"])
		require.EqualValues(t, 1, result.Stages[1]["nReturned"])
	}
}

func TestAggregateDeploymentChangeStream(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires deployment change streams")
	}
	env := setup.SetupWithOpts(t, nil)
	ctx, cancel := context.WithTimeout(env.Ctx, 20*time.Second)
	defer cancel()
	first := env.Collection
	db := first.Database()
	requireChangeStreamTopology(t, ctx, db)
	client := db.Client()
	other := client.Database(db.Name() + "_other")
	defer other.Drop(ctx)
	second := other.Collection(first.Name())
	_, err := first.InsertOne(ctx, bson.M{"_id": 1, "v": 0})
	require.NoError(t, err)
	pipeline := mongo.Pipeline{{{"$match", bson.M{"ns.db": bson.M{"$in": bson.A{db.Name(), other.Name()}}}}}}
	open := func(token bson.Raw) *mongo.ChangeStream {
		t.Helper()
		opts := options.ChangeStream().SetFullDocument(options.UpdateLookup).SetMaxAwaitTime(100 * time.Millisecond).SetBatchSize(1)
		if token != nil {
			opts.SetResumeAfter(token)
		}
		stream, err := client.Watch(ctx, pipeline, opts)
		require.NoError(t, err)
		return stream
	}
	next := func(stream *mongo.ChangeStream, name, op string) bson.M {
		t.Helper()
		if !stream.Next(ctx) {
			t.Fatalf("missing %s event for %s: %v", op, name, stream.Err())
		}
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, op, event["operationType"])
		require.Equal(t, name, event["ns"].(bson.M)["db"])
		return event
	}
	stream := open(nil)
	_, err = first.InsertOne(ctx, bson.M{"_id": 2})
	require.NoError(t, err)
	event := next(stream, db.Name(), "insert")
	require.Equal(t, bson.M{"_id": int32(2)}, event["documentKey"])
	token := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NoError(t, stream.Close(ctx))
	_, err = second.InsertOne(ctx, bson.M{"_id": 1, "v": 10})
	require.NoError(t, err)
	_, err = second.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"v": 11}})
	require.NoError(t, err)
	stream = open(token)
	defer stream.Close(ctx)
	insert := next(stream, other.Name(), "insert")
	require.Equal(t, int32(10), insert["fullDocument"].(bson.M)["v"])
	update := next(stream, other.Name(), "update")
	require.Equal(t, int32(11), update["fullDocument"].(bson.M)["v"])
	require.Equal(t, bson.M{"v": int32(11)}, update["updateDescription"].(bson.M)["updatedFields"])
	// A multi-update must release the in-memory SQLite reader before
	// writing and emit exactly one event for each matching document.
	result, err := first.UpdateMany(ctx, bson.M{}, bson.M{"$set": bson.M{"marked": true}})
	require.NoError(t, err)
	require.EqualValues(t, 2, result.ModifiedCount)
	var ids []any
	for range 2 {
		change := next(stream, db.Name(), "update")
		ids = append(ids, change["documentKey"].(bson.M)["_id"])
		require.Equal(t, true, change["fullDocument"].(bson.M)["marked"])
	}
	require.ElementsMatch(t, []any{int32(1), int32(2)}, ids)
	require.NoError(t, other.Drop(ctx))
	next(stream, other.Name(), "drop")
	next(stream, other.Name(), "dropDatabase")
	_, err = second.InsertOne(ctx, bson.M{"_id": 3})
	require.NoError(t, err)
	next(stream, other.Name(), "insert")
	_, err = first.DeleteOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	next(stream, db.Name(), "delete")
}

func TestAggregateChangeStreamValidation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, items := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	db := items.Database()
	requireChangeStreamTopology(t, ctx, db)
	c := db.Collection("orders")
	pipeline := mongo.Pipeline{{{"$match", bson.M{"ns.coll": c.Name()}}}}
	opts := options.ChangeStream().SetShowExpandedEvents(true).SetFullDocumentBeforeChange(options.WhenAvailable)
	database, err := db.Watch(ctx, pipeline, opts)
	require.NoError(t, err)
	defer database.Close(ctx)
	collection, err := c.Watch(ctx, pipeline, opts)
	require.NoError(t, err)
	defer collection.Close(ctx)
	ordinary, err := db.Watch(ctx, pipeline)
	require.NoError(t, err)
	defer ordinary.Close(ctx)
	next := func(stream *mongo.ChangeStream, op string) bson.M {
		t.Helper()
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var e bson.M
		require.NoError(t, stream.Decode(&e))
		require.Equal(t, op, e["operationType"])
		return e
	}
	validator := bson.M{"qty": bson.M{"$gt": int32(0)}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", c.Name()}, {"validator", validator}, {"validationLevel", "strict"}, {"validationAction", "error"}}).Err())
	streams := []*mongo.ChangeStream{database, collection}
	for _, stream := range streams {
		e := next(stream, "create")
		d := e["operationDescription"].(bson.M)
		require.Equal(t, validator, d["validator"])
		require.Equal(t, "strict", d["validationLevel"])
		require.Equal(t, "error", d["validationAction"])
		require.Contains(t, d, "idIndex")
	}
	token := collection.ResumeToken()
	require.Error(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validationLevel", "invalid"}}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validationLevel", "moderate"}}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{}}, {"validationAction", "warn"}}).Err())
	images := func(enabled bool) bson.M { return bson.M{"enabled": enabled} }
	// An invalid companion option must leave both settings unchanged and
	// must not add an extra event before the successful modification.
	require.Error(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"changeStreamPreAndPostImages", images(true)}, {"validationLevel", "invalid"}}).Err())
	require.Error(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validationAction", "error"}, {"changeStreamPreAndPostImages", bson.M{"enabled": "yes"}}}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", validator}, {"validationAction", "error"}, {"changeStreamPreAndPostImages", images(true)}}).Err())
	_, err = c.InsertOne(ctx, bson.M{"qty": 0})
	var rejected mongo.ServerError
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.HasErrorCode(121))
	_, err = c.InsertOne(ctx, bson.M{"_id": 1, "qty": 1})
	require.NoError(t, err)
	_, err = c.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$inc": bson.M{"qty": 1}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"changeStreamPreAndPostImages", images(false)}, {"validationLevel", "off"}}).Err())
	resumed, err := c.Watch(ctx, pipeline, options.ChangeStream().SetShowExpandedEvents(true).SetFullDocumentBeforeChange(options.WhenAvailable).SetResumeAfter(token))
	require.NoError(t, err)
	defer resumed.Close(ctx)
	for _, stream := range append(streams, resumed) {
		first := next(stream, "modify")
		require.Equal(t, bson.M{"validationLevel": "moderate"}, first["operationDescription"])
		previous := bson.M{"uuid": first["collectionUUID"], "validator": validator, "validationLevel": "strict", "validationAction": "error"}
		require.Equal(t, previous, first["stateBeforeChange"].(bson.M)["collectionOptions"])
		second := next(stream, "modify")
		require.Equal(t, bson.M{"validationAction": "warn", "validator": bson.M{}}, second["operationDescription"])
		previous["validationLevel"] = "moderate"
		require.Equal(t, previous, second["stateBeforeChange"].(bson.M)["collectionOptions"])
		third := next(stream, "modify")
		require.Equal(t, bson.M{"validator": validator, "validationAction": "error", "changeStreamPreAndPostImages": images(true)}, third["operationDescription"])
		delete(previous, "validator")
		previous["validationAction"] = "warn"
		require.Equal(t, previous, third["stateBeforeChange"].(bson.M)["collectionOptions"])
		next(stream, "insert")
		update := next(stream, "update")
		require.Equal(t, bson.M{"_id": int32(1), "qty": int32(1)}, update["fullDocumentBeforeChange"])
		fourth := next(stream, "modify")
		require.Equal(t, bson.M{"validationLevel": "off", "changeStreamPreAndPostImages": images(false)}, fourth["operationDescription"])
		previous["validator"] = validator
		previous["validationAction"] = "error"
		previous["changeStreamPreAndPostImages"] = images(true)
		require.Equal(t, previous, fourth["stateBeforeChange"].(bson.M)["collectionOptions"])
	}
	_, err = c.InsertOne(ctx, bson.M{"qty": 0})
	require.NoError(t, err)
	next(ordinary, "insert")
	next(ordinary, "update")
	next(ordinary, "insert")
}

func TestCollModIndexEvents(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires expanded index events")
	}
	ctx, c := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	db := c.Database()
	requireChangeStreamTopology(t, ctx, db)
	key := bson.D{{"value", 1}}
	name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
	require.NoError(t, err)
	open := func(token bson.Raw) *mongo.ChangeStream {
		t.Helper()
		opts := options.ChangeStream().SetShowExpandedEvents(true).SetBatchSize(1).SetMaxAwaitTime(100 * time.Millisecond)
		if token != nil {
			opts.SetResumeAfter(token)
		}
		stream, err := c.Watch(ctx, mongo.Pipeline{}, opts)
		require.NoError(t, err)
		return stream
	}
	stream := open(nil)
	defer func() { _ = stream.Close(ctx) }()
	run := func(spec bson.M, dry bool) error {
		spec["keyPattern"] = key
		cmd := bson.D{{"collMod", c.Name()}, {"index", spec}}
		if dry {
			cmd = append(cmd, bson.E{"dryRun", true})
		}
		return db.RunCommand(ctx, cmd).Err()
	}
	check := func(changes, old bson.M) {
		t.Helper()
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event bson.M
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "modify", event["operationType"])
		require.NotNil(t, event["collectionUUID"])
		desc := bson.M{}
		state := bson.M{"collectionOptions": bson.M{"uuid": event["collectionUUID"]}}
		if changes != nil {
			changes["name"] = name
			desc["index"] = changes
			state["indexOptions"] = old
		}
		require.Equal(t, desc, event["operationDescription"])
		require.Equal(t, state, event["stateBeforeChange"])
	}
	require.NoError(t, run(bson.M{"hidden": true}, false))
	check(bson.M{"hidden": true}, bson.M{"hidden": false})
	token := append(bson.Raw(nil), stream.ResumeToken()...)
	require.NoError(t, stream.Close(ctx))
	require.NoError(t, run(bson.M{"hidden": true}, false))
	require.NoError(t, run(bson.M{"hidden": false}, false))
	stream = open(token)
	check(nil, nil)
	check(bson.M{"hidden": false}, bson.M{"hidden": true})

	var ce mongo.CommandError
	require.ErrorAs(t, run(bson.M{"prepareUnique": true, "hidden": true}, false), &ce)
	require.EqualValues(t, 72, ce.Code)
	for _, value := range []bool{true, true, false, true} {
		require.NoError(t, run(bson.M{"prepareUnique": value}, false))
	}
	check(bson.M{"prepareUnique": true}, bson.M{"prepareUnique": false})
	check(nil, nil)
	check(bson.M{"prepareUnique": false}, bson.M{"prepareUnique": true})
	check(bson.M{"prepareUnique": true}, bson.M{"prepareUnique": false})
	require.NoError(t, run(bson.M{"unique": true}, true))
	require.NoError(t, run(bson.M{"unique": true}, false))
	check(bson.M{"unique": true}, bson.M{})
	require.NoError(t, run(bson.M{"unique": true}, false))
	check(nil, nil)
	require.NoError(t, run(bson.M{"expireAfterSeconds": 90}, false))
	check(bson.M{"expireAfterSeconds": int64(90)}, bson.M{})
	require.NoError(t, run(bson.M{"expireAfterSeconds": 60, "hidden": true}, false))
	check(bson.M{"expireAfterSeconds": int64(60), "hidden": true}, bson.M{"expireAfterSeconds": int64(90), "hidden": false})
}

func TestStreamLocaleCollation(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires native change journal")
	}
	parent, c := setup.Setup(t)
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	locale := options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	pipeline := mongo.Pipeline{
		{{"$match", bson.M{"operationType": "INSERT", "fullDocument.name": "ecole"}}},
		{{"$set", bson.M{"early": bson.M{"$lt": bson.A{"$fullDocument.key", "item10"}}}}},
	}
	opts := options.ChangeStream().SetCollation(locale).SetBatchSize(1).SetMaxAwaitTime(50 * time.Millisecond)
	stream, err := c.Watch(ctx, pipeline, opts)
	require.NoError(t, err)
	defer stream.Close(ctx)
	_, err = c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "name": "École", "key": "Item2"},
		bson.M{"_id": 2, "name": "other", "key": "Item3"},
		bson.M{"_id": 3, "name": "ECOLE", "key": "Item10"},
	})
	require.NoError(t, err)
	next := func(s *mongo.ChangeStream, id int, name string, early bool) {
		t.Helper()
		if !s.Next(ctx) {
			t.Fatalf("expected event %d, stream error %v", id, s.Err())
		}
		var event bson.M
		require.NoError(t, s.Decode(&event))
		require.EqualValues(t, id, event["documentKey"].(bson.M)["_id"])
		require.Equal(t, name, event["fullDocument"].(bson.M)["name"])
		require.Equal(t, early, event["early"])
	}
	next(stream, 1, "École", true)
	token := append(bson.Raw(nil), stream.ResumeToken()...)
	next(stream, 3, "ECOLE", false)
	require.NoError(t, stream.Close(ctx))
	replay, err := c.Watch(ctx, pipeline, opts.SetResumeAfter(token))
	require.NoError(t, err)
	defer replay.Close(ctx)
	next(replay, 3, "ECOLE", false)
	required, err := c.Watch(ctx, mongo.Pipeline{{{"$match", bson.M{"operationType": "UPDATE"}}}}, options.ChangeStream().SetCollation(locale).SetFullDocumentBeforeChange(options.Required).SetMaxAwaitTime(50*time.Millisecond))
	require.NoError(t, err)
	defer required.Close(ctx)
	_, err = c.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"key": "updated"}})
	require.NoError(t, err)
	for range 6 {
		require.False(t, required.TryNext(ctx))
		if required.Err() != nil {
			break
		}
	}
	var ce mongo.CommandError
	require.ErrorAs(t, required.Err(), &ce)
	require.EqualValues(t, 47, ce.Code)
}

func TestSourceLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	for i, name := range []string{"École10", "ECOLE2"} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{fmt.Sprintf("key%d", i), 1}}, Options: options.Index().SetName(name)})
		require.NoError(t, err)
	}
	opts := options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true})
	run := func(stages ...bson.M) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, stages, opts)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	indexCur, err := c.Aggregate(ctx, bson.A{bson.M{"$indexStats": bson.M{}}, bson.M{"$match": bson.M{"name": bson.M{"$in": bson.A{"ecole2", "ecole10"}}}}, bson.M{"$sort": bson.M{"name": 1}}}, opts)
	var rows []bson.M
	if err != nil && (setup.IsSQLStore(t) || setup.IsMySQL(t)) {
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 238, ce.Code)
		require.Contains(t, ce.Message, "native index usage counters")
	} else {
		require.NoError(t, err)
		require.NoError(t, indexCur.All(ctx, &rows))
		require.Len(t, rows, 2)
		require.Equal(t, "ECOLE2", rows[0]["name"])
		require.Equal(t, "École10", rows[1]["name"])
	}
	ns := c.Database().Name() + "." + c.Name()
	rows = run(bson.M{"$collStats": bson.M{"count": bson.M{}}}, bson.M{"$match": bson.M{"ns": strings.ToUpper(ns)}})
	require.Len(t, rows, 1)
	require.Equal(t, ns, rows[0]["ns"])
	if setup.IsMongoDB(t) {
		return
	}
	spec := bson.M{"name": "École", "definition": bson.M{"mappings": bson.M{"dynamic": true}}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{spec}}}).Err())
	rows = run(bson.M{"$listSearchIndexes": bson.M{}}, bson.M{"$match": bson.M{"name": "ecole"}})
	require.Len(t, rows, 1)
	require.Equal(t, "École", rows[0]["name"])
	require.Empty(t, run(bson.M{"$listSearchIndexes": bson.M{"name": "ecole"}}))

	client := c.Database().Client()
	admin := client.Database("admin")
	cur, err := admin.Aggregate(ctx, bson.A{bson.M{"$currentOp": bson.M{"localOps": true}}, bson.M{"$match": bson.M{"type": "OP", "active": true, "command.aggregate": 1}}}, opts)
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.NotEmpty(t, rows)
	require.Equal(t, "op", rows[0]["type"])
	for _, stage := range []string{"$listLocalSessions", "$listSessions"} {
		pipeline := bson.A{bson.M{stage: bson.M{}}, bson.M{"$set": bson.M{"same": bson.M{"$eq": bson.A{"É", "e"}}}}}
		if stage == "$listSessions" {
			cur, err = client.Database("config").Collection("system.sessions").Aggregate(ctx, pipeline, opts)
		} else {
			cur, err = admin.Aggregate(ctx, pipeline, opts)
		}
		require.NoError(t, err)
		rows = nil
		require.NoError(t, cur.All(ctx, &rows))
		if stage == "$listLocalSessions" {
			require.NotEmpty(t, rows)
		}
		for _, row := range rows {
			require.Equal(t, true, row["same"])
		}
	}
}
