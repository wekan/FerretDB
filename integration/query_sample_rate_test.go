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
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestQuerySampleRate(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	docs := make([]any, 256)
	for i := range docs {
		docs[i] = bson.M{"_id": i, "items": bson.A{bson.M{"active": true}}}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		rate  any
		count int
	}{
		{"None", float64(0), 0},
		{"All", int64(1), len(docs)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"$sampleRate": tc.rate}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var got []bson.M
			require.NoError(t, cursor.All(ctx, &got))
			require.Len(t, got, tc.count)

			cursor, err = collection.Aggregate(ctx, bson.A{bson.M{"$match": bson.M{
				"$and": bson.A{filter, bson.M{"_id": bson.M{"$gte": 0}}},
			}}})
			require.NoError(t, err)
			got = nil
			require.NoError(t, cursor.All(ctx, &got))
			require.Len(t, got, tc.count)
		})
	}

	t.Run("Fraction", func(t *testing.T) {
		count, err := collection.CountDocuments(ctx, bson.M{"$sampleRate": 0.5})
		require.NoError(t, err)
		require.InDelta(t, 128, count, 96)
	})

	t.Run("CountAndDistinctCommands", func(t *testing.T) {
		filter := bson.M{"$sampleRate": 0}
		var count struct{ N int64 }
		err := collection.Database().RunCommand(ctx, bson.D{
			{"count", collection.Name()}, {"query", filter},
		}).Decode(&count)
		require.NoError(t, err)
		require.Zero(t, count.N)
		values, err := collection.Distinct(ctx, "_id", filter)
		require.NoError(t, err)
		require.Empty(t, values)
	})

	t.Run("WriteFilters", func(t *testing.T) {
		updated, err := collection.UpdateMany(ctx, bson.M{"$sampleRate": 0}, bson.M{"$set": bson.M{"flag": true}})
		require.NoError(t, err)
		require.Zero(t, updated.MatchedCount)
		require.ErrorIs(t, collection.FindOneAndUpdate(ctx, bson.M{"$sampleRate": 0},
			bson.M{"$set": bson.M{"flag": true}}).Err(), mongo.ErrNoDocuments)
		deleted, err := collection.DeleteMany(ctx, bson.M{"$sampleRate": 1, "_id": 0})
		require.NoError(t, err)
		require.Equal(t, int64(1), deleted.DeletedCount)
	})

	for _, tc := range []struct {
		name    string
		value   any
		message string
	}{
		{"String", "0.5", "argument to $sampleRate must be a numeric type"},
		{"NaN", math.NaN(), "numeric argument to $sampleRate must be in [0, 1]"},
		{"Negative", -0.1, "numeric argument to $sampleRate must be in [0, 1]"},
		{"AboveOne", int32(2), "numeric argument to $sampleRate must be in [0, 1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"$and": bson.A{bson.M{"_id": -1}, bson.M{"$sampleRate": tc.value}}}
			_, err := collection.Find(ctx, filter)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, int32(2), commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)

			_, err = collection.Aggregate(ctx, bson.A{bson.M{"$match": filter}})
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, int32(2), commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}

	t.Run("ElementScope", func(t *testing.T) {
		_, err := collection.Find(ctx, bson.M{"items": bson.M{"$elemMatch": bson.M{
			"active": true, "$sampleRate": 1,
		}}})
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, int32(2), commandErr.Code)
		require.Contains(t, commandErr.Message, "$sampleRate can only be applied to the top-level document")
	})
}
