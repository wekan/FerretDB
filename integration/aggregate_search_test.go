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
	"fmt"
	"math"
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
		bson.M{"_id": 1, "body": "common common common", "word": "äplpe", "tenant": "A", "stats": bson.M{"weight": 3}, "title": "Red apple", "tags": bson.A{bson.M{"name": "fruit"}}},
		bson.M{"_id": 2, "word": "äpple", "tenant": "B", "title": "APPLE", "tags": bson.A{bson.M{"name": true}}},
		bson.M{"_id": 3, "body": "common other other", "word": "äpplex", "title": "pineapple", "tags": bson.A{bson.M{"name": bson.A{"Red", "berry"}}}},
		bson.M{"_id": 4, "body": "rare other other", "word": "opplx", "title": "unrelated"},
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
	t.Run("BM25", func(t *testing.T) {
		// Four nonempty titles, five tokens. Apple occurs in two titles.
		rows := run(t, search, bson.M{"$project": bson.M{"s": score}})
		require.Len(t, rows, 2)
		require.InDelta(t, math.Log(2)/(1+1.2*(0.25+0.75/1.25)), rows[0]["s"], 1e-12)
		require.InDelta(t, math.Log(2)/(1+1.2*(0.25+0.75*2/1.25)), rows[1]["s"], 1e-12)
		// Only two documents have tokens in tags.name, independent of title.
		rows = run(t, bson.M{"$search": bson.M{"text": text("fruit apple")}}, bson.M{"$project": bson.M{"s": score}})
		require.Equal(t, int32(1), rows[0]["_id"])
		require.InDelta(t, math.Log(2)/(1+1.2*(0.25+0.75*2/1.25))+math.Log(2)/(1+1.2*(0.25+0.75/1.5)), rows[0]["s"], 1e-12)
	})
	t.Run("BM25Saturation", func(t *testing.T) {
		rows := run(t, bson.M{"$search": bson.M{"text": bson.M{"query": "rare common", "path": "body"}}}, bson.M{"$project": bson.M{"s": score}})
		require.Len(t, rows, 3)
		require.Equal(t, int32(4), rows[0]["_id"])
		require.InDelta(t, math.Log(4.0/1.5)/2.2, rows[0]["s"], 1e-12)
		require.Equal(t, int32(1), rows[1]["_id"])
		require.InDelta(t, math.Log(4.0/2.5)*3/4.2, rows[1]["s"], 1e-12)
		require.InDelta(t, math.Log(4.0/2.5)/2.2, rows[2]["s"], 1e-12)
	})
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
	t.Run("SearchVariableScope", func(t *testing.T) {
		project := bson.M{"$project": bson.M{"_id": 0, "total": "$$SEARCH_META.count.total"}}
		group := bson.M{"$group": bson.M{"_id": nil, "n": bson.M{"$sum": 1}}}
		replace := bson.M{"$replaceWith": bson.M{"name": "$title"}}
		want := []bson.M{{"total": int64(2)}}
		for _, stage := range []bson.M{group, replace, bson.M{"$count": "n"}, bson.M{"$facet": bson.M{"hits": bson.A{group, project}}}} {
			require.Equal(t, want, run(t, search, bson.M{"$limit": 1}, stage, project))
		}
		noHits := bson.M{"$search": bson.M{"text": text("absent"), "count": bson.M{"type": "total"}}}
		require.Equal(t, []bson.M{{"total": int64(0)}}, run(t, noHits, bson.M{"$facet": bson.M{"hits": bson.A{project}}}, project))
		empty := coll.Database().Collection(coll.Name() + "_empty")
		require.NoError(t, coll.Database().CreateCollection(ctx, empty.Name()))
		defer empty.Drop(ctx)
		lookup := bson.M{"$lookup": bson.M{"from": coll.Name(), "localField": "_id", "foreignField": "_id", "as": "same"}}
		union := bson.M{"$unionWith": coll.Name()}
		for name, pipeline := range map[string]bson.A{
			"Unbound":       {project},
			"AfterLookup":   {search, lookup, project},
			"AfterUnion":    {search, union, project},
			"MetaOnly":      {bson.M{"$searchMeta": search["$search"]}, project},
			"FacetBoundary": {search, bson.M{"$facet": bson.M{"nested": bson.A{lookup, project}}}},
			"UnionBranch":   {search, bson.M{"$unionWith": bson.M{"coll": coll.Name(), "pipeline": bson.A{project}}}},
		} {
			t.Run(name, func(t *testing.T) {
				_, err := empty.Aggregate(ctx, pipeline)
				var cmd mongo.CommandError
				require.ErrorAs(t, err, &cmd)
				require.EqualValues(t, 6347902, cmd.Code)
			})
		}
		require.Equal(t, want, run(t, search, bson.M{"$facet": bson.M{"joined": bson.A{lookup}, "other": bson.A{group, project}}}, project))
		require.Len(t, run(t, bson.M{"$project": bson.M{"x": bson.M{"$literal": "$$SEARCH_META"}}}), 4)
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
		require.Equal(t, []bson.M{{"_id": int32(2), "word": "äpple", "tenant": "B", "title": "APPLE", "tags": bson.A{bson.M{"name": true}}}}, rows)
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
	t.Run("Compound", func(t *testing.T) {
		apple := bson.M{"text": text("apple")}
		red := bson.M{"text": text("red")}
		tenant := bson.M{"equals": bson.M{"path": "tenant", "value": "A"}}
		spec := bson.M{"compound": bson.M{"filter": bson.A{tenant}, "must": bson.A{apple}}, "count": bson.M{"type": "total"}}
		project := bson.M{"$project": bson.M{"value": score, "count": "$$SEARCH_META.count.total"}}
		rows := run(t, bson.M{"$search": spec}, project)
		require.Len(t, rows, 1)
		require.Equal(t, int32(1), rows[0]["_id"])
		require.Equal(t, int64(1), rows[0]["count"])
		require.Equal(t, run(t, search, project)[1]["value"], rows[0]["value"])
		require.Equal(t, []bson.M{{"count": bson.M{"total": int64(1)}}}, run(t, bson.M{"$searchMeta": spec}))
		spec["compound"] = bson.M{"filter": bson.A{bson.M{"equals": bson.M{"path": "tags.name", "value": "berry"}}}}
		require.Equal(t, []bson.M{{"_id": int32(3), "value": float64(0), "count": int64(1)}}, run(t, bson.M{"$search": spec}, project))
		either := bson.M{"should": bson.A{red, apple}}
		spec["compound"] = either
		rows = run(t, bson.M{"$search": spec}, project)
		require.Len(t, rows, 3)
		require.Equal(t, int32(1), rows[0]["_id"])
		either["minimumShouldMatch"] = 2
		require.Len(t, run(t, bson.M{"$search": spec}), 1)
		spec["compound"] = bson.M{"mustNot": bson.A{tenant}, "must": bson.A{bson.M{"compound": either}}}
		require.Empty(t, run(t, bson.M{"$search": spec}))
	})
	t.Run("Fuzzy", func(t *testing.T) {
		opts := bson.M{}
		clause := bson.M{"query": "Äpple", "path": "word", "fuzzy": opts}
		query := bson.M{"$search": bson.M{"text": clause}}
		project := bson.M{"$project": bson.M{"s": score}}
		rows := run(t, query, project)
		require.Len(t, rows, 4)
		require.Equal(t, int32(2), rows[0]["_id"])
		require.Greater(t, rows[0]["s"].(float64), rows[1]["s"].(float64))
		opts["maxEdits"] = 1
		require.Len(t, run(t, query), 3)
		opts["prefixLength"] = 3
		require.Len(t, run(t, query), 2)
		opts["prefixLength"] = 0
		opts["maxExpansions"] = 1
		rows = run(t, query, project)
		require.Len(t, rows, 1)
		require.Equal(t, int32(2), rows[0]["_id"])
		require.InDelta(t, math.Log(5.0/1.5)/2.2, rows[0]["s"], 1e-12)
		clause["query"] = "äpple opplx"
		require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(2)}}}, run(t, bson.M{"$searchMeta": query["$search"]}))

		clause["path"] = "title"
		clause["matchCriteria"] = "all"
		opts["maxEdits"] = 2
		clause["query"] = "appl rede"
		rows = run(t, bson.M{"$search": bson.M{"compound": bson.M{"must": bson.A{bson.M{"text": clause}}}}})
		require.Len(t, rows, 1)
		require.Equal(t, int32(1), rows[0]["_id"])
	})
	t.Run("ScoreOverrides", func(t *testing.T) {
		clause := text("apple")
		clause["score"] = bson.M{"constant": bson.M{"value": 2}}
		bonus := bson.M{"equals": bson.M{"path": "tenant", "value": "A", "score": bson.M{"boost": bson.M{"value": 1.5}}}}
		boost := bson.M{"path": "stats.weight", "undefined": 2}
		compound := bson.M{"must": bson.A{bson.M{"text": clause}}, "should": bson.A{bonus}, "score": bson.M{"boost": boost}}
		query := bson.M{"$search": bson.M{"compound": compound}}
		project := bson.M{"$project": bson.M{"score": score}}
		require.Equal(t, []bson.M{{"_id": int32(1), "score": 10.5}, {"_id": int32(2), "score": 4.0}}, run(t, query, project))
		delete(boost, "undefined")
		require.Equal(t, []bson.M{{"_id": int32(1), "score": 10.5}, {"_id": int32(2), "score": 0.0}}, run(t, query, project))
		require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(2)}}}, run(t, bson.M{"$searchMeta": query["$search"]}))
	})
	t.Run("Function", func(t *testing.T) {
		evaluate := func(expr bson.M) map[int32]float64 {
			clause := text("apple")
			clause["score"] = bson.M{"function": expr}
			rows := run(t, bson.M{"$search": bson.M{"text": clause}}, bson.M{"$project": bson.M{"s": score}})
			require.Len(t, rows, 2)
			result := map[int32]float64{}
			for _, row := range rows {
				result[row["_id"].(int32)] = row["s"].(float64)
			}
			return result
		}
		weight := bson.M{"path": bson.M{"value": "stats.weight", "undefined": 2}}
		values := evaluate(bson.M{"add": bson.A{bson.M{"multiply": bson.A{weight, bson.M{"constant": -2}}}, bson.M{"score": "relevance"}, bson.M{"constant": 5}}})
		require.Equal(t, 0.0, values[1])
		require.InDelta(t, 1+math.Log(2)/(1+1.2*(0.25+0.75/1.25)), values[2], 1e-12)
		require.InDelta(t, 1.0, evaluate(bson.M{"log1p": bson.M{"constant": 9}})[1], 1e-12)
		require.Equal(t, 2.0, evaluate(bson.M{"log": bson.M{"constant": 100}})[1])
		require.Zero(t, evaluate(bson.M{"add": bson.A{bson.M{"log": bson.M{"constant": -1}}, bson.M{"constant": 5}}})[2])
		require.Zero(t, evaluate(bson.M{"path": "stats.weight"})[2])
		gauss := bson.M{"path": "stats.weight", "origin": 0, "offset": 1, "scale": 1}
		require.Equal(t, map[int32]float64{1: 0.0625, 2: 1}, evaluate(bson.M{"gauss": gauss}))
		gauss["path"] = weight["path"]
		gauss["decay"] = 0.25
		require.Equal(t, 0.25, evaluate(bson.M{"gauss": gauss})[2])
	})
	for name, invalid := range map[string]bson.M{
		"ShortAdd":        {"function": bson.M{"add": bson.A{bson.M{"constant": 2}}}},
		"UnknownScore":    {"function": bson.M{"score": "foo"}},
		"BadScale":        {"function": bson.M{"gauss": bson.M{"path": "_id", "origin": 1, "scale": 0}}},
		"NestedInvalid":   {"function": bson.M{"log": bson.M{"path": bson.M{"value": "a", "undefined": "x"}}}},
		"MixedModifiers":  {"boost": bson.M{"value": 1}, "constant": bson.M{"value": 2}},
		"NegativeBoost":   {"boost": bson.M{"value": -1}},
		"MixedBoost":      {"boost": bson.M{"value": 2, "path": "title"}},
		"InvalidFallback": {"boost": bson.M{"path": "title", "undefined": "x"}},
		"InvalidConstant": {"constant": bson.M{"value": "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			spec := text("apple")
			spec["score"] = invalid
			_, err := coll.Aggregate(ctx, bson.A{bson.M{"$search": bson.M{"text": spec}}})
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 2, cmdErr.Code)
		})
	}
	for name, pipeline := range map[string]bson.A{
		"Mixed":            {bson.M{"$search": bson.M{"text": text("apple"), "compound": bson.M{"must": bson.A{search}}}}},
		"EmptyClause":      {bson.M{"$search": bson.M{"compound": bson.M{"filter": bson.A{}}}}},
		"InvalidMinimum":   {bson.M{"$search": bson.M{"compound": bson.M{"should": bson.A{bson.M{"text": text("a")}}, "minimumShouldMatch": 2}}}},
		"MissingValue":     {bson.M{"$searchMeta": bson.M{"equals": bson.M{"path": "tenant"}}}},
		"Position":         {bson.M{"$limit": 1}, search},
		"Index":            {bson.M{"$search": bson.M{"text": text("apple"), "index": "unknown"}}},
		"MissingPath":      {bson.M{"$search": bson.M{"text": bson.M{"query": "a"}}}},
		"Criteria":         {bson.M{"$search": bson.M{"text": bson.M{"path": "title", "query": "a", "matchCriteria": "some"}}}},
		"Count":            {bson.M{"$searchMeta": bson.M{"text": text("apple"), "count": bson.M{"threshold": -1}}}},
		"InvalidPrefix":    {bson.M{"$search": bson.M{"text": bson.M{"path": "word", "query": "abc", "fuzzy": bson.M{"prefixLength": -1}}}}},
		"InvalidExpansion": {bson.M{"$search": bson.M{"text": bson.M{"path": "word", "query": "abc", "fuzzy": bson.M{"maxExpansions": 0}}}}},
		"InvalidEdits":     {bson.M{"$search": bson.M{"text": bson.M{"path": "title", "query": "a", "fuzzy": bson.M{"maxEdits": 3}}}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := coll.Aggregate(ctx, pipeline)
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 2, cmdErr.Code)
		})
	}
}

