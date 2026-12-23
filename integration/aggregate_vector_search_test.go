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
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateVectorSearchMetadata(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires the local vector search implementation")
	}
	ctx, coll := setup.Setup(t)
	vector := func(data ...byte) primitive.Binary {
		return primitive.Binary{Subtype: 9, Data: data}
	}
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": "orthogonal", "embedding": vector(0x10, 6, 0x40)},
		bson.M{"_id": "best", "embedding": vector(0x27, 0, 0, 0, 0x80, 0x3f, 0, 0, 0, 0), "score": "stored"},
		bson.M{"_id": "opposite", "embedding": vector(0x03, 0, 255, 0)},
		bson.M{"_id": "malformed", "embedding": vector(0x27, 0, 0, 1)},
		bson.M{"_id": "wrong-dimensions", "embedding": vector(0x10, 5, 0x80)},
	})
	require.NoError(t, err)

	aggregate := func(stages ...bson.M) []bson.M {
		t.Helper()
		cursor, err := coll.Aggregate(ctx, stages)
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		return docs
	}
	spec := bson.M{"path": "embedding", "queryVector": vector(0x03, 0, 1, 0), "exact": true, "limit": 4}
	search := bson.M{"$vectorSearch": spec}
	project := bson.M{"$project": bson.M{"_id": 1}}
	score := bson.M{"$meta": "vectorSearchScore"}
	expected := []bson.M{
		{"_id": "best", "score": float64(1)},
		{"_id": "orthogonal", "score": float64(0.5)},
		{"_id": "opposite", "score": float64(0)},
	}
	require.Equal(t, expected, aggregate(search, bson.M{"$project": bson.M{"score": score}}))
	require.Equal(t, expected, aggregate(search, project, bson.M{"$set": bson.M{"score": score}}))
	require.Equal(t, []bson.M{{"_id": "best", "score": "stored"}, {"_id": "orthogonal"}, {"_id": "opposite"}},
		aggregate(search, bson.M{"$project": bson.M{"embedding": 0}}))
	require.Equal(t, []bson.M{{"_id": "best"}, {"_id": "orthogonal"}, {"_id": "opposite"}}, aggregate(search, project))

	require.Equal(t, []bson.M{{"score": float64(1)}, {"score": float64(0.5)}, {"score": float64(0)}},
		aggregate(search, bson.M{"$project": bson.M{"_id": 0, "embedding": 0}}, bson.M{"$project": bson.M{"score": score}}))

	_, err = coll.Aggregate(ctx, []bson.M{{"$project": bson.M{"score": score}}})
	require.ErrorContains(t, err, "metadata requires results from $vectorSearch")

	for _, invalid := range []primitive.Binary{
		{Subtype: 0, Data: []byte{0x03, 0, 1, 0}},
		vector(0x03, 1, 1, 0),
		vector(0x10, 8, 0x80),
		vector(0x27, 0, 0, 0, 0x80, 0x7f), // positive infinity
	} {
		spec["queryVector"] = invalid
		_, err := coll.Aggregate(ctx, []bson.M{search})
		require.ErrorContains(t, err, "queryVector must be a non-zero array or BSON vector")
	}
}

func TestAggregateVectorSimilarityExpressions(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.M{
		"_id": "vectors", "a": bson.A{int32(3), int32(4)}, "b": bson.A{int32(0), int32(4)},
		"binary": primitive.Binary{Subtype: 9, Data: []byte{0x03, 0, 0, 4}},
		"zero":   bson.A{int32(0), int32(0)}, "null": nil,
	})
	require.NoError(t, err)

	expr := func(name string, a, b any, score bool) bson.M {
		if score {
			return bson.M{name: bson.M{"vectors": bson.A{a, b}, "score": true}}
		}
		return bson.M{name: bson.A{a, b}}
	}
	project := bson.M{
		"_id":           0,
		"cosine":        expr("$similarityCosine", "$a", "$b", false),
		"cosineScore":   expr("$similarityCosine", "$a", "$b", true),
		"dot":           expr("$similarityDotProduct", "$a", "$b", false),
		"dotScore":      expr("$similarityDotProduct", "$a", "$b", true),
		"distance":      expr("$similarityEuclidean", "$a", "$b", false),
		"distanceScore": expr("$similarityEuclidean", "$a", "$b", true),
		"binaryDot":     expr("$similarityDotProduct", "$binary", "$a", false),
		"zeroCosine":    expr("$similarityCosine", "$a", "$zero", false),
		"missing":       expr("$similarityCosine", "$missing", "$a", false),
		"null":          expr("$similarityEuclidean", "$a", "$null", false),
	}
	cursor, err := coll.Aggregate(ctx, []bson.M{{"$project": project}})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cursor.All(ctx, &docs))
	require.Len(t, docs, 1)
	result := docs[0]
	for key, expected := range map[string]float64{
		"cosine": 0.8, "cosineScore": 0.9, "dot": 16, "dotScore": 8.5,
		"distance": 3, "distanceScore": 0.25, "binaryDot": 16, "zeroCosine": 0,
	} {
		require.InDelta(t, expected, result[key], 1e-12, key)
	}
	for _, key := range []string{"missing", "null"} {
		require.Contains(t, result, key)
		require.Nil(t, result[key])
	}

	for _, invalid := range []bson.M{
		expr("$similarityCosine", "$a", bson.A{int32(1)}, false),
		expr("$similarityDotProduct", "$a", bson.A{int32(1), "x"}, false),
		expr("$similarityEuclidean", "$a", primitive.Binary{Subtype: 9, Data: []byte{0x27, 0, 1}}, false),
		{"$similarityCosine": bson.M{"vectors": bson.A{"$a", "$b"}, "score": "yes"}},
	} {
		_, err := coll.Aggregate(ctx, []bson.M{{"$project": bson.M{"bad": invalid}}})
		require.Error(t, err)
	}
}

