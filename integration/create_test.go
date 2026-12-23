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
	"encoding/base64"
	"fmt"
	"math/rand"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlekSi/pointer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestCreateStress(t *testing.T) {
	// It should be rewritten to use teststress.Stress.

	ctx, collection := setup.Setup(t) // no providers there, we will create collections concurrently
	db := collection.Database()

	collNum := runtime.GOMAXPROCS(-1) * 10

	ready := make(chan struct{}, collNum)
	start := make(chan struct{})

	var wg sync.WaitGroup
	for i := 0; i < collNum; i++ {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			ready <- struct{}{}

			<-start

			collName := fmt.Sprintf("stress_%d", i)

			err := db.CreateCollection(ctx, collName)
			assert.NoError(t, err)

			_, err = db.Collection(collName).InsertOne(ctx, bson.D{{"_id", "foo"}, {"v", "bar"}})

			assert.NoError(t, err)
		}(i)
	}

	for i := 0; i < collNum; i++ {
		<-ready
	}

	close(start)

	wg.Wait()

	colls, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)

	require.Len(t, colls, collNum)

	// check that all collections were created, and we can query them
	for i := 0; i < collNum; i++ {
		i := i

		t.Run(fmt.Sprintf("check_stress_%d", i), func(t *testing.T) {
			t.Parallel()

			collName := fmt.Sprintf("stress_%d", i)

			var doc bson.D
			err := db.Collection(collName).FindOne(ctx, bson.D{{"_id", "foo"}}).Decode(&doc)
			require.NoError(t, err)
			require.Equal(t, bson.D{{"_id", "foo"}, {"v", "bar"}}, doc)
		})
	}
}

func TestCreateOnInsertStressSameCollection(t *testing.T) {
	// It should be rewritten to use teststress.Stress.

	ctx, collection := setup.Setup(t)
	// do not toLower() db name as it may contain uppercase letters
	db := collection.Database().Client().Database(t.Name())

	collNum := runtime.GOMAXPROCS(-1) * 10
	collPrefix := "stress_same_collection"

	ready := make(chan struct{}, collNum)
	start := make(chan struct{})

	var wg sync.WaitGroup
	for i := 0; i < collNum; i++ {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			ready <- struct{}{}

			<-start

			_, err := db.Collection(collPrefix).InsertOne(ctx, bson.D{
				{"foo", "bar"},
			})
			assert.NoError(t, err)
		}(i)
	}

	for i := 0; i < collNum; i++ {
		<-ready
	}

	close(start)

	wg.Wait()
}

func TestCreateOnInsertStressDiffCollection(t *testing.T) {
	// It should be rewritten to use teststress.Stress.

	ctx, collection := setup.Setup(t)
	// do not toLower() db name as it may contain uppercase letters
	db := collection.Database().Client().Database(t.Name())

	collNum := runtime.GOMAXPROCS(-1) * 10
	collPrefix := "stress_diff_collection_"

	ready := make(chan struct{}, collNum)
	start := make(chan struct{})

	var wg sync.WaitGroup

	for i := 0; i < collNum; i++ {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			ready <- struct{}{}

			<-start

			_, err := db.Collection(collPrefix+fmt.Sprint(i)).InsertOne(ctx, bson.D{
				{"foo", "bar"},
			})
			assert.NoError(t, err)
		}(i)
	}

	for i := 0; i < collNum; i++ {
		<-ready
	}

	close(start)

	wg.Wait()
}

func TestCreateStressSameCollection(tt *testing.T) {
	t := setup.FailsForFerretDB(tt, "https://github.com/FerretDB/FerretDB/issues/3853")

	// It should be rewritten to use teststress.Stress.

	ctx, collection := setup.Setup(t) // no providers there, we will create collection from the test
	db := collection.Database()

	collNum := runtime.GOMAXPROCS(-1) * 10
	collName := "stress_same_collection"

	ready := make(chan struct{}, collNum)
	start := make(chan struct{})

	var created atomic.Int32 // number of successful attempts to create a collection

	var wg sync.WaitGroup
	for i := 0; i < collNum; i++ {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			ready <- struct{}{}

			<-start

			err := db.CreateCollection(ctx, collName)
			require.NoError(t, err)
			created.Add(1)

			id := fmt.Sprintf("foo_%d", i)
			_, err = db.Collection(collName).InsertOne(ctx, bson.D{{"_id", id}, {"v", "bar"}})

			assert.NoError(t, err)
		}(i)
	}

	for i := 0; i < collNum; i++ {
		<-ready
	}

	close(start)

	wg.Wait()

	colls, err := db.ListCollectionNames(ctx, bson.D{})
	require.NoError(t, err)

	require.Len(t, colls, 1)

	// check that the collection was created, and we can query it
	var doc bson.D
	err = db.Collection(collName).FindOne(ctx, bson.D{{"_id", "foo_1"}}).Decode(&doc)
	require.NoError(t, err)
	require.Equal(t, bson.D{{"_id", "foo_1"}, {"v", "bar"}}, doc)

	// Until Mongo 7.0, attempts to create a collection that existed would return a NamespaceExists error.
	require.Equal(t, int32(collNum), created.Load(), "All attempts to create a collection should succeed")

	assert.Error(t, db.CreateCollection(ctx, collName, &options.CreateCollectionOptions{
		Capped:      pointer.ToBool(true),
		SizeInBytes: pointer.ToInt64(int64(1024)),
	}))
}

