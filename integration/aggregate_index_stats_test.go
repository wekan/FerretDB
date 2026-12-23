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
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateIndexStats(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	docs := make([]any, 768)
	for i := range docs {
		docs[i] = bson.M{"_id": i, "value": "v" + strconv.Itoa(i), "padding": "large enough to exercise indexed selection"}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"value", 1}}, Options: options.Index().SetName("value_index"),
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		pipeline bson.A
		code     int32
	}{
		{"WrongPosition", bson.A{bson.M{"$match": bson.M{}}, bson.M{"$indexStats": bson.M{}}}, 40602},
		{"UnknownOption", bson.A{bson.M{"$indexStats": bson.M{"wrong": true}}}, 28803},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, tc.pipeline)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}

	source := bson.M{"$indexStats": bson.M{}}
	if !setup.IsMongoDB(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsHANA(t) {
		_, err := collection.Aggregate(ctx, bson.A{source})
		require.ErrorContains(t, err, "native index usage counters")
		return
	}

	type stats struct {
		Name     string
		Key      bson.D
		Spec     bson.M
		Host     string
		Accesses struct {
			Ops   int64
			Since time.Time
		}
	}

	list := func() ([]stats, error) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			source,
			bson.M{"$match": bson.M{"name": "value_index"}},
		}, options.Aggregate().SetBatchSize(1))
		if err != nil {
			return nil, err
		}
		var records []stats
		err = cursor.All(ctx, &records)
		return records, err
	}

	if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsMongoDB(t) {
		require.NoError(t, collection.FindOne(ctx, bson.M{"value": "v500"}, options.FindOne().SetHint("value_index")).Err())
	}

	initial, err := list()
	if setup.IsMySQL(t) && err != nil {
		var commandErr mongo.CommandError
		if errors.As(err, &commandErr) && strings.Contains(commandErr.Message, "native index usage counters") {
			t.Skip("requires MySQL Performance Schema with table I/O instrumentation")
		}
	}
	require.NoError(t, err)
	require.Len(t, initial, 1)
	require.Equal(t, "value_index", initial[0].Name)
	require.Equal(t, bson.D{{"value", int32(1)}}, initial[0].Key)
	require.Equal(t, "value_index", initial[0].Spec["name"])
	require.NotEmpty(t, initial[0].Host)
	require.GreaterOrEqual(t, initial[0].Accesses.Ops, int64(0))

	if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsMongoDB(t) {
		require.Equal(t, int64(1), initial[0].Accesses.Ops)
		require.False(t, initial[0].Accesses.Since.IsZero())
	}

	// Filtering by value can only use the named secondary index.
	require.Eventually(t, func() bool {
		if err := collection.FindOne(ctx, bson.M{"value": "v500"}, options.FindOne().SetSort(bson.M{"value": 1})).Err(); err != nil {
			return false
		}
		records, err := list()
		return err == nil && len(records) == 1 && records[0].Accesses.Ops > initial[0].Accesses.Ops
	}, 5*time.Second, 80*time.Millisecond)

	if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsHANA(t) {
		before, err := list()
		require.NoError(t, err)
		require.Len(t, before, 1)

		require.NoError(t, collection.FindOne(ctx, bson.M{"value": "v500"}).Err())
		after, err := list()
		require.NoError(t, err)
		require.Len(t, after, 1)
		require.Equal(t, before[0].Accesses.Ops+1, after[0].Accesses.Ops)

		require.NoError(t, collection.FindOne(ctx, bson.M{"padding": "large enough to exercise indexed selection"}).Err())
		scan, err := list()
		require.NoError(t, err)
		require.Len(t, scan, 1)
		require.Equal(t, after[0].Accesses.Ops, scan[0].Accesses.Ops)
	}

	if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsMongoDB(t) {
		before, err := list()
		require.NoError(t, err)
		filter := bson.M{"value": "v500"}
		for _, verbosity := range []string{"queryPlanner", "executionStats", "allPlansExecution"} {
			command := bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "find", Value: collection.Name()},
					{Key: "filter", Value: filter},
					{Key: "hint", Value: "value_index"},
				}},
				{Key: "verbosity", Value: verbosity},
			}
			require.NoError(t, collection.Database().RunCommand(ctx, command).Err())
		}
		counted, err := collection.CountDocuments(ctx, bson.M{})
		require.NoError(t, err)
		require.EqualValues(t, len(docs), counted)
		counted, err = collection.EstimatedDocumentCount(ctx)
		require.NoError(t, err)
		require.EqualValues(t, len(docs), counted)

		after, err := list()
		require.NoError(t, err)
		require.Equal(t, before[0].Accesses.Ops, after[0].Accesses.Ops)

		counted, err = collection.CountDocuments(ctx, filter, options.Count().SetHint("value_index"))
		require.NoError(t, err)
		require.EqualValues(t, 1, counted)
		after, err = list()
		require.NoError(t, err)
		require.Equal(t, before[0].Accesses.Ops+1, after[0].Accesses.Ops)
	}

	if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsMongoDB(t) {
		before, err := list()
		require.NoError(t, err)
		require.Len(t, before, 1)
		want := before[0].Accesses.Ops
		check := func(increment int64) {
			t.Helper()
			want += increment
			after, err := list()
			require.NoError(t, err)
			require.Len(t, after, 1)
			require.Equal(t, want, after[0].Accesses.Ops)
		}

		update := bson.M{"$set": bson.M{"padding": "updated"}}
		result, err := collection.UpdateOne(ctx, bson.M{"value": "v500"}, update)
		require.NoError(t, err)
		require.EqualValues(t, 1, result.ModifiedCount)
		check(1)
		result, err = collection.UpdateOne(ctx, bson.M{"value": "missing"}, update)
		require.NoError(t, err)
		require.Zero(t, result.MatchedCount)
		check(1)
		require.NoError(t, collection.FindOneAndUpdate(ctx, bson.M{"value": "v501"}, update).Err())
		check(1)
		deleted, err := collection.DeleteOne(ctx, bson.M{"value": "v502"})
		require.NoError(t, err)
		require.EqualValues(t, 1, deleted.DeletedCount)
		check(1)

		_, err = collection.InsertOne(ctx, bson.M{"_id": 1000, "value": "inserted"})
		require.NoError(t, err)
		check(0)
	}

	if setup.IsSQLite(t) || setup.IsMongoDB(t) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{Key: "items.value", Value: 1}}, Options: options.Index().SetName("items_index"),
		})
		require.NoError(t, err)
		_, err = collection.InsertMany(ctx, []any{
			bson.M{"_id": "array", "items": bson.A{bson.M{"value": "match"}}},
			bson.M{"_id": "direct"},
		})
		require.NoError(t, err)
		readOps := func() map[string]int64 {
			t.Helper()
			cur, err := collection.Aggregate(ctx, bson.A{source})
			require.NoError(t, err)
			var records []stats
			require.NoError(t, cur.All(ctx, &records))
			ops := make(map[string]int64, len(records))
			for _, record := range records {
				ops[record.Name] = record.Accesses.Ops
			}
			require.Contains(t, ops, "_id_")
			require.Contains(t, ops, "items_index")
			return ops
		}
		filter := bson.M{"items": bson.M{"$elemMatch": bson.M{"value": "match"}}}
		before := readOps()
		require.NoError(t, collection.FindOne(ctx, filter).Err())
		after := readOps()
		require.Equal(t, before["_id_"], after["_id_"])
		require.Equal(t, before["items_index"]+1, after["items_index"])

		cur, err := collection.Find(ctx, bson.M{"$or": bson.A{filter, bson.M{"_id": "direct"}}})
		require.NoError(t, err)
		var matches []bson.M
		require.NoError(t, cur.All(ctx, &matches))
		require.Len(t, matches, 2)
		mixed := readOps()
		require.Equal(t, after["_id_"]+1, mixed["_id_"])
		require.Equal(t, after["items_index"]+1, mixed["items_index"])
	}

	_, err = collection.Indexes().DropOne(ctx, "value_index")
	require.NoError(t, err)
	result, err := list()
	require.NoError(t, err)
	require.Empty(t, result)
	if setup.IsSQLite(t) || setup.IsSQLStore(t) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"value", 1}}, Options: options.Index().SetName("value_index"),
		})
		require.NoError(t, err)
		recreated, err := list()
		require.NoError(t, err)
		require.Len(t, recreated, 1)
		require.Equal(t, int64(0), recreated[0].Accesses.Ops)
		require.False(t, recreated[0].Accesses.Since.Before(initial[0].Accesses.Since))
	}
}

