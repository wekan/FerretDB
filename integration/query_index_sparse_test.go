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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestFindSparseIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("sparse B-tree indexes require SQLite, MySQL, MariaDB, shared SQL storage or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1},
		bson.M{"_id": 2, "a": []any{bson.M{}, bson.M{"x": "matched"}}},
		bson.M{"_id": 3, "a": []any{bson.M{"y": 2}}},
		bson.M{"_id": 4, "b": nil},
		bson.M{"_id": 5, "a": bson.M{"x": bson.A{}}},
		bson.M{"_id": 6, "a": bson.A{}},
	})
	require.NoError(t, err)

	key := bson.D{{Key: "a.x", Value: 1}, {Key: "b", Value: 1}}
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("sparse_ax_b").SetSparse(true),
	})
	require.NoError(t, err)
	cursor, err := coll.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	require.Equal(t, "sparse_ax_b", indexes[1]["name"])
	require.Equal(t, true, indexes[1]["sparse"])

	find := func(hint any, filter bson.M) []int32 {
		t.Helper()
		opts := options.Find().SetSort(bson.D{{Key: "_id", Value: 1}})
		if hint != nil {
			opts.SetHint(hint)
		}
		cursor, err := coll.Find(ctx, filter, opts)
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids
	}

	require.Equal(t, []int32{2, 4, 5}, find(key, bson.M{}))
	require.Equal(t, []int32{1, 2, 3, 4, 5, 6}, find(nil, bson.M{"b": nil}))

	for _, tc := range []struct {
		name   string
		filter bson.M
		ids    []int32
		sparse bool
	}{
		{"exists", bson.M{"b": bson.M{"$exists": true}}, []int32{4}, true},
		{"element field", bson.M{"a": bson.M{"$elemMatch": bson.M{"x": "matched"}}}, []int32{2}, true},
		{"element conjunction", bson.M{"a": bson.M{"$elemMatch": bson.M{"$and": bson.A{bson.M{"x": bson.M{"$exists": true}}, bson.M{"y": nil}}}}}, []int32{2}, true},
		{"element disjunction", bson.M{"a": bson.M{"$elemMatch": bson.M{"$or": bson.A{bson.M{"x": "matched"}, bson.M{"x": 2}}}}}, []int32{2}, true},
		{"element alternative missing key", bson.M{"a": bson.M{"$elemMatch": bson.M{"$or": bson.A{bson.M{"x": "matched"}, bson.M{"y": 2}}}}}, []int32{2, 3}, false},
		{"element null matches missing", bson.M{"a": bson.M{"$elemMatch": bson.M{"x": nil}}}, []int32{2, 3}, false},
		{"empty indexed array", bson.M{"a.x": bson.M{"$size": 0}}, []int32{5}, true},
		{"explicit null type", bson.M{"b": bson.M{"$type": "null"}}, []int32{4}, true},
		{"numeric exists", bson.M{"b": bson.M{"$exists": -1}}, []int32{4}, true},
		{"empty string exists", bson.M{"a.x": bson.M{"$exists": ""}}, []int32{2, 5}, true},
		{"numeric missing", bson.M{"a.x": bson.M{"$exists": 0}}, []int32{1, 3, 4, 6}, false},
		{"dotted exists", bson.M{"a.x": bson.M{"$exists": true}}, []int32{2, 5}, true},
		{"dotted missing", bson.M{"a.x": bson.M{"$exists": false}}, []int32{1, 3, 4, 6}, false},
		{"dotted range", bson.M{"a.x": bson.M{"$gte": "a"}}, []int32{2}, true},
		{"conjunction", bson.M{"$and": bson.A{bson.M{"b": nil}, bson.M{"b": bson.M{"$exists": true}}}}, []int32{4}, true},
		{"qualified disjunction", bson.M{"$or": bson.A{bson.M{"b": 1}, bson.M{"b": bson.M{"$in": bson.A{2, 3}}}}}, nil, true},
		{"disjunction with missing keys", bson.M{"$or": bson.A{bson.M{"b": 1}, bson.M{"b": nil}}}, []int32{1, 2, 3, 4, 5, 6}, false},
		{"membership with null", bson.M{"b": bson.M{"$in": bson.A{nil, 2}}}, []int32{1, 2, 3, 4, 5, 6}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.ids, find(nil, tc.filter))
			if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) {
				return
			}
			command := bson.D{{Key: "find", Value: coll.Name()}, {Key: "filter", Value: tc.filter}}
			var explain struct {
				Stats struct {
					Indexes []string `bson:"indexesUsed"`
				} `bson:"executionStats"`
			}
			require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
				{Key: "explain", Value: command}, {Key: "verbosity", Value: "executionStats"},
			}).Decode(&explain))
			if tc.sparse {
				require.Contains(t, explain.Stats.Indexes, "sparse_ax_b")
			} else {
				require.NotContains(t, explain.Stats.Indexes, "sparse_ax_b")
			}
		})
	}

	// Top-level range comparisons can use an ordinary sparse index even
	// when some records have nulls, arrays, or no indexed field.
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"b": bson.A{1, 5}}})
	require.NoError(t, err)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"b": 3}})
	require.NoError(t, err)
	for _, tc := range []struct {
		operator string
		value    any
		ids      []int32
		sparse   bool
	}{
		{"$elemMatch", bson.M{"$gt": 3}, []int32{1}, true},
		{"$size", 2, []int32{1}, true},
		{"$mod", bson.A{3, 0}, []int32{3}, true},
		{"$not", bson.M{"$eq": nil}, []int32{1, 3}, true},
		{"$not", bson.M{"$eq": 3}, []int32{1, 2, 4, 5, 6}, false},
		{"$lt", 2, []int32{1}, true},
		{"$lte", 3, []int32{1, 3}, true},
		{"$gt", 3, []int32{1}, true},
		{"$gte", 3, []int32{1, 3}, true},
		{"$ne", nil, []int32{1, 3}, true},
		{"$ne", 3, []int32{1, 2, 4, 5, 6}, false},
		{"$gte", nil, []int32{2, 4, 5, 6}, false},
		{"$lte", nil, []int32{2, 4, 5, 6}, false},
	} {
		filter := bson.M{"b": bson.M{tc.operator: tc.value}}
		require.Equal(t, tc.ids, find(nil, filter), "%v", filter)
		if setup.IsSQLite(t) || setup.IsMySQL(t) || setup.IsSQLStore(t) {
			command := bson.D{{Key: "find", Value: coll.Name()}, {Key: "filter", Value: filter}}
			var explain struct {
				Stats struct {
					Indexes []string `bson:"indexesUsed"`
				} `bson:"executionStats"`
			}
			require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
				{Key: "explain", Value: command}, {Key: "verbosity", Value: "executionStats"},
			}).Decode(&explain))
			require.Equal(t, tc.sparse, len(explain.Stats.Indexes) == 1 && explain.Stats.Indexes[0] == "sparse_ax_b", "%v", filter)
		}
	}
	_, err = coll.UpdateMany(ctx, bson.M{"_id": bson.M{"$in": bson.A{1, 3}}}, bson.M{"$unset": bson.M{"b": 1}})
	require.NoError(t, err)

	count := func(query bson.M, hint any, skip, limit int64, want int64) {
		t.Helper()
		command := bson.D{{Key: "count", Value: coll.Name()}, {Key: "query", Value: query}}
		if hint != nil {
			command = append(command, bson.E{Key: "hint", Value: hint})
		}
		command = append(command, bson.E{Key: "skip", Value: skip}, bson.E{Key: "limit", Value: limit})
		var counted struct{ N int64 }
		require.NoError(t, coll.Database().RunCommand(ctx, command).Decode(&counted))
		require.Equal(t, want, counted.N)

		opts := options.Count().SetSkip(skip)
		if limit != 0 {
			opts.SetLimit(limit)
		}
		if hint != nil {
			opts.SetHint(hint)
		}
		n, err := coll.CountDocuments(ctx, query, opts)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	count(bson.M{}, nil, 0, 0, 6)
	count(bson.M{}, key, 0, 0, 3)
	count(bson.M{"b": nil}, "sparse_ax_b", 1, 1, 1)
	count(bson.M{"b": 99}, "sparse_ax_b", 0, 0, 0)

	countCommand := bson.D{{Key: "count", Value: coll.Name()}, {Key: "hint", Value: "sparse_ax_b"}}
	var countExplain struct {
		Planner bson.Raw `bson:"queryPlanner"`
		Stats   struct {
			Stages struct {
				Counted int64 `bson:"nCounted"`
			} `bson:"executionStages"`
		} `bson:"executionStats"`
	}
	err = coll.Database().RunCommand(ctx, bson.D{
		{Key: "explain", Value: countCommand}, {Key: "verbosity", Value: "executionStats"},
	}).Decode(&countExplain)
	require.NoError(t, err)
	require.Contains(t, countExplain.Planner.String(), "sparse_ax_b")
	require.EqualValues(t, 3, countExplain.Stats.Stages.Counted)

	// The missing array branch in document 2 must not generate a null key.
	single := bson.D{{Key: "a.x", Value: 1}}
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: single, Options: options.Index().SetName("sparse_ax").SetSparse(true),
	})
	require.NoError(t, err)
	cursor, err = coll.Find(ctx, bson.M{}, options.Find().SetHint("sparse_ax").
		SetMin(bson.D{{Key: "a.x", Value: nil}}).SetMax(bson.D{{Key: "a.x", Value: "a"}}))
	require.NoError(t, err)
	require.False(t, cursor.Next(ctx))
	require.NoError(t, cursor.Err())
	require.NoError(t, cursor.Close(ctx))

	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("dense_ax_b"),
	})
	require.NoError(t, err)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 2}, bson.M{"$unset": bson.M{"a": 1}})
	require.NoError(t, err)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"b": 3}})
	require.NoError(t, err)
	require.Equal(t, []int32{3, 4, 5}, find("sparse_ax_b", bson.M{}))
	require.Equal(t, []int32{1, 2, 3, 4, 5, 6}, find("dense_ax_b", bson.M{}))

	command := bson.D{
		{Key: "find", Value: coll.Name()},
		{Key: "hint", Value: "sparse_ax_b"},
	}
	var explained struct {
		Planner bson.Raw `bson:"queryPlanner"`
	}
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{Key: "explain", Value: command}}).Decode(&explained))
	require.Contains(t, explained.Planner.String(), "sparse_ax_b")

	_, err = coll.Indexes().DropOne(ctx, "sparse_ax_b")
	require.NoError(t, err)
	_, err = coll.Find(ctx, bson.M{}, options.Find().SetHint("sparse_ax_b"))
	require.Error(t, err)
	require.ErrorContains(t, coll.Database().RunCommand(ctx, countCommand).Err(), "hint")
	_, err = coll.CountDocuments(ctx, bson.M{}, options.Count().SetHint("sparse_ax_b"))
	require.ErrorContains(t, err, "hint")
	require.Equal(t, []int32{1, 2, 3, 4, 5, 6}, find("dense_ax_b", bson.M{}))
}

