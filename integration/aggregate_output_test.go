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
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateOut(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	db := source.Database()
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$project", bson.D{{"_id", 0}, {"value", "$_id"}}}},
		{{"$out", bson.D{{"db", db.Name()}, {"coll", "output"}}}},
	}, options.Aggregate().SetBatchSize(0))
	require.NoError(t, err)
	require.Zero(t, cursor.ID())
	require.NoError(t, cursor.Close(ctx))

	cursor, err = db.Collection("output").Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{"value", 1}}))
	require.NoError(t, err)
	var records []bson.M
	require.NoError(t, cursor.All(ctx, &records))
	require.Len(t, records, 2)
	require.EqualValues(t, 1, records[0]["value"])
	require.EqualValues(t, 2, records[1]["value"])
	require.NotNil(t, records[0]["_id"])

	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"_id", 1}}}},
		{{"$out", "duplicate"}},
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 11000, commandErr.Code)
	cursor, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$match", bson.D{{"_id", 0}}}},
		{{"$out", "empty"}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	count, err := db.Collection("empty").CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)

	names, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{source.Name(), "output", "empty"}, names)
}

func TestAggregateOutReplace(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires checked collection replacement")
	}
	ctx, source := setup.Setup(t)
	db := source.Database()
	target := db.Collection("replacement")
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 9}, {"value", 9}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"value", 1}},
		Options: options.Index().SetName("unique_value").SetUnique(true),
	})
	require.NoError(t, err)

	// A secondary index failure must leave the old target and its index intact.
	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"value", 1}}}}, {{"$out", target.Name()}},
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 11000, commandErr.Code)
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Err())
	names, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{source.Name(), target.Name()}, names)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"value", "$_id"}}}}, {{"$out", target.Name()}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	count, err := target.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.ErrorIs(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Err(), mongo.ErrNoDocuments)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 3}, {"value", 2}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
}

func TestAggregateMerge(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	db := source.Database()
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}, {"value", 3}}, bson.D{{"_id", 2}, {"value", 4}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		matched    any
		notMatched string
		value      int32
		count      int64
		kept       bool
		code       int32
	}{
		{"default", "merge", "insert", 3, 2, true, 0},
		{"replace", "replace", "discard", 3, 1, false, 0},
		{"keep", "keepExisting", "insert", 10, 2, true, 0},
		{"pipeline", bson.A{bson.D{{"$set", bson.D{{"value", bson.D{{"$add", bson.A{"$value", "$$new.value"}}}}}}}},
			"insert", 13, 2, true, 0},
		{"failMatch", "fail", "insert", 10, 2, true, 11000},
		{"failMissing", "merge", "fail", 3, 1, true, 13113},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := db.Collection(tc.name)
			_, err := target.InsertOne(ctx, bson.D{{"_id", 1}, {"value", 10}, {"kept", true}})
			require.NoError(t, err)
			spec := bson.D{{"into", bson.D{{"coll", target.Name()}}}, {"whenMatched", tc.matched}, {"whenNotMatched", tc.notMatched}}
			var argument any = spec
			if tc.name == "default" {
				argument = target.Name()
			}
			cursor, err := source.Aggregate(ctx, mongo.Pipeline{
				{{"$sort", bson.D{{"_id", 1}}}}, {{"$merge", argument}},
			}, options.Aggregate().SetBatchSize(0))
			if tc.code == 0 {
				require.NoError(t, err)
				require.Zero(t, cursor.ID())
				require.NoError(t, cursor.Close(ctx))
			} else {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
			}

			var record bson.M
			require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 1}}).Decode(&record))
			require.EqualValues(t, tc.value, record["value"])
			require.Equal(t, tc.kept, record["kept"] == true)
			if tc.count != 0 {
				count, err := target.CountDocuments(ctx, bson.D{})
				require.NoError(t, err)
				require.Equal(t, tc.count, count)
			}
		})
	}
}

func TestAggregateMergeUniqueKey(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("keyed")
	_, err := source.InsertOne(ctx, bson.D{{"_id", 1}, {"key", "x"}, {"value", 5}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 9}, {"key", "x"}, {"value", 1}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"key", 1}}, Options: options.Index().SetUnique(true)})
	require.NoError(t, err)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$unset", "_id"}},
		{{"$merge", bson.D{{"into", target.Name()}, {"on", "key"}, {"let", bson.D{{"incoming", "$value"}}},
			{"whenMatched", bson.A{bson.D{{"$set", bson.D{{"value", bson.D{{"$add", bson.A{"$$incoming", "$$new.value"}}}}}}}}}}}},
	}, options.Aggregate().SetAllowDiskUse(false))
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	var record bson.M
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Decode(&record))
	require.EqualValues(t, 10, record["value"])
}

func TestAggregateMergeRejectsInvalidKeys(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("invalid_keys")
	_, err := source.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"key", 1}}, Options: options.Index().SetUnique(true)})
	require.NoError(t, err)

	for _, tc := range []struct {
		value any
		code  int32
	}{
		{nil, 51132},
		{bson.A{1}, 51185},
	} {
		_, err := source.Aggregate(ctx, mongo.Pipeline{
			{{"$set", bson.D{{"key", bson.D{{"$literal", tc.value}}}}}},
			{{"$merge", bson.D{{"into", target.Name()}, {"on", "key"}}}},
		})
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.Equal(t, tc.code, cmdErr.Code)
	}
}

func TestAggregateMergeSameCollection(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("FerretDB snapshots inputs when the destination also appears in the source")
	}
	ctx, source := setup.Setup(t)
	_, err := source.InsertOne(ctx, bson.D{{"_id", 1}, {"value", 1}})
	require.NoError(t, err)
	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"value", bson.D{{"$add", bson.A{"$value", 1}}}}}}},
		{{"$merge", source.Name()}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))

	var record bson.M
	require.NoError(t, source.FindOne(ctx, bson.D{{"_id", 1}}).Decode(&record))
	require.EqualValues(t, 2, record["value"])
}

func TestAggregateMergeContinuesAfterMissingMatch(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("strict_merge")
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}, {"value", 3}}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 2}, {"value", 1}})
	require.NoError(t, err)

	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$sort", bson.D{{"_id", 1}}}},
		{{"$merge", bson.D{{"into", target.Name()}, {"whenNotMatched", "fail"}}}},
	})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 13113, cmdErr.Code)
	require.ErrorIs(t, target.FindOne(ctx, bson.D{{"_id", 1}}).Err(), mongo.ErrNoDocuments)
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 2}, {"value", 3}}).Err())
}

func TestAggregateMergeStopsBeforeNextBatch(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("batch_target")
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	// A batch cannot include two input documents of this size.
	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$sort", bson.D{{"_id", 1}}}},
		{{"$set", bson.D{{"payload", strings.Repeat("x", 9*1024*1024)}}}},
		{{"$merge", bson.D{{"into", target.Name()}, {"whenMatched", "fail"}}}},
	})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 11000, cmdErr.Code)
	require.ErrorIs(t, target.FindOne(ctx, bson.D{{"_id", 2}}).Err(), mongo.ErrNoDocuments)
}

func TestAggregateMergeNow(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("merge_now")
	docs := []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}}
	_, err := source.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = target.InsertMany(ctx, docs)
	require.NoError(t, err)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"sourceNow", "$$NOW"}}}},
		{{"$merge", bson.D{
			{"into", target.Name()},
			{"let", bson.D{{"sourceTime", "$sourceNow"}, {"bindingTime", "$$NOW"}}},
			{"whenMatched", bson.A{bson.D{{"$set", bson.D{
				{"sourceTime", "$$sourceTime"},
				{"bindingTime", "$$bindingTime"},
				{"matchedTime", "$$NOW"},
				{"literal", bson.D{{"$literal", "$$NOW"}}},
			}}}}},
		}}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))

	cursor, err = target.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{"_id", 1}}))
	require.NoError(t, err)
	var records []bson.M
	require.NoError(t, cursor.All(ctx, &records))
	require.Len(t, records, 2)
	want := records[0]["sourceTime"]
	require.IsType(t, primitive.DateTime(0), want)
	for _, record := range records {
		require.Equal(t, want, record["sourceTime"])
		require.Equal(t, want, record["bindingTime"])
		require.Equal(t, want, record["matchedTime"])
		require.Equal(t, "$$NOW", record["literal"])
	}
}

func TestAggregateMergeBindingErrorBeforeBatch(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("merge_binding")
	_, err := source.InsertMany(ctx, []any{bson.D{{"_id", 1}, {"divisor", 2}}, bson.D{{"_id", 2}, {"divisor", 0}}})
	require.NoError(t, err)
	_, err = target.InsertMany(ctx, []any{bson.D{{"_id", 1}, {"value", 1}}, bson.D{{"_id", 2}, {"value", 2}}})
	require.NoError(t, err)

	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$sort", bson.D{{"_id", 1}}}},
		{{"$merge", bson.D{
			{"into", target.Name()},
			{"let", bson.D{{"incoming", bson.D{{"$divide", bson.A{10, "$divisor"}}}}}},
			{"whenMatched", bson.A{bson.D{{"$set", bson.D{{"value", "$$incoming"}}}}}},
		}}},
	})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 1}, {"value", 1}}).Err())
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 2}, {"value", 2}}).Err())
}

func TestAggregateMergeCompoundDottedKey(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("compound_dotted")
	embedded := bson.D{{"key", "x"}}
	_, err := source.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"tenant", "a"}, {"scope", embedded}, {"value", 3}},
		bson.D{{"_id", 2}, {"tenant", "b"}, {"scope", embedded}, {"value", 4}},
	})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 9}, {"tenant", "a"}, {"scope", embedded}, {"value", 1}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"tenant", 1}, {"scope.key", 1}}, Options: options.Index().SetUnique(true),
	})
	require.NoError(t, err)

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$unset", "_id"}},
		{{"$merge", bson.D{{"into", target.Name()}, {"on", bson.A{"scope.key", "tenant"}}}}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 9}, {"tenant", "a"}, {"value", 3}}).Err())
	require.NoError(t, target.FindOne(ctx, bson.D{{"tenant", "b"}, {"value", 4}}).Err())
}

func TestAggregateMergeDottedKeyThroughArray(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("dotted_array")
	_, err := source.InsertOne(ctx, bson.D{{"_id", 1}, {"scope", bson.A{bson.D{{"key", "x"}}}}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"scope.0.key", 1}}, Options: options.Index().SetUnique(true),
	})
	require.NoError(t, err)
	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$merge", bson.D{{"into", target.Name()}, {"on", "scope.0.key"}}}},
	})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 51132, cmdErr.Code)
	count, err := target.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)

	// The same numeric component can name a field in an embedded document.
	_, err = source.ReplaceOne(ctx, bson.D{{"_id", 1}}, bson.D{
		{"_id", 1}, {"scope", bson.D{{"0", bson.D{{"key", "x"}}}}},
	})
	require.NoError(t, err)
	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$merge", bson.D{{"into", target.Name()}, {"on", "scope.0.key"}}}},
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 1}}).Err())
}

func TestAggregateMergeMalformedPaths(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	for _, tc := range []struct {
		name, path string
		code       int32
	}{
		{"empty", "", 40352},
		{"trailingDot", "scope.", 40353},
		{"emptyComponent", "scope..key", 15998},
		{"dollarComponent", "scope.$key", 16410},
		{"nullByte", "scope.k\x00ey", 16411},
		{"tooDeep", strings.Repeat("x.", 200) + "key", 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			aggregate := bson.D{
				{"aggregate", source.Name()},
				{"pipeline", bson.A{bson.D{{"$merge", bson.D{{"into", "missing_target"}, {"on", tc.path}}}}}},
				{"cursor", bson.D{}},
			}
			for _, command := range []bson.D{aggregate, {{"explain", aggregate}, {"verbosity", "queryPlanner"}}} {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, source.Database().RunCommand(ctx, command).Err(), &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
			}
		})
	}
}

func TestAggregateOutTimeSeries(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("requires time-series collections")
	}
	ctx, source := setup.Setup(t)
	db := source.Database()
	stamp := primitive.DateTime(1700000000000)
	_, err := source.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"time", stamp}, {"sensor", "a"}, {"value", 11}},
		bson.D{{"_id", 2}, {"time", stamp + 1000}, {"sensor", "a"}, {"value", 12}},
	})
	require.NoError(t, err)
	out := func(name string) bson.D {
		return bson.D{{"$out", bson.D{
			{"db", db.Name()}, {"coll", name},
			{"timeseries", bson.D{{"timeField", "time"}, {"metaField", "sensor"}, {"granularity", "minutes"}}},
		}}}
	}

	cursor, err := source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"_id", 1}}}}, out("measurements"),
	})
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	target := db.Collection("measurements")
	count, err := target.CountDocuments(ctx, bson.D{{"_id", 1}, {"sensor", "a"}})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	views, err := db.ListCollections(ctx, bson.D{{"name", target.Name()}})
	require.NoError(t, err)
	var records []bson.M
	require.NoError(t, views.All(ctx, &records))
	require.Len(t, records, 1)
	require.Equal(t, "timeseries", records[0]["type"])
	require.Equal(t, "minutes", records[0]["options"].(bson.M)["timeseries"].(bson.M)["granularity"])
	count, err = db.Collection("system.buckets.measurements").CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"time", "not a date"}}}}, out("invalid_measurements"),
	})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)
	names, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)
	require.NotContains(t, names, "invalid_measurements")
	require.NotContains(t, names, "system.buckets.invalid_measurements")
	for _, name := range names {
		require.NotContains(t, name, "tmp.agg_out")
	}
}

func TestAggregateOutReplaceTimeSeries(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("requires time-series collections")
	}
	ctx, source := setup.Setup(t)
	db := source.Database()
	const name = "existing_measurements"
	const ttl = int32(86400)
	stamp := primitive.NewDateTimeFromTime(time.Now())
	_, err := source.InsertOne(ctx, bson.D{{"_id", 1}, {"time", stamp}, {"sensor", "new"}, {"value", 12}})
	require.NoError(t, err)
	require.NoError(t, db.CreateCollection(ctx, name, options.CreateCollection().
		SetTimeSeriesOptions(options.TimeSeries().SetTimeField("time").SetMetaField("sensor").SetGranularity("minutes")).
		SetExpireAfterSeconds(int64(ttl))))
	target := db.Collection(name)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 9}, {"time", stamp}, {"sensor", "old"}})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"sensor", -1}}, Options: options.Index().SetName("sensor_desc"),
	})
	require.NoError(t, err)

	out := func(coll, granularity string) bson.D {
		return bson.D{{"$out", bson.D{
			{"db", db.Name()}, {"coll", coll},
			{"timeseries", bson.D{{"timeField", "time"}, {"metaField", "sensor"}, {"granularity", granularity}}},
		}}}
	}
	for _, tc := range []struct {
		stage bson.D
		code  int32
	}{
		{out(name, "hours"), 7406103},
		{out(source.Name(), "minutes"), 7268700},
	} {
		_, err := source.Aggregate(ctx, mongo.Pipeline{tc.stage})
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.Equal(t, tc.code, cmdErr.Code)
	}
	_, err = source.Aggregate(ctx, mongo.Pipeline{
		{{"$set", bson.D{{"time", "not a date"}}}}, out(name, "minutes"),
	})
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)
	require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Err())

	for i, stage := range []bson.D{out(name, "minutes"), {{"$out", name}}} {
		if i != 0 {
			_, err := target.Indexes().DropOne(ctx, "sensor_1_time_1")
			require.NoError(t, err)
		}
		cursor, err := source.Aggregate(ctx, mongo.Pipeline{stage})
		require.NoError(t, err)
		require.NoError(t, cursor.Close(ctx))
		require.NoError(t, target.FindOne(ctx, bson.D{{"_id", 1}, {"sensor", "new"}}).Err())
		require.ErrorIs(t, target.FindOne(ctx, bson.D{{"_id", 9}}).Err(), mongo.ErrNoDocuments)

		cursor, err = target.Indexes().List(ctx)
		require.NoError(t, err)
		var indexes []bson.M
		require.NoError(t, cursor.All(ctx, &indexes))
		names := make([]string, 0, len(indexes))
		for _, index := range indexes {
			names = append(names, index["name"].(string))
		}
		require.ElementsMatch(t, []string{"sensor_desc", "sensor_1_time_1"}, names)

		cursor, err = db.ListCollections(ctx, bson.D{{"name", name}})
		require.NoError(t, err)
		var infos []bson.M
		require.NoError(t, cursor.All(ctx, &infos))
		require.Len(t, infos, 1)
		require.EqualValues(t, ttl, infos[0]["options"].(bson.M)["expireAfterSeconds"])
	}
}

func TestAggregateWriteRejectsInternalDestinations(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	for _, name := range []string{"admin", "config", "local"} {
		for _, stage := range []struct {
			name string
			code int32
		}{{"$out", 31321}, {"$merge", 31320}} {
			for _, shorthand := range []bool{false, true} {
				db := source.Database()
				var target any = bson.D{{"db", name}, {"coll", "output"}}
				if shorthand {
					db = db.Client().Database(name)
					target = "output"
				} else if stage.name == "$merge" {
					target = bson.D{{"into", target}}
				}
				aggregate := bson.D{
					{"aggregate", source.Name()},
					{"pipeline", bson.A{bson.D{{stage.name, target}}}},
					{"cursor", bson.D{}},
				}
				for _, command := range []bson.D{aggregate, {{"explain", aggregate}, {"verbosity", "queryPlanner"}}} {
					var cmdErr mongo.CommandError
					require.ErrorAs(t, db.RunCommand(ctx, command).Err(), &cmdErr)
					require.Equal(t, stage.code, cmdErr.Code, "%s targets %s (shorthand: %t)", stage.name, name, shorthand)
				}
			}
		}
	}
}

func TestAggregateMergeMatchedPipelineStageRestrictions(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("pipeline_restrictions")
	_, err := source.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	for _, stage := range []bson.D{
		{{"$match", bson.D{}}},
		{{"$lookup", bson.D{{"from", target.Name()}, {"localField", "_id"}, {"foreignField", "_id"}, {"as", "joined"}}}},
	} {
		write := bson.D{{"$merge", bson.D{{"into", target.Name()}, {"whenMatched", bson.A{stage}}}}}
		aggregate := bson.D{
			{"aggregate", source.Name()}, {"pipeline", bson.A{write}}, {"cursor", bson.D{}},
		}
		require.NoError(t, source.Database().RunCommand(ctx, bson.D{
			{"explain", aggregate}, {"verbosity", "queryPlanner"},
		}).Err())

		_, err := source.Aggregate(ctx, mongo.Pipeline{write})
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.EqualValues(t, 72, cmdErr.Code)

		cursor, err := source.Aggregate(ctx, mongo.Pipeline{{{"$match", bson.D{{"_id", 0}}}}, write})
		require.NoError(t, err)
		require.NoError(t, cursor.Close(ctx))
	}
}

