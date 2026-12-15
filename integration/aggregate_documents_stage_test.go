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
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateDocumentsStage(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()

	cursor, err := db.Aggregate(ctx, bson.A{
		bson.M{"$documents": "$$source"},
		bson.M{"$unionWith": bson.M{"pipeline": bson.A{bson.M{"$documents": bson.A{bson.M{"x": 2}}}}}},
		bson.M{"$sort": bson.M{"x": 1}},
	}, options.Aggregate().SetBatchSize(1).SetLet(bson.M{"source": bson.A{bson.M{"x": 3}, bson.M{"x": 1}}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"x": int32(1)}, {"x": int32(2)}, {"x": int32(3)}}, rows)

	for _, pipeline := range []bson.A{
		{bson.M{"$documents": bson.M{"x": 1}}},
		{bson.M{"$documents": bson.A{1}}},
		{bson.M{"$documents": "$x"}},
		{bson.M{"$documents": bson.A{}}, bson.M{"$documents": bson.A{}}},
	} {
		_, err := db.Aggregate(ctx, pipeline)
		require.Error(t, err)
	}
	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$documents": bson.A{bson.M{"x": 1}}}})
	require.Error(t, err)
}

func TestAggregateDocumentsInLookup(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 1, "label": "first"}, bson.M{"_id": 2, "label": "second"}})
	require.NoError(t, err)

	lookup := bson.M{
		"as": "joined", "localField": "_id", "foreignField": "key",
		"let": bson.M{"outerLabel": "$label"},
		"pipeline": bson.A{
			bson.M{"$documents": bson.A{
				bson.M{"key": 1, "name": "$$outerLabel"},
				bson.M{"key": 2, "name": "$$outerLabel"},
			}},
			bson.M{"$unionWith": bson.M{"pipeline": bson.A{
				bson.M{"$documents": bson.A{bson.M{"kind": "union", "name": "$$outerLabel"}}},
			}}},
		},
	}
	cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$lookup": lookup}})
	require.NoError(t, err)
	var rows []struct{ Joined []bson.M }
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.Equal(t, []bson.M{{"key": int32(1), "name": "first"}, {"kind": "union", "name": "first"}}, rows[0].Joined)
	require.Equal(t, []bson.M{{"key": int32(2), "name": "second"}, {"kind": "union", "name": "second"}}, rows[1].Joined)

	lookup["from"] = collection.Name()
	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$lookup": lookup}})
	require.Error(t, err)
}