func TestFindSparseIndexOrder(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLStore(t) && !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires ordered sparse index scans")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1}, bson.M{"_id": 2, "v": 2}, bson.M{"_id": 3, "v": bson.A{1, 4, 4}}, bson.M{"_id": 4, "v": 3},
	})
	require.NoError(t, err)
	key := bson.D{{"v", -1}}
	name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key, Options: options.Index().SetSparse(true)})
	require.NoError(t, err)
	find := func(opts *options.FindOptions) []int32 {
		t.Helper()
		cur, err := coll.Find(ctx, bson.D{}, opts)
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids
	}
	require.Equal(t, []int32{3, 4}, find(options.Find().SetHint(name).SetLimit(2)))
	// Only the array's smaller key falls inside these descending bounds.
	require.Equal(t, []int32{4, 2, 3}, find(options.Find().SetHint(key).SetMin(bson.D{{"v", 3}}).SetMax(bson.D{{"v", 0}})))
}

func TestFindSparseIndexUnique(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("unique sparse B-tree indexes require SQLite, PostgreSQL, MySQL, shared SQL storage or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	key := bson.D{{Key: "a.x", Value: 1}, {Key: "a.y", Value: -1}}
	model := mongo.IndexModel{Keys: key, Options: options.Index().SetName("unique_sparse").SetSparse(true).SetUnique(true)}
	insert := func(id int, fields bson.M) error {
		t.Helper()
		fields["_id"] = id
		_, err := coll.InsertOne(ctx, fields)
		return err
	}
	rows := func(entries ...bson.M) bson.M { return bson.M{"a": entries} }

	require.NoError(t, insert(1, bson.M{}))
	require.NoError(t, insert(2, rows(bson.M{}, bson.M{"x": int32(7)}, bson.M{"x": int64(7)}, bson.M{"y": 2})))
	require.NoError(t, insert(3, rows(bson.M{"x": float64(7), "y": nil})))

	_, err := coll.Indexes().CreateOne(ctx, model)
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	_, err = coll.DeleteOne(ctx, bson.M{"_id": 3})
	require.NoError(t, err)
	_, err = coll.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)

	require.NoError(t, insert(4, bson.M{}))
	require.NoError(t, insert(5, rows(bson.M{"x": 7, "y": 2})))
	require.True(t, mongo.IsDuplicateKeyError(insert(6, rows(bson.M{"x": float64(7), "y": nil}))))
	require.True(t, mongo.IsDuplicateKeyError(insert(7, rows(bson.M{"x": nil, "y": 2}))))

	require.NoError(t, insert(8, rows(bson.M{"x": bson.A{}})))
	require.NoError(t, insert(9, rows(bson.M{"x": nil})))
	require.True(t, mongo.IsDuplicateKeyError(insert(10, rows(bson.M{"x": bson.A{}}))))

	// A failed update must preserve the old document and its unique keys.
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 5}, bson.M{"$set": rows(bson.M{"x": 7})})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	require.True(t, mongo.IsDuplicateKeyError(insert(11, rows(bson.M{"x": 7, "y": 2}))))
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 5}, bson.M{"$unset": bson.M{"a": 1}})
	require.NoError(t, err)
	require.NoError(t, insert(11, rows(bson.M{"x": 7, "y": 2})))

	count, err := coll.CountDocuments(ctx, bson.M{}, options.Count().SetHint("unique_sparse"))
	require.NoError(t, err)
	require.EqualValues(t, 4, count)

	objectID := primitive.NewObjectID()
	require.NoError(t, insert(13, rows(bson.M{"x": objectID})))
	require.NoError(t, insert(14, rows(bson.M{"x": objectID.Hex()})))
	_, err = coll.DeleteOne(ctx, bson.M{"_id": 13})
	require.NoError(t, err)
	require.NoError(t, insert(13, rows(bson.M{"x": objectID})))

	long := strings.Repeat("x", 300)
	require.NoError(t, insert(15, rows(bson.M{"x": long + "a"})))
	require.NoError(t, insert(16, rows(bson.M{"x": long + "b"})))
	require.True(t, mongo.IsDuplicateKeyError(insert(17, rows(bson.M{"x": long + "a"}))))

	_, err = coll.Indexes().DropOne(ctx, "unique_sparse")
	require.NoError(t, err)
	require.NoError(t, insert(12, rows(bson.M{"x": 7})))
	require.NoError(t, coll.Drop(ctx))
	_, err = coll.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	require.NoError(t, insert(2, rows(bson.M{"x": 7})))
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []int{20, 21} {
		go func(id int) {
			<-start
			results <- insert(id, rows(bson.M{"x": "concurrent"}))
		}(id)
	}
	close(start)
	first, second := <-results, <-results
	if first == nil {
		first, second = second, first
	}
	require.True(t, mongo.IsDuplicateKeyError(first), "%v", first)
	require.NoError(t, second)

	require.NoError(t, coll.Drop(ctx))
	_, err = coll.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	require.NoError(t, insert(20, rows(bson.M{"x": "concurrent"})))
}

