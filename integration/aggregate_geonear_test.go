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
	"math"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateGeoNear(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := func(x, y float64) bson.M {
		return bson.M{"type": "Point", "coordinates": bson.A{x, y}}
	}

	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "origin", "place": bson.M{"point": point(179, 0)}, "flat": bson.A{0, 0}, "allowed": false},
		bson.M{"_id": "across", "place": bson.M{"point": point(-179, 0)}, "flat": bson.A{3, 4}, "allowed": true},
		bson.M{"_id": "multiple", "place": bson.A{bson.M{"point": point(171, 0)}, bson.M{"point": point(176, 0)}}, "flat": bson.A{6, 8}, "allowed": true},
		bson.M{"_id": "multipoint", "place": bson.M{"point": bson.M{"type": "MultiPoint", "coordinates": bson.A{bson.A{175, 0}, bson.A{140, 0}}}}},
		bson.M{"_id": "missing", "place": bson.M{"point": nil}},
	})
	require.NoError(t, err)

	pipeline := func(spec bson.M) []bson.M {
		return []bson.M{{"$geoNear": spec}}
	}
	spec := func() bson.M {
		return bson.M{"near": point(179, 0), "distanceField": "distance.value", "includeLocs": "distance.point"}
	}
	_, err = collection.Aggregate(ctx, pipeline(spec()))
	var cmdErr mongo.CommandError
	require.ErrorAs(t, err, &cmdErr)
	require.EqualValues(t, 27, cmdErr.Code)

	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"place.point", "2dsphere"}}})
	require.NoError(t, err)
	read := func(t *testing.T, stages []bson.M) []bson.M {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, stages, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	t.Run("distance order across the antimeridian and multiple points", func(t *testing.T) {
		rows := read(t, pipeline(spec()))
		require.Len(t, rows, 4)
		require.Equal(t, "origin", rows[0]["_id"])
		require.Equal(t, "across", rows[1]["_id"])
		require.Equal(t, "multiple", rows[2]["_id"])
		require.Equal(t, "multipoint", rows[3]["_id"])
		dist := rows[1]["distance"].(bson.M)
		require.InDelta(t, 6_378_100*2*math.Pi/180, dist["value"], 0.001)
		require.Equal(t, point(176, 0), rows[2]["distance"].(bson.M)["point"])
	})
	t.Run("query and bounds precede scaling", func(t *testing.T) {
		request := spec()
		request["query"] = bson.M{"allowed": true}
		request["minDistance"] = 300_000
		request["maxDistance"] = 350_000
		request["distanceMultiplier"] = 0.001
		rows := read(t, pipeline(request))
		require.Len(t, rows, 1)
		require.Equal(t, "multiple", rows[0]["_id"])
		require.InDelta(t, 6_378.1*3*math.Pi/180, rows[0]["distance"].(bson.M)["value"], 0.001)
	})
	t.Run("legacy spherical distances use radians", func(t *testing.T) {
		request := spec()
		request["near"] = bson.A{179, 0}
		request["key"] = "place.point"
		request["spherical"] = true
		rows := read(t, pipeline(request))
		require.InDelta(t, 2*math.Pi/180, rows[1]["distance"].(bson.M)["value"], 0.000001)
	})
	t.Run("planar index round trips and returns coordinate distances", func(t *testing.T) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"flat", "2d"}}})
		require.NoError(t, err)
		indexes, err := collection.Indexes().ListSpecifications(ctx)
		require.NoError(t, err)
		var found bool
		for _, index := range indexes {
			if index.Name == "flat_2d" {
				require.Equal(t, "2d", index.KeysDocument.Lookup("flat").StringValue())
				found = true
			}
		}
		require.True(t, found)
		request := spec()
		request["near"] = bson.A{0, 0}
		request["key"] = "flat"
		request["minDistance"] = 3
		rows := read(t, append(pipeline(request), bson.M{"$limit": 1}))
		require.Len(t, rows, 1)
		require.Equal(t, "across", rows[0]["_id"])
		require.Equal(t, float64(5), rows[0]["distance"].(bson.M)["value"])
	})
	t.Run("invalid specifications and index selection", func(t *testing.T) {
		_, err := collection.Indexes().DropOne(ctx, "flat_2d")
		require.NoError(t, err)
		_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"otherPoint", "2dsphere"}}})
		require.NoError(t, err)
		_, err = collection.Aggregate(ctx, pipeline(spec()))
		require.ErrorContains(t, err, "specify its field using key")

		request := spec()
		request["key"] = "place.point"
		_, err = collection.Aggregate(ctx, append([]bson.M{{"$match": bson.M{}}}, pipeline(request)...))
		require.ErrorContains(t, err, "first stage")
		request["near"] = point(200, 0)
		_, err = collection.Aggregate(ctx, pipeline(request))
		require.ErrorContains(t, err, "Longitude and latitude")
	})
}

func TestAggregateGeoNearGeometries(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	pos := func(x, y float64) bson.A { return bson.A{x, y} }
	geometry := func(kind string, coordinates bson.A) bson.M {
		return bson.M{"type": kind, "coordinates": coordinates}
	}
	line := bson.A{pos(179, 0), pos(-179, 0)}
	farLine := bson.A{pos(20, 0), pos(30, 0)}
	ring := bson.A{pos(-2, -2), pos(2, -2), pos(2, 2), pos(-2, 2), pos(-2, -2)}
	hole := bson.A{pos(-1, -1), pos(-1, 1), pos(1, 1), pos(1, -1), pos(-1, -1)}
	farRing := bson.A{pos(20, 20), pos(22, 20), pos(22, 22), pos(20, 22), pos(20, 20)}
	collectionGeometry := bson.M{"type": "GeometryCollection", "geometries": bson.A{
		geometry("Point", pos(40, 0)), geometry("LineString", line),
	}}
	fixtures := map[string]bson.M{
		"line":              geometry("LineString", line),
		"multiline":         geometry("MultiLineString", bson.A{farLine, line}),
		"polygon":           geometry("Polygon", bson.A{ring}),
		"polygon-with-hole": geometry("Polygon", bson.A{ring, hole}),
		"multipolygon":      geometry("MultiPolygon", bson.A{bson.A{farRing}, bson.A{ring}}),
		"collection":        collectionGeometry,
	}
	var docs []any
	for name, shape := range fixtures {
		docs = append(docs, bson.M{"_id": name, "shape": shape})
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"shape", "2dsphere"}}})
	require.NoError(t, err)

	for _, test := range []struct {
		id       string
		lon, lat float64
		degrees  float64
	}{
		{"line", 180, 1, 1},
		{"line", 178, 0, 1},
		{"multiline", 180, 1, 1},
		{"polygon", 3, 0, 1},
		{"polygon", 0, 0, 0},
		{"polygon-with-hole", 0, 0, 1},
		{"multipolygon", 3, 0, 1},
		{"collection", 180, 1, 1},
	} {
		cursor, err := collection.Aggregate(ctx, []bson.M{{"$geoNear": bson.M{
			"near": geometry("Point", pos(test.lon, test.lat)), "key": "shape",
			"distanceField": "distance", "includeLocs": "matched",
			"query": bson.M{"_id": test.id},
		}}})
		require.NoError(t, err, test.id)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows), test.id)
		require.Len(t, rows, 1, test.id)
		require.InDelta(t, 6_378_100*test.degrees*math.Pi/180, rows[0]["distance"], 0.001, "%s from (%g,%g)", test.id, test.lon, test.lat)
		require.Equal(t, fixtures[test.id], rows[0]["matched"], test.id)
	}
}

func TestAggregateGeoNearLet(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := func(x float64) bson.M {
		return bson.M{"type": "Point", "coordinates": bson.A{x, 0}}
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "origin", "point": point(0)},
		bson.M{"_id": "near", "point": point(1)},
		bson.M{"_id": "far", "point": point(3)},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
	require.NoError(t, err)

	near := bson.M{"$geoNear": bson.M{
		"near": "$$settings.origin", "distanceField": "distance", "key": "point",
		"minDistance": "$$minimum", "maxDistance": bson.M{"$multiply": bson.A{"$$radius", 2}},
		"query": bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", "$$selected"}}},
	}}
	bindings := bson.D{
		{"settings", bson.M{"origin": point(0)}},
		{"minimum", 100_000},
		{"baseRadius", 170_000},
		{"selected", "near"},
		{"radius", bson.M{"$let": bson.M{
			"vars": bson.M{"offset": 30_000},
			"in":   bson.M{"$add": bson.A{"$$baseRadius", "$$offset"}},
		}}},
	}
	check := func(pipeline []bson.M, vars any) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline, options.Aggregate().SetLet(vars))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.Equal(t, "near", rows[0]["_id"])
		require.InDelta(t, 6_378_100*math.Pi/180, rows[0]["distance"], 0.001)
	}

	check([]bson.M{near}, bindings)
	check([]bson.M{
		{"$match": bson.M{"_id": "absent"}},
		{"$unionWith": bson.M{"coll": collection.Name(), "pipeline": bson.A{near}}},
	}, bindings)

	legacy := bson.M{"$geoNear": bson.M{
		"near": "$$origin", "distanceField": "distance", "key": "point",
		"minDistance": 0.01, "maxDistance": 0.03, "distanceMultiplier": 6_378_100, "spherical": true,
	}}
	check([]bson.M{legacy}, bson.M{"origin": bson.M{"$literal": bson.A{0, 0}}})

	for _, variables := range []any{
		bson.M{"settings": "$point", "radius": 120_000},
		bson.M{"settings": bson.M{"origin": point(0)}, "radius": "$$undefined"},
		bson.M{"settings": bson.M{"origin": point(0)}, "radius": "wrong", "minimum": 0},
		bson.M{"InvalidName": 42},
	} {
		_, err := collection.Aggregate(ctx, []bson.M{near}, options.Aggregate().SetLet(variables))
		require.Error(t, err)
	}
}

func TestAggregateGeoNearPartialIndex(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := func(x int) bson.M {
		return bson.M{"type": "Point", "coordinates": bson.A{x, 0}}
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "excluded", "point": point(0), "active": true, "rating": 2},
		bson.M{"_id": "first", "point": point(1), "active": true, "rating": 6},
		bson.M{"_id": "second", "point": point(2), "active": true, "rating": 8},
		bson.M{"_id": "inactive", "point": point(3), "active": false, "rating": 7},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"point", "2dsphere"}},
		Options: options.Index().SetName("partial_point").SetPartialFilterExpression(
			bson.M{"active": true, "rating": bson.M{"$gte": 5}},
		),
	})
	require.NoError(t, err)
	pipeline := func(query bson.M) []bson.M {
		spec := bson.M{"near": point(0), "key": "point", "distanceField": "distance"}
		if query != nil {
			spec["query"] = query
		}
		return []bson.M{{"$geoNear": spec}}
	}
	read := func(query bson.M) []string {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline(query))
		require.NoError(t, err)
		var rows []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		ids := make([]string, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		return ids
	}

	require.Equal(t, []string{"first", "second"}, read(bson.M{"active": true, "rating": bson.M{"$gt": 5}}))
	require.Equal(t, []string{"first"}, read(bson.M{"$and": bson.A{bson.M{"active": bson.M{"$eq": true}}, bson.M{"rating": 6}}}))
	require.Equal(t, []string{"first", "second"}, read(bson.M{"$or": bson.A{
		bson.M{"active": true, "rating": 6}, bson.M{"active": true, "rating": 8},
	}}))
	for _, query := range []bson.M{
		nil,
		{"active": true},
		{"active": true, "rating": bson.M{"$gte": 2}},
		{"$or": bson.A{bson.M{"active": true, "rating": 6}, bson.M{"active": false, "rating": 7}}},
	} {
		_, err := collection.Aggregate(ctx, pipeline(query))
		require.Error(t, err)
	}

	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"point", "2dsphere"}, {"rating", 1}},
		Options: options.Index().SetName("full_point"),
	})
	require.NoError(t, err)
	require.Equal(t, []string{"excluded", "first", "second", "inactive"}, read(nil))
	require.Equal(t, []string{"first"}, read(bson.M{"active": true, "rating": 6}))
}

func TestAggregateGeoNearPlanarOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "origin", "point": bson.A{0, 0}},
		bson.M{"_id": "far", "point": bson.D{{"x", 300}, {"y", 400}}},
		bson.M{"_id": "edge", "point": bson.A{-600, 600}},
	})
	require.NoError(t, err)
	create := func(opts *options.IndexOptions) error {
		t.Helper()
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"point", "2d"}}, Options: opts.SetName("planar"),
		})
		return err
	}
	require.Error(t, create(options.Index().SetMin(-10).SetMax(10)), "reject pre-existing coordinates outside the bounds")
	opts := func(bits int32) *options.IndexOptions {
		return options.Index().SetMin(-600).SetMax(600).SetBits(bits)
	}
	require.Error(t, create(opts(33)))
	require.Error(t, create(opts(16).SetMin(600)))
	require.NoError(t, create(opts(16)))
	require.NoError(t, create(opts(16)))

	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	var planar bson.M
	for _, index := range indexes {
		if index["name"] == "planar" {
			planar = index
		}
	}
	require.NotNil(t, planar)
	require.EqualValues(t, 16, planar["bits"])
	require.EqualValues(t, -600, planar["min"])
	require.EqualValues(t, 600, planar["max"])

	search := func(x, y int) (*mongo.Cursor, error) {
		t.Helper()
		return collection.Aggregate(ctx, []bson.M{{"$geoNear": bson.M{
			"key": "point", "near": bson.A{x, y}, "distanceField": "distance",
		}}})
	}
	results, err := search(0, 0)
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, results.All(ctx, &rows))
	require.Len(t, rows, 3)
	require.Equal(t, "far", rows[1]["_id"])
	require.Equal(t, float64(500), rows[1]["distance"])
	_, err = search(601, 0)
	require.Error(t, err, "reject a query origin outside the configured bounds")
}

func TestPlanarIndexWriteValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"point", "2d"}},
		Options: options.Index().SetMin(-10).SetMax(10).
			SetPartialFilterExpression(bson.M{"active": true}),
	})
	require.NoError(t, err)

	indexed := func(id string, x int) bson.M {
		return bson.M{"_id": id, "active": true, "point": bson.A{x, 0}}
	}
	for _, ordered := range []bool{true, false} {
		suffix := "unordered"
		if ordered {
			suffix = "ordered"
		}
		_, err := collection.InsertMany(ctx, []any{
			indexed("before-"+suffix, -10),
			indexed("invalid-"+suffix, 11),
			indexed("after-"+suffix, 10),
		}, options.InsertMany().SetOrdered(ordered))
		var bulkError mongo.BulkWriteException
		require.ErrorAs(t, err, &bulkError)
		require.Len(t, bulkError.WriteErrors, 1)
		require.Equal(t, 1, bulkError.WriteErrors[0].Index)
		found, err := collection.CountDocuments(ctx, bson.M{"_id": bson.M{"$in": bson.A{
			"before-" + suffix, "invalid-" + suffix, "after-" + suffix,
		}}})
		require.NoError(t, err)
		if ordered {
			require.EqualValues(t, 1, found)
		} else {
			require.EqualValues(t, 2, found)
		}
	}

	original := bson.M{"_id": "unchanged"}
	_, err = collection.InsertOne(ctx, indexed("unchanged", 0))
	require.NoError(t, err)
	invalid := bson.M{"$set": bson.M{"point": bson.A{0, -11}}}
	_, err = collection.UpdateOne(ctx, original, invalid)
	require.Error(t, err)
	_, err = collection.ReplaceOne(ctx, original, indexed("unchanged", 11))
	require.Error(t, err)
	require.Error(t, collection.FindOneAndUpdate(ctx, original, invalid).Err())
	_, err = collection.UpdateOne(ctx, bson.M{"_id": "upserted", "active": true},
		invalid, options.Update().SetUpsert(true))
	require.Error(t, err)
	require.ErrorIs(t, collection.FindOne(ctx, bson.M{"_id": "upserted"}).Err(), mongo.ErrNoDocuments)
	var unchanged bson.M
	require.NoError(t, collection.FindOne(ctx, original).Decode(&unchanged))
	require.Equal(t, bson.A{int32(0), int32(0)}, unchanged["point"])

	_, err = collection.InsertOne(ctx, bson.M{"_id": "excluded", "active": false, "point": bson.A{50, 0}})
	require.NoError(t, err, "the partial index excludes this document")
	_, err = collection.UpdateOne(ctx, bson.M{"_id": "excluded"}, bson.M{"$set": bson.M{"active": true}})
	require.Error(t, err, "a document entering the partial index must satisfy its bounds")

	_, err = collection.InsertOne(ctx, bson.M{"_id": "invalid-pair", "active": true,
		"point": bson.A{bson.D{{"x", 1}, {"y", 1}}, bson.D{{"x", 2}, {"y", 11}}}})
	require.Error(t, err, "check every coordinate pair")
	_, err = collection.InsertOne(ctx, bson.M{"_id": "absent-point", "active": true})
	require.NoError(t, err)
}

func TestSphereIndexWriteValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	requireGeoKeyError := func(t *testing.T, err error) {
		t.Helper()
		var serverError mongo.ServerError
		require.ErrorAs(t, err, &serverError)
		require.True(t, serverError.HasErrorCode(16755), "%#v", err)
		require.ErrorContains(t, err, "Can't extract geo keys")
	}
	makeIndex := func() error {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys:    bson.D{{"loc.point", "2dsphere"}, {"active", 1}},
			Options: options.Index().SetPartialFilterExpression(bson.M{"active": true}),
		})
		return err
	}
	badPoint := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 91}}}
	validPoint := bson.D{{"type", "Point"}, {"coordinates", bson.A{20, 10}}}
	bowTie := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{
		bson.A{bson.A{0, 0}, bson.A{10, 10}, bson.A{0, 10}, bson.A{10, 0}, bson.A{0, 0}},
	}}}
	_, err := collection.InsertOne(ctx, bson.M{"_id": "existing", "loc": bson.M{"point": bowTie}, "active": true})
	require.NoError(t, err)
	requireGeoKeyError(t, makeIndex())
	_, err = collection.UpdateOne(ctx, bson.M{"_id": "existing"}, bson.M{"$set": bson.M{"active": false}})
	require.NoError(t, err)
	require.NoError(t, makeIndex())

	for _, tc := range []struct {
		id        string
		locations any
		valid     bool
	}{
		{"legacy", bson.M{"point": bson.A{20, 10}}, true},
		{"geojson", bson.M{"point": validPoint}, true},
		{"missing", bson.M{}, true},
		{"null", bson.M{"point": nil}, true},
		{"array-at-indexed-field", bson.M{"point": bson.A{validPoint, validPoint}}, false},
		{"multikey-valid", bson.A{bson.M{"point": validPoint}, bson.M{"point": validPoint}}, true},
		{"empty", bson.M{"point": bson.A{}}, true},
		{"outside", bson.M{"point": badPoint}, false},
		{"multikey", bson.A{bson.M{"point": validPoint}, bson.M{"point": badPoint}}, false},
		{"collection", bson.M{"point": bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A{validPoint, badPoint}}}}, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			_, err := collection.InsertOne(ctx, bson.M{"_id": tc.id, "active": true, "loc": tc.locations})
			if tc.valid {
				require.NoError(t, err)
			} else {
				requireGeoKeyError(t, err)
			}
		})
	}

	_, err = collection.UpdateOne(ctx, bson.M{"_id": "existing"}, bson.M{"$set": bson.M{"active": true}})
	requireGeoKeyError(t, err)
	match := bson.M{"_id": "geojson"}
	update := bson.M{"$set": bson.M{"loc.point": badPoint}}
	_, err = collection.UpdateOne(ctx, match, update)
	requireGeoKeyError(t, err)
	requireGeoKeyError(t, collection.FindOneAndUpdate(ctx, match, update).Err())
	_, err = collection.UpdateOne(ctx, bson.M{"_id": "upsert", "active": true}, update, options.Update().SetUpsert(true))
	requireGeoKeyError(t, err)
	count, err := collection.CountDocuments(ctx, bson.M{"_id": "geojson", "loc.point.coordinates": bson.A{20, 10}})
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func TestAggregateGeoNearCorrelatedLookup(t *testing.T) {
	t.Parallel()
	ctx, origins := setup.Setup(t)
	places := origins.Database().Collection(origins.Name() + "_places")
	t.Cleanup(func() { _ = places.Drop(ctx) })
	point := func(x float64) bson.M {
		return bson.M{"type": "Point", "coordinates": bson.A{x, 0}}
	}
	_, err := origins.InsertMany(ctx, []any{
		bson.M{"_id": "east", "origin": point(3), "radius": 10_000},
		bson.M{"_id": "remote", "origin": point(0), "radius": 100},
		bson.M{"_id": "west", "origin": point(0), "radius": 10_000},
	})
	require.NoError(t, err)
	_, err = places.InsertMany(ctx, []any{
		bson.M{"_id": "a", "location": point(0.1)},
		bson.M{"_id": "b", "location": point(2.9)},
		bson.M{"_id": "c", "location": point(0.15)},
	})
	require.NoError(t, err)
	_, err = places.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)

	near := bson.M{"near": "$$pt", "maxDistance": "$$bound", "distanceField": "distance"}
	lookup := bson.M{"$lookup": bson.M{
		"from":     places.Name(),
		"let":      bson.M{"pt": "$origin", "bound": bson.M{"$multiply": bson.A{"$radius", "$$factor"}}},
		"pipeline": bson.A{bson.M{"$geoNear": near}, bson.M{"$limit": 1}},
		"as":       "result.nearest",
	}}
	opts := options.Aggregate().SetLet(bson.M{"factor": 2})
	lookupUnion := bson.M{"$lookup": bson.M{
		"from": origins.Name(), "as": "result.nearest",
		"let": lookup["$lookup"].(bson.M)["let"],
		"pipeline": bson.A{
			bson.M{"$match": bson.M{"_id": "missing"}},
			bson.M{"$unionWith": bson.M{"coll": places.Name(), "pipeline": bson.A{bson.M{"$geoNear": near}, bson.M{"$limit": 1}}}},
		},
	}}
	for _, pipeline := range [][]bson.M{
		{lookup, {"$sort": bson.M{"_id": 1}}},
		{lookupUnion, {"$sort": bson.M{"_id": 1}}},
		{{"$match": bson.M{"_id": "missing"}}, {"$unionWith": bson.M{
			"coll": origins.Name(), "pipeline": bson.A{lookup, bson.M{"$sort": bson.M{"_id": 1}}},
		}}},
		{
			{"$lookup": bson.M{
				"from": origins.Name(), "as": "wrapper", "let": bson.M{"outerID": "$_id"},
				"pipeline": bson.A{bson.M{"$match": bson.M{"$expr": bson.M{"$eq": bson.A{"$_id", "$$outerID"}}}}, lookup},
			}},
			{"$unwind": "$wrapper"},
			{"$replaceWith": "$wrapper"},
			{"$sort": bson.M{"_id": 1}},
		},
	} {
		cursor, err := origins.Aggregate(ctx, pipeline, opts)
		require.NoError(t, err)
		var rows []struct {
			ID     string `bson:"_id"`
			Result struct {
				Nearest []struct {
					ID       string `bson:"_id"`
					Distance float64
				}
			}
		}
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 3)
		require.Equal(t, "east", rows[0].ID)
		require.Len(t, rows[0].Result.Nearest, 1)
		require.Equal(t, "b", rows[0].Result.Nearest[0].ID)
		require.InDelta(t, 6_378_100*math.Pi/1800, rows[0].Result.Nearest[0].Distance, 0.001)
		require.Equal(t, "remote", rows[1].ID)
		require.Empty(t, rows[1].Result.Nearest)
		require.Equal(t, "west", rows[2].ID)
		require.Len(t, rows[2].Result.Nearest, 1)
		require.Equal(t, "a", rows[2].Result.Nearest[0].ID)
	}

	near["near"] = "$$undefined"
	_, err = origins.Aggregate(ctx, []bson.M{lookup}, opts)
	require.Error(t, err)
}

func TestAggregateGeoNearInCorrelatedUnionUsesIndexAtOpen(t *testing.T) {
	t.Parallel()
	ctx, outer := setup.Setup(t)
	base := outer.Database().Collection(outer.Name() + "_base")
	geo := outer.Database().Collection(outer.Name() + "_geo")
	t.Cleanup(func() {
		_ = base.Drop(ctx)
		_ = geo.Drop(ctx)
	})
	_, err := outer.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)
	_, err = base.InsertOne(ctx, bson.D{{"_id", 1}, {"source", "base"}})
	require.NoError(t, err)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err = geo.InsertOne(ctx, bson.D{{"location", point}, {"source", "geo"}})
	require.NoError(t, err)

	pipeline := bson.A{
		bson.D{{"$sort", bson.D{{"_id", 1}}}},
		bson.D{{"$lookup", bson.D{
			{"from", base.Name()}, {"as", "joined"}, {"let", bson.D{{"outerId", "$_id"}}},
			{"pipeline", bson.A{
				bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$_id", "$$outerId"}}}}}}},
				bson.D{{"$unionWith", bson.D{{"coll", geo.Name()}, {"pipeline", bson.A{
					bson.D{{"$geoNear", bson.D{{"near", point}, {"distanceField", "distance"}}}},
				}}}}},
				bson.D{{"$limit", 1}},
			}},
		}}},
	}
	cursor, err := outer.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	require.True(t, cursor.Next(ctx), cursor.Err())
	require.Equal(t, "base", cursor.Current.Lookup("joined", "0", "source").StringValue())

	_, err = geo.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	require.True(t, cursor.Next(ctx), cursor.Err())
	require.Equal(t, "geo", cursor.Current.Lookup("joined", "0", "source").StringValue())
	require.False(t, cursor.Next(ctx))
	require.NoError(t, cursor.Err())
}

