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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateFacet covers the $facet aggregation stage.
func TestAggregateFacet(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	docs := []any{
		bson.D{{"_id", "doc1"}, {"category", "a"}, {"name", "alice"}, {"price", int32(10)}},
		bson.D{{"_id", "doc2"}, {"category", "a"}, {"name", "bob"}, {"price", int32(30)}},
		bson.D{{"_id", "doc3"}, {"category", "b"}, {"name", "carol"}, {"price", int32(20)}},
		bson.D{{"_id", "doc4"}, {"category", "b"}, {"name", "dave"}, {"price", int32(40)}},
	}

	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)

	t.Run("TwoSubPipelines", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$facet", bson.D{
				{"counts", bson.A{
					bson.D{{"$sortByCount", "$category"}},
				}},
				{"top", bson.A{
					bson.D{{"$sort", bson.D{{"price", int32(-1)}}}},
					bson.D{{"$limit", int32(2)}},
					bson.D{{"$project", bson.D{{"_id", int32(0)}, {"name", int32(1)}}}},
				}},
			}}},
		})
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		require.Len(t, res, 1)

		m := res[0].Map()

		// counts: both categories have 2 documents; ties broken by _id ascending.
		assert.Equal(t, bson.A{
			bson.D{{"_id", "a"}, {"count", int32(2)}},
			bson.D{{"_id", "b"}, {"count", int32(2)}},
		}, m["counts"])

		// top: two highest prices are dave(40) and bob(30).
		assert.Equal(t, bson.A{
			bson.D{{"name", "dave"}},
			bson.D{{"name", "bob"}},
		}, m["top"])
	})

	t.Run("MatchGroupSubPipeline", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$facet", bson.D{
				{"byCategoryA", bson.A{
					bson.D{{"$match", bson.D{{"category", "a"}}}},
					bson.D{{"$group", bson.D{
						{"_id", "$category"},
						{"total", bson.D{{"$sum", "$price"}}},
					}}},
				}},
			}}},
		})
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		require.Len(t, res, 1)

		m := res[0].Map()

		// category "a" documents have prices 10 and 30, summing to 40.
		assert.Equal(t, bson.A{
			bson.D{{"_id", "a"}, {"total", int32(40)}},
		}, m["byCategoryA"])
	})

	t.Run("NonObjectError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$facet", "not-an-object"}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})

	t.Run("FieldNotArrayError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$facet", bson.D{
				{"bad", bson.D{{"$sort", bson.D{{"price", int32(1)}}}}},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})

	t.Run("DisallowedStageError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$facet", bson.D{
				{"bad", bson.A{
					bson.D{{"$out", "somewhere"}},
				}},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})

	t.Run("NestedFacetError", func(t *testing.T) {
		t.Parallel()

		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$facet", bson.D{
				{"bad", bson.A{
					bson.D{{"$facet", bson.D{
						{"inner", bson.A{}},
					}}},
				}},
			}}},
		})

		if err == nil {
			err = cursor.All(ctx, &[]bson.D{})
			cursor.Close(ctx)
		}

		require.Error(t, err)
	})
}