func TestFindSparseIndexDottedPositions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("sparse B-tree indexes require SQLite, MySQL, MariaDB, shared SQL storage or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": bson.A{1, 2}},
		bson.M{"_id": 2, "a": bson.M{"1": 2}},
		bson.M{"_id": 3, "a": bson.A{1}},
		bson.M{"_id": 4},
		bson.M{"_id": 5, "a": bson.A{bson.M{"01": nil}}},
	})
	require.NoError(t, err)
	for _, field := range []string{"a.1", "a.01"} {
		_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
			Keys: bson.D{{Key: field, Value: 1}}, Options: options.Index().SetName(field).SetSparse(true),
		})
		require.NoError(t, err)
	}

	check := func(field string, count int64, useIndex bool) {
		t.Helper()
		filter := bson.M{field: bson.M{"$exists": true}}
		n, err := coll.CountDocuments(ctx, filter)
		require.NoError(t, err)
		require.Equal(t, count, n)
		if setup.IsSQLite(t) || setup.IsMySQL(t) || setup.IsSQLStore(t) {
			var explain struct {
				Stats struct {
					Indexes []string `bson:"indexesUsed"`
				} `bson:"executionStats"`
			}
			command := bson.D{{Key: "find", Value: coll.Name()}, {Key: "filter", Value: filter}}
			require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
				{Key: "explain", Value: command}, {Key: "verbosity", Value: "executionStats"},
			}).Decode(&explain))
			require.Equal(t, useIndex, len(explain.Stats.Indexes) == 1 && explain.Stats.Indexes[0] == field)
		}
	}
	check("a.1", 2, true)
	check("a.01", 1, true)
	// Noncanonical numeric components name literal fields, including
	// when the sparse index is selected for equality or membership.
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 5}, bson.M{"$set": bson.M{"a": bson.A{bson.M{"01": "literal"}}}})
	require.NoError(t, err)
	for _, filter := range []bson.M{
		{"a.01": 2},
		{"a.01": "literal"},
		{"a.01": bson.M{"$in": bson.A{"literal", "other"}}},
		{"a.01": bson.M{"$gte": "lit", "$lt": "m"}},
		{"a.01": primitive.Regex{Pattern: "^lit"}},
		{"a.01": bson.M{"$regex": "^LIT", "$options": "i"}},
	} {
		want := int64(1)
		if filter["a.01"] == 2 {
			want = 0
		}
		n, err := coll.CountDocuments(ctx, filter)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}

}