func TestCollModIndexVisibility(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) {
		t.Skip("requires index visibility edits")
	}
	ctx, c := setup.Setup(t)
	key := bson.D{{"value", 1}}
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: options.Index().SetName("idx").SetUnique(true)})
	require.NoError(t, err)
	filter := bson.M{"value": "sample"}
	_, err = c.InsertOne(ctx, filter)
	require.NoError(t, err)
	if setup.IsPostgreSQL(t) {
		docs := make([]any, 768)
		for i := range docs {
			docs[i] = bson.M{"value": "item" + strconv.Itoa(i), "padding": "make the indexed predicate selective"}
		}
		_, err = c.InsertMany(ctx, docs)
		require.NoError(t, err)
	}
	mod := func(spec bson.M) (bson.M, error) {
		var reply bson.M
		err := c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", spec}}).Decode(&reply)
		return reply, err
	}
	indexStats := func(name string, hidden bool, ops int64) int64 {
		t.Helper()
		read := func() int64 {
			rows, err := c.Aggregate(ctx, bson.A{bson.M{"$indexStats": bson.M{}}, bson.M{"$match": bson.M{"name": name}}})
			require.NoError(t, err)
			var data []struct {
				Spec     struct{ Hidden bool }
				Accesses struct{ Ops int64 }
			}
			require.NoError(t, rows.All(ctx, &data))
			require.Len(t, data, 1)
			require.Equal(t, hidden, data[0].Spec.Hidden)
			return data[0].Accesses.Ops
		}
		if setup.IsPostgreSQL(t) && ops == -1 {
			// PostgreSQL publishes scan statistics asynchronously.
			for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
				if n := read(); n > 0 {
					return n
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		n := read()
		if ops == -1 {
			require.Positive(t, n)
		} else {
			require.Equal(t, ops, n)
		}
		return n
	}
	stats := func(hidden bool, ops int64) int64 { return indexStats("idx", hidden, ops) }
	hint := options.FindOne().SetHint("idx")
	require.NoError(t, c.FindOne(ctx, filter, hint).Err())
	// Native counters measure physical fetches or scans. Capture the
	// published value before the no-op and compare it exactly afterwards.
	want := int64(1)
	if setup.IsMySQL(t) || setup.IsPostgreSQL(t) {
		want = -1
	}
	before := stats(false, want)
	reply, err := mod(bson.M{"name": "idx", "hidden": false})
	require.NoError(t, err)
	require.NotContains(t, reply, "hidden_old")
	require.NotContains(t, reply, "hidden_new")
	stats(false, before)
	for _, spec := range []bson.M{
		{"name": "_id_", "hidden": true}, {"name": "missing", "hidden": true},
		{"name": "idx", "hidden": "yes"}, {"name": "idx", "hidden": true, "expireAfterSeconds": -1},
	} {
		_, err = mod(spec)
		require.Error(t, err)
	}
	stats(false, before)
	reply, err = mod(bson.M{"keyPattern": key, "hidden": true})
	require.NoError(t, err)
	require.Equal(t, false, reply["hidden_old"])
	require.Equal(t, true, reply["hidden_new"])
	require.NotContains(t, reply, "expireAfterSeconds_new")
	require.Error(t, c.FindOne(ctx, filter, hint).Err())
	require.NoError(t, c.FindOne(ctx, filter).Err())
	if setup.IsPostgreSQL(t) {
		var plan bson.Raw
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&plan))
		require.Contains(t, plan.String(), "Seq Scan")
		require.NotContains(t, plan.String(), "Index Name")
		require.NoError(t, c.FindOne(ctx, filter, options.FindOne().SetSort(bson.D{{"$natural", -1}})).Err())
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"other", 1}}, Options: options.Index().SetName("visible")})
		require.NoError(t, err)
		_, err = c.InsertOne(ctx, bson.M{"value": "during", "other": "lookup"})
		require.NoError(t, err)
		mixed := bson.M{"$and": bson.A{bson.M{"value": "during"}, bson.M{"other": "lookup"}}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", mixed}}}}).Decode(&plan))
		require.Contains(t, plan.String(), "_visible_")
		require.NoError(t, c.FindOne(ctx, mixed, options.FindOne().SetHint("visible")).Err())
		indexStats("visible", false, -1)
		require.ErrorIs(t, c.FindOne(ctx, bson.M{"value": "sample", "other": "lookup"}).Err(), mongo.ErrNoDocuments)
		require.NoError(t, c.FindOne(ctx, bson.M{"$or": bson.A{filter, bson.M{"other": "missing"}}}).Err())
	}
	if setup.IsMySQL(t) {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"other", 1}}, Options: options.Index().SetName("visible")})
		require.NoError(t, err)
		_, err = c.InsertOne(ctx, bson.M{"value": "during", "other": "lookup"})
		require.NoError(t, err)
		require.NoError(t, c.FindOne(ctx, bson.M{"other": "lookup"}, options.FindOne().SetHint("visible")).Err())
		rows, err := c.Aggregate(ctx, bson.A{bson.M{"$indexStats": bson.M{}}, bson.M{"$match": bson.M{"name": "visible", "accesses.ops": bson.M{"$gt": 0}}}})
		require.NoError(t, err)
		var hits []bson.Raw
		require.NoError(t, rows.All(ctx, &hits))
		require.Len(t, hits, 1)
		require.Error(t, c.FindOne(ctx, filter, options.FindOne().SetHint(key)).Err())
	}
	stats(true, 0)
	_, err = c.InsertOne(ctx, filter)
	require.True(t, mongo.IsDuplicateKeyError(err))
	reply, err = mod(bson.M{"name": "idx", "hidden": false, "expireAfterSeconds": 3600})
	require.NoError(t, err)
	require.Equal(t, true, reply["hidden_old"])
	require.Equal(t, false, reply["hidden_new"])
	require.EqualValues(t, 3600, reply["expireAfterSeconds_new"])
	stats(false, 0)
	require.NoError(t, c.FindOne(ctx, filter, hint).Err())
	stats(false, want)
	if setup.IsMySQL(t) {
		require.NoError(t, c.FindOne(ctx, bson.M{"value": "during"}, hint).Err())
	}
}