func TestAggregateGeoNearPartialIndexHint(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}, {"active", true}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetName("partial_geo").SetPartialFilterExpression(bson.D{{"active", true}}),
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, key, hint string
		query           bson.D
		match           bool
		code            int32
	}{
		{"ExplicitKeyAndImpliedFilter", "location", "partial_geo", bson.D{{"active", true}}, false, 0},
		{"ExplicitKeyWithoutFilter", "location", "partial_geo", nil, false, 291},
		{"ImplicitKeyWithoutFilter", "", "", nil, false, 291},
		{"HintWithoutFilter", "", "partial_geo", nil, false, 291},
		{"FollowingMatch", "location", "partial_geo", nil, true, 291},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"}}
			if tc.key != "" {
				spec = append(spec, bson.E{Key: "key", Value: tc.key})
			}
			if tc.query != nil {
				spec = append(spec, bson.E{Key: "query", Value: tc.query})
			}
			pipeline := bson.A{bson.D{{"$geoNear", spec}}}
			if tc.match {
				pipeline = append(pipeline, bson.D{{"$match", bson.D{{"active", true}}}})
			}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			if tc.hint != "" {
				command = append(command, bson.E{Key: "hint", Value: tc.hint})
			}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := command
				if mode != "aggregate" {
					request = bson.D{{"explain", command}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
	t.Run("PartialIndexStillMakesImplicitKeyAmbiguous", func(t *testing.T) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"otherLocation", "2dsphere"}}})
		require.NoError(t, err)
		pipeline := bson.A{bson.D{{"$geoNear", bson.D{{"near", point}, {"distanceField", "distance"}}}}}
		_, err = collection.Aggregate(ctx, pipeline)
		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		require.EqualValues(t, 27, cmdErr.Code)
	})
}

func TestAggregateGeoNearPartialIndexCollation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}, {"active", true}, {"label", "A"}})
	require.NoError(t, err)
	collation := &options.Collation{Locale: "en", Strength: 2}
	stringType := bson.D{{"label", bson.D{{"$type", "string"}}}}
	nestedType := bson.D{{"$and", bson.A{bson.D{{"active", true}}, stringType}}}
	typeWithStringEquality := bson.D{{"$and", bson.A{stringType, bson.D{{"label", "A"}}}}}
	_, err = collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{"location", "2dsphere"}, {"active", 1}}, Options: options.Index().SetName("active_geo").SetCollation(collation).
			SetPartialFilterExpression(bson.D{{"active", true}})},
		{Keys: bson.D{{"location", "2dsphere"}, {"label", 1}}, Options: options.Index().SetName("label_geo").SetCollation(collation).
			SetPartialFilterExpression(bson.D{{"label", "A"}})},
		{Keys: bson.D{{"location", "2dsphere"}, {"active", 1}, {"label", 1}}, Options: options.Index().SetName("label_type_geo").SetCollation(collation).
			SetPartialFilterExpression(nestedType)},
		{Keys: bson.D{{"location", "2dsphere"}, {"label", 1}, {"active", 1}}, Options: options.Index().SetName("label_type_and_equality_geo").SetCollation(collation).
			SetPartialFilterExpression(typeWithStringEquality)},
		{Keys: bson.D{{"location", "2dsphere"}, {"label", 1}, {"aux", 1}}, Options: options.Index().SetName("label_type_union_geo").SetCollation(collation).
			SetPartialFilterExpression(bson.D{{"label", bson.D{{"$type", bson.A{"string", "bool"}}}}})},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, hint string
		query      bson.D
		code       int32
	}{
		{"CollationIndependentFilter", "active_geo", bson.D{{"active", true}}, 0},
		{"StringFilter", "label_geo", bson.D{{"label", "A"}}, 291},
		{"StringTypeFilter", "label_type_geo", nestedType, 0},
		{"StringTypeSubset", "label_type_union_geo", stringType, 291},
		{"NumericCodeStringTypeSubset", "label_type_union_geo", bson.D{{"label", bson.D{{"$type", 2}}}}, 291},
		{"EquivalentNumericTypeCode", "label_type_geo", bson.D{{"active", true}, {"label", bson.D{{"$type", 2}}}}, 0},
		{"EquivalentReorderedTypeAliases", "label_type_union_geo", bson.D{{"label", bson.D{{"$type", bson.A{"bool", "string"}}}}}, 0},
		{"MixedTypeNotSubset", "label_type_union_geo", bson.D{{"label", bson.D{{"$type", bson.A{"string", "int"}}}}}, 291},
		{"EqualityDoesNotProveStringType", "label_type_geo", bson.D{{"active", true}, {"label", "A"}}, 291},
		{"MembershipDoesNotProveStringType", "label_type_geo", bson.D{{"active", true}, {"label", bson.D{{"$in", bson.A{"A", "B"}}}}}, 291},
		{"MixedMembershipDoesNotImplyStringType", "label_type_geo", bson.D{{"active", true}, {"label", bson.D{{"$in", bson.A{"A", 1}}}}}, 291},
		{"StringTypeAndEqualityFilter", "label_type_and_equality_geo", typeWithStringEquality, 291},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"}, {"key", "location"}, {"query", tc.query}}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", tc.hint}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := cmd
				if mode != "aggregate" {
					request = bson.D{{"explain", cmd}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestAggregateGeoNearPartialIndexDecimalBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		t.Helper()
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}, {"rating", decimal("6.0")}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetName("partial_geo").
			SetPartialFilterExpression(bson.D{{"rating", bson.D{{"$gte", decimal("5.1")}}}}),
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name  string
		bound any
		code  int32
	}{
		{"TighterDecimal", decimal("5.2"), 0},
		{"JustAboveDecimal", decimal("5.100000000000000000000000000000001"), 0},
		{"TighterInteger", 6, 0},
		{"TighterDouble", 5.2, 0},
		{"LooserDecimal", decimal("5.0"), 291},
		{"JustBelowDecimal", decimal("5.099999999999999999999999999999999"), 291},
		{"NaN", decimal("NaN"), 291},
		{"PositiveDecimalInfinity", decimal("Infinity"), 0},
		{"PositiveDoubleInfinity", math.Inf(1), 0},
		{"NegativeDecimalInfinity", decimal("-Infinity"), 291},
		{"NegativeDoubleInfinity", math.Inf(-1), 291},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"}, {"key", "location"},
				{"query", bson.D{{"rating", bson.D{{"$gte", tc.bound}}}}}}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", "partial_geo"}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := cmd
				if mode != "aggregate" {
					request = bson.D{{"explain", cmd}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestAggregateGeoNearPartialIndexNaNBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimalNaN, err := primitive.ParseDecimal128("NaN")
	require.NoError(t, err)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"location", point}, {"rating", decimalNaN}},
		bson.D{{"location", point}, {"rating", math.NaN()}},
		bson.D{{"location", point}, {"rating", 0}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetName("partial_nan_geo").
			SetPartialFilterExpression(bson.D{{"rating", bson.D{{"$gte", decimalNaN}}}}),
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op string
		bound    any
		code     int32
	}{
		{"EquivalentDoubleNaN", "$gte", math.NaN(), 0},
		{"EqualityDecimalNaN", "$eq", decimalNaN, 0},
		{"EqualityDoubleNaN", "$eq", math.NaN(), 0},
		{"NaNMembership", "$in", bson.A{math.NaN(), decimalNaN}, 0},
		{"MixedMembership", "$in", bson.A{math.NaN(), 0}, 291},
		{"OppositeInclusiveNaN", "$lte", math.NaN(), 0},
		{"StrictNaN", "$gt", math.NaN(), 291},
		{"FiniteLowerBound", "$gte", 0, 291},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"}, {"key", "location"},
				{"query", bson.D{{"rating", bson.D{{tc.op, tc.bound}}}}}}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", "partial_nan_geo"}}
			request := bson.D{{"explain", cmd}, {"verbosity", "queryPlanner"}}
			err := collection.Database().RunCommand(ctx, request).Err()
			if tc.code == 0 {
				require.NoError(t, err)
				var result struct {
					Cursor struct{ FirstBatch []bson.M }
				}
				require.NoError(t, collection.Database().RunCommand(ctx, cmd).Decode(&result))
				require.Len(t, result.Cursor.FirstBatch, 2)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestAggregateGeoNearQueryNaNComparisons(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimalNaN, err := primitive.ParseDecimal128("NaN")
	require.NoError(t, err)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", "double"}, {"location", point}, {"rating", math.NaN()}},
		bson.D{{"_id", "decimal"}, {"location", point}, {"rating", decimalNaN}},
		bson.D{{"_id", "array"}, {"location", point}, {"rating", bson.A{math.NaN(), 1}}},
		bson.D{{"_id", "finite"}, {"location", point}, {"rating", 2}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, op string
		bound    any
		want     []string
	}{
		{"Equality", "$eq", math.NaN(), []string{"double", "decimal", "array"}},
		{"StrictLowerNaN", "$gt", math.NaN(), nil},
		{"StrictUpperNaN", "$lt", decimalNaN, nil},
		{"InclusiveLowerNaN", "$gte", math.NaN(), []string{"double", "decimal", "array"}},
		{"InclusiveUpperNaN", "$lte", decimalNaN, []string{"double", "decimal", "array"}},
		{"FiniteLowerBound", "$gte", 1, []string{"array", "finite"}},
		{"FiniteUpperBound", "$lte", 1, []string{"array"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"},
				{"query", bson.D{{"rating", bson.D{{tc.op, tc.bound}}}}}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var got []string
			for _, row := range rows {
				got = append(got, row.ID)
			}
			require.ElementsMatch(t, tc.want, got)
		})
	}
}

func TestAggregateGeoNearPartialIndexNonNumericBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}, {"active", true}, {"obj", bson.D{{"a", 2}}}, {"arr", bson.A{2}}, {"js", primitive.JavaScript("b")}, {"data", []byte{2}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{"location", "2dsphere"}, {"active", 1}}, Options: options.Index().SetName("active_geo").
			SetPartialFilterExpression(bson.D{{"active", bson.D{{"$gte", false}}}})},
		{Keys: bson.D{{"location", "2dsphere"}, {"data", 1}}, Options: options.Index().SetName("data_geo").
			SetPartialFilterExpression(bson.D{{"data", bson.D{{"$gte", []byte{1}}}}})},
		{Keys: bson.D{{"location", "2dsphere"}, {"obj", 1}}, Options: options.Index().SetName("obj_geo").SetPartialFilterExpression(bson.M{"obj": bson.M{"$gte": bson.D{{"a", 1}}}})},
		{Keys: bson.D{{"location", "2dsphere"}, {"arr", 1}}, Options: options.Index().SetName("arr_geo").SetPartialFilterExpression(bson.M{"arr": bson.M{"$gte": bson.A{1}}})},
		{Keys: bson.D{{"location", "2dsphere"}, {"js", 1}}, Options: options.Index().SetName("js_geo").SetPartialFilterExpression(bson.M{"js": bson.M{"$gte": primitive.JavaScript("a")}})},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, hint string
		query      bson.D
		code       int32
	}{
		{"DocumentRange", "obj_geo", bson.D{{"obj", bson.M{"$gte": bson.D{{"a", 2}}}}}, 0},
		{"DocumentEquality", "obj_geo", bson.D{{"obj", bson.D{{"a", 2}}}}, 0},
		{"LooserDocument", "obj_geo", bson.D{{"obj", bson.M{"$gte": bson.D{{"a", 0}}}}}, 291},
		{"ArrayRange", "arr_geo", bson.D{{"arr", bson.M{"$gte": bson.A{2}}}}, 0},
		{"ArrayEquality", "arr_geo", bson.D{{"arr", bson.A{2}}}, 0},
		{"LooserArray", "arr_geo", bson.D{{"arr", bson.M{"$gte": bson.A{0}}}}, 291},
		{"TighterJavaScript", "js_geo", bson.D{{"js", bson.M{"$gte": primitive.JavaScript("b")}}}, 0},
		{"LooserJavaScript", "js_geo", bson.D{{"js", bson.M{"$gte": primitive.JavaScript("0")}}}, 291},
		{"JavaScript", "js_geo", bson.D{{"js", primitive.JavaScript("b")}}, 0},
		{"TighterBoolean", "active_geo", bson.D{{"active", bson.D{{"$gte", true}}}}, 0},
		{"OppositeBooleanRange", "active_geo", bson.D{{"active", bson.D{{"$lte", true}}}}, 291},
		{"TighterBinary", "data_geo", bson.D{{"data", bson.D{{"$gte", []byte{2}}}}}, 0},
		{"LooserBinary", "data_geo", bson.D{{"data", bson.D{{"$gte", []byte{0}}}}}, 291},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", point}, {"distanceField", "distance"}, {"key", "location"}, {"query", tc.query}}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", tc.hint}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := cmd
				if mode != "aggregate" {
					request = bson.D{{"explain", cmd}, {"verbosity", mode}}
				}
				var result bson.Raw
				err := collection.Database().RunCommand(ctx, request).Decode(&result)
				if tc.code == 0 && mode == "aggregate" {
					require.NoError(t, err)
					rows, err := result.Lookup("cursor", "firstBatch").Array().Values()
					require.NoError(t, err)
					require.Len(t, rows, 1)
				}
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestAggregateGeoNearSphericalOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{0, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, option string
		value        any
		code         int32
	}{
		{"NonzeroSpherical", "spherical", 1, 0},
		{"ZeroSpherical", "spherical", 0, 291},
		{"NullSpherical", "spherical", nil, 291},
		{"StringSpherical", "spherical", "", 0},
		{"NumericIncludeLocs", "includeLocs", 1, 16607},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"}, {"key", "location"}, {"spherical", true}}
			if tc.option == "spherical" {
				spec[3].Value = tc.value
			} else {
				spec = append(spec, bson.E{Key: tc.option, Value: tc.value})
			}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := cmd
				if mode != "aggregate" {
					request = bson.D{{"explain", cmd}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestAggregateGeoNearDistanceOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	decimalMaximum, err := primitive.ParseDecimal128("1.25")
	require.NoError(t, err)
	decimalMultiplier, err := primitive.ParseDecimal128("2.5")
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		options bson.D
		code    int32
	}{
		{"NonNumericMinimum", bson.D{{"minDistance", "near"}}, 14},
		{"NonNumericMaximum", bson.D{{"maxDistance", "far"}}, 14},
		{"NegativeMinimum", bson.D{{"minDistance", -1}}, 2},
		{"NegativeMaximum", bson.D{{"maxDistance", -1}}, 2},
		{"NonNumericMultiplier", bson.D{{"distanceMultiplier", "scale"}}, 14},
		{"NegativeMultiplier", bson.D{{"distanceMultiplier", -1}}, 2},
		{"InfiniteMaximum", bson.D{{"maxDistance", math.Inf(1)}}, 0},
		{"DecimalMaximum", bson.D{{"maxDistance", decimalMaximum}}, 0},
		{"DecimalMultiplier", bson.D{{"distanceMultiplier", decimalMultiplier}}, 0},
		{"InfiniteMinimum", bson.D{{"minDistance", math.Inf(1)}}, 0},
		{"InfiniteMultiplier", bson.D{{"distanceMultiplier", math.Inf(1)}}, 0},
		{"NaNMaximum", bson.D{{"maxDistance", math.NaN()}}, 2},
		{"NaNMultiplier", bson.D{{"distanceMultiplier", math.NaN()}}, 2},
		{"ReversedRange", bson.D{{"minDistance", 10}, {"maxDistance", 1}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := append(bson.D{{"near", point}, {"distanceField", "distance"}}, tc.options...)
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := cmd
				if mode != "aggregate" {
					request = bson.D{{"explain", cmd}, {"verbosity", mode}}
				}
				result := collection.Database().RunCommand(ctx, request)
				err := result.Err()
				if tc.code == 0 {
					require.NoError(t, err, "%s", mode)
					if mode == "aggregate" {
						var reply struct {
							Cursor struct{ FirstBatch []bson.M }
						}
						require.NoError(t, result.Decode(&reply))
						if tc.name == "ReversedRange" || tc.name == "InfiniteMinimum" {
							require.Empty(t, reply.Cursor.FirstBatch)
						} else {
							require.Len(t, reply.Cursor.FirstBatch, 1)
						}
					}
					continue
				}
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr, "%s", mode)
				require.Equal(t, tc.code, cmdErr.Code, "%s", mode)
			}
		})
	}
}

