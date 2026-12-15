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
