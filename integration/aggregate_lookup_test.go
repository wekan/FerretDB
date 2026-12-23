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

// TestAggregateLookup covers the basic equality-join form of the $lookup aggregation stage
// commonly used by clients: { $lookup: { from, localField, foreignField, as } }.
func TestAggregateLookup(t *testing.T) {
	t.Parallel()

	ctx, cards := setup.Setup(t)

	// The "from" collection joined against.
	boards := cards.Database().Collection("boards_" + cards.Name())

	_, err := boards.InsertMany(ctx, []any{
		bson.D{{"_id", "b1"}, {"title", "Board One"}},
		bson.D{{"_id", "b2"}, {"title", "Board Two"}},
	})
	require.NoError(t, err)

	_, err = cards.InsertMany(ctx, []any{
		bson.D{{"_id", "c1"}, {"boardId", "b1"}},
		bson.D{{"_id", "c2"}, {"boardId", "b2"}},
		bson.D{{"_id", "c3"}, {"boardId", "missing"}},
	})
	require.NoError(t, err)

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		pipeline := bson.A{
			bson.D{{"$sort", bson.D{{"_id", int32(1)}}}},
			bson.D{{"$lookup", bson.D{
				{"from", boards.Name()},
				{"localField", "boardId"},
				{"foreignField", "_id"},
				{"as", "board"},
			}}},
		}

		cursor, err := cards.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		defer cursor.Close(ctx)

		var res []bson.D
		err = cursor.All(ctx, &res)
		require.NoError(t, err)

		expected := []bson.D{
			{
				{"_id", "c1"},
				{"boardId", "b1"},
				{"board", bson.A{bson.D{{"_id", "b1"}, {"title", "Board One"}}}},
			},
			{
				{"_id", "c2"},
				{"boardId", "b2"},
				{"board", bson.A{bson.D{{"_id", "b2"}, {"title", "Board Two"}}}},
			},
			{
				// no matching board -> empty array
				{"_id", "c3"},
				{"boardId", "missing"},
				{"board", bson.A{}},
			},
		}

		require.Equal(t, expected, res)
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			spec any // $lookup specification that must fail
		}{
			"MissingFrom": {
				spec: bson.D{
					{"localField", "boardId"},
					{"foreignField", "_id"},
					{"as", "board"},
				},
			},
			"MissingAs": {
				spec: bson.D{
					{"from", boards.Name()},
					{"localField", "boardId"},
					{"foreignField", "_id"},
				},
			},
			"PipelineMustBeArray": {
				spec: bson.D{
					{"from", boards.Name()},
					{"pipeline", bson.D{}},
					{"as", "board"},
				},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$lookup", tc.spec}},
				}

				cursor, err := cards.Aggregate(ctx, pipeline)
				if err == nil {
					err = cursor.All(ctx, &[]bson.D{})
					cursor.Close(ctx)
				}

				require.Error(t, err)
			})
		}
	})
}

