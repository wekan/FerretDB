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
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func requireIndexBoundsBackend(t *testing.T) {
	t.Helper()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("explicit B-tree bounds require SQLite, MySQL, PostgreSQL, shared SQL, or MongoDB")
	}
}

func TestFindIndexBounds(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 0, "a": -9, "b": "z"},
		bson.M{"_id": 1, "a": 2, "b": "z"},
		bson.M{"_id": 2, "a": 10, "b": "a"},
		bson.M{"_id": 3, "a": 10, "b": "m"},
		bson.M{"_id": 4, "a": 10, "b": "z"},
		bson.M{"_id": 5, "a": "2", "b": "z"},
		bson.M{"_id": 6, "a": bson.A{1, 25}, "b": "z"},
	})
	require.NoError(t, err)
	desc := bson.D{{Key: "a", Value: -1}, {Key: "b", Value: 1}}
	_, err = coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "a", Value: 1}}, Options: options.Index().SetName("ascending")},
		{Keys: desc, Options: options.Index().SetName("descending")},
	})
	require.NoError(t, err)
	tests := []struct {
		name    string
		options bson.D
		ids     []int
		code    int32
	}{
		{"inclusive minimum and exclusive maximum", bson.D{{Key: "hint", Value: "ascending"}, {Key: "min", Value: bson.M{"a": 2}}, {Key: "max", Value: bson.M{"a": 10}}}, []int{1}, 0},
		{"descending compound", bson.D{{Key: "hint", Value: desc}, {Key: "min", Value: bson.D{{Key: "a", Value: 10}, {Key: "b", Value: "m"}}}, {Key: "max", Value: bson.D{{Key: "a", Value: 2}, {Key: "b", Value: "z"}}}}, []int{3, 4}, 0},
		{"one-sided with limit", bson.D{{Key: "hint", Value: "ascending"}, {Key: "min", Value: bson.M{"a": 25}}, {Key: "limit", Value: 1}}, []int{5}, 0},
		{"maximum only", bson.D{{Key: "hint", Value: "ascending"}, {Key: "max", Value: bson.M{"a": 2}}}, []int{0, 6}, 0},
		{"needs hint", bson.D{{Key: "min", Value: bson.M{"a": 2}}}, nil, 291},
		{"literal ID equality needs a hint", bson.D{{Key: "filter", Value: bson.M{"_id": 3}}, {Key: "min", Value: bson.M{"_id": 1}}}, nil, 291},
		{"hinted ID equality respects the bounds", bson.D{{Key: "filter", Value: bson.M{"_id": 3}}, {Key: "hint", Value: "_id_"}, {Key: "min", Value: bson.M{"_id": 4}}}, []int{}, 0},
		{"requires all compound fields", bson.D{{Key: "hint", Value: desc}, {Key: "min", Value: bson.M{"a": 10}}}, nil, 51174},
		{"incompatible bound names", bson.D{{Key: "hint", Value: "ascending"}, {Key: "min", Value: bson.M{"a": 2}}, {Key: "max", Value: bson.M{"b": 10}}}, nil, 51176},
		{"equal bounds", bson.D{{Key: "hint", Value: "ascending"}, {Key: "min", Value: bson.M{"a": 2}}, {Key: "max", Value: bson.M{"a": 2}}}, nil, 51175},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd := bson.D{{Key: "find", Value: coll.Name()}, {Key: "sort", Value: bson.M{"_id": 1}}, {Key: "projection", Value: bson.M{"_id": 1}}, {Key: "batchSize", Value: 1}}
			cmd = append(cmd, tc.options...)
			cursor, err := coll.Database().RunCommandCursor(ctx, cmd)
			if tc.code != 0 {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, tc.code, cmdErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []struct {
				ID int `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			ids := make([]int, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.Equal(t, tc.ids, ids)
			var explain bson.M
			require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{Key: "explain", Value: cmd}, {Key: "verbosity", Value: "executionStats"}}).Decode(&explain))
			stats := explain["executionStats"].(bson.M)
			require.EqualValues(t, len(ids), stats["nReturned"])
		})
	}
}

func TestFindIndexBoundsSymbolOrder(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	const prefix = "zzzzzzzzzzzzzzzé" // The stored prefix ends inside a UTF-8 character.
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "k": "z"},
		bson.M{"_id": 2, "k": primitive.Symbol("d")},
		bson.M{"_id": 3, "k": bson.A{"a", primitive.Symbol("c")}},
		bson.M{"_id": 4, "k": "b"},
		bson.M{"_id": 5, "k": prefix + "a"},
		bson.M{"_id": 6, "k": primitive.Symbol(prefix + "b")},
		bson.M{"_id": 7, "k": prefix + "c"},
	})
	require.NoError(t, err)
	name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"k", 1}}, Options: options.Index().SetName("by_key")})
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		min, max any
		ids      []int
	}{
		{"unbounded", nil, nil, []int{3, 4}},
		{"bounded", primitive.Symbol("b"), "z", []int{4, 3}},
		{"long prefix", prefix + "b", prefix + "c", []int{6}},
		{"exclusive", "c", primitive.Symbol("d"), []int{3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Find().SetHint(name).SetLimit(2).SetBatchSize(1)
			if tc.min != nil {
				opts.SetMin(bson.M{"k": tc.min}).SetMax(bson.M{"k": tc.max})
			}
			cursor, err := coll.Find(ctx, bson.D{}, opts)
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

func TestFindIndexBoundsCorrelatedArray(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "pairs": bson.A{bson.M{"x": 1, "y": 2}, bson.M{"x": 2, "y": 1}}},
		bson.M{"_id": 2, "pairs": bson.A{bson.M{"x": 1, "y": 1}, bson.M{"x": 2, "y": 2}}},
		bson.M{"_id": 3, "pairs": bson.A{bson.M{"x": 1, "y": 1}}},
	})
	require.NoError(t, err)
	key := bson.D{{Key: "pairs.x", Value: 1}, {Key: "pairs.y", Value: 1}}
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: key})
	require.NoError(t, err)

	// IDs 2 and 3 each contribute (1,1). ID 1 only contributes (1,2)
	// and (2,1), even though its independent field values contain both 1s.
	cursor, err := coll.Find(ctx, bson.D{}, options.Find().
		SetHint(key).
		SetMin(bson.D{{Key: "pairs.x", Value: 1}, {Key: "pairs.y", Value: 1}}).
		SetMax(bson.D{{Key: "pairs.x", Value: 1}, {Key: "pairs.y", Value: 2}}).
		SetBatchSize(1).
		SetLimit(2))
	require.NoError(t, err)
	var rows []struct {
		ID int `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.ElementsMatch(t, []int{2, 3}, []int{rows[0].ID, rows[1].ID})
}

func TestFindIndexBoundsOrder(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 40, "a": bson.A{1, 21, 12}},
		bson.M{"_id": 30, "a": 11},
		bson.M{"_id": 20, "a": 3},
		bson.M{"_id": 10, "a": bson.A{10, 3.5, 15}},
		bson.M{"_id": 50, "a": "2"},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name        string
		direction   int
		min, max    any
		skip, limit int64
		ids         []int
	}{
		{"ascending", 1, 2, "3", 0, 0, []int{20, 10, 30, 40, 50}},
		{"ascending with skip and limit", 1, 5, "3", 1, 2, []int{30, 40}},
		{"descending", -1, "3", 2, 0, 0, []int{50, 40, 10, 30, 20}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hint := bson.D{{Key: "a", Value: tc.direction}}
			_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: hint})
			require.NoError(t, err)
			cursor, err := coll.Find(ctx, bson.D{}, options.Find().
				SetHint(hint).SetMin(bson.M{"a": tc.min}).SetMax(bson.M{"a": tc.max}).
				SetProjection(bson.M{"_id": 1}).SetBatchSize(1).SetSkip(tc.skip).SetLimit(tc.limit))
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

func TestFindIndexBoundsNumericPaths(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "items": bson.A{bson.M{"score": 4, "9": 6}, bson.M{"score": 9}}},
		bson.M{"_id": 2, "items": bson.A{bson.M{"score": 9}, bson.M{"score": 4, "9": 5}}},
		bson.M{"_id": 3, "items": bson.M{"0": bson.M{"score": 5}, "9": 3}},
		bson.M{"_id": 4, "items": bson.A{}},
		bson.M{"_id": 5, "nested": bson.A{bson.A{1, 2}}},
		bson.M{"_id": 6, "nested": bson.A{1, 2}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name           string
		hint, min, max bson.D
		want           []int
	}{
		{"array position and numeric object field",
			bson.D{{Key: "items.0.score", Value: 1}}, bson.D{{Key: "items.0.score", Value: 4}}, bson.D{{Key: "items.0.score", Value: 6}}, []int{1, 3}},
		{"missing position falls back to child fields",
			bson.D{{Key: "items.9", Value: 1}}, bson.D{{Key: "items.9", Value: 3}}, bson.D{{Key: "items.9", Value: 7}}, []int{3, 2, 1}},
		{"positional component with multikey sibling",
			bson.D{{Key: "items.0.score", Value: 1}, {Key: "items.score", Value: -1}},
			bson.D{{Key: "items.0.score", Value: 4}, {Key: "items.score", Value: 10}},
			bson.D{{Key: "items.0.score", Value: 4}, {Key: "items.score", Value: 5}}, []int{1}},
		{"selected nested array is a whole key",
			bson.D{{Key: "nested.0", Value: 1}}, bson.D{{Key: "nested.0", Value: bson.A{1, 2}}}, bson.D{{Key: "nested.0", Value: bson.A{1, 3}}}, []int{5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: tc.hint})
			require.NoError(t, err)
			cursor, err := coll.Find(ctx, bson.D{}, options.Find().SetHint(tc.hint).SetMin(tc.min).SetMax(tc.max).SetBatchSize(1))
			require.NoError(t, err)
			var rows []struct {
				ID int `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []int
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.Equal(t, tc.want, ids)
		})
	}
}

func TestNumericIndexRejectsAmbiguousArrayField(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("numeric B-tree index key validation requires SQLite, PostgreSQL, MySQL, a shared SQL backend, or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	ambiguous := bson.A{bson.M{"score": 4}, bson.M{"0": bson.M{"score": 6}}}
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1, "items": ambiguous})
	require.NoError(t, err)
	model := mongo.IndexModel{Keys: bson.D{{Key: "items.0.score", Value: 1}}}
	_, err = coll.Indexes().CreateOne(ctx, model)
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 16746, commandErr.Code)
	_, err = coll.DeleteOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	index, err := coll.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	_, err = coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "items": bson.A{bson.M{"score": 4}}},
		bson.M{"_id": 2, "items": ambiguous},
		bson.M{"_id": 3, "items": bson.A{bson.M{"score": 6}}},
	}, options.InsertMany().SetOrdered(false))
	var bulkErr mongo.BulkWriteException
	require.ErrorAs(t, err, &bulkErr)
	require.Len(t, bulkErr.WriteErrors, 1)
	require.Equal(t, 1, bulkErr.WriteErrors[0].Index)
	require.Equal(t, 16746, bulkErr.WriteErrors[0].Code)

	_, err = coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"items": ambiguous}})
	var writeErr mongo.WriteException
	require.ErrorAs(t, err, &writeErr)
	require.Len(t, writeErr.WriteErrors, 1)
	require.Equal(t, 16746, writeErr.WriteErrors[0].Code)
	_, err = coll.BulkWrite(ctx, []mongo.WriteModel{
		mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": 1}).SetUpdate(bson.M{"$set": bson.M{"status": "first"}}),
		mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": 1}).SetUpdate(bson.M{"$set": bson.M{"items": ambiguous}}),
		mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": 3}).SetUpdate(bson.M{"$set": bson.M{"status": "last"}}),
	}, options.BulkWrite().SetOrdered(false))
	require.ErrorAs(t, err, &bulkErr)
	require.Len(t, bulkErr.WriteErrors, 1)
	require.Equal(t, 1, bulkErr.WriteErrors[0].Index)
	require.Equal(t, 16746, bulkErr.WriteErrors[0].Code)
	n, err := coll.CountDocuments(ctx, bson.M{"status": bson.M{"$exists": true}})
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	var doc bson.M
	require.NoError(t, coll.FindOne(ctx, bson.M{"_id": 1}).Decode(&doc))
	require.Len(t, doc["items"], 1)
	_, err = coll.Indexes().DropOne(ctx, index)
	require.NoError(t, err)
	_, err = coll.InsertOne(ctx, bson.M{"_id": 2, "items": ambiguous})
	require.NoError(t, err)
}

func TestFindIndexBoundsPhysicalRange(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	objectID := func(n byte) primitive.ObjectID { return primitive.ObjectID{11: n} }
	negativeTime := func(milliseconds int64) time.Time { return time.UnixMilli(-milliseconds) }
	ts := func(n uint32) primitive.Timestamp { return primitive.Timestamp{T: 10, I: n} }
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "num": int32(1), "sym": primitive.Symbol("key-a"), "a": objectID(2), "o": bson.M{"x": objectID(2)}, "b": false, "d": negativeTime(110), "e": negativeTime(110), "t": ts(1), "s": "tenant-", "q": "key\"a", "text": "alpha"},
		bson.M{"_id": 2, "num": 2.5, "sym": "key-b", "a": objectID(3), "o": bson.A{bson.M{"x": objectID(3)}}, "b": true, "d": negativeTime(120), "e": time.UnixMilli(1), "t": ts(2), "s": "tenant-\nvalue", "q": "key\"b", "text": "beta"},
		bson.M{"_id": 3, "num": int64(3), "sym": primitive.Symbol("key-c"), "a": objectID(4), "o": bson.A{bson.M{"x": objectID(4)}}, "d": negativeTime(130), "e": time.UnixMilli(23), "t": ts(3), "s": "tenant-<tag>", "q": "key\"z", "text": "zulu"},
		bson.M{"_id": 4, "num": "three", "sym": false, "a": objectID(2).Hex(), "b": bson.A{true, false}, "s": "tenant-z", "q": "key\\b", "text": false},
		bson.M{"_id": 5, "num": bson.A{-1, 2.25}, "sym": bson.A{primitive.Symbol("key-bb"), "outside"}, "a": bson.A{objectID(1), objectID(3)}, "o": bson.M{"x": bson.A{objectID(1), objectID(3)}}, "s": bson.A{"other", "tenant-\\key"}, "q": bson.A{"key\"z", "key\"b"}, "text": bson.A{"omega", "beta"}},
		bson.M{"_id": 6, "num": negativeTime(110), "sym": "key-z", "s": "tenant-ä", "q": "key", "text": "\nnot"},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		field      string
		direction  int
		start, end any
		ids        []int
	}{
		{"num", -1, int64(3), float64(1), []int{2, 3, 5}},
		{"num", 1, 2.25, int32(3), []int{2, 5}},
		{"num", 1, int32(3), negativeTime(100), []int{3, 4, 6}},
		{"a", 1, objectID(2), objectID(4), []int{1, 2, 5}},
		{"o.x", -1, objectID(4), objectID(2), []int{2, 3, 5}},
		{"b", 1, false, true, []int{1, 4}},
		{"d", 1, negativeTime(130), negativeTime(90), []int{1, 2, 3}},
		{"e", 1, negativeTime(110), time.UnixMilli(10), []int{1, 2}},
		{"t", 1, ts(1), ts(3), []int{1, 2}},
		{"s", 1, "tenant-", "tenant-z", []int{1, 2, 3, 5}},
		{"s", 1, "tenant-\x00", "tenant-z", []int{2, 3, 5}},
		{"q", 1, "key\"a", "key\"z", []int{1, 2, 5}},
		{"sym", 1, primitive.Symbol("key-a"), "key-c", []int{1, 2, 5}},
		{"sym", -1, primitive.Symbol("key-c"), "key-a", []int{2, 3, 5}},
		{"sym", 1, primitive.Symbol("key-b"), primitive.Symbol("key-z"), []int{2, 3, 5}},
		{"text", 1, "alpha", "omega", []int{1, 2, 5}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			hint := bson.D{{Key: tc.field, Value: tc.direction}}
			name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: hint})
			require.NoError(t, err)
			command := bson.D{
				{Key: "find", Value: coll.Name()},
				{Key: "hint", Value: name},
				{Key: "min", Value: bson.M{tc.field: tc.start}},
				{Key: "max", Value: bson.M{tc.field: tc.end}},
				{Key: "sort", Value: bson.M{"_id": 1}},
			}
			cursor, err := coll.Database().RunCommandCursor(ctx, command)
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
			// Serialized JSON indexes cannot seek on numeric bounds.
			if (setup.IsSQLite(t) || setup.IsMySQL(t)) && tc.field != "num" {
				var explain struct {
					Planner bson.Raw `bson:"queryPlanner"`
					Stats   struct {
						Indexes []string `bson:"indexesUsed"`
					} `bson:"executionStats"`
				}
				require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{Key: "explain", Value: command},
					{Key: "verbosity", Value: "executionStats"}}).Decode(&explain))
				if setup.IsSQLite(t) {
					require.Contains(t, explain.Planner.String(), "SEARCH")
				} else {
					// MySQL JSON v2 reports the range on an index input node.
					require.Regexp(t, `"access_type"\s*:\s*"range"|"index_access_type"\s*:\s*"index_range_scan"`, explain.Planner.String())
				}
				require.Equal(t, []string{name}, explain.Stats.Indexes)
			} else if setup.IsSQLStore(t) {
				var explain struct {
					Planner bson.M `bson:"queryPlanner"`
					Stats   struct {
						Indexes []string `bson:"indexesUsed"`
					} `bson:"executionStats"`
				}
				require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&explain))
				require.Equal(t, "IXSCAN", explain.Planner["stage"])
				require.Equal(t, name, explain.Planner["indexName"])
				require.Equal(t, []string{name}, explain.Stats.Indexes)
			} else if setup.IsPostgreSQL(t) {
				var explain struct {
					Stats struct {
						Candidates int64 `bson:"nCandidatesRead"`
					} `bson:"executionStats"`
				}
				err := coll.Database().RunCommand(ctx, bson.D{{Key: "explain", Value: command},
					{Key: "verbosity", Value: "executionStats"}}).Decode(&explain)
				require.NoError(t, err)
				switch tc.field {
				case "b", "d", "e", "t", "sym":
					require.Less(t, explain.Stats.Candidates, int64(6))
				}

			}
		})
	}
}

func TestCompoundIndexRejectsParallelArrays(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("compound key validation requires SQLite, PostgreSQL, MySQL, a shared SQL backend, or MongoDB")
	}
	ctx, coll := setup.Setup(t)
	keys := bson.D{{Key: "items.a", Value: 1}, {Key: "items.b", Value: 1}}
	parallel := bson.A{bson.M{"a": 1, "b": 1}, bson.M{"a": bson.A{2}, "b": bson.A{3}}}
	shared := bson.A{bson.M{"a": bson.A{1, 2}, "b": 1}, bson.M{"a": 3, "b": bson.A{2, 3}}}
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1, "items": parallel})
	require.NoError(t, err)
	model := mongo.IndexModel{Keys: keys}
	_, err = coll.Indexes().CreateOne(ctx, model)
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 171, commandErr.Code)
	require.Equal(t, "CannotIndexParallelArrays", commandErr.Name)
	_, err = coll.DeleteOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	name, err := coll.Indexes().CreateOne(ctx, model)
	require.NoError(t, err)
	_, err = coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "items": shared},
		bson.M{"_id": 2, "items": parallel},
		bson.M{"_id": 3, "items": shared},
	}, options.InsertMany().SetOrdered(false))
	var bulkErr mongo.BulkWriteException
	require.ErrorAs(t, err, &bulkErr)
	require.Len(t, bulkErr.WriteErrors, 1)
	require.Equal(t, 1, bulkErr.WriteErrors[0].Index)
	require.Equal(t, 171, bulkErr.WriteErrors[0].Code)

	_, err = coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"items": parallel}})
	var writeErr mongo.WriteException
	require.ErrorAs(t, err, &writeErr)
	require.Len(t, writeErr.WriteErrors, 1)
	require.Equal(t, 171, writeErr.WriteErrors[0].Code)
	rows, err := coll.CountDocuments(ctx, bson.M{"items.a": 3})
	require.NoError(t, err)
	require.EqualValues(t, 2, rows)

	_, err = coll.Indexes().DropOne(ctx, name)
	require.NoError(t, err)
	_, err = coll.InsertOne(ctx, bson.M{"_id": 2, "items": parallel})
	require.NoError(t, err)
}

func TestFindIndexBoundsUndefined(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"a", bson.A{}}},
		bson.D{{"_id", 2}, {"a", primitive.Undefined{}}},
		bson.D{{"_id", 3}, {"a", nil}},
	})
	require.NoError(t, err)
	name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"a", 1}}})
	require.NoError(t, err)
	cursor, err := coll.Find(ctx, bson.D{}, options.Find().SetHint(name).
		SetMin(bson.D{{"a", primitive.Undefined{}}}).SetMax(bson.D{{"a", nil}}))
	require.NoError(t, err)
	var rows []struct {
		ID int `bson:"_id"`
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.ElementsMatch(t, []int{1, 2}, []int{rows[0].ID, rows[1].ID})
}

func TestFindIndexBoundsMinMaxKey(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	low, high := primitive.MinKey{}, primitive.MaxKey{}
	_, err := coll.InsertMany(ctx, []any{
		bson.D{{"_id", "high"}, {"a", high}},
		bson.D{{"_id", "number"}, {"a", 7}},
		bson.D{{"_id", "low"}, {"a", low}},
	})
	require.NoError(t, err)
	index, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"a", 1}}})
	require.NoError(t, err)
	cursor, err := coll.Find(ctx, bson.D{}, options.Find().SetHint(index).
		SetMin(bson.D{{"a", low}}).SetMax(bson.D{{"a", high}}).SetProjection(bson.D{{"_id", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"_id": "low"}, {"_id": "number"}}, rows)
}

func TestFindCompoundIndexBoundsMinMaxKey(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	low, high := primitive.MinKey{}, primitive.MaxKey{}
	_, err := coll.InsertMany(ctx, []any{
		bson.D{{"_id", "low"}, {"a", low}, {"b", 1}},
		bson.D{{"_id", "low-end"}, {"a", low}, {"b", 3}},
		bson.D{{"_id", "high"}, {"a", high}, {"b", 1}},
		bson.D{{"_id", "high-end"}, {"a", high}, {"b", 3}},
		bson.D{{"_id", "both"}, {"a", bson.A{low, high}}, {"b", 2}},
		bson.D{{"_id", "number"}, {"a", 7}, {"b", 1}},
		bson.D{{"_id", "true"}, {"a", true}, {"b", 1}},
		bson.D{{"_id", "undefined"}, {"a", primitive.Undefined{}}, {"b", 1}},
	})
	require.NoError(t, err)
	for _, descending := range []bool{false, true} {
		direction := 1
		if descending {
			direction = -1
		}
		index, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"a", direction}, {"b", 1}}})
		require.NoError(t, err)
		for _, tc := range []struct {
			endpoint any
			id       string
		}{{low, "low"}, {high, "high"}} {
			cursor, err := coll.Find(ctx, bson.D{}, options.Find().SetHint(index).
				SetMin(bson.D{{"a", tc.endpoint}, {"b", 1}}).SetMax(bson.D{{"a", tc.endpoint}, {"b", 3}}).
				SetProjection(bson.D{{"_id", 1}}))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"_id": tc.id}, {"_id": "both"}}, rows)
		}
	}
}

func TestSparseUniqueIndexUndefined(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsSQLStore(t) && !setup.IsMySQL(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires sparse unique B-tree indexes")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.D{{"_id", 1}, {"a", bson.A{}}})
	require.NoError(t, err)
	_, err = coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"a", 1}}, Options: options.Index().SetUnique(true).SetSparse(true),
	})
	require.NoError(t, err)
	_, err = coll.InsertOne(ctx, bson.D{{"_id", 2}, {"a", primitive.Undefined{}}})
	require.True(t, mongo.IsDuplicateKeyError(err), "expected duplicate key, got %v", err)
	_, err = coll.InsertOne(ctx, bson.D{{"_id", 3}, {"a", nil}})
	require.NoError(t, err)
}

func TestSortUndefinedAndEmptyArray(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"a", bson.A{}}},
		bson.D{{"_id", 2}, {"a", primitive.Undefined{}}},
		bson.D{{"_id", 3}, {"a", nil}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		direction int
		ids       []int32
	}{
		{"Ascending", 1, []int32{2, 1, 3}},
		{"Descending", -1, []int32{3, 2, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pattern := bson.D{{"a", tc.direction}, {"_id", -1}}
			check := func(cursor *mongo.Cursor, err error) {
				t.Helper()
				require.NoError(t, err)
				var rows []bson.D
				require.NoError(t, cursor.All(ctx, &rows))
				var ids []int32
				for _, row := range rows {
					require.Len(t, row, 1)
					ids = append(ids, row[0].Value.(int32))
				}
				require.Equal(t, tc.ids, ids)
			}
			check(coll.Find(ctx, bson.D{}, options.Find().SetSort(pattern).SetProjection(bson.D{{"_id", 1}})))
			check(coll.Aggregate(ctx, bson.A{
				bson.D{{"$sort", pattern}},
				bson.D{{"$project", bson.D{{"_id", 1}}}},
			}))
		})
	}
}

func TestUniqueIndexSymbolAndString(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{"value", 1}}, Options: options.Index().SetUnique(true),
	})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", 1}, {"value", primitive.Symbol("name")}})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", 2}, {"value", "name"}})
	require.True(t, mongo.IsDuplicateKeyError(err), "expected duplicate key, got %v", err)
}

func TestFindIndexBoundsMixed(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "v": bson.A{}}, bson.M{"_id": 2}, bson.M{"_id": 3, "v": nil},
		bson.M{"_id": 4, "v": int64(10)}, bson.M{"_id": 5, "v": bson.A{-10, "b"}},
		bson.M{"_id": 6, "v": bson.D{{"k", 1}}}, bson.M{"_id": 7, "v": true},
		bson.M{"_id": 8, "v": time.UnixMilli(1)},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		direction int
		min, max  bson.D
		ids       []int
	}{
		{"minimum", 1, bson.D{{"v", "b"}}, nil, []int{5, 6, 7, 8}},
		{"maximum", 1, nil, bson.D{{"v", nil}}, []int{1}},
		{"descendingMinimum", -1, bson.D{{"v", true}}, nil, []int{1, 2, 3, 4, 5, 6, 7}},
		{"descendingMaximum", -1, nil, bson.D{{"v", 10}}, []int{5, 6, 7, 8}},
		{"mixed", 1, bson.D{{"v", nil}}, bson.D{{"v", "b"}}, []int{2, 3, 4, 5}},
		{"descendingMixed", -1, bson.D{{"v", true}}, bson.D{{"v", 10}}, []int{5, 6, 7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", tc.direction}}})
			require.NoError(t, err)
			cmd := bson.D{{"find", coll.Name()}, {"hint", name}, {"sort", bson.D{{"_id", 1}}}}
			if tc.min != nil {
				cmd = append(cmd, bson.E{"min", tc.min})
			}
			if tc.max != nil {
				cmd = append(cmd, bson.E{"max", tc.max})
			}
			cursor, err := coll.Database().RunCommandCursor(ctx, cmd)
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
			if setup.IsSQLStore(t) {
				var explain struct {
					Planner bson.M `bson:"queryPlanner"`
				}
				require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"explain", cmd}}).Decode(&explain))
				require.Equal(t, name, explain.Planner["indexName"])
			}
		})
	}
}

func TestFindIndexBoundsComposite(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, coll := setup.Setup(t)
	obj := func(v any) bson.D { return bson.D{{"k", v}} }
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "v": obj(1)}, bson.M{"_id": 2, "v": obj(2)},
		bson.M{"_id": 3, "v": obj(3)}, bson.M{"_id": 4, "v": obj(bson.A{"x", true})},
		bson.M{"_id": 5, "v": bson.A{bson.A{"x", true}, bson.A{"z"}}},
		bson.M{"_id": 6, "v": bson.A{bson.A{"x", false}}},
		bson.M{"_id": 7, "v": bson.D{{"z", 1}}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		min, max any
		ids      []int
	}{
		{"document", obj(2), obj(3), []int{2}},
		{"fieldOrder", obj(3), obj("a"), []int{3, 7}},
		{"embeddedArray", obj(bson.A{"x"}), obj(bson.A{"y"}), []int{4}},
		{"nestedArray", bson.A{"x", true}, bson.A{"y"}, []int{5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name, err := coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}}})
			require.NoError(t, err)
			cur, err := coll.Find(ctx, bson.D{}, options.Find().SetHint(name).SetMin(bson.D{{"v", tc.min}}).SetMax(bson.D{{"v", tc.max}}).SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)
			var rows []struct {
				ID int `bson:"_id"`
			}
			require.NoError(t, cur.All(ctx, &rows))
			var ids []int
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.Equal(t, tc.ids, ids)
		})
	}
}

func TestUniqueIndexDirectTuples(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("shared SQL direct unique builds")
	}
	ctx, c := setup.Setup(t)
	add := func(id, tenant int, values ...any) error {
		doc := bson.M{"_id": id, "tenant": tenant}
		if len(values) > 0 {
			doc["data"] = bson.M{"key": values[0]}
		}
		_, err := c.InsertOne(ctx, doc)
		return err
	}
	dup := func(err error) { t.Helper(); require.True(t, mongo.IsDuplicateKeyError(err), "%v", err) }
	build := func() error {
		_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"data.key", -1}}, Options: options.Index().SetName("candidate").SetUnique(true)})
		return err
	}
	require.NoError(t, add(1, 1, bson.A{1, 1, 2}))
	require.NoError(t, add(2, 1, 2.0))
	dup(build())
	_, err := c.DeleteOne(ctx, bson.M{"_id": 2})
	require.NoError(t, err)
	require.NoError(t, build())
	require.NoError(t, build())
	dup(add(2, 1, int64(1)))
	require.NoError(t, add(2, 2, int64(1)))
	require.NoError(t, add(3, 1))
	dup(add(4, 1, nil))
	dup(add(4, 1))
	require.NoError(t, add(4, 1, bson.A{}))
	dup(add(5, 1, bson.A{}))
	require.NoError(t, add(5, 1, bson.M{"v": int32(3)}))
	dup(add(6, 1, bson.M{"v": float64(3)}))
	_, err = c.UpdateByID(ctx, 2, bson.M{"$set": bson.M{"tenant": 1}})
	dup(err)
	require.NoError(t, c.FindOne(ctx, bson.M{"tenant": 2, "_id": 2}).Err())
	_, err = c.UpdateByID(ctx, 1, bson.M{"$pull": bson.M{"data.key": 2}})
	require.NoError(t, err)
	require.NoError(t, add(6, 1, 2))
	cur, err := c.Find(ctx, bson.M{"tenant": 1}, options.Find().SetHint("candidate"))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cur.All(ctx, &docs))
	require.Len(t, docs, 5)
	_, err = c.Indexes().DropOne(ctx, "candidate")
	require.NoError(t, err)
	require.NoError(t, add(7, 1, nil))
}

func TestLargeSecondaryKeys(t *testing.T) {
	if !setup.IsMySQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires large secondary keys")
	}
	prefix := strings.Repeat("雪", 4096)
	for _, mode := range []string{"direct", "converted"} {
		t.Run(mode, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			insert := func(id int, tenant int, key any) error {
				_, err := c.InsertOne(ctx, bson.M{"_id": id, "tenant": tenant, "k": key})
				return err
			}
			require.NoError(t, insert(1, 1, prefix+"a"))
			require.NoError(t, insert(2, 1, prefix+"b"))
			_, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"k", -1}}, Options: options.Index().SetName("candidate").SetUnique(mode == "direct")})
			require.NoError(t, err)
			if mode == "converted" {
				for _, option := range []string{"prepareUnique", "unique"} {
					require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"index", bson.M{"name": "candidate", option: true}}}).Err())
				}
			}
			require.NoError(t, insert(3, 2, prefix+"a"))
			require.NoError(t, insert(4, 1, bson.A{prefix + "c", prefix + "d"}))
			require.True(t, mongo.IsDuplicateKeyError(insert(5, 1, prefix+"d")))
			require.True(t, mongo.IsDuplicateKeyError(insert(5, 1, prefix+"b")))
			_, err = c.UpdateByID(ctx, 1, bson.M{"$set": bson.M{"k": prefix + "b"}})
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			var got struct {
				ID int `bson:"_id"`
			}
			require.NoError(t, c.FindOne(ctx, bson.M{"tenant": 1, "k": prefix + "a"}, options.FindOne().SetHint("candidate")).Decode(&got))
			require.Equal(t, 1, got.ID)
			_, err = c.Indexes().DropOne(ctx, "candidate")
			require.NoError(t, err)
			require.NoError(t, insert(5, 1, prefix+"b"))
			_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"tenant", 1}, {"k", -1}}, Options: options.Index().SetName("candidate").SetUnique(true)})
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
		})
	}
}

func TestIndexUndefinedMembership(t *testing.T) {
	t.Parallel()
	requireIndexBoundsBackend(t)
	ctx, c := setup.Setup(t)
	u := primitive.Undefined{}
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1, "v": u}, bson.M{"_id": 2, "v": nil}, bson.M{"_id": 3}, bson.M{"_id": 4, "v": bson.A{}}, bson.M{"_id": 5, "v": bson.A{u}}, bson.M{"_id": 6, "v": bson.A{nil}}})
	require.NoError(t, err)
	index, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}, {"_id", 1}}})
	require.NoError(t, err)
	check := func(filter any, ids ...int) {
		t.Helper()
		cursor, err := c.Find(ctx, bson.M{"v": filter}, options.Find().SetHint(index))
		require.NoError(t, err)
		var rows []struct {
			ID int `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		var got []int
		for _, row := range rows {
			got = append(got, row.ID)
		}
		require.ElementsMatch(t, ids, got)
	}
	check(nil, 2, 3, 6)
	check(bson.M{"$type": "undefined"}, 1, 5)
	check(bson.M{"$type": "null"}, 2, 6)
	check(bson.M{"$in": bson.A{nil}}, 2, 3, 6)
	check(bson.M{"$ne": nil}, 1, 4, 5)
	check(bson.M{"$exists": false}, 3)
	_, err = c.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"v": u}})
	require.NoError(t, err)
	check(bson.M{"$type": 6}, 1, 3, 5)
	check(nil, 2, 6)

	_, err = c.InsertMany(ctx, []any{
		bson.M{"_id": 7, "nested": bson.M{"v": bson.A{nil}}},
		bson.M{"_id": 8, "nested": bson.M{"v": bson.A{u}}},
	})
	require.NoError(t, err)
	match := bson.M{"nested.v": bson.M{"$in": bson.A{nil}}, "_id": bson.M{"$gte": 7}}
	cursor, err := c.Find(ctx, match)
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	require.Equal(t, int32(7), rows[0]["_id"])
}