func TestAggregateWriteConcern(t *testing.T) {
	t.Parallel()
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	if setup.IsMongoDB(t) {
		var hello bson.M
		require.NoError(t, db.RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
		hosts, _ := hello["hosts"].(bson.A)
		if hello["setName"] == nil || len(hosts) != 1 {
			t.Skip("requires single-member replica set")
		}
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	run := func(pipeline bson.A, wc any) *mongo.SingleResult {
		return db.RunCommand(ctx, bson.D{{"aggregate", c.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}, {"writeConcern", wc}})
	}
	var ce mongo.CommandError
	require.ErrorAs(t, run(bson.A{}, bson.M{"unknown": true}).Err(), &ce)
	require.EqualValues(t, 40415, ce.Code)
	var read bson.M
	require.NoError(t, run(bson.A{}, bson.M{"w": 2}).Decode(&read))
	require.Contains(t, read, "cursor")
	require.NotContains(t, read, "writeConcernError")
	for _, stage := range []string{"$out", "$merge"} {
		dest := db.Collection(stage[1:] + "_result")
		pipeline := bson.A{bson.M{stage: dest.Name()}}
		require.ErrorAs(t, run(pipeline, bson.M{"w": 51}).Err(), &ce)
		require.EqualValues(t, 9, ce.Code)
		names, err := db.ListCollectionNames(ctx, bson.M{"name": dest.Name()})
		require.NoError(t, err)
		require.Empty(t, names)
		var we mongo.WriteException
		require.ErrorAs(t, run(pipeline, bson.M{"w": 2}).Err(), &we, stage)
		require.NotNil(t, we.WriteConcernError)
		require.Equal(t, 100, we.WriteConcernError.Code)
		require.NoError(t, dest.FindOne(ctx, bson.M{"_id": 1}).Err())
		pipeline = bson.A{bson.M{"$set": bson.M{"marker": stage[1:]}}, bson.M{stage: dest.Name()}}
		var reply bson.M
		require.NoError(t, run(pipeline, bson.M{"w": 0}).Decode(&reply))
		require.Contains(t, reply, "cursor")
		require.EqualValues(t, 0, reply["cursor"].(bson.M)["id"])
		require.NoError(t, dest.FindOne(ctx, bson.M{"marker": stage[1:]}).Err())
	}

	// Successful writes before a duplicate key remain visible. Both errors
	// must survive serialization in the same response.
	_, err = c.InsertOne(ctx, bson.M{"_id": 2})
	require.NoError(t, err)
	partial := db.Collection("partial")
	_, err = partial.InsertOne(ctx, bson.M{"_id": 2})
	require.NoError(t, err)
	pipeline := bson.A{bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$merge": bson.M{"into": partial.Name(), "whenMatched": "fail"}}}
	require.ErrorAs(t, run(pipeline, bson.M{"w": 2}).Err(), &ce)
	require.EqualValues(t, 11000, ce.Code)
	require.EqualValues(t, 100, ce.Raw.Lookup("writeConcernError", "code").AsInt64())
	require.NoError(t, partial.FindOne(ctx, bson.M{"_id": 1}).Err())
}

// TestAggregateMergeByteBoundary distinguishes a missing first match from a
// duplicate key in the second row. The duplicate wins only in the same batch.
func TestAggregateMergeByteBoundary(t *testing.T) {
	ctx, source := setup.Setup(t)
	target := source.Database().Collection("boundary")
	_, err := target.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"x", 1}}, Options: options.Index().SetUnique(true)})
	require.NoError(t, err)
	_, err = target.InsertMany(ctx, []any{bson.M{"_id": 2, "x": 0}, bson.M{"_id": 3, "x": 1}})
	require.NoError(t, err)
	_, err = source.InsertMany(ctx, []any{bson.M{"_id": 1, "x": 1, "pad": ""}, bson.M{"_id": 2, "x": 1, "pad": ""}})
	require.NoError(t, err)
	row := bson.M{"_id": 1, "x": 1, "pad": "", "payload": ""}
	stage := bson.M{"$set": bson.M{"x": 1}}
	size := func(v any) int {
		raw, err := bson.Marshal(v)
		require.NoError(t, err)
		return len(raw)
	}
	for _, tc := range []struct {
		name  string
		mode  any
		bytes int
	}{
		{"replace", "replace", size(row)},
		{"merge", "merge", size(bson.M{"$set": row})},
		{"pipeline", bson.A{stage}, size(stage) + 14 + size(bson.M{"new": row})},
		{"bindings", bson.A{stage}, size(stage) + 14 + size(bson.M{"incoming": row})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{"into": target.Name(), "whenMatched": tc.mode, "whenNotMatched": "fail"}
			if tc.name == "bindings" {
				spec["let"] = bson.M{"incoming": "$$ROOT"}
			}
			payload := strings.Repeat("x", (1<<23)-tc.bytes)
			for extra, want := range []int32{11000, 13113} {
				_, err := source.UpdateByID(ctx, 2, bson.M{"$set": bson.M{"pad": strings.Repeat("x", extra)}})
				require.NoError(t, err)
				_, err = source.Aggregate(ctx, mongo.Pipeline{
					{{"$sort", bson.M{"_id": 1}}},
					{{"$set", bson.M{"payload": payload}}},
					{{"$merge", spec}},
				}, options.Aggregate().SetAllowDiskUse(false).SetLet(bson.M{"outer": "command scope"}))
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, want, ce.Code, "extra bytes %d", extra)
				require.NoError(t, target.FindOne(ctx, bson.M{"_id": 2, "x": 0}).Err())
			}
		})
	}

	// In insert modes the first row conflicts with a unique index and
	// the second is only inserted if it fits in the same batch.
	_, err = source.UpdateByID(ctx, 2, bson.M{"$set": bson.M{"x": 2}})
	require.NoError(t, err)
	for _, mode := range []string{"fail", "keepExisting"} {
		t.Run(mode, func(t *testing.T) {
			dest := source.Database().Collection(mode + "_dest")
			_, err := dest.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"x", 1}}, Options: options.Index().SetUnique(true)})
			require.NoError(t, err)
			_, err = dest.InsertOne(ctx, bson.M{"_id": 3, "x": 1})
			require.NoError(t, err)
			n := size(row)
			if mode == "keepExisting" {
				n = size(bson.M{"$setOnInsert": row})
			}
			for _, extra := range []int{1, 0} {
				_, err = source.UpdateByID(ctx, 2, bson.M{"$set": bson.M{"pad": strings.Repeat("x", extra)}})
				require.NoError(t, err)
				_, err = source.Aggregate(ctx, mongo.Pipeline{
					{{"$sort", bson.M{"_id": 1}}},
					{{"$set", bson.M{"payload": strings.Repeat("x", (1<<23)-n)}}},
					{{"$merge", bson.M{"into": dest.Name(), "whenMatched": mode}}},
				}, options.Aggregate().SetAllowDiskUse(false))
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.EqualValues(t, 11000, ce.Code)
				count, err := dest.CountDocuments(ctx, bson.M{"_id": 2})
				require.NoError(t, err)
				require.EqualValues(t, 1-extra, count)
			}
		})
	}
}