// TestCreateCappedCommandInvalidSpec checks that invalid create capped collection commands are handled correctly.
// For valid test cases see collStats for capped collections tests.
func TestCreateCappedCommandInvalidSpec(t *testing.T) {
	t.Parallel()

	unset := struct{}{}

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		capped any
		size   any
		max    any

		err        *mongo.CommandError // required, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
	}{
		"ZeroSize": {
			capped: true,
			size:   0,
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "BSON field 'size' value must be >= 1, actual value '0'",
			},
		},
		"SubunitSize": {
			capped: true,
			size:   0.5,
			err: &mongo.CommandError{
				Code: 2, Name: "BadValue",
				Message: "BSON field 'size' value must be >= 1, actual value '0'",
			},
		},
		"SizeOverOnePebibyte": {
			capped: true,
			size:   int64(1<<50) + 1,
			err: &mongo.CommandError{
				Code: 2, Name: "BadValue",
				Message: "BSON field 'size' value must be <= 1125899906842624, actual value '1125899906842625'",
			},
		},

		"EmptySize": {
			capped: true,
			err: &mongo.CommandError{
				Code:    72,
				Name:    "InvalidOptions",
				Message: "the 'size' field is required when 'capped' is true",
			},
		},
		"MissingSizeField": {
			capped: true,
			size:   unset,
			err: &mongo.CommandError{
				Code:    72,
				Name:    "InvalidOptions",
				Message: "the 'size' field is required when 'capped' is true",
			},
		},
		"EmptySizeWithMax": {
			capped: true,
			max:    500,
			err: &mongo.CommandError{
				Code:    72,
				Name:    "InvalidOptions",
				Message: "the 'size' field is required when 'capped' is true",
			},
		},
		"WrongSizeType": {
			capped: true,
			size:   "foo",
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'create.size' is the wrong type 'string', expected types '[double, int, long, decimal']",
			},
		},
		"WrongMaxType": {
			capped: true,
			size:   500,
			max:    "foo",
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'create.max' is the wrong type 'string', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'create.max' is the wrong type 'string', expected types '[long, int, decimal, double]'",
		},
		"WrongCappedType": {
			capped: "foo",
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'create.capped' is the wrong type 'string', expected types '[bool, long, int, decimal, double']",
			},
			altMessage: "BSON field 'capped' is the wrong type 'string', expected types '[bool, long, int, decimal, double]'",
		},
		"NegativeSize": {
			capped: true,
			size:   -500,
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "BSON field 'size' value must be >= 1, actual value '-500'",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx, collection := setup.Setup(t)

			command := bson.D{
				{"create", collection.Name()},
				{"capped", tc.capped},
				{"max", tc.max},
			}

			if tc.size != unset {
				command = append(command, bson.E{Key: "size", Value: tc.size})
			}

			var res bson.D
			err := collection.Database().RunCommand(ctx, command).Decode(&res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
			require.Nil(t, res)
		})
	}
}