func TestCollModUniqueConversion(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires staged uniqueness")
	}
	ctx, c := setup.Setup(t)
	key := bson.D{{"tenant", 1}, {"value", 1}}
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: options.Index().SetName("candidate")})
	require.NoError(t, err)
	add := func(id int, v any) error {
		_, err := c.InsertOne(ctx, bson.M{"_id": id, "tenant": "a", "value": v})
		return err
	}
	require.NoError(t, add(1, bson.A{1, 1, 2}))
	require.NoError(t, add(2, 1))
	mod := func(option string, value, dry bool) (bson.M, error) {
		spec := bson.M{"name": "candidate", option: value}
		if option == "prepareUnique" {
			delete(spec, "name")
			spec["keyPattern"] = key
		}
		cmd := bson.D{{"collMod", c.Name()}, {"index", spec}}
		if dry {
			cmd = append(cmd, bson.E{"dryRun", true})
		}
		var reply bson.M
		err := c.Database().RunCommand(ctx, cmd).Decode(&reply)
		return reply, err
	}
	stats := func(prepared, unique bool, want int64) {
		t.Helper()
		if setup.IsSQLStore(t) || setup.IsPostgreSQL(t) || setup.IsMySQL(t) {
			cur, err := c.Indexes().List(ctx)
			require.NoError(t, err)
			var data []struct {
				Name                  string
				PrepareUnique, Unique bool
			}
			require.NoError(t, cur.All(ctx, &data))
			for _, spec := range data {
				if spec.Name == "candidate" {
					require.Equal(t, prepared, spec.PrepareUnique)
					require.Equal(t, unique, spec.Unique)
					return
				}
			}
			t.Fatal("missing candidate")
		}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$indexStats": bson.M{}}, bson.M{"$match": bson.M{"name": "candidate"}}})
		require.NoError(t, err)
		var data []struct {
			Spec     struct{ PrepareUnique, Unique bool }
			Accesses struct{ Ops int64 }
		}
		require.NoError(t, cur.All(ctx, &data))
		require.Len(t, data, 1)
		require.Equal(t, prepared, data[0].Spec.PrepareUnique)
		require.Equal(t, unique, data[0].Spec.Unique)
		require.Equal(t, want, data[0].Accesses.Ops)
	}
	read := func() {
		t.Helper()
		require.NoError(t, c.FindOne(ctx, bson.M{"tenant": "a"}, options.FindOne().SetHint("candidate")).Err())
	}
	var ce mongo.CommandError
	_, err = mod("unique", true, false)
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 72, ce.Code)
	read()
	stats(false, false, 1)
	reply, err := mod("prepareUnique", true, false)
	require.NoError(t, err)
	require.Equal(t, false, reply["prepareUnique_old"])
	require.Equal(t, true, reply["prepareUnique_new"])
	stats(true, false, 0)
	read()
	reply, err = mod("prepareUnique", true, false)
	require.NoError(t, err)
	require.NotContains(t, reply, "prepareUnique_new")
	stats(true, false, 1)
	require.True(t, mongo.IsDuplicateKeyError(add(3, 1.0)))
	_, err = c.UpdateByID(ctx, 1, bson.M{"$set": bson.M{"other": true}})
	require.NoError(t, err)
	for _, dry := range []bool{true, false} {
		_, err = mod("unique", true, dry)
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 359, ce.Code)
		require.Equal(t, "CannotConvertIndexToUnique", ce.Name)
		var report struct{ Violations []struct{ IDs []int } }
		require.NoError(t, bson.Unmarshal(ce.Raw, &report))
		require.Len(t, report.Violations, 1)
		require.ElementsMatch(t, []int{1, 2}, report.Violations[0].IDs)
	}
	reply, err = mod("prepareUnique", false, false)
	require.NoError(t, err)
	require.Equal(t, false, reply["prepareUnique_new"])
	require.NoError(t, add(3, 1))
	_, err = c.DeleteMany(ctx, bson.M{"_id": bson.M{"$in": bson.A{2, 3}}})
	require.NoError(t, err)
	_, err = mod("prepareUnique", true, false)
	require.NoError(t, err)
	read()
	reply, err = mod("unique", true, true)
	require.NoError(t, err)
	require.NotContains(t, reply, "unique_new")
	stats(true, false, 1)
	reply, err = mod("unique", true, false)
	require.NoError(t, err)
	require.Equal(t, true, reply["unique_new"])
	stats(false, true, 0)
	require.True(t, mongo.IsDuplicateKeyError(add(4, 2)))
	require.NoError(t, add(4, 3))
	_, err = c.UpdateByID(ctx, 4, bson.M{"$set": bson.M{"value": 2}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	_, err = c.Indexes().DropOne(ctx, "candidate")
	require.NoError(t, err)
	require.NoError(t, add(5, 2))
}

func TestCollModUniqueKeys(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires staged uniqueness")
	}
	for _, sparse := range []bool{false, true} {
		t.Run("sparse_"+strconv.FormatBool(sparse), func(t *testing.T) {
			ctx, c := setup.Setup(t)
			_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"data.key", 1}}, Options: options.Index().SetName("candidate").SetSparse(sparse)})
			require.NoError(t, err)
			mod := func(option string, value bool) error {
				return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", option: value}}}).Err()
			}
			_, err = c.InsertOne(ctx, bson.M{"_id": 1})
			require.NoError(t, err)
			require.NoError(t, mod("prepareUnique", true))
			_, err = c.InsertOne(ctx, bson.M{"_id": 2, "data": bson.M{"key": nil}})
			if sparse {
				require.NoError(t, err)
			} else {
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			}
			require.NoError(t, mod("unique", true))
			require.NoError(t, mod("unique", true))
			require.Error(t, mod("unique", false))
			_, err = c.InsertOne(ctx, bson.M{"_id": 3, "data": bson.M{"key": nil}})
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			_, err = c.InsertOne(ctx, bson.M{"_id": 4})
			if sparse {
				require.NoError(t, err)
			} else {
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			}
			_, err = c.InsertOne(ctx, bson.M{"_id": 5, "data": bson.M{"key": bson.A{7, 7, 8}}})
			require.NoError(t, err)
			_, err = c.InsertOne(ctx, bson.M{"_id": 6, "data": bson.M{"key": 7.0}})
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
		})
	}
}

