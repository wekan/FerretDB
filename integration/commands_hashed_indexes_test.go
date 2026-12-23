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
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestCommandsHashedIndexes(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite, PostgreSQL, MySQL, or MongoDB")
	}
	ctx, collection := setup.Setup(t)
	key := bson.D{{"nested.value", "hashed"}}
	model := mongo.IndexModel{Keys: key, Options: options.Index().SetName("hashed_value")}
	id := bson.D{{"_id", int32(7)}}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", int32(7)}, {"nested", bson.D{{"value", int32(7)}}}})
	require.NoError(t, err)

	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("unique_hash").SetUnique(true),
	})
	require.Error(t, err)

	name, err := collection.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	require.Equal(t, "hashed_value", name)
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []struct {
		Name string
		Key  bson.D
	}
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	require.Equal(t, key, indexes[1].Key)

	// Both fractions hash to the integer 7, but only the exact match survives.
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(20)}, {"nested", bson.D{{"value", 7.1}}}},
		bson.D{{"_id", int32(21)}, {"nested", bson.D{{"value", 7.9}}}},
	})
	require.NoError(t, err)
	readStats := func() int64 {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$indexStats": bson.M{}},
			bson.M{"$match": bson.M{"name": name}},
		})
		require.NoError(t, err)
		var stats []struct {
			Accesses struct{ Ops int64 }
		}
		require.NoError(t, cursor.All(ctx, &stats))
		require.Len(t, stats, 1)
		return stats[0].Accesses.Ops
	}
	var before int64
	if setup.IsSQLite(t) {
		before = readStats()
	}
	for _, tc := range []struct {
		filter any
		ids    []int32
	}{
		{7.9, []int32{21}},
		{bson.M{"$eq": int64(7)}, []int32{7}},
		{bson.M{"$in": bson.A{7.1, 7.9}}, []int32{20, 21}},
	} {
		cursor, err := collection.Find(ctx, bson.M{"nested.value": tc.filter}, options.Find().SetSort(bson.D{{"_id", 1}}))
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
	}
	if setup.IsSQLite(t) {
		require.Greater(t, readStats(), before)
	}

	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": int32(9)}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", int32(8)}})
	require.NoError(t, err)

	check := func(err error) {
		t.Helper()
		var serverErr mongo.ServerError
		require.ErrorAs(t, err, &serverErr)
		require.True(t, serverErr.HasErrorCode(16766), "%v", err)
	}
	_, err = collection.InsertOne(ctx, bson.D{{"_id", int32(9)}, {"nested", bson.A{bson.D{{"value", int32(1)}}}}})
	check(err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(10)}, {"nested", bson.D{{"value", bson.A{1}}}}},
		bson.D{{"_id", int32(11)}, {"nested", bson.D{{"value", int32(5)}}}},
	}, options.InsertMany().SetOrdered(false))
	check(err)
	require.NoError(t, collection.FindOne(ctx, bson.M{"_id": int32(11)}).Err())

	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": bson.A{1}}})
	check(err)
	require.NoError(t, collection.FindOne(ctx, bson.M{"nested.value": int32(9)}).Err())

	require.NoError(t, collection.Database().RunCommand(ctx, bson.D{
		{"dropIndexes", collection.Name()}, {"index", key},
	}).Err())
	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": bson.A{1}}})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, model)
	check(err)
	_, err = collection.UpdateOne(ctx, id, bson.M{"$set": bson.M{"nested.value": int32(7)}})
	require.NoError(t, err)
	name, err = collection.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	require.Equal(t, "hashed_value", name)
}