func TestCreateTimeSeriesCollection(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series creation requires SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_measurements"
	collection := db.Collection(name)
	t.Cleanup(func() { require.NoError(t, collection.Drop(ctx)) })

	create := func(field string, more ...bson.E) error {
		opts := append(bson.D{{"timeField", field}, {"metaField", "sensor"}}, more...)
		return db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", opts}}).Err()
	}

	require.NoError(t, create("t"))
	require.NoError(t, create("t", bson.E{Key: "granularity", Value: "seconds"}))
	var conflict mongo.CommandError
	require.ErrorAs(t, create("different"), &conflict)
	require.EqualValues(t, 48, conflict.Code)

	specs, err := db.ListCollectionSpecifications(ctx, bson.D{{"name", name}})
	require.NoError(t, err)
	require.Len(t, specs, 1)
	require.Equal(t, "timeseries", specs[0].Type)
	metadata := specs[0].Options.Lookup("timeseries").Document()
	require.Equal(t, "t", metadata.Lookup("timeField").StringValue())
	require.Equal(t, "sensor", metadata.Lookup("metaField").StringValue())
	require.Equal(t, "seconds", metadata.Lookup("granularity").StringValue())
	require.EqualValues(t, 3600, metadata.Lookup("bucketMaxSpanSeconds").Int32())

	date := time.UnixMilli(-1).UTC()
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", 7}, {"sensor", "a"}, {"t", date}},
		bson.D{{"_id", 7}, {"sensor", "a"}, {"t", date}},
	})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"sensor", "a"}, {"t", int32(7)}})
	var writeError mongo.WriteException
	require.ErrorAs(t, err, &writeError)
	require.Len(t, writeError.WriteErrors, 1)
	require.Equal(t, 2, writeError.WriteErrors[0].Code)

	updated, err := collection.UpdateMany(ctx, bson.D{{"sensor", "a"}}, bson.D{{"$set", bson.D{{"sensor", "b"}}}})
	require.NoError(t, err)
	require.EqualValues(t, 2, updated.ModifiedCount)

	deleted, err := collection.DeleteOne(ctx, bson.D{{"_id", 7}})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.DeletedCount)
	count, err := collection.CountDocuments(ctx, bson.D{{"sensor", "b"}})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func TestTimeSeriesModifyBucketing(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket settings require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_resize"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", bson.D{
		{"timeField", "t"}, {"metaField", "sensor"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60},
	}}}).Err())
	start := time.Date(2026, 1, 1, 12, 1, 0, 0, time.UTC)
	insert := func(seconds int, sensor string) {
		t.Helper()
		_, err := collection.InsertOne(ctx, bson.D{{"t", start.Add(time.Duration(seconds) * time.Second)}, {"sensor", sensor}})
		require.NoError(t, err)
	}
	set := func(opts bson.D, extra ...bson.E) error {
		t.Helper()
		cmd := append(bson.D{{"collMod", name}, {"timeseries", opts}}, extra...)
		return db.RunCommand(ctx, cmd).Err()
	}
	checkOptions := func(span, rounding int64, granularity string) {
		t.Helper()
		cursor, err := db.ListCollections(ctx, bson.D{{"name", name}})
		require.NoError(t, err)
		var results []bson.Raw
		require.NoError(t, cursor.All(ctx, &results))
		require.Len(t, results, 1)
		options := results[0].Lookup("options", "timeseries").Document()
		require.Equal(t, "t", options.Lookup("timeField").StringValue())
		require.Equal(t, "sensor", options.Lookup("metaField").StringValue())
		require.Equal(t, span, options.Lookup("bucketMaxSpanSeconds").AsInt64())
		if granularity == "" {
			require.Equal(t, rounding, options.Lookup("bucketRoundingSeconds").AsInt64())
		} else {
			require.Equal(t, granularity, options.Lookup("granularity").StringValue())
		}
	}
	readBucket := func(sensor string) bson.Raw {
		t.Helper()
		var result bson.Raw
		require.NoError(t, db.Collection("system.buckets."+name).FindOne(ctx, bson.D{{"meta", sensor}}).Decode(&result))
		return result
	}
	insert(0, "A")
	original := readBucket("A")
	fixed := bson.D{{"bucketMaxSpanSeconds", 120}, {"bucketRoundingSeconds", 120}}
	require.NoError(t, set(fixed))
	checkOptions(120, 120, "")
	insert(90, "A")
	insert(0, "B")
	updated := readBucket("A")
	require.Equal(t, original.Lookup("_id").ObjectID(), updated.Lookup("_id").ObjectID())
	require.Equal(t, start.UnixMilli(), updated.Lookup("control", "min", "t").DateTime())
	require.Equal(t, start.Add(-time.Minute).UnixMilli(), readBucket("B").Lookup("control", "min", "t").DateTime())

	var stats bson.Raw
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&stats))
	require.EqualValues(t, 2, stats.Lookup("timeseries", "bucketCount").AsInt64())
	require.EqualValues(t, 0, stats.Lookup("timeseries", "numBucketsReopened").AsInt64())

	var cmdErr mongo.CommandError
	for _, invalid := range []bson.D{
		{{"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60}},
		{{"bucketMaxSpanSeconds", 180}},
		{{"bucketMaxSpanSeconds", 180}, {"bucketRoundingSeconds", 120}},
	} {
		require.ErrorAs(t, set(invalid), &cmdErr)
		require.EqualValues(t, 72, cmdErr.Code)
	}
	require.ErrorAs(t, set(fixed, bson.E{Key: "expireAfterSeconds", Value: 600}), &cmdErr)
	require.EqualValues(t, 72, cmdErr.Code)
	require.ErrorAs(t, set(bson.D{{"timeField", "other"}}), &cmdErr)
	require.EqualValues(t, 40415, cmdErr.Code)
	checkOptions(120, 120, "")
	require.NoError(t, set(bson.D{{"granularity", "minutes"}}))
	checkOptions(86400, 0, "minutes")
	insert(3600, "A")
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&stats))
	require.EqualValues(t, 2, stats.Lookup("timeseries", "bucketCount").AsInt64())
}