func TestAggregateLocalTextSearchIndexes(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("Local scan analyzers use the local search catalog")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{bson.M{"_id": 1, "label": "ÄÖ漢字 test", "markup": "<p>&copycat &#x6D;oon north<hr/>south sea<strong>shell</strong> ＯﬃＣＥ Caf&eacute; <b>Straße</b> <i>Crème</i></p><script>hidden</script> <a href=unfinished", "title": "Red apple", "tenant": "A", "weight": 7, "comments": bson.A{bson.M{"body": "Fresh Apple", "secret": "private"}}}, bson.M{"_id": 2, "title": "APPLE"}, bson.M{"_id": 3, "title": "Apple-42"}})
	require.NoError(t, err)
	command := func(op string, fields ...bson.E) error {
		return coll.Database().RunCommand(ctx, append(bson.D{{op, coll.Name()}}, fields...)).Err()
	}
	run := func(stages ...bson.M) []bson.M {
		t.Helper()
		cursor, err := coll.Aggregate(ctx, stages)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	definition := func(analyzer string) bson.M { return bson.M{"mappings": bson.M{"dynamic": true}, "analyzer": analyzer} }
	spec := bson.M{"name": "codes", "definition": definition("lucene.keyword")}
	create := func() error { return command("createSearchIndexes", bson.E{Key: "indexes", Value: bson.A{spec}}) }
	require.NoError(t, create())
	require.Error(t, create())
	listed := run(bson.M{"$listSearchIndexes": bson.M{"name": "codes"}})
	require.Len(t, listed, 1)
	require.Equal(t, "search", listed[0]["type"])
	require.Equal(t, spec["definition"], listed[0]["latestDefinition"])
	text := bson.M{"path": "title", "query": "apple"}
	query := bson.M{"index": "codes", "text": text}
	search := bson.M{"$search": query}
	require.Empty(t, run(search))
	text["query"] = "Red apple"
	require.Len(t, run(search), 1)
	text["query"] = "apple"
	update := func(def bson.M) error {
		return command("updateSearchIndex", bson.E{Key: "name", Value: "codes"}, bson.E{Key: "definition", Value: def})
	}
	require.Error(t, update(definition("unknown")))
	require.Error(t, command("updateSearchIndex", bson.E{Key: "name", Value: "codes"}, bson.E{Key: "type", Value: "vectorSearch"}, bson.E{Key: "definition", Value: definition("lucene.simple")}))
	require.Empty(t, run(search))
	require.NoError(t, update(definition("lucene.whitespace")))
	require.Equal(t, int32(1), run(search)[0]["_id"])
	require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(1)}}}, run(bson.M{"$searchMeta": query}))
	require.Len(t, run(bson.M{"$rankFusion": bson.M{"input": bson.M{"pipelines": bson.M{"titles": bson.A{search}}}}}), 1)
	require.NoError(t, update(definition("lucene.simple")))
	require.Len(t, run(search), 3)
	text["query"] = "42"
	require.Empty(t, run(search))
	def := definition("lucene.standard")
	def["searchAnalyzer"] = "lucene.keyword"
	require.NoError(t, update(def))
	require.Len(t, run(search), 1)
	text["query"] = "APPLE"
	require.Empty(t, run(search))
	fields := bson.M{
		"title":    bson.M{"type": "string", "analyzer": "lucene.keyword"},
		"comments": bson.M{"type": "document", "fields": bson.M{"body": bson.M{"type": "string"}}},
		"tenant":   bson.M{"type": "token"},
	}
	mappings := bson.M{"dynamic": false, "fields": fields}
	static := bson.M{"mappings": mappings}
	require.NoError(t, update(static))
	find := func(path any, q string) []bson.M {
		return run(bson.M{"$search": bson.M{"index": "codes", "text": bson.M{"path": path, "query": q}}})
	}
	require.Empty(t, find("title", "apple"))
	require.Len(t, find("title", "APPLE"), 1)
	require.Len(t, find("comments.body", "apple"), 1)
	require.Empty(t, find("comments.secret", "private"))
	require.Empty(t, find("tenant", "A"))
	require.Len(t, find(bson.A{"title", "comments.body"}, "APPLE"), 2)
	eq := func(path string, value any) bson.M { return bson.M{"equals": bson.M{"path": path, "value": value}} }
	filtered := bson.M{"filter": bson.A{eq("tenant", "A")}, "must": bson.A{bson.M{"text": bson.M{"path": "comments.body", "query": "appl", "fuzzy": bson.M{"maxEdits": 1}}}}}
	require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(1)}}}, run(bson.M{"$searchMeta": bson.M{"index": "codes", "compound": filtered}}))
	filtered["filter"] = bson.A{eq("comments.secret", "private")}
	require.Empty(t, run(bson.M{"$search": bson.M{"index": "codes", "compound": filtered}}))
	weighted := bson.M{"$search": bson.M{"index": "codes", "text": bson.M{"path": "comments.body", "query": "apple", "score": bson.M{"function": bson.M{"path": bson.M{"value": "weight", "undefined": 2}}}}}}
	project := bson.M{"$project": bson.M{"s": bson.M{"$meta": "searchScore"}}}
	require.Equal(t, []bson.M{{"_id": int32(1), "s": 2.0}}, run(weighted, project))
	fields["weight"] = bson.M{"type": "number"}
	require.NoError(t, update(static))
	require.Equal(t, []bson.M{{"_id": int32(1), "s": 7.0}}, run(weighted, project))
	mappings["dynamic"] = true
	require.NoError(t, update(static))
	require.Empty(t, find("comments.secret", "private"))
	require.Len(t, find("tenant", "A"), 0)
	fields["comments"] = bson.M{"type": "document", "dynamic": true}
	require.NoError(t, update(static))
	require.Len(t, find("comments.secret", "private"), 1)
	for _, bad := range []bson.M{{"type": "unknown"}, {"type": "document", "dynamic": "yes"}, {"type": "string", "analyzer": "bogus"}, {"type": "token", "fields": bson.M{}}} {
		fields["comments"] = bad
		require.Error(t, update(static))
	}
	require.Len(t, find("comments.secret", "private"), 1)
	// A single path serves both text queries and exact filters. The
	// alternate analyzer is selected independently from the ordinary path.
	keyword := bson.M{"type": "string", "analyzer": "lucene.keyword"}
	fields["title"] = bson.A{bson.M{"type": "token"}, bson.M{"type": "string", "multi": bson.M{"whole": keyword}}}
	fields["comments"] = bson.A{bson.M{"type": "string"}, bson.M{"type": "document", "fields": bson.M{"body": bson.A{bson.M{"type": "string"}, bson.M{"type": "token"}}}}}
	fields["weight"] = bson.A{bson.M{"type": "token"}, bson.M{"type": "number"}}
	require.NoError(t, update(static))
	require.Len(t, find("title", "apple"), 3)
	whole := bson.M{"value": "title", "multi": "whole"}
	require.Empty(t, find(whole, "apple"))
	require.Len(t, find(whole, "Red apple"), 1)
	require.Empty(t, find(bson.M{"value": "title", "multi": "unknown"}, "apple"))
	require.Len(t, find(bson.A{"comments.body", whole}, "APPLE"), 2)
	require.Len(t, find(bson.A{"title", whole}, "APPLE"), 3)
	require.Equal(t, []bson.M{{"_id": int32(1), "s": 7.0}}, run(weighted, project))
	filtered["filter"] = bson.A{eq("title", "Red apple"), eq("comments.body", "Fresh Apple")}
	require.Len(t, run(bson.M{"$search": bson.M{"index": "codes", "compound": filtered}}), 1)
	filtered["filter"] = bson.A{eq("title", "red apple")}
	require.Empty(t, run(bson.M{"$search": bson.M{"index": "codes", "compound": filtered}}))
	require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(1)}}}, run(bson.M{"$searchMeta": bson.M{"index": "codes", "text": bson.M{"path": whole, "query": "APPEL", "fuzzy": bson.M{"maxEdits": 1}}}}))
	for _, bad := range []any{bson.A{}, bson.A{keyword, keyword}, bson.A{keyword, 42}, bson.M{"type": "string", "multi": bson.M{"alt": bson.M{"type": "token"}}}, bson.M{"type": "string", "multi": bson.M{}}} {
		fields["title"] = bad
		require.Error(t, update(static))
	}
	require.Len(t, find(whole, "Red apple"), 1)
	for _, bad := range []any{bson.M{"multi": "whole"}, bson.M{"value": "title", "multi": ""}, bson.A{"title", bson.M{"value": "title", "multi": 42}}} {
		_, err := coll.Aggregate(ctx, bson.A{bson.M{"$search": bson.M{"index": "codes", "text": bson.M{"path": bad, "query": "apple"}}}})
		require.Error(t, err)
	}
	lower := bson.M{"type": "lowercase"}
	stop := bson.M{"type": "stopword", "tokens": bson.A{"red"}, "ignoreCase": false}
	custom := bson.M{"name": "parts", "tokenizer": bson.M{"type": "standard"},
		"charFilters":  bson.A{bson.M{"type": "mapping", "mappings": bson.M{"-4": " ", "-": "x"}}},
		"tokenFilters": bson.A{lower, stop, bson.M{"type": "length", "min": 2}}}
	index := definition("parts")
	index["analyzers"] = bson.A{custom}
	require.NoError(t, update(index))
	require.Len(t, find("title", "apple"), 3)
	require.Empty(t, find("title", "Red"))
	require.Empty(t, find("title", "2"))
	custom["tokenFilters"] = bson.A{stop, lower}
	require.NoError(t, update(index))
	require.Len(t, find("title", "Red"), 1)
	require.Empty(t, find("title", "red"))
	custom["tokenizer"] = bson.M{"type": "regexSplit", "pattern": "[- ]+"}
	delete(custom, "charFilters")
	require.NoError(t, update(index))
	require.Len(t, find("title", "42"), 1)
	custom["tokenizer"] = bson.M{"type": "whitespace", "maxTokenLength": 2}
	custom["tokenFilters"] = bson.A{lower, bson.M{"type": "length", "min": 2, "max": 2}}
	require.NoError(t, update(index))
	require.Len(t, find("label", "äö"), 1)
	require.Len(t, find("label", "漢字"), 1)
	require.Empty(t, find("label", "ö漢"))
	index["searchAnalyzer"] = "lucene.keyword"
	custom["tokenizer"] = bson.M{"type": "standard"}
	custom["charFilters"] = bson.A{bson.M{"type": "htmlStrip", "ignoredTags": bson.A{"i"}}}
	fold := bson.M{"type": "asciiFolding", "originalTokens": "include"}
	custom["tokenFilters"] = bson.A{fold, lower}
	require.NoError(t, update(index))
	for _, word := range []string{"unfinished", "copycat", "moon", "north", "south", "seashell", "office", "cafe", "café", "strasse", "straße", "creme", "i"} {
		require.Len(t, find("markup", word), 1, word)
	}
	for _, word := range []string{"cat", "northsouth", "shell", "b", "p", "hidden", "script", "eacute"} {
		require.Empty(t, find("markup", word), word)
	}
	delete(custom, "charFilters")
	fold["originalTokens"] = "omit"
	require.NoError(t, update(index))
	require.Empty(t, find("label", "äö漢字"))
	require.Len(t, find("label", "ao漢字"), 1)
	gram := bson.M{"type": "nGram", "minGram": 2, "maxGram": 3}
	custom["tokenizer"] = gram
	custom["tokenFilters"] = bson.A{lower}
	require.NoError(t, update(index))
	require.Len(t, find("label", "ö漢"), 1)
	require.Len(t, find("title", "d a"), 1)
	require.Empty(t, find("title", "appl"))
	gram["type"] = "edgeGram"
	require.NoError(t, update(index))
	require.Len(t, find("title", "app"), 2)
	require.Empty(t, find("title", "ppl"))
	custom["tokenizer"] = bson.M{"type": "standard"}
	gram["termNotInBounds"] = "include"
	custom["tokenFilters"] = bson.A{gram, lower}
	require.NoError(t, update(index))
	require.Len(t, find("title", "app"), 3)
	require.Len(t, find("title", "apple"), 3)
	gram["type"] = "nGram"
	gram["termNotInBounds"] = "omit"
	require.NoError(t, update(index))
	require.Len(t, find("title", "ppl"), 3)
	require.Empty(t, find("title", "d a"))
	require.Empty(t, find("title", "apple"))
	delete(index, "searchAnalyzer")
	custom["tokenFilters"] = bson.A{lower}
	custom["tokenizer"] = bson.M{"type": "keyword"}
	index["mappings"] = bson.M{"fields": bson.M{"title": bson.M{"type": "string", "analyzer": "lucene.standard", "multi": bson.M{"whole": bson.M{"type": "string", "analyzer": "parts"}}}}}
	require.NoError(t, update(index))
	require.Len(t, find(whole, "red APPLE"), 1)
	require.Len(t, find(whole, "apple"), 1)
	require.Len(t, find("title", "apple"), 3)
	for _, bad := range []bson.A{
		{custom, custom},
		{bson.M{"name": "parts", "tokenizer": bson.M{"type": "nGram", "minGram": 3, "maxGram": 2}}},
		{bson.M{"name": "parts", "tokenizer": bson.M{"type": "keyword"}, "tokenFilters": bson.A{bson.M{"type": "asciiFolding", "originalTokens": true}}}},
		{bson.M{"name": "parts", "tokenizer": bson.M{"type": "keyword"}, "charFilters": bson.A{bson.M{"type": "htmlStrip", "ignoredTags": bson.A{42}}}}},
		{bson.M{"name": "lucene.invalid", "tokenizer": bson.M{"type": "keyword"}}},
		{bson.M{"name": "parts", "tokenizer": bson.M{"type": "regexSplit", "pattern": "["}}},
		{bson.M{"name": "parts", "tokenizer": bson.M{"type": "keyword"}, "tokenFilters": bson.A{bson.M{"type": "length", "min": 3, "max": 1}}}},
		{bson.M{"name": "parts", "tokenizer": bson.M{"type": "keyword"}, "charFilters": bson.A{bson.M{"type": "mapping", "mappings": bson.M{"": "x"}}}}},
	} {
		index["analyzers"] = bad
		require.Error(t, update(index))
	}
	require.Len(t, find(whole, "red APPLE"), 1)
	require.NoError(t, command("dropSearchIndex", bson.E{Key: "name", Value: "codes"}))
	_, err = coll.Aggregate(ctx, bson.A{search})
	require.Error(t, err)
	delete(spec, "name")
	spec["type"] = "search"
	require.NoError(t, create())
	delete(query, "index")
	require.Len(t, run(search), 1)
	require.NoError(t, command("dropSearchIndex", bson.E{Key: "name", Value: "default"}))
	require.Len(t, run(search), 3)
}