func TestCommandsCompoundHashedIndexes(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires SQLite, PostgreSQL, MySQL, or MongoDB")
	}
	ctx, collection := setup.Setup(t)
	key := bson.D{{"tenant", int32(1)}, {"value", "hashed"}, {"rank", int32(-1)}}
	model := mongo.IndexModel{Keys: key, Options: options.Index().SetName("tenant_hash")}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"tenant", "a"}, {"value", 7.1}, {"rank", 2}},
		bson.D{{"_id", int32(2)}, {"tenant", "a"}, {"value", 7.9}, {"rank", 1}},
		bson.D{{"_id", int32(3)}, {"tenant", "b"}, {"value", 7.9}, {"rank", 1}},
	})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	require.Equal(t, "tenant_hash", name)
	cursor, err := collection.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []struct {
		Name string
		Key  bson.D
	}
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	require.Equal(t, key, indexes[1].Key)

	readStats := func() int64 {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$indexStats": bson.M{}},
			bson.M{"$match": bson.M{"name": name}},
		})
		require.NoError(t, err)
		var entries []struct{ Accesses struct{ Ops int64 } }
		require.NoError(t, cursor.All(ctx, &entries))
		require.Len(t, entries, 1)
		return entries[0].Accesses.Ops
	}
	var before int64
	if setup.IsSQLite(t) {
		before = readStats()
	}
	var doc struct {
		ID int32 `bson:"_id"`
	}
	require.NoError(t, collection.FindOne(ctx, bson.M{"tenant": "a", "value": 7.9}).Decode(&doc))
	require.Equal(t, int32(2), doc.ID)
	require.NoError(t, collection.FindOne(ctx, bson.M{"$and": bson.A{
		bson.M{"tenant": "a"},
		bson.M{"$and": bson.A{bson.M{"value": bson.M{"$eq": 7.9}}, bson.M{"rank": 1}}},
	}}).Decode(&doc))
	require.Equal(t, int32(2), doc.ID)

	// A conflicting condition on the same field must still be checked in Go.
	err = collection.FindOne(ctx, bson.M{"$and": bson.A{
		bson.M{"tenant": "a"}, bson.M{"value": 7.9}, bson.M{"value": 7.1},
	}}).Err()
	require.ErrorIs(t, err, mongo.ErrNoDocuments)
	require.NoError(t, collection.FindOne(ctx, bson.M{"$or": bson.A{
		bson.M{"tenant": "missing", "value": 7.1}, bson.M{"_id": int32(3)},
	}}).Decode(&doc))
	require.Equal(t, int32(3), doc.ID)
	cursor, err = collection.Find(ctx, bson.M{"$or": bson.A{
		bson.M{"tenant": "a", "value": 7.1}, bson.M{"tenant": "b", "value": 7.9},
	}}, options.Find().SetSort(bson.D{{"_id", 1}}))
	require.NoError(t, err)
	var branchMatches []struct {
		ID int32 `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &branchMatches))
	require.Len(t, branchMatches, 2)
	require.Equal(t, int32(1), branchMatches[0].ID)
	require.Equal(t, int32(3), branchMatches[1].ID)
	cursor, err = collection.Find(ctx, bson.M{
		"tenant": bson.M{"$in": bson.A{"a", "missing"}}, "value": bson.M{"$in": bson.A{7.9, 8.9}},
	})
	require.NoError(t, err)
	var matches []struct {
		ID int32 `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &matches))
	require.Len(t, matches, 1)
	require.Equal(t, int32(2), matches[0].ID)
	if setup.IsSQLite(t) {
		require.Greater(t, readStats(), before)
	}

	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(4)}, {"tenant", nil}, {"value", 7.9}},
		bson.D{{"_id", int32(5)}, {"value", 7.9}},
		bson.D{{"_id", int32(6)}, {"tenant", nil}, {"value", 7.1}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		prefix any
		ids    []int32
	}{
		{nil, []int32{4, 5}},
		{bson.M{"$eq": nil}, []int32{4, 5}},
		{bson.M{"$in": bson.A{"a", nil}}, []int32{2, 4, 5}},
	} {
		cursor, err = collection.Find(ctx, bson.M{"tenant": tc.prefix, "value": 7.9}, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		matches = nil
		require.NoError(t, cursor.All(ctx, &matches))
		var ids []int32
		for _, match := range matches {
			ids = append(ids, match.ID)
		}
		require.Equal(t, tc.ids, ids)
	}

	const large = int64(9223372036854774784)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(30)}, {"tenant", large}, {"value", 7.9}},
		bson.D{{"_id", int32(31)}, {"tenant", float64(large)}, {"value", 7.9}},
		bson.D{{"_id", int32(32)}, {"tenant", large + 1}, {"value", 7.9}},
		bson.D{{"_id", int32(33)}, {"tenant", int32(0)}, {"value", 7.9}},
		bson.D{{"_id", int32(34)}, {"tenant", math.Copysign(0, -1)}, {"value", 7.9}},
		bson.D{{"_id", int32(35)}, {"tenant", 0.125}, {"value", 7.9}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		prefix any
		ids    []int32
	}{
		{large, []int32{30, 31}},
		{bson.M{"$eq": float64(large)}, []int32{30, 31}},
		{bson.M{"$in": bson.A{int32(0), 0.125}}, []int32{33, 34, 35}},
	} {
		cursor, err = collection.Find(ctx, bson.M{"tenant": tc.prefix, "value": 7.9}, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		matches = nil
		require.NoError(t, cursor.All(ctx, &matches))
		var ids []int32
		for _, match := range matches {
			ids = append(ids, match.ID)
		}
		require.Equal(t, tc.ids, ids)
	}

	date := time.UnixMilli(-1234).UTC()
	stamp := primitive.Timestamp{T: 100, I: 7}
	bin := primitive.Binary{Subtype: 0x80, Data: []byte{1, 2, 3}}
	empty := primitive.Binary{Subtype: 0x80, Data: []byte{}}
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(40)}, {"tenant", date}, {"value", 7.9}},
		bson.D{{"_id", int32(41)}, {"tenant", int64(-1234)}, {"value", 7.9}},
		bson.D{{"_id", int32(42)}, {"tenant", stamp}, {"value", 7.9}},
		bson.D{{"_id", int32(43)}, {"tenant", primitive.Timestamp{T: 100, I: 8}}, {"value", 7.9}},
		bson.D{{"_id", int32(44)}, {"tenant", bin}, {"value", 7.9}},
		bson.D{{"_id", int32(45)}, {"tenant", primitive.Binary{Subtype: 0x81, Data: bin.Data}}, {"value", 7.9}},
		bson.D{{"_id", int32(46)}, {"tenant", empty}, {"value", 7.9}},
		bson.D{{"_id", int32(47)}, {"tenant", nil}, {"value", 7.9}},
	})
	require.NoError(t, err)
	cursor, err = collection.Find(ctx, bson.M{
		"tenant": bson.M{"$in": bson.A{date, stamp, bin, empty}}, "value": 7.9,
	}, options.Find().SetSort(bson.D{{"_id", 1}}))
	require.NoError(t, err)
	matches = nil
	require.NoError(t, cursor.All(ctx, &matches))
	var ids []int32
	for _, match := range matches {
		ids = append(ids, match.ID)
	}
	require.Equal(t, []int32{40, 42, 44, 46}, ids)

	for _, field := range []string{"tenant", "value", "rank"} {
		_, err := collection.UpdateOne(ctx, bson.M{"_id": int32(2)}, bson.M{"$set": bson.M{field: bson.A{1}}})
		var serverErr mongo.ServerError
		require.ErrorAs(t, err, &serverErr)
		require.True(t, serverErr.HasErrorCode(16766), "%s: %v", field, err)
	}
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{"tenant", "hashed"}, {"value", "hashed"}},
		Options: options.Index().SetName("two_hashed_keys"),
	})
	require.Error(t, err)
}

func TestCommandsHashedIndexSymbol(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires named hashed index hints")
	}
	ctx, collection := setup.Setup(t)
	symbol := primitive.Symbol("name")
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "symbol"}, {"value", symbol}},
		bson.D{{"_id", "string"}, {"value", "name"}},
		bson.D{{"_id", "other"}, {"value", "other"}},
	})
	require.NoError(t, err)
	index, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", "hashed"}}})
	require.NoError(t, err)
	for _, value := range []any{symbol, "name"} {
		cursor, err := collection.Find(ctx, bson.D{{"value", value}},
			options.Find().SetHint(index).SetSort(bson.D{{"_id", 1}}).SetProjection(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{{"_id": "string"}, {"_id": "symbol"}}, rows)
	}
}