func TestCollModUniqueReportLimit(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires staged uniqueness")
	}
	ctx, c := setup.Setup(t)
	// A BSON string _id has ten bytes of element and string overhead.
	// Fill the 8 MiB report budget exactly, cutting off inside group two.
	const budget = 4
	width := (8<<20)/budget - 10
	docs := make([]any, budget+1)
	for i := range docs {
		key := 2
		if i < 2 {
			key = 1
		}
		prefix := strconv.Itoa(999 - i)
		id := prefix + strings.Repeat("x", width-len(prefix))
		docs[i] = bson.M{"_id": id, "value": key}
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", 1}}})
	require.NoError(t, err)
	mod := func(option string, dry bool) error {
		cmd := bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "value_1", option: true}}}
		if dry {
			cmd = append(cmd, bson.E{"dryRun", true})
		}
		return c.Database().RunCommand(ctx, cmd).Err()
	}
	require.NoError(t, mod("prepareUnique", false))
	for _, dry := range []bool{true, false} {
		var ce mongo.CommandError
		require.ErrorAs(t, mod("unique", dry), &ce)
		require.EqualValues(t, 359, ce.Code)
		require.Equal(t, "CannotConvertIndexToUnique", ce.Name)
		require.Contains(t, ce.Message, "Too many conflicting documents")
		var report struct{ Violations []struct{ IDs []string } }
		require.NoError(t, bson.Unmarshal(ce.Raw, &report))
		require.Len(t, report.Violations, 2)
		for i, group := range report.Violations {
			require.Len(t, group.IDs, []int{2, budget - 2}[i])
			for j, id := range group.IDs {
				require.Len(t, id, width)
				require.Equal(t, strconv.Itoa(999-2*i-j), id[:3])
			}
		}
	}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "value_1", "prepareUnique": false}}}).Err())
}

func TestLargeIDConcurrent(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires concurrent inserts")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	// Race both the initial physical conversion and an already converted table.
	for _, prefix := range []string{"initial", "next"} {
		id := prefix + strings.Repeat("x", 8192)
		const writers = 8
		start := make(chan struct{})
		done := make(chan error, writers)
		for range writers {
			go func() {
				<-start
				_, err := c.InsertOne(ctx, bson.M{"_id": id})
				done <- err
			}()
		}
		close(start)
		successes := 0
		for range writers {
			if err := <-done; err == nil {
				successes++
			} else {
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			}
		}
		require.Equal(t, 1, successes)
	}
}

func TestCollModUniqueLargeOwners(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) {
		t.Skip("requires staged uniqueness")
	}
	ctx, c := setup.Setup(t)
	add := func(id string, k int) error {
		_, err := c.InsertOne(ctx, bson.M{"_id": id, "k": k})
		return err
	}
	require.NoError(t, add("8348", 1))
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"k", 1}}, Options: options.Index().SetName("candidate")})
	require.NoError(t, err)
	mod := func(option string) error {
		return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", option: true}}}).Err()
	}
	require.NoError(t, mod("prepareUnique"))
	id := strings.Repeat("x", 1<<20)
	require.NoError(t, add(id, 2))
	// These distinct strings have the same PostgreSQL 16 JSONB hash.
	require.NoError(t, add("260297", 3))
	require.True(t, mongo.IsDuplicateKeyError(add("8348", 4)))
	require.True(t, mongo.IsDuplicateKeyError(add(id, 4)))
	require.True(t, mongo.IsDuplicateKeyError(add(id+"y", 2)))
	_, err = c.UpdateByID(ctx, id, bson.M{"$set": bson.M{"k": 4}})
	require.NoError(t, err)
	require.NoError(t, add(id+"y", 2))
	require.NoError(t, mod("unique"))
	res, err := c.DeleteOne(ctx, bson.M{"_id": id})
	require.NoError(t, err)
	require.EqualValues(t, 1, res.DeletedCount)
	require.NoError(t, add(id, 4))
}

func TestCollModUniqueOversizedFirstID(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires staged uniqueness")
	}
	ctx, c := setup.Setup(t)
	id := strings.Repeat("x", 8<<20)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": id, "value": 1}, bson.M{"_id": 1, "value": 1}})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", 1}}})
	require.NoError(t, err)
	mod := func(option string) error {
		return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "value_1", option: true}}}).Err()
	}
	require.NoError(t, mod("prepareUnique"))
	var ce mongo.CommandError
	require.ErrorAs(t, mod("unique"), &ce)
	require.EqualValues(t, 359, ce.Code)
	require.Contains(t, ce.Message, "Too many conflicting documents")
	var report struct{ Violations []struct{ IDs []string } }
	require.NoError(t, bson.Unmarshal(ce.Raw, &report))
	require.Len(t, report.Violations, 1)
	require.Len(t, report.Violations[0].IDs, 1)
	require.True(t, id == report.Violations[0].IDs[0])
	_, err = c.DeleteOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	require.NoError(t, mod("unique"))
}

func TestCollModUniqueConflictOrder(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires staged uniqueness")
	}
	ctx, c := setup.Setup(t)
	var docs []any
	for i, pair := range [][2]int{{2, 1}, {1, 1}, {1, 2}, {2, 1}, {1, 2}, {1, 1}} {
		docs = append(docs, bson.M{"_id": 10 - i, "tenant": pair[0], "priority": pair[1]})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"priority", -1}}, Options: options.Index().SetName("mixed")})
	require.NoError(t, err)
	mod := func(option string) error {
		return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "mixed", option: true}}}).Err()
	}
	// Move different owners before and after preparation without changing
	// the indexed tuple. Each group must retain its original insertion order.
	touch := func(id int) {
		t.Helper()
		_, err := c.UpdateByID(ctx, id, bson.M{"$set": bson.M{"note": "updated"}})
		require.NoError(t, err)
	}
	touch(8)
	require.NoError(t, mod("prepareUnique"))
	touch(9)
	var ce mongo.CommandError
	require.ErrorAs(t, mod("unique"), &ce)
	require.EqualValues(t, 359, ce.Code)
	var report struct{ Violations []struct{ IDs []int } }
	require.NoError(t, bson.Unmarshal(ce.Raw, &report))
	require.Len(t, report.Violations, 3)
	for i, want := range [][]int{{8, 6}, {9, 5}, {10, 7}} {
		require.Equal(t, want, report.Violations[i].IDs)
	}
}

func TestCollModUniquePartial(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires partial uniqueness")
	}
	for _, direct := range []bool{false, true} {
		t.Run("direct_"+strconv.FormatBool(direct), func(t *testing.T) {
			ctx, c := setup.Setup(t)
			const active = "owner's"
			_, err := c.InsertMany(ctx, []any{
				bson.M{"_id": 1, "k": bson.A{1, 2}, "status": active},
				bson.M{"_id": 2, "k": 2, "status": active},
				bson.M{"_id": 3, "k": 2},
				bson.M{"_id": 4, "k": 2},
			})
			require.NoError(t, err)
			build := func() error {
				_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"k", 1}}, Options: options.Index().SetName("candidate").SetUnique(direct).SetPartialFilterExpression(bson.M{"status": active})})
				return err
			}
			set := func(id int, status string) error {
				_, err := c.UpdateByID(ctx, id, bson.M{"$set": bson.M{"status": status}})
				return err
			}
			mod := func(option string) error {
				return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", option: true}}}).Err()
			}
			if direct {
				err = build()
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, set(2, "inactive"))
				require.NoError(t, build())
			} else {
				require.NoError(t, build())
				require.NoError(t, mod("prepareUnique"))
				require.Error(t, mod("unique"))
				err = set(3, active)
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, set(2, "inactive"))
				require.NoError(t, mod("unique"))
			}
			err = set(3, active)
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			require.NoError(t, c.FindOne(ctx, bson.M{"_id": 3, "status": bson.M{"$exists": false}}).Err())
			require.NoError(t, set(1, "inactive"))
			require.NoError(t, set(3, active))
			_, err = c.InsertOne(ctx, bson.M{"k": 2.0, "status": active})
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			_, err = c.Indexes().DropOne(ctx, "candidate")
			require.NoError(t, err)
			require.NoError(t, set(4, active))
		})
	}
}

