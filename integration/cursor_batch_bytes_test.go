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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestCursorBatchBSONLimit(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	payload := strings.Repeat("x", 6*1024*1024)
	for i := 1; i <= 3; i++ {
		_, err := collection.InsertOne(ctx, bson.M{"_id": i, "payload": payload})
		require.NoError(t, err)
	}
	for name, opening := range map[string]bson.D{
		"find": {{Key: "find", Value: collection.Name()}, {Key: "sort", Value: bson.M{"_id": 1}}, {Key: "batchSize", Value: 10}},
		"aggregate": {
			{Key: "aggregate", Value: collection.Name()},
			{Key: "pipeline", Value: bson.A{bson.M{"$sort": bson.M{"_id": 1}}}},
			{Key: "cursor", Value: bson.M{"batchSize": 10}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var result struct {
				Cursor struct {
					ID         int64
					FirstBatch []struct {
						ID int32 `bson:"_id"`
					}
					NextBatch []struct {
						ID int32 `bson:"_id"`
					}
				}
			}
			require.NoError(t, db.RunCommand(ctx, opening).Decode(&result))
			require.NotZero(t, result.Cursor.ID)
			require.Len(t, result.Cursor.FirstBatch, 2)
			require.EqualValues(t, 1, result.Cursor.FirstBatch[0].ID)
			require.EqualValues(t, 2, result.Cursor.FirstBatch[1].ID)
			getMore := bson.D{{Key: "getMore", Value: result.Cursor.ID}, {Key: "collection", Value: collection.Name()}}
			require.NoError(t, db.RunCommand(ctx, getMore).Decode(&result))
			require.Len(t, result.Cursor.NextBatch, 1)
			require.EqualValues(t, 3, result.Cursor.NextBatch[0].ID)
			require.Zero(t, result.Cursor.ID)
		})
	}

	t.Run("getMore byte limit", func(t *testing.T) {
		var result struct {
			Cursor struct {
				ID        int64
				NextBatch []struct {
					ID int32 `bson:"_id"`
				}
			}
		}
		open := bson.D{{Key: "find", Value: collection.Name()}, {Key: "sort", Value: bson.M{"_id": 1}}, {Key: "batchSize", Value: 0}}
		require.NoError(t, db.RunCommand(ctx, open).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		getMore := bson.D{{Key: "getMore", Value: result.Cursor.ID}, {Key: "collection", Value: collection.Name()}}
		require.NoError(t, db.RunCommand(ctx, getMore).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		require.Len(t, result.Cursor.NextBatch, 2)
		require.EqualValues(t, 1, result.Cursor.NextBatch[0].ID)
		require.EqualValues(t, 2, result.Cursor.NextBatch[1].ID)
		require.NoError(t, db.RunCommand(ctx, getMore).Decode(&result))
		require.Zero(t, result.Cursor.ID)
		require.Len(t, result.Cursor.NextBatch, 1)
		require.EqualValues(t, 3, result.Cursor.NextBatch[0].ID)
	})

	t.Run("default getMore count", func(t *testing.T) {
		small := db.Collection(collection.Name() + "_small")
		t.Cleanup(func() { require.NoError(t, small.Drop(ctx)) })
		inserts := make([]any, 300)
		for i := range inserts {
			inserts[i] = bson.M{"_id": i}
		}
		_, err := small.InsertMany(ctx, inserts)
		require.NoError(t, err)
		var result struct {
			Cursor struct {
				ID        int64
				NextBatch []bson.M
			}
		}
		require.NoError(t, db.RunCommand(ctx, bson.D{{Key: "find", Value: small.Name()}, {Key: "batchSize", Value: 0}}).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		require.NoError(t, db.RunCommand(ctx, bson.D{{Key: "getMore", Value: result.Cursor.ID}, {Key: "collection", Value: small.Name()}}).Decode(&result))
		require.Len(t, result.Cursor.NextBatch, len(inserts))
		require.Zero(t, result.Cursor.ID)
	})
}

func TestFindNoCursorTimeout(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	_, err := collection.InsertOne(ctx, bson.M{"value": 1})
	require.NoError(t, err)

	find := bson.D{
		{Key: "find", Value: collection.Name()},
		{Key: "noCursorTimeout", Value: true},
		{Key: "batchSize", Value: 0},
	}
	var result struct {
		Cursor struct {
			ID        int64
			NextBatch []bson.M
		}
	}
	require.NoError(t, db.RunCommand(ctx, find).Decode(&result))
	require.NotZero(t, result.Cursor.ID)
	getMore := bson.D{{Key: "getMore", Value: result.Cursor.ID}, {Key: "collection", Value: collection.Name()}}
	require.NoError(t, db.RunCommand(ctx, getMore).Decode(&result))
	require.Len(t, result.Cursor.NextBatch, 1)
	require.Zero(t, result.Cursor.ID)
}