func TestCommandsHashedIndexMinMaxKey(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) {
		t.Skip("requires a backend with hashed indexes")
	}
	ctx, collection := setup.Setup(t)
	low, high := primitive.MinKey{}, primitive.MaxKey{}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", "low"}, {"value", low}})
	require.NoError(t, err)
	index, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", "hashed"}}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "high"}, {"value", high}})
	require.NoError(t, err)
	for _, test := range []struct {
		value any
		id    string
	}{{low, "low"}, {high, "high"}} {
		var row bson.M
		require.NoError(t, collection.FindOne(ctx, bson.D{{"value", test.value}}, options.FindOne().SetHint(index)).Decode(&row))
		require.Equal(t, test.id, row["_id"])
	}
}

func TestCommandsHashedIndexLegacyScalars(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires legacy BSON storage and named hashed index hints")
	}
	ctx, collection := setup.Setup(t)
	code := primitive.JavaScript("return amount")
	pointer := primitive.DBPointer{DB: "élan.items", Pointer: primitive.ObjectID{1, 2}}
	scoped := primitive.CodeWithScope{Code: code, Scope: bson.D{{"amount", int32(7)}, {"scope", bson.A{primitive.MinKey{}}}}}
	for _, doc := range []any{
		bson.D{{"_id", "code"}, {"value", code}},
		bson.D{{"_id", "string"}, {"value", string(code)}},
		bson.D{{"_id", "pointer"}, {"value", pointer}},
	} {
		_, err := collection.InsertOne(ctx, doc)
		require.NoError(t, err)
	}

	index, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", "hashed"}}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", "scoped"}, {"value", scoped}})
	require.NoError(t, err)

	for _, test := range []struct {
		id    string
		value any
	}{{"code", code}, {"pointer", pointer}, {"scoped", scoped}} {
		var row bson.M
		err := collection.FindOne(ctx, bson.D{{"value", bson.D{{"$eq", test.value}}}},
			options.FindOne().SetHint(index)).Decode(&row)
		require.NoError(t, err)
		require.Equal(t, test.id, row["_id"])
	}
}

func TestCommandsHashedIndexUndefined(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) {
		t.Skip("requires a backend with hashed indexes")
	}
	ctx, collection := setup.Setup(t)
	undefined := primitive.Undefined{}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", undefined}},
		bson.D{{"_id", 2}, {"value", nil}},
		bson.D{{"_id", 3}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", "hashed"}}})
	require.NoError(t, err)

	lookup := func(predicate bson.D, want ...int32) {
		t.Helper()
		cursor, err := collection.Find(ctx, bson.D{{"value", predicate}},
			options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		ids := make([]int32, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		require.Equal(t, want, ids)
	}
	lookup(bson.D{{"$type", "undefined"}}, 1)
	lookup(bson.D{{"$eq", nil}}, 2, 3)

	_, err = collection.UpdateOne(ctx, bson.D{{"_id", 2}}, bson.D{{"$set", bson.D{{"value", undefined}}}})
	require.NoError(t, err)
	lookup(bson.D{{"$type", "undefined"}}, 1, 2)
	lookup(bson.D{{"$eq", nil}}, 3)
}

func TestCommandsHashedIndexDecimal(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) {
		t.Skip("requires a backend with hashed indexes")
	}
	ctx, collection := setup.Setup(t)
	fraction, err := primitive.ParseDecimal128("7.5")
	require.NoError(t, err)
	boundary, err := primitive.ParseDecimal128("9223372036854775808")
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", fraction}},
		bson.D{{"_id", 2}, {"value", 7.5}},
		bson.D{{"_id", 3}, {"value", 8}},
		bson.D{{"_id", 4}, {"value", boundary}},
		bson.D{{"_id", 5}, {"value", float64(0x1p63)}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", "hashed"}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		value any
		ids   []int32
	}{
		{fraction, []int32{1, 2}},
		{7.5, []int32{1, 2}},
		{boundary, []int32{4, 5}},
		{float64(0x1p63), []int32{4, 5}},
	} {
		opts := options.Find().SetSort(bson.D{{"_id", 1}})
		if setup.IsMongoDB(t) {
			// Compare against the unpruned MongoDB equality predicate.
			opts.SetHint(bson.D{{"$natural", 1}})
		}
		cursor, err := collection.Find(ctx, bson.D{{"value", tc.value}}, opts)
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		ids := make([]int32, len(rows))
		for i, row := range rows {
			ids[i] = row.ID
		}
		require.Equal(t, tc.ids, ids)
	}
}

func TestCommandsCompoundHashedDecimalPrefix(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsSQLStore(t) {
		t.Skip("requires a backend with hashed indexes")
	}
	ctx, collection := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("7.50")
	require.NoError(t, err)
	other, err := primitive.ParseDecimal128("7.51")
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"tenant", bson.D{{"key", decimal}}}, {"value", "match"}},
		bson.D{{"_id", 2}, {"tenant", bson.D{{"key", 7.5}}}, {"value", "match"}},
		bson.D{{"_id", 3}, {"tenant", bson.D{{"key", other}}}, {"value", "match"}},
		bson.D{{"_id", 4}, {"tenant", bson.D{{"key", decimal}}}, {"value", "other"}},
		bson.D{{"_id", 5}, {"tenant", bson.D{{"key", "7.5"}}}, {"value", "match"}},
	})
	require.NoError(t, err)
	_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant.key", 1}, {"value", "hashed"}}})
	require.NoError(t, err)

	for _, prefix := range []any{7.5, decimal, bson.D{{"$in", bson.A{7.5, "absent"}}}} {
		filter := bson.D{{"tenant.key", prefix}, {"value", "match"}}
		opts := options.Find().SetSort(bson.D{{"_id", 1}})
		if setup.IsMongoDB(t) {
			opts.SetHint(bson.D{{"$natural", 1}})
		}
		cursor, err := collection.Find(ctx, filter, opts)
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		require.Equal(t, []int32{1, 2}, ids, "prefix %v", prefix)
	}
}