func TestFindSparseIndexDottedNull(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("sparse B-tree indexes require SQLite, MySQL, MariaDB, shared SQL storage or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1},
		bson.M{"_id": 2, "a": bson.A{bson.M{}, bson.M{"x": "match"}}},
		bson.M{"_id": 3, "a": bson.A{bson.M{"y": 2}}},
		bson.M{"_id": 4, "a": bson.M{"x": nil}},
		bson.M{"_id": 5, "a": bson.M{"x": bson.A{}}},
		bson.M{"_id": 6, "a": bson.A{}},
		bson.M{"_id": 7, "a": bson.A{1}},
		bson.M{"_id": 8, "a": 1},
	})
	require.NoError(t, err)
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "a.x", Value: 1}}, Options: options.Index().SetName("sparse_ax").SetSparse(true),
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		value any
		ids   []int32
	}{
		{"literal", nil, []int32{1, 2, 3, 4, 8}},
		{"equal", bson.M{"$eq": nil}, []int32{1, 2, 3, 4, 8}},
		{"gte", bson.M{"$gte": nil}, []int32{1, 2, 3, 4, 8}},
		{"lte", bson.M{"$lte": nil}, []int32{1, 2, 3, 4, 8}},
		{"in", bson.M{"$in": bson.A{nil, "match"}}, []int32{1, 2, 3, 4, 8}},
		{"ne", bson.M{"$ne": nil}, []int32{5, 6, 7}},
		{"nin", bson.M{"$nin": bson.A{nil, "match"}}, []int32{5, 6, 7}},
		{"not equal", bson.M{"$not": bson.M{"$eq": nil}}, []int32{5, 6, 7}},
		{"not in", bson.M{"$not": bson.M{"$in": bson.A{nil, "match"}}}, []int32{5, 6, 7}},
		{"double negation", bson.M{"$not": bson.M{"$not": bson.M{"$eq": nil}}}, []int32{1, 2, 3, 4, 8}},
		{"not a conjunction across branches", bson.M{"$not": bson.M{"$eq": nil, "$gte": "match"}}, []int32{1, 3, 4, 5, 6, 7, 8}},
		{"exists and equality", bson.M{"$exists": true, "$eq": nil}, []int32{2, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"a.x": tc.value}
			cursor, err := coll.Find(ctx, filter, options.Find().SetSort(bson.M{"_id": 1}))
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
			n, err := coll.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, len(tc.ids), n)
		})
	}
}