func TestAggregateGeoNearOutputPaths(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.M{"type": "Point", "coordinates": bson.A{float64(0), float64(0)}}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "scalar", "location": point, "result": 1},
		bson.M{"_id": "array", "location": point, "result": bson.A{bson.M{"keep": true}}},
		bson.M{"_id": "document", "location": point, "result": bson.M{"0": bson.M{"keep": true}, "sibling": true}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	read := func(t *testing.T, distance, location string) map[string]bson.M {
		t.Helper()
		spec := bson.D{{"near", point}, {"distanceField", distance}, {"includeLocs", location}}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		results := make(map[string]bson.M, len(rows))
		for _, row := range rows {
			results[row["_id"].(string)] = row["result"].(bson.M)
		}
		require.Len(t, results, 3)
		return results
	}
	t.Run("ReplaceNonDocumentParents", func(t *testing.T) {
		results := read(t, "result.0.distance", "result.0.point")
		replaced := bson.M{"0": bson.M{"distance": float64(0), "point": point}}
		require.Equal(t, replaced, results["scalar"])
		require.Equal(t, replaced, results["array"])
		require.Equal(t, bson.M{
			"0": bson.M{"distance": float64(0), "point": point, "keep": true}, "sibling": true,
		}, results["document"])
	})
	t.Run("IncludeLocsOverwritesPreviouslyAssignedDistance", func(t *testing.T) {
		for _, result := range read(t, "result", "result.point") {
			require.Equal(t, bson.M{"point": point}, result)
		}
	})
}

func TestAggregateGeoNearDecimalOrigin(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", point}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	longitude, err := primitive.ParseDecimal128("0.1")
	require.NoError(t, err)
	zero, err := primitive.ParseDecimal128("0")
	require.NoError(t, err)
	nan, err := primitive.ParseDecimal128("NaN")
	require.NoError(t, err)
	infinity, err := primitive.ParseDecimal128("Infinity")
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		near     any
		distance float64
		code     int32
	}{
		{"GeoJSON", bson.D{{"type", "Point"}, {"coordinates", bson.A{longitude, zero}}}, 6_378_100 * math.Pi / 1800, 0},
		{"LegacyArray", bson.A{longitude, zero}, math.Pi / 1800, 0},
		{"LegacyDocument", bson.D{{"x", longitude}, {"y", zero}}, math.Pi / 1800, 0},
		{"NaN", bson.D{{"type", "Point"}, {"coordinates", bson.A{nan, zero}}}, 0, 2},
		{"Infinity", bson.D{{"type", "Point"}, {"coordinates", bson.A{infinity, zero}}}, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"near", tc.near}, {"distanceField", "distance"}, {"spherical", true}}
			pipeline := bson.A{bson.D{{"$geoNear", spec}}}
			cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			request := bson.D{{"explain", cmd}, {"verbosity", "queryPlanner"}}
			err := collection.Database().RunCommand(ctx, request).Err()
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			cursor, err := collection.Aggregate(ctx, pipeline)
			require.NoError(t, err)
			var rows []struct{ Distance float64 }
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.InDelta(t, tc.distance, rows[0].Distance, 1e-6)
		})
	}
}

func TestAggregateGeoNearDecimalIndexKeys(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		t.Helper()
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	for _, indexType := range []string{"2d", "2dsphere"} {
		t.Run(indexType, func(t *testing.T) {
			collection := local.Database().Collection(local.Name() + "_" + indexType)
			t.Cleanup(func() { _ = collection.Drop(ctx) })
			location := func(x any) any {
				pair := bson.A{x, decimal("0")}
				if indexType == "2d" {
					return pair
				}
				return bson.M{"type": "Point", "coordinates": pair}
			}
			_, err := collection.InsertOne(ctx, bson.D{{"_id", "before"}, {"location", location(decimal("0.1"))}})
			require.NoError(t, err)
			_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", indexType}}})
			require.NoError(t, err)
			_, err = collection.InsertOne(ctx, bson.D{{"_id", "after"}, {"location", location(decimal("0.3"))}})
			require.NoError(t, err)
			updated := location(decimal("0.2"))
			_, err = collection.UpdateByID(ctx, "after", bson.D{{"$set", bson.D{{"location", updated}}}})
			require.NoError(t, err)
			_, err = collection.InsertOne(ctx, bson.D{{"_id", "invalid"}, {"location", location(decimal("Infinity"))}})
			require.Error(t, err)

			near := bson.A{0, 0}
			var origin any = near
			unit := 1.0
			if indexType == "2dsphere" {
				origin = bson.D{{"type", "Point"}, {"coordinates", near}}
				unit = 6_378_100 * math.Pi / 180
			}
			spec := bson.D{{"near", origin}, {"distanceField", "distance"}, {"includeLocs", "point"}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 2)
			require.Equal(t, "before", rows[0]["_id"])
			require.Equal(t, "after", rows[1]["_id"])
			require.InDelta(t, 0.1*unit, rows[0]["distance"], 1e-6)
			require.InDelta(t, 0.2*unit, rows[1]["distance"], 1e-6)
			require.Equal(t, updated, rows[1]["point"])
		})
	}
}

func TestAggregateGeoNearStoredLegacyExtras(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	for _, indexType := range []string{"2d", "2dsphere"} {
		t.Run(indexType, func(t *testing.T) {
			collection := local.Database().Collection(local.Name() + "_" + indexType)
			t.Cleanup(func() { _ = collection.Drop(ctx) })
			points := []any{
				bson.A{float64(1), float64(0), float64(300)},
				bson.A{float64(2), float64(0), "tag"},
				bson.D{{"x", float64(3)}, {"y", float64(0)}, {"tag", "legacy"}},
			}
			_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"location", points[0]}})
			require.NoError(t, err)
			_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", indexType}}})
			require.NoError(t, err)
			for i, point := range points[1:] {
				_, err := collection.InsertOne(ctx, bson.D{{"_id", i + 2}, {"location", point}})
				require.NoError(t, err, "point %v", point)
			}
			spec := bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"}, {"includeLocs", "point"}, {"spherical", indexType == "2dsphere"}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			require.NoError(t, err)
			var rows []struct {
				ID       int `bson:"_id"`
				Distance float64
				Point    bson.RawValue
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 3)
			unit := 1.0
			if indexType == "2dsphere" {
				unit = math.Pi / 180
			}
			for i, row := range rows {
				require.Equal(t, i+1, row.ID)
				require.InDelta(t, float64(i+1)*unit, row.Distance, 1e-8)
				typeCode, data, err := bson.MarshalValue(points[i])
				require.NoError(t, err)
				require.Equal(t, typeCode, row.Point.Type)
				require.Equal(t, data, row.Point.Value)
			}
			shape, radius := "$center", 4.0
			if indexType == "2dsphere" {
				shape, radius = "$centerSphere", 4*math.Pi/180
			}
			filter := bson.D{{"location", bson.D{{"$geoWithin", bson.D{{shape, bson.A{bson.A{0, 0}, radius}}}}}}}
			count, err := collection.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, 3, count)
		})
	}
}

func TestAggregateGeoNearGeoJSONExtraOrdinates(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := func(x float64, extra any) bson.M {
		return bson.M{"type": "Point", "coordinates": bson.A{x, float64(0), extra}}
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "altitude"}, {"location", point(1, float64(100))}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "tag"}, {"location", point(2, "tag")}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "nonfinite"}, {"location", point(3, math.Inf(1))}})
	require.NoError(t, err)

	for _, extra := range []any{100, "origin tag", math.Inf(1)} {
		spec := bson.D{{"near", point(0, extra)}, {"distanceField", "distance"}, {"includeLocs", "point"}}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
		require.NoError(t, err, "origin ordinate %v", extra)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 3)
		require.Equal(t, "altitude", rows[0]["_id"])
		require.Equal(t, "tag", rows[1]["_id"])
		require.Equal(t, "nonfinite", rows[2]["_id"])
		for i, row := range rows {
			require.InDelta(t, float64(i+1)*6_378_100*math.Pi/180, row["distance"], 1e-6)
			require.Equal(t, row["location"], row["point"])
		}
	}

	filter := bson.D{{"location", bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, 4 * math.Pi / 180}}}}}}}
	count, err := collection.CountDocuments(ctx, filter)
	require.NoError(t, err)
	require.EqualValues(t, 3, count)
}

func TestAggregateGeoNearIncludeLocsMultiPoint(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	origin := bson.M{"type": "Point", "coordinates": bson.A{float64(0), float64(0)}}
	nearest := bson.M{"type": "Point", "coordinates": bson.A{float64(1), float64(0), "tag"}}
	farther := bson.M{"type": "Point", "coordinates": bson.A{float64(3), float64(0)}}
	multi := bson.M{"type": "MultiPoint", "coordinates": bson.A{bson.A{float64(3), float64(0)}, bson.A{float64(1), float64(0), "tag"}}}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "multi", "locations": bson.A{bson.M{"point": multi}}},
		bson.M{"_id": "array", "locations": bson.A{bson.M{"point": farther}, bson.M{"point": nearest}}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"locations.point", "2dsphere"}}})
	require.NoError(t, err)
	spec := bson.D{{"near", origin}, {"distanceField", "distance"}, {"includeLocs", "point"}}
	cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 2)
	want := map[string]bson.M{"multi": multi, "array": nearest}
	for _, row := range rows {
		require.InDelta(t, 6_378_100*math.Pi/180, row["distance"], 1e-6)
		require.Equal(t, want[row["_id"].(string)], row["point"])
	}
}

func TestAggregateGeoNearCRS(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{1, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)

	named := func(name string) bson.M {
		return bson.M{"type": "name", "properties": bson.M{"name": name}}
	}
	for name, test := range map[string]struct {
		crs   any
		valid bool
	}{
		"CRS84":         {named("urn:ogc:def:crs:OGC:1.3:CRS84"), true},
		"EPSG4326":      {named("EPSG:4326"), true},
		"unknown":       {named("EPSG:3857"), false},
		"malformed":     {"EPSG:4326", false},
		"strictWinding": {named("urn:x-mongodb:crs:strictwinding:EPSG:4326"), false},
	} {
		t.Run(name, func(t *testing.T) {
			origin := bson.M{"type": "Point", "coordinates": bson.A{0, 0}, "crs": test.crs}
			spec := bson.D{{"near", origin}, {"distanceField", "distance"}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			if !test.valid {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 2, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.InDelta(t, 6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
		})
	}
}

func TestAggregateGeoNearLegacyOriginShape(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{1, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)

	for name, origin := range map[string]any{
		"arrayExtra":    bson.A{0, 0, "tag"},
		"documentExtra": bson.D{{"x", 0}, {"y", 0}, {"tag", "legacy"}},
		"documentType":  bson.D{{"x", 0}, {"y", 0}, {"type", "legacy"}},
	} {
		t.Run(name, func(t *testing.T) {
			spec := bson.D{{"near", origin}, {"distanceField", "distance"}}
			_, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 2, commandErr.Code)
		})
	}
}

func TestAggregateGeoNearGeoJSONPlanarIndex(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"location", bson.A{1, 0}}, {"sphere", bson.A{2, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2d"}}})
	require.NoError(t, err)

	for _, explicit := range []bool{false, true} {
		for _, spherical := range []bool{false, true} {
			origin := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
			spec := bson.D{{"near", origin}, {"distanceField", "distance"}, {"spherical", spherical}}
			if explicit {
				spec = append(spec, bson.E{Key: "key", Value: "location"})
			}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
			for _, request := range []bson.D{command, {{"explain", command}, {"verbosity", "queryPlanner"}}} {
				var commandErr mongo.CommandError
				err := collection.Database().RunCommand(ctx, request).Err()
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, int32(291), commandErr.Code, "explicit=%v spherical=%v: %v", explicit, spherical, err)
			}
		}
	}

	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"sphere", "2dsphere"}}})
	require.NoError(t, err)
	origin := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	spec := bson.D{{"near", origin}, {"distanceField", "distance"}}
	_, err = collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 291, commandErr.Code)

	spec = append(spec, bson.E{Key: "key", Value: "sphere"})
	cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.InDelta(t, 2*6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
}