func TestAggregateRoleDestinations(t *testing.T) {
	s := setup.SetupWithOpts(t, nil)
	ctx, source := s.Ctx, s.Collection
	db := source.Database()
	if setup.IsMongoDB(t) {
		var status bson.M
		require.NoError(t, db.RunCommand(ctx, bson.D{{"connectionStatus", 1}}).Decode(&status))
		if len(status["authInfo"].(bson.M)["authenticatedUsers"].(bson.A)) == 0 {
			t.Skip("requires authentication")
		}
	}
	target := db.Client().Database("roles_" + primitive.NewObjectID().Hex())
	defer func() { require.NoError(t, target.Drop(ctx)) }()
	_, err := source.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	username := "roles_" + primitive.NewObjectID().Hex()
	grants := bson.A{"read", "read", bson.M{"role": "readWrite", "db": target.Name()}}
	create := bson.D{{"createUser", username}, {"roles", grants}, {"pwd", "test-pass"}}
	require.NoError(t, db.RunCommand(ctx, create).Err())
	drop := bson.D{{"dropUser", username}}
	defer func() { require.NoError(t, db.RunCommand(ctx, drop).Err()) }()
	restricted := username + "_ip"
	excluded := bson.A{"192.0.2.0/24", "2001:db8::/32"}
	anyIP := bson.A{"0.0.0.0/0", "::/0"}
	rules := bson.A{bson.M{"clientSource": excluded, "serverAddress": anyIP}, bson.M{"serverAddress": excluded, "clientSource": anyIP}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", restricted}, {"pwd", "test-pass"}, {"roles", bson.A{"read"}}, {"authenticationRestrictions", rules}}).Err())
	defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", restricted}}).Err()) }()
	login := func(allow bool) {
		t.Helper()
		c, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: restricted, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
		require.NoError(t, err)
		defer func() { require.NoError(t, c.Disconnect(ctx)) }()
		err = c.Ping(ctx, nil)
		if allow {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "AuthenticationFailed")
		}
	}
	login(false)
	for _, show := range []bool{false, true} {
		var result bson.M
		require.NoError(t, db.RunCommand(ctx, bson.D{{"usersInfo", restricted}, {"showAuthenticationRestrictions", show}}).Decode(&result))
		user := result["users"].(bson.A)[0].(bson.M)
		if show {
			require.Equal(t, rules, user["authenticationRestrictions"])
		} else {
			require.NotContains(t, user, "authenticationRestrictions")
		}
	}
	setRules := func(value bson.A) error {
		return db.RunCommand(ctx, bson.D{{"updateUser", restricted}, {"authenticationRestrictions", value}}).Err()
	}
	require.Error(t, setRules(bson.A{bson.M{"unknown": anyIP}}))
	if !setup.IsMongoDB(t) {
		require.Error(t, setRules(bson.A{bson.M{"serverAddress": bson.A{"bad"}}}))
	}
	require.NoError(t, setRules(append(rules, bson.M{"clientSource": anyIP, "serverAddress": anyIP})))
	login(true)
	require.NoError(t, setRules(bson.A{bson.M{"clientSource": bson.A{}}}))
	login(false)
	require.NoError(t, setRules(bson.A{}))
	login(true)
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetMaxPoolSize(1).SetAuth(options.Credential{AuthSource: db.Name(), Username: username, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer func() { require.NoError(t, client.Disconnect(ctx)) }()
	reader := client.Database(db.Name())
	denied := func(err error) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 13, ce.Code)
	}
	roleInfo := func(database *mongo.Database, selector any, show bool) bson.A {
		t.Helper()
		var reply bson.M
		require.NoError(t, database.RunCommand(ctx, bson.D{{"rolesInfo", selector}, {"showBuiltinRoles", show}}).Decode(&reply))
		return reply["roles"].(bson.A)
	}
	read := bson.M{"db": db.Name(), "role": "read", "roles": bson.A{}, "inheritedRoles": bson.A{}, "isBuiltin": true}
	write := bson.M{"db": target.Name(), "role": "readWrite", "roles": bson.A{}, "inheritedRoles": bson.A{}, "isBuiltin": true}
	require.Equal(t, bson.A{read, write, read}, roleInfo(db, bson.A{"read", "missing", grants[2], "read"}, false))
	require.Equal(t, bson.A{read, write}, roleInfo(reader, bson.A{"read", grants[2]}, false))
	require.Empty(t, roleInfo(db, 1, false))
	require.Contains(t, roleInfo(db, 1, true), read)
	denied(reader.RunCommand(ctx, bson.D{{"rolesInfo", 1}}).Err())
	denied(reader.RunCommand(ctx, bson.D{{"rolesInfo", bson.A{"read", "readWrite"}}}).Err())
	var invalid mongo.CommandError
	require.ErrorAs(t, db.RunCommand(ctx, bson.D{{"rolesInfo", 0}}).Err(), &invalid)
	require.EqualValues(t, 2, invalid.Code)
	details := func(database *mongo.Database, cmd bson.D) bson.M {
		t.Helper()
		var reply bson.M
		require.NoError(t, database.RunCommand(ctx, cmd).Decode(&reply))
		return reply
	}
	self := bson.M{"user": username, "db": db.Name()}
	for _, selector := range []any{username, self, bson.A{username, self}} {
		accounts := details(reader, bson.D{{"usersInfo", selector}})["users"].(bson.A)
		require.Len(t, accounts, 1)
		require.Equal(t, username, accounts[0].(bson.M)["user"])
		require.NotContains(t, accounts[0].(bson.M), "credentials")
	}
	own := details(reader, bson.D{{"usersInfo", username}, {"showCredentials", true}})["users"].(bson.A)[0].(bson.M)
	require.Contains(t, own["credentials"], "SCRAM-SHA-256")
	require.Empty(t, details(reader, bson.D{{"usersInfo", username}, {"filter", bson.M{"user": "other"}}})["users"])
	for _, selector := range []any{1, bson.M{"forAllDBs": true}, "other", bson.M{"db": target.Name(), "user": username}, bson.A{username, "other"}} {
		denied(reader.RunCommand(ctx, bson.D{{"usersInfo", selector}, {"filter", bson.M{"user": username}}}).Err())
	}
	for _, selector := range []any{0, bson.A{}, bson.M{"forAllDBs": false}} {
		var ce mongo.CommandError
		require.ErrorAs(t, reader.RunCommand(ctx, bson.D{{"usersInfo", selector}}).Err(), &ce)
		require.EqualValues(t, 2, ce.Code)
	}
	roleDocs := details(reader, bson.D{{"rolesInfo", bson.A{"read", grants[2]}}, {"showPrivileges", true}, {"showAuthenticationRestrictions", true}})["roles"].(bson.A)
	require.Len(t, roleDocs, 2)
	var expected bson.A
	for i, entry := range roleDocs {
		doc := entry.(bson.M)
		require.Equal(t, bson.A{}, doc["authenticationRestrictions"])
		require.Equal(t, bson.A{}, doc["inheritedAuthenticationRestrictions"])
		require.Equal(t, doc["privileges"], doc["inheritedPrivileges"])
		privs := doc["privileges"].(bson.A)
		require.Len(t, privs, 2)
		for j, priv := range privs {
			resource := priv.(bson.M)["resource"]
			require.Equal(t, bson.M{"db": doc["db"], "collection": []string{"", "system.js"}[j]}, resource)
			actions := priv.(bson.M)["actions"]
			require.Contains(t, actions, "find")
			if i == 0 {
				require.NotContains(t, actions, "insert")
			} else {
				require.Contains(t, actions, "insert")
			}
		}
		expected = append(expected, privs...)
	}
	auth := details(reader, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}})["authInfo"].(bson.M)
	require.ElementsMatch(t, expected, auth["authenticatedUserPrivileges"])
	account := details(reader, bson.D{{"usersInfo", username}, {"showPrivileges", true}, {"showAuthenticationRestrictions", true}})["users"].(bson.A)[0].(bson.M)
	require.ElementsMatch(t, expected, account["inheritedPrivileges"])
	require.ElementsMatch(t, account["roles"], account["inheritedRoles"])
	require.Equal(t, bson.A{}, account["authenticationRestrictions"])
	fragment := details(db, bson.D{{"rolesInfo", bson.A{"read", "read", "readWrite"}}, {"showPrivileges", "asUserFragment"}, {"showAuthenticationRestrictions", true}})["userFragment"].(bson.M)
	require.Len(t, fragment["roles"], 3)
	require.Len(t, fragment["inheritedRoles"], 2)
	require.Len(t, fragment["inheritedPrivileges"], 2)
	require.Equal(t, bson.A{}, fragment["inheritedAuthenticationRestrictions"])
	for _, priv := range fragment["inheritedPrivileges"].(bson.A) {
		require.Contains(t, priv.(bson.M)["actions"], "insert")
	}
	for _, bad := range []bson.D{{{"rolesInfo", 1}, {"showPrivileges", "asUserFragment"}}, {{"usersInfo", 1}, {"showPrivileges", true}}} {
		var ce mongo.CommandError
		require.ErrorAs(t, db.RunCommand(ctx, bad).Err(), &ce)
		require.EqualValues(t, 20, ce.Code)
	}
	var status bson.M
	require.NoError(t, reader.RunCommand(ctx, bson.D{{"connectionStatus", 1}}).Decode(&status))
	require.ElementsMatch(t, bson.A{bson.M{"role": "read", "db": db.Name()}, grants[2]}, status["authInfo"].(bson.M)["authenticatedUserRoles"])
	var row bson.M
	require.NoError(t, reader.Collection(source.Name()).FindOne(ctx, bson.M{}, options.FindOne().SetProjection(bson.M{"r": "$$USER_ROLES"})).Decode(&row))
	require.ElementsMatch(t, bson.A{bson.M{"role": "read", "db": db.Name(), "_id": db.Name() + ".read"}, bson.M{"role": "readWrite", "db": target.Name(), "_id": target.Name() + ".readWrite"}}, row["r"])
	denied(reader.RunCommand(ctx, bson.D{{"updateUser", username}, {"roles", bson.A{"readWrite"}}}).Err())
	denied(reader.RunCommand(ctx, bson.D{{"insert", source.Name()}, {"documents", bson.A{bson.M{"_id": 2}}}}).Err())
	writer := client.Database(target.Name())
	nsBypass := bson.M{"db": target.Name(), "coll": "no_bypass"}
	for _, cmd := range []bson.D{
		{{"insert", "no_bypass"}, {"documents", bson.A{bson.M{"x": 1}}}},
		{{"update", "no_bypass"}, {"updates", bson.A{bson.M{"q": bson.M{}, "u": bson.M{"$set": bson.M{"x": 1}}, "upsert": true}}}},
		{{"delete", "no_bypass"}, {"deletes", bson.A{bson.M{"q": bson.M{}, "limit": 1}}}},
		{{"findAndModify", "no_bypass"}, {"query", bson.M{}}, {"remove", true}},
		{{"aggregate", source.Name()}, {"pipeline", bson.A{bson.M{"$out": nsBypass}}}, {"cursor", bson.M{}}},
		{{"aggregate", source.Name()}, {"pipeline", bson.A{bson.M{"$merge": bson.M{"into": nsBypass}}}}, {"cursor", bson.M{}}},
	} {
		database := writer
		if cmd[0].Key == "aggregate" {
			database = reader
		} else {
			denied(reader.RunCommand(ctx, bson.D{{"explain", cmd}}).Err())
		}
		for _, flag := range []any{true, 1} {
			request := append(cmd, bson.E{Key: "bypassDocumentValidation", Value: flag})
			denied(database.RunCommand(ctx, request).Err())
			denied(database.RunCommand(ctx, bson.D{{"explain", request}}).Err())
		}
		var ce mongo.CommandError
		require.ErrorAs(t, database.RunCommand(ctx, append(cmd, bson.E{Key: "bypassDocumentValidation", Value: "yes"})).Err(), &ce)
		require.EqualValues(t, 14, ce.Code)
	}
	absent, err := target.ListCollectionNames(ctx, bson.M{"name": "no_bypass"})
	require.NoError(t, err)
	require.Empty(t, absent)
	require.NoError(t, reader.RunCommand(ctx, bson.D{{"aggregate", source.Name()}, {"pipeline", bson.A{}}, {"cursor", bson.M{}}, {"bypassDocumentValidation", true}}).Err())
	require.NoError(t, writer.RunCommand(ctx, bson.D{{"insert", "ordinary"}, {"documents", bson.A{bson.M{"x": 1}}}, {"bypassDocumentValidation", false}}).Err())
	run := func(stage string, dest any, explain bool) error {
		cmd := bson.D{{"aggregate", source.Name()}, {"pipeline", bson.A{bson.M{stage: dest}}}, {"cursor", bson.D{}}}
		if explain {
			cmd = bson.D{{"explain", cmd}}
		}
		return reader.RunCommand(ctx, cmd).Err()
	}
	if !setup.IsMongoDB(t) {
		rename := func(from, to string, drop bool) error {
			return reader.Client().Database("admin").RunCommand(ctx, bson.D{
				{"renameCollection", from}, {"to", to}, {"dropTarget", drop},
			}).Err()
		}
		prefix := target.Name() + "."
		before, after := prefix+"before", prefix+"after"
		_, err := target.Collection("before").InsertOne(ctx, bson.M{"_id": 42})
		require.NoError(t, err)
		denied(rename(db.Name()+"."+source.Name(), db.Name()+".after", false))
		denied(rename(before, db.Name()+".after", true))
		denied(rename(before, prefix+"system.private", true))
		denied(rename(prefix+"system.private", after, false))
		require.NoError(t, rename(before, after, false))
		require.NoError(t, target.Collection("after").FindOne(ctx, bson.M{"_id": 42}).Err())

		definition := bson.M{"fields": bson.A{bson.M{
			"type": "vector", "path": "embedding", "numDimensions": 2, "similarity": "cosine",
		}}}
		writer := client.Database(target.Name())
		for _, cmd := range []bson.D{
			{{"createSearchIndexes", "after"}, {"indexes", bson.A{bson.M{"name": "nearest", "type": "vectorSearch", "definition": definition}}}},
			{{"updateSearchIndex", "after"}, {"name", "nearest"}, {"definition", definition}},
			{{"dropSearchIndex", "after"}, {"name", "nearest"}},
		} {
			cmd[0].Value = source.Name()
			denied(reader.RunCommand(ctx, cmd).Err())
			cmd[0].Value = "after"
			denied(client.Database("ungranted").RunCommand(ctx, cmd).Err())
			require.NoError(t, writer.RunCommand(ctx, cmd).Err())
			cmd[0].Value = "system.private"
			denied(writer.RunCommand(ctx, cmd).Err())
		}
		for _, name := range []string{"compact", "validate"} {
			denied(writer.RunCommand(ctx, bson.D{{name, "after"}}).Err())
		}
		require.NoError(t, reader.RunCommand(ctx, bson.D{{"dataSize", db.Name() + "." + source.Name()}}).Err())
		denied(reader.RunCommand(ctx, bson.D{{"dataSize", "ungranted.after"}}).Err())
		denied(writer.RunCommand(ctx, bson.D{{"dataSize", prefix + "system.private"}}).Err())

		lookup := bson.M{"from": "system.private", "as": "joined", "localField": "_id", "foreignField": "_id"}
		for _, explain := range []bool{false, true} {
			denied(run("$lookup", lookup, explain))
			denied(run("$graphLookup", bson.M{"from": "system.private", "as": "path", "startWith": "$_id", "connectFromField": "_id", "connectToField": "_id"}, explain))
			denied(run("$unionWith", "system.private", explain))
			denied(run("$unionWith", bson.M{"coll": "system.private"}, explain))
			denied(run("$facet", bson.M{"branch": bson.A{bson.M{"$lookup": lookup}}}, explain))
			for _, fusion := range []string{"$rankFusion", "$scoreFusion"} {
				branches := bson.M{"branch": bson.A{bson.M{"$unionWith": "system.private"}}}
				denied(run(fusion, bson.M{"input": bson.M{"pipelines": branches}}, explain))
			}
			denied(run("$unionWith", bson.M{"coll": "empty", "pipeline": bson.A{bson.M{"$lookup": lookup}}}, explain))
			denied(run("$lookup", bson.M{"from": "empty", "as": "nested", "pipeline": bson.A{bson.M{"$unionWith": "system.private"}}}, explain))
			require.NoError(t, run("$lookup", bson.M{"from": "ordinary", "as": "joined", "localField": "_id", "foreignField": "_id"}, explain))
			require.NoError(t, run("$project", bson.M{"data": bson.M{"$literal": bson.M{"$unionWith": "system.private"}}}, explain))
		}
		denied(reader.RunCommand(ctx, bson.D{{"explain", bson.D{{"find", "system.private"}}}, {"verbosity", "queryPlanner"}}).Err())
	}
	for _, stage := range []string{"$out", "$merge"} {
		denied(run(stage, "forbidden", false))
		denied(run(stage, "forbidden", true))
		ns := bson.M{"db": target.Name(), "coll": stage[1:] + "_allowed"}
		dest := ns
		if stage == "$merge" {
			dest = bson.M{"into": ns}
		}
		require.NoError(t, run(stage, dest, false))
		require.NoError(t, target.Collection(ns["coll"].(string)).FindOne(ctx, bson.M{"_id": 1}).Err())
	}
	admin := client.Database("admin")
	if !setup.IsMongoDB(t) {
		for _, cmd := range []bson.D{
			{{"killAllSessions", bson.A{bson.M{"user": restricted, "db": db.Name()}}}},
			{{"killAllSessions", bson.A{}}},
			{{"killAllSessionsByPattern", bson.A{}}},
			{{"killAllSessionsByPattern", bson.A{bson.M{"users": bson.A{bson.M{"user": username, "db": db.Name()}}}}}},
			{{"getLog", "global"}}, {{"getParameter", "*"}}, {{"getCmdLineOpts", 1}},
			{{"getDefaultRWConcern", 1}}, {{"hostInfo", 1}}, {{"serverStatus", 1}},
			{{"replSetGetConfig", 1}}, {{"replSetGetStatus", 1}},
			{{"getFreeMonitoringStatus", 1}}, {{"setFreeMonitoring", 1}, {"action", "disable"}},
		} {
			denied(admin.RunCommand(ctx, cmd).Err())
		}
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"killSessions", bson.A{}}}).Err())
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"ping", 1}}).Err())
		require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
	}
	list := func(opts ...bson.E) bson.M {
		t.Helper()
		return details(admin, append(bson.D{{"listDatabases", 1}}, opts...))
	}
	nameOnly := bson.E{Key: "nameOnly", Value: true}
	authorized := bson.E{Key: "authorizedDatabases", Value: true}
	both := bson.A{bson.M{"name": db.Name()}, bson.M{"name": target.Name()}}
	require.ElementsMatch(t, both, list(nameOnly)["databases"])
	require.ElementsMatch(t, both, list(bson.E{Key: "nameOnly", Value: 1}, bson.E{Key: "authorizedDatabases", Value: nil})["databases"])
	denied(reader.RunCommand(ctx, bson.D{{"listDatabases", 1}}).Err())
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{{"listDatabases", 1}, {"authorizedDatabases", false}, {"nameOnly", true}}).Err())
	require.ElementsMatch(t, both, list(nameOnly, authorized)["databases"])
	require.Empty(t, list(nameOnly, bson.E{Key: "filter", Value: bson.M{"sizeOnDisk": bson.M{"$exists": true}}})["databases"])
	require.Empty(t, list(bson.E{Key: "filter", Value: bson.M{"name": "admin"}})["databases"])
	summary := list()
	require.Len(t, summary["databases"], 2)
	var total int64
	for _, entry := range summary["databases"].(bson.A) {
		total += entry.(bson.M)["sizeOnDisk"].(int64)
	}
	require.EqualValues(t, total, summary["totalSize"])
	denied(admin.RunCommand(ctx, bson.D{{"listDatabases", 1}, {"authorizedDatabases", false}}).Err())
	for _, cmd := range []bson.D{{{"dbStats", 1}}, {{"collStats", source.Name()}}, {{"listCollections", 1}, {"nameOnly", true}, {"authorizedCollections", true}}} {
		require.NoError(t, reader.RunCommand(ctx, cmd).Err())
		denied(client.Database("ungranted").RunCommand(ctx, cmd).Err())
	}
	for _, cmd := range []bson.D{{{"listDatabases", 1}, {"authorizedDatabases", 1}}, {{"listCollections", 1}, {"authorizedCollections", "yes"}}, {{"listCollections", 1}, {"nameOnly", 1}}} {
		var ce mongo.CommandError
		database := reader
		if cmd[0].Key == "listDatabases" {
			database = admin
		}
		require.ErrorAs(t, database.RunCommand(ctx, cmd).Err(), &ce)
		require.EqualValues(t, 14, ce.Code)
	}
	names, err := db.ListCollectionNames(ctx, bson.M{"name": "forbidden"})
	require.NoError(t, err)
	require.Empty(t, names)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", username}, {"roles", bson.A{"read"}}}).Err())
	require.Equal(t, bson.A{bson.M{"name": db.Name()}}, list(nameOnly)["databases"])
	denied(run("$merge", bson.M{"into": bson.M{"db": target.Name(), "coll": "after_revoke"}, "on": "unindexed"}, false))
	denied(run("$out", bson.M{"db": target.Name(), "coll": "after_revoke"}, false))
	change := func(command string, roles bson.A) error {
		return db.RunCommand(ctx, bson.D{{command, username}, {"roles", roles}}).Err()
	}
	denied(reader.RunCommand(ctx, bson.D{{"grantRolesToUser", username}, {"roles", bson.A{"readWrite"}}}).Err())
	for _, name := range []string{"grantRolesToUser", "revokeRolesFromUser"} {
		var ce mongo.CommandError
		require.ErrorAs(t, change(name, bson.A{}), &ce)
		require.EqualValues(t, 2, ce.Code)
		require.ErrorAs(t, change(name, bson.A{"unknownRole"}), &ce)
		require.EqualValues(t, 31, ce.Code)
		require.Equal(t, "RoleNotFound", ce.Name)
		for range 2 {
			require.NoError(t, change(name, bson.A{grants[2]}))
		}
		dst := bson.M{"db": target.Name(), "coll": "after_grant"}
		if name == "grantRolesToUser" {
			require.NoError(t, run("$out", dst, false))
		} else {
			denied(run("$out", dst, false))
		}
	}
	cur, err := reader.Collection(source.Name()).Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"names": "$$USER_ROLES.role"}}})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 1)
	require.Equal(t, bson.A{"read"}, docs[0]["names"])
	require.NoError(t, change("updateUser", bson.A{}))
	if !setup.IsMongoDB(t) {
		readAny := bson.M{"db": "admin", "role": "readAnyDatabase"}
		writeAny := bson.M{"db": "admin", "role": "readWriteAnyDatabase"}
		var badScope mongo.CommandError
		require.ErrorAs(t, change("grantRolesToUser", bson.A{"readAnyDatabase"}), &badScope)
		require.EqualValues(t, 31, badScope.Code)
		require.NoError(t, change("grantRolesToUser", bson.A{readAny}))
		other := client.Database(target.Name())
		require.NoError(t, other.Collection("out_allowed").FindOne(ctx, bson.M{"_id": 1}).Err())
		require.Contains(t, list(nameOnly, bson.E{Key: "authorizedDatabases", Value: false})["databases"], bson.M{"name": target.Name()})
		insert := bson.D{{"insert", "role_checks"}, {"documents", bson.A{bson.M{"_id": 1}}}}
		denied(other.RunCommand(ctx, insert).Err())
		denied(run("$out", "forbidden", false))
		require.NoError(t, change("grantRolesToUser", bson.A{writeAny}))
		require.NoError(t, change("revokeRolesFromUser", bson.A{readAny}))
		require.NoError(t, other.RunCommand(ctx, insert).Err())
		require.NoError(t, other.Collection("role_checks").FindOne(ctx, bson.M{}).Err())
		for _, protected := range []string{"config", "local"} {
			denied(client.Database(protected).RunCommand(ctx, bson.D{{"find", "private"}}).Err())
			denied(client.Database(protected).RunCommand(ctx, insert).Err())
		}
		denied(admin.RunCommand(ctx, bson.D{{"find", "system.users"}}).Err())
		denied(admin.RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
		denied(admin.RunCommand(ctx, bson.D{{"killAllSessions", bson.A{}}}).Err())
		require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
			{"killAllSessions", bson.A{bson.M{"user": restricted, "db": db.Name()}}},
		}).Err())
		denied(reader.RunCommand(ctx, bson.D{{"grantRolesToUser", username}, {"roles", bson.A{"read"}}}).Err())
		info := details(admin, bson.D{{"rolesInfo", "readWriteAnyDatabase"}, {"showPrivileges", true}})["roles"].(bson.A)
		require.Len(t, info, 1)
		require.Equal(t, bson.A{readAny}, info[0].(bson.M)["inheritedRoles"])
		cluster := bson.M{"resource": bson.M{"cluster": true}, "actions": bson.A{"listDatabases"}}
		require.Contains(t, info[0].(bson.M)["inheritedPrivileges"], cluster)
		require.NotContains(t, info[0].(bson.M)["privileges"], cluster)
		status := details(admin, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}})["authInfo"].(bson.M)
		require.Contains(t, status["authenticatedUserPrivileges"], cluster)
		user := details(db, bson.D{{"usersInfo", username}, {"showPrivileges", true}})["users"].(bson.A)[0].(bson.M)
		require.Equal(t, bson.A{writeAny}, user["roles"])
		require.ElementsMatch(t, bson.A{readAny, writeAny}, user["inheritedRoles"])
		require.Contains(t, user["inheritedPrivileges"], cluster)
		denied(other.RunCommand(ctx, bson.D{{"insert", "role_checks"}, {"documents", bson.A{bson.M{"_id": 2}}}, {"bypassDocumentValidation", true}}).Err())
		require.NoError(t, change("revokeRolesFromUser", bson.A{writeAny}))
		denied(other.RunCommand(ctx, insert).Err())
		denied(admin.RunCommand(ctx, bson.D{{"listDatabases", 1}, {"authorizedDatabases", false}}).Err())
	}
	require.Empty(t, list(nameOnly)["databases"])
	denied(reader.RunCommand(ctx, bson.D{{"find", source.Name()}, {"filter", bson.M{}}}).Err())
	if !setup.IsMongoDB(t) {
		require.NoError(t, change("grantRolesToUser", bson.A{"read"}))
		joined := details(reader, bson.D{{"aggregate", source.Name()}, {"pipeline", bson.A{
			bson.M{"$unionWith": source.Name()},
		}}, {"cursor", bson.M{"batchSize": 0}}})
		joinedID := joined["cursor"].(bson.M)["id"].(int64)
		require.NotZero(t, joinedID)
		require.NoError(t, change("revokeRolesFromUser", bson.A{"read"}))
		denied(reader.RunCommand(ctx, bson.D{{"getMore", joinedID}, {"collection", source.Name()}}).Err())
		closed := details(reader, bson.D{{"killCursors", source.Name()}, {"cursors", bson.A{joinedID}}})
		require.Equal(t, bson.A{joinedID}, closed["cursorsKilled"])
		require.NoError(t, change("grantRolesToUser", bson.A{"read"}))
		first := details(reader, bson.D{{"find", source.Name()}, {"batchSize", 0}})
		id := first["cursor"].(bson.M)["id"].(int64)
		require.NotZero(t, id)
		require.NoError(t, change("revokeRolesFromUser", bson.A{"read"}))
		more := bson.D{{"getMore", id}, {"collection", source.Name()}}
		denied(reader.RunCommand(ctx, more).Err())
		require.NoError(t, db.RunCommand(ctx, drop).Err())
		require.NoError(t, db.RunCommand(ctx, create).Err())
		replacement, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{
			AuthSource: db.Name(), Username: username, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256",
		}))
		require.NoError(t, err)
		defer func() { require.NoError(t, replacement.Disconnect(ctx)) }()
		newReader := replacement.Database(db.Name())
		require.NoError(t, newReader.Collection(source.Name()).FindOne(ctx, bson.M{}).Err())
		killed := details(newReader, bson.D{{"killCursors", source.Name()}, {"cursors", bson.A{id}}})
		require.Equal(t, bson.A{id}, killed["cursorsNotFound"])
		require.Empty(t, killed["cursorsKilled"])
		var missing mongo.CommandError
		require.ErrorAs(t, newReader.RunCommand(ctx, more).Err(), &missing)
		require.EqualValues(t, 43, missing.Code)
		denied(reader.RunCommand(ctx, bson.D{{"usersInfo", username}}).Err())
		denied(run("$out", bson.M{"db": target.Name(), "coll": "after_recreate"}, false))
	}
}