func TestAggregateLookupPipeline(t *testing.T) {
	t.Parallel()
	ctx, orders := setup.Setup(t)
	stock := orders.Database().Collection(orders.Name() + "_stock")
	t.Cleanup(func() { _ = stock.Drop(ctx) })

	_, err := orders.InsertMany(ctx, []any{
		bson.M{"_id": "a", "product": "tea", "needed": 4},
		bson.M{"_id": "b", "product": "coffee", "needed": 10},
	})
	require.NoError(t, err)
	_, err = stock.InsertMany(ctx, []any{
		bson.M{"_id": "small", "product": "tea", "available": 3},
		bson.M{"_id": "large", "product": "tea", "available": 9},
		bson.M{"_id": "other", "product": "coffee", "available": 8},
	})
	require.NoError(t, err)

	expr := bson.M{"$gte": bson.A{"$available", "$$required"}}
	filter := bson.M{"$and": bson.A{bson.M{"$expr": expr}}}
	spec := bson.M{
		"from":         stock.Name(),
		"localField":   "product",
		"foreignField": "product",
		"let":          bson.M{"required": "$needed"},
		"pipeline":     bson.A{bson.M{"$match": filter}, bson.M{"$sort": bson.M{"available": 1}}},
		"as":           "matches",
	}
	type row struct {
		Matches []struct {
			ID string `bson:"_id"`
		}
	}
	run := func() []row {
		t.Helper()
		cursor, err := orders.Aggregate(ctx, bson.A{bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$lookup": spec}})
		require.NoError(t, err)
		var rows []row
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
		return rows
	}

	rows := run()
	require.Len(t, rows[0].Matches, 1)
	require.Equal(t, "large", rows[0].Matches[0].ID)
	require.Empty(t, rows[1].Matches)

	delete(spec, "localField")
	delete(spec, "foreignField")
	rows = run()
	require.Len(t, rows[0].Matches, 2)
	require.Equal(t, "other", rows[0].Matches[0].ID)
	require.Equal(t, "large", rows[0].Matches[1].ID)
	require.Empty(t, rows[1].Matches)

	delete(spec, "let")
	spec["pipeline"] = bson.A{}
	rows = run()
	require.Len(t, rows[0].Matches, 3)
	require.Len(t, rows[1].Matches, 3)
}

func TestAggregateLookupPipelineExpressions(t *testing.T) {
	t.Parallel()
	ctx, orders := setup.Setup(t)
	stock := orders.Database().Collection(orders.Name() + "_stock")
	t.Cleanup(func() { _ = stock.Drop(ctx) })

	_, err := orders.InsertOne(ctx, bson.M{"_id": "order", "needed": 4, "label": "$available"})
	require.NoError(t, err)
	_, err = stock.InsertMany(ctx, []any{
		bson.M{"_id": "a", "available": 3},
		bson.M{"_id": "b", "available": 8},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		pipeline bson.A
		want     []bson.M
	}{
		{
			name: "FieldsAndProjection",
			pipeline: bson.A{
				bson.M{"$set": bson.M{"required": "$$required"}},
				bson.M{"$addFields": bson.M{"extra": bson.M{"$add": bson.A{"$available", "$$required"}}}},
				bson.M{"$sort": bson.M{"_id": 1}},
				bson.M{"$project": bson.M{"_id": 0, "required": 1, "extra": 1, "label": "$$label",
					"literal": bson.M{"$literal": "$$undefined"}}},
			},
			want: []bson.M{
				{"required": int32(4), "extra": int32(7), "label": "$available", "literal": "$$undefined"},
				{"required": int32(4), "extra": int32(12), "label": "$available", "literal": "$$undefined"},
			},
		},
		{
			name: "GroupAndReplaceRoot",
			pipeline: bson.A{
				bson.M{"$group": bson.M{"_id": "$$label", "total": bson.M{"$sum": "$$required"}}},
				bson.M{"$replaceRoot": bson.M{"newRoot": bson.M{"label": "$_id", "total": "$total", "expected": "$$required"}}},
				bson.M{"$replaceWith": bson.M{"label": "$label", "total": "$total", "matches": bson.M{"$eq": bson.A{"$label", "$$label"}}}},
			},
			want: []bson.M{{"label": "$available", "total": int32(8), "matches": true}},
		},
		{
			name: "FillAndWindow",
			pipeline: bson.A{
				bson.M{"$fill": bson.M{
					"partitionBy": "$$label",
					"output":      bson.M{"requested": bson.M{"value": "$$required"}},
				}},
				bson.M{"$setWindowFields": bson.M{
					"partitionBy": "$$label",
					"sortBy":      bson.M{"_id": 1},
					"output": bson.M{
						"running": bson.M{"$sum": "$$required", "window": bson.M{"documents": bson.A{"unbounded", "current"}}},
						"next": bson.M{"$shift": bson.M{
							"output": bson.M{"$add": bson.A{"$available", "$$required"}},
							"by":     1, "default": "end",
						}},
					},
				}},
				bson.M{"$sort": bson.M{"_id": 1}},
				bson.M{"$project": bson.M{"_id": 0, "requested": 1, "running": 1, "next": 1}},
			},
			want: []bson.M{
				{"requested": int32(4), "running": int32(4), "next": int32(12)},
				{"requested": int32(4), "running": int32(8), "next": "end"},
			},
		},
		{
			name:     "SortByCount",
			pipeline: bson.A{bson.M{"$sortByCount": "$$label"}},
			want:     []bson.M{{"_id": "$available", "count": int32(2)}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := orders.Aggregate(ctx, bson.A{bson.M{"$lookup": bson.M{
				"from": stock.Name(), "as": "matches", "pipeline": tc.pipeline,
				"let": bson.M{"required": "$needed", "label": "$label"},
			}}})
			require.NoError(t, err)
			var rows []struct{ Matches []bson.M }
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.want, rows[0].Matches)
		})
	}
	t.Run("ShiftDefaultMustBeConstant", func(t *testing.T) {
		_, err := orders.Aggregate(ctx, bson.A{bson.M{"$lookup": bson.M{
			"from": stock.Name(), "as": "matches", "let": bson.M{"fallback": "$needed"},
			"pipeline": bson.A{bson.M{"$setWindowFields": bson.M{
				"sortBy": bson.M{"_id": 1},
				"output": bson.M{"next": bson.M{"$shift": bson.M{"output": "$available", "by": 1, "default": "$$fallback"}}},
			}}},
		}}})
		require.ErrorContains(t, err, "must yield a constant value")
	})

}

func TestAggregateNestedLookup(t *testing.T) {
	t.Parallel()
	ctx, orders := setup.Setup(t)
	stores := orders.Database().Collection(orders.Name() + "_stores")
	stock := orders.Database().Collection(orders.Name() + "_stock")
	t.Cleanup(func() {
		_ = stores.Drop(ctx)
		_ = stock.Drop(ctx)
	})

	_, err := orders.InsertMany(ctx, []any{
		bson.M{"_id": "large", "quantity": 8},
		bson.M{"_id": "small", "quantity": 3},
	})
	require.NoError(t, err)
	_, err = stores.InsertOne(ctx, bson.M{"_id": "store", "offset": 1})
	require.NoError(t, err)
	_, err = stock.InsertMany(ctx, []any{
		bson.M{"_id": "a", "available": 5, "store": "store"},
		bson.M{"_id": "b", "available": 20, "store": "elsewhere"},
	})
	require.NoError(t, err)

	pipeline := bson.A{
		bson.M{"$sort": bson.M{"_id": 1}},
		bson.M{"$lookup": bson.M{
			"from": stores.Name(), "as": "stores", "let": bson.M{"quantity": "$quantity"},
			"pipeline": bson.A{
				bson.M{"$lookup": bson.M{
					"from": stock.Name(), "as": "stock", "localField": "_id", "foreignField": "store",
					"let": bson.M{"needed": "$$quantity", "quantity": "$offset"},
					"pipeline": bson.A{
						bson.M{"$match": bson.M{"$expr": bson.M{"$gte": bson.A{"$available", bson.M{"$add": bson.A{"$$needed", "$$quantity"}}}}}},
						bson.M{"$lookup": bson.M{"from": stores.Name(), "as": "details", "localField": "store", "foreignField": "_id"}},
						bson.M{"$project": bson.M{"_id": 1, "available": 1, "details": 1}},
					},
				}},
				bson.M{"$project": bson.M{"stock": 1, "offset": 1, "requested": "$$quantity"}},
			},
		}},
	}
	cursor, err := orders.Aggregate(ctx, pipeline)
	require.NoError(t, err)
	var rows []struct {
		ID     string `bson:"_id"`
		Stores []struct {
			Requested int32
			Stock     []struct {
				ID      string `bson:"_id"`
				Details []struct {
					ID string `bson:"_id"`
				}
			}
		}
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.Equal(t, "large", rows[0].ID)
	require.Len(t, rows[0].Stores, 1)
	require.EqualValues(t, 8, rows[0].Stores[0].Requested)
	require.Empty(t, rows[0].Stores[0].Stock)
	require.Equal(t, "small", rows[1].ID)
	require.Len(t, rows[1].Stores, 1)
	require.EqualValues(t, 3, rows[1].Stores[0].Requested)
	require.Len(t, rows[1].Stores[0].Stock, 1)
	require.Equal(t, "a", rows[1].Stores[0].Stock[0].ID)
	require.Len(t, rows[1].Stores[0].Stock[0].Details, 1)
	require.Equal(t, "store", rows[1].Stores[0].Stock[0].Details[0].ID)
}

func TestAggregateUnionWithInLookup(t *testing.T) {
	t.Parallel()
	ctx, orders := setup.Setup(t)
	current := orders.Database().Collection(orders.Name() + "_current")
	archived := orders.Database().Collection(orders.Name() + "_archived")
	t.Cleanup(func() {
		_ = current.Drop(ctx)
		_ = archived.Drop(ctx)
	})
	_, err := orders.InsertMany(ctx, []any{bson.M{"_id": "large", "minimum": 8}, bson.M{"_id": "small", "minimum": 4}})
	require.NoError(t, err)
	_, err = current.InsertOne(ctx, bson.M{"_id": "current", "available": 10})
	require.NoError(t, err)
	_, err = archived.InsertOne(ctx, bson.M{"_id": "archived", "available": 7})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		union any
		want  [][]string
	}{
		{name: "Short", union: archived.Name(), want: [][]string{{"archived", "current"}, {"archived", "current"}}},
		{
			name: "Correlated",
			union: bson.M{"coll": archived.Name(), "pipeline": bson.A{
				bson.M{"$match": bson.M{"$expr": bson.M{"$gte": bson.A{"$available", "$$minimum"}}}},
				bson.M{"$unionWith": bson.M{"coll": current.Name(), "pipeline": bson.A{
					bson.M{"$match": bson.M{"$expr": bson.M{"$lt": bson.A{"$available", bson.M{"$multiply": bson.A{"$$minimum", 2}}}}}},
				}}},
			}},
			want: [][]string{{"current", "current"}, {"archived", "current"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := orders.Aggregate(ctx, bson.A{
				bson.M{"$sort": bson.M{"_id": 1}},
				bson.M{"$lookup": bson.M{
					"from": current.Name(), "as": "inventory", "let": bson.M{"minimum": "$minimum"},
					"pipeline": bson.A{bson.M{"$unionWith": tc.union}, bson.M{"$sort": bson.M{"_id": 1}}},
				}},
			})
			require.NoError(t, err)
			var rows []struct {
				Inventory []struct {
					ID string `bson:"_id"`
				}
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, len(tc.want))
			for i, row := range rows {
				ids := make([]string, len(row.Inventory))
				for j, entry := range row.Inventory {
					ids[j] = entry.ID
				}
				require.Equal(t, tc.want[i], ids)
			}
		})
	}
}

// TestAggregateLookupIDCandidates verifies bounded scalar and array ID reads.
func TestAggregateLookupIDCandidates(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := foreign.InsertMany(ctx, []any{bson.D{{"_id", "a"}}, bson.D{{"_id", "b"}}, bson.D{{"_id", "unused"}}})
	require.NoError(t, err)
	_, err = local.InsertMany(ctx, []any{
		bson.D{{"key", "a"}}, bson.D{{"key", "a"}}, bson.D{{"key", "b"}}, bson.D{{"key", bson.A{"a", "b"}}, {"array", true}},
	})
	require.NoError(t, err)

	for _, array := range []bool{false, true} {
		filter := bson.D{{"array", bson.D{{"$exists", array}}}}
		pipeline := bson.A{
			bson.D{{"$match", filter}},
			bson.D{{"$lookup", bson.D{{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "_id"}, {"as", "joined"}}}},
		}
		cursor, err := local.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var matches []struct {
			Joined []struct {
				ID string `bson:"_id"`
			}
		}
		require.NoError(t, cursor.All(ctx, &matches))
		var ids []string
		for _, match := range matches {
			for _, doc := range match.Joined {
				ids = append(ids, doc.ID)
			}
		}
		if array {
			require.ElementsMatch(t, []string{"a", "b"}, ids)
		} else {
			require.ElementsMatch(t, []string{"a", "a", "b"}, ids)
		}

		if !setup.IsSQLite(t) {
			continue
		}
		cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
		var plan struct{ Stages []bson.M }
		err = local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan)
		require.NoError(t, err)
		lookup := plan.Stages[len(plan.Stages)-1]
		if setup.PushdownDisabled() {
			require.EqualValues(t, 3, lookup["totalDocsExamined"])
		} else {
			require.EqualValues(t, 2, lookup["nCandidatesRead"])
			require.Equal(t, bson.A{"_id_"}, lookup["indexesUsed"])
		}
	}
}

// TestAggregateLookupPipelineByID checks that cached foreign candidates still
// run through the correlated pipeline for each outer document.
func TestAggregateLookupPipelineByID(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "a"}, {"value", 1}},
		bson.D{{"_id", "b"}, {"value", 2}},
		bson.D{{"_id", "unused"}, {"value", 1}},
	})
	require.NoError(t, err)
	_, err = local.InsertMany(ctx, []any{
		bson.D{{"key", "a"}, {"expected", 1}},
		bson.D{{"key", "a"}, {"expected", 2}},
		bson.D{{"key", "b"}, {"expected", 2}},
	})
	require.NoError(t, err)

	pipeline := bson.A{bson.D{{"$lookup", bson.D{
		{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "_id"},
		{"as", "joined"}, {"let", bson.D{{"expected", "$expected"}}},
		{"pipeline", bson.A{bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$value", "$$expected"}}}}}}}}},
	}}}}
	cursor, err := local.Aggregate(ctx, pipeline)
	require.NoError(t, err)
	var rows []struct {
		Key      string
		Expected int
		Joined   []struct {
			ID string `bson:"_id"`
		}
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 3)
	var hits []string
	for _, row := range rows {
		if row.Key == "a" && row.Expected == 2 {
			require.Empty(t, row.Joined)
			continue
		}
		require.Len(t, row.Joined, 1)
		require.Equal(t, row.Key, row.Joined[0].ID)
		hits = append(hits, row.Key)
	}
	require.ElementsMatch(t, []string{"a", "b"}, hits)

	if !setup.IsSQLite(t) {
		return
	}
	cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
	var plan struct{ Stages []bson.M }
	err = local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan)
	require.NoError(t, err)
	require.Len(t, plan.Stages, 1)
	lookup := plan.Stages[0]
	require.EqualValues(t, 3, lookup["nReturned"])
	if setup.PushdownDisabled() {
		require.EqualValues(t, 3, lookup["totalDocsExamined"])
		require.EqualValues(t, 1, lookup["collectionScans"])
	} else {
		require.EqualValues(t, 2, lookup["nCandidatesRead"])
		require.Equal(t, bson.A{"_id_"}, lookup["indexesUsed"])
	}
	nested := lookup["$lookup"].(bson.M)["pipeline"].(bson.A)
	require.Len(t, nested, 1)
	require.EqualValues(t, 2, nested[0].(bson.M)["nReturned"])
}