func TestAggregateGeoNearImplicitHiddenIndex(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"hidden", bson.A{1, 0}}, {"visible", bson.A{2, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"hidden", "2d"}}, Options: options.Index().SetHidden(true),
	})
	require.NoError(t, err)
	spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}}
	checkImplicit := func() {
		t.Helper()
		command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
		for _, request := range []bson.D{command, {{"explain", command}, {"verbosity", "queryPlanner"}}} {
			var commandErr mongo.CommandError
			err := collection.Database().RunCommand(ctx, request).Err()
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 291, commandErr.Code)
		}
	}
	checkImplicit()

	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"visible", "2dsphere"}}})
	require.NoError(t, err)
	checkImplicit()

	spec = append(spec, bson.E{Key: "key", Value: "visible"})
	cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.InDelta(t, 2*6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
}

func TestAggregateGeoNearMultipleSphericalKeys(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"first", bson.A{1, 0}}, {"second", bson.A{2, 0}}, {"tag", 1}})
	require.NoError(t, err)
	indexes := collection.Indexes()
	geoKeys := bson.D{{"first", "2dsphere"}, {"second", "2dsphere"}}
	index, err := indexes.CreateOne(ctx, mongo.IndexModel{Keys: geoKeys})
	require.NoError(t, err)

	check := func(key string, filter bson.D, degrees float64) {
		t.Helper()
		origin := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
		spec := bson.D{{"near", origin}, {"distanceField", "distance"}}
		if key != "" {
			spec = append(spec, bson.E{Key: "key", Value: key})
		}
		if filter != nil {
			spec = append(spec, bson.E{Key: "query", Value: filter})
		}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
		if degrees == 0 {
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 291, commandErr.Code)
			return
		}
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.InDelta(t, degrees*6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
	}

	check("", nil, 1)
	check("first", nil, 1)
	check("second", nil, 0)

	_, err = indexes.DropOne(ctx, index)
	require.NoError(t, err)
	_, err = indexes.CreateOne(ctx, mongo.IndexModel{Keys: append(bson.D{{"tag", 1}}, geoKeys...)})
	require.NoError(t, err)
	check("", nil, 0)
	check("first", nil, 0)
	check("second", nil, 0)
	filter := bson.D{{"tag", 1}}
	check("", filter, 1)
	check("first", filter, 1)
	check("second", filter, 2)
}

func TestAggregateGeoNearCompoundPrefixPredicate(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"tag", 1}, {"other", 1}, {"point", bson.A{1, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tag", 1}, {"point", "2dsphere"}}})
	require.NoError(t, err)

	prefix := bson.D{{"tag", 1}}
	other := bson.D{{"other", 1}}
	for _, test := range []struct {
		name   string
		filter bson.D
		valid  bool
	}{
		{"equal", prefix, true},
		{"unrelated", other, false},
		{"range", bson.D{{"tag", bson.D{{"$gte", 1}}}}, true},
		{"exists", bson.D{{"tag", bson.D{{"$exists", true}}}}, true},
		{"notEqual", bson.D{{"tag", bson.D{{"$ne", 2}}}}, false},
		{"mixedAnd", bson.D{{"$and", bson.A{prefix, other}}}, true},
		{"mixedOr", bson.D{{"$or", bson.A{prefix, other}}}, false},
		{"prefixOr", bson.D{{"$or", bson.A{prefix, bson.D{{"tag", 2}}}}}, true},
		{"expr", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", 1}}}}}, true},
		{"missing", bson.D{{"tag", bson.D{{"$exists", false}}}}, false},
		{"type", bson.D{{"tag", bson.D{{"$type", "number"}}}}, true},
		{"mod", bson.D{{"tag", bson.D{{"$mod", bson.A{2, 1}}}}}, true},
		{"size", bson.D{{"tag", bson.D{{"$size", 1}}}}, false},
		{"all", bson.D{{"tag", bson.D{{"$all", bson.A{1}}}}}, true},
		{"in", bson.D{{"tag", bson.D{{"$in", bson.A{1, 2}}}}}, true},
		{"notRange", bson.D{{"tag", bson.D{{"$not", bson.D{{"$gt", 2}}}}}}, false},
		{"bits", bson.D{{"tag", bson.D{{"$bitsAllSet", 1}}}}, false},
		{"literalArray", bson.D{{"tag", bson.D{{"$eq", bson.A{1}}}}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", test.filter}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			if !test.valid {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 291, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			if test.name == "literalArray" {
				require.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.InDelta(t, 6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
		})
	}
}

func TestAggregateGeoNearCompoundMultikeyPrefix(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"tag", bson.A{1, 2}}, {"point", bson.A{1, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tag", 1}, {"point", "2dsphere"}}})
	require.NoError(t, err)

	for _, test := range []struct {
		name   string
		filter bson.D
		valid  bool
	}{
		{"expr", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", 1}}}}}, false},
		{"elemMatchRange", bson.D{{"tag", bson.D{{"$elemMatch", bson.D{{"$gte", 1}, {"$lte", 2}}}}}}, true},
		{"elemMatchNegated", bson.D{{"tag", bson.D{{"$elemMatch", bson.D{{"$ne", 3}}}}}}, true},
		{"elemMatchField", bson.D{{"tag", bson.D{{"$elemMatch", bson.D{{"child", 1}}}}}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", test.filter}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			if !test.valid {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 291, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.InDelta(t, 6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
		})
	}
}

func TestAggregateGeoNearCompoundExprAlternatives(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"tag", 1}, {"point", bson.A{1, 0}}},
		bson.D{{"tag", bson.A{2}}, {"point", bson.A{2, 0}}},
	})
	require.NoError(t, err)
	index, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tag", 1}, {"point", "2dsphere"}}})
	require.NoError(t, err)
	filter := bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", 1}}}}}
	pipeline := func(query bson.D) bson.A {
		spec := bson.D{{"key", "point"}, {"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", query}}
		return bson.A{bson.D{{"$geoNear", spec}}}
	}
	explain := func(query bson.D, hint bool) error {
		cmd := bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline(query)}, {"cursor", bson.D{}}}
		if hint {
			cmd = append(cmd, bson.E{Key: "hint", Value: index})
		}
		return collection.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "queryPlanner"}}).Err()
	}
	run := func(query bson.D) error {
		cursor, err := collection.Aggregate(ctx, pipeline(query))
		if err != nil {
			return err
		}
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		return nil
	}
	var commandErr mongo.CommandError
	require.ErrorAs(t, run(filter), &commandErr)
	require.EqualValues(t, 291, commandErr.Code)
	require.ErrorAs(t, explain(filter, false), &commandErr)
	require.EqualValues(t, 291, commandErr.Code)
	require.NoError(t, explain(filter, true))
	direct := append(filter, bson.E{Key: "tag", Value: 1})
	require.NoError(t, explain(direct, false))
	require.NoError(t, run(direct))
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
	require.NoError(t, err)
	require.NoError(t, explain(filter, false))
	require.NoError(t, run(filter))
}

func TestAggregateGeoNearMultikeyHistory(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("requires durable geospatial multikey metadata")
	}
	t.Run("ordinary", func(t *testing.T) { testGeoNearMultikeyHistory(t, false) })
	t.Run("partial", func(t *testing.T) { testGeoNearMultikeyHistory(t, true) })
}

func testGeoNearMultikeyHistory(t *testing.T, partial bool) {
	ctx, coll := setup.Setup(t)
	point := bson.A{1, 0}
	_, err := coll.InsertOne(ctx, bson.D{{"_id", 1}, {"tag", bson.A{1}}, {"point", point}, {"scope", "team's"}})
	require.NoError(t, err)
	model := mongo.IndexModel{Keys: bson.D{{"tag", 1}, {"point", "2dsphere"}}}
	partialFilter := bson.D{{"scope", "team's"}}
	if partial {
		model.Options = options.Index().SetPartialFilterExpression(partialFilter)
	}
	index, err := coll.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	query := bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", 1}}}}}
	if partial {
		query = append(query, partialFilter...)
	}
	spec := bson.D{{"key", "point"}, {"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", query}}
	cmd := bson.D{{"aggregate", coll.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
	check := func(multikey bool) {
		t.Helper()
		for _, request := range []bson.D{cmd, {{"explain", cmd}, {"verbosity", "queryPlanner"}}} {
			err := coll.Database().RunCommand(ctx, request).Err()
			if !multikey {
				require.NoError(t, err)
				continue
			}
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.EqualValues(t, 291, ce.Code)
		}
	}
	rebuild := func() {
		t.Helper()
		_, err := coll.Indexes().DropOne(ctx, index)
		require.NoError(t, err)
		_, err = coll.Indexes().CreateOne(ctx, model)
		require.NoError(t, err)
		check(false)
	}
	set := func(tag any) {
		t.Helper()
		_, err := coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"tag": tag}})
		require.NoError(t, err)
	}
	set(1)
	check(true)
	rebuild()
	_, err = coll.InsertOne(ctx, bson.D{{"_id", 2}, {"tag", bson.A{2}}, {"point", point}, {"scope", "team's"}})
	require.NoError(t, err)
	_, err = coll.DeleteOne(ctx, bson.M{"_id": 2})
	require.NoError(t, err)
	check(true)
	rebuild()
	set(bson.A{2})
	set(1)
	check(true)
	rebuild()
	if partial {
		_, err = coll.InsertOne(ctx, bson.D{{"_id", 3}, {"tag", bson.A{3}}, {"point", point}, {"scope", "other"}})
		require.NoError(t, err)
		check(false)
		rebuild()
		for _, scope := range []string{"team's", "other"} {
			_, err = coll.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"scope": scope}})
			require.NoError(t, err)
		}
		check(true)
		rebuild()
	}
}

func TestAggregateGeoNearCompoundDottedPrefix(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"tag", bson.A{bson.D{{"child", 1}}}}, {"point", bson.A{1, 0}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tag.child", 1}, {"point", "2dsphere"}}})
	require.NoError(t, err)

	for _, test := range []struct {
		name   string
		filter bson.D
		valid  bool
	}{
		{"expr", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag.child", 1}}}}}, false},
		{"direct", bson.D{{"tag.child", 1}}, true},
		{"object", bson.D{{"tag", bson.D{{"$elemMatch", bson.D{{"child", 1}}}}}}, true},
		{"unrelated", bson.D{{"tag", bson.D{{"$elemMatch", bson.D{{"other", 1}}}}}}, false},
		{"negated", bson.D{{"tag", bson.D{{"$elemMatch", bson.D{{"child", bson.D{{"$ne", 2}}}}}}}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", test.filter}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			if !test.valid {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 291, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.InDelta(t, 6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
		})
	}
}

func TestAggregateGeoNearCompoundCollatedPrefix(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"tag", "A"}, {"other", "x"}, {"point", bson.A{1, 0}}},
		bson.D{{"tag", 1}, {"other", "x"}, {"point", bson.A{2, 0}}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"tag", 1}, {"point", "2dsphere"}},
		Options: options.Index().SetCollation(&options.Collation{Locale: "en", Strength: 2}),
	})
	require.NoError(t, err)
	for _, test := range []struct {
		name    string
		filter  bson.D
		degrees float64
	}{
		{"string", bson.D{{"tag", "A"}}, 0},
		{"number", bson.D{{"tag", 1}}, 2},
		{"type", bson.D{{"tag", bson.D{{"$type", "string"}}}}, 1},
		{"regex", bson.D{{"tag", bson.D{{"$regex", "^A"}}}}, 1},
		{"numericExpr", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", 1}}}}}, 2},
		{"stringExpr", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", "A"}}}}}, 0},
		{"mixedMembership", bson.D{{"tag", bson.D{{"$in", bson.A{1, "A"}}}}}, 0},
		{"numericObject", bson.D{{"tag", bson.D{{"child", 1}}}}, 0},
		{"numericArray", bson.D{{"tag", bson.A{1, 2}}}, 0},
		{"arrayMembership", bson.D{{"tag", bson.D{{"$in", bson.A{1, bson.A{1, 2}}}}}}, 0},
		{"numericMembership", bson.D{{"tag", bson.D{{"$in", bson.A{1, 2}}}}}, 2},
		{"numericAll", bson.D{{"tag", bson.D{{"$all", bson.A{1}}}}}, 2},
		{"mixedAll", bson.D{{"tag", bson.D{{"$all", bson.A{1, "A"}}}}}, -1},

		{"unrelatedString", bson.D{{"tag", 1}, {"other", "x"}}, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", test.filter}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			if test.degrees == 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 291, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			if test.degrees < 0 {
				require.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.InDelta(t, test.degrees*6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
		})
	}
}

func TestAggregateGeoNearHintedMultikeyExpr(t *testing.T) {
	t.Parallel()
	for _, arrayFirst := range []bool{false, true} {
		name := "scalarFirst"
		if arrayFirst {
			name = "arrayFirst"
		}
		t.Run(name, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			docs := []any{
				bson.D{{"tag", 1}, {"point", bson.A{1, 0}}},
				bson.D{{"tag", bson.A{2}}, {"point", bson.A{2, 0}}},
				bson.D{{"tag", 3}},
			}
			if arrayFirst {
				docs[0], docs[1] = docs[1], docs[0]
			}
			_, err := collection.InsertMany(ctx, docs)
			require.NoError(t, err)
			index, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tag", 1}, {"point", "2dsphere"}}})
			require.NoError(t, err)
			run := func(tag int, direct bool) (int, error) {
				query := bson.D{{"$expr", bson.D{{"$eq", bson.A{"$tag", tag}}}}}
				if direct {
					query = append(query, bson.E{Key: "tag", Value: tag})
				}
				spec := bson.D{{"key", "point"}, {"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", query}}
				cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(index))
				if err != nil {
					return 0, err
				}
				var rows []bson.M
				err = cursor.All(ctx, &rows)
				return len(rows), err
			}
			_, err = run(1, false)
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 9911902, commandErr.Code)
			for _, tag := range []int{2, 3, 4} {
				count, err := run(tag, false)
				require.NoError(t, err)
				require.Zero(t, count)
			}
			count, err := run(1, true)
			require.NoError(t, err)
			require.Equal(t, 1, count)
		})
	}
}