func TestReadTimeSeriesBucketNamespace(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket reads require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	const name = "bucket_readings"
	collection := db.Collection(name)
	buckets := db.Collection("system.buckets." + name)
	ts := bson.D{{"timeField", "t"}, {"metaField", "sensor"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", ts}}).Err())

	specs, err := db.ListCollectionSpecifications(ctx, bson.D{{"name", buckets.Name()}})
	require.NoError(t, err)
	require.Len(t, specs, 1)
	require.Equal(t, "collection", specs[0].Type)
	require.NotNil(t, specs[0].UUID)
	require.Nil(t, specs[0].IDIndex)
	require.Equal(t, "t", specs[0].Options.Lookup("timeseries", "timeField").StringValue())
	names, err := db.ListCollectionNames(ctx, bson.D{{"name", buckets.Name()}})
	require.NoError(t, err)
	require.Equal(t, []string{buckets.Name()}, names)

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"t", start.Add(time.Second)}, {"sensor", "A"}, {"value", 11}},
		bson.D{{"_id", 1}, {"t", start.Add(2 * time.Second)}, {"sensor", "A"}, {"value", 12}},
		bson.D{{"_id", 1}, {"t", start.Add(time.Second)}, {"sensor", "B"}, {"value", 13}},
	})
	require.NoError(t, err)

	filter := bson.D{{"meta", "A"}}
	var bucket bson.Raw
	require.NoError(t, buckets.FindOne(ctx, filter).Decode(&bucket))
	id := bucket.Lookup("_id").ObjectID()
	require.NotZero(t, id)
	require.Equal(t, "A", bucket.Lookup("meta").StringValue())
	control := bucket.Lookup("control").Document()
	require.Equal(t, start.UnixMilli(), control.Lookup("min", "t").DateTime())
	require.Equal(t, start.Add(2*time.Second).UnixMilli(), control.Lookup("max", "t").DateTime())
	require.EqualValues(t, 2, control.Lookup("count").AsInt64())
	require.NoError(t, buckets.FindOne(ctx, bson.D{{"_id", id}}).Decode(&bucket))

	cursor, err := buckets.Find(ctx, bson.D{}, options.Find().SetBatchSize(1))
	require.NoError(t, err)
	var snapshots []bson.Raw
	require.NoError(t, cursor.All(ctx, &snapshots))
	require.Len(t, snapshots, 2)

	total, err := buckets.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	filtered, err := buckets.CountDocuments(ctx, filter)
	require.NoError(t, err)
	require.EqualValues(t, 1, filtered)
	skipped, err := buckets.CountDocuments(ctx, bson.D{}, options.Count().SetSkip(2))
	require.NoError(t, err)
	require.Zero(t, skipped)
	estimated, err := buckets.EstimatedDocumentCount(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, estimated)
	measurements, err := collection.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 3, measurements)

	if setup.IsSQLite(t) {
		data := bucket.Lookup("data").Document()
		require.EqualValues(t, 11, data.Lookup("value", "0").AsInt64())
		require.EqualValues(t, 12, data.Lookup("value", "1").AsInt64())
		require.Zero(t, data.Lookup("sensor").Type)
		_, err = buckets.InsertOne(ctx, bson.D{{"t", start}})
		require.Error(t, err)
	}

	_, err = collection.DeleteMany(ctx, bson.D{{"sensor", "A"}})
	require.NoError(t, err)
	require.ErrorIs(t, buckets.FindOne(ctx, filter).Err(), mongo.ErrNoDocuments)
	require.NoError(t, buckets.FindOne(ctx, bson.D{{"meta", "B"}}).Err())
	total, err = buckets.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.NoError(t, collection.Drop(ctx))
	names, err = db.ListCollectionNames(ctx, bson.D{{"name", buckets.Name()}})
	require.NoError(t, err)
	require.Empty(t, names)
	total, err = buckets.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, total)

}

func TestTimeSeriesBucketStorageStats(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_stats"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}, {"metaField", "sensor"}}},
	}).Err())

	check := func(wantBuckets, inserts, updates, measurements int64) {
		t.Helper()
		var commandStats bson.Raw
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&commandStats))
		cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
			bson.D{{"$collStats", bson.D{{"storageStats", bson.D{}}, {"count", bson.D{}}}}},
		})
		require.NoError(t, err)
		var stageStats []bson.Raw
		require.NoError(t, cursor.All(ctx, &stageStats))
		require.Len(t, stageStats, 1)

		for _, stats := range []bson.Raw{commandStats, stageStats[0].Lookup("storageStats").Document()} {
			buckets := stats.Lookup("timeseries").Document()
			require.Equal(t, db.Name()+".system.buckets."+name, buckets.Lookup("bucketsNs").StringValue())
			require.Equal(t, wantBuckets, buckets.Lookup("bucketCount").AsInt64())
			if wantBuckets > 0 {
				require.Positive(t, buckets.Lookup("avgBucketSize").AsInt64())
			} else {
				require.Zero(t, buckets.Lookup("avgBucketSize").Type)
			}
			if inserts+updates > 0 {
				for name, want := range map[string]int64{
					"numBucketInserts": inserts, "numBucketUpdates": updates,
					"numMeasurementsCommitted": measurements, "numCommits": inserts + updates,
					"avgNumMeasurementsPerCommit": measurements / (inserts + updates),
				} {
					value, err := buckets.LookupErr(name)
					require.NoError(t, err, name)
					require.Equal(t, want, value.AsInt64(), name)
				}
			}
			require.Zero(t, stats.Lookup("count").Type)
			require.Zero(t, stats.Lookup("avgObjSize").Type)
		}
		require.Equal(t, wantBuckets, stageStats[0].Lookup("count").AsInt64())
	}

	check(0, 0, 0, 0)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"t", start}, {"sensor", "A"}, {"reading", 1}},
		bson.D{{"t", start.Add(time.Second)}, {"sensor", "A"}, {"reading", 2}},
		bson.D{{"t", start}, {"sensor", "B"}, {"reading", 3}},
	})
	require.NoError(t, err)
	check(2, 2, 0, 3)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"t", start.Add(2 * time.Second)}, {"sensor", "A"}, {"reading", 4}},
		bson.D{{"t", start.Add(3 * time.Second)}, {"sensor", "A"}, {"reading", 5}},
	})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"t", "invalid"}, {"sensor", "A"}})
	require.Error(t, err)
	check(2, 2, 1, 5)
	_, err = collection.DeleteMany(ctx, bson.D{{"sensor", "A"}})
	require.NoError(t, err)
	check(1, 2, 1, 5)
}