func TestAggregateVectorSearchIndexLifecycle(t *testing.T) {
	t.Parallel()
	if setup.IsMongoDB(t) {
		t.Skip("requires the local vector search implementation")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": "near", "embedding": bson.A{1, 0}},
		bson.M{"_id": "large", "embedding": bson.A{3, 0}},
	})
	require.NoError(t, err)

	definition := func(metric string, dimensions int) bson.M {
		return bson.M{"fields": bson.A{bson.M{
			"type": "vector", "path": "embedding", "numDimensions": dimensions, "similarity": metric,
		}}}
	}
	index := func(name, metric string) bson.M {
		return bson.M{"name": name, "type": "vectorSearch", "definition": definition(metric, 2)}
	}
	command := func(name string, fields ...bson.E) *mongo.SingleResult {
		t.Helper()
		return db.RunCommand(ctx, append(bson.D{{name, coll.Name()}}, fields...))
	}
	list := func(selector bson.M) []bson.M {
		t.Helper()
		cursor, err := coll.Aggregate(ctx, []bson.M{{"$listSearchIndexes": selector}}, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var indexes []bson.M
		require.NoError(t, cursor.All(ctx, &indexes))
		return indexes
	}
	require.Empty(t, list(bson.M{}))
	var created struct {
		Indexes []struct{ ID, Name string } `bson:"indexesCreated"`
	}
	require.NoError(t, command("createSearchIndexes", bson.E{Key: "indexes", Value: bson.A{
		index("nearest", "euclidean"), index("cosine", "cosine"),
	}}).Decode(&created))
	require.Len(t, created.Indexes, 2)
	require.NotEmpty(t, created.Indexes[0].ID)
	require.Len(t, list(bson.M{}), 2)
	require.Len(t, list(bson.M{"id": created.Indexes[0].ID}), 1)

	names, err := db.ListCollectionNames(ctx, bson.M{})
	require.NoError(t, err)
	require.Contains(t, names, coll.Name())
	require.NotContains(t, names, "_ferretdb_search_indexes")
	_, err = db.Collection("_ferretdb_search_indexes").Find(ctx, bson.M{})
	require.Error(t, err)

	err = command("createSearchIndexes", bson.E{Key: "indexes", Value: bson.A{
		index("rollback", "cosine"), index("nearest", "cosine"),
	}}).Err()
	require.ErrorContains(t, err, "IndexOptionsConflict")
	require.Empty(t, list(bson.M{"name": "rollback"}))

	query := bson.M{"index": "nearest", "path": "embedding", "queryVector": bson.A{1, 0}, "exact": true, "limit": 2}
	search := func() ([]bson.M, error) {
		t.Helper()
		cursor, err := coll.Aggregate(ctx, []bson.M{
			{"$vectorSearch": query},
			{"$project": bson.M{"score": bson.M{"$meta": "vectorSearchScore"}}},
		})
		if err != nil {
			return nil, err
		}
		var docs []bson.M
		err = cursor.All(ctx, &docs)
		return docs, err
	}
	rows, err := search()
	require.NoError(t, err)
	require.Equal(t, []bson.M{{"_id": "near", "score": float64(1)}, {"_id": "large", "score": float64(1.0 / 3)}}, rows)

	require.NoError(t, command("updateSearchIndex",
		bson.E{Key: "id", Value: created.Indexes[0].ID}, bson.E{Key: "definition", Value: definition("dotProduct", 2)},
	).Err())
	rows, err = search()
	require.NoError(t, err)
	require.Equal(t, []bson.M{{"_id": "large", "score": float64(2)}, {"_id": "near", "score": float64(1)}}, rows)
	indexes := list(bson.M{"name": "nearest"})
	require.Len(t, indexes, 1)
	require.Equal(t, created.Indexes[0].ID, indexes[0]["id"])
	require.Equal(t, true, indexes[0]["queryable"])

	query["queryVector"] = bson.A{1}
	_, err = search()
	require.ErrorContains(t, err, "dimensions do not match")
	query["queryVector"] = bson.A{1, 0}
	query["path"] = "missing"
	_, err = search()
	require.ErrorContains(t, err, "path does not match")
	query["path"] = "embedding"

	require.NoError(t, command("dropSearchIndex", bson.E{Key: "name", Value: "nearest"}).Err())
	_, err = search()
	require.ErrorContains(t, err, "IndexNotFound")
	require.Empty(t, list(bson.M{"name": "nearest"}))

	original := coll
	renamed := db.Collection(coll.Name() + "_renamed")
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + original.Name()},
		{"to", db.Name() + "." + renamed.Name()},
	}).Err())

	coll = renamed
	indexes = list(bson.M{"name": "cosine"})
	require.Len(t, indexes, 1)
	require.Equal(t, created.Indexes[1].ID, indexes[0]["id"])
	query["index"] = "cosine"
	rows, err = search()
	require.NoError(t, err)
	require.Len(t, rows, 2)

	coll = original
	_, err = coll.InsertOne(ctx, bson.M{"_id": "recreated", "embedding": bson.A{1, 0}})
	require.NoError(t, err)
	require.Empty(t, list(bson.M{}))
	_, err = search()
	require.ErrorContains(t, err, "IndexNotFound")
	require.NoError(t, command("createSearchIndexes", bson.E{Key: "indexes", Value: bson.A{index("cosine", "cosine")}}).Err())
	indexes = list(bson.M{"name": "cosine"})
	require.Len(t, indexes, 1)
	require.NotEqual(t, created.Indexes[1].ID, indexes[0]["id"])

	err = db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + renamed.Name()},
		{"to", db.Name() + "." + original.Name()},
	}).Err()
	require.ErrorContains(t, err, "NamespaceExists")
	require.Equal(t, indexes, list(bson.M{"name": "cosine"}))

	if setup.IsSQLite(t) || setup.IsPostgreSQL(t) || setup.IsMySQL(t) {
		require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
			{"renameCollection", db.Name() + "." + renamed.Name()},
			{"to", db.Name() + "." + original.Name()},
			{"dropTarget", true},
		}).Err())
		indexes = list(bson.M{"name": "cosine"})
		require.Len(t, indexes, 1)
		require.Equal(t, created.Indexes[1].ID, indexes[0]["id"])
		rows, err = search()
		require.NoError(t, err)
		require.Len(t, rows, 2)
		return
	}

	require.NoError(t, renamed.Drop(ctx))
	rows, err = search()
	require.NoError(t, err)
	require.Equal(t, []bson.M{{"_id": "recreated", "score": float64(1)}}, rows)

}

