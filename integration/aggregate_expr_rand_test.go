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

func TestAggregateRandArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name    string
		value   any
		code    int32
		message string
	}{
		{"Null", nil, 10065, "invalid parameter: expected an object ($rand)"},
		{"Number", 1, 10065, "invalid parameter: expected an object ($rand)"},
		{"NonemptyArray", bson.A{bson.D{}}, 3040501, "$rand does not currently accept arguments"},
		{"NonemptyObject", bson.M{"seed": 1}, 3040501, "$rand does not currently accept arguments"},
		{"ExpressionAsArgument", bson.M{"$divide": bson.A{1, 0}}, 3040501, "$rand does not currently accept arguments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := bson.M{"draw": bson.M{"$rand": tc.value}}
			_, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": -1}},
				bson.M{"$project": project},
			})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)

			_, err = collection.Find(ctx, bson.M{"_id": -1}, options.Find().SetProjection(project))
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}

	t.Run("IndependentDrawsAcrossBatches", func(t *testing.T) {
		_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}, bson.M{"_id": 3}, bson.M{"_id": 4}})
		require.NoError(t, err)
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$project": bson.M{"draw": bson.M{"$rand": bson.A{}}}},
		}, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []struct{ Draw float64 }
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 4)
		unique := make(map[float64]struct{}, len(rows))
		for _, row := range rows {
			require.GreaterOrEqual(t, row.Draw, float64(0))
			require.Less(t, row.Draw, float64(1))
			unique[row.Draw] = struct{}{}
		}
		require.Greater(t, len(unique), 1)
	})
}