func TestTimeSeriesBucketTimeRollover(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_window"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{
			{"timeField", "t"}, {"metaField", "sensor"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60},
		}},
	}).Err())

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		seconds                                                                               int
		sensor                                                                                string
		buckets, forward, reopened, archived, replaced, fetched, queried, active, queryMisses int64
	}{
		{0, "A", 1, 0, 0, 0, 0, 0, 0, 1, 1},
		{60, "B", 2, 0, 0, 0, 0, 0, 0, 2, 2},
		{60, "A", 3, 1, 0, 0, 0, 0, 0, 2, 2},
		{1, "A", 3, 1, 1, 0, 1, 0, 1, 2, 2},
		{120, "A", 4, 2, 1, 0, 1, 0, 1, 2, 2},
		{61, "A", 4, 2, 2, 0, 2, 0, 2, 2, 2},
		{120, "C", 5, 2, 2, 0, 2, 0, 2, 3, 3},
		{0, "C", 6, 2, 2, 1, 2, 0, 2, 4, 4},
		{121, "C", 6, 2, 3, 1, 3, 1, 2, 3, 4},
		{1, "C", 6, 2, 4, 1, 4, 1, 3, 3, 4},
		{-60, "C", 7, 2, 4, 2, 4, 1, 3, 4, 5},
		{2, "C", 7, 2, 5, 2, 5, 2, 3, 3, 5},
	} {
		_, err := collection.InsertOne(ctx, bson.D{{"sensor", tc.sensor}, {"t", start.Add(time.Duration(tc.seconds) * time.Second)}})
		require.NoError(t, err)
		var result bson.Raw
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
		stats := result.Lookup("timeseries").Document()
		require.Equal(t, tc.forward, stats.Lookup("numBucketsClosedDueToTimeForward").AsInt64())
		require.Equal(t, tc.reopened, stats.Lookup("numBucketsReopened").AsInt64())
		require.Equal(t, tc.archived, stats.Lookup("numBucketsArchivedDueToTimeBackward").AsInt64())
		require.Equal(t, tc.replaced, stats.Lookup("numBucketsClosedDueToReopening").AsInt64())
		require.Equal(t, tc.fetched, stats.Lookup("numBucketsFetched").AsInt64())
		require.Equal(t, tc.queried, stats.Lookup("numBucketsQueried").AsInt64())
		require.Equal(t, tc.queryMisses, stats.Lookup("numBucketQueriesFailed").AsInt64())
		require.Equal(t, tc.active, stats.Lookup("numActiveBuckets").AsInt64())
		require.Equal(t, tc.buckets, stats.Lookup("bucketCount").AsInt64())
	}

	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$collStats", bson.D{{"storageStats", bson.D{}}}}},
	})
	require.NoError(t, err)
	var stageStats []bson.Raw
	require.NoError(t, cursor.All(ctx, &stageStats))
	require.Len(t, stageStats, 1)
	require.EqualValues(t, 3, stageStats[0].Lookup("storageStats", "timeseries", "numActiveBuckets").AsInt64())

}

func TestTimeSeriesBucketOpenedDueToMetadata(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_metadata"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{
			{"timeField", "t"}, {"metaField", "sensor"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60},
		}},
	}).Err())

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		seconds int
		sensor  string
		reading any
		opened  int64
	}{
		{0, "A", 1, 1},
		{1, "A", "changed schema", 1},
		{60, "A", 1, 1},
		{0, "B", 1, 2},
		{60, "", 1, 3},
		{0, "", 1, 3},
		{0, "A", nil, 3},
		{120, "A", 1, 4},
	} {
		if tc.reading == nil {
			_, err := collection.DeleteMany(ctx, bson.D{{"sensor", tc.sensor}})
			require.NoError(t, err)
		} else {
			doc := bson.D{{"t", start.Add(time.Duration(tc.seconds) * time.Second)}, {"reading", tc.reading}}
			if tc.sensor != "" {
				doc = append(doc, bson.E{Key: "sensor", Value: tc.sensor})
			}
			_, err := collection.InsertOne(ctx, doc)
			require.NoError(t, err)
		}
		var result bson.Raw
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
		require.Equal(t, tc.opened, result.Lookup("timeseries", "numBucketsOpenedDueToMetadata").AsInt64())
	}
}

func TestTimeSeriesBucketReuseWithinBatch(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_pending"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", bson.D{
		{"timeField", "t"}, {"metaField", "s"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60},
	}}}).Err())

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		seconds                              []int
		buckets, archived, forward, reopened int64
	}{
		{[]int{120, 60, 1, 121, 61, 0}, 3, 2, 0, 0},
		{[]int{180, 120, 60}, 4, 2, 1, 2},
	} {
		docs := make([]any, len(tc.seconds))
		for i, sec := range tc.seconds {
			docs[i] = bson.D{{"t", start.Add(time.Duration(sec) * time.Second)}, {"s", "sensor"}}
		}
		_, err := collection.InsertMany(ctx, docs)
		require.NoError(t, err)
		var result bson.Raw
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
		stats := result.Lookup("timeseries").Document()
		require.Equal(t, tc.buckets, stats.Lookup("bucketCount").AsInt64())
		require.Equal(t, tc.archived, stats.Lookup("numBucketsArchivedDueToTimeBackward").AsInt64())
		require.Equal(t, tc.forward, stats.Lookup("numBucketsClosedDueToTimeForward").AsInt64())
		require.Equal(t, tc.reopened, stats.Lookup("numBucketsReopened").AsInt64())
	}
}