func TestFindPositionalDottedNull(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("positional null comparison coverage requires SQLite or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1},
		bson.M{"_id": 2, "a": bson.A{}},
		bson.M{"_id": 3, "a": bson.A{1}},
		bson.M{"_id": 4, "a": bson.A{nil}},
		bson.M{"_id": 5, "a": bson.A{bson.A{nil}}},
		bson.M{"_id": 6, "a": bson.A{bson.M{"x": 1}}},
		bson.M{"_id": 7, "a": bson.A{bson.M{"0": nil}}},
		bson.M{"_id": 8, "a": bson.A{bson.A{bson.M{"x": nil}}}},
		bson.M{"_id": 9, "a": bson.M{"0": bson.M{"x": 1}}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, field string
		value       any
		ids         []int32
	}{
		{"exists position", "a.0", bson.M{"$exists": true}, []int32{3, 4, 5, 6, 7, 8, 9}},
		{"missing position", "a.0", bson.M{"$exists": false}, []int32{1, 2}},
		{"exists child", "a.0.x", bson.M{"$exists": true}, []int32{6, 8, 9}},
		{"missing child", "a.0.x", bson.M{"$exists": false}, []int32{1, 2, 3, 4, 5, 7}},
		{"not exists", "a.0.x", bson.M{"$not": bson.M{"$exists": true}}, []int32{1, 2, 3, 4, 5, 7}},
		{"exists numeric literal", "a.00", bson.M{"$exists": true}, nil},
		{"missing and null", "a.0.x", bson.M{"$exists": false, "$eq": nil}, []int32{1, 7}},
		{"position scalar", "a.0", 1, []int32{3}},
		{"position array equality", "a.0", bson.A{nil}, []int32{5}},
		{"position array operator", "a.0", bson.M{"$eq": bson.A{nil}}, []int32{5}},
		{"position array negation", "a.0", bson.M{"$ne": bson.A{nil}}, []int32{1, 2, 3, 4, 6, 7, 8, 9}},
		{"position non-null membership", "a.0", bson.M{"$in": bson.A{1, bson.A{nil}}}, []int32{3, 5}},
		{"position non-null negated membership", "a.0", bson.M{"$nin": bson.A{1, bson.A{nil}}}, []int32{1, 2, 4, 6, 7, 8, 9}},
		{"literal numeric equality", "a.00", 1, nil},
		{"position scalar range", "a.0", bson.M{"$gte": 1, "$lte": 1}, []int32{3}},
		{"position mixed range", "a.0", bson.M{"$gt": 0, "$lt": 2}, []int32{3}},
		{"position array lower range", "a.0", bson.M{"$gt": bson.A{nil}}, []int32{8}},
		{"position array upper range", "a.0", bson.M{"$lte": bson.A{nil}}, []int32{5}},
		{"position array type bracket", "a.0", bson.M{"$lt": 2}, []int32{3}},
		{"position array range under negation", "a.0", bson.M{"$not": bson.M{"$gt": bson.A{nil}}}, []int32{1, 2, 3, 4, 5, 6, 7, 9}},
		{"position", "a.0", nil, []int32{1, 4, 6, 7}},
		{"position negated", "a.0", bson.M{"$not": bson.M{"$eq": nil}}, []int32{2, 3, 5, 8, 9}},
		{"position in", "a.0", bson.M{"$in": bson.A{nil, bson.A{nil}}}, []int32{1, 4, 5, 6, 7}},
		{"position nin", "a.0", bson.M{"$nin": bson.A{nil, bson.A{nil}}}, []int32{2, 3, 8, 9}},
		{"position child", "a.0.x", bson.M{"$eq": nil}, []int32{1, 6, 7, 8}},
		{"nested positions", "a.0.0", nil, []int32{1, 5, 6, 7, 8, 9}},
		{"literal numeric spelling", "a.00", nil, []int32{1, 6, 7, 9}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{tc.field: tc.value}
			cursor, err := coll.Find(ctx, filter, options.Find().SetSort(bson.M{"_id": 1}))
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
		})
	}
}

