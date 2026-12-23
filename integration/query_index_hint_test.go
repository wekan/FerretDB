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
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("named and key-pattern hints require SQLite, MySQL, or MongoDB")
	}
	ctx, collection := setup.Setup(t)
	db := collection.Database()
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 14, "group": "keep", "ordinal": 2},
		bson.M{"_id": 15, "group": "skip", "ordinal": 1},
		bson.M{"_id": 16, "group": "keep", "ordinal": 4},
		bson.M{"_id": 17, "group": "unset"},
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
			if setup.IsSQLite(t) || setup.IsMySQL(t) {
				require.Equal(t, []string{"by_ordinal"}, explain.Stats.Indexes)
			}
		})
	}

	t.Run("count and aggregation hints", func(t *testing.T) {
		command := bson.D{
			{Key: "count", Value: collection.Name()},
			{Key: "query", Value: bson.M{"group": "keep"}},
			{Key: "hint", Value: "by_ordinal"},
		}
		var response struct{ N int64 }
		require.NoError(t, db.RunCommand(ctx, command).Decode(&response))
		require.EqualValues(t, 2, response.N)

		n, err := collection.CountDocuments(ctx, bson.M{}, options.Count().SetHint(compound))
		require.NoError(t, err)
		require.EqualValues(t, 4, n)
	})

	t.Run("scan includes missing index keys", func(t *testing.T) {
		command := bson.D{{Key: "find", Value: collection.Name()}, {Key: "hint", Value: compound}}
		cursor, err := db.RunCommandCursor(ctx, command)
		require.NoError(t, err)
		var rows []struct {
			ID int `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []int
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		require.ElementsMatch(t, []int{14, 15, 16, 17}, ids)

		if setup.IsMySQL(t) {
			var explain struct {
				Stats struct {
					Indexes []string `bson:"indexesUsed"`
				} `bson:"executionStats"`
			}
			require.NoError(t, db.RunCommand(ctx, bson.D{{Key: "explain", Value: command},
				{Key: "verbosity", Value: "executionStats"}}).Decode(&explain))
			require.Equal(t, []string{"by_ordinal"}, explain.Stats.Indexes)
		}
	})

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

func TestFindIndexHintOrder(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 40, "a": 10},
		bson.M{"_id": 10, "a": "2"},
		bson.M{"_id": 20, "a": 2},
		bson.M{"_id": 30, "a": bson.A{1, 21, 12}},
		bson.M{"_id": 50},
		bson.M{"_id": 60, "a": bson.A{}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name        string
		direction   int
		skip, limit int64
		sort        bson.D
		ids         []int
	}{
		{name: "ascending", direction: 1, ids: []int{60, 50, 30, 20, 40, 10}},
		{name: "descending", direction: -1, ids: []int{10, 30, 40, 20, 50, 60}},
		{name: "skip and limit", direction: -1, skip: 1, limit: 2, ids: []int{30, 40}},
		{name: "limit without skip", direction: -1, limit: 1, ids: []int{10}},
		{name: "explicit sort", direction: -1, sort: bson.D{{Key: "_id", Value: 1}}, limit: 2, ids: []int{10, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hint := bson.D{{Key: "a", Value: tc.direction}}
			_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: hint})
			require.NoError(t, err)
			options := options.Find().SetHint(hint).SetProjection(bson.M{"_id": 1}).
				SetBatchSize(1).SetSkip(tc.skip).SetLimit(tc.limit)
			if tc.sort != nil {
				options.SetSort(tc.sort)
			}
			cursor, err := coll.Find(ctx, bson.D{}, options)
			require.NoError(t, err)
			var rows []struct {
				ID int `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []int
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.Equal(t, tc.ids, ids)
		})
	}
}