func TestCommandsHashedIndexHint(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires a backend with hashed index hints")
	}
	ctx, collection := setup.Setup(t)
	key := bson.D{{"value", "hashed"}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", 7.1}},
		bson.D{{"_id", 2}, {"value", 7.9}},
		bson.D{{"_id", 3}, {"value", primitive.Undefined{}}},
	})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
	require.NoError(t, err)
	for _, hint := range []any{name, key} {
		for _, tc := range []struct {
			filter bson.D
			want   int32
		}{
			{bson.D{{"value", 7.9}}, 2},
			{bson.D{{"value", bson.D{{"$type", "undefined"}}}}, 3},
		} {
			cur, err := collection.Find(ctx, tc.filter, options.Find().SetHint(hint).SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0]["_id"])
		}
	}
	if setup.IsSQLite(t) {
		var explain bson.Raw
		err := collection.Database().RunCommand(ctx, bson.D{
			{"explain", bson.D{{"find", collection.Name()}, {"filter", bson.D{{"value", 7.9}}}, {"hint", name}}},
		}).Decode(&explain)
		require.NoError(t, err)
		require.Contains(t, explain.String(), name)
		require.Contains(t, explain.String(), "SEARCH")
	}
	if setup.IsSQLStore(t) {
		var explain bson.Raw
		err := collection.Database().RunCommand(ctx, bson.D{
			{"explain", bson.D{{"find", collection.Name()}, {"filter", bson.D{{"value", 7.9}}}, {"hint", name}}},
		}).Decode(&explain)
		require.NoError(t, err)
		plan := explain.Lookup("queryPlanner").Document()
		require.Equal(t, "IXSCAN", plan.Lookup("stage").StringValue())
		require.Equal(t, name, plan.Lookup("indexName").StringValue())
		_, err = collection.Find(ctx, bson.D{}, options.Find().SetHint("missing_hashed_index"))
		require.Error(t, err)
	}
}

func TestCommandsHashedIndexBounds(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) {
		t.Skip("requires explicit hashed index bounds")
	}
	ctx, collection := setup.Setup(t)
	key := bson.D{{"value", "hashed"}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", 7.1}},
		bson.D{{"_id", 2}, {"value", 7.9}},
		bson.D{{"_id", 3}, {"value", primitive.Undefined{}}},
		bson.D{{"_id", 4}, {"value", 8}},
	})
	require.NoError(t, err)
	name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
	require.NoError(t, err)

	lowerDecimal, err := primitive.ParseDecimal128("40158834000849532.5")
	require.NoError(t, err)
	upperDecimal, err := primitive.ParseDecimal128("40158834000849533.5")
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		min, max bson.D
		want     []int32
	}{
		{"Window", bson.D{{"value", int64(40158834000849533)}}, bson.D{{"value", int64(9174449368162552349)}}, []int32{3}},
		{"LowerOnly", bson.D{{"value", int64(9174449368162552349)}}, nil, []int32{1, 2}},
		{"UpperOnly", nil, bson.D{{"value", int64(0)}}, []int32{4}},
		{"FractionalDouble", nil, bson.D{{"value", -0.5}}, []int32{4}},
		{"FractionalDecimal", bson.D{{"value", lowerDecimal}}, bson.D{{"value", upperDecimal}}, []int32{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Find().SetHint(name).SetSort(bson.D{{"_id", 1}})
			if tc.min != nil {
				opts.SetMin(tc.min)
			}
			if tc.max != nil {
				opts.SetMax(tc.max)
			}
			cursor, err := collection.Find(ctx, bson.D{}, opts)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row["_id"].(int32))
			}
			require.Equal(t, tc.want, ids)
		})
	}
	if setup.IsSQLite(t) || setup.IsPostgreSQL(t) {
		var explain bson.Raw
		err := collection.Database().RunCommand(ctx, bson.D{
			{"explain", bson.D{
				{"find", collection.Name()}, {"hint", name},
				{"min", bson.D{{"value", int64(40158834000849533)}}},
				{"max", bson.D{{"value", int64(9174449368162552349)}}},
			}},
		}).Decode(&explain)
		require.NoError(t, err)
		if setup.IsSQLite(t) {
			require.Contains(t, explain.String(), name)
			require.Contains(t, explain.String(), "SEARCH")
			steps, err := explain.Lookup("queryPlanner", "Plan").Array().Values()
			require.NoError(t, err)
			require.NotEmpty(t, steps)
			require.Contains(t, steps[0].StringValue(), "<expr>>? AND <expr><?")
		} else {
			plan := explain.Lookup("queryPlanner").Document().String()
			require.Contains(t, plan, "_ferretdb_hashed_key")
			require.Contains(t, plan, "40158834000849533")
			require.Contains(t, plan, "9174449368162552349")
		}
	}

	t.Run("CompoundDescendingPrefix", func(t *testing.T) {
		_, err := collection.UpdateOne(ctx, bson.D{{"_id", 1}}, bson.D{{"$set", bson.D{{"tenant", 2}}}})
		require.NoError(t, err)
		_, err = collection.UpdateMany(ctx, bson.D{{"_id", bson.D{{"$gt", 1}}}}, bson.D{{"$set", bson.D{{"tenant", 1}}}})
		require.NoError(t, err)
		compound := bson.D{{"tenant", -1}, {"value", "hashed"}}
		_, err = collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: compound})
		require.NoError(t, err)

		opts := options.Find().SetHint(compound).
			SetMin(bson.D{{"tenant", 2}, {"value", int64(9174449368162552349)}}).
			SetMax(bson.D{{"tenant", 1}, {"value", int64(40158834000849533)}})
		cursor, err := collection.Find(ctx, bson.D{}, opts)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
		require.Equal(t, int32(1), rows[0]["_id"])
		require.Equal(t, int32(4), rows[1]["_id"])
	})
	t.Run("FixedStringPrefix", func(t *testing.T) {
		_, err := collection.UpdateMany(ctx, bson.D{{"_id", bson.D{{"$in", bson.A{1, 2}}}}},
			bson.D{{"$set", bson.D{{"scope", "east"}}}})
		require.NoError(t, err)
		_, err = collection.UpdateOne(ctx, bson.D{{"_id", 3}}, bson.D{{"$set", bson.D{{"scope", "west"}}}})
		require.NoError(t, err)
		compound := bson.D{{"scope", 1}, {"value", "hashed"}}
		name, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: compound})
		require.NoError(t, err)

		min := bson.D{{"scope", "east"}, {"value", int64(9174449368162552349)}}
		max := bson.D{{"scope", "east"}, {"value", int64(9174449368162552350)}}
		opts := options.Find().SetHint(name).SetMin(min).SetMax(max).SetSort(bson.D{{"_id", 1}})
		cursor, err := collection.Find(ctx, bson.D{}, opts)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
		require.Equal(t, int32(1), rows[0]["_id"])
		require.Equal(t, int32(2), rows[1]["_id"])

		if setup.IsSQLite(t) {
			var explain bson.Raw
			err := collection.Database().RunCommand(ctx, bson.D{
				{"explain", bson.D{{"find", collection.Name()}, {"hint", name}, {"min", min}, {"max", max}}},
			}).Decode(&explain)
			require.NoError(t, err)
			steps, err := explain.Lookup("queryPlanner", "Plan").Array().Values()
			require.NoError(t, err)
			require.NotEmpty(t, steps)
			require.Contains(t, steps[0].StringValue(), "<expr>=? AND <expr>>? AND <expr><?")
		}
	})
	t.Run("CompoundLeadingHash", func(t *testing.T) {
		compound := bson.D{{"value", "hashed"}, {"_id", 1}}
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: compound})
		require.NoError(t, err)
		opts := options.Find().SetHint(compound).
			SetMin(bson.D{{"value", int64(9174449368162552349)}, {"_id", 1}}).
			SetMax(bson.D{{"value", int64(9174449368162552349)}, {"_id", 2}})
		cursor, err := collection.Find(ctx, bson.D{}, opts)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.Equal(t, int32(1), rows[0]["_id"])
	})
}