func TestCollModUniqueCollation(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires collated unique indexes")
	}
	for _, tc := range []struct {
		name, locale   string
		strength       int
		a, b, distinct string
	}{
		{"caseGreek", "el", 1, "σ", "ς", "Σ"},
		{"caseCyrillic", "ru", 1, "ё", "е", "Ё"},
		{"caseArmenian", "hy", 1, "Ա", "Ա́", "ա"},
		{"caseVietnamese", "vi", 1, "ă", "ắ", "Ắ"},
		{"caseTurkish", "tr", 1, "i", "í", "İ"},
		{"caseChineseWidth", "zh", 2, "Ａ", "A", "a"},
		{"caseFinnish", "fi", 1, "ä", "æ", "Æ"},
		{"casePhonebook", "de@collation=phonebook", 1, "Ä", "Ae", "AE"},
		{"caseEnglishLigature", "en", 1, "Æ", "AE", "Ae"},
		{"casePrimary", "en", 1, "Cafe", "Café", "CAFE"},
		{"caseExpansion", "en", 1, "ß", "ss", "SS"},
		{"spaceNumeric", "en", 3, "v1 2", "v1 02", "v12"},
		{"spaceNumericFourth", "en", 4, "v1 2", "v1 02", "v1  2"},
		{"caseSecondary", "en", 2, "Cafe", "Ｃafe", "CAFE"},
		{"space", "en", 3, "ab", "a b", "a-b"},
		{"spaceFourth", "en", 4, "a b", "a\u00a0b", "ab"},
		{"fourth", "en", 4, "ab", "a\u200bb", "a-b"},
		{"identical", "en", 5, "Café", "Cafe\u0301", "Ca\u200bfé"},
		{"identicalNumeric", "en", 5, "Café2", "Cafe\u03012", "Café02"},
		{"finnish", "fi", 1, "käsi", "KÆSI", "kasi"},
		{"finnishTraditional", "fi@collation=traditional", 1, "v", "W", "x"},
		{"swedish", "sv", 1, "ö", "ø", "o"},
		{"austrianUmlaut", "de_AT@collation=phonebook", 1, "Müller", "MU\u0308LLER", "Mueller"},
		{"austrianSharpS", "de_AT@collation=phonebook", 1, "Straße", "STRAẞE", "Strasse"},
		{"austrianSecondary", "de_AT@collation=phonebook", 2, "ä", "Ä", "ǟ"},
		{"strokeShifted", "zh@collation=stroke", 3, "一二", "一-二", "一三"},
		{"stroke", "zh@collation=stroke", 2, "Ａ", "a", "阿"},
		{"pinyin", "zh_Hant@collation=pinyin", 2, "Ａ", "a", "阿"},
		{"phonebook", "de@collation=phonebook", 1, "Müller", "Mueller", "Muller"},
		{"greek", "el", 2, "Σ", "ς", "α"},
		{"russian", "ru", 1, "ё", "Е", "й"},
		{"ukrainian", "uk", 1, "і", "І", "ї"},
		{"hebrew", "he", 1, "ש", "שׁ", "ס"},
		{"arabicHamza", "ar", 1, "أب", "اب", "آب"},
		{"arabicWaw", "ar", 1, "ؤ", "ء", "و"},
		{"arabicVowel", "ar", 2, "بِت", "بت", "بٔت"},
		{"arabicTertiary", "ar", 3, "ب", "بـ", "بَ"},
		{"circledLatin", "ru", 1, "A", "Ⓐ", "А"},
		{"circledKana", "ja", 1, "㋐", "ア", "イ"},
		{"greekOhm", "el", 1, "Ω", "Ω", "A"},
		{"arabicDigit", "ar", 1, "١", "1", "ب"},
		{"kanaPrimary", "ja", 1, "カー", "カア", "カイ"},
		{"kanaVoiced", "ja", 2, "ガー", "ガア", "カア"},
		{"kanaSmall", "ja", 2, "キャー", "キャア", "キャイ"},
		{"kanaHiragana", "ja", 2, "きー", "きい", "きえ"},
		{"kanaU", "ja", 2, "クー", "クウ", "クオ"},
		{"kanaE", "ja", 2, "ケー", "ケエ", "ケイ"},
		{"kanaO", "ja", 2, "コー", "コオ", "コウ"},
		{"kanaRepeat", "ja", 1, "カアー", "カアア", "カーー"},
		{"kanaWidth", "ja", 1, "ｶー", "カア", "ｶｰ"},
		{"kanaTertiary", "ja", 3, "カー", "かー", "カア"},
		{"kanaFourth", "ja", 4, "カー", "ｶー", "かー"},
		{"japanese", "ja", 3, "か", "カ", "が"},
		{"japaneseFourth", "ja", 4, "カナ", "ｶﾅ", "かな"},
		{"japaneseMixed", "ja", 4, "カな", "ｶな", "かナ"},
		{"korean", "ko", 2, "가", "가", "각"},
		{"chinese", "zh", 2, "Ａ", "a", "阿"},
		{"hindi", "hi", 1, "क", "क़", "ख"},
		{"spanish", "es", 1, "ñ", "Ñ", "n"},
		{"vietnamese", "vi", 1, "a", "á", "ă"},
		{"primary", "en", 1, "Café", "CAFE", "cafes"},
		{"secondary", "en", 2, "Café", "CAFÉ", "Cafe"},
		{"tertiary", "en", 3, "Café", "Cafe\u0301", "CAFÉ"},
		{"turkish", "tr", 2, "I", "ı", "i"},
		{"numeric", "en", 2, "user02", "USER2", "user20"},
		{"thai", "th", 3, "ab", "a-b", "aBc"},
		{"search", "en@collation=search", 2, "ab", "AB", "ac"},
	} {
		for _, direct := range []bool{false, true} {
			t.Run(tc.name+"_direct_"+strconv.FormatBool(direct), func(t *testing.T) {
				ctx, c := setup.Setup(t)
				insert := func(id, tenant int, key any) error {
					_, err := c.InsertOne(ctx, bson.M{"_id": id, "tenant": tenant, "key": key})
					return err
				}
				require.NoError(t, insert(1, 1, bson.A{tc.a, tc.b}))
				require.NoError(t, insert(2, 1, tc.b))
				collation := &options.Collation{Locale: tc.locale, Strength: tc.strength, CaseLevel: strings.HasPrefix(tc.name, "case")}
				switch tc.name {
				case "spaceNumeric", "spaceNumericFourth":
					collation.NumericOrdering = true
					fallthrough
				case "space", "spaceFourth":
					collation.Alternate = "shifted"
					collation.MaxVariable = "space"
				case "fourth", "strokeShifted":
					collation.Alternate = "shifted"
				case "numeric", "identicalNumeric":
					collation.NumericOrdering = true
				}
				build := func() error {
					_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"key", 1}}, Options: options.Index().SetName("candidate").SetUnique(direct).SetCollation(collation)})
					return err
				}
				mod := func(k string) error {
					return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", k: true}}}).Err()
				}
				if direct {
					err := build()
					require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				} else {
					require.NoError(t, build())
					require.NoError(t, mod("prepareUnique"))
					require.Error(t, mod("unique"))
				}
				_, err := c.DeleteOne(ctx, bson.M{"_id": 2})
				require.NoError(t, err)
				if direct {
					require.NoError(t, build())
				} else {
					require.NoError(t, mod("unique"))
				}
				err = insert(3, 1, tc.b)
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, insert(4, 1, tc.distinct))
				require.NoError(t, insert(5, 2, tc.b))
				_, err = c.UpdateByID(ctx, 4, bson.M{"$set": bson.M{"key": tc.a}})
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, insert(6, 1, bson.M{"name": tc.a}))
				err = insert(7, 1, bson.M{"name": tc.b})
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			})
		}
	}
}

