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
	"errors"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// listIndexByName returns the listIndexes document for the index with the given name.
func listIndexByName(t *testing.T, ctx context.Context, collection *mongo.Collection, name string) bson.M {
	t.Helper()

	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)

	var indexes []bson.D
	require.NoError(t, cursor.All(ctx, &indexes))

	for _, idx := range indexes {
		m := idx.Map()
		if m["name"] == name {
			return m
		}
	}

	return nil
}

// TestCreateIndexesOptions verifies that FerretDB accepts, stores and reports the hidden,
// collation, partialFilterExpression and 2dsphere index options through listIndexes, while
// still rejecting options that remain unimplemented and malformed option values.
//
// Note: these options are accepted and round-tripped only. FerretDB does not hide indexes
// from the planner, does not apply locale-aware collation, does not restrict partial indexes
// and does not support geospatial queries.
func TestCreateIndexesOptions(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	// createIndex is a helper that creates a single index via the raw createIndexes command
	// so tests fully control the option document and can assert exact errors.
	createIndex := func(spec bson.D) error {
		command := bson.D{
			{"createIndexes", collection.Name()},
			{"indexes", bson.A{spec}},
		}

		var res bson.D

		return collection.Database().RunCommand(ctx, command).Decode(&res)
	}

	t.Run("Hidden", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, createIndex(bson.D{
			{"key", bson.D{{"h", 1}}},
			{"name", "h_hidden"},
			{"hidden", true},
		}))

		m := listIndexByName(t, ctx, collection, "h_hidden")
		require.NotNil(t, m, "hidden index must be listed")
		assert.Equal(t, true, m["hidden"], "listIndexes must report hidden: true")
	})

	t.Run("HiddenFalseNotReported", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, createIndex(bson.D{
			{"key", bson.D{{"hf", 1}}},
			{"name", "hf_visible"},
			{"hidden", false},
		}))

		m := listIndexByName(t, ctx, collection, "hf_visible")
		require.NotNil(t, m)
		_, ok := m["hidden"]
		assert.False(t, ok, "hidden: false must not be reported")
	})

	t.Run("Collation", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, createIndex(bson.D{
			{"key", bson.D{{"c", 1}}},
			{"name", "c_collation"},
			{"collation", bson.D{{"locale", "en"}, {"strength", int32(2)}}},
		}))

		m := listIndexByName(t, ctx, collection, "c_collation")
		require.NotNil(t, m, "collation index must be listed")

		collation, ok := m["collation"].(bson.D)
		require.True(t, ok, "listIndexes must report the collation document")
		cm := collation.Map()
		assert.Equal(t, "en", cm["locale"])
		assert.EqualValues(t, 2, cm["strength"])
	})

	t.Run("PartialFilterExpression", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, createIndex(bson.D{
			{"key", bson.D{{"p", 1}}},
			{"name", "p_partial"},
			{"partialFilterExpression", bson.D{{"rating", bson.D{{"$gt", int32(5)}}}}},
		}))

		m := listIndexByName(t, ctx, collection, "p_partial")
		require.NotNil(t, m, "partial index must be listed")

		pfe, ok := m["partialFilterExpression"].(bson.D)
		require.True(t, ok, "listIndexes must report partialFilterExpression")

		rating, ok := pfe.Map()["rating"].(bson.D)
		require.True(t, ok, "partialFilterExpression must round-trip the nested document")
		assert.EqualValues(t, 5, rating.Map()["$gt"])
	})

	t.Run("Sphere2D", func(t *testing.T) {
		t.Parallel()

		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{"loc", "2dsphere"}},
		})
		require.NoError(t, err)

		m := listIndexByName(t, ctx, collection, "loc_2dsphere")
		require.NotNil(t, m, "2dsphere index must be listed")

		key, ok := m["key"].(bson.D)
		require.True(t, ok)
		assert.Equal(t, "2dsphere", key.Map()["loc"], "2dsphere key must round-trip")
		assert.EqualValues(t, 3, m["2dsphereIndexVersion"], "2dsphereIndexVersion must be reported")
	})

	t.Run("Sphere2DWithVersion", func(t *testing.T) {
		t.Parallel()

		require.NoError(t, createIndex(bson.D{
			{"key", bson.D{{"geo", "2dsphere"}}},
			{"name", "geo_2dsphere"},
			{"2dsphereIndexVersion", int32(2)},
		}))

		m := listIndexByName(t, ctx, collection, "geo_2dsphere")
		require.NotNil(t, m)
		assert.EqualValues(t, 2, m["2dsphereIndexVersion"], "explicit 2dsphereIndexVersion must round-trip")
	})

	t.Run("LegacyNamespace", func(t *testing.T) {
		t.Parallel()

		// MongoDB 3.x writes `ns` into dumped index metadata. Modern
		// mongorestore may forward it, so accept and discard it like MongoDB.
		require.NoError(t, createIndex(bson.D{
			{"key", bson.D{{"legacy", 1}}},
			{"name", "legacy_1"},
			{"ns", collection.Database().Name() + "." + collection.Name()},
		}))

		m := listIndexByName(t, ctx, collection, "legacy_1")
		require.NotNil(t, m, "legacy index must be created")
		_, ok := m["ns"]
		assert.False(t, ok, "deprecated ns must not become a stored index option")
	})

	// Negative: an option that remains unimplemented must still be rejected.
	t.Run("UnsupportedStorageEngine", func(t *testing.T) {
		t.Parallel()

		err := createIndex(bson.D{
			{"key", bson.D{{"se", 1}}},
			{"name", "se_idx"},
			{"storageEngine", bson.D{{"wiredTiger", bson.D{}}}},
		})
		require.Error(t, err, "storageEngine must still be rejected")

		var ce mongo.CommandError
		require.True(t, errors.As(err, &ce))
		assert.EqualValues(t, 238, ce.Code, "unimplemented option must return NotImplemented (238)")
	})

	t.Run("UnsupportedWildcardProjection", func(t *testing.T) {
		t.Parallel()

		err := createIndex(bson.D{
			{"key", bson.D{{"$**", 1}}},
			{"name", "wp_idx"},
			{"wildcardProjection", bson.D{{"a", int32(1)}}},
		})
		require.Error(t, err, "wildcardProjection must still be rejected")
	})

	// Negative: a malformed option value must be rejected with a type error.
	t.Run("MalformedHidden", func(t *testing.T) {
		t.Parallel()

		err := createIndex(bson.D{
			{"key", bson.D{{"mh", 1}}},
			{"name", "mh_idx"},
			{"hidden", "yes"},
		})
		require.Error(t, err, "non-boolean hidden must be rejected")

		var ce mongo.CommandError
		require.True(t, errors.As(err, &ce))
		assert.EqualValues(t, 14, ce.Code, "malformed hidden must return TypeMismatch (14)")
	})

	t.Run("MalformedCollation", func(t *testing.T) {
		t.Parallel()

		err := createIndex(bson.D{
			{"key", bson.D{{"mc", 1}}},
			{"name", "mc_idx"},
			{"collation", "en"},
		})
		require.Error(t, err, "non-document collation must be rejected")

		var ce mongo.CommandError
		require.True(t, errors.As(err, &ce))
		assert.EqualValues(t, 14, ce.Code, "malformed collation must return TypeMismatch (14)")
	})

	t.Run("UnknownOption", func(t *testing.T) {
		t.Parallel()

		err := createIndex(bson.D{
			{"key", bson.D{{"unknown", 1}}},
			{"name", "unknown_idx"},
			{"notALegacyOption", true},
		})
		require.Error(t, err, "unrelated unknown options must still be rejected")

		var ce mongo.CommandError
		require.True(t, errors.As(err, &ce))
		assert.EqualValues(t, 2, ce.Code, "unknown option must return BadValue (2)")
	})
}

func TestCreateIndexesSphereVersionValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"fixture", true}})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("2.0")
	require.NoError(t, err)
	decimalFraction, err := primitive.ParseDecimal128("2.000000000000000000000000000000001")
	require.NoError(t, err)

	decimalHalf, err := primitive.ParseDecimal128("2.9")
	require.NoError(t, err)

	for _, test := range []struct {
		name    string
		version any
		code    int32
	}{
		{"zero", 0, 67},
		{"negative", -1, 67},
		{"four", 4, 67},
		{"large", int64(1<<32) + 1, 67},
		{"aboveThree", 3.5, 2},
		{"outsideFraction", 4.5, 67},
		{"belowOne", 0.9, 67},
		{"infinity", math.Inf(1), 67},
		{"nan", math.NaN(), 67},
		{"overflow", math.Exp2(63), 67},
		{"decimal", decimal, 0},
		{"decimalFraction", decimalFraction, 0}, {"decimalHalf", decimalHalf, 2},
		{"fraction", 2.5, 2},
		{"wholeDouble", 2.0, 0},
		{"string", "2", 14},
		{"null", nil, 14},
		{"boolean", true, 14},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{
				bson.D{{"name", test.name}, {"key", bson.D{{test.name, "2dsphere"}}}, {"2dsphereIndexVersion", test.version}},
			}}}).Err()
			if test.code == 0 {
				require.NoError(t, err)
				require.EqualValues(t, 2, listIndexByName(t, ctx, collection, test.name)["2dsphereIndexVersion"])
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, test.code, commandErr.Code)
		})
	}
}