func TestTimeSeriesBucketReopeningSchemaConflict(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name                             string
		seconds                          []int
		expectedFetched, expectedQueried int64
	}{
		{"closed", []int{0, 60, 1, 2}, 0, 1},
		{"archived", []int{60, 0, 61, 62}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := base.Name() + "_" + tc.name
			collection := db.Collection(name)
			t.Cleanup(func() { _ = collection.Drop(ctx) })
			require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", bson.D{
				{"timeField", "t"}, {"metaField", "s"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60},
			}}}).Err())
			for i, sec := range tc.seconds {
				var reading any = 1
				if i == 2 {
					reading = "schema changed"
				}
				_, err := collection.InsertOne(ctx, bson.D{{"t", start.Add(time.Duration(sec) * time.Second)}, {"s", "sensor"}, {"reading", reading}})
				require.NoError(t, err)
				var result bson.Raw
				require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
				stats := result.Lookup("timeseries").Document()
				require.EqualValues(t, i+1, stats.Lookup("bucketCount").AsInt64())
				if i >= 2 {
					require.EqualValues(t, 1, stats.Lookup("numBucketsReopened").AsInt64())
					require.EqualValues(t, tc.expectedFetched, stats.Lookup("numBucketsFetched").AsInt64())
					require.EqualValues(t, tc.expectedQueried, stats.Lookup("numBucketsQueried").AsInt64())
					require.EqualValues(t, i-1, stats.Lookup("numBucketsClosedDueToSchemaChange").AsInt64())
					require.EqualValues(t, 1, stats.Lookup("numBucketsClosedDueToReopening").AsInt64())
				}
			}
		})
	}
}

func TestTimeSeriesBucketReopeningIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		meta     bool
		keys     bson.D
		hidden   bool
		drop     bool
		seconds  []int
		expected [4]int64
	}{
		{"unindexed", false, nil, false, false, []int{0, 60, 1}, [4]int64{3, 0, 0, 0}},
		{"defaultMetadata", true, nil, false, false, []int{0, 60, 1}, [4]int64{2, 1, 0, 1}},
		{"timePrefix", false, bson.D{{"t", 1}, {"reading", 1}}, false, false, []int{0, 60, 1}, [4]int64{2, 1, 0, 1}},
		{"descending", false, bson.D{{"t", -1}}, false, false, []int{0, 60, 1}, [4]int64{3, 0, 0, 0}},
		{"hidden", false, bson.D{{"t", 1}}, true, false, []int{0, 60, 1}, [4]int64{3, 0, 0, 2}},
		{"dropped", false, bson.D{{"t", 1}}, false, true, []int{0, 60, 1}, [4]int64{3, 0, 0, 1}},
		{"archived", false, nil, false, false, []int{120, 0, 121, 1}, [4]int64{3, 1, 1, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := base.Name() + "_" + tc.name
			collection := db.Collection(name)
			t.Cleanup(func() { _ = collection.Drop(ctx) })
			settings := bson.D{{"timeField", "t"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60}}
			if tc.meta {
				settings = append(settings, bson.E{Key: "metaField", Value: "sensor"})
			}
			require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", settings}}).Err())
			const indexName = "reopen"
			if tc.keys != nil {
				_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
					Keys: tc.keys, Options: options.Index().SetName(indexName).SetHidden(tc.hidden),
				})
				require.NoError(t, err)
			}
			for i, sec := range tc.seconds {
				if tc.drop && i == len(tc.seconds)-1 {
					_, err := collection.Indexes().DropOne(ctx, indexName)
					require.NoError(t, err)
				}
				_, err := collection.InsertOne(ctx, bson.D{{"t", start.Add(time.Duration(sec) * time.Second)}, {"reading", 1}})
				require.NoError(t, err)
			}
			var result bson.Raw
			require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
			stats := result.Lookup("timeseries").Document()
			for i, field := range []string{"bucketCount", "numBucketsReopened", "numBucketsFetched", "numBucketQueriesFailed"} {
				require.Equal(t, tc.expected[i], stats.Lookup(field).AsInt64(), field)
			}
		})
	}
}

func TestTimeSeriesBucketCountClosure(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_closure"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}}},
	}).Err())

	check := func(buckets, closed int64) {
		t.Helper()
		var result bson.Raw
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
		require.Equal(t, buckets, result.Lookup("timeseries", "bucketCount").AsInt64())
		require.Equal(t, closed, result.Lookup("timeseries", "numBucketsClosedDueToCount").AsInt64())
	}
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	docs := make([]any, 1000)
	for i := range docs {
		docs[i] = bson.D{{"_id", i}, {"t", start}}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	check(1, 0)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", 1000}, {"t", start}})
	require.NoError(t, err)
	check(2, 1)
	_, err = collection.DeleteMany(ctx, bson.D{{"_id", bson.D{{"$in", bson.A{0, 1000}}}}})
	require.NoError(t, err)
	check(1, 1)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", 1001}, {"t", start}})
	require.NoError(t, err)
	check(2, 1)
}