func TestAggregateVectorSearchIndexedPrefilter(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsSQLStore(t) && !setup.IsHANA(t) {
		t.Skip("vector candidate pushdown requires SQLite, PostgreSQL, MySQL, HANA DocStore, or shared SQL storage")
	}
	ctx, coll := setup.Setup(t)
	date := primitive.DateTime(-1234)
	var tenant any = "public"
	if setup.IsSQLStore(t) {
		tenant = primitive.Symbol("public")
	}
	priority, err := primitive.ParseDecimal128("7.0")
	require.NoError(t, err)
	_, err = coll.InsertMany(ctx, []any{
		bson.M{"_id": "blocked", "tenant": "private", "published": "2026-01-01", "access": bson.M{"tenant": "private"}, "embedding": bson.A{1, 0}},
		bson.M{"_id": "array-tenant", "active": false, "tenant": bson.A{"public", "shared"}, "access": bson.A{bson.M{"tenant": "public"}}, "embedding": bson.A{2, 1}},
		bson.M{"_id": "scalar-tenant", "active": true, "priority": priority, "published": bson.A{date, primitive.DateTime(1234)}, "tenant": tenant, "access": bson.M{"tenant": "public"}, "embedding": bson.A{1, 1}},
		bson.M{"_id": "invalid-vector", "tenant": "public", "access": bson.M{"tenant": "public"}, "embedding": bson.A{1}},
		bson.M{"_id": "missing-access", "embedding": bson.A{1, 0}},
		bson.M{"_id": "denied-access", "access": bson.A{bson.M{"tenant": "private"}}, "embedding": bson.A{1, 0}},
	})
	require.NoError(t, err)
	// DocStore filters the encoded document without a secondary index.
	if !setup.IsHANA(t) {
		_, err = coll.Indexes().CreateMany(ctx, []mongo.IndexModel{
			{Keys: bson.D{{"tenant", 1}}},
			{Keys: bson.D{{"active", 1}}},
			{Keys: bson.D{{"priority", 1}}},
			{Keys: bson.D{{"published", 1}}},
			{Keys: bson.D{{"access.tenant", 1}}},
		})
		require.NoError(t, err)
	}
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
		{"createSearchIndexes", coll.Name()},
		{"indexes", bson.A{bson.M{
			"name": "embedding_by_tenant", "type": "vectorSearch",
			"definition": bson.M{"fields": bson.A{
				bson.M{"type": "vector", "path": "embedding", "numDimensions": 2, "similarity": "cosine"},
				bson.M{"type": "filter", "path": "tenant"},
				bson.M{"type": "filter", "path": "_id"},
				bson.M{"type": "filter", "path": "active"},
				bson.M{"type": "filter", "path": "priority"},
				bson.M{"type": "filter", "path": "published"},
				bson.M{"type": "filter", "path": "limits.history.value"},
				bson.M{"type": "filter", "path": "access.tenant"},
			}},
		}}},
	}).Err())

	source := coll.Database().Collection("vector_union_source")
	_, err = source.InsertOne(ctx, bson.M{"_id": "source"})
	require.NoError(t, err)

	search := func(collection *mongo.Collection, index string, filter bson.M) []bson.M {
		t.Helper()
		spec := bson.M{"path": "embedding", "queryVector": bson.A{1, 0}, "filter": filter, "exact": true, "limit": 1}
		if index != "" {
			spec["index"] = index
		}
		pipeline := mongo.Pipeline{
			{{"$vectorSearch", spec}},
			{{"$project", bson.M{"score": bson.M{"$meta": "vectorSearchScore"}}}},
		}
		if collection != coll {
			pipeline = mongo.Pipeline{{{"$unionWith", bson.M{"coll": coll.Name(), "pipeline": pipeline}}}}
		}
		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var hits []bson.M
		require.NoError(t, cursor.All(ctx, &hits))
		return hits
	}
	for _, field := range []string{"tenant", "access.tenant"} {
		for _, predicate := range []any{
			"public",
			bson.M{"$eq": "public"},
			bson.M{"$in": bson.A{"public", "other"}},
			bson.M{"$regex": "^pub"},
		} {
			filter := bson.M{field: predicate}
			hits := search(coll, "embedding_by_tenant", filter)
			require.Equal(t, search(coll, "", filter), hits)
			require.Len(t, hits, 1)
			require.Equal(t, "array-tenant", hits[0]["_id"])

			union := search(source, "embedding_by_tenant", filter)
			require.Equal(t, []bson.M{{"_id": "source"}, hits[0]}, union)
			require.Equal(t, search(source, "", filter), union)
		}
	}
	for _, filter := range []bson.M{
		{"$and": bson.A{bson.M{"tenant": "public"}, bson.M{"$and": bson.A{bson.M{"access.tenant": bson.M{"$eq": "public"}}}}}},
		{"$and": bson.A{bson.M{"tenant": "public"}, bson.M{"tenant": bson.M{"$ne": "private"}}}},
	} {
		hits := search(coll, "embedding_by_tenant", filter)
		require.Equal(t, search(coll, "", filter), hits)
		require.Len(t, hits, 1)
		require.Equal(t, "array-tenant", hits[0]["_id"])
		require.Equal(t, search(source, "", filter), search(source, "embedding_by_tenant", filter))
	}

	// The strongest tenant match fails the second predicate. A filter
	// applied after the vector limit would incorrectly return no document.
	active := bson.M{"$and": bson.A{bson.M{"tenant": "public"}, bson.M{"active": true}}}
	hits := search(coll, "embedding_by_tenant", active)
	require.Len(t, hits, 1)
	require.Equal(t, hits, search(coll, "", active))
	require.Equal(t, "scalar-tenant", hits[0]["_id"])
	require.Equal(t, []bson.M{{"_id": "source"}, hits[0]}, search(source, "embedding_by_tenant", active))

	if setup.IsMySQL(t) || setup.IsSQLStore(t) || setup.IsHANA(t) {
		numeric := bson.M{"$and": bson.A{bson.M{"tenant": "public"}, bson.M{"priority": int32(7)}}}
		hits := search(coll, "embedding_by_tenant", numeric)
		require.Equal(t, search(coll, "", numeric), hits)
		require.Len(t, hits, 1)
		require.Equal(t, "scalar-tenant", hits[0]["_id"])
	}

	if setup.IsSQLStore(t) || setup.IsHANA(t) || setup.IsMySQL(t) {
		candidates := func(index string, filter bson.M) int64 {
			t.Helper()
			spec := bson.M{
				"path": "embedding", "queryVector": bson.A{1, 0}, "filter": filter,
				"exact": true, "limit": 1,
			}
			if index != "" {
				spec["index"] = index
			}
			var result struct {
				Stages []struct {
					Candidates int64 `bson:"nCandidatesRead"`
					Returned   int64 `bson:"nReturned"`
				}
			}
			err := coll.Database().RunCommand(ctx, bson.D{
				{"explain", bson.D{
					{"aggregate", coll.Name()}, {"pipeline", mongo.Pipeline{{{"$vectorSearch", spec}}}}, {"cursor", bson.D{}},
				}},
				{"verbosity", "executionStats"},
			}).Decode(&result)
			require.NoError(t, err)
			require.Len(t, result.Stages, 1)
			require.EqualValues(t, 1, result.Stages[0].Returned)
			return result.Stages[0].Candidates
		}
		if setup.IsHANA(t) {
			// DocStore retains unresolved paths and arrays. Only the explicit
			// private scalar can be excluded before BSON evaluation.
			for _, field := range []string{"tenant", "access.tenant"} {
				filter := bson.M{field: "public"}
				require.EqualValues(t, 6, candidates("", filter))
				require.EqualValues(t, 5, candidates("embedding_by_tenant", filter))
			}
			return
		}
		if setup.IsMySQL(t) {
			require.EqualValues(t, 4, candidates("embedding_by_tenant", bson.M{"access.tenant": "public"}))
			for _, v := range []any{int32(7), int64(7), float64(7), priority} {
				filter := bson.M{"priority": v}
				require.EqualValues(t, 1, candidates("embedding_by_tenant", filter))
				require.Equal(t, search(coll, "", filter), search(coll, "embedding_by_tenant", filter))
			}
		}
		priority := bson.M{"priority": bson.M{"$in": bson.A{int64(7), float64(8.5)}}}
		require.EqualValues(t, 6, candidates("", priority))
		require.EqualValues(t, 1, candidates("embedding_by_tenant", priority))
		require.Equal(t, search(coll, "", priority), search(coll, "embedding_by_tenant", priority))

		for _, predicate := range []any{date, bson.M{"$eq": date}, bson.M{"$in": bson.A{date, "draft"}}} {
			filter := bson.M{"published": predicate}
			require.EqualValues(t, 6, candidates("", filter))
			require.EqualValues(t, 1, candidates("embedding_by_tenant", filter))
			hits := search(coll, "embedding_by_tenant", filter)
			require.Equal(t, search(coll, "", filter), hits)
			require.Equal(t, "scalar-tenant", hits[0]["_id"])
			require.Equal(t, search(source, "", filter), search(source, "embedding_by_tenant", filter))
		}

		for _, predicate := range []bson.M{
			{"$gt": date},
			{"$gte": date},
			{"$lt": primitive.DateTime(0)},
			{"$lte": date},
			// Each bound is satisfied by a different member of the array.
			{"$gte": primitive.DateTime(1000), "$lte": primitive.DateTime(-1000)},
		} {
			filter := bson.M{"published": predicate}
			require.EqualValues(t, 6, candidates("", filter))
			require.EqualValues(t, 1, candidates("embedding_by_tenant", filter))
			hits := search(coll, "embedding_by_tenant", filter)
			require.Equal(t, search(coll, "", filter), hits)
			require.Equal(t, "scalar-tenant", hits[0]["_id"])
			require.Equal(t, search(source, "", filter), search(source, "embedding_by_tenant", filter))
		}

		ids := bson.M{"_id": bson.M{"$in": bson.A{"scalar-tenant", "array-tenant"}}}
		require.EqualValues(t, 6, candidates("", ids))
		require.EqualValues(t, 2, candidates("embedding_by_tenant", ids))
		require.Equal(t, search(coll, "", ids), search(coll, "embedding_by_tenant", ids))

		require.EqualValues(t, 6, candidates("", active))
		require.EqualValues(t, 1, candidates("embedding_by_tenant", active))
		residual := bson.M{"$and": bson.A{
			bson.M{"tenant": "public"},
			bson.M{"$and": bson.A{bson.M{"tenant": bson.M{"$ne": "private"}}}},
		}}
		require.EqualValues(t, 6, candidates("", residual))
		require.EqualValues(t, 3, candidates("embedding_by_tenant", residual))

		objectID := primitive.NewObjectID()
		_, err := coll.InsertOne(ctx, bson.M{"_id": objectID, "embedding": bson.A{1, 0}})
		require.NoError(t, err)
		mixedIDs := bson.M{"_id": bson.M{"$in": bson.A{"scalar-tenant", objectID}}}
		require.EqualValues(t, 7, candidates("", mixedIDs))
		require.EqualValues(t, 2, candidates("embedding_by_tenant", mixedIDs))
		require.Equal(t, []bson.M{{"_id": objectID, "score": float64(1)}}, search(coll, "embedding_by_tenant", mixedIDs))

		numericID := bson.M{"_id": bson.M{"$in": bson.A{"scalar-tenant", int32(7)}}}
		if setup.IsMySQL(t) {
			require.EqualValues(t, 1, candidates("embedding_by_tenant", numericID))
		} else {
			require.EqualValues(t, 7, candidates("embedding_by_tenant", numericID))
		}

		const boundary = int64(9007199254740992)
		decimal, err := primitive.ParseDecimal128("9007199254740992.1")
		require.NoError(t, err)
		_, err = coll.InsertMany(ctx, []any{
			bson.M{"_id": "rounded", "priority": float64(boundary), "embedding": bson.A{1, 0}},
			bson.M{"_id": "fraction", "priority": decimal, "embedding": bson.A{1, 1}},
			bson.M{"_id": "large-integer", "priority": bson.A{boundary, boundary + 1}, "embedding": bson.A{0, 1}},
		})
		require.NoError(t, err)
		for _, filter := range []bson.M{
			{"priority": bson.M{"$gt": boundary}},
			{"priority": bson.M{"$gt": boundary, "$lte": decimal}},
		} {
			require.EqualValues(t, 10, candidates("", filter))
			require.EqualValues(t, 3, candidates("embedding_by_tenant", filter))
			hits := search(coll, "embedding_by_tenant", filter)
			require.Equal(t, search(coll, "", filter), hits)
			require.Equal(t, "fraction", hits[0]["_id"])
			require.Equal(t, search(source, "", filter), search(source, "embedding_by_tenant", filter))
		}

		if setup.IsMySQL(t) {
			_, err = coll.InsertMany(ctx, []any{
				bson.M{"_id": "prefix", "limits": bson.M{"history": bson.A{bson.M{"value": int32(1)}, bson.M{"value": int32(9)}}}, "embedding": bson.A{1, 0}},
				bson.M{"_id": "leaf", "limits": bson.M{"history": bson.M{"value": bson.A{date, primitive.DateTime(1234)}}}, "embedding": bson.A{1, 1}},
				bson.M{"_id": "excluded", "limits": bson.M{"history": bson.M{"value": int32(5)}}, "embedding": bson.A{1, 0}},
				bson.M{"_id": "negative", "published": date, "priority": int64(-2), "access": bson.M{"tenant": int32(12)}, "embedding": bson.A{1, 0}},
				bson.M{"_id": "positive", "published": primitive.DateTime(1234), "priority": int32(2), "access": bson.M{"tenant": date}, "embedding": bson.A{1, 1}},
			})
			require.NoError(t, err)
			for _, tc := range []struct {
				filter bson.M
				id     string
				count  int
			}{
				{bson.M{"published": bson.M{"$lt": primitive.DateTime(0)}}, "negative", 2},
				{bson.M{"priority": bson.M{"$lte": -1.5}}, "negative", 2},
				{bson.M{"access.tenant": bson.M{"$gte": 11.5, "$lt": int64(13)}}, "negative", 3},
				{bson.M{"access.tenant": bson.M{"$lte": date}}, "positive", 3},
				{bson.M{"limits.history.value": bson.M{"$gt": int32(8), "$lt": int32(2)}}, "prefix", 2},
				{bson.M{"limits.history.value": bson.M{"$gt": primitive.DateTime(1000), "$lt": primitive.DateTime(-1000)}}, "leaf", 2},
				{bson.M{"access.tenant": int64(12)}, "negative", 3},
				{bson.M{"access.tenant": bson.M{"$in": bson.A{date}}}, "positive", 3},
			} {
				require.EqualValues(t, tc.count, candidates("embedding_by_tenant", tc.filter), "%v", tc.filter)
				hits := search(coll, "embedding_by_tenant", tc.filter)
				require.Equal(t, search(coll, "", tc.filter), hits)
				require.Equal(t, tc.id, hits[0]["_id"])
				require.Equal(t, search(source, "", tc.filter), search(source, "embedding_by_tenant", tc.filter))
			}
		}

	}
}