func TestAggregateLocalTextSearchLanguages(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("Local search uses Snowball and embedded stopword lists")
	}
	ctx, coll := setup.Setup(t)
	cases := []struct{ language, source, query string }{
		{"cjk", "東京都 ＢＯＯＫＳ ｶﾞｲﾄﾞ 한국어 中文搜索", "東京 books ガイド 한국 搜索"},
		{"arabic", "في وَالْكِتَابَات ١٢٣", "كتاب 123"},
		{"irish", "agus d’athair nÉireann", "athair Éireann"},
		{"catalan", "L’ESCOLA i històries col·legi", "escoles història"},
		{"lithuanian", "KNYGOSE ir medžiai", "knyga medis"},
		{"ukrainian", "ЧИТАЛИ книги та користувалися комп’ютерами", "читати книга комп'ютер"},
		{"thai", "เปิดตัวสินค้า ๑๒๓", "สินค้า 123"},
		{"galician", "O correspondente e os libros", "corresponderá"},
		{"sorani", "ئەم پیاوە و دەرگاکان ١٢٣", "پیاو دەرگا 123"},
		{"brazilian", "Brasília e boates", "brasil boate"},
		{"persian", "می‌خورد و کتابها ۱۲۳", "خورد كتاب 123"},
		{"latvian", "TIRGIEM un viļņu govi ", "tirgus vilnis"},
		{"indonesian", "PELAKSANAAN dan bukunya", "melaksanakan buku"},
		{"bulgarian", "ГРАДОВЕТЕ и компютър", "град компютри"},
		{"czech", "Čeští kluci a knize", "český kluk kniha"},
		{"bengali", "এই বাড়ী ১২৩ করেছিলাম", "বারী 123"},
		{"hindi", "हिन्दी और १२३ किताबें शार्‍मा", "हिंदी 123"},
		{"armenian", "ԱՅՍ աշխատանքները դպրոցում", "աշխատանք դպրոց"},
		{"basque", "ETXEETAN eta liburuak", "etxe liburu"},
		{"greek", "Οι ΑΝΘΡΩΠΟΙ και το φως", "άνθρωπος ΦΩΣ"},
		{"danish", "huse", "hus"}, {"dutch", "paarden", "paard"},
		{"english", "The runners were running", "run"}, {"finnish", "ja talossa", "talo"},
		{"french", "maisons", "maison"}, {"german", "Häuser", "Haus"},
		{"hungarian", "házak", "ház"}, {"italian", "ragazzi", "ragazzo"},
		{"norwegian", "biler", "bil"}, {"portuguese", "casas", "casa"},
		{"romanian", "ȘI şi în pentru caselor ştiinţă", "casa"}, {"russian", "машины", "машина"},
		{"spanish", "libros", "libro"}, {"swedish", "bilar", "bil"}, {"turkish", "KİTAPLAR", "kitap"},
	}
	fields, doc := bson.M{}, bson.M{}
	for _, tc := range cases {
		fields[tc.language] = bson.M{"type": "string", "analyzer": "lucene." + tc.language}
		doc[tc.language] = tc.source
	}
	doc["custom"] = "The runners were running"
	doc["plain"] = doc["custom"]
	doc["porter"] = doc["custom"]
	fields["plain"] = bson.M{"type": "string"}
	fields["custom"] = bson.M{"type": "string", "analyzer": "stem"}
	fields["porter"] = bson.M{"type": "string", "analyzer": "porter"}
	_, err := coll.InsertOne(ctx, doc)
	require.NoError(t, err)
	analyzer := func(name string, filter bson.M) bson.M {
		return bson.M{"name": name, "tokenizer": bson.M{"type": "standard"}, "tokenFilters": bson.A{bson.M{"type": "lowercase"}, filter}}
	}
	snow := bson.M{"type": "snowballStemming", "stemmerName": "english"}
	definition := bson.M{"mappings": bson.M{"fields": fields}, "analyzers": bson.A{analyzer("stem", snow), analyzer("porter", bson.M{"type": "porterStemming"})}}
	create := func() error {
		return coll.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", coll.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": definition}}}}).Err()
	}
	require.NoError(t, create())
	check := func(t *testing.T, path, query string, want int) {
		t.Helper()
		stage := bson.M{"$search": bson.M{"index": "words", "text": bson.M{"path": path, "query": query, "matchCriteria": "all"}}}
		cursor, err := coll.Aggregate(ctx, bson.A{stage})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, want)
	}
	for _, tc := range cases {
		t.Run(tc.language, func(t *testing.T) { check(t, tc.language, tc.query, 1) })
	}
	check(t, "cjk", "the 京都", 1)
	check(t, "cjk", "京", 0)
	check(t, "cjk", "都ガ", 0)
	check(t, "cjk", "中文不存在", 0)
	check(t, "cjk", "THE", 0)
	check(t, "arabic", "في", 0)
	check(t, "arabic", "من كتاب", 1)
	check(t, "arabic", "124", 0)
	check(t, "catalan", "ELS I LES", 0)
	check(t, "catalan", "l'escola", 1)
	check(t, "catalan", "col", 0)
	check(t, "catalan", "col·legi", 1)
	check(t, "catalan", "escola amic", 0)
	check(t, "lithuanian", "IR", 0)
	check(t, "lithuanian", "apie medžių", 1)
	check(t, "lithuanian", "knygos namai", 0)
	check(t, "ukrainian", "і та в на", 0)
	check(t, "ukrainian", "книгою та компʼютер", 1)
	check(t, "ukrainian", "книги море", 0)
	check(t, "ukrainian", "ютер", 0)
	check(t, "thai", "การ", 0)
	check(t, "thai", "สินค้า 124", 0)
	check(t, "galician", "E OS DE", 0)
	check(t, "galician", "CORRESPONDERÁ e libros", 1)
	check(t, "galician", "correspondente cidade", 0)
	check(t, "sorani", "ئەم و", 0)
	check(t, "sorani", "پياوه‌کە", 1)
	check(t, "sorani", "پیاو 124", 0)
	check(t, "brazilian", "OS DE", 0)
	check(t, "brazilian", "de BRASÍLIA", 1)
	check(t, "brazilian", "brasil praia", 0)
	check(t, "persian", "و از", 0)
	check(t, "persian", "کتاب ۱۲۳", 1)
	check(t, "persian", "خورد 124", 0)
	check(t, "latvian", "UN AR", 0)
	check(t, "latvian", "govi ", 1)
	check(t, "latvian", "tirgus tēvs", 0)
	check(t, "indonesian", "DAN BAHWA", 0)
	check(t, "indonesian", "dan dilaksanakan", 1)
	check(t, "indonesian", "buku ledak", 0)
	check(t, "bulgarian", "КАК СЕ И", 0)
	check(t, "bulgarian", "и градът", 1)
	check(t, "bulgarian", "град документ", 0)
	check(t, "czech", "POKUD O", 0)
	check(t, "czech", "a klucích", 1)
	check(t, "czech", "kluk pán", 0)
	check(t, "bengali", "এই", 0)
	check(t, "bengali", "ও করছিলাম", 1)
	check(t, "bengali", "বারী 124", 0)
	check(t, "hindi", "और", 0)
	check(t, "hindi", "किताब शारमा", 1)
	check(t, "hindi", "हिंदी 124", 0)
	check(t, "armenian", "ԱՅՍ", 0)
	check(t, "armenian", "այս աշխատանքի", 1)
	check(t, "armenian", "դպրոց տուն", 0)
	check(t, "basque", "ETA", 0)
	check(t, "basque", "baina liburuetan", 1)
	check(t, "basque", "etxe herri", 0)
	check(t, "greek", "ΟΙ ΚΑΙ ΤΟ", 0)
	check(t, "greek", "των ανθρώπων", 1)
	check(t, "greek", "ανθρωποσ", 1)
	check(t, "greek", "φως νερό", 0)
	check(t, "irish", "agus", 0)
	check(t, "irish", "AGUS d'athair", 1)
	check(t, "irish", "d", 0)
	check(t, "english", "the", 0)
	check(t, "english", "the run", 1)
	check(t, "finnish", "ja", 0)
	check(t, "romanian", "ȘI", 0)
	check(t, "romanian", "şi", 0)
	check(t, "romanian", "în pentru", 0)
	check(t, "romanian", "și pentru CASA", 1)
	check(t, "romanian", "ȘTIINȚĂ", 1)
	check(t, "romanian", "casa tren", 0)
	check(t, "custom", "the", 1)
	check(t, "custom", "run", 1)
	check(t, "porter", "run", 1)
	check(t, "plain", "run", 0)
	for _, tc := range []struct{ name, word, query, stop string }{
		{"armenian", "աշխատանքները", "աշխատանք", "այս"},
		{"basque", "liburuetan", "liburu", "eta"},
		{"catalan", "escoles", "escola", "amb"},
		{"lithuanian", "knygose", "knyga", "apie"},
	} {
		snow["stemmerName"] = tc.name
		require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"updateSearchIndex", coll.Name()}, {"name", "words"}, {"definition", definition}}).Err())
		_, err = coll.InsertOne(ctx, bson.M{"custom": tc.word + " " + tc.stop})
		require.NoError(t, err)
		check(t, "custom", tc.query, 1)
		check(t, "custom", tc.stop, 1)
	}
	snow["stemmerName"] = "english"
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"updateSearchIndex", coll.Name()}, {"name", "words"}, {"definition", definition}}).Err())
	for _, name := range []string{"en", "none", "unknown"} {
		snow["stemmerName"] = name
		err := coll.Database().RunCommand(ctx, bson.D{{"updateSearchIndex", coll.Name()}, {"name", "words"}, {"definition", definition}}).Err()
		require.Error(t, err)
	}
	check(t, "custom", "run", 1)
}