func TestAggregateGeoNearHintedCompoundPrefix(t *testing.T) {
	t.Parallel()
	t.Run("version2", func(t *testing.T) { testAggregateGeoNearHintedCompoundPrefix(t, 2) })
	t.Run("version3", func(t *testing.T) { testAggregateGeoNearHintedCompoundPrefix(t, 3) })
}

func testAggregateGeoNearHintedCompoundPrefix(t *testing.T, version int32) {
	t.Helper()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"tag", 1}, {"point", bson.A{1, 0}}},
		bson.D{{"tag", 2}, {"other", "missing"}},
		bson.D{{"tag", 3}, {"other", "null"}, {"point", nil}},
		bson.D{{"tag", 4}, {"other", "empty"}, {"point", bson.A{}}},
		bson.D{{"tag", 5}, {"other", "secondary"}, {"second", bson.A{2, 0}}},
	})
	require.NoError(t, err)
	const index = "compound_geo"
	err = collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{
		bson.D{{"name", index}, {"key", bson.D{{"tag", 1}, {"point", "2dsphere"}, {"second", "2dsphere"}}}, {"2dsphereIndexVersion", version}},
	}}}).Err()
	require.NoError(t, err)
	for _, test := range []struct {
		name   string
		filter bson.D
		code   int32
	}{
		{"empty", bson.D{}, 9911902},
		{"prefix", bson.D{{"tag", 1}}, 0},
		{"unrelatedMatch", bson.D{{"other", bson.D{{"$exists", false}}}}, 9911902},
		{"unrelatedMiss", bson.D{{"other", 1}}, 0},
		{"missingLocation", bson.D{{"other", "missing"}}, 0},
		{"nullLocation", bson.D{{"other", "null"}}, 0},
		{"emptyLocation", bson.D{{"other", "empty"}}, 0},
		{"secondaryLocation", bson.D{{"other", "secondary"}}, 9911902},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", test.filter}}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", index}}
			for _, mode := range []string{"aggregate", "queryPlanner", "executionStats", "allPlansExecution"} {
				request := command
				if mode != "aggregate" {
					request = bson.D{{"explain", command}, {"verbosity", mode}}
				}
				err := collection.Database().RunCommand(ctx, request).Err()
				if test.code == 0 || mode == "queryPlanner" {
					require.NoError(t, err, mode)
					continue
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr, mode)
				require.Equal(t, test.code, commandErr.Code, mode)
			}
		})
	}
}

func TestAggregateGeoNearHintedCompoundVersion1(t *testing.T) {
	t.Parallel()
	for _, sparse := range []bool{false, true} {
		name := "nonSparse"
		if sparse {
			name = "sparse"
		}
		t.Run(name, func(t *testing.T) { testAggregateGeoNearHintedCompoundVersion1(t, sparse) })
	}
}

func testAggregateGeoNearHintedCompoundVersion1(t *testing.T, sparse bool) {
	t.Helper()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"other", 1}})
	require.NoError(t, err)
	const index = "legacy_geo"
	err = collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{
		bson.D{{"name", index}, {"key", bson.D{{"tag", 1}, {"point", "2dsphere"}}}, {"2dsphereIndexVersion", 1}, {"sparse", sparse}},
	}}}).Err()
	require.NoError(t, err)
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	for _, entry := range indexes {
		if entry["name"] == index {
			require.EqualValues(t, 1, entry["2dsphereIndexVersion"])
			if sparse {
				require.Equal(t, true, entry["sparse"])
			}
		}
	}

	for _, point := range []any{nil, bson.A{}} {
		_, err = collection.InsertOne(ctx, bson.D{{"tag", 2}, {"point", point}})
		var serverErr mongo.ServerError
		require.ErrorAs(t, err, &serverErr)
		require.True(t, serverErr.HasErrorCode(16755), "%v", err)
	}

	spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}}
	command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}, {"hint", index}}
	err = collection.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "queryPlanner"}}).Err()
	require.NoError(t, err)
	err = collection.Database().RunCommand(ctx, command).Err()
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 9911902, commandErr.Code)
}

func TestSphereIndexVersion1GeometryTypes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	create := func() error {
		return collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{
			bson.D{{"name", "legacy_geo"}, {"key", bson.D{{"point", "2dsphere"}}}, {"2dsphereIndexVersion", 1}},
		}}}).Err()
	}

	pair := bson.A{1, 0}
	line := bson.A{pair, bson.A{2, 0}}
	ring := bson.A{pair, bson.A{2, 0}, bson.A{2, 1}, pair}
	polygon := bson.A{ring}
	multiPoint := bson.D{{"type", "MultiPoint"}, {"coordinates", line}}
	insert, err := collection.InsertOne(ctx, bson.D{{"point", multiPoint}})
	require.NoError(t, err)
	var commandErr mongo.CommandError
	require.ErrorAs(t, create(), &commandErr)
	require.EqualValues(t, 16755, commandErr.Code)
	_, err = collection.DeleteOne(ctx, bson.D{{"_id", insert.InsertedID}})
	require.NoError(t, err)
	require.NoError(t, create())
	_, err = collection.InsertOne(ctx, bson.D{{"point", pair}})
	require.NoError(t, err)

	for _, test := range []struct {
		kind        string
		coordinates any
		valid       bool
	}{
		{"Point", pair, true},
		{"LineString", line, true},
		{"Polygon", polygon, true},
		{"MultiPoint", line, false},
		{"MultiLineString", bson.A{line}, false},
		{"MultiPolygon", bson.A{polygon}, false},
		{"GeometryCollection", nil, false},
	} {
		t.Run(test.kind, func(t *testing.T) {
			geometry := bson.D{{"type", test.kind}, {"coordinates", test.coordinates}}
			if test.kind == "GeometryCollection" {
				geometry = bson.D{{"type", test.kind}, {"geometries", bson.A{bson.D{{"type", "Point"}, {"coordinates", pair}}}}}
			}
			_, err := collection.InsertOne(ctx, bson.D{{"point", geometry}})
			if test.valid {
				require.NoError(t, err)
				return
			}
			var serverErr mongo.ServerError
			require.ErrorAs(t, err, &serverErr)
			require.True(t, serverErr.HasErrorCode(16755), "%v", err)
		})
	}
}

func TestPlanarIndexInvalidLocationCodes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, test := range []struct {
		name  string
		value any
		code  int32
	}{
		{"bounds", bson.A{11, 0}, 13027},
		{"missingCoordinate", bson.A{0}, 13068},
		{"stringCoordinate", bson.A{0, "x"}, 13026},
		{"nonfinite", bson.A{0, math.NaN()}, 13027},
		{"scalar", 1, 0},
		{"emptyObject", bson.D{}, 0},
		{"geoJSON", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}, 16804},
		{"mixedLocations", bson.A{bson.A{0, 0}, 1}, 16804},
		{"nestedLocations", bson.A{bson.A{bson.A{0, 0}}}, 13068},
		{"firstString", bson.A{"x", 0}, 16804},
		{"namedLocations", bson.D{{"a", bson.A{0, 0}}, {"b", bson.A{1, 0}}}, 0},
		{"emptyMember", bson.A{bson.A{}, bson.A{1, 0}}, 0},
		{"nullMember", bson.A{bson.A{0, 0}, nil}, 16804},
	} {
		t.Run(test.name, func(t *testing.T) {
			id, err := collection.InsertOne(ctx, bson.D{{"point", test.value}})
			require.NoError(t, err)
			index := mongo.IndexModel{Keys: bson.D{{"point", "2d"}}, Options: options.Index().SetMin(-10).SetMax(10)}
			name, err := collection.Indexes().CreateOne(ctx, index)
			if test.code == 0 {
				require.NoError(t, err)
			} else {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, test.code, commandErr.Code)
			}
			_, err = collection.DeleteOne(ctx, bson.D{{"_id", id.InsertedID}})
			require.NoError(t, err)
			if name == "" {
				name, err = collection.Indexes().CreateOne(ctx, index)
				require.NoError(t, err)
			}
			_, err = collection.InsertOne(ctx, bson.D{{"point", test.value}})
			if test.code == 0 {
				require.NoError(t, err)
			} else {
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(int(test.code)), "%v", err)
			}
			_, err = collection.DeleteMany(ctx, bson.D{})
			require.NoError(t, err)
			_, err = collection.Indexes().DropOne(ctx, name)
			require.NoError(t, err)
		})
	}
}

func TestAggregateGeoNearNamedPlanarLocations(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	nearest := bson.D{{"x", 1}, {"y", 0}}
	locations := bson.D{{"far", bson.A{4, 0}}, {"near", nearest}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "named"}, {"point", locations}},
		bson.D{{"_id", "arrays"}, {"point", bson.D{{"first", bson.A{1, 0}}, {"second", bson.A{3, 0}}}}},
		bson.D{{"_id", "list"}, {"point", bson.A{bson.A{4, 0}, nearest}}},
		bson.D{{"_id", "pair"}, {"point", bson.D{{"x", 2}, {"y", 0}}}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2d"}}})
	require.NoError(t, err)
	for _, spherical := range []bool{false, true} {
		spec := bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"}, {"includeLocs", "location"}, {"spherical", spherical}}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
		require.NoError(t, err)
		var rows []struct {
			ID       string `bson:"_id"`
			Distance float64
			Location bson.D
		}
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2, "spherical=%v", spherical)
		require.Equal(t, "list", rows[0].ID)
		require.Equal(t, "pair", rows[1].ID)
		require.Equal(t, bson.D{{"x", int32(1)}, {"y", int32(0)}}, rows[0].Location)
		unit := 1.0
		if spherical {
			unit = math.Pi / 180
		}
		require.InDelta(t, unit, rows[0].Distance, 1e-8)
		require.InDelta(t, 2*unit, rows[1].Distance, 1e-8)
	}
}

func TestAggregateGeoNearSphericalPlanarStoredBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "valid"}, {"point", bson.A{1, 0}}},
		bson.D{{"_id", "outside"}, {"point", bson.A{200, 0}}},
		bson.D{{"_id", "mixed"}, {"point", bson.A{bson.A{0, 100}, bson.A{2, 0}}}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"point", "2d"}}, Options: options.Index().SetMin(-300).SetMax(300),
	})
	require.NoError(t, err)
	for _, test := range []struct {
		name        string
		spherical   bool
		maxDistance float64
		ids         []string
	}{
		{"planarShort", false, 0.1, nil},
		{"planarWide", false, 400, []string{"valid", "mixed", "outside"}},
		{"sphericalShort", true, 0.1, []string{"valid", "mixed"}},
		{"sphericalWide", true, 400, []string{"valid", "mixed"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.A{0, 0}}, {"distanceField", "distance"},
				{"includeLocs", "location"}, {"spherical", test.spherical}, {"maxDistance", test.maxDistance}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			require.NoError(t, err)
			var rows []struct {
				ID       string `bson:"_id"`
				Distance float64
				Location []int
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, len(test.ids))
			unit := 1.0
			if test.spherical {
				unit = math.Pi / 180
			}
			degrees := []int{1, 2, 200}
			for i, row := range rows {
				require.Equal(t, test.ids[i], row.ID)
				require.InDelta(t, float64(degrees[i])*unit, row.Distance, 1e-8)
				require.Equal(t, []int{degrees[i], 0}, row.Location)
			}
		})
	}
}