func TestCollModUniqueMixedCollations(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires collated unique indexes")
	}
	ctx, c := setup.Setup(t)
	for _, spec := range []struct {
		field    string
		strength int
	}{{"alias", 1}, {"label", 2}} {
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{spec.field, 1}}, Options: options.Index().SetUnique(true).SetCollation(&options.Collation{Locale: "en", Strength: spec.strength})})
		require.NoError(t, err)
	}
	add := func(id int, alias, label string) error {
		_, err := c.InsertOne(ctx, bson.M{"_id": id, "alias": alias, "label": label})
		return err
	}
	require.NoError(t, add(1, "Café", "Résumé"))
	require.NoError(t, add(2, "Other", "Resume"))
	require.True(t, mongo.IsDuplicateKeyError(add(3, "CAFE", "Free")))
	require.True(t, mongo.IsDuplicateKeyError(add(4, "Free", "RÉSUMÉ")))
	require.NoError(t, add(5, "Free", "Free"))
	var stored bson.M
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}).Decode(&stored))
	require.Equal(t, "Café", stored["alias"])
	require.Equal(t, "Résumé", stored["label"])
}

func TestCollModUniqueCollationUnsupported(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) {
		t.Skip("requires locale option validation")
	}
	ctx, c := setup.Setup(t)
	for _, collation := range []*options.Collation{
		{Locale: "es@collation=traditional"},
		{Locale: "zh@collation=zhuyin"},
	} {
		model := mongo.IndexModel{Keys: bson.D{{"key", 1}}, Options: options.Index().SetName("candidate").SetUnique(true).SetCollation(collation)}
		_, err := c.Indexes().CreateOne(ctx, model)
		require.Error(t, err)
		model.Options.SetUnique(false)
		_, err = c.Indexes().CreateOne(ctx, model)
		require.NoError(t, err)
		err = c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", "prepareUnique": true}}}).Err()
		require.Error(t, err)
		_, err = c.Indexes().DropOne(ctx, "candidate")
		require.NoError(t, err)
	}
}

func TestCollModUniqueSparseCollation(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires collated sparse indexes")
	}
	for _, direct := range []bool{false, true} {
		t.Run("direct_"+strconv.FormatBool(direct), func(t *testing.T) {
			ctx, c := setup.Setup(t)
			_, err := c.InsertMany(ctx, []any{
				bson.M{"_id": 1}, bson.M{"_id": 2},
				bson.M{"_id": 3, "profile": bson.M{"name": bson.A{"Alice", "ALICE"}}},
				bson.M{"_id": 4, "profile": bson.M{"name": "alice"}},
				bson.M{"_id": 5, "profile": bson.M{"name": nil}},
			})
			require.NoError(t, err)
			build := func() error {
				_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{
					Keys:    bson.D{{"profile.name", 1}, {"team", 1}},
					Options: options.Index().SetName("candidate").SetSparse(true).SetUnique(direct).SetCollation(&options.Collation{Locale: "en", Strength: 2})})
				return err
			}
			mod := func(k string) error {
				return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", k: true}}}).Err()
			}
			set := func(id int, v any) error {
				_, err := c.UpdateByID(ctx, id, bson.M{"$set": bson.M{"profile.name": v}})
				return err
			}
			unset := func(id int) error {
				_, err := c.UpdateByID(ctx, id, bson.M{"$unset": bson.M{"profile.name": ""}})
				return err
			}
			if direct {
				err = build()
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, unset(4))
				require.NoError(t, build())
			} else {
				require.NoError(t, build())
				require.NoError(t, mod("prepareUnique"))
				require.Error(t, mod("unique"))
				err = set(1, "aLiCe")
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, unset(4))
				require.NoError(t, mod("unique"))
			}
			for _, v := range []any{"alICe", nil} {
				err = set(1, v)
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			}
			require.NoError(t, unset(3))
			require.NoError(t, set(1, "aLiCe"))
			_, err = c.InsertOne(ctx, bson.M{"team": "Blue"})
			require.NoError(t, err)
			_, err = c.InsertOne(ctx, bson.M{"team": "BLUE"})
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			_, err = c.Indexes().DropOne(ctx, "candidate")
			require.NoError(t, err)
			require.NoError(t, set(2, "alice"))
		})
	}
}

func TestCollModUniquePartialCollation(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires collated partial indexes")
	}
	for _, direct := range []bool{false, true} {
		t.Run("direct_"+strconv.FormatBool(direct), func(t *testing.T) {
			ctx, c := setup.Setup(t)
			_, err := c.InsertMany(ctx, []any{
				bson.M{"_id": 1, "name": "Café", "profile": bson.M{"state": bson.A{"ACTIVE"}}},
				bson.M{"_id": 2, "name": "cafe", "profile": bson.M{"state": "Áctive"}},
				bson.M{"_id": 3, "name": "CAFE", "profile": bson.M{"state": "off"}},
				bson.M{"_id": 4, "name": "CAFE", "tier": "level2"},
			})
			require.NoError(t, err)
			predicate := bson.M{"$and": bson.A{
				bson.M{"name": bson.M{"$type": "string"}},
				bson.M{"$or": bson.A{
					bson.M{"profile.state": bson.M{"$in": bson.A{"active", "Owner's"}}},
					bson.M{"tier": bson.M{"$gte": "Level10"}},
				}},
			}}
			build := func() error {
				_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"name", 1}}, Options: options.Index().SetName("candidate").SetUnique(direct).SetCollation(&options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}).SetPartialFilterExpression(predicate)})
				return err
			}
			mod := func(k string) error {
				return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", k: true}}}).Err()
			}
			set := func(id int, field, v string) error {
				_, err := c.UpdateByID(ctx, id, bson.M{"$set": bson.M{field: v}})
				return err
			}
			if direct {
				err = build()
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, set(2, "profile.state", "off"))
				require.NoError(t, build())
			} else {
				require.NoError(t, build())
				require.NoError(t, mod("prepareUnique"))
				require.Error(t, mod("unique"))
				err = set(4, "tier", "LEVEL010")
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
				require.NoError(t, set(2, "profile.state", "off"))
				require.NoError(t, mod("unique"))
			}
			count, err := c.CountDocuments(ctx, bson.M{"name": "CAFE"})
			require.NoError(t, err)
			require.EqualValues(t, 2, count)
			err = set(3, "profile.state", "OWNER'S")
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			err = set(4, "tier", "level11")
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			require.NoError(t, set(1, "profile.state", "off"))
			require.NoError(t, set(4, "tier", "level11"))
			err = set(2, "profile.state", "Active")
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			_, err = c.InsertMany(ctx, []any{bson.M{"name": 1, "tier": "level15"}, bson.M{"name": 1, "tier": "level15"}})
			require.NoError(t, err)
		})
	}
}