// TestAggregateLookupLeadingIDMatch verifies correlated equality pushdown and
// ensures matches that follow a document-changing stage are not pushed down.
func TestAggregateLookupLeadingIDMatch(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := foreign.InsertMany(ctx, []any{bson.D{{"_id", "a"}}, bson.D{{"_id", "b"}}, bson.D{{"_id", "unused"}}})
	require.NoError(t, err)
	_, err = local.InsertMany(ctx, []any{bson.D{{"key", "a"}}, bson.D{{"key", "a"}}, bson.D{{"key", "b"}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		pipeline   bson.A
		joined     []string
		candidates int
		optimized  bool
	}{
		{name: "Correlated", pipeline: bson.A{bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$$id", "$_id"}}}}}}}},
			joined: []string{"a", "a", "b"}, candidates: 2, optimized: true},
		{name: "Literal", pipeline: bson.A{bson.D{{"$match", bson.D{{"_id", bson.D{{"$eq", "b"}}}}}}},
			joined: []string{"b", "b", "b"}, candidates: 1, optimized: true},
		{name: "LiteralIn", pipeline: bson.A{bson.D{{"$match", bson.D{{"_id", bson.D{{"$in", bson.A{"a", "b", "a"}}}}}}}},
			joined: []string{"a", "a", "a", "b", "b", "b"}, candidates: 2, optimized: true},
		{name: "AfterSet", pipeline: bson.A{
			bson.D{{"$set", bson.D{{"_id", "a"}}}},
			bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$_id", "$$id"}}}}}}},
		}, joined: []string{"a", "a", "a", "a", "a", "a"}, candidates: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := bson.A{bson.D{{"$lookup", bson.D{
				{"from", foreign.Name()}, {"as", "joined"}, {"let", bson.D{{"id", "$key"}}}, {"pipeline", tc.pipeline},
			}}}}
			cursor, err := local.Aggregate(ctx, pipeline)
			require.NoError(t, err)
			var rows []struct {
				Joined []struct {
					ID string `bson:"_id"`
				}
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 3)
			var joined []string
			for _, row := range rows {
				for _, match := range row.Joined {
					joined = append(joined, match.ID)
				}
			}
			require.ElementsMatch(t, tc.joined, joined)

			if !setup.IsSQLite(t) {
				return
			}
			cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			var plan struct{ Stages []bson.M }
			err = local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan)
			require.NoError(t, err)
			require.Len(t, plan.Stages, 1)
			lookup := plan.Stages[0]
			if tc.optimized && !setup.PushdownDisabled() {
				require.EqualValues(t, tc.candidates, lookup["nCandidatesRead"])
				require.Equal(t, bson.A{"_id_"}, lookup["indexesUsed"])
			} else {
				require.EqualValues(t, 3, lookup["totalDocsExamined"])
				require.EqualValues(t, 1, lookup["collectionScans"])
			}
		})
	}
}

// TestAggregateLookupFieldEquality checks that storage narrowing keeps
// array candidates and the residual match applies the original semantics.
func TestAggregateLookupFieldEquality(t *testing.T) {
	t.Parallel()
	t.Run("TopLevel", func(t *testing.T) { testAggregateLookupFieldEquality(t, "joinKey") })
	t.Run("Dotted", func(t *testing.T) { testAggregateLookupFieldEquality(t, "meta.joinKey") })
}

func testAggregateLookupFieldEquality(t *testing.T, field string) {
	t.Helper()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	dotted := field == "meta.joinKey"
	document := func(id string, value any) bson.D {
		if dotted {
			return bson.D{{"_id", id}, {"meta", bson.D{{"joinKey", value}}}}
		}
		return bson.D{{"_id", id}, {field, value}}
	}
	docs := []any{
		document("scalar-a", "a"),
		document("array-a", bson.A{"a"}),
		document("scalar-b", "b"),
		document("unused", "unused"),
	}
	if dotted {
		docs = append(docs, bson.D{{"_id", "unresolved"}})
	}
	_, err := foreign.InsertMany(ctx, docs)
	require.NoError(t, err)
	const index = "foreign_join"
	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{field, 1}}, Options: options.Index().SetName(index),
	})
	require.NoError(t, err)
	_, err = local.InsertMany(ctx, []any{bson.D{{"key", "a"}}, bson.D{{"key", "a"}}, bson.D{{"key", "b"}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		pipeline   bson.A
		ids        []string
		candidates int
		equality   bool
	}{
		{name: "Join", equality: true,
			ids: []string{"scalar-a", "array-a", "scalar-a", "array-a", "scalar-b"}, candidates: 3},
		{name: "JoinWithPipeline", equality: true, pipeline: bson.A{bson.D{{"$project", bson.D{{"_id", 1}}}}},
			ids: []string{"scalar-a", "array-a", "scalar-a", "array-a", "scalar-b"}, candidates: 4},
		{name: "Literal", pipeline: bson.A{bson.D{{"$match", bson.D{{field, "a"}}}}}, ids: []string{
			"scalar-a", "array-a", "scalar-a", "array-a", "scalar-a", "array-a",
		}, candidates: 2},
		{name: "Expression", pipeline: bson.A{
			bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$" + field, "$$local"}}}}}}},
		},
			ids: []string{"scalar-a", "scalar-a", "scalar-b"}, candidates: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lookup := bson.D{{"from", foreign.Name()}, {"as", "joined"}}
			if tc.equality {
				lookup = append(lookup, bson.E{Key: "localField", Value: "key"}, bson.E{Key: "foreignField", Value: field})
			} else {
				lookup = append(lookup, bson.E{Key: "let", Value: bson.D{{"local", "$key"}}})
			}
			if tc.pipeline != nil {
				lookup = append(lookup, bson.E{Key: "pipeline", Value: tc.pipeline})
			}
			pipeline := bson.A{bson.D{{"$lookup", lookup}}}
			cursor, err := local.Aggregate(ctx, pipeline)
			require.NoError(t, err)
			var rows []struct {
				Joined []struct {
					ID string `bson:"_id"`
				}
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 3)
			var joined []string
			for _, row := range rows {
				for _, match := range row.Joined {
					joined = append(joined, match.ID)
				}
			}
			require.ElementsMatch(t, tc.ids, joined)

			if !setup.IsSQLite(t) {
				return
			}
			cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			var plan struct{ Stages []bson.M }
			err = local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan)
			require.NoError(t, err)
			require.Len(t, plan.Stages, 1)
			explained := plan.Stages[0]
			if setup.PushdownDisabled() {
				require.EqualValues(t, len(docs), explained["totalDocsExamined"])
				require.EqualValues(t, 1, explained["collectionScans"])
				require.NotContains(t, explained, "nCandidatesRead")
			} else {
				want := tc.candidates
				if dotted {
					// The SQLite superset keeps unresolved paths for the residual filter.
					want++
					if tc.name == "Expression" || tc.name == "JoinWithPipeline" {
						want++
					}
				}
				require.EqualValues(t, want, explained["nCandidatesRead"])
				require.Equal(t, bson.A{index}, explained["indexesUsed"])
			}
		})
	}
}