func TestAggregateLocalTextSearchSynonyms(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("Local search reads synonym collections at query time")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	source := db.Collection(coll.Name() + "_syn")
	defer source.Drop(ctx)
	_, err := source.InsertMany(ctx, []any{
		bson.M{"mappingType": "equivalent", "synonyms": bson.A{"car", "vehicle", "motor car"}},
		bson.M{"mappingType": "explicit", "input": bson.A{"nyc", "big apple"}, "synonyms": bson.A{"New York"}},
	})
	require.NoError(t, err)
	for i, title := range []any{"red car", "red vehicle", "blue motor car", "New York", "nyc", "New busy York", bson.A{"New", "York"}, "Big Apple"} {
		_, err = coll.InsertOne(ctx, bson.M{"_id": i + 1, "title": title})
		require.NoError(t, err)
	}
	mapping := bson.M{"name": "aliases", "analyzer": "lucene.standard", "source": bson.M{"collection": source.Name()}}
	def := bson.M{"mappings": bson.M{"dynamic": true}, "synonyms": bson.A{mapping}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createSearchIndexes", coll.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": def}}}}).Err())
	text := bson.M{"path": "title", "synonyms": "aliases", "matchCriteria": "all"}
	query := bson.M{"index": "words", "text": text}
	check := func(q string, ids ...int32) {
		t.Helper()
		text["query"] = q
		cursor, err := coll.Aggregate(ctx, bson.A{bson.M{"$search": query}, bson.M{"$sort": bson.M{"_id": 1}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, len(ids), q)
		for i, row := range rows {
			require.Equal(t, ids[i], row["_id"], q)
		}
	}
	check("VEHICLE", 1, 2, 3)
	check("motor car", 1, 2, 3)
	check("red vehicle", 1, 2)
	check("nyc", 4)
	check("big apple", 4)
	check("apple", 8)
	check("New York", 4, 6, 7)
	delete(text, "matchCriteria")
	check("New York", 4)
	check("red motor car", 1, 2)
	check("vehicle red")
	delete(query, "text")
	query["phrase"] = text
	check("red motor car", 1, 2)
	check("New York", 4)
	text["slop"] = 1
	check("nyc", 4, 6)
	check("vehicle red")
	check("car car")
	text["slop"] = 2
	check("vehicle red", 1, 2)
	delete(text, "slop")
	delete(query, "phrase")
	query["text"] = text
	text["matchCriteria"] = "any"
	check("blue vehicle", 1, 2, 3)
	text["matchCriteria"] = "all"
	_, err = source.InsertOne(ctx, bson.M{"mappingType": "explicit", "input": bson.A{"nyc"}, "synonyms": bson.A{"NYC"}})
	require.NoError(t, err)
	check("nyc", 4, 5)
	cursor, err := coll.Aggregate(ctx, bson.A{bson.M{"$searchMeta": query}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(2)}}}, rows)
	reject := func() {
		t.Helper()
		_, err := coll.Aggregate(ctx, bson.A{bson.M{"$search": query}})
		require.Error(t, err)
	}
	text["synonyms"] = "missing"
	reject()
	text["synonyms"] = "aliases"
	text["fuzzy"] = bson.M{}
	reject()
	delete(text, "fuzzy")
	_, err = source.InsertOne(ctx, bson.M{"mappingType": "explicit", "synonyms": bson.A{"broken"}})
	require.NoError(t, err)
	reject()
	_, err = source.DeleteMany(ctx, bson.M{})
	require.NoError(t, err)
	check("nyc", 5)
	def["analyzer"] = "lucene.keyword"
	update := func() error {
		return db.RunCommand(ctx, bson.D{{"updateSearchIndex", coll.Name()}, {"name", "words"}, {"definition", def}}).Err()
	}
	require.NoError(t, update())
	reject()
	def["synonyms"] = bson.A{mapping, mapping}
	require.Error(t, update())

	// Only contiguous bigrams in one value satisfy a synonym phrase.
	mapping["analyzer"] = "lucene.cjk"
	def["analyzer"] = "lucene.cjk"
	def["synonyms"] = bson.A{mapping}
	require.NoError(t, update())
	_, err = source.InsertOne(ctx, bson.M{"mappingType": "explicit", "input": bson.A{"Tokyo"}, "synonyms": bson.A{"東京都"}})
	require.NoError(t, err)
	for i, title := range []any{"東京都", "京都 東京", "東京 新宿 京都", bson.A{"東京", "京都"}} {
		_, err = coll.InsertOne(ctx, bson.M{"_id": i + 9, "title": title})
		require.NoError(t, err)
	}
	delete(text, "matchCriteria")
	check("ＴＯＫＹＯ", 9)
	check("東京都", 9)
}

