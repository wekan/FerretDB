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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateGraphLookup(t *testing.T) {
	t.Parallel()
	ctx, roots := setup.Setup(t)
	nodes := roots.Database().Collection("nodes_" + roots.Name())
	_, err := nodes.InsertMany(ctx, []any{
		bson.M{"_id": "a", "aliases": bson.A{bson.M{"key": "alpha"}}, "edges": bson.A{bson.M{"to": bson.A{"beta", "gamma", "blocked"}}}, "active": true},
		bson.M{"_id": "b", "aliases": bson.A{bson.M{"key": "beta"}}, "edges": bson.M{"to": "delta"}, "active": true},
		bson.M{"_id": "c", "aliases": bson.A{bson.M{"key": "gamma"}}, "edges": bson.M{"to": bson.A{"delta", "alpha"}}, "active": true},
		bson.M{"_id": "d", "aliases": bson.A{bson.M{"key": "delta"}}, "edges": bson.M{"to": "alpha"}, "active": true},
		bson.M{"_id": "blocked", "aliases": bson.A{bson.M{"key": "blocked"}}, "edges": bson.M{"to": "behind"}, "active": false},
		bson.M{"_id": "behind", "aliases": bson.A{bson.M{"key": "behind"}}, "active": true},
		bson.M{"_id": "null", "aliases": bson.A{bson.M{"key": nil}}, "active": true},
		bson.M{"_id": "missing", "active": true},
	})
	require.NoError(t, err)
	_, err = roots.InsertMany(ctx, []any{
		bson.M{"_id": "single", "seeds": "alpha"},
		bson.M{"_id": "multiple", "seeds": bson.A{"alpha", "delta", "delta"}},
		bson.M{"_id": "null", "seeds": nil},
		bson.M{"_id": "missing"},
		bson.M{"_id": "regex", "seeds": primitive.Regex{Pattern: "^beta$"}},
	})
	require.NoError(t, err)

	spec := func() bson.M {
		return bson.M{
			"from": nodes.Name(), "startWith": "$seeds",
			"connectFromField": "edges.to", "connectToField": "aliases.key",
			"as": "result.nodes", "depthField": "search.depth",
			"restrictSearchWithMatch": bson.M{"active": true},
		}
	}
	aggregate := func(t *testing.T, pipeline []bson.M) []bson.M {
		t.Helper()
		cursor, err := roots.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	depths := func(t *testing.T, row bson.M) map[string]int64 {
		t.Helper()
		values := row["result"].(bson.M)["nodes"].(bson.A)
		result := make(map[string]int64, len(values))
		for _, raw := range values {
			doc := raw.(bson.M)
			id := doc["_id"].(string)
			require.NotContains(t, result, id, "a vertex is returned once despite cycles and converging edges")
			result[id] = doc["search"].(bson.M)["depth"].(int64)
		}
		return result
	}

	t.Run("breadth first array and nested edges across batches", func(t *testing.T) {
		rows := aggregate(t, []bson.M{{"$sort": bson.M{"_id": 1}}, {"$graphLookup": spec()}})
		require.Len(t, rows, 5)
		want := map[string]map[string]int64{
			"single":   {"a": 0, "b": 1, "c": 1, "d": 2},
			"multiple": {"a": 0, "b": 1, "c": 1, "d": 0},
			"null":     {"null": 0},
			"missing":  {},
			"regex":    {"b": 0, "d": 1, "a": 2, "c": 3},
		}
		for _, row := range rows {
			require.Equal(t, want[row["_id"].(string)], depths(t, row))
		}
	})

	t.Run("bounded recursion in nested pipeline", func(t *testing.T) {
		stage := spec()
		stage["maxDepth"] = 0
		rows := aggregate(t, []bson.M{
			{"$match": bson.M{"_id": "single"}},
			{"$facet": bson.M{"bounded": bson.A{bson.M{"$graphLookup": stage}}}},
		})
		require.Len(t, rows, 1)
		bounded := rows[0]["bounded"].(bson.A)
		require.Len(t, bounded, 1)
		require.Equal(t, map[string]int64{"a": 0}, depths(t, bounded[0].(bson.M)))
	})

	t.Run("array of starting expressions", func(t *testing.T) {
		stage := spec()
		stage["startWith"] = bson.A{"$seeds", "$absent"}
		stage["maxDepth"] = 0
		rows := aggregate(t, []bson.M{{"$match": bson.M{"_id": "single"}}, {"$graphLookup": stage}})
		require.Len(t, rows, 1)
		require.Equal(t, map[string]int64{"a": 0, "null": 0}, depths(t, rows[0]))
	})

	t.Run("missing foreign collection", func(t *testing.T) {
		stage := spec()
		stage["from"] = "missing_" + nodes.Name()
		rows := aggregate(t, []bson.M{{"$match": bson.M{"_id": "single"}}, {"$graphLookup": stage}})
		require.Len(t, rows, 1)
		require.Empty(t, depths(t, rows[0]))
	})

	t.Run("failed traversal closes the cursor", func(t *testing.T) {
		stage := spec()
		stage["restrictSearchWithMatch"] = bson.M{"$expr": bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{"$active", 0, 1}}}}}
		pipeline := []bson.M{{"$graphLookup": stage}}
		cursor, err := roots.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(0))
		require.NoError(t, err)
		id := cursor.ID()
		require.NotZero(t, id)
		require.False(t, cursor.Next(ctx))
		require.ErrorContains(t, cursor.Err(), "divide by zero")

		err = roots.Database().RunCommand(ctx, bson.D{{"getMore", id}, {"collection", roots.Name()}}).Err()
		require.ErrorContains(t, err, "CursorNotFound")
	})

	t.Run("invalid specification", func(t *testing.T) {
		for _, tc := range []struct {
			field string
			value any
			want  string
		}{
			{"maxDepth", -1, "non-negative"},
			{"maxDepth", 0.5, "non-negative"},
			{"as", "a..b", "valid field path"},
			{"as", "$graph", "valid field path"},
			{"from", "", "must name a collection"},
		} {
			stage := spec()
			stage[tc.field] = tc.value
			_, err := roots.Aggregate(ctx, []bson.M{{"$graphLookup": stage}})
			require.ErrorContains(t, err, tc.want)
		}
	})
}

