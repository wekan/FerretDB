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

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateCurrentOp(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	admin := collection.Database().Client().Database("admin")
	source := bson.M{"$currentOp": bson.M{"localOps": true}}
	cursor, err := admin.Aggregate(ctx, bson.A{
		source,
		bson.M{"$match": bson.M{"active": true, "command.aggregate": 1}},
		bson.M{"$project": bson.M{"type": 1, "opid": 1, "secs_running": 1}},
	})
	require.NoError(t, err)
	var rows []struct {
		Type    string
		OpID    int64
		Seconds int64 `bson:"secs_running"`
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.NotEmpty(t, rows)
	for _, row := range rows {
		require.Equal(t, "op", row.Type)
		require.NotZero(t, row.OpID)
		require.GreaterOrEqual(t, row.Seconds, int64(0))
	}

	_, err = collection.Database().Aggregate(ctx, bson.A{source})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(73), commandErr.Code)
	_, err = admin.Aggregate(ctx, bson.A{bson.M{"$documents": bson.A{bson.M{}}}, source})
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(40602), commandErr.Code)
}