func TestDatabaseAdminPrivileges(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, db := s.Ctx, s.Collection.Database()
	user := "maint_" + primitive.NewObjectID().Hex()
	otherName := "other_" + primitive.NewObjectID().Hex()
	defer db.Client().Database(otherName).Drop(ctx)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{"dbAdmin"}}}).Err())
	defer db.RunCommand(ctx, bson.D{{"dropUser", user}})
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	local, other, admin := client.Database(db.Name()), client.Database(otherName), client.Database("admin")
	denied := func(err error) {
		t.Helper()
		var ce mongo.ServerError
		require.ErrorAs(t, err, &ce)
		require.True(t, ce.HasErrorCode(13), "%v", err)
	}
	change := func(command string, roles ...any) error {
		return db.RunCommand(ctx, bson.D{{command, user}, {"roles", bson.A(roles)}}).Err()
	}
	run := func(database *mongo.Database, cmd bson.D) error { return database.RunCommand(ctx, cmd).Err() }
	var info bson.M
	require.NoError(t, local.RunCommand(ctx, bson.D{{"rolesInfo", "dbAdmin"}, {"showPrivileges", true}}).Decode(&info))
	privileges := info["roles"].(bson.A)[0].(bson.M)["privileges"].(bson.A)
	require.Len(t, privileges, 2)
	actions := privileges[0].(bson.M)["actions"]
	require.Contains(t, actions, "collMod")
	require.Contains(t, actions, "bypassDocumentValidation")
	require.NotContains(t, actions, "find")
	require.NotContains(t, actions, "insert")
	require.NoError(t, local.CreateCollection(ctx, "orders"))
	names, err := client.ListDatabaseNames(ctx, bson.M{}, options.ListDatabases().SetAuthorizedDatabases(true))
	require.NoError(t, err)
	require.Contains(t, names, db.Name())
	_, err = client.ListDatabaseNames(ctx, bson.M{}, options.ListDatabases().SetAuthorizedDatabases(false))
	denied(err)

	orders := local.Collection("orders")
	require.NoError(t, run(local, bson.D{{"collMod", "orders"}, {"validator", bson.M{"qty": bson.M{"$gt": 0}}}}))
	require.NoError(t, run(local, bson.D{{"createIndexes", "orders"}, {"indexes", bson.A{bson.M{"key": bson.M{"qty": 1}, "name": "qty_1"}}}}))
	for _, cmd := range []bson.D{{{"listIndexes", "orders"}}, {{"listCollections", 1}}, {{"collStats", "orders"}}, {{"dbStats", 1}}, {{"validate", "orders"}}} {
		require.NoError(t, run(local, cmd), cmd)
		denied(run(other, cmd))
	}
	denied(orders.FindOne(ctx, bson.M{}).Err())
	_, err = orders.InsertOne(ctx, bson.M{"qty": 1})
	denied(err)
	_, err = orders.InsertOne(ctx, bson.M{"qty": 0}, options.InsertOne().SetBypassDocumentValidation(true))
	denied(err)
	denied(run(local, bson.D{{"aggregate", "orders"}, {"pipeline", bson.A{}}, {"cursor", bson.M{}}}))
	denied(run(local, bson.D{{"validate", "system.users"}}))
	denied(run(admin, bson.D{{"serverStatus", 1}}))
	denied(other.CreateCollection(ctx, "items"))
	denied(other.Drop(ctx))
	require.NoError(t, run(admin, bson.D{{"renameCollection", db.Name() + ".orders"}, {"to", db.Name() + ".renamed"}}))
	require.NoError(t, run(admin, bson.D{{"renameCollection", db.Name() + ".renamed"}, {"to", db.Name() + ".orders"}}))
	global := bson.M{"role": "dbAdminAnyDatabase", "db": "admin"}
	require.Error(t, change("grantRolesToUser", "dbAdminAnyDatabase"))
	require.NoError(t, change("grantRolesToUser", "readWrite", bson.M{"role": "readWrite", "db": otherName}))
	_, err = orders.InsertOne(ctx, bson.M{"qty": 0})
	var rejected mongo.ServerError
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.HasErrorCode(121))
	_, err = orders.InsertOne(ctx, bson.M{"qty": 0}, options.InsertOne().SetBypassDocumentValidation(true))
	require.NoError(t, err)
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}}).Decode(&info))
	found := false
	for _, v := range info["authInfo"].(bson.M)["authenticatedUserPrivileges"].(bson.A) {
		p := v.(bson.M)
		if r := p["resource"].(bson.M); r["db"] == db.Name() && r["collection"] == "" {
			require.False(t, found)
			found = true
			require.Contains(t, p["actions"], "find")
			require.Contains(t, p["actions"], "collMod")
		}
	}
	require.True(t, found)
	for _, stage := range []string{"$merge", "$out"} {
		var dest any = bson.M{"db": otherName, "coll": "items"}
		if stage == "$merge" {
			dest = bson.M{"into": dest}
		}
		cmd := bson.D{{"aggregate", "orders"}, {"pipeline", bson.A{bson.M{stage: dest}}}, {"cursor", bson.M{}}, {"bypassDocumentValidation", true}}
		denied(run(local, cmd))
		denied(run(local, bson.D{{"explain", cmd}}))
		require.NoError(t, change("grantRolesToUser", global))
		require.NoError(t, run(local, cmd))
		require.NoError(t, change("revokeRolesFromUser", global))
	}
	require.NoError(t, change("revokeRolesFromUser", "dbAdmin", "readWrite", bson.M{"role": "readWrite", "db": otherName}))
	denied(run(local, bson.D{{"validate", "orders"}}))
	require.NoError(t, change("grantRolesToUser", global))
	names, err = client.ListDatabaseNames(ctx, bson.M{}, options.ListDatabases().SetAuthorizedDatabases(false))
	require.NoError(t, err)
	require.Contains(t, names, otherName)
	require.NoError(t, run(other, bson.D{{"validate", "items"}}))
	denied(other.Collection("items").FindOne(ctx, bson.M{}).Err())
	for _, name := range []string{"admin", "config", "local"} {
		denied(run(client.Database(name), bson.D{{"validate", "items"}}))
	}
	require.NoError(t, other.Drop(ctx))
	require.NoError(t, change("revokeRolesFromUser", global))
	denied(run(local, bson.D{{"listCollections", 1}}))
}

// TestDatabaseProfiler checks sampling and isolation using a second SCRAM connection.
func TestDatabaseProfiler(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM and capped collections")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	user := "profiler_" + primitive.NewObjectID().Hex()
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{"read"}}}).Err())
	defer db.RunCommand(ctx, bson.D{{"dropUser", user}})
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	local := client.Database(db.Name())
	logs := local.Collection("system.profile")
	denied := func(err error) {
		t.Helper()
		var ce mongo.ServerError
		require.ErrorAs(t, err, &ce)
		require.True(t, ce.HasErrorCode(13), "%v", err)
	}
	denied(local.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	denied(logs.FindOne(ctx, bson.M{}).Err())
	setRole := func(role string) {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"roles", bson.A{role}}}).Err())
	}
	setRole("dbAdmin")
	denied(client.Database("ungranted").RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	denied(local.Collection(c.Name()).FindOne(ctx, bson.M{}).Err())
	profile := func(level int, opts ...bson.E) bson.M {
		t.Helper()
		var reply bson.M
		require.NoError(t, local.RunCommand(ctx, append(bson.D{{"profile", level}}, opts...)).Decode(&reply))
		return reply
	}
	settings := profile(-1)
	require.EqualValues(t, 0, settings["was"])
	require.EqualValues(t, 100, settings["slowms"])
	require.EqualValues(t, 1, settings["sampleRate"])
	require.Error(t, local.RunCommand(ctx, bson.D{{"profile", 2}, {"sampleRate", 2}}).Err())
	require.Error(t, local.RunCommand(ctx, bson.D{{"profile", 2}, {"filter", "bad"}}).Err())
	require.EqualValues(t, 0, profile(1, bson.E{Key: "slowms", Value: -1}, bson.E{Key: "sampleRate", Value: 0})["was"])
	_, err = c.InsertOne(ctx, bson.M{"private": "not-for-profile"})
	require.NoError(t, err)
	require.ErrorIs(t, logs.FindOne(ctx, bson.M{}).Err(), mongo.ErrNoDocuments)
	require.EqualValues(t, 1, profile(2)["was"])
	require.Error(t, logs.Drop(ctx))
	require.NoError(t, c.FindOne(ctx, bson.M{"private": "not-for-profile"}).Err())
	_, err = c.InsertOne(ctx, bson.M{"private": "not-for-profile"})
	require.NoError(t, err)
	require.EqualValues(t, 2, profile(1, bson.E{Key: "sampleRate", Value: 1})["was"])
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	profile(1, bson.E{Key: "filter", Value: bson.M{"op": "insert"}}, bson.E{Key: "sampleRate", Value: 0})
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	_, err = c.InsertOne(ctx, bson.M{"private": "not-for-profile"})
	require.NoError(t, err)
	require.EqualValues(t, 1, profile(0)["was"])
	require.Contains(t, profile(-1), "filter")
	profile(0, bson.E{Key: "filter", Value: "unset"})
	require.NotContains(t, profile(-1), "filter")
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	cur, err := logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 4)
	for i, row := range rows {
		require.Equal(t, db.Name()+"."+c.Name(), row["ns"])
		require.Equal(t, []string{"query", "insert", "query", "insert"}[i], row["op"])
		require.Contains(t, row, "ts")
		require.Contains(t, row, "millis")
		require.Len(t, row["command"], 2)
		require.NotContains(t, fmt.Sprint(row), "not-for-profile")
	}
	_, err = logs.InsertOne(ctx, bson.M{"fake": true})
	denied(err)
	count, err := logs.CountDocuments(ctx, bson.M{"op": "insert"})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	grouped, err := logs.Aggregate(ctx, mongo.Pipeline{
		{{"$facet", bson.M{"byOp": bson.A{bson.M{"$group": bson.M{"_id": "$op", "total": bson.M{"$sum": 1}}}}}}},
		{{"$unwind", "$byOp"}},
		{{"$replaceWith", "$byOp"}},
	})
	require.NoError(t, err)
	var totals []bson.M
	require.NoError(t, grouped.All(ctx, &totals))
	require.Len(t, totals, 2)
	for _, row := range totals {
		require.EqualValues(t, 2, row["total"])
	}
	lookup := bson.D{{"$lookup", bson.M{"from": c.Name(), "localField": "_id", "foreignField": "_id", "as": "data"}}}
	for _, stage := range []bson.D{
		lookup, {{"$unionWith", c.Name()}}, {{"$facet", bson.M{"nested": bson.A{lookup}}}},
		{{"$out", "copy"}}, {{"$merge", "copy"}}, {{"$changeStream", bson.M{}}},
	} {
		_, err = logs.Aggregate(ctx, mongo.Pipeline{stage})
		denied(err)
	}
	_, err = client.Database("ungranted").Collection("system.profile").CountDocuments(ctx, bson.M{})
	denied(err)
	batch, err := logs.Aggregate(ctx, mongo.Pipeline{{{"$project", bson.M{"op": 1}}}}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	require.True(t, batch.Next(ctx))
	require.True(t, batch.Next(ctx))
	require.NotZero(t, batch.ID())
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetBatchSize(1))
	require.NoError(t, err)
	require.True(t, cur.Next(ctx))
	require.NotZero(t, cur.ID())
	setRole("read")
	require.False(t, batch.Next(ctx))
	denied(batch.Err())
	_ = batch.Close(ctx)
	_, err = logs.CountDocuments(ctx, bson.M{})
	denied(err)
	require.False(t, cur.Next(ctx))
	denied(cur.Err())
	_ = cur.Close(ctx)
	setRole("dbAdmin")
	require.NoError(t, logs.Drop(ctx))
	profile(2)
	_, err = c.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}})
	require.NoError(t, err)
	_, err = c.UpdateMany(ctx, bson.M{"v": bson.M{"$exists": true}}, bson.M{"$set": bson.M{"v": 1}})
	require.NoError(t, err)
	_, err = c.UpdateOne(ctx, bson.M{"v": 3}, bson.M{"$set": bson.M{"v": 3}}, options.Update().SetUpsert(true))
	require.NoError(t, err)
	_, err = c.DeleteMany(ctx, bson.M{"v": 1})
	require.NoError(t, err)
	cur, err = c.Find(ctx, bson.M{}, options.Find().SetBatchSize(3))
	require.NoError(t, err)
	id := cur.ID()
	require.NotZero(t, id)
	var found []bson.M
	require.NoError(t, cur.All(ctx, &found))
	require.Len(t, found, 4)
	for _, v := range []int{3, 5, 6, 7} {
		err = c.FindOneAndUpdate(ctx, bson.M{"v": v}, bson.M{"$set": bson.M{"v": 5}}, options.FindOneAndUpdate().SetUpsert(v == 7).SetReturnDocument(options.After)).Err()
		if v == 6 {
			require.ErrorIs(t, err, mongo.ErrNoDocuments)
		} else {
			require.NoError(t, err)
		}
	}
	require.NoError(t, c.FindOneAndDelete(ctx, bson.M{"v": 5}).Err())
	require.ErrorIs(t, c.FindOneAndDelete(ctx, bson.M{"v": 8}).Err(), mongo.ErrNoDocuments)
	profile(1, bson.E{Key: "filter", Value: bson.M{"nreturned": 1}})
	_, err = c.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.M{"v": 4})
	require.NoError(t, err)
	profile(0, bson.E{Key: "filter", Value: "unset"})
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 13, "%v", rows)
	require.EqualValues(t, 2, rows[0]["ninserted"])
	require.EqualValues(t, 2, rows[1]["nMatched"])
	require.EqualValues(t, 1, rows[1]["nModified"])
	require.EqualValues(t, 0, rows[1]["nUpserted"])
	require.EqualValues(t, 0, rows[2]["nMatched"])
	require.EqualValues(t, 1, rows[2]["nUpserted"])
	require.EqualValues(t, 2, rows[3]["ndeleted"])
	require.EqualValues(t, 3, rows[4]["nreturned"])
	require.EqualValues(t, 3, rows[4]["docsExamined"])
	require.EqualValues(t, 1, rows[5]["docsExamined"])
	require.Equal(t, id, rows[4]["cursorid"])
	require.NotContains(t, rows[4], "cursorExhausted")
	require.Equal(t, id, rows[5]["cursorid"])
	require.Equal(t, true, rows[5]["cursorExhausted"])
	require.EqualValues(t, 1, rows[5]["nreturned"])
	for i, counts := range [][3]int{{1, 1, 0}, {1, 0, 0}, {0, 0, 0}, {0, 0, 1}} {
		row := rows[6+i]
		require.Equal(t, "command", row["op"])
		require.EqualValues(t, counts[0], row["nMatched"])
		require.EqualValues(t, counts[1], row["nModified"])
		require.EqualValues(t, counts[2], row["nUpserted"])
		require.NotContains(t, row, "ndeleted")
	}
	require.EqualValues(t, 1, rows[10]["ndeleted"])
	require.EqualValues(t, 0, rows[11]["ndeleted"])
	require.NotContains(t, rows[10], "nMatched")
	require.Equal(t, "command", rows[12]["op"])
	require.EqualValues(t, 1, rows[12]["nreturned"])
	require.NotContains(t, rows[12], "cursorid")
	require.EqualValues(t, 0, rows[12]["docsExamined"])
	require.NoError(t, logs.Drop(ctx))

	profile(1, bson.E{Key: "filter", Value: bson.M{"docsExamined": 5}})
	require.NoError(t, c.FindOne(ctx, bson.M{}, options.FindOne().SetSkip(4)).Err())
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	ids, err := c.Distinct(ctx, "_id", bson.M{})
	require.NoError(t, err)
	require.Len(t, ids, 5)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"count", c.Name()}, {"query", bson.M{"_id": bson.M{"$exists": true}}}}).Err())
	profile(0, bson.E{Key: "filter", Value: "unset"})
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3, "%v", rows)
	require.EqualValues(t, 1, rows[0]["nreturned"])
	for i, cmd := range []string{"find", "distinct", "count"} {
		require.Contains(t, rows[i]["command"], cmd)
		require.EqualValues(t, 5, rows[i]["docsExamined"])
	}
	require.NoError(t, logs.Drop(ctx))

	profile(2)
	cur, err = c.Aggregate(ctx, mongo.Pipeline{{{"$project", bson.M{"v": 1}}}}, options.Aggregate().SetBatchSize(3))
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &found))
	require.Len(t, found, 5)
	cur, err = c.Aggregate(ctx, mongo.Pipeline{{{"$unionWith", c.Name()}}, {{"$count", "total"}}})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &found))
	require.Len(t, found, 1)
	require.EqualValues(t, 10, found[0]["total"])
	cur, err = c.Aggregate(ctx, mongo.Pipeline{{{"$out", "profile_output"}}})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &found))
	require.Empty(t, found)
	profile(0)
	vectors := db.Collection("profile_vectors")
	_, err = vectors.InsertMany(ctx, []any{bson.M{"embedding": bson.A{1, 0}}, bson.M{"embedding": bson.A{0, 1}}})
	require.NoError(t, err)
	profile(2)
	cur, err = vectors.Aggregate(ctx, mongo.Pipeline{{{"$vectorSearch", bson.M{"path": "embedding", "queryVector": bson.A{1, 0}, "exact": true, "limit": 1}}}})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &found))
	require.Len(t, found, 1)
	profile(1, bson.E{Key: "filter", Value: bson.M{"docsExamined": 5}})
	cur, err = c.Aggregate(ctx, mongo.Pipeline{{{"$group", bson.M{"_id": "$v"}}}})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &found))
	profile(0, bson.E{Key: "filter", Value: "unset"})
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 6, "%v", rows)
	for i, n := range []int{3, 2, 10, 5, 2, 5} {
		require.EqualValues(t, n, rows[i]["docsExamined"])
	}
	require.Equal(t, "getmore", rows[1]["op"])
	require.EqualValues(t, 1, rows[2]["nreturned"])
	require.EqualValues(t, 0, rows[3]["nreturned"])
	require.EqualValues(t, 1, rows[4]["nreturned"])
	require.NoError(t, logs.Drop(ctx))

	// Two multi updates scan five documents each, even though the second
	// changes nothing. A sorted findAndModify must consume every candidate.
	profile(2)
	update := bson.M{"q": bson.M{}, "u": bson.M{"$set": bson.M{"seen": true}}, "multi": true}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"update", c.Name()}, {"updates", bson.A{update, update}}}).Err())
	require.NoError(t, c.FindOneAndUpdate(ctx, bson.M{}, bson.M{"$set": bson.M{"seen": false}}, options.FindOneAndUpdate().SetSort(bson.D{{"v", 1}})).Err())
	profile(1, bson.E{Key: "filter", Value: bson.M{"docsExamined": 2}})
	one := bson.M{"q": bson.M{}, "limit": 1}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"delete", c.Name()}, {"deletes", bson.A{one, one}}}).Err())
	profile(0, bson.E{Key: "filter", Value: "unset"})
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3, "%v", rows)
	require.EqualValues(t, 10, rows[0]["docsExamined"])
	require.EqualValues(t, 10, rows[0]["nMatched"])
	require.EqualValues(t, 5, rows[0]["nModified"])
	require.EqualValues(t, 5, rows[1]["docsExamined"])
	require.EqualValues(t, 2, rows[2]["docsExamined"])
	require.EqualValues(t, 2, rows[2]["ndeleted"])
	require.NoError(t, logs.Drop(ctx))

	// A pre-created collection must be capped. Use a small document limit to
	// verify immediate oldest-first eviction independently of size cleanup.
	require.NoError(t, db.CreateCollection(ctx, "system.profile"))
	require.Error(t, local.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	require.EqualValues(t, 0, profile(-1)["was"])
	require.NoError(t, logs.Drop(ctx))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", "system.profile"}, {"capped", true}, {"size", 1048576}, {"max", 2}}).Err())
	profile(2)
	for n := 1; n <= 3; n++ {
		docs := make([]any, n)
		for j := range docs {
			docs[j] = bson.M{"v": j}
		}
		_, err = c.InsertMany(ctx, docs)
		require.NoError(t, err)
	}
	profile(0)
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, rows[0]["ninserted"])
	require.EqualValues(t, 3, rows[1]["ninserted"])
	require.NoError(t, logs.Drop(ctx))
}

// TestProfilerCursorReads checks empty and resumed cursor batches.
func TestProfilerCursorReads(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires capped collections and a change journal")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	profile := func(level int) {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", level}}).Err())
	}
	check := func(id int64, journal bool, counts ...int) {
		t.Helper()
		profile(0)
		logs := db.Collection("system.profile")
		cur, err := logs.Find(ctx, bson.M{"cursorid": id}, options.Find().SetSort(bson.D{{"$natural", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, len(counts), "%v", rows)
		for i, count := range counts {
			if !journal && i == 1 {
				// awaitData can poll more than once before its deadline.
				require.GreaterOrEqual(t, rows[i]["docsExamined"].(int64), int64(count))
			} else {
				require.EqualValues(t, count, rows[i]["docsExamined"], "%v", rows)
			}
			if journal {
				require.EqualValues(t, count, rows[i]["nJournalRecordsExamined"])
			} else {
				require.NotContains(t, rows[i], "nJournalRecordsExamined")
			}
		}
		require.EqualValues(t, 0, rows[1]["nreturned"])
		require.EqualValues(t, 1, rows[2]["nreturned"])
		require.NoError(t, logs.Drop(ctx))
	}
	for _, kind := range []options.CursorType{options.Tailable, options.TailableAwait} {
		tail := db.Collection(fmt.Sprintf("tail%d", kind))
		require.NoError(t, db.CreateCollection(ctx, tail.Name(), options.CreateCollection().SetCapped(true).SetSizeInBytes(1<<20)))
		_, err := tail.InsertOne(ctx, bson.M{"v": 1})
		require.NoError(t, err)
		profile(2)
		opts := options.Find().SetCursorType(kind).SetBatchSize(2)
		if kind == options.TailableAwait {
			opts.SetMaxAwaitTime(100 * time.Millisecond)
		}
		cur, err := tail.Find(ctx, bson.M{}, opts)
		require.NoError(t, err)
		id := cur.ID()
		require.NotZero(t, id)
		require.True(t, cur.TryNext(ctx))
		require.False(t, cur.TryNext(ctx))
		require.NoError(t, cur.Err())
		_, err = tail.InsertOne(ctx, bson.M{"v": 2})
		require.NoError(t, err)
		require.True(t, cur.TryNext(ctx), "%v", cur.Err())
		require.Equal(t, id, cur.ID())
		require.NoError(t, cur.Close(ctx))
		// Each poll rereads the last delivered document to locate the checkpoint.
		check(id, false, 1, 1, 2)
	}
	_, err := c.InsertOne(ctx, bson.M{"v": 0})
	require.NoError(t, err)
	profile(2)
	stream, err := c.Watch(ctx, mongo.Pipeline{{{"$match", bson.M{"fullDocument.v": 2}}}}, options.ChangeStream().SetMaxAwaitTime(100*time.Millisecond))
	require.NoError(t, err)
	id := stream.ID()
	require.NotZero(t, id)
	// Drain the empty initial batch, then issue one idle getMore.
	require.False(t, stream.TryNext(ctx))
	require.NoError(t, stream.Err())
	require.False(t, stream.TryNext(ctx))
	require.NoError(t, stream.Err())
	_, err = c.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}})
	require.NoError(t, err)
	require.True(t, stream.TryNext(ctx), "%v", stream.Err())
	require.NoError(t, stream.Close(ctx))
	check(id, true, 0, 0, 2)
}

