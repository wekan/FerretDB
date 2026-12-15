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
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateScoreFusion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("$scoreFusion requires MongoDB 8.3")
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"primary", 10}, {"embedding", bson.A{1, 0}}},
		bson.D{{"_id", int32(2)}, {"primary", 5}, {"secondary", 4}, {"embedding", bson.A{0, 1}}},
		bson.D{{"_id", int32(3)}, {"primary", 0}, {"secondary", 8}, {"embedding", bson.A{-1, 0}}},
		bson.D{{"_id", int32(4)}, {"secondary", 2}},
	})
	require.NoError(t, err)

	scorer := func(field string, details bool) bson.A {
		return bson.A{
			bson.D{{"$match", bson.D{{field, bson.D{{"$exists", true}}}}}},
			bson.D{{"$score", bson.D{{"score", "$" + field}, {"scoreDetails", details}}}},
		}
	}
	branches := bson.D{{"beta", scorer("secondary", false)}, {"alpha", scorer("primary", true)}}
	stage := func(branches, combination bson.D, normalization string, details bool) bson.D {
		spec := bson.D{{"input", bson.D{{"pipelines", branches}, {"normalization", normalization}}}, {"scoreDetails", details}}
		if combination != nil {
			spec = append(spec, bson.E{Key: "combination", Value: combination})
		}
		return bson.D{{"$scoreFusion", spec}}
	}
	query := func(t *testing.T, stage bson.D, details bool, opts ...*options.AggregateOptions) []bson.M {
		t.Helper()
		fields := bson.D{{"score", bson.D{{"$meta", "score"}}}}
		if details {
			fields = append(fields, bson.E{Key: "details", Value: bson.D{{"$meta", "scoreDetails"}}})
		}
		cursor, err := collection.Aggregate(ctx, mongo.Pipeline{stage, bson.D{{"$project", fields}}}, opts...)
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		return docs
	}
	type expected struct {
		id    int32
		score float64
	}
	assertScores := func(t *testing.T, rows []bson.M, want []expected) {
		t.Helper()
		require.Len(t, rows, len(want))
		for i, row := range rows {
			require.Equal(t, want[i].id, row["_id"])
			require.InDelta(t, want[i].score, row["score"], 1e-14)
		}
	}
	weights := bson.D{{"weights", bson.D{{"alpha", 2.0}, {"beta", 0.5}}}}
	sigmoid := func(x float64) float64 { return 1 / (1 + math.Exp(-x)) }

	t.Run("Position", func(t *testing.T) {
		_, err := collection.Aggregate(ctx, mongo.Pipeline{
			bson.D{{"$match", bson.D{{"_id", 1}}}}, stage(branches, nil, "none", false),
		})
		var commandError mongo.CommandError
		require.ErrorAs(t, err, &commandError)
		require.Equal(t, int32(10170100), commandError.Code)
	})
	t.Run("AverageAndDetails", func(t *testing.T) {
		rows := query(t, stage(branches, weights, "none", true), true)
		assertScores(t, rows, []expected{{1, 10}, {2, 6}, {3, 2}, {4, 0.5}})
		details := rows[0]["details"].(bson.M)
		require.Equal(t, float64(10), details["value"])
		require.Equal(t, "none", details["normalization"])
		require.Equal(t, bson.M{"method": "average"}, details["combination"])
		entries := details["details"].(bson.A)
		require.Len(t, entries, 2)
		alpha, beta := entries[0].(bson.M), entries[1].(bson.M)
		require.Equal(t, "alpha", alpha["inputPipelineName"])
		require.Equal(t, float64(10), alpha["inputPipelineRawScore"])
		require.Equal(t, float64(20), alpha["value"])
		require.Equal(t, float64(2), alpha["weight"])
		require.Equal(t, float64(10), alpha["details"].(bson.M)["value"])
		require.Equal(t, "beta", beta["inputPipelineName"])
		require.Equal(t, int32(0), beta["inputPipelineRawScore"])
		require.Equal(t, int32(0), beta["value"])
		require.Equal(t, float64(0.5), beta["weight"])
	})
	t.Run("Sigmoid", func(t *testing.T) {
		rows := query(t, stage(branches, weights, "sigmoid", false), false)
		assertScores(t, rows, []expected{
			{2, (2*sigmoid(5) + 0.5*sigmoid(4)) / 2}, {1, sigmoid(10)},
			{3, (2*sigmoid(0) + 0.5*sigmoid(8)) / 2}, {4, 0.25 * sigmoid(2)},
		})
	})
	t.Run("MinMax", func(t *testing.T) {
		rows := query(t, stage(branches, weights, "minMaxScaler", false), false)
		assertScores(t, rows, []expected{{1, 0.5}, {3, 0.5}, {2, (0.5 + 1.0/3) / 2}, {4, 0}})
		zero := bson.D{{"weights", bson.D{{"alpha", 0}}}}
		assertScores(t, query(t, stage(branches, zero, "minMaxScaler", false), false),
			[]expected{{3, 0.5}, {2, 1.0 / 6}, {1, 0}, {4, 0}})
	})
	t.Run("CustomExpression", func(t *testing.T) {
		combination := bson.D{{"method", "expression"}, {"expression",
			bson.D{{"$add", bson.A{"$$alpha", "$$beta", "$$extra"}}}}}
		opts := options.Aggregate().SetLet(bson.D{{"extra", 1}, {"alpha", 999}})
		assertScores(t, query(t, stage(branches, combination, "none", false), false, opts),
			[]expected{{1, 11}, {2, 10}, {3, 9}, {4, 3}})
	})
	t.Run("NegativeScores", func(t *testing.T) {
		neg := bson.D{{"neg", bson.A{bson.D{{"$score", bson.D{{"score", -5}}}}}}}
		assertScores(t, query(t, stage(neg, nil, "none", false), false), []expected{{1, 0}, {2, 0}, {3, 0}, {4, 0}})
	})
	t.Run("VectorAndScore", func(t *testing.T) {
		if setup.IsMongoDB(t) {
			t.Skip("requires a local vector search implementation")
		}
		indexes := bson.A{bson.D{
			{"name", "vec"}, {"type", "vectorSearch"},
			{"definition", bson.D{{"fields", bson.A{
				bson.D{{"type", "vector"}, {"path", "embedding"}, {"numDimensions", 2}, {"similarity", "cosine"}},
			}}}},
		}}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{
			{"createSearchIndexes", collection.Name()}, {"indexes", indexes},
		}).Err())
		vector := bson.D{{"$vectorSearch", bson.D{{"index", "vec"}, {"path", "embedding"}, {"queryVector", bson.A{1, 0}}, {"exact", true}, {"limit", 2}}}}
		branches := bson.D{{"near", bson.A{vector}}, {"alpha", scorer("primary", false)}}
		assertScores(t, query(t, stage(branches, nil, "none", false), false), []expected{{1, 5.5}, {2, 2.75}, {3, 0}})
	})

	for _, tc := range []struct {
		name  string
		stage bson.D
		code  int32
	}{
		{"MissingNormalization", bson.D{{"$scoreFusion", bson.D{{"input", bson.D{{"pipelines", branches}}}}}}, 40414},
		{"MissingScore", stage(bson.D{{"a", bson.A{bson.D{{"$sort", bson.D{{"_id", 1}}}}}}}, nil, "none", false), 9402500},
		{"EmptyPipeline", stage(bson.D{{"a", bson.A{}}}, nil, "none", false), 9402503},
		{"BadMethod", stage(branches, bson.D{{"method", ""}}, "none", false), 2},
		{"MissingExpression", stage(branches, bson.D{{"method", "expression"}}, "none", false), 10017300},
		{"WeightsAndExpression", stage(branches, append(weights, bson.E{Key: "method", Value: "expression"}, bson.E{Key: "expression", Value: "$$alpha"}), "none", false), 10017301},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, mongo.Pipeline{tc.stage})
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, tc.code, commandError.Code)
		})
	}
}