func TestCompoundHashBranchCandidates(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires compound hashed indexes")
	}
	ctx, c := setup.Setup(t)
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"value", "hashed"}}, Options: options.Index().SetName("by_tenant")})
	require.NoError(t, err)
	for i, v := range []float64{7.1, 7.9, 9, 7.9, 9, 7.9} {
		_, err = c.InsertOne(ctx, bson.M{"_id": i + 1, "tenant": []string{"a", "a", "a", "b", "b", "c"}[i], "value": v})
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		filter bson.M
		want   []int32
	}{
		{bson.M{"$or": bson.A{
			bson.M{"tenant": "a", "value": bson.D{{"$gt", 7.5}, {"$in", bson.A{7.1, 7.9}}}},
			bson.M{"tenant": "b", "value": bson.D{{"$eq", 9}, {"$lte", 9}}},
		}}, []int32{2, 5}},
		{bson.M{"$or": bson.A{bson.M{"tenant": "a", "value": 7.9}, bson.M{"tenant": "c"}}}, []int32{2, 6}},
		{bson.M{"tenant": bson.D{{"$in", bson.A{"a", "b"}}, {"$ne", "a"}}, "value": 7.9}, []int32{4}},
	} {
		for _, hint := range []any{nil, "by_tenant"} {
			opts := options.Find().SetSort(bson.D{{"_id", 1}})
			if hint != nil {
				opts.SetHint(hint)
			}
			cur, err := c.Find(ctx, tc.filter, opts)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row["_id"].(int32))
			}
			require.Equal(t, tc.want, ids, "%v hint %v", tc.filter, hint)
		}
	}
}

func TestHashedDocumentEquality(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("7.5")
	require.NoError(t, err)
	nested := func(a, b any) bson.D { return bson.D{{"z", a}, {"x", bson.A{bson.D{{"n", b}}}}} }
	literal := nested(7.5, decimal)
	for i, v := range []any{literal, nested(decimal, 7.5), nested(decimal, decimal), nested(7.5, 7.5), nested(7.1, 7.5), bson.D{literal[1], literal[0]}, nested(7.5, 8)} {
		_, err = c.InsertOne(ctx, bson.M{"_id": i + 1, "v": v})
		require.NoError(t, err)
	}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", "hashed"}}, Options: options.Index().SetName("v_hash")})
	require.NoError(t, err)
	for _, operand := range []any{literal, bson.M{"$eq": nested(decimal, decimal)}, bson.M{"$in": bson.A{nested(7.5, 7.5), false}}} {
		opts := options.Find().SetSort(bson.D{{"_id", 1}})
		if setup.IsMongoDB(t) {
			opts.SetHint(bson.D{{"$natural", 1}})
		} else {
			opts.SetHint("v_hash")
		}
		cur, err := c.Find(ctx, bson.M{"v": operand}, opts)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, []int32{1, 2, 3, 4}, ids)
	}
}

func TestHashedLegacyPrefix(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	code := primitive.JavaScript("name")
	pointer := primitive.DBPointer{DB: "élan.items", Pointer: primitive.ObjectID{1, 2}}
	scoped := primitive.CodeWithScope{Code: code, Scope: bson.D{{"amount", int32(7)}}}
	values := []any{"name", primitive.Symbol("name"), code, primitive.MinKey{}, primitive.MaxKey{}, pointer, scoped, true}
	for i, v := range values {
		for j, n := range []float64{7.1, 7.9} {
			_, err := c.InsertOne(ctx, bson.M{"_id": i + 1 + j*10, "tenant": v, "v": n})
			require.NoError(t, err)
		}
	}
	_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"v", "hashed"}}, Options: options.Index().SetName("tenant_hash")})
	require.NoError(t, err)
	for i, v := range append(values, bson.M{"$in": bson.A{code, pointer, scoped, int32(3)}}) {
		want := []int32{int32(i + 1)}
		if i < 2 {
			want = []int32{1, 2}
		} else if i == len(values) {
			want = []int32{3, 6, 7}
		}
		for _, hint := range []string{"", "tenant_hash"} {
			opts := options.Find().SetSort(bson.D{{"_id", 1}})
			if hint != "" {
				opts.SetHint(hint)
			}
			cur, err := c.Find(ctx, bson.M{"tenant": v, "v": 7.1}, opts)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row["_id"].(int32))
			}
			require.Equal(t, want, ids, "%T hint %s", v, hint)
		}
	}
}

