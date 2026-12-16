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

func TestFindGeoNear(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "far"}, {"point", bson.A{3, 0}}, {"active", true}},
		bson.D{{"_id", "near"}, {"point", bson.A{1, 0}}, {"active", true}},
		bson.D{{"_id", "closest"}, {"point", bson.A{0, 0}}, {"active", false}},
	})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
	require.NoError(t, err)
	geo := bson.D{{"$geometry", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"$maxDistance", 250000}}
	query := bson.D{{"point", bson.D{{"$near", geo}}}}
	legacy := bson.D{{"point", bson.D{{"$nearSphere", bson.A{0, 0}}, {"$maxDistance", 0.04}}}}
	for _, test := range []struct {
		name   string
		filter bson.D
		hint   any
		ids    []string
		code   int32
	}{
		{"GeoJSON", query, nil, []string{"closest", "near"}, 0},
		{"distanceRange", bson.D{{"point", bson.D{{"$near", bson.D{
			{"$geometry", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}},
			{"$minDistance", 50000}, {"$maxDistance", 250000},
		}}}}}, nil, []string{"near"}, 0},
		{"directPoint", bson.D{{"point", bson.D{{"$near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"$maxDistance", 250000}}}}, nil, []string{"closest", "near"}, 0},
		{"geometryArray", bson.D{{"point", bson.D{{"$nearSphere", bson.D{{"$geometry", bson.A{0, 0}}}}}}}, nil, nil, 2},
		{"geometryLine", bson.D{{"point", bson.D{{"$near", bson.D{{"$geometry", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{0, 0}, bson.A{1, 0}}}}}}}}}}, nil, nil, 2},
		{"geoNearAlias", bson.D{{"point", bson.D{{"$geoNear", geo}}}}, nil, []string{"closest", "near"}, 0},
		{"legacySphere", legacy, nil, []string{"closest", "near"}, 0},
		{"legacyNear", bson.D{{"point", bson.D{{"$near", bson.A{0, 0}}}}}, nil, nil, 291},
		{"and", bson.D{{"$and", bson.A{query, bson.D{{"active", true}}}}}, nil, []string{"near"}, 0},
		{"singleOr", bson.D{{"$or", bson.A{query}}}, nil, []string{"closest", "near"}, 0},
		{"or", bson.D{{"$or", bson.A{query, bson.D{{"active", true}}}}}, nil, nil, 2},
		{"two", bson.D{{"$and", bson.A{query, legacy}}}, nil, nil, 2},
		{"explicitIndex", query, name, []string{"closest", "near"}, 0},
		{"keyPatternHint", query, bson.D{{"point", "2dsphere"}}, []string{"closest", "near"}, 0},
		{"wrongIndex", query, "_id_", nil, 291},
		{"natural", query, bson.D{{"$natural", 1}}, nil, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			opts := options.Find()
			if test.hint != nil {
				opts.SetHint(test.hint)
			}
			cursor, err := collection.Find(ctx, test.filter, opts)
			if test.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, test.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			ids := make([]string, len(rows))
			for i, row := range rows {
				ids[i] = row.ID
			}
			require.Equal(t, test.ids, ids)
		})
	}
	t.Run("getMore", func(t *testing.T) {
		cursor, err := collection.Find(ctx, legacy, options.Find().SetBatchSize(1))
		require.NoError(t, err)
		defer cursor.Close(ctx)
		require.NotZero(t, cursor.ID())

		var ids []string
		for cursor.Next(ctx) {
			var row struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.Decode(&row))
			ids = append(ids, row.ID)
		}
		require.NoError(t, cursor.Err())
		require.Equal(t, []string{"closest", "near"}, ids)
	})
	t.Run("missingCollection", func(t *testing.T) {
		missing := collection.Database().Collection(collection.Name() + "_missing")
		cursor, err := missing.Find(ctx, query)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Empty(t, rows)
	})
	t.Run("compoundIndex", func(t *testing.T) {
		compound := collection.Database().Collection(collection.Name() + "_compound")
		_, err := compound.InsertMany(ctx, []any{
			bson.D{{"_id", "own"}, {"tenant", "one"}, {"point", bson.A{1, 0}}},
			bson.D{{"_id", "other"}, {"tenant", "two"}, {"point", bson.A{0, 0}}},
		})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, compound.Drop(ctx)) })
		_, err = compound.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"point", "2dsphere"}}})
		require.NoError(t, err)

		scoped := append(bson.D{{"tenant", "one"}}, query...)
		cursor, err := compound.Find(ctx, scoped, options.Find().SetProjection(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{{"_id": "own"}}, rows)

		_, err = compound.Find(ctx, query)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 291, commandErr.Code)
	})
	t.Run("partialIndex", func(t *testing.T) {
		partial := collection.Database().Collection(collection.Name() + "_partial")
		_, err := partial.InsertMany(ctx, []any{
			bson.D{{"_id", "active"}, {"active", true}, {"point", bson.A{1, 0}}},
			bson.D{{"_id", "inactive"}, {"active", false}, {"point", bson.A{0, 0}}},
		})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, partial.Drop(ctx)) })
		active := bson.D{{"active", true}}
		_, err = partial.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"point", "2dsphere"}}, Options: options.Index().SetPartialFilterExpression(active),
		})
		require.NoError(t, err)

		scoped := bson.D{{"$and", bson.A{query, active}}}
		cursor, err := partial.Find(ctx, scoped, options.Find().SetProjection(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{{"_id": "active"}}, rows)

		_, err = partial.Find(ctx, query)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 291, commandErr.Code)
	})
	t.Run("hiddenIndex", func(t *testing.T) {
		hidden := collection.Database().Collection(collection.Name() + "_hidden")
		name, err := hidden.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"point", "2dsphere"}}, Options: options.Index().SetHidden(true),
		})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, hidden.Drop(ctx)) })
		_, err = hidden.Find(ctx, query)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 291, commandErr.Code)

		_, err = hidden.Find(ctx, query, options.Find().SetHint(name))
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 2, commandErr.Code)
		require.Contains(t, commandErr.Message, "hint provided does not correspond to an existing index")
	})
	t.Run("emptyCollection", func(t *testing.T) {
		name := collection.Name() + "_empty"
		db := collection.Database()
		require.NoError(t, db.CreateCollection(ctx, name))
		empty := db.Collection(name)
		t.Cleanup(func() { require.NoError(t, empty.Drop(ctx)) })

		_, err := empty.Find(ctx, query)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 291, commandErr.Code)

		_, err = empty.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
		require.NoError(t, err)
		cursor, err := empty.Find(ctx, query)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Empty(t, rows)
	})
	t.Run("explain", func(t *testing.T) {
		find := bson.D{{"find", collection.Name()}, {"filter", query}, {"skip", 1}, {"limit", 1}}
		command := bson.D{{"explain", find}, {"verbosity", "executionStats"}}
		var report struct {
			ExecutionStats struct {
				Returned int64 `bson:"nReturned"`
			} `bson:"executionStats"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, command).Decode(&report))
		require.EqualValues(t, 1, report.ExecutionStats.Returned)
		find = append(find, bson.E{Key: "hint", Value: "_id_"})
		command = bson.D{{"explain", find}, {"verbosity", "queryPlanner"}}
		var commandErr mongo.CommandError
		require.ErrorAs(t, collection.Database().RunCommand(ctx, command).Err(), &commandErr)
		require.EqualValues(t, 291, commandErr.Code)
	})

	t.Run("planar", func(t *testing.T) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2d"}}})
		require.NoError(t, err)
		filter := bson.D{{"point", bson.D{{"$near", bson.A{0, 0}}, {"$maxDistance", 2}}}}
		cursor, err := collection.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", -1}}).
			SetSkip(1).SetLimit(1).SetProjection(bson.D{{"active", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{{"_id": "closest", "active": false}}, rows)

		legacyTriple := bson.D{{"point", bson.D{{"$near", bson.A{0, 0, 2}}}}}
		count, err := collection.Find(ctx, legacyTriple)
		require.NoError(t, err)
		rows = nil
		require.NoError(t, count.All(ctx, &rows))
		require.Len(t, rows, 2)
		explicit := bson.D{{"point", bson.D{{"$near", bson.A{0, 0, 2}}, {"$maxDistance", 4}}}}
		cursor, err = collection.Find(ctx, explicit)
		require.NoError(t, err)
		rows = nil
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 3)

		reversed := bson.D{{"point", bson.D{{"$maxDistance", 4}, {"$near", bson.A{0, 0, 2}}}}}
		_, err = collection.Find(ctx, reversed)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 2, commandErr.Code)
	})
}