// TestAggregateLookupDottedArrays checks paths through arrays on either side of the join.
func TestAggregateLookupDottedArrays(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())

	_, err := local.InsertMany(ctx, []any{
		bson.D{{"_id", "array"}, {"meta", bson.A{
			bson.D{{"key", "a"}},
			bson.D{{"key", bson.A{"a", "b"}}},
		}}},
		bson.D{{"_id", "scalar"}, {"meta", bson.D{{"key", "a"}}}},
	})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "a"}, {"meta", bson.A{bson.D{{"key", "a"}}, bson.D{{"key", "a"}}}}},
		bson.D{{"_id", "b"}, {"meta", bson.D{{"key", "b"}}}},
		bson.D{{"_id", "c"}, {"meta", bson.A{bson.D{{"key", "c"}}}}},
	})
	require.NoError(t, err)

	for _, withPipeline := range []bool{false, true} {
		lookup := bson.D{
			{"from", foreign.Name()},
			{"localField", "meta.key"},
			{"foreignField", "meta.key"},
			{"as", "matches"},
		}
		if withPipeline {
			lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{
				bson.D{{"$project", bson.D{{"_id", 1}}}},
			}})
		}
		cursor, err := local.Aggregate(ctx, bson.A{
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
			bson.D{{"$lookup", lookup}},
		})
		require.NoError(t, err)

		var got []struct {
			ID      string `bson:"_id"`
			Matches []struct {
				ID string `bson:"_id"`
			}
		}
		require.NoError(t, cursor.All(ctx, &got))
		require.Len(t, got, 2)
		require.Equal(t, "array", got[0].ID)
		require.Len(t, got[0].Matches, 2)
		require.ElementsMatch(t, []string{"a", "b"}, []string{got[0].Matches[0].ID, got[0].Matches[1].ID})
		require.Equal(t, "scalar", got[1].ID)
		require.Len(t, got[1].Matches, 1)
		require.Equal(t, "a", got[1].Matches[0].ID)
	}
}