func TestSearchLocaleCollation(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("uses local search")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "body": "APPLE", "tenant": "A", "label": "École", "key": "A10"},
		bson.M{"_id": 2, "body": "apple", "tenant": "A", "label": "ECOLE", "key": "a2"},
		bson.M{"_id": 3, "body": "apple", "tenant": "a", "label": "ecole", "key": "A1"},
		bson.M{"_id": 4, "body": "apple", "tenant": "A", "label": "other", "key": "A3"},
	})
	require.NoError(t, err)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	run := func(stages ...bson.M) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, stages, options.Aggregate().SetCollation(locale).SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	text := bson.M{"text": bson.M{"query": "apple", "path": "body"}}
	tenant := bson.M{"equals": bson.M{"path": "tenant", "value": "A"}}
	spec := bson.M{"compound": bson.M{"must": bson.A{text}, "filter": bson.A{tenant}}, "count": bson.M{"type": "total"}}
	score := bson.M{"$meta": "searchScore"}
	rows := run(bson.M{"$search": spec}, bson.M{"$match": bson.M{"label": "ecole"}}, bson.M{"$sort": bson.D{{"s", score}, {"key", 1}}}, bson.M{"$project": bson.M{"s": score, "label": 1}})
	require.Len(t, rows, 2)
	require.Equal(t, "ECOLE", rows[0]["label"])
	require.Equal(t, "École", rows[1]["label"])
	require.Greater(t, rows[0]["s"].(float64), 0.0)
	require.Equal(t, rows[0]["s"], rows[1]["s"])
	grouped := run(bson.M{"$search": spec}, bson.M{"$group": bson.M{"_id": score, "n": bson.M{"$sum": 1}}})
	require.Len(t, grouped, 1)
	require.Equal(t, rows[0]["s"], grouped[0]["_id"])
	require.EqualValues(t, 3, grouped[0]["n"])
	require.Equal(t, []bson.M{{"count": bson.M{"total": int64(3)}}}, run(bson.M{"$searchMeta": spec}))
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		return
	}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"body", "text"}}, Options: options.Index().SetDefaultLanguage("none")})
	require.NoError(t, err)
	filter := bson.M{"$text": bson.M{"$search": "apple"}, "label": "ecole"}
	meta := bson.M{"$meta": "textScore"}
	order := bson.D{{"s", meta}, {"key", 1}}
	rows = run(bson.M{"$match": filter}, bson.M{"$sort": order}, bson.M{"$project": bson.M{"s": meta}})
	require.Len(t, rows, 3)
	for i, id := range []int32{3, 2, 1} {
		require.Equal(t, id, rows[i]["_id"])
		require.Greater(t, rows[i]["s"].(float64), 0.0)
	}
	cur, err := c.Find(ctx, filter, options.Find().SetSort(order).SetProjection(bson.M{"_id": 1, "s": meta}).SetCollation(locale))
	require.NoError(t, err)
	var found []bson.M
	require.NoError(t, cur.All(ctx, &found))
	require.Equal(t, rows, found)
}