func TestAggregateVectorSearchHNSW(t *testing.T) {
	t.Parallel()
	native := setup.IsPostgreSQL(t)
	if native && os.Getenv("TEST_POSTGRESQL_VECTOR") == "" {
		t.Skip("set TEST_POSTGRESQL_VECTOR when pgvector is enabled in the test database template")
	}
	if !native && !setup.IsSQLite(t) {
		t.Skip("requires PostgreSQL with pgvector or SQLite")
	}
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": "nearest", "embedding": bson.A{1, 0}, "tenant": "mine", "active": true},
		bson.M{"_id": "inactive", "embedding": bson.A{2, 0}, "tenant": "mine", "active": false},
		bson.M{"_id": "larger", "embedding": primitive.Binary{Subtype: 9, Data: []byte{0x27, 0, 0, 0, 0x40, 0x40, 0, 0, 0, 0}}},
		bson.M{"_id": "float64-only", "embedding": bson.A{1e100, 0}, "tenant": bson.A{"mine", "other"}, "active": true},
	})
	require.NoError(t, err)
	definition := func(metric string) bson.M {
		return bson.M{"fields": bson.A{bson.M{
			"type": "vector", "path": "embedding", "numDimensions": 2,
			"similarity": metric, "indexingMethod": "hnsw",
		}, bson.M{"type": "filter", "path": "tenant"}, bson.M{"type": "filter", "path": "active"}}}
	}
	create := coll.Database().RunCommand(ctx, bson.D{
		{"createSearchIndexes", coll.Name()},
		{"indexes", bson.A{bson.M{"name": "ann", "type": "vectorSearch", "definition": definition("dotProduct")}}},
	})
	if !native {
		require.ErrorContains(t, create.Err(), "HNSW indexes require PostgreSQL with pgvector")
		return
	}
	require.NoError(t, create.Err())
	find := func(exact bool, filter bson.M) (string, error) {
		spec := bson.M{"index": "ann", "path": "embedding", "queryVector": bson.A{1, 0}, "limit": 1}
		if filter != nil {
			spec["filter"] = filter
		}
		if exact {
			spec["exact"] = true
		} else {
			spec["numCandidates"] = 1
		}
		cursor, err := coll.Aggregate(ctx, mongo.Pipeline{
			{{"$vectorSearch", spec}},
		})
		if err != nil {
			return "", err
		}
		var hits []bson.M
		if err := cursor.All(ctx, &hits); err != nil {
			return "", err
		}
		require.Len(t, hits, 1)
		return hits[0]["_id"].(string), nil
	}
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	got, err := find(false, nil)
	require.NoError(t, err)
	require.Equal(t, "larger", got)

	// The larger indexed vector belongs to another tenant, and the float64-only
	// vector wins an exact search. A one-candidate HNSW search must keep scanning
	// after rejecting the first indexed vector.
	tenant := bson.M{"tenant": "mine"}
	got, err = find(false, tenant)
	require.NoError(t, err)
	require.Equal(t, "inactive", got)

	activeTenant := bson.M{"$and": bson.A{tenant, bson.M{"active": true}}}
	got, err = find(false, activeTenant)
	require.NoError(t, err)
	require.Equal(t, "nearest", got)
	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	samples, err := coll.Database().Collection("system.profile").Find(ctx, bson.M{"command.aggregate": coll.Name()}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, samples.All(ctx, &rows))
	require.Len(t, rows, 3)
	for i, row := range rows {
		require.EqualValues(t, 1, row["nreturned"])
		require.EqualValues(t, i+1, row["docsExamined"])
	}
	got, err = find(true, activeTenant)
	require.NoError(t, err)
	require.Equal(t, "float64-only", got)

	wide, err := coll.Aggregate(ctx, mongo.Pipeline{
		{{"$vectorSearch", bson.M{"index": "ann", "path": "embedding", "queryVector": bson.A{1e100, 0},
			"limit": 1, "numCandidates": 1, "filter": tenant}}},
	})
	require.NoError(t, err)
	var wideHits []bson.M
	require.NoError(t, wide.All(ctx, &wideHits))
	require.Len(t, wideHits, 1)
	require.Equal(t, "float64-only", wideHits[0]["_id"])

	unionSource := coll.Database().Collection("ann_union_source")
	_, err = unionSource.InsertOne(ctx, bson.M{"_id": "source"})
	require.NoError(t, err)
	for _, tc := range []struct {
		filter bson.M
		want   string
	}{
		{nil, "larger"},
		{tenant, "inactive"},
		{activeTenant, "nearest"},
	} {
		spec := bson.M{"index": "ann", "path": "embedding", "queryVector": bson.A{1, 0}, "limit": 1, "numCandidates": 2}
		if tc.filter != nil {
			spec["filter"] = tc.filter
		}
		cursor, err := unionSource.Aggregate(ctx, mongo.Pipeline{
			{{"$unionWith", bson.M{"coll": coll.Name(), "pipeline": mongo.Pipeline{{{"$vectorSearch", spec}}}}}},
		})
		require.NoError(t, err)
		var union []bson.M
		require.NoError(t, cursor.All(ctx, &union))
		require.Len(t, union, 2)
		require.Equal(t, "source", union[0]["_id"])
		require.Equal(t, tc.want, union[1]["_id"])
	}

	got, err = find(true, nil)
	require.NoError(t, err)
	require.Equal(t, "float64-only", got)

	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
		{"updateSearchIndex", coll.Name()}, {"name", "ann"}, {"definition", definition("euclidean")},
	}).Err())
	got, err = find(false, nil)
	require.NoError(t, err)
	require.Equal(t, "nearest", got)
	db := coll.Database()
	renamed := db.Collection(coll.Name() + "_renamed")
	_, err = renamed.InsertOne(ctx, bson.D{{"_id", "replaced"}, {"embedding", bson.A{1, 0}}})
	require.NoError(t, err)
	require.NoError(t, db.Client().Database("admin").RunCommand(ctx, bson.D{
		{"renameCollection", db.Name() + "." + coll.Name()},
		{"to", db.Name() + "." + renamed.Name()},
		{"dropTarget", true},
	}).Err())
	coll = renamed
	got, err = find(false, activeTenant)
	require.NoError(t, err)
	require.Equal(t, "nearest", got)

	require.NoError(t, coll.Database().RunCommand(ctx, bson.D{
		{"dropSearchIndex", coll.Name()}, {"name", "ann"},
	}).Err())
	_, err = find(false, nil)
	require.ErrorContains(t, err, "Search index does not exist")
}