// TestAggregateLookupMissingKeys checks that missing join keys match BSON null.
func TestAggregateLookupMissingKeys(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	rows := []any{
		bson.D{{"_id", "missing"}},
		bson.D{{"_id", "null"}, {"key", nil}},
		bson.D{{"_id", "scalar"}, {"key", "value"}},
	}
	_, err := local.InsertMany(ctx, rows)
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, rows)
	require.NoError(t, err)

	lookup := bson.D{{"$lookup", bson.D{
		{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "key"}, {"as", "matches"},
	}}}
	project := bson.D{{"$project", bson.D{{"matches", "$matches._id"}}}}
	for _, tc := range []struct {
		name     string
		pipeline bson.A
		want     map[string][]string
	}{
		{
			name:     "MixedKeys",
			pipeline: bson.A{lookup, project},
			want: map[string][]string{
				"missing": {"missing", "null"},
				"null":    {"missing", "null"},
				"scalar":  {"scalar"},
			},
		},
		{
			name:     "OnlyMissingKey",
			pipeline: bson.A{bson.D{{"$match", bson.D{{"_id", "missing"}}}}, lookup, project},
			want:     map[string][]string{"missing": {"missing", "null"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := local.Aggregate(ctx, tc.pipeline)
			require.NoError(t, err)

			var got []struct {
				ID      string `bson:"_id"`
				Matches []string
			}
			require.NoError(t, cursor.All(ctx, &got))
			require.Len(t, got, len(tc.want))
			for _, row := range got {
				require.Contains(t, tc.want, row.ID)
				require.ElementsMatch(t, tc.want[row.ID], row.Matches, "local row %s", row.ID)
				delete(tc.want, row.ID)
			}
		})
	}
}

// TestAggregateLookupDottedOutput covers nested output for both forms of lookup.
func TestAggregateLookupDottedOutput(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	match := bson.D{{"_id", "match"}}
	_, err := foreign.InsertOne(ctx, match)
	require.NoError(t, err)

	_, err = local.InsertMany(ctx, []any{
		bson.D{{"_id", "array"}, {"key", "match"}, {"meta", bson.A{bson.D{{"keep", true}}}}},
		bson.D{{"_id", "missing"}, {"key", "absent"}},
		bson.D{{"_id", "object"}, {"key", "match"}, {"meta", bson.D{{"keep", true}, {"matches", "old"}}}},
		bson.D{{"_id", "scalar"}, {"key", "match"}, {"meta", "old"}},
	})
	require.NoError(t, err)

	for _, withPipeline := range []bool{false, true} {
		lookup := bson.D{
			{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "_id"}, {"as", "meta.matches"},
		}
		if withPipeline {
			lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{}})
		}
		cursor, err := local.Aggregate(ctx, bson.A{
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
			bson.D{{"$lookup", lookup}},
		})
		require.NoError(t, err)

		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.D{
			{{"_id", "array"}, {"key", "match"}, {"meta", bson.D{{"matches", bson.A{match}}}}},
			{{"_id", "missing"}, {"key", "absent"}, {"meta", bson.D{{"matches", bson.A{}}}}},
			{{"_id", "object"}, {"key", "match"}, {"meta", bson.D{{"keep", true}, {"matches", bson.A{match}}}}},
			{{"_id", "scalar"}, {"key", "match"}, {"meta", bson.D{{"matches", bson.A{match}}}}},
		}, got, "with pipeline %t", withPipeline)
	}
}

// TestAggregateLookupNestedArrayKeys verifies whole-array equality and leaf traversal.
func TestAggregateLookupNestedArrayKeys(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	key := bson.A{"x", "y"}
	_, err := local.InsertOne(ctx, bson.D{{"_id", "local"}, {"key", bson.A{key}}})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "whole"}, {"meta", bson.D{{"key", key}}}},
		bson.D{{"_id", "element"}, {"meta", bson.D{{"key", bson.A{"z", key}}}}},
		bson.D{{"_id", "dotted"}, {"meta", bson.A{bson.D{{"key", key}}, bson.D{{"key", "x"}}}}},
		bson.D{{"_id", "scalar"}, {"meta", bson.D{{"key", "x"}}}},
		bson.D{{"_id", "different"}, {"meta", bson.D{{"key", bson.A{"y", "x"}}}}},
	})
	require.NoError(t, err)

	for _, withPipeline := range []bool{false, true} {
		lookup := bson.D{
			{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "meta.key"}, {"as", "matches"},
		}
		if withPipeline {
			lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{}})
		}
		cursor, err := local.Aggregate(ctx, bson.A{
			bson.D{{"$lookup", lookup}},
			bson.D{{"$project", bson.D{{"ids", "$matches._id"}}}},
		})
		require.NoError(t, err)

		var got []struct{ IDs []string }
		require.NoError(t, cursor.All(ctx, &got))
		require.Len(t, got, 1)
		require.ElementsMatch(t, []string{"whole", "element", "dotted"}, got[0].IDs, "with pipeline %t", withPipeline)
	}
}

// TestAggregateLookupDottedNullKeys checks null equality through foreign arrays.
func TestAggregateLookupDottedNullKeys(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	_, err := local.InsertOne(ctx, bson.D{{"_id", "local"}, {"key", nil}})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "mixed"}, {"meta", bson.A{bson.D{{"key", "x"}}, bson.D{{"other", 1}}}}},
		bson.D{{"_id", "explicit"}, {"meta", bson.A{bson.D{{"key", nil}}, bson.D{{"key", "x"}}}}},
		bson.D{{"_id", "present"}, {"meta", bson.A{bson.D{{"key", "x"}}}}},
		bson.D{{"_id", "missing"}},
		bson.D{{"_id", "empty"}, {"meta", bson.A{}}},
		bson.D{{"_id", "scalarArray"}, {"meta", bson.A{"x"}}},
		bson.D{{"_id", "scalarParent"}, {"meta", "x"}},
		bson.D{{"_id", "mixedScalar"}, {"meta", bson.A{"x", bson.D{{"key", "x"}}}}},
	})
	require.NoError(t, err)

	for _, withPipeline := range []bool{false, true} {
		lookup := bson.D{
			{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "meta.key"}, {"as", "matches"},
		}
		if withPipeline {
			lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{}})
		}
		cursor, err := local.Aggregate(ctx, bson.A{
			bson.D{{"$lookup", lookup}},
			bson.D{{"$project", bson.D{{"ids", "$matches._id"}}}},
		})
		require.NoError(t, err)

		var got []struct{ IDs []string }
		require.NoError(t, cursor.All(ctx, &got))
		require.Len(t, got, 1)
		require.ElementsMatch(t, []string{"mixed", "explicit", "missing", "scalarParent"}, got[0].IDs, "with pipeline %t", withPipeline)
	}
}