// TestProfilerErrors compares profiler fields with the original wire errors.
func TestProfilerErrors(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires capped profiler storage")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	_, err := c.InsertOne(ctx, bson.M{"_id": 0})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	failed := func(cmd bson.D) mongo.CommandError {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, db.RunCommand(ctx, cmd).Err(), &ce)
		return ce
	}
	failed(bson.D{{"find", c.Name()}, {"limit", "bad"}})
	failed(bson.D{{"aggregate", c.Name()}, {"pipeline", bson.A{bson.M{"$oops": 1}}}, {"cursor", bson.M{}}})
	failed(bson.D{{"getMore", int64(12345)}, {"collection", c.Name()}})
	invalid := bson.D{{"find", c.Name()}, {"filter", bson.M{"$privateValue": 1}}}
	query := failed(invalid)
	require.Contains(t, query.Message, "privateValue")
	division := failed(bson.D{{"aggregate", c.Name()}, {"pipeline", bson.A{bson.M{"$project": bson.M{"bad": bson.M{"$divide": bson.A{1, "$_id"}}}}}}, {"cursor", bson.M{}}})
	modify := failed(bson.D{{"findAndModify", c.Name()}, {"query", bson.M{}}, {"update", bson.M{"$set": bson.M{"_id": 2}}}})
	_, err = c.InsertOne(ctx, bson.M{"_id": 0})
	require.True(t, mongo.IsDuplicateKeyError(err))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", bson.M{"errCode": query.Code, "errName": query.Name, "ok": 0}}}).Err())
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	failed(invalid)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err := db.Collection("system.profile").Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 5, "%v", rows)
	for i, ce := range []mongo.CommandError{query, division, modify, {}, query} {
		row := rows[i]
		if i == 3 {
			require.EqualValues(t, 0, row["ninserted"])
			require.NotContains(t, row, "errCode")
			continue
		}
		require.EqualValues(t, 0, row["ok"])
		require.Equal(t, ce.Code, row["errCode"])
		require.Equal(t, ce.Name, row["errName"])
		require.Equal(t, "[redacted]", row["errMsg"])
		require.NotContains(t, fmt.Sprint(row), "privateValue")
		require.NotContains(t, row, "nreturned")
	}
	require.EqualValues(t, 1, rows[1]["docsExamined"])
	require.EqualValues(t, 1, rows[2]["docsExamined"])

	// The first result succeeds. Division by zero occurs on getMore.
	_, err = c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", bson.M{"ok": 0}}}).Err())
	cursor, err := c.Aggregate(ctx, mongo.Pipeline{
		{{"$sort", bson.M{"_id": -1}}},
		{{"$project", bson.M{"bad": bson.M{"$divide": bson.A{1, "$_id"}}}}},
	}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	id := cursor.ID()
	require.NotZero(t, id)
	require.True(t, cursor.Next(ctx))
	require.False(t, cursor.Next(ctx))
	var batchError mongo.CommandError
	require.ErrorAs(t, cursor.Err(), &batchError)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	var row bson.M
	require.NoError(t, db.Collection("system.profile").FindOne(ctx, bson.M{"cursorid": id}).Decode(&row))
	require.Equal(t, "getmore", row["op"])
	require.Equal(t, batchError.Code, row["errCode"])
	require.NotContains(t, row, "nreturned")
}

// TestProfilerPlans checks actual access paths and plan-based sampling.
func TestProfilerPlans(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires capped profiler storage")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	_, err := c.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}, bson.M{"v": 3}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	cur, err := c.Find(ctx, bson.M{}, options.Find().SetBatchSize(2))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 3)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"count", c.Name()}}).Err())
	_, err = c.UpdateMany(ctx, bson.M{}, bson.M{"$set": bson.M{"v": 4}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", bson.M{"planSummary": "COLLSCAN"}}}).Err())
	_, err = c.InsertOne(ctx, bson.M{"v": 5})
	require.NoError(t, err)
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	logs := db.Collection("system.profile")
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 5, "%v", rows)
	for i, op := range []string{"query", "getmore", "command", "update", "query"} {
		require.Equal(t, op, rows[i]["op"])
		plan := "COLLSCAN"
		if op == "command" {
			plan = "RECORD_STORE_FAST_COUNT"
		}
		require.Equal(t, plan, rows[i]["planSummary"], "%v", rows[i])
		require.EqualValues(t, 0, rows[i]["keysExamined"])
	}
	if setup.IsSQLite(t) {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", -1}, {"other", 1}}, Options: options.Index().SetName("by_value")})
		require.NoError(t, err)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		require.NoError(t, c.FindOne(ctx, bson.M{"v": 5}, options.FindOne().SetHint("by_value")).Err())
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		var row bson.M
		require.NoError(t, logs.FindOne(ctx, bson.M{}, options.FindOne().SetSort(bson.D{{"$natural", -1}})).Decode(&row))
		require.Equal(t, "IXSCAN { v: -1, other: 1 }", row["planSummary"], "%v", row)
		require.Equal(t, bson.A{"by_value"}, row["indexesUsed"])
		require.EqualValues(t, 1, row["keysExamined"], "%v", row)
	}
	require.NoError(t, logs.Drop(ctx))
	data := make([]any, 1024)
	for i := range data {
		data[i] = bson.M{"_id": fmt.Sprintf("key%04d", i), "group": fmt.Sprintf("group%04d", i)}
	}
	_, err = c.InsertMany(ctx, data)
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"group", "hashed"}}, Options: options.Index().SetName("by_group")})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	opts := options.FindOne()
	if setup.IsSQLStore(t) {
		opts.SetHint("by_group")
	}
	require.NoError(t, c.FindOne(ctx, bson.M{"group": "group0001"}, opts).Err())
	_, err = c.UpdateOne(ctx, bson.M{"_id": "key0001"}, bson.M{"$set": bson.M{"seen": true}})
	require.NoError(t, err)
	statement := func(filter bson.M) bson.M {
		return bson.M{"q": filter, "u": bson.M{"$set": bson.M{"seen": true}}}
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"update", c.Name()}, {"updates", bson.A{
		statement(bson.M{"_id": "key0001"}), statement(bson.M{}), statement(bson.M{"_id": "key0002"}),
	}}}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3)
	require.Equal(t, `IXSCAN { group: "hashed" }`, rows[0]["planSummary"], "%v", rows)
	require.Equal(t, bson.A{"by_group"}, rows[0]["indexesUsed"])
	require.Equal(t, "IXSCAN { _id: 1 }", rows[1]["planSummary"], "%v", rows)
	require.Equal(t, bson.A{"_id_"}, rows[1]["indexesUsed"])
	require.Equal(t, "IXSCAN { _id: 1 }, COLLSCAN", rows[2]["planSummary"], "%v", rows[2])
	require.Equal(t, bson.A{"_id_"}, rows[2]["indexesUsed"])
	require.EqualValues(t, 1, rows[1]["keysExamined"], "%v", rows[1])
	require.EqualValues(t, 2, rows[2]["keysExamined"], "%v", rows[2])
	require.EqualValues(t, 1, rows[0]["keysExamined"], "%v", rows[0])
	require.NoError(t, logs.Drop(ctx))

	// A single hashed bucket can span batches. Fractional values with
	// the same truncated integer share a key but fail the BSON recheck.
	_, err = c.InsertMany(ctx, []any{bson.M{"group": 7.1}, bson.M{"group": 7.2}, bson.M{"group": 7.3}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	hashedOpts := options.Find().SetBatchSize(1)
	if setup.IsSQLStore(t) {
		hashedOpts.SetHint("by_group")
	}
	cur, err = c.Find(ctx, bson.M{"group": int32(7)}, hashedOpts)
	require.NoError(t, err)
	docs = nil
	require.NoError(t, cur.All(ctx, &docs))
	require.Empty(t, docs)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	var collision bson.M
	require.NoError(t, logs.FindOne(ctx, bson.M{"op": "query"}).Decode(&collision))
	require.EqualValues(t, 3, collision["keysExamined"], "%v", collision)
	require.EqualValues(t, 0, collision["nreturned"])
	require.NoError(t, logs.Drop(ctx))

	_, err = c.InsertMany(ctx, []any{bson.M{"group": "duplicate"}, bson.M{"group": "duplicate"}, bson.M{"group": "duplicate"}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	cur, err = c.Find(ctx, bson.M{"group": bson.M{"$eq": "duplicate"}}, hashedOpts.SetBatchSize(2))
	require.NoError(t, err)
	hashedID := cur.ID()
	require.NotZero(t, hashedID)
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 3)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = logs.Find(ctx, bson.M{"cursorid": hashedID}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 1, rows[1]["keysExamined"], "%v", rows)
	require.NoError(t, logs.Drop(ctx))

	// A branch opened only on getMore still belongs to the originating plan.
	union := db.Collection("branch_plans")
	_, err = union.InsertMany(ctx, []any{bson.M{"a": 2, "b": 5}, bson.M{"a": 2, "b": 4}, bson.M{"a": 3, "b": 5}})
	require.NoError(t, err)
	for _, key := range []string{"a", "b"} {
		_, err = union.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{key, 1}}})
		require.NoError(t, err)
	}
	const summary = "IXSCAN { a: 1 }, IXSCAN { b: 1 }"
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", bson.M{"planSummary": summary}}}).Err())
	cur, err = union.Find(ctx, bson.M{"$or": bson.A{bson.M{"a": 2}, bson.M{"b": 5}}}, options.Find().SetReturnKey(true).SetBatchSize(1))
	require.NoError(t, err)
	id := cur.ID()
	require.NotZero(t, id)
	docs = nil
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 3)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err = logs.Find(ctx, bson.M{"cursorid": id}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 4, "%v", rows)
	// The first document contributes one key to each scan. The second
	// occurrence is discarded before projection, after examining its key.
	var totalKeys int64
	for _, row := range rows {
		require.Equal(t, summary, row["planSummary"])
		require.IsType(t, int64(0), row["keysExamined"], "%v", row)
		totalKeys += row["keysExamined"].(int64)
		require.Equal(t, bson.A{"a_1", "b_1"}, row["indexesUsed"])
	}
	require.EqualValues(t, 4, totalKeys, "%v", rows)
	require.EqualValues(t, 1, rows[0]["keysExamined"])
	require.Equal(t, true, rows[3]["cursorExhausted"])

	// A multikey branch counts distinct matching entries, including
	// entries belonging to a document also found through the other branch.
	require.NoError(t, logs.Drop(ctx))
	_, err = union.InsertOne(ctx, bson.M{"a": bson.A{6, 6, 7, 8}, "b": 5})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	cur, err = union.Find(ctx, bson.M{"$or": bson.A{bson.M{"a": bson.M{"$in": bson.A{6, 7}}}, bson.M{"b": 5}}}, options.Find().SetProjection(bson.M{"key": bson.M{"$meta": "indexKey"}}))
	require.NoError(t, err)
	docs = nil
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 3)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	var multi bson.M
	require.NoError(t, logs.FindOne(ctx, bson.M{"op": "query"}).Decode(&multi))
	require.EqualValues(t, 5, multi["keysExamined"], "%v", multi)
	require.NoError(t, logs.Drop(ctx))

	local := db.Collection("local_lookup")
	_, err = local.InsertOne(ctx, bson.M{"ref": "key0001"})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	cur, err = local.Aggregate(ctx, mongo.Pipeline{{{"$lookup", bson.M{"from": c.Name(), "localField": "ref", "foreignField": "_id", "as": "matches"}}}}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	id = cur.ID()
	require.NotZero(t, id)
	docs = nil
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 1)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = logs.Find(ctx, bson.M{"cursorid": id}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.NotContains(t, rows[0], "execStats")
	require.Equal(t, "COLLSCAN", rows[1]["planSummary"])
	require.EqualValues(t, 0, rows[1]["docsExamined"])
	require.EqualValues(t, 1, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[1]["keysExamined"])
	require.Equal(t, bson.M{"isEOF": int32(1), "nReturned": int64(1), "totalKeysExamined": int64(1), "totalDocsExamined": int64(2), "collectionScans": int64(1), "indexesUsed": bson.A{"_id_"}}, rows[1]["execStats"])

	require.NoError(t, logs.Drop(ctx))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", bson.M{"execStats.collectionScans": 2}}}).Err())
	cur, err = local.Aggregate(ctx, mongo.Pipeline{{{"$unionWith", local.Name()}}})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &docs))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	var record bson.M
	require.NoError(t, logs.FindOne(ctx, bson.M{"execStats.nReturned": 2, "execStats.totalDocsExamined": 2, "execStats.totalKeysExamined": 0}).Decode(&record))

	require.NoError(t, logs.Drop(ctx))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	cur, err = c.Find(ctx, bson.M{"_id": "key0001"}, options.Find().SetBatchSize(1))
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &docs))
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"_id": "not-present"}).Err(), mongo.ErrNoDocuments)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"count", c.Name()}, {"query", bson.M{"_id": "key0001"}}}).Err())
	_, err = c.Distinct(ctx, "group", bson.M{"_id": "key0001"})
	require.NoError(t, err)
	values, err := c.Distinct(ctx, "missing", bson.M{"_id": "key0001"})
	require.Empty(t, values)
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 6, "%v", rows)
	for i, want := range []int{1, 0, 0, 1, 1, 1} {
		if i == 2 && setup.IsMySQL(t) && rows[i]["planSummary"] == nil {
			require.NotContains(t, rows[i], "keysExamined")
			continue
		}
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows[i])
	}
}

// TestProfilerRetention measures the wire size to include namespace and command overhead.
func TestProfilerRetention(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires capped profiler storage")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	logs := db.Collection("system.profile")
	level := func(t *testing.T, n int) {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", n}}).Err())
	}
	insert := func(t *testing.T, n int) {
		t.Helper()

		docs := make([]any, n)
		for i := range docs {
			docs[i] = bson.M{"v": i}
		}
		_, err := c.InsertMany(ctx, docs)
		require.NoError(t, err)
	}
	level(t, 2)
	insert(t, 1)
	level(t, 0)
	raw, err := logs.FindOne(ctx, bson.M{}).Raw()
	require.NoError(t, err)
	size := len(raw)
	for _, tc := range []struct {
		name             string
		limit, max, keep int
	}{
		{"Exact", size * 2, 0, 2}, {"Short", size*2 - 1, 0, 1}, {"Count", size * 4, 2, 2}, {"Oversized", size - 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, logs.Drop(ctx))
			require.NoError(t, db.RunCommand(ctx, bson.D{{"create", "system.profile"}, {"capped", true}, {"size", tc.limit}, {"max", tc.max}}).Err())
			level(t, 2)
			insert(t, 1)
			insert(t, 2)
			level(t, 0)
			level(t, 2)
			insert(t, 3)
			insert(t, 4)
			level(t, 0)
			cur, err := logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, tc.keep, "%v", rows)
			for i, row := range rows {
				require.EqualValues(t, 5-tc.keep+i, row["ninserted"])
			}
		})
	}

	// A larger query profile cannot displace an insert that fits exactly.
	require.NoError(t, logs.Drop(ctx))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", "system.profile"}, {"capped", true}, {"size", size}}).Err())
	level(t, 2)
	insert(t, 1)
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	level(t, 0)
	var kept bson.M
	require.NoError(t, logs.FindOne(ctx, bson.M{}).Decode(&kept))
	require.Equal(t, "insert", kept["op"])
	count, err := logs.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	if setup.IsSQLite(t) {
		// Compact uses the periodic cleanup path. Empty SQL page space must not
		// cause a percentage of otherwise valid records to be dropped.
		require.NoError(t, logs.Drop(ctx))
		require.NoError(t, db.RunCommand(ctx, bson.D{{"create", "system.profile"}, {"capped", true}, {"size", size * 20}}).Err())
		level(t, 2)
		for range 20 {
			insert(t, 1)
		}
		level(t, 0)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"compact", "system.profile"}}).Err())
		count, err = logs.CountDocuments(ctx, bson.M{})
		require.NoError(t, err)
		require.EqualValues(t, 20, count)
	}
}

