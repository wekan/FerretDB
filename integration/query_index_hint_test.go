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

func TestFindIndexHint(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("named and key-pattern hints require SQLite or MongoDB")
	}
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 14, "group": "keep", "ordinal": 2},
		bson.M{"_id": 15, "group": "skip", "ordinal": 1},
		bson.M{"_id": 16, "group": "keep", "ordinal": 4},
	})
	require.NoError(t, err)

	groupKey := bson.D{{Key: "group", Value: 1}}
	compound := bson.D{{Key: "ordinal", Value: -1}, {Key: "group", Value: 1}}
	_, err = collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: groupKey, Options: options.Index().SetName("group_only")},
		{Keys: compound, Options: options.Index().SetName("by_ordinal")},
		{Keys: bson.D{{Key: "ordinal", Value: 1}}, Options: options.Index().SetName("hidden_ordinal").SetHidden(true)},
	})
	require.NoError(t, err)

	find := func(hint any) bson.D {
		return bson.D{
			{Key: "find", Value: collection.Name()},
			{Key: "filter", Value: bson.M{"group": "keep"}},
			{Key: "sort", Value: bson.M{"_id": 1}},
			{Key: "hint", Value: hint},
		}
	}
	for _, tc := range []struct {
		name string
		hint any
	}{
		{"by name", "by_ordinal"},
		{"by compound pattern", compound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := find(tc.hint)
			cursor, err := db.RunCommandCursor(ctx, command)
			require.NoError(t, err)
			var rows []struct {
				ID int32 `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 2)
			require.EqualValues(t, 14, rows[0].ID)
			require.EqualValues(t, 16, rows[1].ID)

			var explain struct {
				Planner bson.Raw `bson:"queryPlanner"`
				Stats   struct {
					Indexes  []string `bson:"indexesUsed"`
					Returned int64    `bson:"nReturned"`
				} `bson:"executionStats"`
			}
			for _, verbosity := range []string{"queryPlanner", "executionStats"} {
				require.NoError(t, db.RunCommand(ctx, bson.D{{Key: "explain", Value: command}, {Key: "verbosity", Value: verbosity}}).Decode(&explain))
				require.Contains(t, explain.Planner.String(), "by_ordinal")
				require.NotContains(t, explain.Planner.String(), "group_only")
			}
			require.EqualValues(t, 2, explain.Stats.Returned)
			if setup.IsSQLite(t) {
				require.Equal(t, []string{"by_ordinal"}, explain.Stats.Indexes)
			}
		})
	}

	for _, tc := range []struct {
		name string
		hint any
	}{
		{"missing name", "no_such_index"},
		{"hidden name", "hidden_ordinal"},
		{"reordered keys", bson.D{{Key: "group", Value: 1}, {Key: "ordinal", Value: -1}}},
		{"wrong direction", bson.D{{Key: "ordinal", Value: 1}, {Key: "group", Value: 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := find(tc.hint)
			var commandErr mongo.CommandError
			require.ErrorAs(t, db.RunCommand(ctx, command).Err(), &commandErr)
			require.EqualValues(t, 2, commandErr.Code)
			require.ErrorAs(t, db.RunCommand(ctx, bson.D{{Key: "explain", Value: command}}).Err(), &commandErr)
			require.EqualValues(t, 2, commandErr.Code)
		})
	}
}