func TestTimeSeriesBucketSizeAndSchemaClosure(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	rng := rand.New(rand.NewSource(42))
	large := make([]any, 11)
	for i := range large {
		data := make([]byte, 12*1024)
		_, err := rng.Read(data)
		require.NoError(t, err)
		large[i] = base64.StdEncoding.EncodeToString(data)
	}
	for _, tc := range []struct {
		name               string
		values             []any
		size, schema, kept int64
	}{
		{"schema", []any{1, "changed", 2}, 0, 2, 0},
		{"size", large, 1, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := base.Name() + "_" + tc.name
			collection := db.Collection(name)
			t.Cleanup(func() { _ = collection.Drop(ctx) })
			require.NoError(t, db.RunCommand(ctx, bson.D{
				{"create", name}, {"timeseries", bson.D{{"timeField", "t"}}},
			}).Err())
			docs := make([]any, len(tc.values))
			for i, value := range tc.values {
				docs[i] = bson.D{{"_id", i}, {"t", start}, {"reading", value}}
			}
			_, err := collection.InsertMany(ctx, docs)
			require.NoError(t, err)
			var result bson.Raw
			require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
			buckets := result.Lookup("timeseries").Document()
			require.Equal(t, tc.size+tc.schema+1, buckets.Lookup("bucketCount").AsInt64())
			require.Equal(t, tc.size, buckets.Lookup("numBucketsClosedDueToSize").AsInt64())
			require.Equal(t, tc.schema, buckets.Lookup("numBucketsClosedDueToSchemaChange").AsInt64())
			require.Equal(t, tc.kept, buckets.Lookup("numBucketsKeptOpenDueToLargeMeasurements").AsInt64())
		})
	}
}

func TestTimeSeriesBucketConvertedToUnsorted(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket statistics require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_unsorted"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{
			{"timeField", "t"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60},
		}},
	}).Err())

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		seconds   []int
		converted int64
	}{
		{[]int{10, 9, 8}, 0},
		{[]int{10}, 0},
		{[]int{25, 23}, 0},
		{[]int{24}, 1},
		{[]int{22}, 1},
		{[]int{61, 60}, 1},
		{[]int{60}, 2},
		{[]int{60}, 2},
	} {
		docs := make([]any, len(tc.seconds))
		for i, second := range tc.seconds {
			docs[i] = bson.D{{"t", start.Add(time.Duration(second) * time.Second)}}
		}
		_, err := collection.InsertMany(ctx, docs)
		require.NoError(t, err)
		var result bson.Raw
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", name}}).Decode(&result))
		require.Equal(t, tc.converted, result.Lookup("timeseries", "numCompressedBucketsConvertedToUnsorted").AsInt64())
	}
}

func TestTimeSeriesBucketSchemaRollover(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket reads require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_schema"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}, {"metaField", "sensor"}}},
	}).Err())

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		values []any
		count  int
	}{
		{"scalar", []any{int32(1), "changed"}, 2},
		{"numeric", []any{int32(1), int64(2), float64(3)}, 1},
		{"sparse", []any{bson.D{{"x", 1}}, bson.D{{"y", 2}}, bson.D{{"x", "changed"}}}, 2},
		{"array", []any{bson.A{1, 2}, bson.A{1, "changed"}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			docs := make([]any, len(tc.values))
			for i, value := range tc.values {
				docs[i] = bson.D{{"t", start.Add(time.Duration(i) * time.Second)}, {"sensor", tc.name}, {"reading", value}}
			}
			_, err := collection.InsertMany(ctx, docs)
			require.NoError(t, err)
			count, err := db.Collection("system.buckets."+name).CountDocuments(ctx, bson.D{{"meta", tc.name}})
			require.NoError(t, err)
			require.EqualValues(t, tc.count, count)
		})
	}
}

func TestTimeSeriesBucketNestedBounds(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket reads require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_nested"
	collection := db.Collection(name)
	t.Cleanup(func() { _ = collection.Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}}},
	}).Err())

	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"t", start}, {"reading", bson.D{{"x", 10}, {"y", 1}, {"z", 8}}}, {"samples", bson.A{10, 1, 8}}},
		bson.D{{"t", start.Add(time.Second)}, {"reading", bson.D{{"x", 2}, {"y", 9}, {"z", 8}}}, {"samples", bson.A{2, 9, 8}}},
	})
	require.NoError(t, err)

	var bucket struct {
		Control struct {
			Min bson.M `bson:"min"`
			Max bson.M `bson:"max"`
		} `bson:"control"`
		Data bson.Raw `bson:"data"`
	}
	require.NoError(t, db.Collection("system.buckets."+name).FindOne(ctx, bson.D{}).Decode(&bucket))
	require.Equal(t, bson.M{"x": int32(2), "y": int32(1), "z": int32(8)}, bucket.Control.Min["reading"])
	require.Equal(t, bson.M{"x": int32(10), "y": int32(9), "z": int32(8)}, bucket.Control.Max["reading"])
	require.Equal(t, bson.A{int32(2), int32(1), int32(8)}, bucket.Control.Min["samples"])
	require.Equal(t, bson.A{int32(10), int32(9), int32(8)}, bucket.Control.Max["samples"])
	if setup.IsSQLite(t) {
		require.EqualValues(t, 10, bucket.Data.Lookup("reading", "0", "x").Int32())
		require.EqualValues(t, 1, bucket.Data.Lookup("reading", "0", "y").Int32())
		require.EqualValues(t, 2, bucket.Data.Lookup("reading", "1", "x").Int32())
		require.EqualValues(t, 9, bucket.Data.Lookup("reading", "1", "y").Int32())
	}
}