func TestHashedArrayPaths(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	check := func(err error, path string) {
		t.Helper()
		var serverErr mongo.ServerError
		require.ErrorAs(t, err, &serverErr)
		require.True(t, serverErr.HasErrorCode(16766), "%v", err)
		require.ErrorContains(t, err, "Found array at path: "+path)
	}
	index := mongo.IndexModel{Keys: bson.D{{"tenant.id", 1}, {"account.key.id", "hashed"}, {"sort.rank", -1}}, Options: options.Index().SetName("compound")}
	id := bson.M{"_id": 1}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "tenant": bson.M{"id": bson.A{}}})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, index)
	check(err, "tenant.id")
	// Arrays below an indexed document are part of its value.
	valid := bson.M{"_id": 1, "account": bson.M{"key": bson.M{"id": bson.M{"children": bson.A{1, 2}}}}}
	_, err = c.ReplaceOne(ctx, id, valid)
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, index)
	require.NoError(t, err)
	for _, tc := range []struct {
		path   string
		fields bson.M
	}{
		{"tenant", bson.M{"tenant": bson.A{}}},
		{"account.key", bson.M{"account": bson.M{"key": bson.A{bson.M{"id": 1}}}}},
		{"account.key.id", bson.M{"account": bson.M{"key": bson.M{"id": bson.A{}}}}},
		{"sort.rank", bson.M{"sort": bson.M{"rank": bson.A{1}}}},
	} {
		_, err = c.InsertOne(ctx, tc.fields)
		check(err, tc.path)
		_, err = c.UpdateOne(ctx, id, bson.M{"$set": tc.fields})
		check(err, tc.path)
	}
	count, err := c.CountDocuments(ctx, bson.M{})
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
	require.NoError(t, c.FindOne(ctx, valid, options.FindOne().SetHint("compound")).Err())
}

func TestHashedIndexUnion(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	for _, field := range []string{"leftKey", "rightKey"} {
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {field, "hashed"}}, Options: options.Index().SetName(field + "_hash")})
		require.NoError(t, err)
	}
	for i, pair := range [][2]float64{{7.1, 1}, {0, 8.1}, {7.1, 8.1}, {7.9, 8.9}, {0, 0}, {7.1, 8.1}} {
		tenant := "a"
		if i == 5 {
			tenant = "b"
		}
		_, err := c.InsertOne(ctx, bson.M{"_id": i + 1, "tenant": tenant, "leftKey": pair[0], "rightKey": pair[1], "flag": i == 4})
		require.NoError(t, err)
	}
	filter := func(right bson.M) bson.M {
		return bson.M{"$and": bson.A{bson.M{"tenant": "a"}, bson.M{"$or": bson.A{bson.M{"leftKey": 7.1}, right}}}}
	}
	eligible := filter(bson.M{"rightKey": bson.M{"$in": bson.A{8.1, 9}}})
	for _, tc := range []struct {
		query bson.M
		want  []int32
	}{
		{eligible, []int32{1, 2, 3}},
		{filter(bson.M{"flag": true}), []int32{1, 3, 5}},
	} {
		cur, err := c.Find(ctx, tc.query, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, tc.want, ids)
	}
	if setup.IsSQLite(t) || setup.IsPostgreSQL(t) || setup.IsSQLStore(t) {
		var explain bson.Raw
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", eligible}}}}).Decode(&explain))
		plan := explain.Lookup("queryPlanner").Document().String()
		if setup.IsSQLStore(t) {
			require.Contains(t, plan, "inputStages")
			require.Contains(t, plan, "leftKey_hash")
			require.Contains(t, plan, "rightKey_hash")
		} else if setup.IsSQLite(t) {
			require.Contains(t, plan, "MULTI-INDEX OR")
			require.Contains(t, plan, "leftKey_hash")
			require.Contains(t, plan, "rightKey_hash")
		} else {
			require.Contains(t, plan, "_ferretdb_hashed_key")
			require.Contains(t, plan, "leftKey")
			require.Contains(t, plan, "rightKey")
		}
	}
}

func TestMixedHashUnion(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	oid := primitive.ObjectID{1, 2, 3}
	decimal, err := primitive.ParseDecimal128("42.00")
	require.NoError(t, err)
	const large = int64(9007199254740993)
	for _, row := range []bson.M{
		{"_id": "a", "v": 7.1, "tag": "x"},
		{"_id": "b", "v": 7.9, "tag": bson.A{"x", "y"}},
		{"_id": "c", "v": 7.9, "tag": "z"},
		{"_id": "d", "v": 1, "tag": oid},
		{"_id": "e", "v": 7.1, "tag": "z"},
		{"_id": "f", "v": 1, "tag": decimal},
		{"_id": "g", "v": 1, "tag": bson.A{int64(42)}},
		{"_id": "h", "v": 1, "tag": float64(42)},
		{"_id": "i", "v": 1, "tag": large},
		{"_id": "j", "v": 1, "tag": float64(large)},
	} {
		_, err := c.InsertOne(ctx, row)
		require.NoError(t, err)
	}
	for _, idx := range []mongo.IndexModel{
		{Keys: bson.D{{"v", "hashed"}}, Options: options.Index().SetName("v_hash")},
		{Keys: bson.D{{"tag", 1}}, Options: options.Index().SetName("tag_lookup")},
	} {
		_, err := c.Indexes().CreateOne(ctx, idx)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		field, index string
		value        any
		want         []string
	}{
		{"tag", "tag_lookup", bson.M{"$in": bson.A{"x", oid}}, []string{"a", "b", "d", "e"}},
		{"tag", "tag_lookup", int32(42), []string{"a", "e", "f", "g", "h"}},
		{"tag", "tag_lookup", bson.M{"$eq": decimal}, []string{"a", "e", "f", "g", "h"}},
		{"tag", "tag_lookup", bson.M{"$in": bson.A{"x", large}}, []string{"a", "b", "e", "i"}},
		{"_id", "_id_", bson.M{"$eq": "c"}, []string{"a", "c", "e"}},
	} {
		filter := bson.M{"$or": bson.A{bson.M{tc.field: tc.value}, bson.M{"v": 7.1}}}
		cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []string
		for _, row := range rows {
			ids = append(ids, row["_id"].(string))
		}
		require.Equal(t, tc.want, ids)
		if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsPostgreSQL(t) {
			var explain bson.Raw
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&explain))
			plan := explain.Lookup("queryPlanner").Document().String()
			if setup.IsPostgreSQL(t) {
				require.Contains(t, plan, "_ferretdb_hashed_key")
				require.Contains(t, plan, tc.field)
			} else {
				require.Contains(t, plan, "v_hash", "%v", tc.value)
				require.Contains(t, plan, tc.index)
			}
		}
	}
}