func TestAggregateGraphLookupInLookup(t *testing.T) {
	t.Parallel()
	ctx, roots := setup.Setup(t)
	wrappers := roots.Database().Collection(roots.Name() + "_wrappers")
	nodes := roots.Database().Collection(roots.Name() + "_nodes")
	t.Cleanup(func() {
		_ = wrappers.Drop(ctx)
		_ = nodes.Drop(ctx)
	})

	_, err := roots.InsertMany(ctx, []any{
		bson.M{"_id": "first", "starts": bson.A{"a"}},
		bson.M{"_id": "second", "starts": bson.A{"b", "c"}},
	})
	require.NoError(t, err)
	_, err = wrappers.InsertOne(ctx, bson.M{"_id": "wrapper"})
	require.NoError(t, err)
	_, err = nodes.InsertMany(ctx, []any{
		bson.M{"_id": "a", "links": bson.A{"b", "blocked"}, "kind": "$$active"},
		bson.M{"_id": "b", "links": bson.A{"a"}, "kind": "$$active"},
		bson.M{"_id": "c", "kind": "$$active"},
		bson.M{"_id": "blocked", "links": bson.A{"c"}, "kind": "disabled"},
	})
	require.NoError(t, err)

	graph := bson.M{"$graphLookup": bson.M{
		"from": nodes.Name(), "startWith": "$$seeds", "connectFromField": "links", "connectToField": "_id",
		"as": "nodes", "depthField": "distance", "restrictSearchWithMatch": bson.M{"kind": "$$active"},
	}}
	for _, tc := range []struct {
		name     string
		pipeline bson.A
	}{
		{name: "Direct", pipeline: bson.A{graph}},
		{name: "Nested", pipeline: bson.A{
			bson.M{"$lookup": bson.M{"from": wrappers.Name(), "pipeline": bson.A{graph}, "as": "nested"}},
			bson.M{"$unwind": "$nested"},
			bson.M{"$replaceWith": "$nested"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := roots.Aggregate(ctx, bson.A{
				bson.M{"$sort": bson.M{"_id": 1}},
				bson.M{"$lookup": bson.M{
					"from": wrappers.Name(), "let": bson.M{"seeds": "$starts"}, "pipeline": tc.pipeline, "as": "result",
				}},
			}, options.Aggregate().SetAllowDiskUse(false))
			require.NoError(t, err)
			var rows []struct {
				Result []struct {
					Nodes []struct {
						ID       string `bson:"_id"`
						Distance int64
					}
				}
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 2)
			for i, want := range []map[string]int64{{"a": 0, "b": 1}, {"a": 1, "b": 0, "c": 0}} {
				require.Len(t, rows[i].Result, 1)
				require.Len(t, rows[i].Result[0].Nodes, len(want))
				got := make(map[string]int64)
				for _, node := range rows[i].Result[0].Nodes {
					got[node.ID] = node.Distance
				}
				require.Equal(t, want, got)
			}
		})
	}
}

func TestAggregateGraphLookupDecimal(t *testing.T) {
	t.Parallel()
	ctx, roots := setup.Setup(t)
	nodes := roots.Database().Collection("nodes_" + roots.Name())
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := roots.InsertOne(ctx, bson.M{"seed": int32(7)})
	require.NoError(t, err)
	_, err = nodes.InsertMany(ctx, []any{
		bson.M{"_id": "a", "key": decimal("7.00"), "next": decimal("8")},
		bson.M{"_id": "b", "key": int64(8), "next": decimal("1E+400")},
		bson.M{"_id": "c", "key": decimal("1.0E+400")},
	})
	require.NoError(t, err)
	run := func(limit any) ([]bson.M, error) {
		t.Helper()
		cursor, err := roots.Aggregate(ctx, bson.A{bson.M{"$graphLookup": bson.M{
			"from": nodes.Name(), "startWith": "$seed", "maxDepth": limit,
			"connectFromField": "next", "connectToField": "key", "depthField": "depth", "as": "matches",
		}}})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}

	rows, err := run(decimal("1.00"))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	depths := make(map[string]int64)
	for _, item := range rows[0]["matches"].(bson.A) {
		node := item.(bson.M)
		depths[node["_id"].(string)] = node["depth"].(int64)
	}
	require.Equal(t, map[string]int64{"a": 0, "b": 1}, depths)

	for _, tc := range []struct {
		limit any
		code  int32
	}{
		{"1", 40100}, {decimal("-1"), 40101}, {decimal("1.5"), 40102},
	} {
		_, err := run(tc.limit)
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, tc.code, commandErr.Code)
	}
}