func TestAggregateGeoNearPlanarRoundedBoundary(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "axis-max"}, {"point", bson.A{54.001, 0}}},
		bson.D{{"_id", "just-outside"}, {"point", bson.A{math.Nextafter(54.001, 55), 0}}},
		bson.D{{"_id", "axis-min"}, {"point", bson.A{0, 0.001}}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2d"}}})
	require.NoError(t, err)
	for _, test := range []struct {
		name    string
		origin  bson.A
		minimum float64
		maximum float64
		ids     []string
	}{
		{"maximum", bson.A{54, 0}, 0, 0.001, []string{"axis-max"}},
		{"matchingBounds", bson.A{54, 0}, 0.001, 0.001, []string{"axis-max"}},
		{"minimum", bson.A{54, 0}, 0.001, 1, []string{"axis-max", "just-outside"}},
		{"vertical", bson.A{0, 0}, 0.001, 0.001, []string{"axis-min"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", test.origin}, {"distanceField", "distance"},
				{"minDistance", test.minimum}, {"maxDistance", test.maximum}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, len(test.ids))
			for i, row := range rows {
				require.Equal(t, test.ids[i], row["_id"])
			}
			if test.ids[0] == "axis-max" {
				require.Less(t, rows[0]["distance"], 0.001)
			}
		})
	}
}

func TestGeoWithinPlanarRoundedBoundary(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	const center, radius = 54.0, 0.002
	upper := center + radius
	lower := center - radius
	require.Greater(t, upper-center, radius)
	require.Greater(t, center-lower, radius)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "east"}, {"point", bson.A{upper, center}}},
		bson.D{{"_id", "west"}, {"point", bson.A{lower, center}}},
		bson.D{{"_id", "north"}, {"point", bson.A{center, upper}}},
		bson.D{{"_id", "south"}, {"point", bson.A{center, lower}}},
		bson.D{{"_id", "outside"}, {"point", bson.A{math.Nextafter(upper, math.Inf(1)), center}}},
		bson.D{{"_id", "diagonal"}, {"point", bson.A{upper, upper}}},
	})
	require.NoError(t, err)
	filter := bson.D{{"point", bson.D{{"$geoWithin", bson.D{{"$center", bson.A{bson.A{center, center}, radius}}}}}}}
	check := func(cursor *mongo.Cursor, err error) {
		t.Helper()
		require.NoError(t, err)
		var rows []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []string
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		require.ElementsMatch(t, []string{"east", "west", "north", "south"}, ids)
	}
	check(collection.Find(ctx, filter))
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2d"}}})
	require.NoError(t, err)
	check(collection.Find(ctx, filter))
	check(collection.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}}))
}

func TestGeoWithinCircleRadius(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "origin"}, {"point", bson.A{0, 0}}},
		bson.D{{"_id", "far"}, {"point", bson.A{180, 0}}},
		bson.D{{"_id", "planarOnly"}, {"point", bson.A{300, 0}}},
	})
	require.NoError(t, err)
	decimalInfinity, err := primitive.ParseDecimal128("Infinity")
	require.NoError(t, err)
	for _, shape := range []string{"$center", "$centerSphere"} {
		t.Run(shape, func(t *testing.T) {
			unbounded := []string{"origin", "far"}
			finite := []string{"origin", "far"}
			if shape == "$center" {
				unbounded = append(unbounded, "planarOnly")
				finite = []string{"origin"}
			}
			for _, test := range []struct {
				name   string
				radius any
				ids    []string
			}{
				{"infinity", math.Inf(1), unbounded},
				{"decimalInfinity", decimalInfinity, unbounded},
				{"finite", math.Pi, finite},
				{"negativeInfinity", math.Inf(-1), nil},
				{"nan", math.NaN(), nil},
				{"negative", -1, nil},
				{"string", "1", nil},
				{"null", nil, nil},
			} {
				t.Run(test.name, func(t *testing.T) {
					filter := bson.D{{"point", bson.D{{"$geoWithin", bson.D{{shape, bson.A{bson.A{0, 0}, test.radius}}}}}}}
					check := func(cursor *mongo.Cursor, err error) {
						t.Helper()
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
					}
					check(collection.Find(ctx, filter))
					check(collection.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}}))
				})
			}
		})
	}
}

func TestGeoWithinLegacyOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "inside"}, {"point", bson.A{1, 0}}},
		bson.D{{"_id", "outside"}, {"point", bson.A{4, 0}}},
	})
	require.NoError(t, err)
	center := bson.E{Key: "$center", Value: bson.A{bson.A{0, 0}, 2}}
	for _, test := range []struct {
		name   string
		shape  bson.D
		modern string
		legacy string
	}{
		{"first", bson.D{{"$uniqueDocs", true}, center}, "inside", "inside"},
		{"last", bson.D{center, {"$uniqueDocs", false}}, "", "inside"},
		{"arbitraryValue", bson.D{center, {"$uniqueDocs", bson.D{{"unused", true}}}}, "", "inside"},
		{"alone", bson.D{{"$uniqueDocs", true}}, "", ""},
		{"unknown", bson.D{center, {"$unused", false}}, "", ""},
		{"multiple", bson.D{center, {"$box", bson.A{bson.A{3, -1}, bson.A{5, 1}}}}, "", "outside"},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, syntax := range []struct{ operator, id string }{
				{"$geoWithin", test.modern},
				{"$within", test.legacy},
			} {
				filter := bson.D{{"point", bson.D{{syntax.operator, test.shape}}}}
				check := func(cursor *mongo.Cursor, err error) {
					t.Helper()
					if syntax.id == "" {
						var commandErr mongo.CommandError
						require.ErrorAs(t, err, &commandErr, syntax.operator)
						require.EqualValues(t, 2, commandErr.Code, syntax.operator)
						return
					}
					require.NoError(t, err, syntax.operator)
					var rows []bson.M
					require.NoError(t, cursor.All(ctx, &rows))
					require.Len(t, rows, 1)
					require.Equal(t, syntax.id, rows[0]["_id"])
				}
				check(collection.Find(ctx, filter))
				check(collection.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}}))
			}
		})
	}
}

func TestGeoIntersectsLegacyOptions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{1, 0}}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "matching"}, {"point", point}})
	require.NoError(t, err)
	geometry := bson.E{Key: "$geometry", Value: point}
	for _, test := range []struct {
		name  string
		shape bson.D
		valid bool
	}{
		{"first", bson.D{{"$uniqueDocs", true}, geometry}, true},
		{"last", bson.D{geometry, {"$uniqueDocs", false}}, true},
		{"alone", bson.D{{"$uniqueDocs", true}}, false},
		{"unknown", bson.D{{"$unused", false}, geometry}, false},
		{"legacyShape", bson.D{{"$center", bson.A{bson.A{1, 0}, 1}}}, false},
		{"legacyPoint", bson.D{{"$geometry", bson.A{1, 0}}}, true},
		{"legacyPointObject", bson.D{{"$geometry", bson.D{{"x", 1}, {"y", 0}}}}, true},
		{"legacyPointExtra", bson.D{{"$geometry", bson.A{1, 0, 7}}}, false},
		{"legacyPointOutside", bson.D{{"$geometry", bson.A{181, 0}}}, false},
		{"nestedGeometryCollection", bson.D{{"$geometry", bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A{
			bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A{point}}},
		}}}}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			filter := bson.D{{"point", bson.D{{"$geoIntersects", test.shape}}}}
			check := func(cursor *mongo.Cursor, err error) {
				t.Helper()
				if !test.valid {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.EqualValues(t, 2, commandErr.Code)
					return
				}
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cursor.All(ctx, &rows))
				require.Len(t, rows, 1)
				require.Equal(t, "matching", rows[0]["_id"])
			}
			check(collection.Find(ctx, filter))
			check(collection.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}}))
		})
	}
}

func TestGeoIntersectsLegacySphericalCircle(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	line := bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{-1, 0}, bson.A{1, 0}}}}
	polygon := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{bson.A{bson.A{-1, -1}, bson.A{1, -1}, bson.A{0, 1}, bson.A{-1, -1}}}}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"location", bson.A{0, 0}}},
		bson.D{{"location", point}},
		bson.D{{"location", line}},
		bson.D{{"location", polygon}},
		bson.D{{"location", bson.D{{"type", "GeometryCollection"}, {"geometries", bson.A{point, line, polygon}}}}},
	})
	require.NoError(t, err)
	cap := bson.E{Key: "$centerSphere", Value: bson.A{bson.A{0, 0}, 0.1}}
	geometry := bson.E{Key: "$geometry", Value: point}
	filter := func(operands bson.D) bson.D {
		return bson.D{{"location", bson.D{{"$geoIntersects", operands}}}}
	}
	for _, test := range []struct {
		name     string
		operands bson.D
		matches  bool
		code     int32
	}{
		{"zero", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, 0}}}, false, 0},
		{"small", bson.D{cap}, false, 0},
		{"wholeSphere", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, math.Pi}}}, false, 0},
		{"infinity", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, math.Inf(1)}}}, false, 0},
		{"negative", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, -1}}}, false, 2},
		{"outOfRange", bson.D{{"$centerSphere", bson.A{bson.A{181, 0}, 1}}}, false, 2},
		{"geometryLast", bson.D{cap, geometry}, true, 0},
		{"circleLast", bson.D{geometry, cap}, false, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			count, err := collection.CountDocuments(ctx, filter(test.operands))
			if test.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, test.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			if test.matches {
				require.Positive(t, count)
			} else {
				require.Zero(t, count)
			}
		})
	}
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	count, err := collection.CountDocuments(ctx, filter(bson.D{cap}))
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestAggregateGeoNearGeoJSONPointCoordinateObject(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	stored := bson.D{{"type", "Point"}, {"coordinates", bson.D{{"x", 1}, {"y", 0}, {"extra", "legacy"}}}}
	_, err := collection.InsertOne(ctx, bson.D{{"location", stored}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"location", "2dsphere"}}})
	require.NoError(t, err)
	for _, coords := range []any{bson.A{0, 0}, bson.D{{"x", 0}, {"y", 0}}} {
		spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", coords}}}, {"distanceField", "distance"}, {"includeLocs", "point"}}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.InDelta(t, 6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
		require.Equal(t, rows[0]["location"], rows[0]["point"])
	}
}

func TestAggregateGeoNearPartialCircle(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	circle := func(radius float64) bson.D {
		return bson.D{{"scope", bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, radius}}}}}}}
	}
	_, err := collection.InsertOne(ctx, bson.D{{"scope", bson.A{1, 0}}, {"location", bson.A{1, 0}}})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetPartialFilterExpression(circle(0.1)),
	})
	require.NoError(t, err)
	for _, radius := range []float64{0.05, 0.1, 0.2} {
		spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"key", "location"}, {"distanceField", "distance"}, {"query", circle(radius)}}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(name))
		if radius != 0.1 {
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 291, commandErr.Code)
			continue
		}
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
	}
}

func TestAggregateGeoNearPartialPolygon(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	polygon := func(minimum, maximum int) bson.D {
		ring := bson.A{bson.A{minimum, minimum}, bson.A{maximum, minimum}, bson.A{maximum, maximum}, bson.A{minimum, maximum}, bson.A{minimum, minimum}}
		geometry := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{ring}}}
		return bson.D{{"scope", bson.D{{"$geoWithin", bson.D{{"$geometry", geometry}}}}}}
	}
	_, err := collection.InsertOne(ctx, bson.D{{"scope", bson.A{1, 1}}, {"location", bson.A{1, 0}}})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetPartialFilterExpression(polygon(-5, 5)),
	})
	require.NoError(t, err)
	for _, bounds := range [][2]int{{0, 3}, {-5, 5}, {-10, 10}, {5, 10}} {
		spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"key", "location"}, {"distanceField", "distance"}, {"query", polygon(bounds[0], bounds[1])}}
		cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(name))
		if bounds == [2]int{-10, 10} || bounds == [2]int{5, 10} {
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.EqualValues(t, 291, commandErr.Code)
			continue
		}
		require.NoError(t, err, "bounds %v", bounds)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
	}
}

func TestAggregateGeoNearPartialMultiPolygon(t *testing.T) {
	t.Parallel()
	t.Run("simple", func(t *testing.T) { testAggregateGeoNearPartialMultiPolygon(t, nil) })
	t.Run("collated", func(t *testing.T) {
		testAggregateGeoNearPartialMultiPolygon(t, &options.Collation{Locale: "en", Strength: 2})
	})
}

func testAggregateGeoNearPartialMultiPolygon(t *testing.T, collation *options.Collation) {
	t.Helper()
	ctx, collection := setup.Setup(t)
	ring := func(minimum, maximum int) bson.A {
		return bson.A{bson.A{minimum, minimum}, bson.A{maximum, minimum}, bson.A{maximum, maximum}, bson.A{minimum, maximum}, bson.A{minimum, minimum}}
	}
	polygon := func(minimum, maximum int) bson.A { return bson.A{ring(minimum, maximum)} }
	filter := func(kind string, coords bson.A) bson.D {
		return bson.D{{"scope", bson.D{{"$geoWithin", bson.D{{"$geometry", bson.D{{"type", kind}, {"coordinates", coords}}}}}}}}
	}
	_, err := collection.InsertOne(ctx, bson.D{{"scope", bson.A{3, 3}}, {"location", bson.A{1, 0}}})
	require.NoError(t, err)
	for _, test := range []struct {
		name           string
		partial, query bson.D
		eligible       bool
	}{
		{"multiInPolygon", filter("Polygon", polygon(-10, 10)), filter("MultiPolygon", bson.A{polygon(1, 4), polygon(-4, -1)}), true},
		{"polygonInMulti", filter("MultiPolygon", bson.A{polygon(-10, -5), polygon(1, 10)}), filter("Polygon", polygon(2, 4)), true},
		{"multiInMulti", filter("MultiPolygon", bson.A{polygon(-10, -5), polygon(1, 10)}), filter("MultiPolygon", bson.A{polygon(2, 4), polygon(-9, -6)}), true},
		{"componentOutside", filter("MultiPolygon", bson.A{polygon(-10, -5), polygon(1, 10)}), filter("MultiPolygon", bson.A{polygon(2, 4), polygon(11, 12)}), false},
		{"insideHole", filter("Polygon", bson.A{ring(-10, 10), ring(1, 5)}), filter("Polygon", polygon(2, 4)), false},
		{"enclosesHole", filter("Polygon", bson.A{ring(-10, 10), ring(1, 5)}), filter("Polygon", polygon(0, 7)), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetPartialFilterExpression(test.partial).SetCollation(collation),
			})
			require.NoError(t, err)
			defer func() {
				_, err := collection.Indexes().DropOne(ctx, name)
				require.NoError(t, err)
			}()
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"key", "location"}, {"distanceField", "distance"}, {"query", test.query}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(name))
			if !test.eligible {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 291, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
		})
	}
}