// TestAggregateLookupEmptyLocalArray covers paths that produce no local keys.
func TestAggregateLookupEmptyLocalArray(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	_, err := local.InsertMany(ctx, []any{
		bson.D{{"_id", "single"}, {"meta", bson.D{{"key", bson.A{}}}}},
		bson.D{{"_id", "multiple"}, {"meta", bson.A{bson.D{{"key", bson.A{}}}, bson.D{{"key", bson.A{}}}}}},
		bson.D{{"_id", "mixed"}, {"meta", bson.A{bson.D{{"key", bson.A{}}}, bson.D{{"key", "x"}}}}},
		bson.D{{"_id", "nested"}, {"meta", bson.D{{"key", bson.A{bson.A{}}}}}},
	})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "null"}, {"key", nil}},
		bson.D{{"_id", "missing"}},
		bson.D{{"_id", "empty"}, {"key", bson.A{}}},
		bson.D{{"_id", "scalar"}, {"key", "x"}},
	})
	require.NoError(t, err)

	for _, withPipeline := range []bool{false, true} {
		lookup := bson.D{
			{"from", foreign.Name()}, {"localField", "meta.key"}, {"foreignField", "key"}, {"as", "matches"},
		}
		if withPipeline {
			lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{}})
		}
		cursor, err := local.Aggregate(ctx, bson.A{
			bson.D{{"$lookup", lookup}},
			bson.D{{"$project", bson.D{{"ids", "$matches._id"}}}},
		})
		require.NoError(t, err)

		var got []struct {
			ID  string `bson:"_id"`
			IDs []string
		}
		require.NoError(t, cursor.All(ctx, &got))
		want := map[string][]string{
			"single":   {"null", "missing"},
			"multiple": {"null", "missing"},
			"mixed":    {"scalar"},
			"nested":   {"empty"},
		}
		require.Len(t, got, len(want))
		for _, row := range got {
			require.Contains(t, want, row.ID)
			require.ElementsMatch(t, want[row.ID], row.IDs, "local row %s, with pipeline %t", row.ID, withPipeline)
			delete(want, row.ID)
		}
	}
}

// TestAggregateLookupNumericPath checks numeric components on both sides of a join.
func TestAggregateLookupNumericPath(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	numeric := bson.A{"indexed", bson.D{{"0", "named"}, {"01", "named"}, {"8", "named"}}, bson.D{{"other", 1}}}
	_, err := local.InsertMany(ctx, []any{
		bson.D{{"_id", "indexed"}, {"meta", numeric}, {"key", "indexed"}},
		bson.D{{"_id", "named"}, {"meta", bson.D{{"0", "named"}}}, {"key", "named"}},
		bson.D{{"_id", "null"}, {"key", nil}},
	})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "indexed"}, {"key", "indexed"}},
		bson.D{{"_id", "named"}, {"key", "named"}},
		bson.D{{"_id", "array"}, {"meta", numeric}},
		bson.D{{"_id", "object"}, {"meta", bson.D{{"0", "named"}}}},
		bson.D{{"_id", "scalarArray"}, {"meta", bson.A{"indexed"}}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		localField, foreignField string
		want                     map[string][]string
	}{
		{
			"meta.0", "key",
			map[string][]string{"indexed": {"indexed"}, "named": {"named"}, "null": {"array", "object", "scalarArray"}},
		},
		{
			"meta.01", "key",
			map[string][]string{"indexed": {"named"}, "named": {"array", "object", "scalarArray"}, "null": {"array", "object", "scalarArray"}},
		},
		{
			"meta.8", "key",
			map[string][]string{"indexed": {"array", "object", "scalarArray"}, "named": {"array", "object", "scalarArray"}, "null": {"array", "object", "scalarArray"}},
		},
		{
			"key", "meta.0",
			map[string][]string{"indexed": {"array", "scalarArray"}, "named": {"array", "object"}, "null": {"indexed", "named", "array"}},
		},
	} {
		for _, withPipeline := range []bool{false, true} {
			lookup := bson.D{
				{"from", foreign.Name()}, {"localField", tc.localField}, {"foreignField", tc.foreignField}, {"as", "matches"},
			}
			if withPipeline {
				lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{}})
			}
			cursor, err := local.Aggregate(ctx, bson.A{
				bson.D{{"$lookup", lookup}},
				bson.D{{"$project", bson.D{{"ids", "$matches._id"}}}},
			})
			require.NoError(t, err)

			var got []struct {
				ID  string `bson:"_id"`
				IDs []string
			}
			require.NoError(t, cursor.All(ctx, &got))
			require.Len(t, got, 3)
			for _, row := range got {
				require.Contains(t, tc.want, row.ID)
				require.ElementsMatch(t, tc.want[row.ID], row.IDs, "%s -> %s, local row %s, with pipeline %t",
					tc.localField, tc.foreignField, row.ID, withPipeline)
			}
		}
	}
}

// TestAggregateLookupForeignPosition covers directly selected foreign array elements.
func TestAggregateLookupForeignPosition(t *testing.T) {
	t.Parallel()

	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection("foreign_" + local.Name())
	_, err := local.InsertMany(ctx, []any{
		bson.D{{"_id", "scalar"}, {"key", "x"}},
		bson.D{{"_id", "nested"}, {"key", bson.A{bson.A{"x"}}}},
		bson.D{{"_id", "null"}, {"key", nil}},
	})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "array"}, {"meta", bson.A{bson.A{"x"}}}},
		bson.D{{"_id", "scalar"}, {"meta", bson.A{"x"}}},
		bson.D{{"_id", "named"}, {"meta", bson.A{bson.D{{"0", bson.A{"x"}}}}}},
		bson.D{{"_id", "missing"}, {"meta", bson.A{bson.D{{"other", 1}}}}},
		bson.D{{"_id", "present"}, {"meta", bson.A{bson.D{{"key", "x"}, {"0", bson.D{{"key", "x"}}}}}}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		path string
		want map[string][]string
	}{
		{"meta.0", map[string][]string{"scalar": {"scalar", "named"}, "nested": {"array", "named"}, "null": {"missing"}}},
		{"meta.0.key", map[string][]string{"scalar": {"present"}, "nested": nil, "null": {"named", "missing"}}},
	} {
		for _, withPipeline := range []bool{false, true} {
			lookup := bson.D{
				{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", tc.path}, {"as", "matches"},
			}
			if withPipeline {
				lookup = append(lookup, bson.E{Key: "pipeline", Value: bson.A{}})
			}
			cursor, err := local.Aggregate(ctx, bson.A{
				bson.D{{"$lookup", lookup}},
				bson.D{{"$project", bson.D{{"ids", "$matches._id"}}}},
			})
			require.NoError(t, err)

			var got []struct {
				ID  string `bson:"_id"`
				IDs []string
			}
			require.NoError(t, cursor.All(ctx, &got))
			require.Len(t, got, 3)
			for _, row := range got {
				require.Contains(t, tc.want, row.ID)
				require.ElementsMatch(t, tc.want[row.ID], row.IDs, "%s, local row %s, with pipeline %t",
					tc.path, row.ID, withPipeline)
			}
		}
	}
}