func TestAggregateGraphLookupFilterValidation(t *testing.T) {
	t.Parallel()
	ctx, roots := setup.Setup(t)
	_, err := roots.InsertOne(ctx, bson.M{"seed": 1})
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		filter any
		code   int32
	}{
		{"nonObject", true, 40185},
		{"unknownOperator", bson.M{"$invalidOperator": true}, 2},
		{"invalidLogicalBranch", bson.M{"$and": bson.A{bson.M{"key": 0}, bson.M{"$invalidOperator": true}}}, 2},
		{"invalidFieldOperator", bson.M{"key": bson.D{{"$eq", 0}, {"$invalidOperator", true}}}, 2},
		{"invalidIn", bson.M{"key": bson.M{"$in": 1}}, 2},
		{"invalidMod", bson.M{"key": bson.M{"$mod": 1}}, 2},
		{"where", bson.M{"$or": bson.A{bson.M{"key": 0}, bson.M{"$where": "return true;"}}}, 2},
		{"text", bson.M{"$text": bson.M{"$search": "x"}}, 2},
		{"validExpression", bson.M{"$expr": bson.M{"$gt": bson.A{"$key", 0}}}, 0},
		{"validLiteralDocument", bson.M{"key": bson.M{"nested": bson.M{"$invalidOperator": true}}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Aggregate()
			if tc.code != 0 {
				opts.SetBatchSize(0)
			}
			cursor, err := roots.Aggregate(ctx, bson.A{
				bson.M{"$graphLookup": bson.M{
					"from": "missing_" + roots.Name(), "startWith": "$seed",
					"connectFromField": "next", "connectToField": "key", "as": "matches",
					"restrictSearchWithMatch": tc.filter,
				}},
			}, opts)
			if tc.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Empty(t, rows[0]["matches"])
		})
	}
}

