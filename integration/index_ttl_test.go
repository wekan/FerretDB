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
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestIndexTTL covers TTL indexes: createIndexes parsing and validation,
// listIndexes reporting of expireAfterSeconds, and the background reaper.
func TestIndexTTL(t *testing.T) {
	t.Parallel()

	// A short cleanup interval makes the reaper act quickly; the interval is only
	// honored by an in-process FerretDB (i.e. not when targeting an external URI or MongoDB).
	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{
			TTLCleanupInterval: 100 * time.Millisecond,
		},
	})

	ctx := s.Ctx
	db := s.Collection.Database()

	t.Run("Reaper", func(t *testing.T) {
		setup.SkipForMongoDB(t, "TTL reaper interval is a FerretDB-specific test option")

		collName := "ttl_reaper"
		coll := db.Collection(collName)

		past := time.Now().Add(-time.Hour)
		future := time.Now().Add(time.Hour)

		_, err := coll.InsertMany(ctx, []any{
			bson.D{{"_id", "past"}, {"createdAt", past}},
			bson.D{{"_id", "future"}, {"createdAt", future}},
		})
		require.NoError(t, err)

		// expireAfterSeconds: 0 => documents expire as soon as createdAt <= now.
		createRes := db.RunCommand(ctx, bson.D{
			{"createIndexes", collName},
			{"indexes", bson.A{bson.D{
				{"key", bson.D{{"createdAt", 1}}},
				{"name", "createdAt_1"},
				{"expireAfterSeconds", int32(0)},
			}}},
		})
		require.NoError(t, createRes.Err())

		// The reaper (100ms interval) should delete only the past document.
		require.Eventually(t, func() bool {
			n, err := coll.CountDocuments(ctx, bson.D{})
			require.NoError(t, err)

			return n == 1
		}, 10*time.Second, 100*time.Millisecond, "reaper did not delete the expired document")

		// Only the future document must remain.
		var remaining []bson.D
		cur, err := coll.Find(ctx, bson.D{})
		require.NoError(t, err)
		require.NoError(t, cur.All(ctx, &remaining))

		require.Len(t, remaining, 1)

		id, err := ConvertDocument(t, remaining[0]).Get("_id")
		require.NoError(t, err)
		assert.Equal(t, "future", id)
	})

	t.Run("ListIndexesReportsExpireAfterSeconds", func(t *testing.T) {
		collName := "ttl_list"
		coll := db.Collection(collName)

		_, err := coll.InsertOne(ctx, bson.D{{"_id", "x"}, {"createdAt", time.Now().Add(time.Hour)}})
		require.NoError(t, err)

		createRes := db.RunCommand(ctx, bson.D{
			{"createIndexes", collName},
			{"indexes", bson.A{bson.D{
				{"key", bson.D{{"createdAt", 1}}},
				{"name", "createdAt_1"},
				{"expireAfterSeconds", int32(3600)},
			}}},
		})
		require.NoError(t, createRes.Err())

		cur, err := coll.Indexes().List(ctx)
		require.NoError(t, err)

		var indexes []bson.M
		require.NoError(t, cur.All(ctx, &indexes))

		var found bool
		for _, idx := range indexes {
			if idx["name"] == "createdAt_1" {
				found = true
				v, ok := idx["expireAfterSeconds"]
				require.True(t, ok, "expireAfterSeconds must be reported by listIndexes")
				assert.EqualValues(t, 3600, v)
			}
		}

		require.True(t, found, "TTL index not found in listIndexes output")
	})

	t.Run("CompoundTTLErrors", func(t *testing.T) {
		collName := "ttl_compound"

		res := db.RunCommand(ctx, bson.D{
			{"createIndexes", collName},
			{"indexes", bson.A{bson.D{
				{"key", bson.D{{"a", 1}, {"b", 1}}},
				{"name", "a_1_b_1"},
				{"expireAfterSeconds", int32(100)},
			}}},
		})
		require.Error(t, res.Err(), "expireAfterSeconds on a compound index must be rejected")
	})

	t.Run("NegativeExpireAfterSecondsErrors", func(t *testing.T) {
		collName := "ttl_negative"

		res := db.RunCommand(ctx, bson.D{
			{"createIndexes", collName},
			{"indexes", bson.A{bson.D{
				{"key", bson.D{{"createdAt", 1}}},
				{"name", "createdAt_1"},
				{"expireAfterSeconds", int32(-1)},
			}}},
		})
		require.Error(t, res.Err(), "negative expireAfterSeconds must be rejected")
	})

	t.Run("NonNumericExpireAfterSecondsErrors", func(t *testing.T) {
		collName := "ttl_nonnumeric"

		res := db.RunCommand(ctx, bson.D{
			{"createIndexes", collName},
			{"indexes", bson.A{bson.D{
				{"key", bson.D{{"createdAt", 1}}},
				{"name", "createdAt_1"},
				{"expireAfterSeconds", "abc"},
			}}},
		})
		require.Error(t, res.Err(), "non-numeric expireAfterSeconds must be rejected")
	})
}

func TestTimeSeriesRetention(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) {
		t.Skip("requires the in-process SQLite retention monitor")
	}

	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{TTLCleanupInterval: 100 * time.Millisecond},
	})
	ctx := s.Ctx
	db := s.Collection.Database()
	const name = "retained_measurements"
	coll := db.Collection(name)
	now := time.Now()
	minute := now.Truncate(time.Minute)
	// Put the cutoff halfway through the previous minute. Two measurements
	// share that bucket, but a second sensor's bucket contains only an old row.
	expiry := int64(now.Sub(minute.Add(-30*time.Second)) / time.Second)
	ts := bson.D{{"timeField", "t"}, {"metaField", "sensor"}, {"bucketMaxSpanSeconds", 60}, {"bucketRoundingSeconds", 60}}
	create := bson.D{{"create", name}, {"timeseries", ts}, {"expireAfterSeconds", float64(expiry) + 0.75}}
	require.NoError(t, db.RunCommand(ctx, create).Err())

	specs, err := db.ListCollectionSpecifications(ctx, bson.D{{"name", name}})
	require.NoError(t, err)
	require.Len(t, specs, 1)
	require.Equal(t, expiry, specs[0].Options.Lookup("expireAfterSeconds").Int64())

	_, err = coll.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"t", minute.Add(-59 * time.Second)}, {"sensor", "B"}, {"label", "expired"}},
		bson.D{{"_id", 1}, {"t", minute.Add(-59 * time.Second)}, {"sensor", "A"}, {"label", "grace"}},
		bson.D{{"_id", 1}, {"t", minute.Add(-time.Second)}, {"sensor", "A"}, {"label", "newer"}},
		bson.D{{"_id", 1}, {"t", now.Add(time.Hour)}, {"sensor", "B"}, {"label", "future"}},
	})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		n, err := coll.CountDocuments(ctx, bson.D{{"label", "expired"}})
		return err == nil && n == 0
	}, 10*time.Second, 100*time.Millisecond)
	for _, label := range []string{"grace", "newer", "future"} {
		n, err := coll.CountDocuments(ctx, bson.D{{"label", label}})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
}

