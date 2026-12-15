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

func TestNestedArrays(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	rows := bson.A{
		bson.A{int32(1), int32(2)},
		bson.A{bson.D{{"value", int32(3)}}},
		bson.A{},
		nil,
	}
	original := bson.D{{"_id", int32(1)}, {"rows", rows}}
	_, err := collection.InsertOne(ctx, original)
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		filter bson.D
	}{
		{"WholeArrayEquality", bson.D{{"rows", rows}}},
		{"InnerArrayEquality", bson.D{{"rows", bson.A{1, 2}}}},
		{"ExplicitArrayEquality", bson.D{{"rows", bson.M{"$eq": bson.A{1, 2}}}}},
		{"ArraySetMembership", bson.D{{"rows", bson.M{"$in": bson.A{bson.A{1, 2}}}}}},
		{"NumericPath", bson.D{{"rows.0.1", 2}}},
		{"DocumentInInnerArray", bson.D{{"rows.1.0.value", 3}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.D
			require.NoError(t, collection.FindOne(ctx, tc.filter).Decode(&got))
			require.Equal(t, original, got)
		})
	}

	t.Run("NegatedArrayEquality", func(t *testing.T) {
		require.ErrorIs(t, collection.FindOne(ctx, bson.D{{"rows", bson.M{"$ne": bson.A{1, 2}}}}).Err(), mongo.ErrNoDocuments)
		require.ErrorIs(t, collection.FindOne(ctx, bson.D{{"rows", bson.M{"$nin": bson.A{bson.A{1, 2}}}}}).Err(), mongo.ErrNoDocuments)
	})

	t.Run("ProjectionThroughNestedArrays", func(t *testing.T) {
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", 1}},
			options.FindOne().SetProjection(bson.D{{"_id", 0}, {"rows.value", 1}})).Decode(&got))
		require.Equal(t, bson.D{{"rows", bson.A{bson.A{}, bson.A{bson.D{{"value", int32(3)}}}, bson.A{}}}}, got)
	})

	t.Run("ComputedProjectionThroughNestedArrays", func(t *testing.T) {
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", 1}},
			options.FindOne().SetProjection(bson.D{{"_id", 0}, {"rows.copy", "$_id"}})).Decode(&got))
		member := bson.D{{"copy", int32(1)}}
		require.Equal(t, bson.D{{"rows", bson.A{bson.A{member, member}, bson.A{member}, bson.A{}, member}}}, got)
	})

	t.Run("WriteThroughNestedArrays", func(t *testing.T) {
		filter := bson.D{{"_id", 1}}
		update := bson.D{{"$set", bson.D{{"rows.0.1", 4}}}, {"$unset", bson.D{{"rows.1.0.value", ""}}}}
		result, err := collection.UpdateOne(ctx, filter, update)
		require.NoError(t, err)
		require.Equal(t, int64(1), result.ModifiedCount)
		result, err = collection.UpdateOne(ctx, filter, bson.D{{"$push", bson.D{{"rows.0", 5}}}})
		require.NoError(t, err)
		require.Equal(t, int64(1), result.ModifiedCount)

		var got bson.D
		require.NoError(t, collection.FindOne(ctx, filter).Decode(&got))
		require.Equal(t, bson.D{
			{"_id", int32(1)}, {"rows", bson.A{bson.A{int32(1), int32(4), int32(5)}, bson.A{bson.D{}}, bson.A{}, nil}},
		}, got)
	})

	t.Run("ReplaceAndUpdateWithPipeline", func(t *testing.T) {
		filter := bson.D{{"_id", 1}}
		replacement := bson.D{{"_id", 1}, {"matrix", bson.A{bson.A{1, 2}, bson.A{3}}}}
		_, err := collection.ReplaceOne(ctx, filter, replacement)
		require.NoError(t, err)

		pipeline := mongo.Pipeline{
			{{"$set", bson.D{{"copy", "$matrix"}, {"empty", bson.M{"$literal": bson.A{bson.A{}}}}}}},
		}
		_, err = collection.UpdateOne(ctx, filter, pipeline)
		require.NoError(t, err)

		var got bson.D
		require.NoError(t, collection.FindOne(ctx, filter).Decode(&got))
		matrix := bson.A{bson.A{int32(1), int32(2)}, bson.A{int32(3)}}
		require.Equal(t, bson.D{{"_id", int32(1)}, {"matrix", matrix}, {"copy", matrix}, {"empty", bson.A{bson.A{}}}}, got)
	})

	t.Run("NestedPositionalUpdate", func(t *testing.T) {
		filter := bson.D{{"_id", 1}}
		result, err := collection.UpdateOne(ctx, filter, bson.D{{"$inc", bson.D{{"matrix.$[].$[]", 1}}}})
		require.NoError(t, err)
		require.Equal(t, int64(1), result.ModifiedCount)

		var got bson.D
		require.NoError(t, collection.FindOne(ctx, filter,
			options.FindOne().SetProjection(bson.D{{"_id", 0}, {"matrix", 1}})).Decode(&got))
		require.Equal(t, bson.D{{"matrix", bson.A{bson.A{int32(2), int32(3)}, bson.A{int32(4)}}}}, got)
	})
}
