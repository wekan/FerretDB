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

func TestAggregateOut(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	db := source.Database()
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$project", bson.D{{"_id", 0}, {"value", "$_id"}}}},
		{{"$out", bson.D{{"db", db.Name()}, {"coll", "output"}}}},
	}, options.Aggregate().SetBatchSize(0))
	require.NoError(t, err)
	require.Zero(t, cursor.ID())
	require.NoError(t, cursor.Close(ctx))

	cursor, err = db.Collection("output").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{"value", 1}}))
	require.NoError(t, err)
	var records []bson.M
	require.NoError(t, cursor.All(ctx, &records))
	require.Len(t, records, 2)
	require.EqualValues(t, 1, records[0]["value"])
	require.EqualValues(t, 2, records[1]["value"])
	require.NotNil(t, records[0]["_id"])

	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"_id", 1}}}},
		{{"$out", "duplicate"}},
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 11000, commandErr.Code)
	cursor, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$match", bson.D{{"_id", 0}}}},
		{{"$out", "empty"}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	count, err := db.Collection("empty").CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)

	names, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{source.Name(), "output", "empty"}, names)
}

func TestAggregateOutReplace(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires checked collection replacement")
	}
	ctx, source := setup.Setup(t)
	db := source.Database()
	target := db.Collection("replacement")
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 9}, {"value", 9}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"value", 1}},
		Options: options.Index().SetName("unique_value").SetUnique(true),
	})
	require.NoError(t, err)

	// A secondary index failure must leave the old target and its index intact.
	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"value", 1}}}}, {{"$out", target.Name()}},
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 11000, commandErr.Code)
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Err())
	names, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{source.Name(), target.Name()}, names)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"value", "$_id"}}}}, {{"$out", target.Name()}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	count, err := target.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.ErrorIs(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Err(), mongo.ErrNoDocuments)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 3}, {"value", 2}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
}
