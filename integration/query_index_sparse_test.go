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

func TestFindSparseIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("sparse B-tree indexes require SQLite or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1},
		bson.M{"_id": 2, "a": []any{bson.M{}, bson.M{"x": "matched"}}},
		bson.M{"_id": 3, "a": []any{bson.M{"y": 2}}},
		bson.M{"_id": 4, "b": nil},
		bson.M{"_id": 5, "a": bson.M{"x": bson.A{}}},
		bson.M{"_id": 6, "a": bson.A{}},
	})
	require.NoError(t, err)

	key := bson.D{{Key: "a.x", Value: 1}, {Key: "b", Value: 1}}
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("sparse_ax_b").SetSparse(true),
	})
	require.NoError(t, err)
	cursor, err := coll.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	require.Equal(t, "sparse_ax_b", indexes[1]["name"])
	require.Equal(t, true, indexes[1]["sparse"])

	find := func(hint any, filter bson.M) []int32 {
		t.Helper()
		opts := options.Find().SetSort(bson.D{{Key: "_id", Value: 1}})
		if hint != nil {
			opts.SetHint(hint)
		}
		cursor, err := coll.Find(ctx, filter, opts)
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids
	}

	require.Equal(t, []int32{2, 4, 5}, find(key, bson.M{}))
	require.Equal(t, []int32{1, 2, 3, 4, 5, 6}, find(nil, bson.M{"b": nil}))

	// The missing array branch in document 2 must not generate a null key.
	single := bson.D{{Key: "a.x", Value: 1}}
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: single, Options: options.Index().SetName("sparse_ax").SetSparse(true),
	})
	require.NoError(t, err)
	cursor, err = coll.Find(ctx, bson.M{}, options.Find().SetHint("sparse_ax").
		SetMin(bson.D{{Key: "a.x", Value: nil}}).SetMax(bson.D{{Key: "a.x", Value: "a"}}))
	require.NoError(t, err)
	require.False(t, cursor.Next(ctx))
	require.NoError(t, cursor.Err())
	require.NoError(t, cursor.Close(ctx))

	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("dense_ax_b"),
	})
	require.NoError(t, err)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 2}, bson.M{"$unset": bson.M{"a": 1}})
	require.NoError(t, err)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"b": 3}})
	require.NoError(t, err)
	require.Equal(t, []int32{3, 4, 5}, find("sparse_ax_b", bson.M{}))
	require.Equal(t, []int32{1, 2, 3, 4, 5, 6}, find("dense_ax_b", bson.M{}))

	command := bson.D{
		{Key: "find", Value: coll.Name()},
		{Key: "hint", Value: "sparse_ax_b"},
	}
	var explained struct {
		Planner bson.Raw `bson:"queryPlanner"`
	}
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{Key: "explain", Value: command}}).Decode(&explained))
	require.Contains(t, explained.Planner.String(), "sparse_ax_b")

	_, err = coll.Indexes().DropOne(ctx, "sparse_ax_b")
	require.NoError(t, err)
	_, err = coll.Find(ctx, bson.M{}, options.Find().SetHint("sparse_ax_b"))
	require.Error(t, err)
	require.Equal(t, []int32{1, 2, 3, 4, 5, 6}, find("dense_ax_b", bson.M{}))
}