func TestFindPartialIndexHint(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires partial index hints")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "rank": 1, "score": 0},
		bson.M{"_id": 2, "rank": 3, "score": 9},
		bson.M{"_id": 3, "rank": 2, "score": 5},
		bson.M{"_id": 4, "rank": 4},
	})
	require.NoError(t, err)
	key := bson.D{{"rank", 1}}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: options.Index().SetName("qualified").SetPartialFilterExpression(bson.M{"score": bson.M{"$gte": 5}})})
	require.NoError(t, err)
	check := func(filter bson.M, opts *options.FindOptions, want ...int32) {
		t.Helper()
		cur, err := c.Find(ctx, filter, opts)
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cur.All(ctx, &docs))
		var ids []int32
		for _, doc := range docs {
			ids = append(ids, doc["_id"].(int32))
		}
		require.Equal(t, want, ids)
	}
	for _, hint := range []any{"qualified", key} {
		check(bson.M{}, options.Find().SetHint(hint), 3, 2)
		check(bson.M{"rank": 1}, options.Find().SetHint(hint))
		check(bson.M{}, options.Find().SetHint(hint).SetSkip(1).SetLimit(1), 2)
		check(bson.M{}, options.Find().SetHint(hint).SetMin(bson.D{{"rank", 3}}).SetMax(bson.D{{"rank", 5}}), 2)
	}
	ordered := options.Find().SetSort(bson.D{{"rank", 1}})
	check(bson.M{"rank": bson.M{"$gte": 1}}, ordered, 1, 3, 2, 4)
	check(bson.M{"rank": bson.M{"$gte": 1}, "score": bson.M{"$gte": 6}}, ordered, 2)
	check(bson.M{"rank": bson.M{"$gte": 1}, "score": bson.M{"$gte": 0}}, ordered, 1, 3, 2)

	if setup.IsSQLite(t) || setup.IsSQLStore(t) {
		for _, minimum := range []int{0, 6} {
			filter := bson.M{"rank": 2, "score": bson.M{"$gte": minimum}}
			var plan bson.Raw
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&plan))
			planner := plan.Lookup("queryPlanner").String()
			if minimum >= 5 {
				require.Contains(t, planner, "qualified")
			} else {
				require.NotContains(t, planner, "qualified")
			}
		}
	}
	mod := func(option string, value bool) error {
		return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "qualified", option: value}}}).Err()
	}
	hinted := options.Find().SetHint("qualified")
	require.NoError(t, mod("prepareUnique", true))
	_, err = c.UpdateByID(ctx, 1, bson.M{"$set": bson.M{"score": 7}})
	require.NoError(t, err)
	check(bson.M{}, hinted, 1, 3, 2)
	require.NoError(t, mod("prepareUnique", false))
	_, err = c.UpdateByID(ctx, 3, bson.M{"$unset": bson.M{"score": ""}})
	require.NoError(t, err)
	check(bson.M{}, hinted, 1, 2)
	require.NoError(t, mod("prepareUnique", true))
	require.NoError(t, mod("unique", true))
	check(bson.M{}, hinted, 1, 2)
	require.NoError(t, mod("hidden", true))
	_, err = c.Find(ctx, bson.M{}, hinted)
	require.Error(t, err)
	require.NoError(t, mod("hidden", false))
	check(bson.M{}, hinted, 1, 2)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"bad", 1}}, Options: options.Index().SetPartialFilterExpression(bson.M{"score": bson.M{"$exists": false}})})
	require.Error(t, err)
}

func TestFindPartialIndexPlanning(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("shared SQL partial index planning")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "profile": bson.M{"tenant": 7, "active": false}},
		bson.M{"_id": 2, "profile": bson.M{"tenant": 7, "active": true}},
		bson.M{"_id": 3, "profile": bson.M{"tenant": 8, "active": true}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"profile.tenant", 1}}, Options: options.Index().SetName("active_tenant").SetPartialFilterExpression(bson.M{"profile.active": true})})
	require.NoError(t, err)
	check := func(filter bson.M, indexed bool, want ...int32) {
		t.Helper()
		cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var docs []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cur.All(ctx, &docs))
		var ids []int32
		for _, doc := range docs {
			ids = append(ids, doc.ID)
		}
		require.Equal(t, want, ids)
		if setup.IsSQLStore(t) {
			var plan bson.Raw
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&plan))
			planner := plan.Lookup("queryPlanner").String()
			if indexed {
				require.Contains(t, planner, "active_tenant")
			} else {
				require.NotContains(t, planner, "active_tenant")
			}
		}
	}
	eligible := bson.M{"profile.tenant": 7, "profile.active": true}
	check(eligible, true, 2)
	check(bson.M{"profile.tenant": 7}, false, 1, 2)
	check(bson.M{"profile.tenant": 7, "profile.active": false}, false, 1)
	check(bson.M{"profile.active": true}, false, 2, 3)
	for _, hidden := range []bool{true, false} {
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "active_tenant", "hidden": hidden}}}).Err())
		check(eligible, !hidden, 2)
	}
}