func TestTimeSeriesModifyRetention(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series retention changes require SQLite or MongoDB")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	const name = "measurements"
	require.NoError(t, db.RunCommand(ctx, bson.D{
		{"create", name}, {"timeseries", bson.D{{"timeField", "t"}}},
	}).Err())

	modify := func(name string, value any) error {
		return db.RunCommand(ctx, bson.D{{"collMod", name}, {"expireAfterSeconds", value}}).Err()
	}
	read := func() bson.RawValue {
		t.Helper()
		specs, err := db.ListCollectionSpecifications(ctx, bson.D{{"name", name}})
		require.NoError(t, err)
		require.Len(t, specs, 1)
		return specs[0].Options.Lookup("expireAfterSeconds")
	}

	require.Zero(t, read().Type)
	require.NoError(t, modify(name, int32(30)))
	require.EqualValues(t, 30, read().Int64())
	require.NoError(t, modify(name, 19.75))
	require.EqualValues(t, 19, read().Int64())

	var cmdErr mongo.CommandError
	require.ErrorAs(t, modify(name, "OFF"), &cmdErr)
	require.EqualValues(t, 72, cmdErr.Code)
	require.ErrorAs(t, modify(name, nil), &cmdErr)
	require.EqualValues(t, 14, cmdErr.Code)
	require.EqualValues(t, 19, read().Int64())

	require.NoError(t, modify(name, "off"))
	require.Zero(t, read().Type)
	require.ErrorAs(t, modify("missing", 30), &cmdErr)
	require.EqualValues(t, 26, cmdErr.Code)
	require.NoError(t, db.CreateCollection(ctx, "ordinary"))
	require.ErrorAs(t, modify("ordinary", 30), &cmdErr)
	require.EqualValues(t, 72, cmdErr.Code)
}

func TestTimeSeriesPartialTTL(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series partial TTL requires SQLite or MongoDB")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{TTLCleanupInterval: 100 * time.Millisecond},
	})
	ctx := s.Ctx
	db := s.Collection.Database()
	const name = "partial_ttl_measurements"
	coll := db.Collection(name)
	ts := bson.D{{"timeField", "t"}, {"metaField", "sensor"}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", name}, {"timeseries", ts}}).Err())

	createIndex := func(field string, filter any) error {
		t.Helper()
		spec := bson.D{{"key", bson.D{{field, 1}}}, {"name", "partial_ttl"}, {"expireAfterSeconds", 0}}
		if filter != nil {
			spec = append(spec, bson.E{Key: "partialFilterExpression", Value: filter})
		}
		return db.RunCommand(ctx, bson.D{{"createIndexes", name}, {"indexes", bson.A{spec}}}).Err()
	}

	box := bson.D{{"$within", bson.D{{"$box", bson.A{bson.A{-10, -10}, bson.A{10, 10}}}}}}
	circle := bson.D{{"$geoWithin", bson.D{{"$center", bson.A{bson.A{30, 0}, 5}}}}}
	polygon := bson.D{{"$geoWithin", bson.D{{"$polygon", bson.A{
		bson.A{50, 0}, bson.A{60, 0}, bson.A{60, 5}, bson.A{55, 5}, bson.A{55, 10}, bson.A{50, 10},
	}}}}}
	sphere := bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{179, 0}, 0.06}}}}}
	geometry := bson.D{{"$geoWithin", bson.D{{"$geometry", bson.D{
		{"type", "Polygon"},
		{"coordinates", bson.A{bson.A{bson.A{70, 0}, bson.A{80, 0}, bson.A{80, 10}, bson.A{70, 10}, bson.A{70, 0}}}},
	}}}}}
	intersects := bson.D{{"$geoIntersects", bson.D{{"$geometry", bson.D{
		{"type", "Polygon"},
		{"coordinates", bson.A{bson.A{bson.A{100, 0}, bson.A{110, 0}, bson.A{110, 10}, bson.A{100, 10}, bson.A{100, 0}}}},
	}}}}}

	filter := bson.D{{"$or", bson.A{
		bson.D{{"sensor.policy", "short"}},
		bson.D{{"sensor.retire", bson.D{{"$exists", 1}}}},
		bson.D{{"sensor.flags.retire", bson.D{{"$exists", "yes"}}}},
		bson.D{{"sensor.tags.name", bson.D{{"$all", bson.A{"local", "temporary"}}}}},
		bson.D{{"sensor.policy", bson.D{{"$in", bson.A{"temporary", "ephemeral"}}}}},
		bson.D{{"sensor.location", box}},
		bson.D{{"sensor.location", circle}},
		bson.D{{"sensor.location", polygon}},
		bson.D{{"sensor.location", sphere}},
		bson.D{{"sensor.location", geometry}},
		bson.D{{"sensor.location", intersects}},
	}}}
	var cmdErr mongo.CommandError
	for _, test := range []struct {
		field  string
		filter any
	}{
		{field: "t"},
		{field: "label", filter: filter},
		{field: "t", filter: bson.D{{"label", "expired"}}},
	} {
		require.ErrorAs(t, createIndex(test.field, test.filter), &cmdErr)
		require.EqualValues(t, 72, cmdErr.Code)
	}
	require.ErrorAs(t, createIndex("t", bson.D{{"sensor.policy", bson.D{{"$ne", "long"}}}}), &cmdErr)
	require.EqualValues(t, 67, cmdErr.Code)
	for _, invalid := range []any{primitive.Regex{Pattern: "local"}, bson.D{{"$elemMatch", bson.D{{"name", "local"}}}}} {
		require.ErrorAs(t, createIndex("t", bson.D{{"sensor.tags", bson.D{{"$all", bson.A{invalid}}}}}), &cmdErr)
		require.EqualValues(t, 67, cmdErr.Code)
	}
	require.ErrorAs(t, createIndex("t", bson.D{{"sensor.tags", bson.D{{"$all", bson.A{}}}}}), &cmdErr)
	require.EqualValues(t, 5916301, cmdErr.Code)

	invalidGeo := bson.D{{"sensor.location", bson.D{{"$geoIntersects", bson.D{
		{"$geometry", bson.D{{"type", "Point"}, {"coordinates", bson.A{190, 1}}}},
	}}}}}
	require.ErrorAs(t, createIndex("t", invalidGeo), &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)

	for _, op := range []string{"$geoWithin", "$within"} {
		badRegion := bson.D{{"sensor.location", bson.D{{op, bson.D{{"$center", bson.A{bson.A{0, 0}, -1}}}}}}}
		require.ErrorAs(t, createIndex("t", badRegion), &cmdErr)
		require.EqualValues(t, 2, cmdErr.Code)
	}

	for _, tc := range []struct {
		op   string
		arg  any
		code int
	}{
		{"$exists", 0, 67}, {"$exists", false, 67}, {"$exists", nil, 67},
		{"$type", bson.A{}, 9}, {"$type", "unknown", 2},
		{"$in", 3, 2}, {"$in", bson.A{bson.D{{"$gt", 1}}}, 2}, {"$all", 3, 2},
	} {
		require.ErrorAs(t, createIndex("t", bson.D{{"sensor.policy", bson.D{{tc.op, tc.arg}}}}), &cmdErr)
		require.EqualValues(t, tc.code, cmdErr.Code, "%s %v: %v", tc.op, tc.arg, cmdErr)
	}
	require.NoError(t, createIndex("t", filter))

	cursor, err := coll.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.Raw
	require.NoError(t, cursor.All(ctx, &indexes))
	var found bool
	for _, index := range indexes {
		if index.Lookup("name").StringValue() == "partial_ttl" {
			found = true
			require.EqualValues(t, 0, index.Lookup("expireAfterSeconds").AsInt64())
			stored := index.Lookup("partialFilterExpression", "$or").Array()
			require.EqualValues(t, 1, stored.Index(1).Value().Document().Lookup("sensor.retire", "$exists").AsInt64())
			require.Equal(t, "yes", stored.Index(2).Value().Document().Lookup("sensor.flags.retire", "$exists").StringValue())
		}
	}
	require.True(t, found)

	if setup.IsMongoDB(t) {
		return // Only the in-process SQLite target uses the short monitor interval.
	}

	now := time.Now()
	old := now.Add(-2 * time.Hour)
	future := now.Add(time.Hour)
	_, err = coll.InsertMany(ctx, []any{
		bson.M{"t": old, "sensor": bson.M{"retire": nil}, "label": "expired"},
		bson.M{"t": old, "sensor": bson.M{"flags": bson.A{bson.M{}, bson.M{"retire": false}}}, "label": "expired"},
		bson.M{"t": old, "sensor": bson.M{"flags": bson.A{bson.M{}}}, "label": "keep"},
		bson.M{"t": old, "label": "keep"},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"policy", "short"}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"policy", "ephemeral"}}}, {"label", "expired"}},
		bson.D{{"t", old}, {"sensor", bson.D{{"tags", bson.A{bson.D{{"name", "local"}}, bson.D{{"name", "temporary"}}}}}}, {"label", "expired"}},
		bson.D{{"t", old}, {"sensor", bson.D{{"tags", bson.A{bson.D{{"name", "local"}}}}}}, {"label", "keep"}},

		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"policy", "long"}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{10, 0}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{11, 0}}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{33, 4}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{34, 4}}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{52, 8}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{58, 8}}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{-179, 0}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.A{-170, 0}}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{{"type", "Point"}, {"coordinates", bson.A{75, 5}}}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "MultiPoint"}, {"coordinates", bson.A{bson.A{73, 4}, bson.A{76, 5}}},
		}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "MultiPoint"}, {"coordinates", bson.A{bson.A{73, 4}, bson.A{81, 5}}},
		}}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "LineString"}, {"coordinates", bson.A{bson.A{73, 4}, bson.A{76, 5}}},
		}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "LineString"}, {"coordinates", bson.A{bson.A{73, 4}, bson.A{81, 5}}},
		}}}}, {"label", "keep"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "Polygon"}, {"coordinates", bson.A{bson.A{bson.A{73, 4}, bson.A{76, 4}, bson.A{76, 5}, bson.A{73, 5}, bson.A{73, 4}}}},
		}}}}, {"label", "expired"}},
		bson.D{{"_id", 7}, {"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "GeometryCollection"}, {"geometries", bson.A{
				bson.D{{"type", "Point"}, {"coordinates", bson.A{73, 4}}},
				bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{73, 4}, bson.A{76, 5}}}},
			}},
		}}}}, {"label", "expired"}},
		bson.D{{"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "LineString"}, {"coordinates", bson.A{bson.A{98, 5}, bson.A{98, 5}, bson.A{112, 5}}},
		}}}}, {"label", "expired"}},
		bson.D{{"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "Point"}, {"coordinates", bson.A{105, 0}},
		}}}}, {"label", "expired"}},

		bson.D{{"t", old}, {"sensor", bson.D{{"location", bson.D{
			{"type", "LineString"}, {"coordinates", bson.A{bson.A{98, 15}, bson.A{112, 15}}},
		}}}}, {"label", "keep"}},

		bson.D{{"_id", 7}, {"t", future}, {"sensor", bson.D{{"policy", "short"}}}, {"label", "keep"}},
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		n, err := coll.CountDocuments(ctx, bson.D{{"label", "expired"}})
		return err == nil && n == 0
	}, 10*time.Second, 100*time.Millisecond)
	remaining, err := coll.Find(ctx, bson.D{{"t", bson.D{{"$gte", old.Add(-time.Second)}}}})
	require.NoError(t, err)
	var docs []bson.D
	require.NoError(t, remaining.All(ctx, &docs))
	require.Len(t, docs, 12)
}