func TestVectorLocaleCollation(t *testing.T) {
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "label": "Other", "embedding": bson.A{1, 0}},
		bson.M{"_id": 2, "label": "École", "embedding": bson.A{0, 1}},
		bson.M{"_id": 3, "label": "ECOLE", "embedding": bson.A{-1, 0}},
	})
	require.NoError(t, err)
	loc := &options.Collation{Locale: "en", Strength: 1}
	opts := options.Aggregate().SetCollation(loc).SetBatchSize(1)
	run := func(stages ...bson.M) []bson.M {
		t.Helper()
		cur, err := c.Aggregate(ctx, stages, opts)
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cur.All(ctx, &docs))
		return docs
	}
	create := func(name, method string) {
		t.Helper()
		vector := bson.M{"type": "vector", "path": "embedding", "numDimensions": 2, "similarity": "cosine"}
		if method != "" {
			vector["indexingMethod"] = method
		}
		def := bson.M{"fields": bson.A{vector, bson.M{"type": "filter", "path": "label"}}}
		require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createSearchIndexes", c.Name()}, {"indexes", bson.A{bson.M{"name": name, "type": "vectorSearch", "definition": def}}}}).Err())
	}
	create("labels", "")
	spec := bson.M{"path": "embedding", "queryVector": bson.A{1, 0}, "limit": 2, "exact": true, "index": "labels", "filter": bson.M{"label": "ecole"}}
	search := bson.M{"$vectorSearch": spec}
	project := bson.M{"$project": bson.M{"label": 1, "similarity": bson.M{"$meta": "vectorSearchScore"}}}
	expected := []bson.M{{"_id": int32(2), "label": "École", "similarity": 0.5}, {"_id": int32(3), "label": "ECOLE", "similarity": 0.0}}
	require.Equal(t, expected, run(search, project))
	union := bson.M{"$unionWith": bson.M{"coll": c.Name(), "pipeline": bson.A{search, project}}}
	require.Equal(t, expected, run(bson.M{"$match": bson.M{"_id": 99}}, union))
	eq := bson.M{"$eq": bson.A{"$label", "ecole"}}
	for _, norm := range []string{"none", "minMaxScaler"} {
		score := bson.M{"$score": bson.M{"score": bson.M{"$cond": bson.A{eq, 1, 0}}, "normalization": norm, "scoreDetails": true}}
		docs := run(score, bson.M{"$project": bson.M{"s": bson.M{"$meta": "score"}, "details": bson.M{"$meta": "scoreDetails"}}}, bson.M{"$sort": bson.M{"_id": 1}})
		require.Len(t, docs, 3)
		for i, want := range []float64{0, 1, 1} {
			require.Equal(t, want, docs[i]["s"])
			require.Equal(t, want, docs[i]["details"].(bson.M)["rawScore"])
		}
	}
	docs := run(bson.M{"$redact": bson.M{"$cond": bson.A{eq, "$$KEEP", "$$PRUNE"}}}, bson.M{"$sample": bson.M{"size": 3}})
	require.Len(t, docs, 2)
	var reply bson.M
	inline := bson.A{bson.M{"$documents": bson.A{bson.M{"label": "École"}, bson.M{"label": "other"}}}, bson.M{"$match": bson.M{"label": "ecole"}}}
	require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"aggregate", 1}, {"pipeline", inline}, {"cursor", bson.M{}}, {"collation", bson.M{"locale": "en", "strength": 1}}}).Decode(&reply))
	require.Len(t, reply["cursor"].(bson.M)["firstBatch"], 1)
	spec["filter"] = bson.M{"label": bson.M{"$eq": "ecole", "$type": "string"}}
	require.Equal(t, expected, run(search, project))
	spec["filter"] = bson.M{"label": bson.M{"$unsupported": "string"}}
	_, err = c.Aggregate(ctx, []bson.M{search}, opts)
	var failure mongo.CommandError
	require.ErrorAs(t, err, &failure)
	require.EqualValues(t, 238, failure.Code)
	if setup.IsPostgreSQL(t) && os.Getenv("TEST_POSTGRESQL_VECTOR") != "" {
		create("ann", "hnsw")
		delete(spec, "exact")
		spec["index"] = "ann"
		spec["numCandidates"] = 1
		spec["limit"] = 1
		spec["filter"] = bson.M{"label": "ecole"}
		require.Equal(t, expected[:1], run(search, project))
	}
}