// TestAggregateFacetForeignSources exercises foreign sources and command variables in facet branches.
func TestAggregateFacetForeignSources(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })

	_, err := local.InsertOne(ctx, bson.D{{"n", 1}})
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, []any{bson.D{{"n", 1}}, bson.D{{"n", 2}}})
	require.NoError(t, err)

	_, err = foreign.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"n", 1}}})
	require.NoError(t, err)

	pipeline := bson.A{bson.D{{"$facet", bson.D{
		{"equality", bson.A{bson.D{{"$lookup", bson.D{
			{"from", foreign.Name()}, {"localField", "n"}, {"foreignField", "n"}, {"as", "joined"},
		}}}}},
		{"correlated", bson.A{bson.D{{"$lookup", bson.D{
			{"from", foreign.Name()}, {"as", "joined"}, {"let", bson.D{{"local", "$n"}}},
			{"pipeline", bson.A{bson.D{{"$match", bson.D{{"$expr", bson.D{
				{"$eq", bson.A{"$n", bson.D{{"$add", bson.A{"$$local", "$$offset"}}}}},
			}}}}}}},
		}}}}},
		{"unioned", bson.A{bson.D{{"$unionWith", foreign.Name()}}}},
	}}}}
	vars := bson.D{{"offset", 1}}

	cursor, err := local.Aggregate(ctx, pipeline, options.Aggregate().SetLet(vars))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var results []struct {
		Equality   []struct{ Joined []struct{ N int } }
		Correlated []struct{ Joined []struct{ N int } }
		Unioned    []struct{ N int }
	}
	require.NoError(t, cursor.All(ctx, &results))
	require.Len(t, results, 1)
	result := results[0]
	require.Len(t, result.Equality, 1)
	require.Len(t, result.Equality[0].Joined, 1)
	require.Equal(t, 1, result.Equality[0].Joined[0].N)
	require.Len(t, result.Correlated, 1)
	require.Len(t, result.Correlated[0].Joined, 1)
	require.Equal(t, 2, result.Correlated[0].Joined[0].N)
	require.Len(t, result.Unioned, 3)
	require.ElementsMatch(t, []int{1, 1, 2}, []int{result.Unioned[0].N, result.Unioned[1].N, result.Unioned[2].N})

	if setup.IsMongoDB(t) {
		return
	}
	command := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}, {"let", vars}}
	var explained struct {
		Stages []struct {
			Facet map[string][]bson.M `bson:"$facet"`
		}
	}
	err = local.Database().RunCommand(ctx, bson.D{{"explain", command}, {"verbosity", "executionStats"}}).Decode(&explained)
	require.NoError(t, err)
	require.Len(t, explained.Stages, 1)
	for _, name := range []string{"equality", "correlated"} {
		branch := explained.Stages[0].Facet[name]
		require.Len(t, branch, 1)
		require.EqualValues(t, 1, branch[0]["nReturned"])
		if name == "equality" && !setup.PushdownDisabled() {
			require.EqualValues(t, 1, branch[0]["nCandidatesRead"])
			continue
		}
		require.EqualValues(t, 2, branch[0]["totalDocsExamined"])
		require.EqualValues(t, 1, branch[0]["collectionScans"])
	}
}

// TestAggregateLookupFacet covers scoped facet branches and their nested foreign reads.
func TestAggregateLookupFacet(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	docs := []any{bson.D{{"n", 1}}, bson.D{{"n", 2}}}
	_, err := local.InsertMany(ctx, docs)
	require.NoError(t, err)
	_, err = foreign.InsertMany(ctx, docs)
	require.NoError(t, err)

	match := bson.D{{"$match", bson.D{{"$expr", bson.D{{"$eq", bson.A{"$n", "$$local"}}}}}}}
	pipeline := bson.A{bson.D{{"$lookup", bson.D{
		{"from", foreign.Name()}, {"as", "joined"}, {"let", bson.D{{"local", "$n"}}},
		{"pipeline", bson.A{bson.D{{"$facet", bson.D{
			{"matching", bson.A{match, bson.D{{"$lookup", bson.D{
				{"from", foreign.Name()}, {"as", "nested"}, {"pipeline", bson.A{match}},
			}}}}},
			{"all", bson.A{bson.D{{"$count", "count"}}}},
		}}}}},
	}}}}
	cursor, err := local.Aggregate(ctx, pipeline)
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var results []struct {
		N      int
		Joined []struct {
			Matching []struct {
				N      int
				Nested []struct{ N int }
			}
			All []struct{ Count int }
		}
	}
	require.NoError(t, cursor.All(ctx, &results))
	require.Len(t, results, 2)
	for _, result := range results {
		require.Len(t, result.Joined, 1)
		joined := result.Joined[0]
		require.Len(t, joined.Matching, 1)
		require.Equal(t, result.N, joined.Matching[0].N)
		require.Len(t, joined.Matching[0].Nested, 1)
		require.Equal(t, result.N, joined.Matching[0].Nested[0].N)
		require.Len(t, joined.All, 1)
		require.Equal(t, 2, joined.All[0].Count)
	}

	if setup.IsMongoDB(t) {
		return
	}
	cmd := bson.D{{"aggregate", local.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{}}}
	var explained struct {
		Stages []struct {
			Lookup struct {
				Pipeline []struct {
					Facet map[string][]bson.M `bson:"$facet"`
				}
			} `bson:"$lookup"`
		}
	}
	err = local.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Decode(&explained)
	require.NoError(t, err)
	require.Len(t, explained.Stages, 1)
	require.Len(t, explained.Stages[0].Lookup.Pipeline, 1)
	branch := explained.Stages[0].Lookup.Pipeline[0].Facet["matching"]
	require.Len(t, branch, 2)
	require.EqualValues(t, 2, branch[0]["nReturned"])
	require.EqualValues(t, 2, branch[1]["nReturned"])
	require.EqualValues(t, 2, branch[1]["totalDocsExamined"])
	require.EqualValues(t, 1, branch[1]["collectionScans"])
}