func TestAggregateGeoNearPartialStrictWinding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	polygon := func(minimum, maximum int, winding string) bson.D {
		ring := bson.A{bson.A{minimum, minimum}, bson.A{maximum, minimum}, bson.A{maximum, maximum}, bson.A{minimum, maximum}, bson.A{minimum, minimum}}
		if winding == "large" {
			ring[1], ring[3] = ring[3], ring[1]
		}
		geometry := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{ring}}}
		if winding != "" {
			geometry = append(geometry, bson.E{Key: "crs", Value: bson.D{
				{"type", "name"}, {"properties", bson.D{{"name", "urn:x-mongodb:crs:strictwinding:EPSG:4326"}}},
			}})
		}
		return bson.D{{"scope", bson.D{{"$geoWithin", bson.D{{"$geometry", geometry}}}}}}
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "inside"}, {"scope", bson.A{1, 1}}, {"location", bson.A{1, 0}}},
		bson.D{{"_id", "outside"}, {"scope", bson.A{30, 30}}, {"location", bson.A{2, 0}}},
	})
	require.NoError(t, err)
	for _, test := range []struct {
		name           string
		partial, query bson.D
		identical      bool
	}{
		{"strictInsideDefault", polygon(-5, 5, ""), polygon(-2, 2, "small"), false},
		{"defaultInsideStrict", polygon(-5, 5, "small"), polygon(-2, 2, ""), false},
		{"strictInsideStrict", polygon(-5, 5, "small"), polygon(-2, 2, "small"), false},
		{"largeStrictInsideLargeStrict", polygon(-2, 2, "large"), polygon(-5, 5, "large"), false},
		{"smallDefaultInsideLargeStrict", polygon(-2, 2, "large"), polygon(20, 40, ""), false},
		{"sameLargeStrict", polygon(-2, 2, "large"), polygon(-2, 2, "large"), true},
	} {
		t.Run(test.name, func(t *testing.T) {
			name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetPartialFilterExpression(test.partial),
			})
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := collection.Indexes().DropOne(ctx, name)
				require.NoError(t, err)
			})
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"key", "location"}, {"distanceField", "distance"}, {"query", test.query}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(name))
			if !test.identical {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 7323500, commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, "outside", rows[0]["_id"])
		})
	}
}

func TestAggregateGeoNearPartialPlanarRegion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	filter := func(kind string, min, max int) bson.D {
		corners := bson.A{bson.A{min, min}, bson.A{max, max}}
		if kind == "$polygon" {
			corners = bson.A{bson.A{min, min}, bson.A{max, min}, bson.A{max, max}, bson.A{min, max}}
		}
		return bson.D{{"scope", bson.D{{"$geoWithin", bson.D{{kind, corners}}}}}}
	}
	_, err := collection.InsertOne(ctx, bson.D{{"scope", bson.A{1, 1}}, {"location", bson.A{1, 0}}})
	require.NoError(t, err)
	for _, partialShape := range []string{"$box", "$polygon"} {
		t.Run(partialShape, func(t *testing.T) {
			name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
				Keys: bson.D{{"location", "2dsphere"}}, Options: options.Index().SetPartialFilterExpression(filter(partialShape, -5, 5)),
			})
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := collection.Indexes().DropOne(ctx, name)
				require.NoError(t, err)
			})
			for _, queryShape := range []string{"$box", "$polygon"} {
				spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"key", "location"}, {"distanceField", "distance"}, {"query", filter(queryShape, -2, 2)}}
				_, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(name))
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 291, commandErr.Code, "%s filter and %s query", partialShape, queryShape)
			}
		})
	}
}

func TestAggregateGeoNearCompoundSpatialPrefix(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"scope", bson.A{1, 0}}, {"location", bson.A{2, 0}}})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"scope", "2dsphere"}, {"location", "2dsphere"}}})
	require.NoError(t, err)

	polygon := bson.D{{"type", "Polygon"}, {"coordinates", bson.A{bson.A{bson.A{-2, -2}, bson.A{2, -2}, bson.A{2, 2}, bson.A{-2, 2}, bson.A{-2, -2}}}}}
	for _, test := range []struct {
		name      string
		predicate bson.D
		eligible  bool
	}{
		{"polygon", bson.D{{"$geoWithin", bson.D{{"$geometry", polygon}}}}, true},
		{"circle", bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, 0.1}}}}}, true},
		{"planar", bson.D{{"$geoWithin", bson.D{{"$center", bson.A{bson.A{0, 0}, 2}}}}}, false},
		{"intersects", bson.D{{"$geoIntersects", bson.D{{"$geometry", polygon}}}}, true},
		{"equal", bson.D{{"$eq", bson.A{1, 0}}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"key", "location"}, {"distanceField", "distance"}, {"query", bson.D{{"scope", test.predicate}}}}
			for _, hint := range []any{nil, name} {
				opts := options.Aggregate().SetHint(hint)
				cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, opts)
				if !test.eligible {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					code := int32(291)
					if hint != nil {
						code = 9911902
					}
					require.Equal(t, code, commandErr.Code)
					continue
				}
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cursor.All(ctx, &rows))
				require.Len(t, rows, 1)
				require.InDelta(t, 2*6_378_100*math.Pi/180, rows[0]["distance"], 1e-6)
			}
		})
	}
}

func TestAggregateGeoNearQueryValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	require.NoError(t, collection.Database().CreateCollection(ctx, collection.Name()))
	for _, indexed := range []bool{false, true} {
		if indexed {
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
			require.NoError(t, err)
		}
		for _, test := range []struct {
			name  string
			query bson.D
			code  int32
		}{
			{"circle", bson.D{{"scope", bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, -1}}}}}}}, 2},
			{"nested", bson.D{{"$or", bson.A{bson.D{{"scope", 1}}, bson.D{{"scope", bson.D{{"$geoIntersects", bson.D{{"$geometry", bson.A{0}}}}}}}}}}, 2},
			{"unknown", bson.D{{"scope", bson.D{{"$unknown", 1}}}}, 2},
			{"text", bson.D{{"$text", bson.D{{"$search", "word"}}}}, 27},
			{"expr", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$scope", "$$missing"}}}}}, 17276},
			{"nestedExpr", bson.D{{"$or", bson.A{bson.D{{"scope", 1}}, bson.D{{"$expr", bson.D{{"$eq", bson.A{"$scope", "$$missing"}}}}}}}}, 17276},
		} {
			for _, explicit := range []bool{false, true} {
				spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}}, {"distanceField", "distance"}, {"query", test.query}}
				if explicit {
					spec = append(spec, bson.E{Key: "key", Value: "point"})
				}
				command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
				for _, request := range []bson.D{command, {{"explain", command}, {"verbosity", "queryPlanner"}}} {
					err := collection.Database().RunCommand(ctx, request).Err()
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					code := test.code
					if !indexed && !explicit {
						code = 27
					}
					require.Equal(t, code, commandErr.Code, "%s indexed=%v explicit=%v mode=%s", test.name, indexed, explicit, request[0].Key)
				}
			}
		}
	}
}

func TestAggregateGeoNearTextIndexConflict(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"point", bson.A{1, 0}}, {"body", "needle"}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
	require.NoError(t, err)

	for _, hidden := range []bool{false, true} {
		name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"body", "text"}}, Options: options.Index().SetHidden(hidden),
		})
		require.NoError(t, err)
		for _, test := range []struct {
			operand any
			code    int32
		}{{bson.D{{"$search", "needle"}}, 2}, {1, 2}, {bson.D{}, 4}} {
			spec := bson.D{{"near", bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}},
				{"key", "point"}, {"distanceField", "distance"}, {"query", bson.D{{"$text", test.operand}}}}
			command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
			for _, request := range []bson.D{command, {{"explain", command}, {"verbosity", "queryPlanner"}}} {
				err := collection.Database().RunCommand(ctx, request).Err()
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, test.code, commandErr.Code, "hidden=%v mode=%s", hidden, request[0].Key)
			}
		}
		_, err = collection.Indexes().DropOne(ctx, name)
		require.NoError(t, err)
	}
}

func TestAggregateGeoNearOriginValidationOrder(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	require.NoError(t, collection.Database().CreateCollection(ctx, collection.Name()))
	for _, indexed := range []bool{false, true} {
		if indexed {
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"point", "2dsphere"}}})
			require.NoError(t, err)
		}
		for _, test := range []struct {
			name      string
			near      any
			spherical bool
		}{
			{"badCoordinate", bson.D{{"type", "Point"}, {"coordinates", bson.A{181, 0}}}, false},
			{"badShape", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{0, 0}, bson.A{1, 0}}}}, false},
			{"badPair", bson.A{0}, false},
			{"sphericalOutOfBounds", bson.A{181, 0}, true},
			{"legacyOutOfBounds", bson.A{181, 0}, false},
		} {
			for _, explicit := range []bool{false, true} {
				spec := bson.D{{"near", test.near}, {"distanceField", "distance"}, {"spherical", test.spherical}}
				if explicit {
					spec = append(spec, bson.E{Key: "key", Value: "point"})
				}
				command := bson.D{{"aggregate", collection.Name()}, {"pipeline", bson.A{bson.D{{"$geoNear", spec}}}}, {"cursor", bson.D{}}}
				code := int32(2)
				switch {
				case !indexed && !explicit:
					code = 27
				case test.name == "legacyOutOfBounds":
					code = 291
				}
				for _, request := range []bson.D{command, {{"explain", command}, {"verbosity", "queryPlanner"}}} {
					err := collection.Database().RunCommand(ctx, request).Err()
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, code, commandErr.Code, "%s indexed=%v explicit=%v mode=%s", test.name, indexed, explicit, request[0].Key)
				}
			}
		}
	}
}

func TestGeoLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	point := func(x float64) bson.M { return bson.M{"type": "Point", "coordinates": bson.A{x, 0}} }
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "loc": point(0), "label": "ecole", "status": "open2"},
		bson.M{"_id": 2, "loc": point(1), "label": "École", "status": "OPEN10"},
		bson.M{"_id": 3, "loc": point(2), "label": "ECOLE", "status": "Open11"},
		bson.M{"_id": 4, "loc": point(3), "label": "other", "status": "Open11"},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"loc", "2dsphere"}}, Options: options.Index().SetName("active").SetCollation(locale).SetPartialFilterExpression(bson.M{"status": bson.M{"$gte": "open10"}})})
	require.NoError(t, err)
	bound := bson.M{"$gte": "OPEN10"}
	query := bson.M{"label": "ecole", "status": bound, "$expr": bson.M{"$eq": bson.A{"É", "e"}}}
	spec := bson.M{"near": point(0), "key": "loc", "distanceField": "distance", "spherical": true, "query": query}
	collation := bson.M{"locale": "en", "strength": 1, "numericOrdering": true}
	cmd := bson.D{{"aggregate", c.Name()}, {"pipeline", bson.A{bson.M{"$geoNear": spec}}}, {"cursor", bson.M{}}, {"collation", collation}, {"hint", "active"}}
	type row struct{ Label string }
	var result struct{ Cursor struct{ FirstBatch []row } }
	require.NoError(t, c.Database().RunCommand(ctx, cmd).Decode(&result))
	want := []row{{"École"}, {"ECOLE"}}
	require.Equal(t, want, result.Cursor.FirstBatch)
	for _, op := range []string{"$near", "$nearSphere"} {
		cur, err := c.Find(ctx, bson.M{"loc": bson.M{op: bson.M{"$geometry": point(0)}}, "label": "ecole", "status": bound}, options.Find().SetCollation(locale))
		require.NoError(t, err)
		var got []row
		require.NoError(t, cur.All(ctx, &got))
		require.Equal(t, want, got)
	}
	for _, mode := range []string{"aggregate", "queryPlanner", "executionStats"} {
		request := cmd
		if mode != "aggregate" {
			request = bson.D{{"explain", cmd}, {"verbosity", mode}}
		}
		require.NoError(t, c.Database().RunCommand(ctx, request).Err(), mode)
		for _, tc := range []struct {
			strength int
			lower    string
		}{{2, "open10"}, {1, "OPEN2"}} {
			collation["strength"], bound["$gte"] = tc.strength, tc.lower
			var ce mongo.CommandError
			require.ErrorAs(t, c.Database().RunCommand(ctx, request).Err(), &ce, mode)
			require.Equal(t, int32(291), ce.Code, mode)
		}
		collation["strength"], bound["$gte"] = 1, "OPEN10"
	}
}