func TestFindDottedDocumentEquality(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("dotted document equality coverage requires SQLite or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	value := bson.D{{Key: "x", Value: 1}, {Key: "y", Value: bson.A{2}}}
	reordered := bson.D{{Key: "y", Value: bson.A{2}}, {Key: "x", Value: 1}}
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": bson.M{"x": value}},
		bson.M{"_id": 2, "a": bson.M{"x": bson.A{value, reordered}}},
		bson.M{"_id": 3, "a": bson.M{"x": bson.A{bson.A{value}}}},
		bson.M{"_id": 4, "a": bson.M{"x": reordered}},
		bson.M{"_id": 5, "a": bson.M{"x": bson.M{"x": 1, "y": 2}}},
		bson.M{"_id": 6, "a": bson.A{bson.M{}, bson.M{"x": value}}},
		bson.M{"_id": 7, "a": bson.A{bson.M{"01": value}}},
		bson.M{"_id": 8, "a": bson.A{value}},
		bson.M{"_id": 9, "a": bson.A{bson.A{value}}},
		bson.M{"_id": 10, "a": bson.M{"x": bson.A{bson.D{}}}},
	})
	require.NoError(t, err)

	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "a.x", Value: 1}}, Options: options.Index().SetName("doc_sparse").SetSparse(true),
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, path string
		value      any
		ids        []int32
	}{
		{"literal", "a.x", value, []int32{1, 2, 6}},
		{"explicit equality", "a.x", bson.M{"$eq": value}, []int32{1, 2, 6}},
		{"inequality", "a.x", bson.M{"$ne": value}, []int32{3, 4, 5, 7, 8, 9, 10}},
		{"membership", "a.x", bson.M{"$in": bson.A{value}}, []int32{1, 2, 6}},
		{"negated membership", "a.x", bson.M{"$nin": bson.A{value}}, []int32{3, 4, 5, 7, 8, 9, 10}},
		{"empty document", "a.x", bson.D{}, []int32{10}},
		{"literal numeric key", "a.01", value, []int32{7}},
		{"explicit array slot", "a.0", value, []int32{8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{tc.path: tc.value}
			cursor, err := coll.Find(ctx, filter, options.Find().SetSort(bson.M{"_id": 1}))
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
			if setup.IsSQLite(t) && tc.path == "a.x" {
				var explain struct {
					Stats struct {
						Indexes []string `bson:"indexesUsed"`
					} `bson:"executionStats"`
				}
				command := bson.D{{Key: "find", Value: coll.Name()}, {Key: "filter", Value: filter}}
				require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
					{Key: "explain", Value: command}, {Key: "verbosity", Value: "executionStats"},
				}).Decode(&explain))
				switch tc.name {
				case "inequality", "negated membership":
					require.NotContains(t, explain.Stats.Indexes, "doc_sparse")
				default:
					require.Contains(t, explain.Stats.Indexes, "doc_sparse")
				}
			}

			n, err := coll.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, len(tc.ids), n)
		})
	}
}