func TestTimeSeriesBucketCountsMetadataOnce(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series bucket reads require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	name := base.Name() + "_size"
	t.Cleanup(func() { _ = db.Collection(name).Drop(ctx) })
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}, {"metaField", "sensor"}}},
	}).Err())

	metadata := strings.Repeat("x", 8192)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	docs := make([]any, 24)
	for i := range docs {
		docs[i] = bson.D{{"_id", i}, {"t", start.Add(time.Duration(i) * time.Second)}, {"sensor", metadata}, {"reading", i}}
	}
	_, err := db.Collection(name).InsertMany(ctx, docs)
	require.NoError(t, err)

	buckets := db.Collection("system.buckets." + name)
	cursor, err := buckets.Find(ctx, bson.D{})
	require.NoError(t, err)
	var snapshots []bson.Raw
	require.NoError(t, cursor.All(ctx, &snapshots))
	require.Len(t, snapshots, 1)
	bucket := snapshots[0]
	require.EqualValues(t, len(docs), bucket.Lookup("control", "count").AsInt64())
	require.Equal(t, metadata, bucket.Lookup("meta").StringValue())
}

func TestTimeSeriesSecondaryIndexRestrictions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series indexes require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	const name = "indexed_measurements"
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}, {"metaField", "sensor"}}},
	}).Err())

	create := func(name string, key bson.D, more ...bson.E) error {
		spec := append(bson.D{{"name", name}, {"key", key}}, more...)
		return db.RunCommand(ctx, bson.D{{"createIndexes", "indexed_measurements"}, {"indexes", bson.A{spec}}}).Err()
	}

	var commandError mongo.CommandError
	require.ErrorAs(t, create("unique_value", bson.D{{"value", 1}}, bson.E{Key: "unique", Value: true}), &commandError)
	require.EqualValues(t, 72, commandError.Code)
	require.ErrorAs(t, create("text_value", bson.D{{"value", "text"}}), &commandError)
	require.EqualValues(t, 72, commandError.Code)
	require.ErrorAs(t, create("hashed_value", bson.D{{"value", "hashed"}}), &commandError)
	require.EqualValues(t, 67, commandError.Code)
	require.ErrorAs(t, create("planar_value", bson.D{{"value", "2d"}}), &commandError)
	require.EqualValues(t, 67, commandError.Code)

	require.NoError(t, create("descending_value", bson.D{{"value", -1}}))
	require.NoError(t, create("hashed_sensor", bson.D{{"sensor.label", "hashed"}}))
	require.NoError(t, create("planar_sensor", bson.D{{"sensor.location", "2d"}}))
}

func TestRenameTimeSeriesNamespace(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series namespace restrictions require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", "readings"}, {"timeseries", bson.D{{"timeField", "t"}}},
	}).Err())
	require.NoError(t, db.CreateCollection(ctx, "ordinary"))

	for _, tc := range []struct {
		from, to string
		code     int32
	}{
		{from: "readings", to: "new", code: 166},
		{from: "readings", to: "ordinary", code: 166},
		{from: "system.buckets.readings", to: "new", code: 20},
		{from: "ordinary", to: "readings", code: 48},
		{from: "ordinary", to: "system.buckets.readings", code: 20},
	} {
		err := db.Client().Database("admin").RunCommand(ctx, bson.D{
			{"renameCollection", db.Name() + "." + tc.from}, {"to", db.Name() + "." + tc.to},
		}).Err()
		var commandError mongo.CommandError
		require.ErrorAs(t, err, &commandError, tc.from+" -> "+tc.to)
		require.Equal(t, tc.code, commandError.Code, tc.from+" -> "+tc.to)
	}

	names, err := db.ListCollectionNames(ctx, bson.D{{"name", bson.D{{"$in", bson.A{
		"readings", "system.buckets.readings", "ordinary", "new",
	}}}}})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"readings", "system.buckets.readings", "ordinary"}, names)
}

func TestTimeSeriesBucketCachePressure(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) {
		t.Skip("uses SQLite page cache sizing")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", c.Name()}, {"timeseries", bson.D{{"timeField", "t"}, {"metaField", "sensor"}}}}).Err())
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	// With the default 64 MiB cache, 512 active series give a 64 KiB target.
	docs := make([]any, 512)
	for i := range docs {
		docs[i] = bson.M{"t": start, "sensor": i, "reading": "x"}
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	for i := range 10 {
		docs[i] = bson.M{"t": start, "sensor": 0, "reading": strings.Repeat("x", 8192)}
	}
	_, err = c.InsertMany(ctx, docs[:10])
	require.NoError(t, err)
	var result bson.Raw
	require.NoError(t, db.RunCommand(ctx, bson.D{{"collStats", c.Name()}}).Decode(&result))
	cursor, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$collStats", bson.D{{"storageStats", bson.D{}}}}}})
	require.NoError(t, err)
	var rows []bson.Raw
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	for _, stats := range []bson.Raw{result.Lookup("timeseries").Document(), rows[0].Lookup("storageStats", "timeseries").Document()} {
		require.EqualValues(t, 513, stats.Lookup("bucketCount").AsInt64())
		require.EqualValues(t, 1, stats.Lookup("numBucketsClosedDueToCachePressure").AsInt64())
		require.Zero(t, stats.Lookup("numBucketsArchivedDueToMemoryThreshold").AsInt64())
		require.Zero(t, stats.Lookup("numBucketsClosedDueToMemoryThreshold").AsInt64())
		require.Zero(t, stats.Lookup("numBucketsClosedDueToSize").AsInt64())
	}
}