func TestAggregateSearchPhrase(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires a search index")
	}
	ctx, c := setup.Setup(t)
	for i, title := range []any{"Red apple", "red fresh apple", "apple red", bson.A{"red", "apple"}, "red red apple", "green pear", "red and apple", "книги Києва", "книги та Києва"} {
		_, err := c.InsertOne(ctx, bson.M{"_id": i + 1, "title": title, "uk": title, "en": title})
		require.NoError(t, err)
	}
	fields := bson.M{"title": bson.M{"type": "string", "indexOptions": "positions"}, "uk": bson.M{"type": "string", "analyzer": "lucene.ukrainian"}, "en": bson.M{"type": "string", "analyzer": "lucene.english"}}
	def := bson.M{"mappings": bson.M{"fields": fields}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": def}}}}).Err())
	run := func(stage string, spec bson.M) []bson.M {
		t.Helper()
		spec["index"] = "words"
		cur, err := c.Aggregate(ctx, bson.A{bson.M{stage: spec}}, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	for _, tc := range []struct {
		path  string
		query any
		slop  int
		ids   []int32
	}{
		{"title", "red apple", 0, []int32{1, 5}},
		{"title", "red apple", 1, []int32{1, 2, 5, 7}},
		{"title", "red apple", 2, []int32{1, 2, 3, 5, 7}},
		{"title", "red red", 10, []int32{5}},
		{"title", "red apple red", 2, []int32{5}},
		{"title", bson.A{"green pear", "apple red"}, 0, []int32{3, 6}},
		{"uk", "книга Київ", 0, []int32{8}},
		{"uk", "книга та Київ", 0, []int32{9}},
		{"en", "red apple", 0, []int32{1, 5}},
		{"en", "red and apple", 0, []int32{2, 5, 7}},
	} {
		spec := bson.M{"phrase": bson.M{"path": tc.path, "query": tc.query, "slop": tc.slop}}
		rows := run("$search", spec)
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.ElementsMatch(t, tc.ids, ids, tc)
		spec["count"] = bson.M{"type": "total"}
		meta := run("$searchMeta", spec)
		require.Len(t, meta, 1)
		require.EqualValues(t, len(tc.ids), meta[0]["count"].(bson.M)["total"])
	}
	phrase := bson.M{"phrase": bson.M{"path": "title", "query": "red apple", "slop": 2}}
	rows := run("$search", bson.M{"compound": bson.M{"must": bson.A{phrase}}})
	require.Len(t, rows, 5)
	rank := map[int32]int{}
	for i, row := range rows {
		rank[row["_id"].(int32)] = i
	}
	require.Less(t, rank[1], rank[2])
	require.Less(t, rank[1], rank[3])
	require.Len(t, run("$search", bson.M{"text": bson.M{"path": "uk", "query": "книга Київ", "matchCriteria": "all"}}), 2)
	for _, option := range []bson.M{{"slop": -1}, {"slop": 1.5}, {"slop": "1"}, {"matchCriteria": "all"}, {"fuzzy": bson.M{}}} {
		option["path"] = "title"
		option["query"] = "red apple"
		_, err := c.Aggregate(ctx, bson.A{bson.M{"$search": bson.M{"index": "words", "phrase": option}}})
		require.Error(t, err)
	}
}

func TestAggregateSearchWildcardPaths(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires a search index")
	}
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "title": "Red apple", "secret": "pear"},
		bson.M{"_id": 2, "info": bson.M{"longTitle": "Red apple"}},
		bson.M{"_id": 3, "info": bson.A{bson.M{"sub": bson.M{"shortTitle": "red apple"}}}},
		bson.M{"_id": 4, "secret": "red apple", "code": "red apple"},
		bson.M{"_id": 5, "info": bson.M{"a": "red", "b": "apple"}},
		bson.M{"_id": 6, "exact": "red apple"},
	})
	require.NoError(t, err)
	fields := bson.M{"title": bson.M{"type": "string"}, "info": bson.M{"type": "document", "dynamic": true}, "code": bson.M{"type": "token"}, "exact": bson.M{"type": "string", "analyzer": "lucene.keyword", "multi": bson.M{"words": bson.M{"type": "string", "analyzer": "lucene.standard"}}}}
	def := bson.M{"mappings": bson.M{"fields": fields}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": def}}}}).Err())
	wild := func(pattern string) bson.M { return bson.M{"wildcard": pattern} }
	run := func(stage string, spec bson.M) []bson.M {
		t.Helper()
		spec["index"] = "words"
		pipeline := bson.A{bson.M{stage: spec}}
		if stage == "$search" {
			pipeline = append(pipeline, bson.M{"$project": bson.M{"score": bson.M{"$meta": "searchScore"}}}, bson.M{"$sort": bson.M{"_id": 1}})
		}
		cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	for _, tc := range []struct {
		op   string
		args bson.M
		ids  []int32
	}{
		{"phrase", bson.M{"path": wild("info.*Title"), "query": "red apple"}, []int32{2, 3}},
		{"phrase", bson.M{"path": wild("info.*"), "query": "red apple"}, []int32{2, 3}},
		{"text", bson.M{"path": wild("*"), "query": "apple"}, []int32{1, 2, 3, 5}},
		{"text", bson.M{"path": wild("i*.*T*le"), "query": "applf", "fuzzy": bson.M{"maxEdits": 1}}, []int32{2, 3}},
		{"text", bson.M{"path": bson.A{wild("t*"), bson.M{"value": "exact", "multi": "words"}}, "query": "apple"}, []int32{1, 6}},
		{"text", bson.M{"path": wild("info.*"), "query": "red apple", "matchCriteria": "all"}, []int32{2, 3, 5}},
		{"text", bson.M{"path": wild("no.*"), "query": "apple"}, nil},
		{"text", bson.M{"path": wild("*"), "query": "pear"}, nil},
	} {
		spec := bson.M{tc.op: tc.args}
		var ids []int32
		for _, row := range run("$search", spec) {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, tc.ids, ids, tc)
		meta := run("$searchMeta", spec)
		require.Len(t, meta, 1)
		require.EqualValues(t, len(tc.ids), meta[0]["count"].(bson.M)["lowerBound"])
	}
	query := func(path any) bson.M { return bson.M{"text": bson.M{"path": path, "query": "apple"}} }
	require.Equal(t, run("$search", query("title")), run("$search", query(bson.A{"title", wild("t*"), wild("*title")})))
	// An empty wildcard expansion still replays the right document
	// when an independent compound clause matches.
	mixed := bson.M{"compound": bson.M{"should": bson.A{query(wild("missing.*")), bson.M{"equals": bson.M{"path": "code", "value": "red apple"}}}}}
	rows := run("$search", mixed)
	require.Len(t, rows, 1)
	require.Equal(t, int32(4), rows[0]["_id"])
	for _, path := range []any{wild(""), wild("a**b"), bson.M{"wildcard": 1}, bson.M{"wildcard": "*", "multi": "words"}, bson.M{"wildcard": "*", "value": "title"}} {
		_, err := c.Aggregate(ctx, bson.A{bson.M{"$search": query(path)}})
		require.Error(t, err)
	}
}

func TestAggregateSynonymSlop(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires local search mappings")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	rules := db.Collection(c.Name() + "_syn")
	defer rules.Drop(ctx)
	_, err := rules.InsertMany(ctx, []any{
		bson.M{"mappingType": "explicit", "input": bson.A{"nyc"}, "synonyms": bson.A{"new york", "big apple"}},
		bson.M{"mappingType": "equivalent", "synonyms": bson.A{"car", "vehicle", "motor car"}},
	})
	require.NoError(t, err)
	for i, title := range []any{"new york car", "new busy york car", "new york small vehicle", "new apple vehicle", "nyc car", "new york motor fast car", "new york fast motor fast car", "big apple car", "big apple car vehicle", bson.A{"new york", "car"}, "york new car"} {
		_, err = c.InsertOne(ctx, bson.M{"_id": i + 1, "title": title})
		require.NoError(t, err)
	}
	mapping := bson.M{"name": "aliases", "analyzer": "lucene.standard", "source": bson.M{"collection": rules.Name()}}
	def := bson.M{"mappings": bson.M{"dynamic": true}, "synonyms": bson.A{mapping}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": def}}}}).Err())
	for _, tc := range []struct {
		query any
		slop  int
		ids   []int32
	}{
		{"nyc vehicle", 0, []int32{1, 8, 9}},
		{"nyc vehicle", 1, []int32{1, 2, 3, 6, 8, 9}},
		{"nyc vehicle", 2, []int32{1, 2, 3, 6, 7, 8, 9, 11}},
		{"nyc vehicle car", 2, []int32{9}},
		{bson.A{"nyc vehicle", "nyc car"}, 1, []int32{1, 2, 3, 6, 8, 9}},
	} {
		spec := bson.M{"index": "words", "phrase": bson.M{"path": bson.M{"wildcard": "tit*"}, "query": tc.query, "synonyms": "aliases", "slop": tc.slop}}
		run := func(stage string) []bson.M {
			cur, err := c.Aggregate(ctx, bson.A{bson.M{stage: spec}}, options.Aggregate().SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			return rows
		}
		rows := run("$search")
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.ElementsMatch(t, tc.ids, ids, tc)
		if tc.slop == 1 {
			require.Contains(t, []int32{1, 8}, ids[0])
		}
		require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(len(tc.ids))}}}, run("$searchMeta"))
	}
}