func TestGeoIntersectsSpherical(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	geometry := func(kind string, coordinates bson.A) bson.D {
		return bson.D{{"type", kind}, {"coordinates", coordinates}}
	}
	box := func(west, south, east, north int) bson.A {
		return bson.A{bson.A{west, south}, bson.A{east, south}, bson.A{east, north}, bson.A{west, north}, bson.A{west, south}}
	}
	invalid := bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", geometry("Point", bson.A{190, 2})}}}}}}
	var cmdErr mongo.CommandError
	require.ErrorAs(t, collection.FindOne(ctx, invalid).Err(), &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)

	degenerate := geometry("LineString", bson.A{bson.A{2, 2}, bson.A{2, 2}})
	invalid = bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", degenerate}}}}}}
	require.ErrorAs(t, collection.FindOne(ctx, invalid).Err(), &cmdErr)
	require.EqualValues(t, 2, cmdErr.Code)

	point := geometry("Point", bson.A{2, 2})
	crossing := geometry("LineString", bson.A{bson.A{-2, 5, 100}, bson.A{12, 5, 200}})
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "point"}, {"location", point}},
		bson.D{{"_id", "point with extra ordinates"}, {"location", geometry("Point", bson.A{2, 2, 500, "ignored"})}},
		bson.D{{"_id", "hole"}, {"location", geometry("Point", bson.A{5, 5})}},
		bson.D{{"_id", "line"}, {"location", crossing}},
		bson.D{{"_id", "polygon"}, {"location", geometry("Polygon", bson.A{box(8, 8, 12, 12)})}},
		bson.D{{"_id", "multipoint"}, {"location", geometry("MultiPoint", bson.A{bson.A{2, 2}, bson.A{30, 30}})}},
		bson.D{{"_id", "collection"}, {"location", bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A{point, crossing}}}}},
		bson.D{{"_id", "outside"}, {"location", geometry("Point", bson.A{20, 20})}},
		bson.D{{"_id", "missing"}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		query bson.D
		want  []string
	}{
		{"polygon with hole", geometry("Polygon", bson.A{box(0, 0, 10, 10), box(4, 4, 6, 6)}), []string{"point", "point with extra ordinates", "line", "polygon", "multipoint", "collection"}},
		{"point", geometry("Point", bson.A{2, 2, 100}), []string{"point", "point with extra ordinates", "multipoint", "collection"}},
		{"crossing lines", geometry("LineString", bson.A{bson.A{0, 3}, bson.A{0, 7}, bson.A{0, 7}}), []string{"line", "collection"}},
		{"multiple polygons", geometry("MultiPolygon", bson.A{bson.A{box(1, 1, 3, 3)}, bson.A{box(19, 19, 21, 21)}}), []string{"point", "point with extra ordinates", "multipoint", "collection", "outside"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", tc.query}}}}}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var results []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &results))
			ids := make([]string, 0, len(results))
			for _, result := range results {
				ids = append(ids, result.ID)
			}
			require.ElementsMatch(t, tc.want, ids)
		})
	}
}