func TestAggregateVectorSimilarityOperands(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("2.5")
	require.NoError(t, err)
	run := func(name string, arg any, empty bool) ([]bson.M, error) {
		id := 1
		if empty {
			id = 2
		}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{
			bson.D{{"$match", bson.M{"_id": id}}},
			bson.D{{"$project", bson.M{"_id": 0, "v": bson.M{name: arg}}}},
		})
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	long := bson.A{}
	for range 4097 {
		long = append(long, true)
	}
	for _, tc := range []struct {
		name      string
		arg, want any
	}{
		{"$similarityCosine", bson.A{bson.A{true, false}, bson.A{false, true}}, 0.0},
		{"$similarityEuclidean", bson.A{bson.A{decimal, false}, bson.A{true, 0}}, 1.5},
		{"$similarityDotProduct", bson.A{long, long}, 4097.0},
		{"$similarityDotProduct", bson.M{"vectors": bson.A{bson.A{true}, bson.A{decimal}}, "score": true}, 1.75},
		{"$similarityCosine", bson.A{bson.A{}, bson.A{}}, 0.0},
		{"$similarityCosine", bson.A{1, nil}, nil},
	} {
		rows, err := run(tc.name, tc.arg, false)
		require.NoError(t, err)
		require.Equal(t, []bson.M{{"v": tc.want}}, rows)
	}
	for _, tc := range []struct {
		arg     any
		code    int32
		runtime bool
	}{
		{bson.A{1, bson.A{1}}, 10413200, true},
		{bson.A{bson.A{"bad"}, bson.A{1, 2}}, 10413202, true},
		{bson.A{bson.A{nil}, bson.A{1}}, 10413203, true},
		{bson.A{bson.A{1}, bson.A{"bad"}}, 10413204, true},
		{bson.A{nil, bson.M{"$divide": bson.A{1, 0}}}, 2, true},
		{bson.M{"vectors": 1}, 10413205, false},
		{bson.M{"score": 1}, 10413206, false},
		{bson.M{"other": 1}, 10413207, false},
		{1, 10413208, false},
		{bson.A{bson.A{1}}, 10413209, false},
	} {
		for _, empty := range []bool{false, true} {
			_, err := run("$similarityDotProduct", tc.arg, empty)
			if empty && tc.runtime {
				require.NoError(t, err)
				continue
			}
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, tc.code, ce.Code)
		}
	}
}