// TestProfilerFilters exercises predicate validation and evaluation on stored metrics.
func TestProfilerFilters(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires capped profiler storage")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	logs := db.Collection("system.profile")
	configure := func(filter any) error { return db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", filter}}).Err() }
	filter := bson.M{
		"$nor":        bson.A{bson.M{"op": bson.M{"$ne": "insert"}}},
		"op":          bson.M{"$nin": bson.A{"query", "remove"}},
		"errCode":     bson.M{"$exists": false},
		"ninserted":   bson.M{"$not": bson.M{"$gte": 5}, "$mod": bson.A{2, 0}},
		"$expr":       bson.M{"$gt": bson.A{"$ninserted", bson.M{"$multiply": bson.A{1, 2}}}},
		"$sampleRate": 1,
	}
	require.NoError(t, configure(filter))
	var unknown mongo.CommandError
	require.ErrorAs(t, configure(bson.M{"missingMetric": 1}), &unknown)
	require.EqualValues(t, 4910200, unknown.Code)
	for _, bad := range []bson.M{
		{"$nor": bson.A{}}, {"$or": bson.A{bson.M{"op": "insert"}, bson.M{"$where": "true"}}},
		{"op": bson.M{"$not": bson.M{}}}, {"op": bson.M{"$nin": "query"}},
		{"ninserted": bson.M{"$mod": bson.A{0, 1}}}, {"indexesUsed": bson.M{"$size": -1}},
		{"$expr": bson.M{"$gt": bson.A{1}}}, {"$expr": bson.M{"$eq": bson.A{"$missingMetric", 1}}},
		{"$expr": bson.M{"$gt": bson.A{1, bson.M{"$function": bson.M{}}}}},
		{"$sampleRate": 2},
		{"op": bson.M{"$not": bson.M{"$regex": "["}}},
		{"op": bson.M{"$nin": bson.A{primitive.Regex{Pattern: "["}}}},
	} {
		require.Error(t, configure(bad), "%v", bad)
	}
	for n := 1; n <= 6; n++ {
		docs := make([]any, n)
		for i := range docs {
			docs[i] = bson.M{"v": i}
		}
		_, err := c.InsertMany(ctx, docs)
		require.NoError(t, err)
	}
	require.NoError(t, configure(bson.M{"$sampleRate": 0}))
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	require.NoError(t, configure(bson.M{"$expr": bson.M{"$gt": bson.A{"$docsExamined", "$nreturned"}}, "execStats.indexesUsed": bson.M{"$size": 0}}))
	cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$group", bson.M{"_id": nil, "total": bson.M{"$sum": "$v"}}}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2, "%v", rows)
	require.EqualValues(t, 4, rows[0]["ninserted"])
	require.EqualValues(t, 21, rows[1]["docsExamined"])

	// Namespace lookahead and dotted command paths use the same matcher.
	require.NoError(t, logs.Drop(ctx))
	re := primitive.Regex{Pattern: "^(?=TestProfilerFilters)"}
	require.NoError(t, configure(bson.D{
		{"ns", re},
		{"command.find", bson.D{{"$options", "i"}, {"$regex", "^" + strings.ToUpper(c.Name()) + "$"}}},
		{"op", bson.M{"$nin": bson.A{primitive.Regex{Pattern: "^ins"}}}},
		{"planSummary", bson.M{"$not": bson.M{"$regex": "^IXSCAN"}}},
	}))
	for _, tc := range []struct {
		predicate bson.M
		code      int32
	}{
		{bson.M{"$regex": "["}, 51091},
		{bson.M{"$regex": "a", "$options": "z"}, 51108},
		{bson.M{"$options": "i"}, 2},
		{bson.M{"$regex": strings.Repeat("a", 4097)}, 2},
	} {
		var ce mongo.CommandError
		require.ErrorAs(t, configure(bson.M{"op": tc.predicate}), &ce)
		require.Equal(t, tc.code, ce.Code)
	}
	var status bson.M
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", -1}}).Decode(&status))
	require.Equal(t, re, status["filter"].(bson.M)["ns"])
	_, err = c.InsertOne(ctx, bson.M{"v": "ignored"})
	require.NoError(t, err)
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err = logs.Find(ctx, bson.M{})
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1, "%v", rows)
	require.Equal(t, "query", rows[0]["op"])

	// Choose thresholds by operation. A rejected replacement must leave
	// the active predicate intact, including its conditional branches.
	require.NoError(t, logs.Drop(ctx))
	branch := bson.M{
		"case": bson.M{"$in": bson.A{bson.M{"$toUpper": "$op"}, bson.A{"INSERT", "UPDATE"}}},
		"then": bson.M{"$cond": bson.M{
			"if":   bson.M{"$isNumber": "$ninserted"},
			"then": bson.M{"$gte": bson.A{"$ninserted", 2}},
			"else": false,
		}},
	}
	require.NoError(t, configure(bson.M{"$expr": bson.M{"$switch": bson.M{
		"branches": bson.A{branch}, "default": false,
	}}}))
	require.ErrorAs(t, configure(bson.M{"$expr": bson.M{"$cond": bson.A{true, true, "$missingMetric"}}}), &unknown)
	require.EqualValues(t, 4910200, unknown.Code)
	_, err = c.InsertOne(ctx, bson.M{"v": 10})
	require.NoError(t, err)
	_, err = c.InsertMany(ctx, []any{bson.M{"v": 11}, bson.M{"v": 12}})
	require.NoError(t, err)
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err = logs.Find(ctx, bson.M{})
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1, "%v", rows)
	require.EqualValues(t, 2, rows[0]["ninserted"])

	require.NoError(t, logs.Drop(ctx))
	scoped := bson.M{"$let": bson.M{
		"vars": bson.M{
			"count": bson.M{"$convert": bson.M{"input": "$$CURRENT.ninserted", "to": "long", "onNull": 0}},
			"year":  bson.M{"$year": bson.M{"date": "$$ROOT.ts", "timezone": "UTC"}},
		},
		"in": bson.M{"$and": bson.A{
			bson.M{"$gte": bson.A{"$$year", 2000}},
			bson.M{"$eq": bson.A{"$$count", 2}},
		}},
	}}
	require.NoError(t, configure(bson.M{"$expr": scoped}))
	for ref, code := range map[string]int32{"$$ROOT.unknown": 4910200, "$$CURRENT.unknown": 4910200, "$$count": 17276} {
		var ce mongo.CommandError
		require.ErrorAs(t, configure(bson.M{"$expr": bson.M{"$cond": bson.A{true, true, ref}}}), &ce)
		require.Equal(t, code, ce.Code, ref)
	}
	require.NoError(t, c.FindOne(ctx, bson.M{}).Err())
	_, err = c.InsertOne(ctx, bson.M{"v": 13})
	require.NoError(t, err)
	_, err = c.InsertMany(ctx, []any{bson.M{"v": 14}, bson.M{"v": 15}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err = logs.Find(ctx, bson.M{})
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1, "%v", rows)
	require.EqualValues(t, 2, rows[0]["ninserted"])

	// MongoDB accepts $$NOW in profiler filters but does not bind it.
	// A failed expression skips the record without changing the write.
	require.NoError(t, logs.Drop(ctx))
	systemFilter := bson.M{"$expr": bson.M{"$cond": bson.A{
		bson.M{"$eq": bson.A{"$$ROOT.ninserted", int32(2)}},
		bson.M{"$eq": bson.A{bson.M{"$type": "$$SEARCH_META.count"}, "missing"}},
		bson.M{"$ifNull": bson.A{"$$NOW", true}},
	}}}
	require.NoError(t, configure(systemFilter))
	var active bson.M
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", -1}}).Decode(&active))
	require.Equal(t, systemFilter, active["filter"])
	_, err = c.InsertOne(ctx, bson.M{"v": 16})
	require.NoError(t, err)
	_, err = c.InsertMany(ctx, []any{bson.M{"v": 17}, bson.M{"v": 18}})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err = logs.Find(ctx, bson.M{})
	require.NoError(t, err)
	rows = nil
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 1, "%v", rows)
	require.EqualValues(t, 2, rows[0]["ninserted"])

}

func TestProfilerCompoundHash(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires capped profiler storage")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	equal, err := primitive.ParseDecimal128("42.00")
	require.NoError(t, err)
	other, err := primitive.ParseDecimal128("43")
	require.NoError(t, err)
	bin := primitive.Binary{Subtype: 128, Data: []byte{1, 2}}
	empty := primitive.Binary{Data: []byte{}}
	docs := []any{
		bson.M{"tenant": nil, "value": 7.1, "rank": 10},
		bson.M{"value": 7.1, "rank": 11},
		bson.M{"value": 7.9, "rank": 12},
		bson.M{"tenant": bin, "value": 7.1, "rank": 13},
		bson.M{"tenant": primitive.Binary{Data: bin.Data}, "value": 7.1, "rank": 14},
		bson.M{"tenant": empty, "value": 7.1, "rank": 15},
		bson.M{"tenant": equal, "value": 7.1, "rank": 1},
		bson.M{"tenant": other, "value": 7.1, "rank": 1},
		bson.M{"tenant": int64(42), "value": 7.9, "rank": 2},
		bson.M{"tenant": 42.0, "value": 7.1, "rank": 3},
		bson.M{"tenant": "east", "value": 7.1, "rank": 1},
		bson.M{"tenant": "east", "value": 7.9, "rank": 2},
		bson.M{"tenant": "west", "value": 7.1, "rank": 1},
		bson.M{"tenant": "east", "value": 9, "rank": 3},
	}
	for i := 0; i < 1024; i++ {
		docs = append(docs, bson.M{"tenant": fmt.Sprint(i), "value": i + 10, "rank": i})
	}
	_, err = c.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"value", "hashed"}, {"rank", -1}}, Options: options.Index().SetName("tenant_hash")})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	type lookup struct {
		tenant   any
		operand  any
		hits     int
		values   []any
		residual bson.M
	}
	cases := []lookup{
		{nil, 7.1, 3, []any{7.1, 7.1}, nil},
		{bin, 7.1, 1, []any{7.1}, nil},
		{empty, 7.1, 1, []any{7.1}, nil},
		{bson.M{"$in": bson.A{nil, bin, "east", "east"}}, 7.1, 6, []any{7.1, 7.1, 7.1, 7.1}, nil},
		{int32(42), 7.1, 3, []any{7.1, 7.1}, nil},
		{equal, 7.1, 3, []any{7.1, 7.1}, nil},
		{int64(42), 7.1, 3, []any{7.1, 7.1}, nil},
		{42.0, 7.1, 3, []any{7.1, 7.1}, nil},
		{"east", 7.1, 2, []any{7.1}, nil},
		// Duplicate operands and misses add no entries. 7.9 fails the BSON recheck.
		{"east", bson.M{"$in": bson.A{7.1, 9, 9, 8888}}, 3, []any{7.1, int32(9)}, nil},
		{"east", bson.M{"$in": bson.A{7.1, 7.9}}, 2, []any{7.1, 7.9}, nil},
		{"east", bson.M{"$in": bson.A{8888, 8889}}, 0, nil, nil},
		// A handler-only rejection still examines both entries in the east bucket.
		{"east", 7.1, 2, nil, bson.M{"tags": bson.M{"$size": 2}}},
		{"east", 7.1, 2, nil, bson.M{"$expr": bson.M{"$eq": bson.A{"$rank", 99999}}}},
	}
	nested := lookup{tenant: "east", operand: 7.1, hits: 2, residual: bson.M{
		"$and": bson.A{bson.M{"tags": bson.M{"$size": 2}}},
	}}
	cases = append(cases, nested)
	hinted := len(cases)
	cases = append(cases, nested, lookup{tenant: "east", operand: 7.1, hits: 2, residual: bson.M{"tags": bson.M{"$size": 2}}})
	if setup.IsSQLStore(t) {
		cases = append(cases, lookup{tenant: "east", operand: bson.M{"$in": bson.A{7.1, 9}}, hits: 3, values: []any{7.1, int32(9)}})
	}
	for i, tc := range cases {
		filter := bson.M{"tenant": tc.tenant, "value": tc.operand}
		if _, wrapped := tc.residual["$and"]; wrapped {
			filter = bson.M{"$and": bson.A{bson.M{"tenant": tc.tenant}, bson.M{"value": tc.operand}, tc.residual}}
		} else {
			for field, value := range tc.residual {
				filter[field] = value
			}
		}
		opts := options.Find()
		if i < hinted {
			opts.SetHint("tenant_hash")
		}
		cur, err := c.Find(ctx, filter, opts)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var values []any
		for _, row := range rows {
			switch tc.tenant.(type) {
			case bson.M:
				require.Contains(t, []any{nil, bin, "east"}, row["tenant"])
			case int32, int64, float64, primitive.Decimal128:
				require.Contains(t, []any{equal, 42.0}, row["tenant"])
			default:
				require.Equal(t, tc.tenant, row["tenant"])
			}
			values = append(values, row["value"])
		}
		require.ElementsMatch(t, tc.values, values)
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err := db.Collection("system.profile").Find(ctx, bson.M{"op": "query"}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var records []bson.M
	require.NoError(t, cur.All(ctx, &records))
	require.Len(t, records, len(cases))
	for i, record := range records {
		examined := cases[i].hits
		returned := len(cases[i].values)
		require.EqualValues(t, returned, record["nreturned"])
		// The Decimal128 predicate admits all SQL numeric types. MySQL may
		// choose a table scan even with a hint, which must report zero keys.
		if setup.IsMySQL(t) && cases[i].tenant == equal && record["planSummary"] == "COLLSCAN" {
			require.EqualValues(t, 0, record["keysExamined"])
			continue
		}
		require.Equal(t, `IXSCAN { tenant: 1, value: "hashed", rank: -1 }`, record["planSummary"])
		require.EqualValues(t, examined, record["keysExamined"], "%v", record)
		require.EqualValues(t, examined, record["docsExamined"])
	}
	t.Run("OmittedPrefix", func(t *testing.T) {
		// A hinted lookup can read the entire bucket across all
		// tenants. Three of the thirteen entries are collisions with 7.9.
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys:    bson.D{{"rank", 1}, {"tenant", 1}, {"value", "hashed"}},
			Options: options.Index().SetName("rank_tenant_hash"),
		})
		require.NoError(t, err)
		logs := db.Collection("system.profile")
		require.NoError(t, logs.Drop(ctx))
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		cur, err := c.Find(ctx, bson.M{"value": 7.1}, options.Find().SetHint("tenant_hash"))
		require.NoError(t, err)
		var matches []bson.M
		require.NoError(t, cur.All(ctx, &matches))
		require.Len(t, matches, 10)
		// Leave rank open but retain tenant equality before counting.
		cur, err = c.Find(ctx, bson.M{"tenant": "east", "value": 7.1}, options.Find().SetHint("rank_tenant_hash"))
		require.NoError(t, err)
		matches = nil
		require.NoError(t, cur.All(ctx, &matches))
		require.Len(t, matches, 1)
		require.Equal(t, "east", matches[0]["tenant"])
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		cur, err = logs.Find(ctx, bson.M{"op": "query"}, options.Find().SetSort(bson.D{{"$natural", 1}}))
		require.NoError(t, err)
		var records []bson.M
		require.NoError(t, cur.All(ctx, &records))
		require.Len(t, records, 2)
		require.EqualValues(t, 13, records[0]["keysExamined"], "%v", records)
		require.EqualValues(t, 10, records[0]["nreturned"])
		require.EqualValues(t, 2, records[1]["keysExamined"], "%v", records)
		require.EqualValues(t, 1, records[1]["nreturned"])
	})
	// Both values share a bucket. The descending suffix includes rank 2
	// at the lower endpoint and excludes rank 0 at the upper endpoint.
	logs := db.Collection("system.profile")
	require.NoError(t, logs.Drop(ctx))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	const bucket = int64(9174449368162552349)
	bound := func(rank int) bson.D { return bson.D{{"tenant", "east"}, {"value", bucket}, {"rank", rank}} }
	cur, err = c.Find(ctx, bson.M{}, options.Find().SetHint("tenant_hash").SetMin(bound(2)).SetMax(bound(0)).SetBatchSize(1))
	require.NoError(t, err)
	var hits []bson.M
	require.NoError(t, cur.All(ctx, &hits))
	require.Len(t, hits, 2)
	// The range visits both colliding keys even when a suffix or hash
	// equality rejects one or both documents after the scan.
	for _, tc := range []struct {
		filter bson.M
		want   int
	}{
		{bson.M{"rank": 2}, 1},
		{bson.M{"value": 7.1}, 1},
		{bson.M{"value": 9}, 0},
		{bson.M{"tenant": "west"}, 0},
	} {
		cur, err = c.Find(ctx, tc.filter, options.Find().SetHint("tenant_hash").SetMin(bound(2)).SetMax(bound(0)))
		require.NoError(t, err)
		hits = nil
		require.NoError(t, cur.All(ctx, &hits))
		require.Len(t, hits, tc.want)
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	records = nil
	require.NoError(t, cur.All(ctx, &records))
	require.Len(t, records, 7)
	for i, want := range []int{1, 1, 0, 2, 2, 2, 2} {
		require.EqualValues(t, want, records[i]["keysExamined"], "%v", records)
	}
}