func TestFindPartialIndexExists(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires partial index reads")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "rank": 1},
		bson.M{"_id": 2, "rank": 2, "v": nil},
		bson.M{"_id": 3, "rank": 3, "v": 6},
		bson.M{"_id": 4, "rank": 4, "v": bson.A{7}},
		bson.M{"_id": 5, "rank": 5, "v": "abc"},
	})
	require.NoError(t, err)
	create := func(pred any) error {
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"rank", 1}}, Options: options.Index().SetName("present").SetPartialFilterExpression(bson.M{"v": pred})})
		return err
	}
	for _, tc := range []struct {
		pred any
		code int
	}{
		{bson.M{"$exists": 0}, 67}, {bson.M{"$exists": nil}, 67}, {bson.M{"$in": 1}, 2}, {bson.M{"$type": bson.A{}}, 9},
	} {
		var ce mongo.CommandError
		require.ErrorAs(t, create(tc.pred), &ce)
		require.EqualValues(t, tc.code, ce.Code)
	}
	require.NoError(t, create(bson.M{"$exists": 1}))
	check := func(pred any, use bool, want ...int32) {
		t.Helper()
		filter := bson.M{"rank": bson.M{"$gt": 0}, "v": pred}
		cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.M{"_id": 1}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, want, ids, "%v", pred)
		if setup.IsMongoDB(t) {
			return
		}
		var plan bson.Raw
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&plan))
		planner := plan.Lookup("queryPlanner").String()
		if use {
			require.Contains(t, planner, "present", "%v", pred)
		} else {
			require.NotContains(t, planner, "present", "%v", pred)
		}
	}
	check(bson.M{"$exists": true}, true, 2, 3, 4, 5)
	check(bson.M{"$exists": "false"}, true, 2, 3, 4, 5)
	check(bson.M{"$exists": 0}, false, 1)
	check(bson.M{"$ne": nil}, true, 3, 4, 5)
	check(bson.M{"$ne": 6}, false, 1, 2, 4, 5)
	check(bson.M{"$nin": bson.A{nil, 6}}, true, 4, 5)
	check(bson.M{"$not": bson.M{"$eq": nil}}, true, 3, 4, 5)
	check(bson.M{"$in": bson.A{nil, 6}}, false, 1, 2, 3)
	check(bson.M{"$in": bson.A{6, 7}}, true, 3, 4)
	check(bson.M{"$size": 1}, true, 4)
	check(bson.M{"$elemMatch": bson.M{"$eq": 7}}, true, 4)
	check(bson.M{"$mod": bson.A{2, 0}}, true, 3)
	check(nil, false, 1, 2)
	_, err = c.InsertMany(ctx, []any{
		bson.M{"_id": 6, "seq": 1, "a": bson.A{}},
		bson.M{"_id": 7, "seq": 2, "a": bson.A{bson.M{"b": 1}}},
		bson.M{"_id": 8, "seq": 3, "a": bson.A{bson.M{"b": nil}}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"seq", 1}}, Options: options.Index().SetName("nested_present").SetPartialFilterExpression(bson.M{"a.b": bson.M{"$exists": true}})})
	require.NoError(t, err)
	cur, err := c.Find(ctx, bson.M{"seq": bson.M{"$gt": 0}, "a.b": bson.M{"$ne": nil}}, options.Find().SetSort(bson.M{"seq": 1}))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 2)
	require.EqualValues(t, 6, docs[0]["_id"])
	require.EqualValues(t, 7, docs[1]["_id"])

}

func TestFindCompositeBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	values := bson.A{bson.A{1}, bson.A{2}, bson.A{3}, bson.A{}, bson.A{bson.A{1}}, bson.A{bson.A{2}}, bson.A{bson.A{3}}, bson.A{1, bson.A{2}}, bson.A{3, bson.A{1}}, bson.M{"a": bson.A{1}}, bson.M{"a": bson.A{2}}, bson.A{bson.M{"a": bson.A{1}}}, bson.M{"a": 1}, bson.A{bson.A{bson.A{1}}}}
	var docs []any
	for i, v := range values {
		docs = append(docs, bson.M{"_id": i + 1, "v": v})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	check := func(op string, bound any, want ...int32) {
		t.Helper()
		cur, err := c.Find(ctx, bson.M{"v": bson.M{op: bound}}, options.Find().SetSort(bson.M{"_id": 1}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, want, ids, "%s %v", op, bound)
	}
	check("$eq", bson.A{2}, 2, 6, 8)
	check("$lt", bson.A{2}, 1, 4, 5, 8, 9)
	check("$gte", bson.A{2}, 2, 3, 5, 6, 7, 8, 9, 12, 14)
	check("$gt", bson.A{2}, 3, 5, 6, 7, 9, 12, 14)
	check("$lte", bson.A{2}, 1, 2, 4, 5, 6, 8, 9)
	check("$eq", bson.A{bson.A{2}}, 6)
	check("$gte", bson.A{bson.A{2}}, 6, 7, 14)
	check("$lt", bson.M{"a": bson.A{2}}, 10, 12, 13)
	check("$gte", bson.M{"a": bson.A{2}}, 11)
}