func TestCollModUniqueLocaleRange(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires locale-aware partial membership")
	}
	for _, tc := range []struct{ name, locale, min, max, inside, outside string }{
		{"umlaut", "de_AT@collation=phonebook", "az", "b", "A\u0308", "ae"},
		{"sharpS", "de_AT@collation=phonebook", "ssz", "st", "ß", "ssa"},
		{"japaneseKana", "ja", "Z", "一", "カ", "Ω"},
		{"japaneseHan", "ja", "カ", "Ω", "一", "A"},
		{"japanesePrefix", "ja", "Aカ", "AΩ", "A一", "AA"},
		{"korean", "ko", "가", "A", "一", "Ω"},
		{"arabic", "ar", "3", "A", "ب", "Ω"},
		{"arabicPrefix", "ar", "A3", "AA", "Aبِ", "AΩ"},
		{"arabicDigits", "ar", "1", "3", "٢", "ب"},
		{"persian", "fa", "3", "A", "ب", "Ω"},
		{"russian", "ru", "3", "A", "Я", "Ω"},
		{"russianPrefix", "ru", "A3", "AA", "AЯ", "AΩ"},
		{"russianSearch", "ru@collation=search", "A", "Я", "Ω", "3"},
		{"ukrainian", "uk", "3", "A", "Я", "Ω"},
		{"serbianLatin", "sr_Latn", "Z", "Ω", "Я", "A"},
		{"greek", "el", "3", "A", "Ω", "Я"},
		{"greekCombining", "el", "A3", "AA", "Aα\u0301", "AЯ"},
		{"hebrew", "he", "3", "A", "א", "Ω"},
		{"georgian", "ka", "3", "A", "ა", "Ω"},
		{"armenian", "hy", "3", "A", "Ա", "Ω"},
		{"thai", "th", "3", "A", "ข", "Ω"},
		{"khmer", "km", "3", "A", "ក", "Ω"},
		{"lao", "lo", "3", "A", "ກ", "Ω"},
		{"myanmar", "my", "3", "A", "မ", "Ω"},
		{"kanaVowelRange", "ja", "カア", "カイ", "カー", "カウ"},
		{"indicPrefix", "hi", "A3", "AA", "Aত", "AΩ"},
		{"indicHindi", "hi", "क", "A", "த", "Ω"},
		{"indicBengali", "bn", "বাংলা", "A", "क", "Ω"},
		{"indicAssamese", "as", "বাংলা", "A", "क", "Ω"},
		{"indicGujarati", "gu", "ક", "A", "क", "Ω"},
		{"indicOriya", "or", "ଅ", "A", "क", "Ω"},
		{"indicTamil", "ta", "த", "A", "क", "Ω"},
		{"indicTelugu", "te", "గ", "A", "क", "Ω"},
		{"indicKannada", "kn", "ಕ", "A", "क", "Ω"},
		{"indicSinhala", "si", "ක", "A", "क", "Ω"},
		{"indicMalayalam", "ml", "മ", "क", "A", "ب"},
		{"indicPunjabi", "pa", "ਰ", "A", "ب", "Ω"},
		{"nepali", "ne", "3", "A", "क", "Ω"},
		{"mixed", "zh@collation=stroke", "3", "A", "中", "Z"},
		{"latinPrefix", "zh@collation=stroke", "A2", "Aa", "A二", "Az"},
		{"hanPrefix", "zh_Hant@collation=pinyin", "一2", "一A", "一二", "一Z"},
		{"stroke", "zh@collation=stroke", "一", "三", "二", "阿"},
		{"traditional", "zh_Hant", "一", "三", "二", "阿"},
		{"pinyin", "zh_Hant@collation=pinyin", "阿", "八", "安", "二"},
		{"simplified", "zh", "阿", "八", "安", "二"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			filter := bson.M{"label": bson.M{"$gte": tc.min, "$lt": tc.max}}
			_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"key", 1}}, Options: options.Index().SetName("candidate").SetUnique(true).SetPartialFilterExpression(filter).SetCollation(&options.Collation{Locale: tc.locale, Strength: 1})})
			require.NoError(t, err)
			insert := func(label string) error {
				_, err := c.InsertOne(ctx, bson.M{"label": label, "key": 1})
				return err
			}
			require.NoError(t, insert(tc.min))
			require.NoError(t, insert(tc.max))
			require.NoError(t, insert(tc.outside))
			err = insert(tc.inside)
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
		})
	}
}