func TestAggregateLookupKeyBatch(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := foreign.InsertMany(ctx, []any{bson.D{{"_id", false}}, bson.D{{"_id", true}}, bson.D{{"_id", "a"}}, bson.D{{"_id", 42}}, bson.D{{"_id", "unused"}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		keys bson.A
		want []any
	}{
		{"Mixed", bson.A{false, "a", false}, []any{false, "a"}},
		{"MixedNumber", bson.A{true, int64(42)}, []any{true, int32(42)}},
	} {
		_, err = local.InsertOne(ctx, bson.D{{"_id", tc.name}, {"items", bson.A{bson.D{{"key", tc.keys}}}}})
		require.NoError(t, err)
		for _, withPipeline := range []bool{false, true} {
			join := bson.D{{"from", foreign.Name()}, {"localField", "items.key"}, {"foreignField", "_id"}, {"as", "joined"}}
			if withPipeline {
				join = append(join, bson.E{Key: "pipeline", Value: bson.A{bson.D{{"$match", bson.D{}}}}})
			}
			pipeline := bson.A{bson.D{{"$match", bson.D{{"_id", tc.name}}}}, bson.D{{"$lookup", join}}}
			cursor, err := local.Aggregate(ctx, pipeline)
			require.NoError(t, err)
			var rows []struct{ Joined []bson.M }
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			var got []any
			for _, doc := range rows[0].Joined {
				got = append(got, doc["_id"])
			}
			require.ElementsMatch(t, tc.want, got)
		}
	}
}

func TestAggregateLookupRange(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := foreign.InsertMany(ctx, []any{
		bson.D{{"_id", "low"}, {"v", 1}},
		bson.D{{"_id", "lower"}, {"v", int64(2)}},
		bson.D{{"_id", "mid"}, {"v", 2.5}},
		bson.D{{"_id", "upper"}, {"v", 3}},
		bson.D{{"_id", "high"}, {"v", 4}},
		bson.D{{"_id", "array"}, {"v", bson.A{1, 4}}},
		bson.D{{"_id", "text"}, {"v", "2"}},
	})
	require.NoError(t, err)
	_, err = local.InsertMany(ctx, []any{bson.D{{"key", 1}}, bson.D{{"key", 2}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		bounds bson.D
		want   []string
	}{
		{bson.D{{"$gte", 2}, {"$lt", 3.0}}, []string{"lower", "mid", "array"}},
		{bson.D{{"$gt", int64(2)}, {"$lte", 3}}, []string{"mid", "upper", "array"}},
	} {
		match := bson.D{{"$match", bson.D{{"v", tc.bounds}}}}
		pipeline := bson.A{bson.D{{"$lookup", bson.D{{"from", foreign.Name()}, {"pipeline", bson.A{match}}, {"as", "joined"}}}}}
		cursor, err := local.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []struct{ Joined []bson.M }
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
		for _, row := range rows {
			var got []string
			for _, doc := range row.Joined {
				got = append(got, doc["_id"].(string))
			}
			require.ElementsMatch(t, tc.want, got)
		}
		if setup.IsSQLite(t) && !setup.PushdownDisabled() {
			cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			var plan struct{ Stages []bson.M }
			require.NoError(t, local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan))
			require.Len(t, plan.Stages, 1)
			// Two numbers, the array and the string, read once across both inputs.
			require.EqualValues(t, 4, plan.Stages[0]["nCandidatesRead"])
		}
	}
}

func TestAggregateLookupNumberBatch(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	decimal, err := primitive.ParseDecimal128("2.50")
	require.NoError(t, err)
	tenth, err := primitive.ParseDecimal128("0.10")
	require.NoError(t, err)
	otherScale, err := primitive.ParseDecimal128("0.100")
	require.NoError(t, err)
	large, err := primitive.ParseDecimal128("9007199254740993")
	require.NoError(t, err)
	// The double serializes as 1000000000000000100 but represents this integer exactly.
	const exact int64 = 1000000000000000128
	values := []any{int32(2), int64(2), 2.0, 2.5, decimal, bson.A{2, 2.5}, "2", 3, int64(1<<53 + 1), int64(1 << 53),
		tenth, bson.A{otherScale}, 0.1, large, exact, float64(exact), int64(1000000000000000100)}
	for i, v := range values {
		_, err = foreign.InsertOne(ctx, bson.D{{"_id", i}, {"v", v}})
		require.NoError(t, err)
	}
	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"v", 1}}})
	require.NoError(t, err)
	for i, tc := range []struct {
		key        any
		ids        []int32
		candidates int
	}{
		// The index also retains all three encoded decimals and both arrays.
		{bson.A{int64(2), 2.0, decimal}, []int32{0, 1, 2, 3, 4, 5}, 9},
		{2.5, []int32{3, 4, 5}, 6},
		{int64(1<<53 + 1), []int32{8, 13}, 6},
		{large, []int32{8, 13}, 6},
		{otherScale, []int32{10, 11}, 5},
		{exact, []int32{14, 15}, 8},
		{float64(exact), []int32{14, 15}, 8},
	} {
		_, err = local.InsertOne(ctx, bson.D{{"_id", i}, {"key", tc.key}})
		require.NoError(t, err)
		for _, sub := range []bool{false, true} {
			join := bson.D{{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", "v"}, {"as", "joined"}}
			if sub {
				join = append(join, bson.E{Key: "pipeline", Value: bson.A{bson.D{{"$match", bson.D{}}}}})
			}
			pipeline := bson.A{bson.D{{"$match", bson.D{{"_id", i}}}}, bson.D{{"$lookup", join}}}
			cursor, err := local.Aggregate(ctx, pipeline)
			require.NoError(t, err)
			var rows []struct{ Joined []bson.M }
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			var got []int32
			for _, doc := range rows[0].Joined {
				got = append(got, doc["_id"].(int32))
			}
			require.ElementsMatch(t, tc.ids, got)
			if !setup.IsSQLite(t) || setup.PushdownDisabled() {
				continue
			}
			cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
			var plan struct{ Stages []bson.M }
			require.NoError(t, local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan))
			require.NotEmpty(t, plan.Stages)
			stats := plan.Stages[len(plan.Stages)-1]
			if tc.candidates == 0 {
				require.EqualValues(t, len(values), stats["totalDocsExamined"])
			} else {
				require.EqualValues(t, tc.candidates, stats["nCandidatesRead"])
				require.Equal(t, bson.A{"v_1"}, stats["indexesUsed"])
			}
		}
	}
}