func TestNonfiniteHashUnion(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		v, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return v
	}
	nan, pos, neg := decimal("NaN"), decimal("Infinity"), decimal("-Infinity")
	for i, v := range []any{math.NaN(), nan, math.Inf(1), pos, math.Inf(-1), neg, 0, "NaN", "Infinity", "-Infinity", "other"} {
		_, err := c.InsertOne(ctx, bson.M{"_id": i + 1, "v": v, "score": v, "tenant": v, "k": 1})
		require.NoError(t, err)
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 12, "v": "array", "score": bson.A{nan, neg}})
	require.NoError(t, err)
	for _, idx := range []mongo.IndexModel{
		{Keys: bson.D{{"v", "hashed"}}, Options: options.Index().SetName("v_hash")},
		{Keys: bson.D{{"score", 1}}, Options: options.Index().SetName("score_lookup")},
		{Keys: bson.D{{"tenant", 1}, {"k", "hashed"}}, Options: options.Index().SetName("tenant_hash")},
	} {
		_, err := c.Indexes().CreateOne(ctx, idx)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		operand any
		ids     []int32
		array   bool
	}{
		{math.NaN(), []int32{1, 2}, true}, {nan, []int32{1, 2}, true}, {pos, []int32{3, 4}, false}, {math.Inf(-1), []int32{5, 6}, true},
		{bson.M{"$in": bson.A{neg, math.Inf(1)}}, []int32{3, 4, 5, 6}, true},
	} {
		for _, field := range []string{"v", "tenant", "score"} {
			filter := bson.M{field: tc.operand}
			want := append([]int32{}, tc.ids...)
			opts := options.Find().SetSort(bson.D{{"_id", 1}})
			switch field {
			case "v":
				opts.SetHint("v_hash")
			case "tenant":
				filter["k"] = 1
				opts.SetHint("tenant_hash")
			case "score":
				filter = bson.M{"$or": bson.A{filter, bson.M{"v": "other"}}}
				want = append(want, 11)
				if tc.array {
					want = append(want, 12)
				}
			}
			cur, err := c.Find(ctx, filter, opts)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row["_id"].(int32))
			}
			require.Equal(t, want, ids, "%v", filter)
			if field == "score" && (setup.IsSQLite(t) || setup.IsSQLStore(t)) {
				var explain bson.Raw
				require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&explain))
				plan := explain.Lookup("queryPlanner").Document().String()
				require.Contains(t, plan, "v_hash")
				require.Contains(t, plan, "score_lookup")
			}
		}
	}
}

func TestDottedHashUnion(t *testing.T) {
	testNestedHashUnion(t, "nested.key")
}

func TestPositionHashUnion(t *testing.T) {
	testNestedHashUnion(t, "nested.0.key")
}

func testNestedHashUnion(t *testing.T, path string) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("42.00")
	require.NoError(t, err)
	fixtures := []any{
		bson.M{"key": "abc"},
		bson.A{bson.M{"key": "wrong"}, bson.M{"key": "abc"}},
		bson.M{"key": bson.A{int64(42), "abc"}},
		bson.A{bson.M{"key": decimal}},
		bson.M{"key": float64(42)},
		nil, bson.A{}, bson.M{"other": "abc"}, bson.M{"key": "wrong"},
	}
	if path == "nested.0.key" {
		fixtures = []any{
			bson.M{"0": bson.M{"key": "abc"}},
			bson.A{bson.M{"key": "abc"}, bson.M{"key": "wrong"}},
			bson.A{bson.M{"key": bson.A{int64(42), "abc"}}},
			bson.A{bson.M{"key": decimal}},
			bson.M{"0": bson.M{"key": float64(42)}},
			bson.A{bson.M{"key": "wrong"}, bson.M{"key": "abc"}},
			bson.A{}, nil, bson.M{"other": "abc"},
		}
	}
	for i, nested := range fixtures {
		v := 7.9
		if i == 0 || i == 8 {
			v = 7.1
		}
		_, err = c.InsertOne(ctx, bson.M{"_id": i + 1, "v": v, "nested": nested})
		require.NoError(t, err)
	}
	for _, idx := range []mongo.IndexModel{
		{Keys: bson.D{{"v", "hashed"}}, Options: options.Index().SetName("v_hash")},
		{Keys: bson.D{{path, 1}}, Options: options.Index().SetName("nested_lookup")},
	} {
		_, err := c.Indexes().CreateOne(ctx, idx)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		operand any
		want    []int32
	}{
		{"abc", []int32{1, 2, 3, 9}},
		{bson.M{"$gte": int32(42)}, []int32{1, 3, 4, 5, 9}},
		{int32(42), []int32{1, 3, 4, 5, 9}},
		{bson.M{"$in": bson.A{"abc", decimal}}, []int32{1, 2, 3, 4, 5, 9}},
	} {
		filter := bson.M{"$or": bson.A{bson.M{path: tc.operand}, bson.M{"v": 7.1}}}
		cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, tc.want, ids, "%v", filter)
		if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsPostgreSQL(t) {
			var explain bson.Raw
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&explain))
			plan := explain.Lookup("queryPlanner").Document().String()
			if setup.IsPostgreSQL(t) {
				require.Contains(t, plan, "_ferretdb_hashed_key")
				require.Contains(t, plan, "IS NULL")
			} else {
				require.Contains(t, plan, "v_hash")
				require.Contains(t, plan, "nested_lookup")
			}
		}
	}
}