func TestAggregateFuzzyLemmaPositions(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires local search analyzers")
	}
	ctx, c := setup.Setup(t)
	for i, body := range []any{"книги Києва", "книги Київ", "Києва", "книги Львова", bson.A{"книги", "Києва"}, "книги Києва Київ"} {
		_, err := c.InsertOne(ctx, bson.M{"_id": i + 1, "body": body})
		require.NoError(t, err)
	}
	def := bson.M{"mappings": bson.M{"dynamic": true}, "analyzer": "lucene.ukrainian"}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": def}}}}).Err())
	for _, tc := range []struct {
		query  string
		prefix int
		ids    []int32
	}{
		{"книга Київ", 0, []int32{1, 2, 5, 6}},
		{"книгх Київ", 2, []int32{1, 2, 5, 6}},
		{"книгх Київ", 5, nil},
		{"Київ", 0, []int32{1, 2, 3, 5, 6}},
		{"і та в", 0, nil},
	} {
		t.Run(fmt.Sprintf("%s-%d", tc.query, tc.prefix), func(t *testing.T) {
			text := bson.M{"path": bson.M{"wildcard": "bo*"}, "query": tc.query, "matchCriteria": "all", "fuzzy": bson.M{"maxEdits": 1, "prefixLength": tc.prefix, "maxExpansions": 1}}
			spec := bson.M{"index": "words", "text": text}
			run := func(stage string) []bson.M {
				pipeline := bson.A{bson.M{stage: spec}}
				if stage == "$search" {
					pipeline = append(pipeline, bson.M{"$project": bson.M{"s": bson.M{"$meta": "searchScore"}}}, bson.M{"$sort": bson.M{"_id": 1}})
				}
				cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cur.All(ctx, &rows))
				return rows
			}
			rows := run("$search")
			var ids []int32
			for _, row := range rows {
				ids = append(ids, row["_id"].(int32))
			}
			require.Equal(t, tc.ids, ids)
			if len(rows) > 1 {
				// Both inflections contribute one position, despite different lemma counts.
				require.Equal(t, rows[0]["s"], rows[1]["s"])
			}
			require.Equal(t, []bson.M{{"count": bson.M{"lowerBound": int64(len(tc.ids))}}}, run("$searchMeta"))
		})
	}
}