// TestProfilerSecondaryKeys checks logical entries across cursor batches.
func TestProfilerSecondaryKeys(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires capped profiler storage")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	docs := []any{bson.M{"v": "b"}, bson.M{"v": "c"}}
	for i := 0; i < 512; i++ {
		docs = append(docs, bson.M{"v": fmt.Sprintf("z%04d", i)})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}}, Options: options.Index().SetName("by_v")})
	require.NoError(t, err)
	hint := "by_v"
	profile := func(filter bson.M, opts *options.FindOptions) []bson.M {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		cur, err := c.Find(ctx, filter, opts.SetHint(hint).SetBatchSize(1))
		require.NoError(t, err)
		var got []bson.M
		require.NoError(t, cur.All(ctx, &got))
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		logs := db.Collection("system.profile")
		cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.NoError(t, logs.Drop(ctx))
		return rows
	}
	nestedFilter := bson.M{"v": "b", "$and": bson.A{
		bson.M{"$and": bson.A{bson.M{"$expr": bson.M{"$eq": bson.A{"$v", "x"}}}}},
	}}
	nested := profile(nestedFilter, options.Find())
	if setup.IsSQLStore(t) {
		// Shared SQL needs explicit bounds for an ordinary logical index scan.
		require.Len(t, nested, 1)
		require.NotContains(t, nested[0], "keysExamined")
		nested = profile(nestedFilter, options.Find().SetMin(bson.D{{"v", "b"}}).SetMax(bson.D{{"v", "c"}}))
	}
	require.Len(t, nested, 1)
	require.EqualValues(t, 1, nested[0]["keysExamined"], "%v", nested)
	require.EqualValues(t, 0, nested[0]["nreturned"])
	// Explicit binary comparison is the same scan as an omitted locale.
	simple := profile(bson.M{}, options.Find().SetCollation(&options.Collation{Locale: "simple"}).SetMin(bson.D{{"v", "b"}}).SetMax(bson.D{{"v", "d"}}))
	require.Len(t, simple, 3)
	for i, want := range []int{1, 1, 0} {
		if setup.IsPostgreSQL(t) {
			want = 0
		}
		require.EqualValues(t, want, simple[i]["keysExamined"], "%v", simple)
	}
	// Explicit bounds visit b and c. The original filter returns only c.
	bounded := profile(bson.M{"v": "c"}, options.Find().SetMin(bson.D{{"v", "b"}}).SetMax(bson.D{{"v", "d"}}))
	require.Len(t, bounded, 2)
	require.EqualValues(t, 1, bounded[0]["nreturned"])
	if bounded[0]["planSummary"] == "COLLSCAN" {
		require.True(t, setup.IsPostgreSQL(t))
		require.EqualValues(t, 0, bounded[0]["keysExamined"])
	} else {
		require.EqualValues(t, 2, bounded[0]["keysExamined"], "%v", bounded)
	}
	require.EqualValues(t, 0, bounded[1]["keysExamined"])
	if setup.IsSQLite(t) || setup.IsMySQL(t) {
		ranged := profile(bson.M{"v": bson.D{{"$gte", "c"}, {"$lt", "z0001"}}}, options.Find())
		require.Len(t, ranged, 3, "%v", ranged)
		for i, want := range []int{1, 1, 0} {
			require.EqualValues(t, want, ranged[i]["keysExamined"], "%v", ranged)
		}
	}
	rows := profile(bson.M{}, options.Find().SetMin(bson.D{{"v", "b"}}).SetMax(bson.D{{"v", "d"}}))
	require.Len(t, rows, 3, "%v", rows)
	if setup.IsPostgreSQL(t) {
		// PostgreSQL evaluates explicit BSON intervals after a sequential scan.
		for _, row := range rows {
			require.Equal(t, "COLLSCAN", row["planSummary"])
			require.EqualValues(t, 0, row["keysExamined"])
		}
		rows = profile(bson.M{"v": "b"}, options.Find())
		require.Len(t, rows, 2)
		require.Equal(t, "IXSCAN { v: 1 }", rows[0]["planSummary"], "%v", rows)
		require.EqualValues(t, 1, rows[0]["keysExamined"])
		require.EqualValues(t, 0, rows[1]["keysExamined"])
		return
	}
	for i, want := range []int{1, 1, 0} {
		require.Equal(t, "IXSCAN { v: 1 }", rows[i]["planSummary"], "%v", rows[i])
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows[i])
	}
	if !setup.IsSQLite(t) {
		return
	}
	_, err = c.InsertOne(ctx, bson.M{"v": bson.A{"a", "d", "d", "e", "f"}})
	require.NoError(t, err)
	rows = profile(bson.M{}, options.Find().SetMin(bson.D{{"v", "d"}}).SetMax(bson.D{{"v", "f"}}))
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[1]["keysExamined"])
	interval := bson.D{{"$gte", "d"}, {"$lt", "f"}}
	rows = profile(bson.M{"v": interval}, options.Find())
	require.EqualValues(t, 3, rows[0]["keysExamined"], "%v", rows)
	rows = profile(bson.M{"$and": bson.A{bson.M{"v": bson.M{"$lt": "f"}}, bson.M{"v": bson.M{"$gte": "d"}}}}, options.Find())
	require.EqualValues(t, 3, rows[0]["keysExamined"], "%v", rows)
	rows = profile(bson.M{"$and": bson.A{
		bson.M{"v": bson.M{"$lt": "f"}},
		bson.M{"$and": bson.A{bson.M{"v": bson.M{"$gte": "d"}}, bson.M{"$expr": false}}},
	}}, options.Find())
	require.EqualValues(t, 3, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[0]["nreturned"])
	rows = profile(bson.M{"$and": bson.A{
		bson.M{"v": bson.M{"$lt": "f"}},
		bson.M{"$and": bson.A{bson.M{"v": bson.M{"$gte": "d"}}, bson.M{"tags": bson.M{"$size": 2}}}},
	}}, options.Find())
	require.EqualValues(t, 3, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[0]["nreturned"])
	rows = profile(bson.M{"v": bson.M{"$elemMatch": interval}}, options.Find())
	require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
	rows = profile(bson.M{"$or": bson.A{bson.M{"v": bson.M{"$elemMatch": interval}}, bson.M{"v": "e"}, bson.M{"v": "f"}}}, options.Find())
	require.EqualValues(t, 3, rows[0]["keysExamined"], "%v", rows)
	rows = profile(bson.M{"$and": bson.A{
		bson.M{"$or": bson.A{bson.M{"v": bson.M{"$elemMatch": interval}}, bson.M{"v": "e"}, bson.M{"v": "f"}}},
		bson.M{"$expr": false},
	}}, options.Find())
	require.EqualValues(t, 3, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[0]["nreturned"])
	rows = profile(bson.M{"v": bson.M{"$in": bson.A{"d", "e", "d"}}}, options.Find())
	require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
	rows = profile(bson.M{"v": bson.M{"$gte": "d"}}, options.Find().SetSort(bson.D{{"v", 1}}).SetProjection(bson.M{"_id": 1}).SetLimit(1))
	// The blocking sort reads all 512 z keys and three distinct array
	// keys (d, e, f) before the projection and limit return one document.
	require.EqualValues(t, 512+3, rows[0]["keysExamined"], "%v", rows[0])
	rows = profile(bson.M{"v": "x"}, options.Find())
	require.EqualValues(t, 0, rows[0]["keysExamined"], "%v", rows)
	rows = profile(bson.M{"v": "b", "$expr": bson.M{"$eq": bson.A{"$v", "x"}}}, options.Find())
	require.EqualValues(t, 1, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[0]["nreturned"])
	rows = profile(bson.M{"v": "b", "tags": bson.M{"$size": 2}}, options.Find())
	require.EqualValues(t, 1, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[0]["nreturned"])
	rows = profile(bson.M{"v": "b", "extra": false}, options.Find())
	require.NotContains(t, rows[0], "keysExamined")

	hint = "group_v"
	_, err = c.InsertMany(ctx, []any{
		bson.M{"group": "a", "v": bson.A{"d", "d", "e"}, "rank": 1},
		bson.M{"group": "b", "v": "e"},
		bson.M{"group": "c", "v": "d"},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"group", 1}, {"v", 1}}, Options: options.Index().SetName(hint),
	})
	require.NoError(t, err)
	// The projection and count pipeline only consume group. The index
	// also contains v, whose duplicate d must be counted just once.
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	projected := bson.M{}
	require.NoError(t, c.FindOne(ctx, bson.M{"group": "a"}, options.FindOne().SetHint(hint).SetSort(bson.D{{"group", 1}}).SetProjection(bson.M{"_id": 0, "group": 1})).Decode(&projected))
	require.Equal(t, bson.M{"group": "a"}, projected)
	cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$match", bson.M{"group": "a"}}}, {{"$count", "n"}}}, options.Aggregate().SetHint(hint))
	require.NoError(t, err)
	var totals []bson.M
	require.NoError(t, cur.All(ctx, &totals))
	require.Len(t, totals, 1)
	require.EqualValues(t, 1, totals[0]["n"])
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	logs := db.Collection("system.profile")
	cur, err = logs.Find(ctx, bson.M{})
	require.NoError(t, err)
	var measured []bson.M
	require.NoError(t, cur.All(ctx, &measured))
	require.Len(t, measured, 2)
	for _, entry := range measured {
		require.EqualValues(t, 2, entry["keysExamined"], "%v", entry)
	}
	require.NoError(t, logs.Drop(ctx))
	values := bson.A{bson.M{"v": "d"}, bson.M{"v": bson.M{"$in": bson.A{"d", "e"}}}}
	rows = profile(bson.M{"$and": bson.A{
		bson.M{"$or": bson.A{bson.M{"group": "a"}, bson.M{"group": "b"}}},
		bson.M{"$or": values},
	}}, options.Find())
	require.Len(t, rows, 3)
	for i, want := range []int{2, 1, 0} {
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows)
	}
	rows = profile(bson.M{"$or": bson.A{
		bson.M{"group": "a", "$or": values}, bson.M{"group": "b", "v": "d"},
	}}, options.Find())
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
	// 34 choices on each path exceed the product budget. Both groups
	// can be counted directly as point sets, including overlapping values.
	groups := bson.A{bson.M{"group": "a"}, bson.M{"group": bson.M{"$eq": "b"}}}
	choices := append(bson.A{}, values...)
	for i := range 32 {
		groups = append(groups, bson.M{"group": fmt.Sprintf("unused%d", i)})
		choices = append(choices, bson.M{"v": fmt.Sprintf("unused%d", i)})
	}
	rows = profile(bson.M{"$and": bson.A{bson.M{"$or": groups}, bson.M{"$or": choices}}}, options.Find())
	require.Len(t, rows, 3)
	for i, want := range []int{2, 1, 0} {
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows)
	}
	// Mixed ranges cannot collapse into point lists. The range on v
	// overlaps both equality choices and must not count those keys twice.
	groups = append(groups, bson.M{"group": bson.M{"$lt": "b"}})
	choices = append(choices, bson.M{"v": bson.M{"$gte": "d", "$lt": "f"}})
	rows = profile(bson.M{"$and": bson.A{bson.M{"$or": groups}, bson.M{"$or": choices}}}, options.Find())
	require.Len(t, rows, 3)
	for i, want := range []int{2, 1, 0} {
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows)
	}
	// The common group predicate intersects the first union. Only v
	// expands into multiple keys, so both d and e remain measurable.
	rows = profile(bson.M{"group": "a", "$and": bson.A{bson.M{"$or": groups}, bson.M{"$or": choices}}}, options.Find())
	require.Len(t, rows, 2)
	require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
	require.EqualValues(t, 0, rows[1]["keysExamined"])
	// d and e can come from different array elements. Keep returning
	// the document without publishing a false zero for their intersection.
	rows = profile(bson.M{"v": "e", "$and": bson.A{
		bson.M{"$or": groups}, bson.M{"$or": choices},
		bson.M{"$or": bson.A{bson.M{"v": "d"}, bson.M{"v": "x"}}},
	}}, options.Find())
	require.Len(t, rows, 2)
	require.EqualValues(t, 1, rows[0]["nreturned"])
	require.NotContains(t, rows[0], "keysExamined")
	// The nested product overlaps a/d and the outer union adds c/d.
	rows = profile(bson.M{"$or": bson.A{
		bson.M{"$and": bson.A{bson.M{"$or": groups}, bson.M{"$or": choices}}},
		bson.M{"group": "a", "v": "d"}, bson.M{"group": "c", "v": "d"},
	}}, options.Find())
	require.Len(t, rows, 4)
	for i, want := range []int{2, 1, 1, 0} {
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows)
	}
	// Only the d branch requires rank. The array document qualifies on
	// e, but its d key has rank 1 and must not contribute another hit.
	hint = "group_v_rank"
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"group", 1}, {"v", 1}, {"rank", -1}}, Options: options.Index().SetName(hint),
	})
	require.NoError(t, err)
	// The skipped v still expands to two distinct keys for group a.
	// Use both a small predicate and a product beyond the expansion budget.
	ranks := bson.A{bson.M{"rank": bson.M{"$gte": 1}}}
	for i := range 32 {
		ranks = append(ranks, bson.M{"rank": i + 1})
	}
	for _, filter := range []bson.M{
		{"group": "a", "rank": 1},
		{"$and": bson.A{bson.M{"$or": groups}, bson.M{"$or": ranks}}},
	} {
		rows = profile(filter, options.Find())
		require.Len(t, rows, 2)
		require.EqualValues(t, 2, rows[0]["keysExamined"], "%v", rows)
		require.EqualValues(t, 0, rows[1]["keysExamined"], "%v", rows)
	}
	prefixes := bson.A{bson.M{"v": "e"}, bson.M{"v": "d", "rank": 2}}
	prefixes = append(prefixes, choices[len(values):len(choices)-1]...)
	rows = profile(bson.M{"$and": bson.A{bson.M{"$or": groups}, bson.M{"$or": prefixes}}}, options.Find())
	require.Len(t, rows, 3)
	for i, want := range []int{1, 1, 0} {
		require.EqualValues(t, want, rows[i]["keysExamined"], "%v", rows)
	}
}

// TestProfilerSecondarySources exercises stores that select an ordinary
// secondary index for equality predicates without an explicit hint.
func TestProfilerSecondarySources(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires automatic secondary index plans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	docs := []any{bson.M{"v": "b"}, bson.M{"v": "c"}}
	for i := 0; i < 1024; i++ {
		docs = append(docs, bson.M{"v": fmt.Sprintf("z%04d", i)})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	idx := options.Index().SetName("by_v")
	if setup.IsSQLStore(t) {
		// Shared SQL identifies automatic membership plans by their catalog keys.
		idx.SetSparse(true)
	}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}}, Options: idx})
	require.NoError(t, err)
	level := func(n int) { t.Helper(); require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", n}}).Err()) }
	level(2)
	filter := bson.M{"v": "b"}
	cur, err := c.Aggregate(ctx, mongo.Pipeline{{{"$match", filter}}}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	var got []bson.M
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 1)
	update := bson.M{"$set": bson.M{"seen": true}}
	batch := func(second bson.M) {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"update", c.Name()}, {"updates", bson.A{
			bson.M{"q": filter, "u": update}, bson.M{"q": second, "u": update},
		}}}).Err())
	}
	batch(bson.M{"v": "c"})
	batch(bson.M{"v": "c", "seen": true})
	// The missing tags field rejects the second hit after storage reads it.
	rejected := bson.M{"v": "c", "tags": bson.M{"$size": 2}}
	batch(rejected)
	batch(bson.M{"v": "c", "$and": bson.A{bson.M{"$and": bson.A{bson.M{"tags": bson.M{"$size": 2}}}}}})
	batch(bson.M{"v": "c", "$and": bson.A{
		bson.M{"tags": bson.M{"$size": 1}},
		bson.M{"$and": bson.A{bson.M{"tags": bson.M{"$size": 2}}}},
	}})
	require.ErrorIs(t, c.FindOne(ctx, rejected).Err(), mongo.ErrNoDocuments)
	cur, err = c.Aggregate(ctx, mongo.Pipeline{{{"$match", rejected}}})
	require.NoError(t, err)
	got = nil
	require.NoError(t, cur.All(ctx, &got))
	require.Empty(t, got)
	require.NoError(t, c.FindOneAndUpdate(ctx, filter, update).Err())
	_, err = c.DeleteOne(ctx, filter)
	require.NoError(t, err)
	level(0)
	logs := db.Collection("system.profile")
	cur, err = logs.Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 11, "%v", rows)
	for i, want := range []int{1, 0, 2, -1, 2, 2, 2, 1, 1, 1, 1} {
		row := rows[i]
		require.Equal(t, "IXSCAN { v: 1 }", row["planSummary"], "%v", row)
		if want < 0 {
			require.NotContains(t, row, "keysExamined")
			continue
		}
		require.EqualValues(t, want, row["keysExamined"], "%v", row)
	}
	require.EqualValues(t, 1, rows[8]["execStats"].(bson.M)["totalKeysExamined"])
	require.EqualValues(t, 1, rows[1]["execStats"].(bson.M)["totalKeysExamined"])
}

// TestProfilerIndexMembership distinguishes absent fields from null keys.
func TestProfilerIndexMembership(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires sparse index hints")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	_, err := c.InsertMany(ctx, []any{
		bson.M{"v": nil, "active": true}, bson.M{"active": true}, bson.M{"v": "a", "active": false}, bson.M{"v": "b", "active": true},
	})
	require.NoError(t, err)
	scan := func(name string, idx *options.IndexOptions, want int) {
		t.Helper()
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}}, Options: idx.SetName(name)})
		require.NoError(t, err)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		cur, err := c.Find(ctx, bson.M{}, options.Find().SetHint(name))
		require.NoError(t, err)
		var got []bson.M
		require.NoError(t, cur.All(ctx, &got))
		require.Len(t, got, want)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		logs := db.Collection("system.profile")
		var row bson.M
		require.NoError(t, logs.FindOne(ctx, bson.M{}).Decode(&row))
		require.Equal(t, "IXSCAN { v: 1 }", row["planSummary"], "%v", row)
		require.EqualValues(t, want, row["keysExamined"], "%v", row)
		require.NoError(t, logs.Drop(ctx))
		if name == "present" {
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
			overlapping := bson.M{"$or": bson.A{bson.M{"v": bson.M{"$gte": "a", "$lte": "b"}}, bson.M{"v": "b"}}}
			cur, err = c.Find(ctx, overlapping, options.Find().SetHint(name))
			require.NoError(t, err)
			got = nil
			require.NoError(t, cur.All(ctx, &got))
			require.Len(t, got, 2)
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
			row = nil
			require.NoError(t, logs.FindOne(ctx, bson.M{}).Decode(&row))
			require.EqualValues(t, 2, row["keysExamined"], "%v", row)
			require.NoError(t, logs.Drop(ctx))

			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
			err := c.FindOne(ctx, bson.M{"v": "b", "tags": bson.M{"$size": 2}}, options.FindOne().SetHint(name)).Err()
			require.ErrorIs(t, err, mongo.ErrNoDocuments)
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
			row = nil
			require.NoError(t, logs.FindOne(ctx, bson.M{}).Decode(&row))
			require.EqualValues(t, 1, row["keysExamined"], "%v", row)
			require.EqualValues(t, 0, row["nreturned"])
			require.NoError(t, logs.Drop(ctx))
		}
		if name == "active" {
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
			require.NoError(t, c.FindOne(ctx, bson.M{"v": bson.M{"$gte": "b", "$lt": "c"}, "active": true}, options.FindOne().SetHint(name).SetSort(bson.D{{"v", 1}}).SetProjection(bson.M{"_id": 1})).Err())
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
			row = nil
			require.NoError(t, logs.FindOne(ctx, bson.M{}).Decode(&row))
			require.EqualValues(t, 1, row["keysExamined"], "%v", row)
			require.NoError(t, logs.Drop(ctx))
			// Membership still needs active even when the query and projection omit it.
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
			var projected bson.M
			require.NoError(t, c.FindOne(ctx, bson.M{"v": "b"}, options.FindOne().SetHint(name).SetSort(bson.D{{"v", 1}}).SetProjection(bson.M{"_id": 0, "v": 1})).Decode(&projected))
			require.Equal(t, bson.M{"v": "b"}, projected)
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
			row = nil
			require.NoError(t, logs.FindOne(ctx, bson.M{}).Decode(&row))
			require.EqualValues(t, 1, row["keysExamined"], "%v", row)
			require.NoError(t, logs.Drop(ctx))
		}
		_, err = c.Indexes().DropOne(ctx, name)
		require.NoError(t, err)
	}
	scan("present", options.Index().SetSparse(true), 3)
	if !setup.IsMySQL(t) {
		scan("active", options.Index().SetPartialFilterExpression(bson.M{"active": true}), 3)
	}
}

func TestOutputLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, source := setup.Setup(t)
	db := source.Database()
	target := db.Collection("localized")
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	_, err := source.InsertMany(ctx, []any{
		bson.M{"_id": 1, "key": "ecole", "status": "OPEN10"},
		bson.M{"_id": 2, "key": "other", "status": "open2"},
	})
	require.NoError(t, err)
	_, err = target.InsertOne(ctx, bson.M{"_id": 9, "key": "École"})
	require.NoError(t, err)
	_, err = target.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"key", 1}}, Options: options.Index().SetUnique(true).SetCollation(locale)})
	require.NoError(t, err)
	match := bson.M{"$match": bson.M{"status": bson.M{"$gte": "open10"}}}
	output := db.Collection("selected")
	run := func(last bson.M, collation *options.Collation) error {
		cur, err := source.Aggregate(ctx, []bson.M{match, {"$unset": "_id"}, last}, options.Aggregate().SetCollation(collation))
		if err != nil {
			return err
		}
		return cur.Close(ctx)
	}
	require.NoError(t, run(bson.M{"$out": output.Name()}, locale))
	count, err := output.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.NoError(t, output.FindOne(ctx, bson.M{"key": "ecole"}).Err())
	fields := bson.M{"accepted": "$$accepted", "same": bson.M{"$eq": bson.A{"$key", "$$new.key"}}}
	merge := bson.M{"$merge": bson.M{"into": target.Name(), "on": "key", "let": bson.M{"new": "$$ROOT", "accepted": bson.M{"$eq": bson.A{"$status", "open10"}}}, "whenMatched": bson.A{bson.M{"$set": fields}}, "whenNotMatched": "fail"}}
	require.NoError(t, run(merge, locale))
	require.NoError(t, target.FindOne(ctx, bson.M{"_id": 9, "key": "École", "accepted": true, "same": true}).Err())
	var ce mongo.CommandError
	require.ErrorAs(t, run(merge, &options.Collation{Locale: "en", Strength: 2, NumericOrdering: true}), &ce)
	require.EqualValues(t, 51183, ce.Code)
	fields["key"] = "other"
	require.ErrorAs(t, run(merge, locale), &ce)
	require.EqualValues(t, 66, ce.Code)
	require.NoError(t, target.FindOne(ctx, bson.M{"_id": 9, "key": "École"}).Err())
}