func TestRangeHashUnion(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("4.25")
	require.NoError(t, err)
	date := time.UnixMilli(4000).UTC()
	oid := func(n byte) primitive.ObjectID { return primitive.ObjectID{11: n} }
	dec := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	for i, score := range []any{
		1, 4, 4.5, 5, decimal, bson.A{1, 8}, date, date.Add(time.Millisecond), nil, "4", int64(9007199254740993), int64(9007199254740992),
		"a", "a ", "a\n", "aé", "aΩ", "b", bson.A{"A", "z"},
		oid(1), oid(2), oid(3), oid(2).Hex(), bson.A{oid(0), oid(4)},
		"abcdefghijklmnop1", "abcdefghijklmnop2",
		math.NaN(), dec("NaN"), math.Inf(-1), dec("-1E+6144"), -math.MaxFloat64,
		math.MaxFloat64, dec("1E+6144"), math.Inf(1), dec("Infinity"), "NaN", bson.A{0, math.Inf(1)},
	} {
		v := 7.9
		if i == 0 || i == 2 {
			v = 7.1
		}
		_, err = c.InsertOne(ctx, bson.M{"_id": i + 1, "v": v, "score": score, "tenant": "a"})
		require.NoError(t, err)
	}
	_, err = c.InsertOne(ctx, bson.M{"_id": 99, "v": 7.1, "score": 4.5, "tenant": "b"})
	require.NoError(t, err)
	for _, idx := range []mongo.IndexModel{
		{Keys: bson.D{{"v", "hashed"}}, Options: options.Index().SetName("v_hash")},
		{Keys: bson.D{{"score", 1}}, Options: options.Index().SetName("score_lookup")},
	} {
		_, err := c.Indexes().CreateOne(ctx, idx)
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		operand bson.M
		want    []int32
	}{
		{bson.M{"$gt": 4, "$lt": 5}, []int32{1, 3, 5, 6, 37}},
		{bson.M{"$gte": decimal, "$lte": 5}, []int32{1, 3, 4, 5, 6, 37}},
		{bson.M{"$gte": date, "$lt": date.Add(time.Millisecond)}, []int32{1, 3, 7}},
		{bson.M{"$gt": int64(9007199254740992)}, []int32{1, 3, 11, 32, 33, 34, 35, 37}},
		{bson.M{"$gt": "a", "$lte": "aé"}, []int32{1, 3, 14, 15, 16, 19, 25, 26}},
		{bson.M{"$gte": "a\n", "$lt": "a "}, []int32{1, 3, 15, 19}},
		{bson.M{"$gt": "abcdefghijklmnop1", "$lte": "abcdefghijklmnop2"}, []int32{1, 3, 19, 26}},
		{bson.M{"$gt": oid(1), "$lt": oid(3)}, []int32{1, 3, 21, 24}},
		{bson.M{"$gt": math.NaN()}, []int32{1, 3}},
		{bson.M{"$lte": dec("NaN")}, []int32{1, 3, 27, 28}},
		{bson.M{"$lt": dec("-1E+6144")}, []int32{1, 3, 29}},
		{bson.M{"$gte": math.Inf(1)}, []int32{1, 3, 34, 35, 37}},
		{bson.M{"$gt": dec("1E+6144"), "$lte": dec("Infinity")}, []int32{1, 3, 34, 35, 37}},
		{bson.M{"$gt": math.Inf(-1), "$lte": -math.MaxFloat64}, []int32{1, 3, 30, 31}},
		{bson.M{"$gte": math.MaxFloat64, "$lt": math.Inf(1)}, []int32{1, 3, 32, 33, 37}},
		{bson.M{"$gte": math.Inf(1), "$lt": int32(1)}, []int32{1, 3, 37}},
	} {
		filter := bson.M{"tenant": "a", "$or": bson.A{bson.M{"score": tc.operand}, bson.M{"v": 7.1}}}
		cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, tc.want, ids, "%v", filter)
		if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsPostgreSQL(t) {
			var explain bson.Raw
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&explain))
			plan := explain.Lookup("queryPlanner").Document().String()
			if setup.IsPostgreSQL(t) {
				require.Contains(t, plan, "_ferretdb_hashed_key")
				require.Contains(t, plan, "score")
			} else {
				require.Contains(t, plan, "v_hash")
				require.Contains(t, plan, "score_lookup")
			}
		}
	}
}

func TestNumericIDHashUnion(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires hashed indexes")
	}
	ctx, c := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("42.00")
	require.NoError(t, err)
	other, err := primitive.ParseDecimal128("7.50")
	require.NoError(t, err)
	const large = int64(9007199254740993)
	for i, id := range []any{decimal, 7.5, large, float64(large), int64(0), "other", int32(22), "42"} {
		if i == 3 {
			_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", "hashed"}}, Options: options.Index().SetName("v_hash")})
			require.NoError(t, err)
		}
		v := 7.9
		if i == 6 {
			v = 7.1
		}
		_, err = c.InsertOne(ctx, bson.M{"_id": id, "v": v, "n": i + 1})
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		operand any
		want    []int32
	}{
		{int32(42), []int32{1, 7}},
		{bson.M{"$eq": other}, []int32{2, 7}},
		{large, []int32{3, 7}},
		{float64(large), []int32{4, 7}},
		{bson.M{"$in": bson.A{math.Copysign(0, -1), "other", int64(22)}}, []int32{5, 6, 7}},
	} {
		filter := bson.M{"$or": bson.A{bson.M{"_id": tc.operand}, bson.M{"v": 7.1}}}
		cur, err := c.Find(ctx, filter, options.Find().SetSort(bson.D{{"n", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["n"].(int32))
		}
		require.Equal(t, tc.want, ids, "%v", filter)
		if setup.IsSQLite(t) || setup.IsSQLStore(t) || setup.IsPostgreSQL(t) {
			var explain bson.Raw
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}}).Decode(&explain))
			plan := explain.Lookup("queryPlanner").Document().String()
			if setup.IsPostgreSQL(t) {
				require.Contains(t, plan, "_ferretdb_hashed_key")
			} else {
				require.Contains(t, plan, "v_hash")
				require.Contains(t, plan, "_id_")
			}
		}
	}
}
