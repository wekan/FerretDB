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
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateUnionWith covers the $unionWith aggregation stage: the short string form and the
// object form with an optional sub-pipeline.
func TestAggregateUnionWith(t *testing.T) {
	t.Parallel()

	ctx, cards := setup.Setup(t)

	// The other ("union") collection appended to the current stream.
	boards := cards.Database().Collection("boards_" + cards.Name())

	_, err := boards.InsertMany(ctx, []any{
		bson.D{{"_id", "b1"}, {"kind", "board"}, {"archived", false}},
		bson.D{{"_id", "b2"}, {"kind", "board"}, {"archived", true}},
		bson.D{{"_id", "b3"}, {"kind", "board"}, {"archived", false}},
	})
	require.NoError(t, err)

	_, err = cards.InsertMany(ctx, []any{
		bson.D{{"_id", "c1"}, {"kind", "card"}},
		bson.D{{"_id", "c2"}, {"kind", "card"}},
	})
	require.NoError(t, err)

	t.Run("StringForm", func(t *testing.T) {
		t.Parallel()

		// All boards documents appended after all cards documents.
		pipeline := bson.A{
			bson.D{{"$unionWith", boards.Name()}},
		}

		cursor, err := cards.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		defer cursor.Close(ctx)

		var res []bson.D
		err = cursor.All(ctx, &res)
		require.NoError(t, err)

		// 2 cards + 3 boards = 5 documents.
		require.Len(t, res, 5)

		ids := make([]string, len(res))
		for i, doc := range res {
			m := doc.Map()
			ids[i] = m["_id"].(string)
		}

		require.ElementsMatch(t, []string{"c1", "c2", "b1", "b2", "b3"}, ids)
	})

	t.Run("PipelineForm", func(t *testing.T) {
		t.Parallel()

		// Only the non-archived boards are appended.
		pipeline := bson.A{
			bson.D{{"$unionWith", bson.D{
				{"coll", boards.Name()},
				{"pipeline", bson.A{
					bson.D{{"$match", bson.D{{"archived", false}}}},
				}},
			}}},
		}

		cursor, err := cards.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		defer cursor.Close(ctx)

		var res []bson.D
		err = cursor.All(ctx, &res)
		require.NoError(t, err)

		// 2 cards + 2 non-archived boards (b1, b3) = 4 documents.
		require.Len(t, res, 4)

		ids := make([]string, len(res))
		for i, doc := range res {
			m := doc.Map()
			ids[i] = m["_id"].(string)
		}

		require.ElementsMatch(t, []string{"c1", "c2", "b1", "b3"}, ids)
	})

	t.Run("PipelineFormWithCount", func(t *testing.T) {
		t.Parallel()

		// Union the cards with the archived boards, then count the total.
		pipeline := bson.A{
			bson.D{{"$unionWith", bson.D{
				{"coll", boards.Name()},
				{"pipeline", bson.A{
					bson.D{{"$match", bson.D{{"archived", true}}}},
				}},
			}}},
			bson.D{{"$count", "total"}},
		}

		cursor, err := cards.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		defer cursor.Close(ctx)

		var res []bson.D
		err = cursor.All(ctx, &res)
		require.NoError(t, err)

		// 2 cards + 1 archived board (b2) = 3.
		expected := []bson.D{{{"total", int32(3)}}}
		require.Equal(t, expected, res)
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			spec any // $unionWith specification that must fail
		}{
			"NeitherStringNorObject": {
				spec: int32(42),
			},
			"MissingColl": {
				spec: bson.D{
					{"pipeline", bson.A{}},
				},
			},
			"CollNotString": {
				spec: bson.D{
					{"coll", int32(1)},
				},
			},
			"PipelineNotArray": {
				spec: bson.D{
					{"coll", boards.Name()},
					{"pipeline", "notAnArray"},
				},
			},
			"PipelineWithOut": {
				spec: bson.D{
					{"coll", boards.Name()},
					{"pipeline", bson.A{
						bson.D{{"$out", "somewhere"}},
					}},
				},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$unionWith", tc.spec}},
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

// TestAggregateUnionWithLazyBranch makes a runtime error observable only when the branch is read.
func TestAggregateUnionWithLazyBranch(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := local.InsertOne(ctx, bson.D{{"n", 1}})
	require.NoError(t, err)
	_, err = foreign.InsertOne(ctx, bson.D{{"n", 0}})
	require.NoError(t, err)

	pipeline := bson.A{bson.D{{"$unionWith", bson.D{
		{"coll", foreign.Name()},
		{"pipeline", bson.A{bson.D{{"$project", bson.D{{"quotient", bson.D{{"$divide", bson.A{1, "$n"}}}}}}}}},
	}}}}
	limited, err := local.Aggregate(ctx, append(pipeline, bson.D{{"$limit", 1}}))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, limited.All(ctx, &docs))
	require.Len(t, docs, 1)
	require.EqualValues(t, 1, docs[0]["n"])

	cursor, err := local.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	require.True(t, cursor.Next(ctx), cursor.Err())
	require.False(t, cursor.Next(ctx))
	require.ErrorContains(t, cursor.Err(), "divide by zero")
}

func TestAggregateUnionWithLazyGeoNearIndex(t *testing.T) {
	t.Parallel()
	ctx, local := setup.Setup(t)
	foreign := local.Database().Collection(local.Name() + "_geo")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	_, err := local.InsertOne(ctx, bson.D{{"source", "outer"}})
	require.NoError(t, err)
	point := bson.D{{"type", "Point"}, {"coordinates", bson.A{0, 0}}}
	_, err = foreign.InsertOne(ctx, bson.D{{"location", point}})
	require.NoError(t, err)
	geo := bson.D{{"$geoNear", bson.D{{"near", point}, {"distanceField", "distance"}}}}
	pipeline := bson.A{bson.D{{"$unionWith", bson.D{{"coll", foreign.Name()}, {"pipeline", bson.A{geo}}}}}}
	limited, err := local.Aggregate(ctx, append(pipeline, bson.D{{"$limit", 1}}))
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, limited.All(ctx, &docs))
	require.Len(t, docs, 1)
	require.Equal(t, "outer", docs[0]["source"])

	for _, mode := range []string{"executionStats", "allPlansExecution"} {
		command := bson.D{
			{"aggregate", local.Name()}, {"pipeline", append(pipeline, bson.D{{"$limit", 1}})}, {"cursor", bson.D{}},
		}
		request := bson.D{{"explain", command}, {"verbosity", mode}}
		require.NoError(t, local.Database().RunCommand(ctx, request).Err(), "%s", mode)
	}

	cursor, err := local.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	require.True(t, cursor.Next(ctx), cursor.Err())
	require.False(t, cursor.Next(ctx))
	var cmdErr mongo.CommandError
	require.ErrorAs(t, cursor.Err(), &cmdErr)
	require.EqualValues(t, 27, cmdErr.Code)
}