func TestCollModUniqueWrites(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires staged uniqueness")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1, "v": 1}, bson.M{"_id": 2, "v": 1}, bson.M{"_id": 3, "v": 3}})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}}})
	require.NoError(t, err)
	mod := func(option string) error {
		return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "v_1", option: true}}}).Err()
	}
	require.NoError(t, mod("prepareUnique"))
	_, err = c.ReplaceOne(ctx, bson.M{"_id": 1}, bson.M{"v": bson.A{1, 2}})
	require.NoError(t, err)
	_, err = c.FindOneAndUpdate(ctx, bson.M{"_id": 1}, bson.M{"$push": bson.M{"v": 3}}).DecodeBytes()
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	var doc struct{ V []int }
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}).Decode(&doc))
	require.Equal(t, []int{1, 2}, doc.V)
	_, err = c.UpdateByID(ctx, 4, bson.M{"$set": bson.M{"v": 2}}, options.Update().SetUpsert(true))
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	_, err = c.UpdateByID(ctx, 1, bson.M{"$pull": bson.M{"v": 1}})
	require.NoError(t, err)
	_, err = c.UpdateByID(ctx, 1, bson.M{"$push": bson.M{"v": 1}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	require.NoError(t, mod("unique"))
}

func TestCollModUniquePartialCompound(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires partial uniqueness")
	}
	ctx, c := setup.Setup(t)
	create := func(filter bson.M) error {
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"email", 1}}, Options: options.Index().SetName("active").SetPartialFilterExpression(filter)})
		return err
	}
	var ce mongo.CommandError
	require.ErrorAs(t, create(bson.M{"flags.active": bson.M{"$ne": false}}), &ce)
	require.EqualValues(t, 67, ce.Code)
	require.NoError(t, create(bson.M{"$and": bson.A{bson.M{"flags.active": true}, bson.M{"level": bson.M{"$gte": 2}}}}))
	add := func(id, tenant, level int) error {
		_, err := c.InsertOne(ctx, bson.M{"_id": id, "tenant": tenant, "email": "a@example.org", "flags": bson.M{"active": true}, "level": level})
		return err
	}
	require.NoError(t, add(1, 1, 2))
	require.NoError(t, add(2, 1, 1))
	require.NoError(t, add(3, 2, 2))
	mod := func(option string, value bool) error {
		return c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "active", option: value}}}).Err()
	}
	require.NoError(t, mod("prepareUnique", true))
	require.True(t, mongo.IsDuplicateKeyError(add(4, 1, 3)))
	require.NoError(t, mod("prepareUnique", false))
	require.NoError(t, add(4, 1, 3))
	require.NoError(t, mod("prepareUnique", true))
	require.ErrorAs(t, mod("unique", true), &ce)
	require.EqualValues(t, 359, ce.Code)
	var report struct{ Violations []struct{ IDs []int } }
	require.NoError(t, bson.Unmarshal(ce.Raw, &report))
	require.Len(t, report.Violations, 1)
	require.ElementsMatch(t, []int{1, 4}, report.Violations[0].IDs)
	_, err := c.UpdateByID(ctx, 4, bson.M{"$unset": bson.M{"flags.active": ""}})
	require.NoError(t, err)
	require.NoError(t, mod("unique", true))
	_, err = c.UpdateByID(ctx, 2, bson.M{"$inc": bson.M{"level": 1}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	require.NoError(t, add(5, 1, 0))
}

func TestCollModUniqueConcurrent(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires concurrent uniqueness checks")
	}
	ctx, c := setup.Setup(t)
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", 1}}})
	require.NoError(t, err)
	for phase, option := range []string{"prepareUnique", "unique"} {
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "value_1", option: true}}}).Err())
		const writers = 8
		start := make(chan struct{})
		done := make(chan error, writers)
		for i := range writers {
			go func() {
				<-start
				_, err := c.InsertOne(ctx, bson.M{"_id": phase*writers + i, "value": bson.A{phase, 100 + phase*writers + i}})
				done <- err
			}()
		}
		close(start)
		successes := 0
		for range writers {
			if err := <-done; err == nil {
				successes++
			} else {
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			}
		}
		require.Equal(t, 1, successes)
	}
}

func TestCollModUniquePartialConcurrent(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires concurrent partial index updates")
	}
	ctx, c := setup.Setup(t)
	const writers = 8
	for i := range writers {
		_, err := c.InsertOne(ctx, bson.M{"_id": i, "tenant": 1, "alias": "shared", "enabled": false})
		require.NoError(t, err)
	}
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"tenant", 1}, {"alias", 1}},
		Options: options.Index().SetName("active").SetPartialFilterExpression(bson.M{"enabled": true}),
	})
	require.NoError(t, err)
	for _, option := range []string{"prepareUnique", "unique"} {
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "active", option: true}}}).Err())
		start := make(chan struct{})
		done := make(chan error, writers)
		for i := range writers {
			go func() {
				<-start
				_, err := c.UpdateByID(ctx, i, bson.M{"$set": bson.M{"enabled": true}})
				done <- err
			}()
		}
		close(start)
		successes := 0
		for range writers {
			if err := <-done; err == nil {
				successes++
			} else {
				require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			}
		}
		require.Equal(t, 1, successes)
		// Failed claims must roll back their document updates. Releasing the
		// winning claim must let any of the same writers compete again.
		res, err := c.UpdateMany(ctx, bson.M{"enabled": true}, bson.M{"$set": bson.M{"enabled": false}})
		require.NoError(t, err)
		require.EqualValues(t, 1, res.ModifiedCount)
	}
}

func TestUniqueSecondaryKeys(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite, native PostgreSQL or MongoDB")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2, "tags": nil}})
	require.NoError(t, err)
	create := func() error {
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tags", 1}}, Options: options.Index().SetUnique(true)})
		return err
	}
	require.True(t, mongo.IsDuplicateKeyError(create()))
	_, err = c.DeleteOne(ctx, bson.M{"_id": 2})
	require.NoError(t, err)
	require.NoError(t, create())
	_, err = c.InsertOne(ctx, bson.M{"_id": 3, "tags": bson.A{"x", "x", "y"}})
	require.NoError(t, err)
	for _, value := range []any{nil, "y", bson.A{"z", "x"}} {
		_, err = c.InsertOne(ctx, bson.M{"_id": 4, "tags": value})
		require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	}
	_, err = c.UpdateByID(ctx, 3, bson.M{"$set": bson.M{"tags": "z"}})
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.M{"_id": 4, "tags": "x"})
	require.NoError(t, err)
}

// TestSQLStoreIndexStats checks logical probes across shared SQL key tables.
func TestSQLStoreIndexStats(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLStore(t) {
		t.Skip("requires shared SQL storage")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "k": 7, "n": 3, "tag": "x"})
	require.NoError(t, err)
	create := func(field string, kind any) {
		t.Helper()
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, kind}}, Options: options.Index().SetName(field)})
		require.NoError(t, err)
	}
	create("k", "hashed")
	create("n", 1)
	create("tag", 1)
	check := func(id, k, n, tag int64) {
		t.Helper()
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$indexStats": bson.M{}}})
		require.NoError(t, err)
		var rows []struct {
			Name     string
			Accesses struct {
				Ops   int64
				Since time.Time
			}
		}
		require.NoError(t, cur.All(ctx, &rows))
		got := map[string]int64{}
		for _, row := range rows {
			require.False(t, row.Accesses.Since.IsZero())
			got[row.Name] = row.Accesses.Ops
		}
		require.Equal(t, map[string]int64{"_id_": id, "k": k, "n": n, "tag": tag}, got)
	}
	check(0, 0, 0, 0)
	// Numeric identity comparisons require a residual scan across BSON
	// numeric types. A string selector uses the stored document key.
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}).Err())
	check(0, 0, 0, 0)
	_, err = c.InsertOne(ctx, bson.M{"_id": "direct"})
	require.NoError(t, err)
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": "direct"}).Err())
	check(1, 0, 0, 0)
	require.NoError(t, c.FindOne(ctx, bson.M{"n": bson.M{"$gte": 1, "$lt": 4}}).Err())
	check(1, 0, 1, 0)
	require.NoError(t, c.FindOne(ctx, bson.M{"k": 7}).Err())
	check(1, 1, 1, 0)
	require.NoError(t, c.FindOne(ctx, bson.M{"$or": bson.A{bson.M{"k": 7}, bson.M{"tag": "x"}, bson.M{"tag": "y"}}}).Err())
	check(1, 2, 1, 1)
	create("tag", 1)
	check(1, 2, 1, 1)
	db := c.Database()
	original := c.Name()
	rename := func(next string) {
		t.Helper()
		require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{{"renameCollection", db.Name() + "." + c.Name()}, {"to", db.Name() + "." + next}}).Err())
		c = db.Collection(next)
	}
	rename(original + "_renamed")
	check(1, 2, 1, 1)
	rename(original)
	require.NoError(t, c.Drop(ctx))
	_, err = c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	create("k", "hashed")
	create("n", 1)
	create("tag", 1)
	check(0, 0, 0, 0)
}
