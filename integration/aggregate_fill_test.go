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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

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

}

func TestAggregateFillValueOnlyValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}})
	require.NoError(t, err)

	strict := true
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		require.GreaterOrEqual(t, len(build.VersionArray), 2)
		strict = build.VersionArray[0] > 8 || build.VersionArray[0] == 8 && build.VersionArray[1] >= 1
	}

	decimal, err := primitive.ParseDecimal128("-1.4")
	require.NoError(t, err)
	tie, err := primitive.ParseDecimal128("-1.5")
	require.NoError(t, err)
	manyKeys := make(bson.D, 33)
	for i := range manyKeys {
		manyKeys[i] = bson.E{Key: fmt.Sprintf("key%d", i), Value: 1}
	}

	for _, tc := range []struct {
		name     string
		option   bson.E
		rejected bool
		code     int32
	}{
		{"UnknownNestedPartitionOperator", bson.E{Key: "partitionBy", Value: bson.M{"key": bson.M{"$unknown": 1}}}, true, 0},
		{"MalformedPartitionOperator", bson.E{Key: "partitionBy", Value: bson.M{"$divide": bson.A{1}}}, true, 0},
		{"NonPathPartitionString", bson.E{Key: "partitionBy", Value: "tenant"}, true, 0},
		{"UndefinedPartitionVariable", bson.E{Key: "partitionBy", Value: "$$unknown"}, true, 0},
		{"UnusedFailingPartition", bson.E{Key: "partitionBy", Value: bson.M{"$divide": bson.A{1, 0}}}, false, 0},
		{"InvalidSortDirection", bson.E{Key: "sortBy", Value: bson.M{"_id": 0}}, true, 15975},
		{"InvalidSortPath", bson.E{Key: "sortBy", Value: bson.M{"a..b": 1}}, true, 15998},
		{"DuplicateSortPath", bson.E{Key: "sortBy", Value: bson.D{{"_id", 1}, {"_id", -1}}}, true, 7472500},
		{"InvalidSortValue", bson.E{Key: "sortBy", Value: bson.M{"_id": "ascending"}}, true, 15974},
		{"InvalidMetadataOperator", bson.E{Key: "sortBy", Value: bson.M{"score": bson.M{"$unknown": 1}}}, true, 17312},
		{"InvalidMetadataName", bson.E{Key: "sortBy", Value: bson.M{"score": bson.M{"$meta": "unknown"}}}, true, 31138},
		{"UnusedMetadata", bson.E{Key: "sortBy", Value: bson.M{"score": bson.M{"$meta": "textScore"}}}, false, 0},
		{"FractionalDirection", bson.E{Key: "sortBy", Value: bson.M{"_id": 1.5}}, false, 0},
		{"DecimalDirection", bson.E{Key: "sortBy", Value: bson.M{"_id": decimal}}, false, 0},
		{"DecimalTie", bson.E{Key: "sortBy", Value: bson.M{"_id": tie}}, true, 15975},
		{"MoreThan32UnusedSortKeys", bson.E{Key: "sortBy", Value: manyKeys}, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{tc.option, {Key: "output", Value: bson.M{"note": bson.M{"value": "fallback"}}}}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$sort": bson.M{"_id": -1}},
				bson.M{"$fill": spec},
			})
			if strict && tc.rejected {
				require.Error(t, err)
				if tc.code != 0 {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
				}
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{
				{"_id": int32(2), "note": "fallback"},
				{"_id": int32(1), "note": "fallback"},
			}, rows)
		})
	}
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

func TestAggregateFillDottedPaths(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": bson.M{"b": 1, "q": 2}, "k": "z", "note": "Z"},
		bson.M{"_id": 2, "a": bson.A{bson.M{"b": 5}, 6, nil, bson.A{bson.M{"q": 3}}}, "k": "a", "note": "A"},
		bson.M{"_id": 3, "a": 4, "k": "a"}, bson.M{"_id": 4, "k": "z"}, bson.M{"_id": 5, "a": bson.A{}, "k": "z"},
	})
	require.NoError(t, err)
	run := func(output bson.D, p any) ([]bson.M, error) {
		spec := bson.M{"sortBy": bson.D{{"_id", 1}}, "output": output}
		if p != nil {
			spec["partitionBy"] = p
		}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$sort", bson.D{{"_id", 1}}}}, bson.D{{"$fill", spec}}})
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	value := bson.M{"value": 9}
	locf := bson.M{"method": "locf"}
	for _, tc := range []struct {
		name     string
		output   bson.D
		fallback any
	}{
		{"Value", bson.D{{"a.b", value}}, int32(9)},
		{"Carry", bson.D{{"a.b", locf}}, bson.A{int32(5)}},
		{"Mixed", bson.D{{"a", value}, {"a.b", locf}}, bson.A{int32(5)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := run(tc.output, nil)
			require.NoError(t, err)
			require.Len(t, rows, 5)
			member := bson.M{"b": bson.A{int32(5)}}
			require.Equal(t, bson.M{"b": int32(1), "q": int32(2)}, rows[0]["a"])
			require.Equal(t, bson.A{member, member, member, bson.A{bson.M{"q": int32(3), "b": bson.A{int32(5)}}}}, rows[1]["a"])
			for _, i := range []int{2, 3} {
				require.Equal(t, bson.M{"b": tc.fallback}, rows[i]["a"])
			}
			require.Equal(t, bson.A{}, rows[4]["a"])
		})
	}
	rows, err := run(bson.D{{"note", locf}}, "$k")
	require.NoError(t, err)
	require.Len(t, rows, 5)
	for i, id := range []int32{2, 3, 1, 4, 5} {
		require.Equal(t, id, rows[i]["_id"])
	}
	require.Equal(t, "A", rows[1]["note"])
	require.Equal(t, "Z", rows[3]["note"])
	for _, tc := range []struct {
		name   string
		output bson.D
		p      any
		code   int32
	}{
		{"ValueConflict", bson.D{{"a", value}, {"a.b", value}}, nil, 40176},
		{"MethodConflict", bson.D{{"a.b", locf}, {"a", locf}}, nil, 6307900},
		{"ArrayPartition", bson.D{{"note", locf}}, "$a", 14},
		{"LinearArray", bson.D{{"a.b", bson.M{"method": "linear"}}}, nil, 14},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := run(tc.output, tc.p)
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, tc.code, ce.Code)
		})
	}
}
