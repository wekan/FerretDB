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

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateFill(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "a3", "tenant": "a", "seq": 40, "reading": 10, "note": "new"},
		bson.M{"_id": "a1", "tenant": "a", "seq": 10, "reading": 4, "note": "old"},
		bson.M{"_id": "a2", "tenant": "a", "seq": 20, "reading": nil, "note": nil},
		bson.M{"_id": "b1", "tenant": "b", "seq": 10, "note": nil},
		bson.M{"_id": "b2", "tenant": "b", "seq": 20, "reading": 90, "note": "other"},
		bson.M{"_id": "b3", "tenant": "b", "seq": 40},
	})
	require.NoError(t, err)

	pipeline := func(spec bson.M) []bson.M {
		return []bson.M{{"$fill": spec}, {"$sort": bson.M{"_id": 1}}}
	}
	output := bson.M{
		"reading":        bson.M{"method": "linear"},
		"note":           bson.M{"method": "locf"},
		"metadata.owner": bson.M{"value": "$tenant"},
		"carriedNote":    bson.M{"value": "$note"},
	}
	for name, partition := range map[string]bson.M{
		"expression": {"partitionBy": "$tenant"},
		"fields":     {"partitionByFields": bson.A{"tenant"}},
	} {
		t.Run(name, func(t *testing.T) {
			partition["sortBy"] = bson.M{"seq": 1}
			partition["output"] = output
			cursor, err := collection.Aggregate(ctx, pipeline(partition))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 6)
			require.Equal(t, float64(6), rows[1]["reading"], "interpolation uses distances between sort values")
			require.Equal(t, "old", rows[1]["note"])
			require.Equal(t, "old", rows[1]["carriedNote"])
			require.Equal(t, bson.M{"owner": "a"}, rows[1]["metadata"])
			require.Contains(t, rows[3], "note")
			require.Nil(t, rows[3]["note"], "a new partition cannot carry the previous partition's value")
			require.Nil(t, rows[3]["reading"])
			require.Nil(t, rows[5]["reading"], "linear fill leaves gaps beyond the last observation null")
			require.Equal(t, "other", rows[5]["note"])
		})
	}

	t.Run("value uses the original document", func(t *testing.T) {
		spec := bson.D{{"output", bson.D{
			{"note", bson.M{"value": "fallback"}},
			{"copy", bson.M{"value": "$note"}},
		}}}
		cursor, err := collection.Aggregate(ctx, []bson.M{{"$fill": spec}, {"$sort": bson.M{"_id": 1}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 6)
		require.Equal(t, "old", rows[0]["note"])
		require.Equal(t, "fallback", rows[1]["note"])
		require.Contains(t, rows[1], "copy")
		require.Nil(t, rows[1]["copy"])
		require.NotContains(t, rows[5], "copy")
	})

	t.Run("value-only output keeps input order", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, []bson.M{
			{"$sort": bson.M{"_id": -1}},
			{"$fill": bson.M{
				"sortBy":      bson.M{"_id": 1},
				"partitionBy": bson.M{"$divide": bson.A{1, 0}},
				"output":      bson.M{"note": bson.M{"value": "fallback"}},
			}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 6)
		require.Equal(t, "b3", rows[0]["_id"])
		require.Equal(t, "fallback", rows[0]["note"])
		require.Equal(t, "a1", rows[5]["_id"])
	})

	t.Run("locf without an explicit sort", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, pipeline(bson.M{"output": bson.M{"note": bson.M{"method": "locf"}}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 6)
	})

	t.Run("invalid specification", func(t *testing.T) {
		for _, spec := range []bson.M{
			{"output": bson.M{}},
			{"sortBy": bson.M{"seq": 0}, "output": bson.M{"note": bson.M{"method": "locf"}}},
			{"output": bson.M{"note": bson.M{"value": "x", "method": "linear"}}},
			{"partitionBy": "$tenant", "partitionByFields": bson.A{"tenant"}, "output": bson.M{}},
			{"sortBy": bson.M{"seq": 1}, "output": bson.M{"reading": bson.M{"method": "linear"}}},
		} {
			_, err := collection.Aggregate(ctx, pipeline(spec))
			require.Error(t, err, "%v", spec)
		}
	})
	t.Run("unused partition syntax", func(t *testing.T) {
		if setup.IsMongoDB(t) {
			t.Skip("MongoDB 8.0.29 skips parsing unused partition expressions")
		}
		for _, spec := range []bson.M{
			{"partitionBy": bson.M{"key": bson.M{"$unknown": 1}}, "output": bson.M{"note": bson.M{"value": "fallback"}}},
			{"partitionBy": bson.M{"$divide": bson.A{1}}, "output": bson.M{"note": bson.M{"value": "fallback"}}},
			{"partitionBy": "tenant", "output": bson.M{"note": bson.M{"value": "fallback"}}},
		} {
			_, err := collection.Aggregate(ctx, pipeline(spec))
			require.Error(t, err, "%v", spec)
		}
	})
}

func TestAggregateFillPartitionKeys(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "note": "missing"},
		bson.M{"_id": 2, "tenant": bson.M{"region": nil}, "note": "null"},
		bson.M{"_id": 3},
		bson.M{"_id": 4, "tenant": bson.M{"region": nil}},
		bson.M{"_id": 5, "tenant": bson.A{bson.M{"region": "east"}}, "note": "east"},
		bson.M{"_id": 6, "tenant": bson.A{bson.M{"region": "west"}}},
	})
	require.NoError(t, err)

	for name, spec := range map[string]bson.M{
		"fields":     {"partitionByFields": bson.A{"tenant.region"}},
		"expression": {"partitionBy": bson.M{"region": "$tenant.region"}},
	} {
		t.Run(name, func(t *testing.T) {
			spec["sortBy"] = bson.M{"_id": 1}
			spec["output"] = bson.M{"note": bson.M{"method": "locf"}}
			cursor, err := collection.Aggregate(ctx, []bson.M{{"$fill": spec}, {"$sort": bson.M{"_id": 1}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 6)
			require.Equal(t, "missing", rows[2]["note"])
			require.Equal(t, "null", rows[3]["note"])
			require.Contains(t, rows[5], "note")
			require.Nil(t, rows[5]["note"])
		})
	}
}