func TestAggregateMariaDBVectorIndex(t *testing.T) {
	t.Parallel()
	if !setup.IsMySQL(t) {
		t.Skip("requires MySQL backend")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	_, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": "blocked", "v": bson.M{"data": bson.A{1, 0}}, "tenant": "other"},
		bson.M{"_id": "near", "v": bson.M{"data": bson.A{1, 1}}, "tenant": "mine"},
		bson.M{"_id": "far", "v": bson.M{"data": bson.A{0, 1}}, "tenant": "mine"},
		bson.M{"_id": "invalid", "v": bson.M{"data": bson.A{0}}},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)
	definition := func(metric string) bson.M {
		return bson.M{"fields": bson.A{bson.M{"type": "vector", "path": "v.data", "numDimensions": 2, "similarity": metric, "indexingMethod": "hnsw"}, bson.M{"type": "filter", "path": "tenant"}}}
	}
	create := func(name, metric string) error {
		return db.RunCommand(ctx, bson.D{{"createSearchIndexes", coll.Name()}, {"indexes", bson.A{bson.M{"type": "vectorSearch", "name": name, "definition": definition(metric)}}}}).Err()
	}
	require.ErrorContains(t, create("unsupported", "dotProduct"), "HNSW indexes require")
	err = create("ann", "euclidean")
	if err != nil && os.Getenv("TEST_MARIADB_VECTOR") == "" {
		require.ErrorContains(t, err, "HNSW indexes require")
		return
	}
	require.NoError(t, err)
	search := func(name string, filtered bool) []bson.M {
		t.Helper()
		spec := bson.M{"index": name, "path": "v.data", "queryVector": bson.A{1, 0}, "limit": 1, "numCandidates": 1}
		if filtered {
			spec["filter"] = bson.M{"tenant": "mine"}
		}
		cur, err := coll.Aggregate(ctx, mongo.Pipeline{{{"$vectorSearch", spec}}})
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cur.All(ctx, &docs))
		return docs
	}
	check := func(name string, filtered bool, id string) {
		t.Helper()
		docs := search(name, filtered)
		require.Len(t, docs, 1)
		require.Equal(t, id, docs[0]["_id"])
	}
	check("ann", false, "blocked")
	check("ann", true, "near")
	indexID := func(status string) string {
		t.Helper()
		cur, err := coll.Aggregate(ctx, mongo.Pipeline{{{"$listSearchIndexes", bson.M{"name": "ann"}}}})
		require.NoError(t, err)
		var records []bson.M
		require.NoError(t, cur.All(ctx, &records))
		require.Len(t, records, 1)
		require.Equal(t, status, records[0]["status"])
		require.Equal(t, status == "READY", records[0]["queryable"])
		return records[0]["id"].(string)
	}
	original := indexID("READY")
	setup.InterruptMariaDBVectorCapture(t, ctx, db.Name(), coll.Name(), original)
	require.Equal(t, original, indexID("FAILED"))
	_, err = coll.InsertOne(ctx, bson.M{"_id": "missed", "tenant": "mine", "v": bson.M{"data": bson.A{1, 0}}})
	require.NoError(t, err)
	_, err = coll.Aggregate(ctx, mongo.Pipeline{{{"$vectorSearch", bson.M{"index": "ann", "path": "v.data", "queryVector": bson.A{1, 0}, "limit": 1, "numCandidates": 1}}}})
	require.ErrorContains(t, err, "updateSearchIndex")
	exact, err := coll.Aggregate(ctx, mongo.Pipeline{{{"$vectorSearch", bson.M{"index": "ann", "path": "v.data", "queryVector": bson.A{1, 0}, "limit": 1, "exact": true, "filter": bson.M{"tenant": "mine"}}}}})
	require.NoError(t, err)
	var fallback []bson.M
	require.NoError(t, exact.All(ctx, &fallback))
	require.Len(t, fallback, 1)
	require.Equal(t, "missed", fallback[0]["_id"])
	require.NoError(t, db.RunCommand(ctx, bson.D{{"updateSearchIndex", coll.Name()}, {"name", "ann"}, {"definition", definition("euclidean")}}).Err())
	require.Equal(t, original, indexID("READY"))
	check("ann", true, "missed")
	_, err = coll.DeleteOne(ctx, bson.M{"_id": "missed"})
	require.NoError(t, err)
	check("ann", true, "near")
	require.NoError(t, create("angle", "cosine"))
	_, err = coll.InsertOne(ctx, bson.M{"_id": "binary", "tenant": "mine", "v": bson.M{"data": primitive.Binary{Subtype: 9, Data: []byte{0x27, 0, 0, 0, 0x40, 0x40, 0, 0, 0, 0}}}})
	require.NoError(t, err)
	check("angle", true, "binary")
	check("ann", true, "near")
	_, err = coll.UpdateOne(ctx, bson.M{"_id": "binary"}, bson.M{"$set": bson.M{"v.data": bson.A{1, 0}}})
	require.NoError(t, err)
	check("ann", true, "binary")
	_, err = coll.DeleteOne(ctx, bson.M{"_id": "binary"})
	require.NoError(t, err)
	check("ann", true, "near")
	_, err = coll.UpdateOne(ctx, bson.M{"_id": "near"}, bson.M{"$unset": bson.M{"v": 1}})
	require.NoError(t, err)
	check("angle", true, "far")
	require.NoError(t, db.RunCommand(ctx, bson.D{{"updateSearchIndex", coll.Name()}, {"name", "ann"}, {"definition", definition("cosine")}}).Err())
	check("ann", true, "far")
	require.NoError(t, db.RunCommand(ctx, bson.D{{"dropSearchIndex", coll.Name()}, {"name", "angle"}}).Err())
	check("ann", true, "far")
	require.NoError(t, coll.Drop(ctx))
}
