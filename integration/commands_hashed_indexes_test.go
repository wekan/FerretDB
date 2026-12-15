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

func TestCommandsHashedIndexes(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite or MongoDB")
	}
	ctx, collection := setup.Setup(t)
	key := bson.D{{"nested.value", "hashed"}}
	model := mongo.IndexModel{Keys: key, Options: options.Index().SetName("hashed_value")}
	id := bson.D{{"_id", int32(7)}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", int32(7)}, {"nested", bson.D{{"value", int32(7)}}}})
	require.NoError(t, err)

	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("unique_hash").SetUnique(true),
	})
	require.Error(t, err)

	name, err := collection.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	require.Equal(t, "hashed_value", name)
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []struct {
		Name string
		Key  bson.D
	}
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	require.Equal(t, key, indexes[1].Key)

	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": int32(9)}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", int32(8)}})
	require.NoError(t, err)

	check := func(err error) {
		t.Helper()
		var serverErr mongo.ServerError
		require.ErrorAs(t, err, &serverErr)
		require.True(t, serverErr.HasErrorCode(16766), "%v", err)
	}
	_, err = collection.InsertOne(ctx, bson.D{{"_id", int32(9)}, {"nested", bson.A{bson.D{{"value", int32(1)}}}}})
	check(err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(10)}, {"nested", bson.D{{"value", bson.A{1}}}}},
		bson.D{{"_id", int32(11)}, {"nested", bson.D{{"value", int32(5)}}}},
	}, options.InsertMany().SetOrdered(false))
	check(err)
	require.NoError(t, collection.FindOne(ctx, bson.M{"_id": int32(11)}).Err())

	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": bson.A{1}}})
	check(err)
	require.NoError(t, collection.FindOne(ctx, bson.M{"nested.value": int32(9)}).Err())

	require.NoError(t, collection.Database().RunCommand(ctx, bson.D{
		{"dropIndexes", collection.Name()}, {"index", key},
	}).Err())
	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": bson.A{1}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, model)
	check(err)
}
