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

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateRankFusion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("requires $rankFusion with scoreDetails")
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"priority", 9}, {"embedding", bson.A{1, 0}}, {"loc", bson.A{0, 0}}},
		bson.D{{"_id", int32(2)}, {"priority", 9}, {"embedding", bson.A{0, 1}}, {"loc", bson.A{1, 0}}},
		bson.D{{"_id", int32(3)}, {"priority", 6}, {"embedding", bson.A{-1, 0}}, {"loc", bson.A{-1, 0}}},
	})
	require.NoError(t, err)

	priority := bson.D{{"$sort", bson.D{{"priority", -1}}}}
	reverse := bson.D{{"$sort", bson.D{{"_id", -1}}}}
	match := bson.D{{"$match", bson.D{{"_id", bson.D{{"$gte", 2}}}}}}
	fusion := func(pipelines bson.D, details bool) bson.D {
		return bson.D{{"$rankFusion", bson.D{
			{"input", bson.D{{"pipelines", pipelines}}},
			{"scoreDetails", details},
		}}}
	}
	stages := fusion(bson.D{{"recent", bson.A{match, reverse}}, {"priority", bson.A{priority}}}, true)
	spec := stages[0].Value.(bson.D)
	stages[0].Value = append(spec, bson.E{Key: "combination", Value: bson.D{{"weights", bson.D{{"recent", 1.5}}}}})
	project := bson.D{{"$project", bson.D{
		{"score", bson.D{{"$meta", "score"}}},
		{"details", bson.D{{"$meta", "scoreDetails"}}},
	}}}
	query := func(t *testing.T, pipeline mongo.Pipeline) []bson.M {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}

	rows := query(t, mongo.Pipeline{stages, bson.D{{"$project", bson.D{{"_id", 1}}}}, project})
	require.Len(t, rows, 3)
	for i, want := range []struct {
		id    int32
		score float64
		ranks []float64
	}{
		{2, 1.0/61 + 1.5/62, []float64{1, 2}},
		{3, 1.0/63 + 1.5/61, []float64{3, 1}},
		{1, 1.0 / 61, []float64{1, 0}},
	} {
		row := rows[i]
		require.Equal(t, want.id, row["_id"])
		require.InDelta(t, want.score, row["score"], 1e-15)
		details := row["details"].(bson.M)
		require.Equal(t, row["score"], details["value"])
		entries := details["details"].(bson.A)
		require.Len(t, entries, 2)
		for j, name := range []string{"priority", "recent"} {
			entry := entries[j].(bson.M)
			require.Equal(t, name, entry["inputPipelineName"])
			if want.ranks[j] == 0 {
				require.Equal(t, "NA", entry["rank"])
				require.NotContains(t, entry, "weight")
				continue
			}
			require.InDelta(t, want.ranks[j], entry["rank"], 0)
			require.Equal(t, []float64{1, 1.5}[j], entry["weight"])
		}
	}

	withoutDetails := fusion(bson.D{{"a", bson.A{priority}}}, false)
	scoreOnly := bson.D{{"$project", bson.D{{"score", bson.D{{"$meta", "score"}}}}}}
	noDetails := query(t, mongo.Pipeline{withoutDetails, scoreOnly})
	require.Equal(t, []bson.M{
		{"_id": int32(1), "score": 1.0 / 61},
		{"_id": int32(2), "score": 1.0 / 61},
		{"_id": int32(3), "score": 1.0 / 63},
	}, noDetails)

	for _, tc := range []struct {
		name     string
		pipeline bson.A
		code     int32
	}{
		{"empty", bson.A{}, 9834300},
		{"unordered", bson.A{match}, 9191100},
		{"modifying", bson.A{priority, bson.D{{"$project", bson.D{{"priority", 1}}}}}, 9191103},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, mongo.Pipeline{fusion(bson.D{{"a", tc.pipeline}}, false)})
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, tc.code, commandError.Code)
		})
	}

	t.Run("UnionWith", func(t *testing.T) {
		rows := query(t, mongo.Pipeline{
			bson.D{{"$match", bson.D{{"_id", -1}}}},
			bson.D{{"$unionWith", bson.D{{"coll", collection.Name()}, {"pipeline", bson.A{withoutDetails, scoreOnly}}}}},
		})
		require.Equal(t, noDetails, rows)
	})

	_, err = collection.Aggregate(ctx, mongo.Pipeline{withoutDetails, project})
	var metadataError mongo.CommandError
	require.ErrorAs(t, err, &metadataError)
	require.Equal(t, int32(40218), metadataError.Code)

	for _, tc := range []struct {
		weights bson.D
		code    int32
	}{
		{bson.D{{"a", -1}}, 9460300},
		{bson.D{{"a", 1}, {"extra", 1}}, 9460301},
		{bson.D{{"unknown", 1}}, 9967500},
	} {
		stage := fusion(bson.D{{"a", bson.A{priority}}}, false)
		stage[0].Value = append(stage[0].Value.(bson.D), bson.E{Key: "combination", Value: bson.D{{"weights", tc.weights}}})
		_, err := collection.Aggregate(ctx, mongo.Pipeline{stage})
		var commandError mongo.CommandError
		require.ErrorAs(t, err, &commandError)
		require.Equal(t, tc.code, commandError.Code)
	}

	t.Run("GeoNear", func(t *testing.T) {
		_, err := collection.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"loc", "2d"}}})
		require.NoError(t, err)
		branch := bson.D{{"$geoNear", bson.D{{"near", bson.A{0, 0}}, {"key", "loc"}}}}
		rows := query(t, mongo.Pipeline{fusion(bson.D{{"geo", bson.A{branch}}}, false), scoreOnly})
		require.Len(t, rows, 3)
		require.Equal(t, []bson.M{
			{"_id": int32(1), "score": 1.0 / 61},
			{"_id": int32(2), "score": 1.0 / 62},
			{"_id": int32(3), "score": 1.0 / 62},
		}, rows)
	})

	t.Run("VectorAndSort", func(t *testing.T) {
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
		vector := bson.D{{"$vectorSearch", bson.D{
			{"index", "vec"}, {"path", "embedding"}, {"queryVector", bson.A{1, 0}}, {"exact", true}, {"limit", 2},
		}}}
		rows := query(t, mongo.Pipeline{fusion(bson.D{
			{"vector", bson.A{vector}},
			{"recent", bson.A{match, reverse}},
		}, true), project})
		require.Len(t, rows, 3)
		require.Equal(t, int32(2), rows[0]["_id"])
		require.InDelta(t, 2.0/62, rows[0]["score"], 1e-15)
		entries := rows[0]["details"].(bson.M)["details"].(bson.A)
		require.Equal(t, float64(0.5), entries[1].(bson.M)["value"])
	})
}

func TestFusionLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("requires MongoDB 8.3")
	}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "label": "École", "key": "A2"},
		bson.M{"_id": 2, "label": "ECOLE", "key": "a02"},
		bson.M{"_id": 3, "label": "ecole", "key": "A10"},
		bson.M{"_id": 4, "label": "other", "key": "A1"},
	})
	require.NoError(t, err)
	match := bson.M{"$match": bson.M{"label": bson.M{"$eq": "ecole", "$type": "string"}}}
	eq := bson.M{"$eq": bson.A{"É", "e"}}
	for _, stage := range []string{"$rankFusion", "$scoreFusion"} {
		branch := bson.A{match, bson.M{"$sort": bson.M{"key": 1}}}
		input := bson.M{"pipelines": bson.M{"alpha": branch}}
		spec := bson.M{"input": input}
		want := []float64{1.0 / 61, 1.0 / 61, 1.0 / 63}
		if stage == "$scoreFusion" {
			branch[1] = bson.M{"$score": bson.M{"score": bson.M{"$cond": bson.A{eq, 3, 0}}}}
			input["normalization"] = "none"
			spec["combination"] = bson.M{"method": "expression", "expression": bson.M{"$cond": bson.A{eq, "$$alpha", 0}}}
			want = []float64{3, 3, 3}
		}
		cmd := bson.D{{"aggregate", c.Name()}, {"pipeline", bson.A{bson.M{stage: spec}, bson.M{"$project": bson.M{"value": bson.M{"$meta": "score"}}}, bson.M{"$sort": bson.M{"_id": 1}}}}, {"cursor", bson.M{}}, {"collation", bson.M{"locale": "en", "strength": 1, "numericOrdering": true}}}
		var result struct {
			Cursor struct{ FirstBatch []struct{ Value float64 } }
		}
		require.NoError(t, c.Database().RunCommand(ctx, cmd).Decode(&result), stage)
		require.Len(t, result.Cursor.FirstBatch, len(want))
		for i, row := range result.Cursor.FirstBatch {
			require.InDelta(t, want[i], row.Value, 1e-12, stage)
		}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"explain", cmd}, {"verbosity", "executionStats"}}).Err())
		if !setup.IsMongoDB(t) {
			assertUnsupported := func() {
				t.Helper()
				for _, request := range []bson.D{cmd, {{"explain", cmd}, {"verbosity", "queryPlanner"}}} {
					var ce mongo.CommandError
					require.ErrorAs(t, c.Database().RunCommand(ctx, request).Err(), &ce)
					require.Equal(t, int32(238), ce.Code)
				}
			}
			branch[0] = bson.M{"$match": bson.M{"label": bson.M{"$unsupported": "string"}}}
			assertUnsupported()
			if stage == "$scoreFusion" {
				branch[0] = match
				spec["combination"] = bson.M{"method": "expression", "expression": bson.M{"$function": bson.M{"body": "function(){return 1}", "args": bson.A{}, "lang": "js"}}}
				require.NoError(t, c.Database().RunCommand(ctx, cmd).Err())
				spec["combination"] = bson.M{"method": "expression", "expression": bson.M{"$meta": "unknown"}}
				assertUnsupported()
			}
		}
	}
}
