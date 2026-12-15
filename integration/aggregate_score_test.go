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

func TestAggregateScore(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("requires a MongoDB release with $score enabled")
	}
	decimal, err := primitive.ParseDecimal128("5")
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"base", 10}, {"score", "stored"}},
		bson.D{{"_id", int32(2)}, {"base", decimal}, {"score", "stored"}},
		bson.D{{"_id", int32(3)}, {"base", 0}, {"score", "stored"}},
	})
	require.NoError(t, err)

	score := func(spec bson.D) bson.D { return bson.D{{"$score", spec}} }
	fromMeta := bson.D{{"$meta", "score"}}
	fromDetails := bson.D{{"$meta", "scoreDetails"}}
	byID := bson.D{{"$sort", bson.D{{"_id", 1}}}}
	project := bson.D{{"$project", bson.D{{"score", 1}, {"number", fromMeta}}}}
	withDetails := bson.D{{"$project", bson.D{{"score", 1}, {"number", fromMeta}, {"info", fromDetails}}}}
	query := func(t *testing.T, pipeline mongo.Pipeline, opts ...*options.AggregateOptions) []bson.M {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline, opts...)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}

	for _, tc := range []struct {
		mode     string
		expected []float64
	}{
		{"none", []float64{5, 2.5, 0}},
		{"sigmoid", []float64{0.5 / (1 + math.Exp(-10)), 0.5 / (1 + math.Exp(-5)), 0.25}},
		{"minMaxScaler", []float64{0.5, 0.25, 0}},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			rows := query(t, mongo.Pipeline{byID, score(bson.D{
				{"score", "$base"}, {"weight", 0.5}, {"normalization", tc.mode}, {"scoreDetails", true},
			}), withDetails})
			require.Len(t, rows, 3)
			for i, row := range rows {
				require.Equal(t, int32(i+1), row["_id"])
				require.Equal(t, "stored", row["score"])
				require.InDelta(t, tc.expected[i], row["number"], 1e-14)
				info := row["info"].(bson.M)
				require.Equal(t, row["number"], info["value"])
				require.Equal(t, []float64{10, 5, 0}[i], info["rawScore"])
				require.Equal(t, tc.mode, info["normalization"])
				require.Equal(t, 0.5, info["weight"])
				require.Equal(t, "{ string: '$base' }", info["expression"])
				require.Empty(t, info["details"])
			}
		})
	}

	scaled := query(t, mongo.Pipeline{
		byID,
		score(bson.D{{"score", bson.D{{"$add", bson.A{"$base", "$$boost"}}}}, {"scoreDetails", true}}),
		score(bson.D{{"score", bson.D{{"$multiply", bson.A{fromMeta, 2}}}}}),
		withDetails,
	}, options.Aggregate().SetLet(bson.D{{"boost", 1}}))
	require.Len(t, scaled, 3)
	for i, row := range scaled {
		require.Equal(t, []float64{22, 12, 2}[i], row["number"])
		require.Equal(t, []float64{11, 6, 1}[i], row["info"].(bson.M)["value"])
	}

	constant := query(t, mongo.Pipeline{score(bson.D{{"score", 7}, {"normalization", "minMaxScaler"}}), project})
	require.Len(t, constant, 3)
	for _, row := range constant {
		require.Equal(t, float64(0), row["number"])
	}
	empty := query(t, mongo.Pipeline{
		bson.D{{"$match", bson.D{{"_id", -1}}}},
		score(bson.D{{"score", "$base"}, {"normalization", "minMaxScaler"}}),
		project,
	})
	require.Empty(t, empty)

	t.Run("LookupVariable", func(t *testing.T) {
		rows := query(t, mongo.Pipeline{
			bson.D{{"$match", bson.D{{"_id", 1}}}},
			bson.D{{"$lookup", bson.D{
				{"from", collection.Name()}, {"as", "scored"}, {"let", bson.D{{"value", "$base"}}},
				{"pipeline", bson.A{
					bson.D{{"$match", bson.D{{"_id", 2}}}},
					score(bson.D{{"score", bson.D{{"$add", bson.A{"$base", "$$value"}}}}}),
					project,
				}},
			}}},
		})
		require.Len(t, rows, 1)
		require.Equal(t, bson.A{bson.M{"_id": int32(2), "score": "stored", "number": float64(15)}}, rows[0]["scored"])
	})

	t.Run("NullOptions", func(t *testing.T) {
		rows := query(t, mongo.Pipeline{
			bson.D{{"$match", bson.D{{"_id", 1}}}},
			score(bson.D{{"score", "$base"}, {"weight", nil}, {"normalization", nil}, {"scoreDetails", nil}}),
			project,
		})
		require.Len(t, rows, 1)
		require.Equal(t, float64(10), rows[0]["number"])
	})

	for _, tc := range []struct {
		name string
		spec bson.D
		code int32
	}{
		{"MissingScore", bson.D{}, 40414},
		{"NullScore", bson.D{{"score", nil}}, 14},
		{"MissingValue", bson.D{{"score", "$absent"}}, 14},
		{"WrongScoreType", bson.D{{"score", "$score"}}, 14},
		{"WrongNormalization", bson.D{{"score", 1}, {"normalization", "other"}}, 2},
		{"WrongWeightType", bson.D{{"score", 1}, {"weight", "1"}}, 14},
		{"WeightAboveOne", bson.D{{"score", 1}, {"weight", 1.1}}, 2},
		{"NegativeWeight", bson.D{{"score", 1}, {"weight", -0.5}}, 2},
		{"UnexpectedOption", bson.D{{"score", 1}, {"extra", true}}, 40415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, mongo.Pipeline{score(tc.spec), project})
			if err == nil {
				var rows []bson.M
				err = cursor.All(ctx, &rows)
			}
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, tc.code, commandError.Code)
		})
	}
}

