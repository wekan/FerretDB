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

func TestAggregateLocalTextSearch(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("Local scan scoring is specific to this server")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": 1, "title": "Red apple", "tags": bson.A{bson.M{"name": "fruit"}}},
		bson.M{"_id": 2, "title": "APPLE", "tags": bson.A{bson.M{"name": true}}},
		bson.M{"_id": 3, "title": "pineapple", "tags": bson.A{bson.M{"name": bson.A{"Red", "berry"}}}},
		bson.M{"_id": 4, "title": "unrelated"},
	})
	require.NoError(t, err)
	run := func(t *testing.T, stages ...bson.M) []bson.M {
		t.Helper()
		cursor, err := coll.Aggregate(ctx, stages, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	text := func(query any) bson.M { return bson.M{"query": query, "path": bson.A{"title", "tags.name"}} }
	search := bson.M{"$search": bson.M{"text": text("apple"), "count": bson.M{"type": "total"}}}
	score := bson.M{"$meta": "searchScore"}
	t.Run("Metadata", func(t *testing.T) {
		rows := run(t, search, bson.M{"$project": bson.M{"_id": 1, "value": score}}, bson.M{"$set": bson.M{"meta": "$$SEARCH_META", "total": "$$SEARCH_META.count.total", "literal": bson.M{"$literal": "$$SEARCH_META"}}})
		require.Len(t, rows, 2)
		require.Equal(t, int32(2), rows[0]["_id"])
		require.Greater(t, rows[0]["value"].(float64), rows[1]["value"].(float64))
		for _, row := range rows {
			require.Equal(t, int64(2), row["total"])
			require.Equal(t, bson.M{"count": bson.M{"total": int64(2)}}, row["meta"])
			require.Equal(t, "$$SEARCH_META", row["literal"])
		}
	})
	t.Run("CountBeforeLimit", func(t *testing.T) {
		rows := run(t, search, bson.M{"$limit": 1}, bson.M{"$project": bson.M{"_id": 0, "total": "$$SEARCH_META.count.total"}})
		require.Equal(t, []bson.M{{"total": int64(2)}}, rows)
	})
	t.Run("Paths", func(t *testing.T) {
		spec := text(bson.A{"red", "APPLE"})
		require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(3)}}}, run(t, bson.M{"$searchMeta": bson.M{"text": spec}}))
		spec["matchCriteria"] = "all"
		require.Equal(t, []bson.M{{"_id": int32(1)}}, run(t, bson.M{"$search": bson.M{"text": spec}}, bson.M{"$project": bson.M{"_id": 1}}))
		require.Equal(t, []bson.M{{"count": bson.M{"total": int64(0)}}}, run(t, bson.M{"$searchMeta": bson.M{"text": text("missing"), "count": bson.M{"type": "total"}}}))
	})
	t.Run("Facet", func(t *testing.T) {
		rows := run(t, search, bson.M{"$facet": bson.M{
			"meta": bson.A{bson.M{"$replaceWith": "$$SEARCH_META"}, bson.M{"$limit": 1}},
			"docs": bson.A{bson.M{"$limit": 1}, bson.M{"$project": bson.M{"_id": 1}}},
		}})
		require.Equal(t, []bson.M{{"meta": bson.A{bson.M{"count": bson.M{"total": int64(2)}}}, "docs": bson.A{bson.M{"_id": int32(2)}}}}, rows)
	})
	t.Run("Isolated", func(t *testing.T) {
		_, err := coll.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{"meta": "$$SEARCH_META"}}})
		require.Error(t, err)
		rows := run(t, bson.M{"$match": bson.M{"_id": 2}})
		require.Equal(t, []bson.M{{"_id": int32(2), "title": "APPLE", "tags": bson.A{bson.M{"name": true}}}}, rows)
	})
	t.Run("Sort", func(t *testing.T) {
		rows := run(t, search, bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$sort": bson.M{"value": score}})
		require.Equal(t, int32(2), rows[0]["_id"])
		require.NotContains(t, rows[0], "value")
	})
	for _, stage := range []string{"$rankFusion", "$scoreFusion"} {
		t.Run(stage, func(t *testing.T) {
			input := bson.M{"pipelines": bson.M{"one": bson.A{search}, "two": bson.A{bson.M{"$search": bson.M{"text": text("fruit")}}}}}
			if stage == "$scoreFusion" {
				input["normalization"] = "none"
			}
			rows := run(t, bson.M{stage: bson.M{"input": input}}, bson.M{"$project": bson.M{"value": bson.M{"$meta": "score"}}})
			require.Len(t, rows, 2)
			require.Equal(t, int32(1), rows[0]["_id"])
			require.Greater(t, rows[0]["value"].(float64), rows[1]["value"].(float64))
		})
	}
	for name, pipeline := range map[string]bson.A{
		"Position":    {bson.M{"$limit": 1}, search},
		"Index":       {bson.M{"$search": bson.M{"text": text("apple"), "index": "unknown"}}},
		"MissingPath": {bson.M{"$search": bson.M{"text": bson.M{"query": "a"}}}},
		"Criteria":    {bson.M{"$search": bson.M{"text": bson.M{"path": "title", "query": "a", "matchCriteria": "some"}}}},
		"Count":       {bson.M{"$searchMeta": bson.M{"text": text("apple"), "count": bson.M{"threshold": -1}}}},
		"Unsupported": {bson.M{"$search": bson.M{"text": bson.M{"path": "title", "query": "a", "fuzzy": bson.M{}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := coll.Aggregate(ctx, pipeline)
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 2, cmdErr.Code)
		})
	}
}
