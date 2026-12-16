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

func TestFindNaturalOrder(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("ordinary collection natural order requires SQLite, PostgreSQL, MySQL, a shared SQL backend, or MongoDB")
	}
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 9, "code": "target"},
		bson.M{"_id": 11, "code": "other"},
		bson.M{"_id": 2, "code": "target"},
		bson.M{"_id": 5, "code": "target"},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "code", Value: 1}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		option bson.D
		ids    []int32
	}{
		{"forward sort", bson.D{{Key: "sort", Value: bson.M{"$natural": 1}}}, []int32{9, 2, 5}},
		{"reverse sort", bson.D{{Key: "sort", Value: bson.M{"$natural": -1}}}, []int32{5, 2, 9}},
		{"reverse hint", bson.D{{Key: "hint", Value: bson.M{"$natural": -1}}}, []int32{5, 2, 9}},
		{"sort after natural scan", bson.D{{Key: "hint", Value: bson.M{"$natural": -1}}, {Key: "sort", Value: bson.M{"_id": 1}}}, []int32{2, 5, 9}},
		{"reverse skip limit", bson.D{{Key: "sort", Value: bson.M{"$natural": -1}}, {Key: "skip", Value: 1}, {Key: "limit", Value: 1}}, []int32{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := append(bson.D{{Key: "find", Value: collection.Name()},
				{Key: "filter", Value: bson.M{"code": "target"}}, {Key: "batchSize", Value: 1}}, tc.option...)
			cursor, err := db.RunCommandCursor(ctx, cmd)
			require.NoError(t, err)
			var rows []struct {
				ID int32 `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.Equal(t, tc.ids, ids)

			if !setup.IsMongoDB(t) {
				var explain struct {
					FilterPushdown bool `bson:"filterPushdown"`
					SortPushdown   bool `bson:"sortPushdown"`
				}
				require.NoError(t, db.RunCommand(ctx, bson.D{{Key: "explain", Value: cmd},
					{Key: "verbosity", Value: "queryPlanner"}}).Decode(&explain))
				require.False(t, explain.FilterPushdown)
				require.True(t, explain.SortPushdown)
			}
		})
	}

	for _, tc := range []struct {
		name    string
		options bson.D
		code    int32
	}{
		{"bad direction", bson.D{{Key: "sort", Value: bson.M{"$natural": 0}}}, 2},
		{"compound sort", bson.D{{Key: "sort", Value: bson.D{{Key: "$natural", Value: 1}, {Key: "code", Value: 1}}}}, 2},
		{"bad hint direction", bson.D{{Key: "hint", Value: bson.M{"$natural": "reverse"}}}, 2},
		{"different directions", bson.D{{Key: "sort", Value: bson.M{"$natural": 1}}, {Key: "hint", Value: bson.M{"$natural": -1}}}, 2},
		{"index hint with natural sort", bson.D{{Key: "sort", Value: bson.M{"$natural": 1}}, {Key: "hint", Value: "code_1"}}, 2},
		{"bounds with natural hint", bson.D{{Key: "hint", Value: bson.M{"$natural": 1}}, {Key: "min", Value: bson.M{"code": "target"}}}, 291},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := append(bson.D{{Key: "find", Value: collection.Name()}}, tc.options...)
			var commandErr mongo.CommandError
			require.ErrorAs(t, db.RunCommand(ctx, cmd).Err(), &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}