func TestAggregateScoreMetadataSort(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("requires a MongoDB release with score metadata sorting")
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"base", 10}, {"tie", bson.A{1, 5}}, {"embedding", bson.A{1, 0}}},
		bson.D{{"_id", int32(2)}, {"base", 1}, {"tie", bson.A{0, 4}}, {"embedding", bson.A{-1, 0}}},
		bson.D{{"_id", int32(3)}, {"base", 10}, {"tie", bson.A{0, 7}}, {"embedding", bson.A{0, 1}}},
	})
	require.NoError(t, err)

	scoreSort := func(name string) bson.D { return bson.D{{"$meta", name}} }
	sorted := func(t *testing.T, pipeline mongo.Pipeline) []int32 {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		ids := make([]int32, len(docs))
		for i, doc := range docs {
			require.NotContains(t, doc, "sortScore")
			ids[i] = doc["_id"].(int32)
		}
		return ids
	}

	stage := bson.D{{"$score", bson.D{{"score", "$base"}}}}
	// An ordinary array-valued tie breaker still uses BSON sort key selection.
	mixed := bson.D{{"$sort", bson.D{{"sortScore", scoreSort("score")}, {"tie", 1}, {"_id", 1}}}}
	require.Equal(t, []int32{3, 1}, sorted(t, mongo.Pipeline{
		stage, mixed, bson.D{{"$limit", 2}},
	}))
	require.Equal(t, []int32{1, 3, 2}, sorted(t, mongo.Pipeline{
		stage, bson.D{{"$sort", bson.D{{"$unusedAlias", scoreSort("score")}, {"_id", 1}}}},
	}))

	for _, tc := range []struct {
		name     string
		pipeline mongo.Pipeline
		code     int32
	}{
		{"MissingMetadata", mongo.Pipeline{
			bson.D{{"$match", bson.D{{"_id", -1}}}}, mixed,
		}, 40218},
		{"ExtraMetaFields", mongo.Pipeline{
			stage, bson.D{{"$sort", bson.D{{"s", bson.D{{"$meta", "score"}, {"more", 1}}}}}},
		}, 9},
		{"NonSortMetadata", mongo.Pipeline{
			stage, bson.D{{"$sort", bson.D{{"s", scoreSort("scoreDetails")}}}},
		}, 31138},
		{"NonMetaExpression", mongo.Pipeline{
			stage, bson.D{{"$sort", bson.D{{"s", bson.D{{"$literal", 1}}}}}},
		}, 17312},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, tc.pipeline)
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, tc.code, commandError.Code)
		})
	}

	t.Run("VectorScore", func(t *testing.T) {
		if setup.IsMongoDB(t) {
			t.Skip("requires a local vector search implementation")
		}
		vector := bson.D{{"$vectorSearch", bson.D{
			{"path", "embedding"}, {"queryVector", bson.A{1, 0}}, {"exact", true}, {"limit", 3},
		}}}
		for _, name := range []string{"score", "vectorSearchScore"} {
			require.Equal(t, []int32{1, 3, 2}, sorted(t, mongo.Pipeline{
				vector, bson.D{{"$sort", bson.D{{"_id", -1}}}},
				bson.D{{"$sort", bson.D{{"sortScore", scoreSort(name)}}}},
			}))
		}
	})
}