func TestGeoIntersectsSphericalBoundary(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := func(x, y int) bson.D {
		return bson.D{{"type", "Point"}, {"coordinates", bson.A{x, y}}}
	}
	line := func(coords ...bson.A) bson.D {
		return bson.D{{"type", "LineString"}, {"coordinates", coords}}
	}
	polygon := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{
		bson.A{bson.A{0, 0}, bson.A{10, 0}, bson.A{10, 10}, bson.A{0, 10}, bson.A{0, 0}},
	}}}
	shapes := []bson.D{
		line(bson.A{1, 0}, bson.A{9, 0}),
		line(bson.A{4, 0}, bson.A{4, -4}),
		line(bson.A{3, 0}, bson.A{7, 0}),
		line(bson.A{4, -4}, bson.A{4, 4}),
		point(4, 0),
		point(10, 0),
		point(20, 0),
		polygon,
	}
	docs := make([]any, len(shapes))
	for i, shape := range shapes {
		docs[i] = bson.D{{"_id", int32(i)}, {"location", shape}}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		query bson.D
		want  []int32
	}{
		{"point on edge", point(4, 0), []int32{0, 1, 2, 3, 4, 7}},
		{"line on edge", line(bson.A{2, 0}, bson.A{8, 0}), []int32{3, 4}},
		{"polygon", polygon, []int32{3, 4, 5, 7}},
		{"polygon vertex", point(0, 0), []int32{7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", tc.query}}}}}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var results []struct {
				ID int32 `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &results))
			ids := make([]int32, 0, len(results))
			for _, result := range results {
				ids = append(ids, result.ID)
			}
			require.ElementsMatch(t, tc.want, ids)
		})
	}
}

func TestGeoIntersectsSphericalPolygonChords(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	polygon := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{
		bson.A{bson.A{0, 0}, bson.A{10, 0}, bson.A{10, 10}, bson.A{0, 10}, bson.A{0, 0}},
	}}}
	lines := []bson.A{
		{bson.A{0, 0}, bson.A{10, 10}},
		{bson.A{0, 0}, bson.A{10, 0}},
		{bson.A{0, 0}, bson.A{-10, -10}},
		{bson.A{-10, -10}, bson.A{10, 10}},
		{bson.A{0, 0}, bson.A{0, 10}},
		{bson.A{0, 10}, bson.A{10, 0}},
		{bson.A{0, 0}, bson.A{20, 20}},
		{bson.A{5, 0}, bson.A{5, 10}},
		{bson.A{0, 0}, bson.A{0, 0}, bson.A{10, 10}},
	}
	docs := make([]any, len(lines))
	for i, line := range lines {
		docs[i] = bson.D{{"_id", int32(i)}, {"location", bson.D{{"type", "LineString"}, {"coordinates", line}}}}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	cursor, err := collection.Find(ctx, bson.D{
		{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", polygon}}}}},
	})
	require.NoError(t, err)
	var results []struct {
		ID int32 `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &results))
	ids := make([]int32, 0, len(results))
	for _, result := range results {
		ids = append(ids, result.ID)
	}
	require.ElementsMatch(t, []int32{0, 1, 3, 5, 6, 7, 8}, ids)
}

func TestGeoWithinPlanarCenter(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, op := range []string{"$geoWithin", "$within"} {
		filter := bson.D{{"location", bson.D{{op, bson.D{{"$center", bson.A{bson.A{0, 0}, -1}}}}}}}
		var cmdErr mongo.CommandError
		require.ErrorAs(t, collection.FindOne(ctx, filter).Err(), &cmdErr)
		require.EqualValues(t, 2, cmdErr.Code)
	}

	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "inside"}, {"location", bson.A{1, 1}}},
		bson.D{{"_id", "edge"}, {"location", bson.A{3, 4}}},
		bson.D{{"_id", "outside"}, {"location", bson.A{4, 4}}},
		bson.D{{"_id", "several"}, {"location", bson.A{bson.A{30, 0}, bson.A{1, 2}}}},
		bson.D{{"_id", "missing"}},
	})
	require.NoError(t, err)

	filter := func(radius float64) bson.D {
		return bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$center", bson.A{bson.A{0, 0}, radius}}}}}}}
	}
	cursor, err := collection.Find(ctx, filter(5))
	require.NoError(t, err)
	var results []struct {
		ID string `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &results))
	var ids []string
	for _, result := range results {
		ids = append(ids, result.ID)
	}
	require.ElementsMatch(t, []string{"inside", "edge", "several"}, ids)
	_, err = collection.Find(ctx, filter(-1))
	require.Error(t, err)
}

func TestGeoWithinPlanarPolygon(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "inside"}, {"location", bson.A{2, 8}}},
		bson.D{{"_id", "cutout"}, {"location", bson.A{8, 8}}},
		bson.D{{"_id", "outside"}, {"location", bson.A{12, 1}}},
		bson.D{{"_id", "several"}, {"location", bson.A{bson.A{30, 0}, bson.A{8, 2}}}},
		bson.D{{"_id", "missing"}},
	})
	require.NoError(t, err)

	filter := func(vertices bson.A) bson.D {
		return bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$polygon", vertices}}}}}}
	}
	polygon := bson.A{bson.A{0, 0}, bson.A{10, 0}, bson.A{10, 5}, bson.A{5, 5}, bson.A{5, 10}, bson.A{0, 10}}
	cursor, err := collection.Find(ctx, filter(polygon))
	require.NoError(t, err)
	var results []struct {
		ID string `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &results))
	var ids []string
	for _, result := range results {
		ids = append(ids, result.ID)
	}
	require.ElementsMatch(t, []string{"inside", "several"}, ids)
	_, err = collection.Find(ctx, filter(polygon[:2]))
	require.Error(t, err)
}