func TestProfileLocaleCollation(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires local profiler")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "status": "OPEN", "k": bson.A{"École", "ecole", "Z"}},
		bson.M{"_id": 2, "status": "closed", "k": "ECOLE"},
		bson.M{"_id": 3, "k": "other"},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"k", 1}}, Options: options.Index().SetName("local").SetCollation(locale)})
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		filter     bson.M
		want, keys int
		bounded    bool
	}{
		{"Full", bson.M{}, 3, 4, false},
		{"Equality", bson.M{"k": "ecole"}, 2, 2, false},
		{"Union", bson.M{"$or": bson.A{bson.M{"k": "ecole"}, bson.M{"k": bson.M{"$in": bson.A{"École", "z"}}}}}, 2, 3, false},
		{"Interval", bson.M{"_id": 2}, 1, 2, true},
		{"Partial", bson.M{}, 1, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Find().SetHint("local").SetCollation(locale).SetBatchSize(1)
			if tc.name == "Partial" {
				_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"k", 1}, {"status", 1}}, Options: options.Index().SetName("partial").SetCollation(locale).SetPartialFilterExpression(bson.M{"status": "open"})})
				require.NoError(t, err)
				opts.SetHint("partial")
			}
			if tc.bounded {
				opts.SetMin(bson.D{{"k", "ECOLE"}}).SetMax(bson.D{{"k", "f"}})
			}
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
			cur, err := c.Find(ctx, tc.filter, opts)
			require.NoError(t, err)
			var got []bson.M
			require.NoError(t, cur.All(ctx, &got))
			require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
			require.Len(t, got, tc.want)
			logs := db.Collection("system.profile")
			cur, err = logs.Find(ctx, bson.M{"ns": db.Name() + "." + c.Name()})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.NoError(t, logs.Drop(ctx))
			require.NotEmpty(t, rows)
			var total int64
			for _, row := range rows {
				require.Contains(t, row, "keysExamined", "%v", row)
				total += row["keysExamined"].(int64)
			}
			if rows[0]["planSummary"] == "COLLSCAN" {
				require.False(t, setup.IsSQLite(t) || setup.IsSQLStore(t), "%v", rows)
				require.EqualValues(t, 0, total)
				return
			}
			require.EqualValues(t, tc.keys, total, "%v", rows)
		})
	}
}

// TestCatalogRolePrivileges verifies that metadata access stays separate
// from document reads and is checked again on cursor continuation.
func TestCatalogRolePrivileges(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, db := s.Ctx, s.Collection.Database()
	user := "catalog_" + primitive.NewObjectID().Hex()
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{"dbAdmin"}}}).Err())
	defer db.RunCommand(ctx, bson.D{{"dropUser", user}})
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	other := db.Client().Database("other_" + primitive.NewObjectID().Hex())
	defer other.Drop(ctx)
	for _, database := range []*mongo.Database{db, other} {
		_, err := database.Collection("orders").InsertOne(ctx, bson.M{"private": true})
		require.NoError(t, err)
	}
	local := client.Database(db.Name())
	remote := client.Database(other.Name())
	set := func(roles ...any) {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"roles", bson.A(roles)}}).Err())
	}
	denied := func(err error) {
		t.Helper()
		var ce mongo.ServerError
		require.ErrorAs(t, err, &ce)
		require.True(t, ce.HasErrorCode(13), "%v", err)
	}
	agg := func(stage string, tail ...any) bson.D {
		pipeline := append(bson.A{bson.M{stage: bson.M{}}}, tail...)
		return bson.D{{"aggregate", "orders"}, {"pipeline", pipeline}, {"cursor", bson.M{}}}
	}
	var info bson.M
	require.NoError(t, local.RunCommand(ctx, bson.D{{"rolesInfo", "dbAdmin"}, {"showPrivileges", true}}).Decode(&info))
	require.Contains(t, info["roles"].(bson.A)[0].(bson.M)["privileges"].(bson.A)[0].(bson.M)["actions"], "listSearchIndexes")
	for _, role := range []string{"dbAdmin", "dbAdminAnyDatabase", "clusterMonitor", "clusterAdmin"} {
		if role != "dbAdmin" {
			set(bson.M{"role": role, "db": "admin"})
		}
		monitor := role == "clusterMonitor" || role == "clusterAdmin"
		commands := []bson.D{{{"dbStats", 1}}, {{"collStats", "orders"}}, agg("$collStats", bson.M{"$limit": 1})}
		allowed, forbidden := "$listSearchIndexes", "$indexStats"
		if monitor {
			allowed, forbidden = forbidden, allowed
		}
		commands = append(commands, agg(allowed))
		for _, cmd := range commands {
			require.NoError(t, local.RunCommand(ctx, cmd).Err(), role)
			err := remote.RunCommand(ctx, cmd).Err()
			if role == "dbAdmin" {
				denied(err)
			} else {
				require.NoError(t, err, role)
			}
		}
		denied(local.RunCommand(ctx, agg(forbidden)).Err())
		denied(local.Collection("orders").FindOne(ctx, bson.M{}).Err())
		_, err := local.Collection("orders").InsertOne(ctx, bson.M{"private": false})
		denied(err)
		for _, stage := range []string{allowed, "$collStats"} {
			for _, tail := range []bson.M{{"$unionWith": "orders"}, {"$out": "copy"}, {"$facet": bson.M{"branch": bson.A{bson.M{"$unionWith": "orders"}}}}} {
				denied(local.RunCommand(ctx, agg(stage, tail)).Err())
			}
		}
		cmd := agg("$collStats")
		cmd[2].Value = bson.M{"batchSize": 0}
		var result struct {
			Cursor struct {
				ID        int64
				NextBatch []bson.M
			}
		}
		require.NoError(t, local.RunCommand(ctx, cmd).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		more := bson.D{{"getMore", result.Cursor.ID}, {"collection", "orders"}}
		set(bson.M{"role": "clusterManager", "db": "admin"})
		denied(local.RunCommand(ctx, more).Err())
		denied(local.RunCommand(ctx, agg("$collStats")).Err())
		set("dbAdmin")
		require.NoError(t, local.RunCommand(ctx, more).Decode(&result))
		require.Len(t, result.Cursor.NextBatch, 1)
		require.NotContains(t, result.Cursor.NextBatch[0], "private")
	}
}

// TestProfilerUnionKeys counts logical entries before SQL merges matching rows.
func TestProfilerUnionKeys(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) {
		t.Skip("requires ordinary index union plans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	docs := []any{bson.M{"a": "blue", "b": "red"}, bson.M{"a": "blue"}, bson.M{"b": "red"}}
	for i := 0; i < 512; i++ {
		docs = append(docs, bson.M{"a": fmt.Sprint(i), "b": fmt.Sprint(i)})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	for _, field := range []string{"a", "b"} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, 1}}})
		require.NoError(t, err)
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	filter := bson.M{"$or": bson.A{bson.M{"a": "blue"}, bson.M{"b": "red"}}}
	cur, err := c.Find(ctx, filter)
	require.NoError(t, err)
	var got []bson.M
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 3)
	cur, err = c.Aggregate(ctx, mongo.Pipeline{{{"$match", filter}}})
	require.NoError(t, err)
	got = nil
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 3)
	result, err := c.UpdateMany(ctx, filter, bson.M{"$set": bson.M{"seen": true}})
	require.NoError(t, err)
	require.EqualValues(t, 3, result.MatchedCount)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = db.Collection("system.profile").Find(ctx, bson.M{})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.EqualValues(t, 4, row["keysExamined"], "%v", row)
	}
}

// TestProfilerMixedUnionKeys includes a hash collision and a document visited
// by both indexes. Neither can be counted from the returned rows alone.
func TestProfilerMixedUnionKeys(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires hash union plans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	docs := []any{bson.M{"v": 7.1, "tag": "x"}, bson.M{"v": 7.9, "tag": "z"}, bson.M{"v": 1, "tag": "x"}}
	for i := 0; i < 1024; i++ {
		docs = append(docs, bson.M{"v": i + 100, "tag": fmt.Sprint(i)})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	for _, key := range []bson.D{{{"v", "hashed"}}, {{"tag", 1}}} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
		require.NoError(t, err)
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	filter := bson.M{"$or": bson.A{bson.M{"v": 7.1}, bson.M{"tag": "x"}}}
	cur, err := c.Find(ctx, filter, options.Find().SetBatchSize(1))
	require.NoError(t, err)
	id := cur.ID()
	require.NotZero(t, id)
	var got []bson.M
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 2)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	cur, err = db.Collection("system.profile").Find(ctx, bson.M{"cursorid": id})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3)
	var total int64
	for _, row := range rows {
		require.IsType(t, int64(0), row["keysExamined"], "%v", row)
		total += row["keysExamined"].(int64)
	}
	require.EqualValues(t, 4, total, "%v", rows)
}

// TestProfilerUnionPrefix uses two indexes starting with the same field.
// The hash scan visits both west rows before checking the collision.
func TestProfilerUnionPrefix(t *testing.T) {
	if !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLite(t) {
		t.Skip("requires hash union plans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	docs := []any{bson.M{"tenant": "west", "v": 7.1}, bson.M{"tenant": "west", "v": 7.9}, bson.M{"tenant": "east", "v": 7.1}, bson.M{"tenant": "other", "v": 7.1}}
	for i := 0; i < 1024; i++ {
		docs = append(docs, bson.M{"tenant": "west", "v": i + 100})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	for _, key := range []bson.D{{{"tenant", 1}, {"v", "hashed"}}, {{"tenant", 1}}} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
		require.NoError(t, err)
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	filter := bson.M{"$or": bson.A{bson.M{"tenant": "west", "v": 7.1}, bson.M{"tenant": "east"}}}
	if setup.IsSQLStore(t) {
		// Both arms have a residual condition. The shared SQL planner
		// knows which predicates were used to read candidates.
		filter = bson.M{"$or": bson.A{bson.M{"tenant": "west", "v": 7.1, "active": true}, bson.M{"tenant": "east", "active": true}}}
	}
	cur, err := c.Find(ctx, filter)
	require.NoError(t, err)
	var got []bson.M
	require.NoError(t, cur.All(ctx, &got))
	if setup.IsSQLStore(t) {
		require.Empty(t, got)
	} else {
		require.Len(t, got, 2)
	}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	var row bson.M
	require.NoError(t, db.Collection("system.profile").FindOne(ctx, bson.M{"op": "query"}).Decode(&row))
	require.EqualValues(t, 3, row["keysExamined"], "%v", row)
}

// TestProfilerSiblingKeys checks that an element must satisfy both bounds.
func TestProfilerSiblingKeys(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) {
		t.Skip("requires hinted ordinary index scans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	item := func(code string, qty int) bson.M { return bson.M{"code": code, "qty": qty} }
	_, err := c.InsertMany(ctx, []any{
		bson.M{"items": bson.A{item("a", 1), item("b", 3)}},
		bson.M{"items": bson.A{item("a", 3), item("a", 3), item("b", 1), item("b", 3)}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"items.code", 1}, {"items.qty", 1}}, Options: options.Index().SetName("pairs")})
	require.NoError(t, err)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	elem := func(child bson.M) bson.M { return bson.M{"items": bson.M{"$elemMatch": child}} }
	filter := bson.M{"$or": bson.A{elem(item("a", 3)), elem(item("b", 1)), elem(bson.M{"code": "a", "qty": bson.M{"$gte": 2, "$lt": 5}})}}
	cur, err := c.Find(ctx, filter, options.Find().SetHint("pairs"))
	require.NoError(t, err)
	var got []bson.M
	require.NoError(t, cur.All(ctx, &got))
	require.Len(t, got, 1)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	var row bson.M
	require.NoError(t, db.Collection("system.profile").FindOne(ctx, bson.M{"op": "query"}).Decode(&row))
	require.EqualValues(t, 2, row["keysExamined"], "%v", row)
}

// MongoDB 8.0.40 bounds only code for the nested form. The dotted
// form bounds both fields. Both filters return the same document.
func TestProfilerNestedKeys(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) {
		t.Skip("requires hinted ordinary index scans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	item := func(code string, qty int) bson.M { return bson.M{"code": code, "qty": qty} }
	order := func(items ...any) bson.M { return bson.M{"items": items} }
	split := order(item("a", 1), item("b", 3))
	_, err := c.InsertMany(ctx, []any{
		bson.M{"orders": bson.A{split}},
		bson.M{"orders": bson.A{split, order(item("a", 3), item("a", 3))}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"orders.items.code", 1}, {"orders.items.qty", 1}}, Options: options.Index().SetName("pairs")})
	require.NoError(t, err)
	for _, tc := range []struct {
		filter   bson.M
		examined int
		qty      int32
	}{
		{bson.M{"orders": bson.M{"$elemMatch": bson.M{"items": bson.M{"$elemMatch": item("a", 3)}}}}, 3, 1},
		{bson.M{"orders.items": bson.M{"$elemMatch": item("a", 3)}}, 1, 3},
	} {
		filter := tc.filter
		opts := options.Find().SetHint("pairs")
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		cur, err := c.Find(ctx, filter, opts)
		require.NoError(t, err)
		var got []bson.M
		require.NoError(t, cur.All(ctx, &got))
		require.Len(t, got, 1)
		orders := got[0]["orders"]
		require.Len(t, orders, 2)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		var row bson.M
		require.NoError(t, db.Collection("system.profile").FindOne(ctx, bson.M{"op": "query"}).Decode(&row))
		require.EqualValues(t, tc.examined, row["keysExamined"], "%v", row)
		cur, err = c.Find(ctx, filter, opts.SetReturnKey(true))
		require.NoError(t, err)
		got = nil
		require.NoError(t, cur.All(ctx, &got))
		want := bson.M{"orders.items.code": "a", "orders.items.qty": tc.qty}
		require.Equal(t, []bson.M{want}, got)
		projection := bson.M{"_id": 0, "orders": 1, "key": bson.M{"$meta": "indexKey"}}
		cur, err = c.Find(ctx, filter, options.Find().SetHint("pairs").SetProjection(projection))
		require.NoError(t, err)
		got = nil
		require.NoError(t, cur.All(ctx, &got))
		require.Equal(t, []bson.M{{"key": want, "orders": orders}}, got)
		require.NoError(t, db.Collection("system.profile").Drop(ctx))
	}
}

// TestProfilerOuterInnerKeys uses MongoDB 8.0.40 scan bounds for a
// compound index that includes both levels of an array.
func TestProfilerOuterInnerKeys(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) {
		t.Skip("requires hinted ordinary index scans")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	item := func(code string, qty int) bson.M { return bson.M{"code": code, "qty": qty} }
	_, err := c.InsertOne(ctx, bson.M{"orders": bson.A{
		bson.M{"zone": "east", "items": bson.A{item("a", 3)}},
		bson.M{"zone": "west", "items": bson.A{item("a", 1), item("b", 3), item("b", 5)}},
	}})
	require.NoError(t, err)
	for _, idx := range []struct {
		name string
		keys bson.D
	}{
		{"by_zone", bson.D{{"orders.zone", 1}, {"orders.items.code", 1}, {"orders.items.qty", 1}}},
		{"by_qty", bson.D{{"orders.items.qty", 1}, {"orders.zone", 1}, {"orders.items.code", 1}}},
		{"descending", bson.D{{"orders.items.qty", -1}, {"orders.zone", 1}, {"orders.items.code", 1}}},
		{"zone_descending", bson.D{{"orders.zone", 1}, {"orders.items.qty", -1}, {"orders.items.code", 1}}},
	} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: idx.keys, Options: options.Index().SetName(idx.name)})
		require.NoError(t, err)
	}
	ranged := bson.M{"zone": "west", "items": bson.M{"$elemMatch": bson.M{"code": "b", "qty": bson.M{"$gte": 3, "$lt": 5}}}}
	for _, tc := range []struct {
		index      string
		clause     bson.M
		examined   int
		zone, code string
		qty        int32
	}{
		{"by_zone", bson.M{"zone": "west", "items": bson.M{"$elemMatch": item("b", 5)}}, 3, "west", "a", 1},
		{"by_zone", bson.M{"zone": "west", "items.code": "b", "items.qty": 5}, 2, "west", "b", 3},
		{"by_zone", ranged, 3, "west", "a", 1},
		{"by_qty", ranged, 3, "west", "a", 1},
		{"descending", ranged, 3, "east", "a", 3},
		{"zone_descending", ranged, 3, "west", "b", 5},
	} {
		filter := bson.M{"orders": bson.M{"$elemMatch": tc.clause}}
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		require.NoError(t, c.FindOne(ctx, filter, options.FindOne().SetHint(tc.index)).Err())
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		logs := db.Collection("system.profile")
		var row bson.M
		require.NoError(t, logs.FindOne(ctx, bson.M{"op": "query"}).Decode(&row))
		require.EqualValues(t, tc.examined, row["keysExamined"], "%v", row)
		require.NoError(t, logs.Drop(ctx))
		var key bson.M
		require.NoError(t, c.FindOne(ctx, filter, options.FindOne().SetHint(tc.index).SetReturnKey(true)).Decode(&key))
		require.Equal(t, bson.M{"orders.zone": tc.zone, "orders.items.code": tc.code, "orders.items.qty": tc.qty}, key)
	}

	// No item in this order meets both comparisons on its own.
	_, err = c.UpdateOne(ctx, bson.M{}, bson.M{"$set": bson.M{"orders": bson.A{
		bson.M{"zone": "east", "items": bson.A{item("a", 3)}},
		bson.M{"zone": "west", "items": bson.A{item("a", 1), item("b", 5)}},
	}}})
	require.NoError(t, err)
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"orders": bson.M{"$elemMatch": ranged}}).Err(), mongo.ErrNoDocuments)
	filter := bson.M{"orders": bson.M{"$elemMatch": bson.M{"zone": "west", "items.code": "b", "items.qty": bson.M{"$gte": 3, "$lt": 5}}}}
	for _, tc := range []struct {
		index, code string
		qty         int32
	}{
		{"by_qty", "b", 5}, {"descending", "a", 1}, {"zone_descending", "a", 1},
	} {
		opts := options.FindOne().SetHint(tc.index)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
		var key bson.M
		require.NoError(t, c.FindOne(ctx, filter, opts.SetReturnKey(true)).Decode(&key))
		require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
		want := bson.M{"orders.zone": "west", "orders.items.code": tc.code, "orders.items.qty": tc.qty}
		require.Equal(t, want, key, tc.index)
		logs := db.Collection("system.profile")
		var row bson.M
		require.NoError(t, logs.FindOne(ctx, bson.M{"op": "query"}).Decode(&row))
		require.EqualValues(t, 1, row["keysExamined"], "%v", row)
		require.NoError(t, logs.Drop(ctx))
		var result bson.M
		proj := bson.M{"_id": 0, "key": bson.M{"$meta": "indexKey"}}
		require.NoError(t, c.FindOne(ctx, filter, options.FindOne().SetHint(tc.index).SetProjection(proj)).Decode(&result))
		require.Equal(t, want, result["key"])
	}
}