func TestCreateIndexesSphereVersionConflict(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	spec := func(name string, version int32) bson.D {
		index := bson.D{{"name", name}, {"key", bson.D{{"location", "2dsphere"}}}}
		if version != 0 {
			index = append(index, bson.E{Key: "2dsphereIndexVersion", Value: version})
		}
		return index
	}
	create := func(indexes ...bson.D) error {
		return collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", indexes}}).Err()
	}

	var commandErr mongo.CommandError
	require.ErrorAs(t, create(spec("geo", 1), spec("geo", 2)), &commandErr)
	require.EqualValues(t, 68, commandErr.Code)
	require.NoError(t, create(spec("geo", 1)))
	require.NoError(t, create(spec("geo", 2)))
	require.NoError(t, create(spec("geo", 0)))
	require.EqualValues(t, 1, listIndexByName(t, ctx, collection, "geo")["2dsphereIndexVersion"])
	require.ErrorAs(t, create(spec("alias", 2)), &commandErr)
	require.EqualValues(t, 85, commandErr.Code)
}

func TestCreateIndexesCompoundSpatialKeyTypes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, test := range []struct {
		name string
		keys bson.D
		code int32
	}{
		{"planarThenScalar", bson.D{{"a", "2d"}, {"b", 1}}, 0},
		{"scalarThenPlanar", bson.D{{"b", 1}, {"a", "2d"}}, 16801},
		{"twoPlanar", bson.D{{"a", "2d"}, {"b", "2d"}}, 16800},
		{"threeComponents", bson.D{{"a", "2d"}, {"b", 1}, {"c", -1}}, 0},
		{"planarThenSphere", bson.D{{"a", "2d"}, {"b", "2dsphere"}}, 67},
		{"sphereThenPlanar", bson.D{{"b", "2dsphere"}, {"a", "2d"}}, 67},
		{"sphereThenText", bson.D{{"a", "2dsphere"}, {"b", "text"}}, 67},
		{"textThenSphere", bson.D{{"b", "text"}, {"a", "2dsphere"}}, 67},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: test.keys, Options: options.Index().SetName(test.name)})
			if test.code == 0 {
				require.NoError(t, err)
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, test.code, commandErr.Code)
		})
	}
}

func TestCreateIndexesSparsePlanar(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"name", "located"}, {"point", bson.A{1, 0}}},
		bson.D{{"name", "missing"}},
		bson.D{{"name", "null"}, {"point", nil}},
		bson.D{{"name", "empty"}, {"point", bson.A{}}},
	})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"point", "2d"}, {"name", 1}}, Options: options.Index().SetSparse(true),
	})
	require.NoError(t, err)
	require.Equal(t, true, listIndexByName(t, ctx, collection, name)["sparse"])

	spec := bson.D{{"near", bson.A{0, 0}}, {"key", "point"}, {"distanceField", "distance"}}
	cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$geoNear", spec}}}, options.Aggregate().SetHint(name))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "located", rows[0]["name"])
	require.EqualValues(t, 1, rows[0]["distance"])
}

func TestCreateIndexesPlanarOptionValues(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"fixture", true}})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("16.5")
	require.NoError(t, err)
	for _, test := range []struct {
		name  string
		extra bson.D
		code  int32
	}{
		{"bitsZero", bson.D{{"bits", 0}}, 72},
		{"bitsNegative", bson.D{{"bits", -1}}, 72},
		{"bitsLarge", bson.D{{"bits", 33}}, 72},
		{"bitsFraction", bson.D{{"bits", 16.5}}, 0},
		{"bitsDecimal", bson.D{{"bits", decimal}}, 0},
		{"bitsString", bson.D{{"bits", "16"}}, 14},
		{"bitsNull", bson.D{{"bits", nil}}, 14},
		{"boundedDecimal", bson.D{{"max", decimal}}, 0},
		{"boundedString", bson.D{{"max", "16"}}, 14},
		{"equal", bson.D{{"min", 5}, {"max", 5}}, 72},
		{"reverse", bson.D{{"min", 10}, {"max", -10}}, 72},
	} {
		t.Run(test.name, func(t *testing.T) {
			spec := append(bson.D{{"name", test.name}, {"key", bson.D{{test.name, "2d"}}}}, test.extra...)
			err := collection.Database().RunCommand(ctx, bson.D{{"createIndexes", collection.Name()}, {"indexes", bson.A{spec}}}).Err()
			if test.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, test.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			index := listIndexByName(t, ctx, collection, test.name)
			if test.name == "boundedDecimal" {
				require.EqualValues(t, 16.5, index["max"])
				_, err = collection.InsertOne(ctx, bson.D{{test.name, bson.A{16.5, 0}}})
				require.NoError(t, err)
				_, err = collection.InsertOne(ctx, bson.D{{test.name, bson.A{17, 0}}})
				require.Error(t, err)
				return
			}
			require.EqualValues(t, 16, index["bits"])
		})
	}
}