func TestAggregateGraphLookupArrayPaths(t *testing.T) {
	t.Parallel()
	ctx, roots := setup.Setup(t)
	nodes := roots.Database().Collection("nodes_" + roots.Name())
	_, err := roots.InsertMany(ctx, []any{
		bson.M{"_id": "scalar", "seed": "nested"},
		bson.M{"_id": "array", "seed": bson.A{bson.A{"nested"}}},
		bson.M{"_id": "regex", "seed": primitive.Regex{Pattern: "^nested$"}},
		bson.M{"_id": "named", "seed": "named"},
	})
	require.NoError(t, err)
	_, err = nodes.InsertMany(ctx, []any{
		bson.M{"_id": "nested-array", "keys": bson.A{bson.A{"nested"}}},
		bson.M{"_id": "numeric-field", "keys": bson.A{bson.M{"0": "nested"}}},
		bson.M{"_id": "position", "keys": bson.A{"nested"}},
		bson.M{"_id": "leading-zero", "keys": bson.A{bson.M{"01": "named"}, "other"}},
		bson.M{"_id": "wrong-position", "keys": bson.A{"other", "named"}},
		bson.M{"_id": "start-outgoing", "keys": bson.A{"named"}, "edges": bson.A{bson.M{"01": "through"}, "wrong"}},
		bson.M{"_id": "right-outgoing", "keys": bson.A{"through"}},
		bson.M{"_id": "wrong-outgoing", "keys": bson.A{"wrong"}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		id, fromField, toField string
		depth                  int
		want                   []string
	}{
		{"scalar", "edges", "keys.0", 0, []string{"numeric-field", "position"}},
		{"array", "edges", "keys.0", 0, []string{"nested-array"}},
		{"regex", "edges", "keys.0", 0, []string{"numeric-field", "position"}},
		{"named", "edges", "keys.01", 0, []string{"leading-zero"}},
		{"named", "edges.01", "keys.0", 1, []string{"start-outgoing", "right-outgoing"}},
	} {
		t.Run(tc.id+"/"+tc.fromField+"/"+tc.toField, func(t *testing.T) {
			cursor, err := roots.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": tc.id}},
				bson.M{"$graphLookup": bson.M{
					"from": nodes.Name(), "startWith": "$seed", "maxDepth": tc.depth, "as": "matches",
					"connectFromField": tc.fromField, "connectToField": tc.toField,
				}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []struct {
				Matches []struct {
					ID string `bson:"_id"`
				}
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			var got []string
			for _, match := range rows[0].Matches {
				got = append(got, match.ID)
			}
			require.ElementsMatch(t, tc.want, got)
		})
	}
}

func TestAggregateGraphLookupMissingStart(t *testing.T) {
	t.Parallel()
	ctx, roots := setup.Setup(t)
	nodes := roots.Database().Collection("nodes_" + roots.Name())
	_, err := roots.InsertOne(ctx, bson.M{"payload": bson.M{"explicitNull": nil}, "seeds": bson.A{"number"}})
	require.NoError(t, err)
	_, err = nodes.InsertMany(ctx, []any{
		bson.M{"_id": "null", "key": nil},
		bson.M{"_id": "missing"},
		bson.M{"_id": "number", "key": "number"},
	})
	require.NoError(t, err)
	field := func(name string) bson.M {
		return bson.M{"$getField": bson.M{"field": name, "input": "$payload"}}
	}
	missingIndex := bson.M{"$arrayElemAt": bson.A{"$seeds", 2}}
	for _, tc := range []struct {
		name  string
		start any
		want  []string
	}{
		{"missingField", "$payload.absent", nil},
		{"missingComputedField", field("absent"), nil},
		{"missingIndex", missingIndex, nil},
		{"computedNull", field("explicitNull"), []string{"null"}},
		{"conditionalMissing", bson.M{"$cond": bson.A{true, missingIndex, nil}}, nil},
		{"missingArrayElement", bson.A{field("absent"), "number"}, []string{"null", "number"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := roots.Aggregate(ctx, bson.A{
				bson.M{"$graphLookup": bson.M{
					"from": nodes.Name(), "startWith": tc.start, "maxDepth": 0, "as": "matches",
					"connectFromField": "next", "connectToField": "key",
				}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []struct {
				Matches []struct {
					ID string `bson:"_id"`
				}
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			var ids []string
			for _, match := range rows[0].Matches {
				ids = append(ids, match.ID)
			}
			require.ElementsMatch(t, tc.want, ids)
		})
	}
}