func TestAggregateSynonymLemmaPositions(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires local search mappings")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	rules := db.Collection(c.Name() + "_syn")
	defer rules.Drop(ctx)
	_, err := rules.InsertMany(ctx, []any{
		bson.M{"mappingType": "explicit", "input": bson.A{"столиця"}, "synonyms": bson.A{"Київ"}},
		bson.M{"mappingType": "explicit", "input": bson.A{"Києва книга"}, "synonyms": bson.A{"читати"}},
	})
	require.NoError(t, err)
	for i, body := range []string{"Київ", "Києва", "Києва книги", "Київ книги", "читали", "Київ місто книги"} {
		_, err = c.InsertOne(ctx, bson.M{"_id": i + 1, "body": body})
		require.NoError(t, err)
	}
	mapping := bson.M{"name": "aliases", "analyzer": "lucene.ukrainian", "source": bson.M{"collection": rules.Name()}}
	def := bson.M{"mappings": bson.M{"dynamic": true}, "analyzer": "lucene.ukrainian", "synonyms": bson.A{mapping}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{bson.M{"name": "words", "definition": def}}}}).Err())
	for _, tc := range []struct {
		query string
		slop  int
		ids   []int32
	}{
		{"столиця", -1, []int32{1, 2, 3, 4, 6}},
		{"Київ книга", 0, []int32{5}},
		{"столиця книга", 0, []int32{3, 4}},
		{"столиця книга", 1, []int32{3, 4, 6}},
		{"столиця столиця", 2, nil},
		{"Київ", 0, []int32{1, 2, 3, 4, 6}},
	} {
		op := "phrase"
		spec := bson.M{"path": "body", "query": tc.query, "synonyms": "aliases"}
		if tc.slop < 0 {
			op = "text"
			spec["matchCriteria"] = "all"
		} else {
			spec["slop"] = tc.slop
		}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$search": bson.M{"index": "words", op: spec}}, bson.M{"$project": bson.M{"s": bson.M{"$meta": "searchScore"}}}, bson.M{"$sort": bson.M{"_id": 1}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		var ids []int32
		for _, row := range rows {
			ids = append(ids, row["_id"].(int32))
		}
		require.Equal(t, tc.ids, ids, tc.query)
		if len(rows) > 1 {
			require.Equal(t, rows[0]["s"], rows[1]["s"])
		}
	}
}