// TestAggregateLookupExprRange checks BSON ordering and reuse of integer candidates.
func TestAggregateLookupExprRange(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	low, err := primitive.ParseDecimal128("-10.01")
	require.NoError(t, err)
	high, err := primitive.ParseDecimal128("10.0100")
	require.NoError(t, err)
	middle, err := primitive.ParseDecimal128("2.50")
	require.NoError(t, err)
	var docs []any
	for i, v := range []any{1, int64(2), 3, 4, "a", nil, bson.A{1}, nil, 2.5, -8.5, 9.5, low, high, middle} {
		doc := bson.D{{"_id", i}}
		if i != 7 {
			doc = append(doc, bson.E{Key: "value", Value: v})
		}
		docs = append(docs, doc)
	}
	_, err = foreign.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"value", 1}}})
	require.NoError(t, err)
	_, err = local.InsertMany(ctx, []any{bson.D{{"_id", 0}, {"n", 2.25}}, bson.D{{"_id", 1}, {"n", 2.75}}, bson.D{{"_id", 2}, {"n", 2.25}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		op      string
		args    bson.A
		greater bool
	}{
		{"$gt", bson.A{"$value", "$$n"}, true},
		{"$lte", bson.A{"$value", "$$n"}, false},
		{"$lt", bson.A{"$$n", "$value"}, true},
		{"$gte", bson.A{"$$n", "$value"}, false},
	} {
		match := bson.D{{"$match", bson.D{{"$expr", bson.D{{tc.op, tc.args}}}}}}
		pipeline := bson.A{bson.D{{"$lookup", bson.D{{"from", foreign.Name()}, {"let", bson.D{{"n", "$n"}}}, {"pipeline", bson.A{match}}, {"as", "joined"}}}}}
		cursor, err := local.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []struct {
			N      float64
			Joined []bson.M
		}
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 3)
		for _, row := range rows {
			want := []int32{0, 1, 5, 7, 9, 11}
			if tc.greater {
				want = []int32{2, 3, 4, 6, 10, 12}
			}
			if tc.greater == (row.N < 2.5) {
				want = append(want, 8, 13)
			}
			var got []int32
			for _, doc := range row.Joined {
				got = append(got, doc["_id"].(int32))
			}
			require.ElementsMatch(t, want, got, tc.op, row.N)
		}
		if setup.PushdownDisabled() || !(setup.IsSQLite(t) || setup.IsPostgreSQL(t) || setup.IsMySQL(t) || setup.IsSQLStore(t)) {
			continue
		}
		cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
		var plan struct{ Stages []bson.M }
		require.NoError(t, local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan))
		require.Len(t, plan.Stages, 1)
		// Integer reads exclude two rows and the widened double interval
		// excludes one double and one decimal. Null sorts below numbers, strings and arrays above.
		want := 8
		if tc.greater {
			want = 9
		}
		if setup.IsSQLStore(t) {
			// Shared SQL keeps the adjacent integer bucket but also prunes
			// one double and one nonnumeric value using BSON type order.
			want = 10
		}
		require.EqualValues(t, want, plan.Stages[0]["nCandidatesRead"], tc.op)
	}
}

// TestAggregateLookupExprRangeTypes checks the same mixed-type fixture as
// MongoDB 8 and 9, including non-finite doubles stored as JSON strings.
func TestAggregateLookupExprRangeTypes(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	negative, err := primitive.ParseDecimal128("-0.01")
	require.NoError(t, err)
	positive, err := primitive.ParseDecimal128("0.01")
	require.NoError(t, err)
	values := []any{-1.5, 0.5, negative, positive, math.NaN(), math.Inf(1), math.Inf(-1), nil, false, primitive.DateTime(0), bson.D{{"k", 1}}, bson.A{0}, nil, primitive.MinKey{}, primitive.MaxKey{}, math.Copysign(0, -1)}
	var docs []any
	for i, v := range values {
		doc := bson.D{{"_id", i}}
		if i != 7 {
			doc = append(doc, bson.E{Key: "v", Value: v})
		}
		docs = append(docs, doc)
	}
	_, err = foreign.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = local.InsertOne(ctx, bson.D{{"n", 0}})
	require.NoError(t, err)
	for _, tc := range []struct {
		op   string
		want []int32
	}{
		{"$gt", []int32{1, 3, 5, 8, 9, 10, 11, 14}},
		{"$lte", []int32{0, 2, 4, 6, 7, 12, 13, 15}},
	} {
		predicate := bson.D{{tc.op, bson.A{"$v", "$$n"}}}
		match := bson.D{{"$match", bson.D{{"$expr", predicate}}}}
		pipeline := bson.A{bson.D{{"$lookup", bson.D{{"from", foreign.Name()}, {"let", bson.D{{"n", "$n"}}}, {"pipeline", bson.A{match}}, {"as", "joined"}}}}}
		cursor, err := local.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []struct{ Joined []bson.M }
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		var got []int32
		for _, doc := range rows[0].Joined {
			got = append(got, doc["_id"].(int32))
		}
		require.ElementsMatch(t, tc.want, got, tc.op)
	}
}

// TestAggregateLookupDottedCandidates keeps arrays at every path prefix
// and checks numeric alternatives at the leaf.
func TestAggregateLookupDottedCandidates(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	decimal, err := primitive.ParseDecimal128("2.50")
	require.NoError(t, err)
	code := func(v any) bson.D { return bson.D{{"code", v}} }
	parts := func(v any) bson.D { return bson.D{{"parts", v}} }
	var docs []any
	for i, v := range []any{
		parts(code("x")), parts(code(bson.A{"x"})), bson.A{parts(code("x"))}, parts(bson.A{code("x")}),
		parts(code("other")), parts(code(decimal)), parts(code(2.5)), parts(code(3)), parts(code(false)),
	} {
		docs = append(docs, bson.D{{"_id", i}, {"meta", v}})
	}
	_, err = foreign.InsertMany(ctx, docs)
	require.NoError(t, err)
	const field = "meta.parts.code"
	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, 1}}})
	require.NoError(t, err)
	_, err = local.InsertOne(ctx, bson.D{{"key", "x"}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		key  any
		ids  []int32
	}{
		{"String", "x", []int32{0, 1, 2, 3}},
		{"Mixed", bson.A{"x", decimal, false}, []int32{0, 1, 2, 3, 5, 6, 8}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := local.UpdateOne(ctx, bson.D{}, bson.D{{"$set", bson.D{{"key", tc.key}}}})
			require.NoError(t, err)
			for _, sub := range []bool{false, true} {
				join := bson.D{{"from", foreign.Name()}, {"localField", "key"}, {"foreignField", field}, {"as", "joined"}}
				if sub {
					join = append(join, bson.E{Key: "pipeline", Value: bson.A{bson.D{{"$match", bson.D{}}}}})
				}
				pipeline := bson.A{bson.D{{"$lookup", join}}}
				cursor, err := local.Aggregate(ctx, pipeline)
				require.NoError(t, err)
				var rows []struct{ Joined []bson.M }
				require.NoError(t, cursor.All(ctx, &rows))
				require.Len(t, rows, 1)
				var got []int32
				for _, doc := range rows[0].Joined {
					got = append(got, doc["_id"].(int32))
				}
				require.ElementsMatch(t, tc.ids, got)
				if setup.PushdownDisabled() || !(setup.IsPostgreSQL(t) || setup.IsMySQL(t) || setup.IsSQLStore(t)) {
					continue
				}
				cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
				var plan struct{ Stages []bson.M }
				require.NoError(t, local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&plan))
				require.Len(t, plan.Stages, 1)
				require.EqualValues(t, len(tc.ids), plan.Stages[0]["nCandidatesRead"], "pipeline=%v", sub)
			}
		})
	}
}