func TestGeoWithinSphericalCenter(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "legacy"}, {"location", bson.A{-179, 0}}},
		bson.D{{"_id", "geojson"}, {"location", bson.D{{"type", "Point"}, {"coordinates", bson.A{178, 1}}}}},
		bson.D{{"_id", "outside"}, {"location", bson.A{-170, 0}}},
		bson.D{{"_id", "missing"}},
	})
	require.NoError(t, err)

	filter := func(radius float64) bson.D {
		return bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{179, 0}, radius}}}}}}}
	}
	cursor, err := collection.Find(ctx, filter(0.06))
	require.NoError(t, err)
	var results []struct {
		ID string `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &results))
	var ids []string
	for _, result := range results {
		ids = append(ids, result.ID)
	}
	require.ElementsMatch(t, []string{"legacy", "geojson"}, ids)
	_, err = collection.Find(ctx, filter(-1))
	require.Error(t, err)
}

func TestGeoWithinGeoJSONPolygon(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := func(x, y int) bson.D { return bson.D{{"type", "Point"}, {"coordinates", bson.A{x, y}}} }
	small := bson.A{bson.A{1, 1}, bson.A{2, 1}, bson.A{2, 2}, bson.A{1, 2}, bson.A{1, 1}}
	spansHole := bson.A{bson.A{2, 2}, bson.A{8, 2}, bson.A{8, 8}, bson.A{2, 8}, bson.A{2, 2}}
	secondSmall := bson.A{bson.A{21, 21}, bson.A{22, 21}, bson.A{22, 22}, bson.A{21, 22}, bson.A{21, 21}}
	geometryCollection := func(members ...any) bson.D {
		return bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A(members)}}
	}
	line := bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{1, 1}, bson.A{2, 8}}}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "geometry-collection"}, {"location", geometryCollection(point(1, 1), line)}},
		bson.D{{"_id", "collection-over-hole"}, {"location", geometryCollection(point(1, 1), point(5, 5))}},
		bson.D{{"_id", "empty-collection"}, {"location", geometryCollection()}},
		bson.D{{"_id", "nested-collection"}, {"location", geometryCollection(geometryCollection(point(1, 1)))}},
		bson.D{{"_id", "legacy-collection"}, {"location", geometryCollection(bson.A{1, 1})}},
		bson.D{{"_id", "inside"}, {"location", point(1, 1)}},
		bson.D{{"_id", "multipoint"}, {"location", bson.D{{"type", "MultiPoint"}, {"coordinates", bson.A{bson.A{1, 1}, bson.A{2, 2}}}}}},
		bson.D{{"_id", "mixed"}, {"location", bson.D{{"type", "MultiPoint"}, {"coordinates", bson.A{bson.A{1, 1}, bson.A{5, 5}}}}}},
		bson.D{{"_id", "point-array"}, {"location", bson.A{point(1, 1), point(5, 5)}}},
		bson.D{{"_id", "line"}, {"location", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{1, 1}, bson.A{2, 8}}}}}},
		bson.D{{"_id", "crossing"}, {"location", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{1, 5}, bson.A{9, 5}}}}}},
		bson.D{{"_id", "multiline"}, {"location", bson.D{{"type", "MultiLineString"}, {"coordinates", bson.A{
			bson.A{bson.A{1, 1}, bson.A{2, 8}}, bson.A{bson.A{21, 21}, bson.A{22, 22}},
		}}}}},
		bson.D{{"_id", "polygon"}, {"location", bson.D{{"type", "Polygon"}, {"coordinates", bson.A{small}}}}},
		bson.D{{"_id", "over-hole"}, {"location", bson.D{{"type", "Polygon"}, {"coordinates", bson.A{spansHole}}}}},
		bson.D{{"_id", "multipolygon"}, {"location", bson.D{{"type", "MultiPolygon"}, {"coordinates", bson.A{bson.A{small}, bson.A{secondSmall}}}}}},
		bson.D{{"_id", "hole"}, {"location", point(5, 5)}},
		bson.D{{"_id", "second"}, {"location", point(21, 21)}},
		bson.D{{"_id", "outside"}, {"location", point(15, 15)}},
	})
	require.NoError(t, err)

	outline := bson.A{bson.A{0, 0}, bson.A{10, 0}, bson.A{10, 10}, bson.A{0, 10}, bson.A{0, 0}}
	hole := bson.A{bson.A{3, 3}, bson.A{7, 3}, bson.A{7, 7}, bson.A{3, 7}, bson.A{3, 3}}
	second := bson.A{bson.A{20, 20}, bson.A{23, 20}, bson.A{23, 23}, bson.A{20, 23}, bson.A{20, 20}}
	filter := func(kind string, coordinates bson.A) bson.D {
		return bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$geometry", bson.D{
			{"type", kind}, {"coordinates", coordinates},
		}}}}}}}
	}
	find := func(query bson.D) []string {
		t.Helper()
		cursor, err := collection.Find(ctx, query)
		require.NoError(t, err)
		var results []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &results))
		var ids []string
		for _, result := range results {
			ids = append(ids, result.ID)
		}
		return ids
	}

	require.ElementsMatch(t, []string{"inside", "multipoint", "point-array", "geometry-collection", "line", "polygon"}, find(filter("Polygon", bson.A{outline, hole})))
	require.ElementsMatch(t, []string{"inside", "multipoint", "point-array", "geometry-collection", "line", "multiline", "polygon", "multipolygon", "second"}, find(filter("MultiPolygon", bson.A{bson.A{outline, hole}, bson.A{second}})))
	bowTie := bson.A{bson.A{0, 0}, bson.A{10, 10}, bson.A{0, 10}, bson.A{10, 0}, bson.A{0, 0}}
	repeatedVertex := bson.A{bson.A{0, 0}, bson.A{4, 0}, bson.A{2, 2}, bson.A{4, 4}, bson.A{0, 4}, bson.A{2, 2}, bson.A{0, 0}}
	nestedHole := bson.A{bson.A{4, 4}, bson.A{6, 4}, bson.A{6, 6}, bson.A{4, 6}, bson.A{4, 4}}
	crossingHole := bson.A{bson.A{5, 5}, bson.A{8, 5}, bson.A{8, 8}, bson.A{5, 8}, bson.A{5, 5}}
	for _, tc := range []struct {
		name  string
		rings bson.A
	}{
		{"unclosed", bson.A{outline[:4]}},
		{"self-crossing", bson.A{bowTie}},
		{"repeated vertex", bson.A{repeatedVertex}},
		{"crossing holes", bson.A{outline, hole, crossingHole}},
		{"nested holes", bson.A{outline, hole, nestedHole}},
		{"duplicate hole", bson.A{outline, hole, hole}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, filter("Polygon", tc.rings))
			require.Error(t, err)
		})
	}
}

func TestGeoWithinStrictWinding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	namedCRS := func(name string) bson.D {
		return bson.D{{"type", "name"}, {"properties", bson.D{{"name", name}}}}
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "small-side"}, {"location", bson.D{{"type", "Point"}, {"coordinates", bson.A{5, 5}}, {"crs", namedCRS("EPSG:4326")}}}},
		bson.D{{"_id", "large-side"}, {"location", bson.D{{"type", "Point"}, {"coordinates", bson.A{30, 30}}}}},
		bson.D{{"_id", "invalid-crs"}, {"location", bson.D{
			{"type", "Point"}, {"coordinates", bson.A{5, 5}}, {"crs", namedCRS("unknown")},
		}}},
	})
	require.NoError(t, err)

	// The clockwise ring bounds a small square on the right and its
	// complement on the left.
	ring := bson.A{bson.A{0, 0}, bson.A{0, 10}, bson.A{10, 10}, bson.A{10, 0}, bson.A{0, 0}}
	query := func(geometry bson.D) bson.D {
		return bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$geometry", geometry}}}}}}
	}
	defaultGeometry := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{ring}}}
	crs := namedCRS("urn:x-mongodb:crs:strictwinding:EPSG:4326")
	withCRS := func(name bson.D) bson.D {
		return append(append(bson.D{}, defaultGeometry...), bson.E{Key: "crs", Value: name})
	}
	for _, tc := range []struct {
		geometry bson.D
		id       string
	}{
		{defaultGeometry, "small-side"},
		{withCRS(namedCRS("EPSG:4326")), "small-side"},
		{withCRS(namedCRS("urn:ogc:def:crs:OGC:1.3:CRS84")), "small-side"},
		{withCRS(crs), "large-side"},
	} {
		cursor, err := collection.Find(ctx, query(tc.geometry))
		require.NoError(t, err)
		var matches []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &matches))
		require.Len(t, matches, 1)
		require.Equal(t, tc.id, matches[0].ID)
	}

	_, err = collection.Find(ctx, query(withCRS(namedCRS("unknown"))))
	require.Error(t, err)

	_, err = collection.Find(ctx, query(bson.D{
		{"type", "MultiPolygon"}, {"coordinates", bson.A{bson.A{ring}}}, {"crs", crs},
	}))
	require.Error(t, err)
}

func TestCollModIndexExpiration(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite, native PostgreSQL, MySQL, shared SQL, or MongoDB")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{TTLCleanupInterval: 100 * time.Millisecond},
	})
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	key := bson.D{{Key: "expires", Value: 1}}
	_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
	require.NoError(t, err)
	expired := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	_, err = coll.InsertOne(ctx, bson.M{"expires": expired})
	require.NoError(t, err)
	var live int64
	if setup.IsPostgreSQL(t) || setup.IsMySQL(t) {
		// Make the date interval selective enough for PostgreSQL to use the B-tree.
		docs := make([]any, 768)
		for i := range docs {
			docs[i] = bson.M{"expires": i, "padding": "retain enough rows to exercise native index scans"}
		}
		_, err := coll.InsertMany(ctx, docs)
		require.NoError(t, err)
		live = int64(len(docs))
	}

	index := "expires_1"
	ops := func() int64 {
		t.Helper()
		cur, err := coll.Aggregate(ctx, bson.A{
			bson.M{"$indexStats": bson.M{}},
			bson.M{"$match": bson.M{"name": index}},
		})
		require.NoError(t, err)
		var entries []struct {
			Accesses struct{ Ops int64 }
		}
		require.NoError(t, cur.All(ctx, &entries))
		require.Len(t, entries, 1)
		return entries[0].Accesses.Ops
	}
	read := func() {
		t.Helper()
		if setup.IsPostgreSQL(t) {
			cur, err := coll.Find(ctx, bson.M{}, options.Find().SetHint(index).
				SetMin(bson.D{{"expires", expired}}).SetMax(bson.D{{"expires", expired.Add(time.Second)}}))
			require.NoError(t, err)
			var docs []bson.M
			require.NoError(t, cur.All(ctx, &docs))
			require.Len(t, docs, 1)
			require.Eventually(t, func() bool { return ops() > 0 }, 5*time.Second, 100*time.Millisecond)
		} else if setup.IsMySQL(t) {
			require.NoError(t, coll.FindOne(ctx, bson.M{"expires": expired}, options.FindOne().SetHint(index)).Err())
			require.Positive(t, ops())
		} else {
			require.NoError(t, coll.FindOne(ctx, bson.M{}, options.FindOne().SetHint(index)).Err())
			require.EqualValues(t, 1, ops())
		}
	}
	modify := func(selector bson.E, seconds int32) (bson.M, error) {
		cmd := bson.D{{Key: "collMod", Value: coll.Name()}, {Key: "index", Value: bson.D{
			selector, {Key: "expireAfterSeconds", Value: seconds},
		}}}
		var reply bson.M
		err := db.RunCommand(ctx, cmd).Decode(&reply)
		return reply, err
	}
	var stream *mongo.ChangeStream
	if setup.IsSQLite(t) || setup.IsPostgreSQL(t) {
		stream, err = coll.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true))
		require.NoError(t, err)
		defer stream.Close(ctx)
	}
	read()
	reply, err := modify(bson.E{Key: "name", Value: index}, 7200)
	require.NoError(t, err)
	require.NotContains(t, reply, "expireAfterSeconds_old")
	require.EqualValues(t, 7200, reply["expireAfterSeconds_new"])
	require.Zero(t, ops())
	if stream != nil {
		require.True(t, stream.Next(ctx), "%v", stream.Err())
		var event struct {
			OperationType        string `bson:"operationType"`
			OperationDescription struct {
				Index struct {
					Name               string
					ExpireAfterSeconds int32 `bson:"expireAfterSeconds"`
				}
			} `bson:"operationDescription"`
		}
		require.NoError(t, stream.Decode(&event))
		require.Equal(t, "modify", event.OperationType)
		require.Equal(t, index, event.OperationDescription.Index.Name)
		require.EqualValues(t, 7200, event.OperationDescription.Index.ExpireAfterSeconds)
	}

	read()
	reply, err = modify(bson.E{Key: "keyPattern", Value: key}, 7200)
	require.NoError(t, err)
	require.EqualValues(t, 7200, reply["expireAfterSeconds_old"])
	require.EqualValues(t, 7200, reply["expireAfterSeconds_new"])
	require.Zero(t, ops())
	read()

	before := ops()
	for _, name := range []string{"missing", "_id_"} {
		_, err := modify(bson.E{Key: "name", Value: name}, 1)
		require.Error(t, err)
	}
	require.Equal(t, before, ops())

	reply, err = modify(bson.E{Key: "keyPattern", Value: key}, 0)
	require.NoError(t, err)
	require.EqualValues(t, 7200, reply["expireAfterSeconds_old"])
	require.EqualValues(t, 0, reply["expireAfterSeconds_new"])
	require.Zero(t, ops())

	cur, err := coll.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cur.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	for _, spec := range indexes {
		if spec["name"] == index {
			require.EqualValues(t, 0, spec["expireAfterSeconds"])
		}
	}
	if setup.IsSQLite(t) || setup.IsPostgreSQL(t) || setup.IsMySQL(t) || setup.IsSQLStore(t) {
		require.Eventually(t, func() bool {
			n, err := coll.EstimatedDocumentCount(ctx)
			return err == nil && n == live
		}, 5*time.Second, 100*time.Millisecond)
		if !setup.IsMySQL(t) {
			require.Zero(t, ops())
		}
	}
}

func TestTimeSeriesRejectsIndexExpirationChange(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("time-series partial TTL requires SQLite or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	opts := bson.D{{"timeField", "t"}, {"metaField", "sensor"}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", coll.Name()}, {"timeseries", opts}}).Err())
	const name = "short_policy"
	_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"t", 1}},
		Options: options.Index().SetName(name).
			SetPartialFilterExpression(bson.D{{"sensor.policy", "short"}}).SetExpireAfterSeconds(86400),
	})
	require.NoError(t, err)

	err = db.RunCommand(ctx, bson.D{
		{"collMod", coll.Name()},
		{"index", bson.D{{"name", name}, {"expireAfterSeconds", 60}}},
	}).Err()
	var commandError mongo.CommandError
	require.ErrorAs(t, err, &commandError)
	require.EqualValues(t, 72, commandError.Code)
	require.Contains(t, commandError.Message, "top-level 'expireAfterSeconds'")
}

func TestIndexTTLMultikey(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite, native PostgreSQL, MySQL, shared SQL storage, or MongoDB")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{TTLCleanupInterval: 100 * time.Millisecond},
	})
	ctx, coll := s.Ctx, s.Collection
	old, future := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": "array", "ttl": bson.A{future, "ignored", old}, "policy": "<short>"},
		bson.M{"_id": "dotted", "items": bson.A{bson.M{}, bson.M{"when": old}}, "policy": "<short>"},
		bson.M{"_id": "dottedArray", "items": bson.A{bson.M{"when": bson.A{future, old}}}, "policy": "<short>"},
		bson.M{"_id": "position", "slots": bson.A{old, future}, "policy": "<short>"},
		bson.M{"_id": "outsideFilter", "ttl": bson.A{old}, "policy": "long"},
		bson.M{"_id": "future", "ttl": bson.A{future, 0, nil}, "policy": "<short>"},
		bson.M{"_id": "nestedArray", "ttl": bson.A{bson.A{old}}, "policy": "<short>"},
		bson.M{"_id": "empty", "ttl": bson.A{}, "policy": "<short>"},
		bson.M{"_id": "wrongPosition", "slots": bson.A{future, old}, "policy": "<short>"},
	})
	require.NoError(t, err)
	for _, field := range []string{"ttl", "items.when", "slots.0"} {
		_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys:    bson.D{{field, 1}},
			Options: options.Index().SetExpireAfterSeconds(7200).SetPartialFilterExpression(bson.M{"policy": "<short>"}),
		})
		require.NoError(t, err)
		var reply bson.M
		err = coll.Database().RunCommand(ctx, bson.D{
			{"collMod", coll.Name()},
			{"index", bson.D{{"keyPattern", bson.D{{field, 1}}}, {"expireAfterSeconds", 0}}},
		}).Decode(&reply)
		require.NoError(t, err)
		require.EqualValues(t, 7200, reply["expireAfterSeconds_old"])
		require.EqualValues(t, 0, reply["expireAfterSeconds_new"])
	}

	want := []string{"outsideFilter", "future", "nestedArray", "empty", "wrongPosition"}
	timeout := 5 * time.Second
	if setup.IsMongoDB(t) {
		timeout = 75 * time.Second
	}
	require.Eventually(t, func() bool {
		n, err := coll.CountDocuments(ctx, bson.M{})
		return err == nil && n <= int64(len(want))
	}, timeout, 100*time.Millisecond)
	cur, err := coll.Find(ctx, bson.M{})
	require.NoError(t, err)
	var records []struct {
		ID string `bson:"_id"`
	}
	require.NoError(t, cur.All(ctx, &records))
	ids := make([]string, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.ID)
	}
	require.ElementsMatch(t, want, ids)
}

func TestGeoWithinPolygonVertexForms(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "inside"}, {"location", bson.A{1, 1}}},
		bson.D{{"_id", "edge"}, {"location", bson.A{1, 0}}},
		bson.D{{"_id", "corner"}, {"location", bson.A{0, 0}}},
		bson.D{{"_id", "outside"}, {"location", bson.A{3, 3}}},
	})
	require.NoError(t, err)
	for _, test := range []struct {
		name     string
		vertices any
		ids      []string
	}{
		{"extra", bson.A{bson.A{0, 0, "ignored"}, bson.A{2, 0}, bson.A{2, 2}, bson.A{0, 2}}, nil},
		{"object", bson.A{bson.D{{"x", 0}, {"y", 0}}, bson.A{2, 0}, bson.A{2, 2}, bson.A{0, 2}}, []string{"inside", "edge", "corner"}},
		{"objectList", bson.D{{"a", bson.A{0, 0}}, {"b", bson.A{2, 0}}, {"c", bson.A{2, 2}}, {"d", bson.A{0, 2}}}, []string{"inside", "edge", "corner"}},
		{"repeated", bson.A{bson.A{0, 0}, bson.A{2, 0}, bson.A{2, 0}, bson.A{2, 2}, bson.A{0, 2}, bson.A{0, 0}}, []string{"inside", "edge", "corner"}},
		{"line", bson.A{bson.A{0, 0}, bson.A{1, 0}, bson.A{2, 0}}, []string{"edge", "corner"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			filter := bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$polygon", test.vertices}}}}}}
			cursor, err := collection.Find(ctx, filter)
			if test.ids == nil {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 2, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, test.ids, ids)
		})
	}
}

func TestGeoWithinNamedShapeArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{1, 0}}})
	require.NoError(t, err)
	for _, shape := range []string{"$box", "$center", "$centerSphere"} {
		t.Run(shape, func(t *testing.T) {
			var endpoint any = 2
			if shape == "$box" {
				endpoint = bson.A{2, 2}
			}
			for i, arguments := range []any{
				bson.D{{"first", bson.A{0, 0}}, {"second", endpoint}},
				bson.D{{"first", bson.A{0, 0}}, {"second", endpoint}, {"extra", "ignored"}},
				bson.A{bson.A{0, 0}, endpoint, "ignored"},
			} {
				filter := bson.D{{"location", bson.D{{"$geoWithin", bson.D{{shape, arguments}}}}}}
				count, err := collection.CountDocuments(ctx, filter)
				if i == 0 || shape == "$box" {
					require.NoError(t, err)
					require.EqualValues(t, 1, count)
				} else {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.EqualValues(t, 2, commandErr.Code)
				}
			}
		})
	}
}

func TestGeoWithinSphericalCircleGeometryTypes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	line := bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{-1, 0}, bson.A{1, 0}}}}
	polygon := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{bson.A{bson.A{-1, -1}, bson.A{1, -1}, bson.A{0, 1}, bson.A{-1, -1}}}}}
	for _, test := range []struct {
		id    string
		value any
	}{
		{"point", point},
		{"line", line},
		{"polygon", polygon},
		{"collection", bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A{point, line, polygon}}}},
		{"multiPoint", bson.D{{"type", "MultiPoint"}, {"coordinates", bson.A{bson.A{0, 0}, bson.A{1, 0}}}}},
		{"crossing", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{0, 0}, bson.A{100, 0}}}}},
		{"antimeridianLine", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{160, 0}, bson.A{-160, 0}}}}},
		{"antimeridianPolygon", bson.D{{"type", "Polygon"}, {"coordinates", bson.A{bson.A{bson.A{160, -15}, bson.A{-160, -15}, bson.A{180, 30}, bson.A{160, -15}}}}}},
	} {
		_, err := collection.InsertOne(ctx, bson.D{{"_id", test.id}, {"location", test.value}})
		require.NoError(t, err)
	}
	nearby := []string{"point", "line", "polygon", "collection", "multiPoint"}
	for _, test := range []struct {
		radius float64
		ids    []string
	}{
		{0.1, nearby},
		{170 * math.Pi / 180, append(append([]string{}, nearby...), "crossing")},
		{4, append(append([]string{}, nearby...), "crossing", "antimeridianLine", "antimeridianPolygon")},
	} {
		filter := bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, test.radius}}}}}}}
		cursor, err := collection.Find(ctx, filter)
		require.NoError(t, err)
		var rows []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []string
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		require.ElementsMatch(t, test.ids, ids, "radius %v", test.radius)
	}
}

func TestGeoJSONCoordinateContainers(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{0, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	object := bson.D{{"x", 0}, {"y", 0}}
	ring := bson.A{object, bson.A{2, 0}, bson.A{0, 2}, object}
	for _, test := range []struct {
		kind   string
		coords any
	}{
		{"Point", object},
		{"LineString", bson.A{object, bson.A{2, 0}}},
		{"Polygon", bson.A{ring}},
		{"MultiPoint", bson.A{object, bson.A{2, 0}}},
		{"MultiLineString", bson.A{bson.A{object, bson.A{2, 0}}}},
		{"MultiPolygon", bson.A{bson.A{ring}}},
	} {
		t.Run(test.kind, func(t *testing.T) {
			geometry := bson.D{{"type", test.kind}, {"coordinates", test.coords}}
			_, err := collection.InsertOne(ctx, bson.D{{"location", geometry}})
			if test.kind == "Point" {
				require.NoError(t, err)
			} else {
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(16755), "%v", err)
			}
			filter := bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", geometry}}}}}}
			count, err := collection.CountDocuments(ctx, filter)
			if test.kind == "Point" {
				require.NoError(t, err)
				require.EqualValues(t, 2, count)
			} else {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 2, commandErr.Code)
			}
			if test.kind == "Polygon" || test.kind == "MultiPolygon" {
				filter[0].Value = bson.D{{"$geoWithin", bson.D{{"$geometry", geometry}}}}
				_, err = collection.CountDocuments(ctx, filter)
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 2, commandErr.Code)
			}
		})
	}
}

func TestGeoJSONEmptyGeometries(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{0, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)

	for _, kind := range []string{"Point", "LineString", "Polygon", "MultiPoint", "MultiLineString", "MultiPolygon", "GeometryCollection"} {
		t.Run(kind, func(t *testing.T) {
			field := "coordinates"
			if kind == "GeometryCollection" {
				field = "geometries"
			}
			geometry := bson.D{{"type", kind}, {field, bson.A{}}}
			_, err := collection.InsertOne(ctx, bson.D{{"location", geometry}})
			var serverErr mongo.ServerError
			require.ErrorAs(t, err, &serverErr)
			require.True(t, serverErr.HasErrorCode(16755), "%v", err)
			filter := bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", geometry}}}}}}
			_, err = collection.CountDocuments(ctx, filter)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 2, commandErr.Code)
		})
	}
}

func TestGeoIntersectsCollectionCRS(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	crs := bson.D{{"type", "name"}, {"properties", bson.D{{"name", "unknown"}}}}
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{1, 2}}}
	group := func(member bson.D) bson.D {
		return bson.D{{"type", "GeometryCollection"}, {"crs", crs}, {"geometries", bson.A{member}}}
	}
	bad := group(append(point, bson.E{Key: "crs", Value: crs}))
	_, err := collection.InsertMany(ctx, []any{bson.D{{"location", group(point)}}, bson.D{{"location", bad}}, bson.D{{"location", bson.A{1, 2}}}})
	require.NoError(t, err)
	count := func(geometry bson.D) (int64, error) {
		return collection.CountDocuments(ctx, bson.D{{"location", bson.D{{"$geoIntersects", bson.D{{"$geometry", geometry}}}}}})
	}
	for _, geometry := range []bson.D{point, group(point)} {
		n, err := count(geometry)
		require.NoError(t, err)
		require.EqualValues(t, 2, n)
	}
	for _, geometry := range []bson.D{bad, group(group(point))} {
		_, err := count(geometry)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 2, commandErr.Code)
	}
}

func TestCollModIndexOptions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native change streams")
	}
	ctx, c := setup.Setup(t)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	db := c.Database()
	requireChangeStreamTopology(t, ctx, db)
	name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"expires", 1}}, Options: options.Index().SetExpireAfterSeconds(120)})
	require.NoError(t, err)
	stream, err := c.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true))
	require.NoError(t, err)
	defer stream.Close(ctx)
	modify := func(index, level string, seconds int32, enabled bool) (bson.M, error) {
		var result bson.M
		err := db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": index, "expireAfterSeconds": seconds}},
			{"validator", bson.M{"qty": bson.M{"$gt": 0}}}, {"validationLevel", level}, {"changeStreamPreAndPostImages", bson.M{"enabled": enabled}}}).Decode(&result)
		return result, err
	}
	_, err = modify("missing", "strict", 30, true)
	require.Error(t, err)
	_, err = modify(name, "invalid", 30, true)
	require.Error(t, err)
	reply, err := modify(name, "strict", 60, true)
	require.NoError(t, err)
	require.EqualValues(t, 120, reply["expireAfterSeconds_old"])
	require.EqualValues(t, 60, reply["expireAfterSeconds_new"])
	require.True(t, stream.Next(ctx), "%v", stream.Err())
	var event bson.M
	require.NoError(t, stream.Decode(&event))
	require.Equal(t, "modify", event["operationType"])
	d := event["operationDescription"].(bson.M)
	require.Equal(t, name, d["index"].(bson.M)["name"])
	require.EqualValues(t, 60, d["index"].(bson.M)["expireAfterSeconds"])
	require.Equal(t, "strict", d["validationLevel"])
	require.Equal(t, bson.M{"enabled": true}, d["changeStreamPreAndPostImages"])
	require.Equal(t, bson.M{"expireAfterSeconds": int64(120)}, event["stateBeforeChange"].(bson.M)["indexOptions"])
	before := event["stateBeforeChange"].(bson.M)["collectionOptions"].(bson.M)
	require.NotContains(t, before, "validator")
	require.NotContains(t, before, "changeStreamPreAndPostImages")
	_, err = c.InsertOne(ctx, bson.M{"qty": 0})
	var rejected mongo.ServerError
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.HasErrorCode(121))
	reply, err = modify(name, "off", 90, false)
	require.NoError(t, err)
	require.EqualValues(t, 60, reply["expireAfterSeconds_old"])
	_, err = c.InsertOne(ctx, bson.M{"qty": 0})
	require.NoError(t, err)
}

func TestCollModIndexValidation(t *testing.T) {
	ctx, c := setup.Setup(t)
	key := bson.D{{"expires", 1}}
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
	require.NoError(t, err)
	cmd := bson.D{{"collMod", c.Name()}, {"index", bson.M{"keyPattern": key, "expireAfterSeconds": 90}}, {"validator", bson.M{"qty": bson.M{"$gt": 0}}}}
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		// A backend without image journals must reject all parts together.
		require.Error(t, c.Database().RunCommand(ctx, append(cmd, bson.E{Key: "changeStreamPreAndPostImages", Value: bson.M{"enabled": true}})).Err())
		_, err = c.InsertOne(ctx, bson.M{"qty": 0})
		require.NoError(t, err)
	}
	var reply bson.M
	err = c.Database().RunCommand(ctx, cmd).Decode(&reply)
	require.NoError(t, err)
	require.NotContains(t, reply, "expireAfterSeconds_old")
	require.EqualValues(t, 90, reply["expireAfterSeconds_new"])
	// A failed index lookup must leave the existing validator active.
	require.Error(t, c.Database().RunCommand(ctx, bson.D{
		{"collMod", c.Name()}, {"index", bson.M{"name": "missing", "expireAfterSeconds": 45}}, {"validationLevel", "off"},
	}).Err())
	_, err = c.InsertOne(ctx, bson.M{"qty": 0})
	var rejected mongo.ServerError
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.HasErrorCode(121))
}