func TestFindDottedRegexPositions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMongoDB(t) {
		t.Skip("dotted regex comparison coverage requires SQLite or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": bson.A{"MATCH"}},
		bson.M{"_id": 2, "a": bson.A{bson.A{"MATCH"}}},
		bson.M{"_id": 3, "a": bson.A{bson.M{"0": "alias"}}},
		bson.M{"_id": 4, "a": bson.A{bson.M{"00": "MATCH"}}},
		bson.M{"_id": 5, "a": bson.M{"0": bson.A{"MATCH"}}},
		bson.M{"_id": 6, "a": bson.M{"0": primitive.Regex{Pattern: "^match", Options: "i"}}},
		bson.M{"_id": 7},
	})
	require.NoError(t, err)
	regex := primitive.Regex{Pattern: "^match", Options: "i"}
	for _, tc := range []struct {
		name, path string
		value      any
		ids        []int32
	}{
		{"literal", "a.0", regex, []int32{1, 5, 6}},
		{"operator with options", "a.0", bson.M{"$regex": "^match", "$options": "i"}, []int32{1, 5, 6}},
		{"regex alias", "a.00", regex, []int32{4}},
		{"literal negation", "a.0", bson.M{"$not": regex}, []int32{2, 3, 4, 7}},
		{"operator negation", "a.0", bson.M{"$not": bson.M{"$regex": "^match", "$options": "i"}}, []int32{2, 3, 4, 7}},
		{"membership and options", "a.0", bson.M{"$regex": "^match", "$options": "i", "$nin": bson.A{"MATCH"}}, []int32{6}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{tc.path: tc.value}
			cursor, err := coll.Find(ctx, filter, options.Find().SetSort(bson.M{"_id": 1}))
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
			n, err := coll.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, len(tc.ids), n)
		})
	}
}

func TestFindPostgreSQLSparseIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires native PostgreSQL or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1},
		bson.M{"_id": 2, "a": bson.A{bson.M{}, bson.M{"x": "value"}}},
		bson.M{"_id": 3, "a": bson.A{bson.M{"y": 2}}},
		bson.M{"_id": 4, "b": nil},
		bson.M{"_id": 5, "a": bson.M{"x": bson.A{}}},
		bson.M{"_id": 6, "a": bson.A{}},
		bson.M{"_id": 7, "a": bson.A{bson.M{"x": 7}}},
	})
	require.NoError(t, err)
	key := bson.D{{Key: "a.x", Value: 1}, {Key: "b", Value: -1}}
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: key, Options: options.Index().SetName("sparse_ax_b").SetSparse(true),
	})
	require.NoError(t, err)
	cursor, err := coll.Indexes().List(ctx)
	require.NoError(t, err)
	var indexes []bson.M
	require.NoError(t, cursor.All(ctx, &indexes))
	require.Len(t, indexes, 2)
	require.Equal(t, "sparse_ax_b", indexes[1]["name"])
	require.Equal(t, true, indexes[1]["sparse"])

	find := func(hint any, filter bson.M, want []int32) {
		t.Helper()
		opts := options.Find().SetSort(bson.M{"_id": 1})
		if hint != nil {
			opts.SetHint(hint)
		}
		cursor, err := coll.Find(ctx, filter, opts)
		require.NoError(t, err)
		var rows []struct {
			ID int32 `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		require.Equal(t, want, ids)
	}
	find(key, bson.M{}, []int32{2, 4, 5, 7})
	find(nil, bson.M{"b": nil}, []int32{1, 2, 3, 4, 5, 6, 7})
	find(nil, bson.M{"a": bson.M{"$elemMatch": bson.M{"x": 7}}}, []int32{7})
	find(nil, bson.M{"a": bson.M{"$elemMatch": bson.M{"x": nil}}}, []int32{2, 3})
	find(nil, bson.M{"a.x": bson.M{"$exists": true}}, []int32{2, 5, 7})
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 2}, bson.M{"$unset": bson.M{"a": 1}})
	require.NoError(t, err)
	_, err = coll.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"b": 3}})
	require.NoError(t, err)
	find("sparse_ax_b", bson.M{}, []int32{3, 4, 5, 7})

	// Bound and order the BSON keys of a sparse index without allowing
	// the missing branch to supply a synthetic null key.
	opts := options.Find().SetHint("sparse_ax_b").
		SetMin(bson.D{{Key: "a.x", Value: nil}, {Key: "b", Value: 3}}).
		SetMax(bson.D{{Key: "a.x", Value: 8}, {Key: "b", Value: nil}}).
		SetSkip(1).SetLimit(1).SetBatchSize(1)
	cursor, err = coll.Find(ctx, bson.M{}, opts)
	require.NoError(t, err)
	var bounded []bson.M
	require.NoError(t, cursor.All(ctx, &bounded))
	require.Len(t, bounded, 1)
	require.EqualValues(t, 4, bounded[0]["_id"])

	n, err := coll.CountDocuments(ctx, bson.M{}, options.Count().SetHint("sparse_ax_b"))
	require.NoError(t, err)
	require.EqualValues(t, 4, n)
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "a.0.x", Value: 1}}, Options: options.Index().SetName("positional_sparse").SetSparse(true),
	})
	require.NoError(t, err)
	find("positional_sparse", bson.M{}, []int32{7})
}

func TestFindExistsOperands(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1}, bson.M{"_id": 2, "a": nil}, bson.M{"_id": 3, "a": bson.A{}},
		bson.M{"_id": 4, "a": bson.A{bson.M{}, bson.M{"b": nil}}},
		bson.M{"_id": 5, "a": bson.M{"b": false}},
		bson.M{"_id": 6, "a": bson.A{bson.M{"b": 0}}},
	})
	require.NoError(t, err)
	zero, err := primitive.ParseDecimal128("-0.00")
	require.NoError(t, err)
	for _, tc := range []struct {
		path             string
		present, missing []int32
	}{
		{"a", []int32{2, 3, 4, 5, 6}, []int32{1}},
		{"a.b", []int32{4, 5, 6}, []int32{1, 2, 3}},
		{"a.0.b", []int32{6}, []int32{1, 2, 3, 4, 5}},
	} {
		check := func(expr bson.M, want []int32) {
			t.Helper()
			cur, err := c.Find(ctx, bson.M{tc.path: expr}, options.Find().SetSort(bson.M{"_id": 1}))
			require.NoError(t, err)
			var rows []struct {
				ID int32 `bson:"_id"`
			}
			require.NoError(t, cur.All(ctx, &rows))
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.Equal(t, want, ids, "%s %#v", tc.path, expr)
		}
		for _, v := range []any{-1, int64(2), "", "false", bson.A{}, bson.M{}} {
			check(bson.M{"$exists": v}, tc.present)
		}
		for _, v := range []any{0, int64(0), 0.0, zero, nil} {
			check(bson.M{"$exists": v}, tc.missing)
		}
		check(bson.M{"$not": bson.M{"$exists": 0}}, tc.present)
		check(bson.M{"$not": bson.M{"$exists": "yes"}}, tc.missing)
	}
}

func TestFindSparseNumericElement(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires sparse indexes")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": bson.A{bson.M{"1": 2, "tag": true, "01": 3}}},
		bson.M{"_id": 2, "a": bson.A{bson.A{0, 2}}},
		bson.M{"_id": 6, "a": bson.A{bson.A{0, "slot"}}},
		bson.M{"_id": 3, "a": bson.A{bson.M{"tag": true}}},
		bson.M{"_id": 4, "a": bson.A{}},
		bson.M{"_id": 5, "a": bson.A{bson.M{"1": 2}}},
	})
	require.NoError(t, err)
	for _, key := range []string{"a.1", "a.01"} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{key, 1}}, Options: options.Index().SetName(key).SetSparse(true)})
		require.NoError(t, err)
	}
	check := func(child bson.M, index string, want ...int32) {
		t.Helper()
		filter := bson.M{"a": bson.M{"$elemMatch": child}}
		opts := options.Find().SetSort(bson.M{"_id": 1})
		if setup.IsMongoDB(t) {
			// MongoDB 8 and 9 can omit the nested array for {1:2, tag:null}
			// with automatic planning. Compare against exhaustive matching.
			opts.SetHint(bson.D{{"$natural", 1}})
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
		if setup.IsMongoDB(t) || setup.IsPostgreSQL(t) {
			return
		}
		var out struct {
			Stats struct {
				Indexes []string `bson:"indexesUsed"`
			} `bson:"executionStats"`
		}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", bson.D{{"find", c.Name()}, {"filter", filter}}}, {"verbosity", "executionStats"}}).Decode(&out))
		if index == "" {
			require.Empty(t, out.Stats.Indexes, "%v", filter)
		} else {
			require.Contains(t, out.Stats.Indexes, index, "%v", filter)
		}
	}
	check(bson.M{"01": 3}, "a.01", 1)
	check(bson.M{"1": "slot"}, "", 6)
	check(bson.M{"1": bson.M{"$in": bson.A{"slot"}}}, "", 6)
	check(bson.M{"1": 2}, "", 1, 2, 5)
	check(bson.M{"1": 2, "tag": true}, "a.1", 1)
	check(bson.M{"1": 2, "tag": nil}, "", 2, 5)
	check(bson.M{"$or": bson.A{bson.M{"1": 2}, bson.M{"tag": true}}}, "", 1, 2, 3, 5)
}
