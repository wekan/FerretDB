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
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateSetWindowFields covers the $setWindowFields aggregation stage and its
// window operators added on top of FerretDB v1: $rank, $denseRank, $documentNumber,
// $shift, and the window accumulators $sum, $avg, $min, $max, $count, $push, $first,
// $last, $stdDevPop and $stdDevSamp.
func TestAggregateSetWindowFields(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	// Two partitions (category a and b). qty is unique within each partition so that
	// document-order-sensitive operators are deterministic.
	docs := []any{
		bson.D{{"_id", "a1"}, {"category", "a"}, {"qty", int32(10)}},
		bson.D{{"_id", "a2"}, {"category", "a"}, {"qty", int32(20)}},
		bson.D{{"_id", "a3"}, {"category", "a"}, {"qty", int32(30)}},
		bson.D{{"_id", "b1"}, {"category", "b"}, {"qty", int32(5)}},
		bson.D{{"_id", "b2"}, {"category", "b"}, {"qty", int32(15)}},
	}

	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)

	// resultMap runs the pipeline and returns a map of _id -> value of the given field.
	resultMap := func(t *testing.T, pipeline bson.A, field string) map[string]any {
		t.Helper()

		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)

		defer cursor.Close(ctx)

		var res []bson.D
		require.NoError(t, cursor.All(ctx, &res))

		out := make(map[string]any, len(res))

		for _, doc := range res {
			m := doc.Map()

			id, ok := m["_id"].(string)
			require.True(t, ok, "unexpected _id type in %v", doc)

			out[id] = m[field]
		}

		return out
	}

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		t.Run("SumUnboundedPartition", func(t *testing.T) {
			t.Parallel()

			// Default window covers the whole partition.
			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"total", bson.D{{"$sum", "$qty"}}}}},
			}}}}

			got := resultMap(t, pipeline, "total")
			assert.Equal(t, map[string]any{
				"a1": int32(60), "a2": int32(60), "a3": int32(60),
				"b1": int32(20), "b2": int32(20),
			}, got)
		})

		t.Run("AvgUnboundedPartition", func(t *testing.T) {
			t.Parallel()

			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"a", bson.D{{"$avg", "$qty"}}}}},
			}}}}

			got := resultMap(t, pipeline, "a")
			assert.Equal(t, map[string]any{
				"a1": 20.0, "a2": 20.0, "a3": 20.0,
				"b1": 10.0, "b2": 10.0,
			}, got)
		})

		t.Run("RunningSum", func(t *testing.T) {
			t.Parallel()

			// unbounded..current window yields a cumulative sum within the partition.
			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"running", bson.D{
					{"$sum", "$qty"},
					{"window", bson.D{{"documents", bson.A{"unbounded", "current"}}}},
				}}}},
			}}}}

			got := resultMap(t, pipeline, "running")
			assert.Equal(t, map[string]any{
				"a1": int32(10), "a2": int32(30), "a3": int32(60),
				"b1": int32(5), "b2": int32(20),
			}, got)
		})

		t.Run("MovingSumBounded", func(t *testing.T) {
			t.Parallel()

			// window [-1, 0] sums the current and previous document.
			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"moving", bson.D{
					{"$sum", "$qty"},
					{"window", bson.D{{"documents", bson.A{int32(-1), int32(0)}}}},
				}}}},
			}}}}

			got := resultMap(t, pipeline, "moving")
			assert.Equal(t, map[string]any{
				"a1": int32(10), "a2": int32(30), "a3": int32(50),
				"b1": int32(5), "b2": int32(20),
			}, got)
		})

		t.Run("Rank", func(t *testing.T) {
			t.Parallel()

			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"r", bson.D{{"$rank", bson.D{}}}}}},
			}}}}

			got := resultMap(t, pipeline, "r")
			assert.Equal(t, map[string]any{
				"a1": int32(1), "a2": int32(2), "a3": int32(3),
				"b1": int32(1), "b2": int32(2),
			}, got)
		})

		t.Run("DocumentNumber", func(t *testing.T) {
			t.Parallel()

			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"n", bson.D{{"$documentNumber", bson.D{}}}}}},
			}}}}

			got := resultMap(t, pipeline, "n")
			assert.Equal(t, map[string]any{
				"a1": int32(1), "a2": int32(2), "a3": int32(3),
				"b1": int32(1), "b2": int32(2),
			}, got)
		})

		t.Run("ShiftWithDefault", func(t *testing.T) {
			t.Parallel()

			// Previous document's qty, default -1 when out of range.
			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"prev", bson.D{{"$shift", bson.D{
					{"output", "$qty"},
					{"by", int32(-1)},
					{"default", int32(-1)},
				}}}}}},
			}}}}

			got := resultMap(t, pipeline, "prev")
			assert.Equal(t, map[string]any{
				"a1": int32(-1), "a2": int32(10), "a3": int32(20),
				"b1": int32(-1), "b2": int32(5),
			}, got)
		})

		t.Run("ShiftNoDefault", func(t *testing.T) {
			t.Parallel()

			// Next document's qty, null when out of range.
			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{{"next", bson.D{{"$shift", bson.D{
					{"output", "$qty"},
					{"by", int32(1)},
				}}}}}},
			}}}}

			got := resultMap(t, pipeline, "next")
			assert.Equal(t, map[string]any{
				"a1": int32(20), "a2": int32(30), "a3": nil,
				"b1": int32(15), "b2": nil,
			}, got)
		})

		t.Run("MinMaxPush", func(t *testing.T) {
			t.Parallel()

			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$category"},
				{"sortBy", bson.D{{"qty", int32(1)}}},
				{"output", bson.D{
					{"lo", bson.D{{"$min", "$qty"}}},
					{"hi", bson.D{{"$max", "$qty"}}},
					{"all", bson.D{{"$push", "$qty"}}},
				}},
			}}}}

			gotMin := resultMap(t, pipeline, "lo")
			assert.Equal(t, map[string]any{
				"a1": int32(10), "a2": int32(10), "a3": int32(10),
				"b1": int32(5), "b2": int32(5),
			}, gotMin)

			gotMax := resultMap(t, pipeline, "hi")
			assert.Equal(t, map[string]any{
				"a1": int32(30), "a2": int32(30), "a3": int32(30),
				"b1": int32(15), "b2": int32(15),
			}, gotMax)

			gotPush := resultMap(t, pipeline, "all")
			assert.Equal(t, bson.A{int32(10), int32(20), int32(30)}, gotPush["a1"])
			assert.Equal(t, bson.A{int32(5), int32(15)}, gotPush["b1"])
		})

		t.Run("DenseRankWithTies", func(t *testing.T) {
			t.Parallel()

			ctxT, coll := setup.Setup(t)

			tieDocs := []any{
				bson.D{{"_id", "t1"}, {"g", "x"}, {"score", int32(10)}},
				bson.D{{"_id", "t2"}, {"g", "x"}, {"score", int32(10)}},
				bson.D{{"_id", "t3"}, {"g", "x"}, {"score", int32(20)}},
			}
			_, err := coll.InsertMany(ctxT, tieDocs)
			require.NoError(t, err)

			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"partitionBy", "$g"},
				{"sortBy", bson.D{{"score", int32(1)}}},
				{"output", bson.D{
					{"rank", bson.D{{"$rank", bson.D{}}}},
					{"dense", bson.D{{"$denseRank", bson.D{}}}},
				}},
			}}}}

			cursor, err := coll.Aggregate(ctxT, pipeline)
			require.NoError(t, err)

			defer cursor.Close(ctxT)

			var res []bson.D
			require.NoError(t, cursor.All(ctxT, &res))

			rank := make(map[string]any)
			dense := make(map[string]any)

			for _, d := range res {
				m := d.Map()
				id := m["_id"].(string)
				rank[id] = m["rank"]
				dense[id] = m["dense"]
			}

			// Tied documents share rank 1; the next rank skips to 3 for $rank but is 2
			// for $denseRank.
			assert.Equal(t, map[string]any{"t1": int32(1), "t2": int32(1), "t3": int32(3)}, rank)
			assert.Equal(t, map[string]any{"t1": int32(1), "t2": int32(1), "t3": int32(2)}, dense)
		})
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			swf any // value of the $setWindowFields stage
		}{
			"RankWithoutSortBy": {
				swf: bson.D{
					{"partitionBy", "$category"},
					{"output", bson.D{{"r", bson.D{{"$rank", bson.D{}}}}}},
				},
			},
			"ShiftWithoutSortBy": {
				swf: bson.D{
					{"partitionBy", "$category"},
					{"output", bson.D{{"s", bson.D{{"$shift", bson.D{
						{"output", "$qty"}, {"by", int32(1)},
					}}}}}},
				},
			},
			"UnknownWindowOperator": {
				swf: bson.D{
					{"sortBy", bson.D{{"qty", int32(1)}}},
					{"output", bson.D{{"x", bson.D{{"$notARealOp", "$qty"}}}}},
				},
			},
			"OutputNotDocument": {
				swf: bson.D{
					{"sortBy", bson.D{{"qty", int32(1)}}},
					{"output", "notADocument"},
				},
			},
			"OutputFieldNotDocument": {
				swf: bson.D{
					{"sortBy", bson.D{{"qty", int32(1)}}},
					{"output", bson.D{{"x", "notADocument"}}},
				},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{bson.D{{"$setWindowFields", tc.swf}}}

				cursor, err := collection.Aggregate(ctx, pipeline)
				if err == nil {
					err = cursor.All(ctx, &[]bson.D{})
					cursor.Close(ctx)
				}

				require.Error(t, err)
			})
		}
	})
}

func TestAggregateArraySelectionAccumulators(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimalCount, err := primitive.ParseDecimal128("2.00")
	require.NoError(t, err)
	_, err = collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "limit": 2, "value": int32(7)},
		bson.M{"_id": 1, "limit": 2},
		bson.M{"_id": 2, "limit": 2, "value": int32(3)},
		bson.M{"_id": 3, "limit": 2, "value": int32(9)},
		bson.M{"_id": 4, "limit": 1, "value": nil},
		bson.M{"_id": 5, "limit": 1, "value": int32(5)},
	})
	require.NoError(t, err)

	selectN := func(name string, n any) bson.M {
		return bson.M{name: bson.M{"input": "$value", "n": n}}
	}
	sort := bson.D{{"$sort", bson.D{{"_id", 1}}}}
	run := func(pipeline bson.A) []bson.M {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	groups := run(bson.A{sort, bson.M{"$group": bson.M{
		"_id": bson.M{"count": "$limit"}, "first": selectN("$firstN", "$count"),
		"last": selectN("$lastN", "$count"), "min": selectN("$minN", "$count"), "max": selectN("$maxN", "$count"),
	}}, bson.M{"$sort": bson.M{"_id.count": 1}}})
	require.Equal(t, []bson.M{
		{"_id": bson.M{"count": int32(1)}, "first": bson.A{nil}, "last": bson.A{int32(5)}, "min": bson.A{int32(5)}, "max": bson.A{int32(5)}},
		{"_id": bson.M{"count": int32(2)}, "first": bson.A{int32(7), nil}, "last": bson.A{int32(3), int32(9)},
			"min": bson.A{int32(3), int32(7)}, "max": bson.A{int32(9), int32(7)}},
	}, groups)
	buckets := run(bson.A{sort, bson.M{"$bucket": bson.M{
		"groupBy": "$limit", "boundaries": bson.A{1, 2, 3}, "output": bson.M{"last": selectN("$lastN", 1)},
	}}, sort})
	require.Equal(t, []bson.M{
		{"_id": int32(1), "last": bson.A{int32(5)}},
		{"_id": int32(2), "last": bson.A{int32(9)}},
	}, buckets)
	auto := run(bson.A{sort, bson.M{"$bucketAuto": bson.M{
		"groupBy": "$_id", "buckets": 1, "output": bson.M{"max": selectN("$maxN", decimalCount)},
	}}})
	require.Len(t, auto, 1)
	require.Equal(t, bson.A{int32(9), int32(7)}, auto[0]["max"])

	window := func(name string, n any, bounds bson.A) bson.M {
		spec := selectN(name, n)
		spec["window"] = bson.M{"documents": bounds}
		return spec
	}
	rows := run(bson.A{bson.M{"$setWindowFields": bson.M{
		"partitionBy": "$limit", "sortBy": bson.M{"_id": 1},
		"output": bson.D{
			{"value", window("$firstN", 1, bson.A{"unbounded", "current"})},
			{"last", window("$lastN", 2, bson.A{-2, "current"})},
			{"min", window("$minN", decimalCount, bson.A{-2, "current"})},
			{"max", window("$maxN", 2, bson.A{1, 1})},
			{"allMax", selectN("$maxN", 2)},
		},
	}}, sort})
	require.Len(t, rows, 6)
	require.Equal(t, bson.A{int32(7)}, rows[3]["value"])
	require.Equal(t, bson.A{int32(3), int32(9)}, rows[3]["last"])
	require.Equal(t, bson.A{int32(3), int32(9)}, rows[3]["min"])
	require.Equal(t, bson.A{int32(3)}, rows[1]["max"])
	require.Equal(t, bson.A{}, rows[3]["max"])
	require.Equal(t, bson.A{}, rows[4]["min"])
	for _, row := range rows[:4] {
		require.Equal(t, bson.A{int32(9), int32(7)}, row["allMax"])
	}

	for _, invalid := range []bson.M{
		{"$group": bson.M{"_id": "$limit", "result": selectN("$maxN", "$value")}},
		{"$group": bson.M{"_id": nil, "result": selectN("$firstN", 0)}},
		{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{"result": selectN("$maxN", "$limit")}}},
		{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{"result": selectN("$lastN", 1.5)}}},
	} {
		cursor, err := collection.Aggregate(ctx, bson.A{invalid})
		if err == nil {
			err = cursor.All(ctx, &[]bson.M{})
		}
		require.Error(t, err, "%v", invalid)
	}
}

func TestAggregateSetWindowFieldsRange(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	start := time.Date(2024, 1, 31, 0, 0, 0, 0, time.UTC)
	const large = int64(9007199254740992)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": 1.0, "large": large, "date": start, "payload": 2},
		bson.M{"_id": 1, "x": 1.0, "large": large + 1, "date": start, "payload": 5},
		bson.M{"_id": 2, "x": 1.5, "large": large + 2, "date": start.AddDate(0, 0, 29), "payload": 7},
		bson.M{"_id": 3, "x": 3.0, "large": large + 3, "date": start.AddDate(0, 0, 30), "payload": 11},
	})
	require.NoError(t, err)
	run := func(sort bson.D, output bson.M) ([]bson.M, error) {
		t.Helper()
		stage := bson.M{"output": output}
		if sort != nil {
			stage["sortBy"] = sort
		}
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}},
		})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	frame := func(op string, input any, lower, upper any, unit string) bson.M {
		spec := bson.M{"range": bson.A{lower, upper}}
		if unit != "" {
			spec["unit"] = unit
		}
		return bson.M{op: input, "window": spec}
	}
	rows, err := run(bson.D{{"x", 1}}, bson.M{
		"peers":   frame("$sum", "$payload", 0, 0, ""),
		"current": frame("$sum", "$payload", "current", "current", ""),
		"near":    frame("$sum", "$payload", -0.5, 0.5, ""),
		"prefix":  frame("$sum", "$payload", "unbounded", "current", ""),
		"max":     frame("$maxN", bson.M{"input": "$payload", "n": 2}, 0, 0.5, ""),
		"empty":   frame("$count", bson.M{}, 1, 1.25, ""),
	})
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for i, row := range rows {
		require.EqualValues(t, []int{7, 7, 7, 11}[i], row["peers"])
		require.EqualValues(t, []int{2, 5, 7, 11}[i], row["current"])
		require.EqualValues(t, []int{14, 14, 14, 11}[i], row["near"])
		require.EqualValues(t, []int{2, 7, 14, 25}[i], row["prefix"])
		require.Zero(t, row["empty"])
	}
	require.Equal(t, bson.A{int32(7), int32(5)}, rows[0]["max"])
	require.Equal(t, bson.A{int32(7)}, rows[2]["max"])

	rows, err = run(bson.D{{"large", 1}}, bson.M{"prev": frame("$sum", "$payload", -1, 0, "")})
	require.NoError(t, err)
	for i, row := range rows {
		require.EqualValues(t, []int{2, 7, 12, 18}[i], row["prev"])
	}

	rows, err = run(bson.D{{"date", 1}}, bson.M{
		"month": frame("$sum", "$payload", 0, 1, "month"),
		"day":   frame("$sum", "$payload", -1, 0, "day"),
	})
	require.NoError(t, err)
	for i, row := range rows {
		require.EqualValues(t, []int{14, 14, 18, 11}[i], row["month"])
		require.EqualValues(t, []int{7, 7, 7, 18}[i], row["day"])
	}

	for _, sort := range []bson.D{nil, {{"x", -1}}, {{"x", 1}, {"_id", 1}}, {{"date", 1}}} {
		_, err = run(sort, bson.M{"value": frame("$sum", "$payload", 0, 1, "")})
		require.Error(t, err, "%v", sort)
	}
	for _, spec := range []bson.M{
		frame("$sum", "$payload", 1, 0, ""),
		frame("$sum", "$payload", 0.5, 1, "day"),
		frame("$sum", "$payload", 0, 1, "fortnight"),
		{"$sum": "$payload", "window": bson.M{"range": bson.A{0, 1}, "documents": bson.A{0, 1}}},
	} {
		_, err = run(bson.D{{"date", 1}}, bson.M{"value": spec})
		require.Error(t, err, "%v", spec)
	}
	_, err = collection.InsertOne(ctx, bson.M{"_id": 4, "x": nil, "payload": 13})
	require.NoError(t, err)
	_, err = run(bson.D{{"x", 1}}, bson.M{"value": frame("$sum", "$payload", -1, 1, "")})
	require.Error(t, err)

}

func TestAggregateSetWindowFieldsFill(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "station": "A", "t": -1, "date": base.Add(-time.Hour)},
		bson.M{"_id": 1, "station": "A", "t": 0, "date": base, "v": 20},
		bson.M{"_id": 2, "station": "A", "t": 2, "date": base.Add(2 * time.Hour), "v": nil},
		bson.M{"_id": 3, "station": "A", "t": 10, "date": base.Add(10 * time.Hour), "v": 30},
		bson.M{"_id": 4, "station": "A", "t": 12, "date": base.Add(12 * time.Hour)},
		bson.M{"_id": 5, "station": "B", "t": 2, "date": base.Add(2 * time.Hour)},
		bson.M{"_id": 6, "station": "B", "t": 10, "date": base.Add(10 * time.Hour), "v": 100},
	})
	require.NoError(t, err)
	run := func(spec bson.M) ([]bson.M, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$setWindowFields": spec}, bson.M{"$sort": bson.M{"_id": 1}},
		})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	for _, sort := range []bson.M{{"t": 1}, {"date": -1}} {
		rows, err := run(bson.M{"partitionBy": "$station", "sortBy": sort, "output": bson.M{
			"linear":   bson.M{"$linearFill": "$v"},
			"carry":    bson.M{"$locf": "$v"},
			"computed": bson.M{"$linearFill": bson.M{"$multiply": bson.A{"$v", 2}}},
		}})
		require.NoError(t, err)
		require.Len(t, rows, 7)
		require.Nil(t, rows[0]["linear"])
		require.Nil(t, rows[4]["linear"])
		require.Nil(t, rows[5]["linear"])
		require.Equal(t, int32(20), rows[1]["linear"])
		require.Equal(t, float64(22), rows[2]["linear"])
		require.Equal(t, float64(44), rows[2]["computed"])
		require.Nil(t, rows[2]["v"])
		if sort["t"] != nil {
			require.Nil(t, rows[0]["carry"])
			require.Equal(t, int32(20), rows[2]["carry"])
			require.Equal(t, int32(30), rows[4]["carry"])
			require.Nil(t, rows[5]["carry"])
		} else {
			require.Equal(t, int32(20), rows[0]["carry"])
			require.Equal(t, int32(30), rows[2]["carry"])
			require.Nil(t, rows[4]["carry"])
			require.Equal(t, int32(100), rows[5]["carry"])
		}
	}

	rows, err := run(bson.M{"partitionBy": "$station", "output": bson.M{"carry": bson.M{"$locf": "$v"}}})
	require.NoError(t, err)
	require.Len(t, rows, 7)

	for _, spec := range []bson.M{
		{"output": bson.M{"x": bson.M{"$linearFill": "$v"}}},
		{"sortBy": bson.D{{"t", 1}, {"_id", 1}}, "output": bson.M{"x": bson.M{"$linearFill": "$v"}}},
		{"sortBy": bson.M{"t": 1}, "output": bson.M{"x": bson.M{"$linearFill": "$v"}}},
		{"sortBy": bson.M{"_id": 1}, "output": bson.M{"x": bson.M{"$linearFill": "$station"}}},
		{"sortBy": bson.M{"_id": 1}, "output": bson.M{"x": bson.M{"$linearFill": "$v", "window": bson.M{"documents": bson.A{0, 1}}}}},
		{"sortBy": bson.M{"_id": 1}, "output": bson.M{"x": bson.M{"$locf": "$v", "window": bson.M{"documents": bson.A{0, 1}}}}},
	} {
		_, err := run(spec)
		require.Error(t, err, "%v", spec)
	}
}

func TestAggregateSetWindowFieldsCalculus(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	const large = int64(9007199254740992)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": large, "date": start, "v": 2, "same": 0},
		bson.M{"_id": 1, "x": large + 2, "date": start.Add(2 * time.Hour), "v": 6, "same": 0},
		bson.M{"_id": 2, "x": large + 5, "date": start.Add(5 * time.Hour), "v": 12, "same": 0},
	})
	require.NoError(t, err)
	run := func(sort bson.D, output bson.M) ([]bson.M, error) {
		t.Helper()
		stage := bson.M{"output": output}
		if sort != nil {
			stage["sortBy"] = sort
		}
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}},
		})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	operator := func(name string, input any, unit string, window bson.M) bson.M {
		spec := bson.M{"input": input}
		if unit != "" {
			spec["unit"] = unit
		}
		result := bson.M{name: spec}
		if window != nil {
			result["window"] = window
		}
		return result
	}
	rolling := bson.M{"documents": bson.A{-1, "current"}}
	future := bson.M{"documents": bson.A{1, 1}}
	rows, err := run(bson.D{{"x", 1}}, bson.M{
		"slope": operator("$derivative", "$v", "", rolling),
		"area":  operator("$integral", "$v", "", rolling),
		"total": operator("$integral", "$v", "", nil),
		"empty": operator("$integral", "$v", "", future),
	})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Nil(t, rows[0]["slope"])
	require.EqualValues(t, 2, rows[1]["slope"])
	require.EqualValues(t, 2, rows[2]["slope"])
	require.EqualValues(t, 0, rows[0]["area"])
	require.EqualValues(t, 8, rows[1]["area"])
	require.EqualValues(t, 27, rows[2]["area"])
	require.Nil(t, rows[2]["empty"])
	for _, row := range rows {
		require.EqualValues(t, 35, row["total"])
	}

	rows, err = run(bson.D{{"date", 1}}, bson.M{
		"slope": operator("$derivative", "$v", "minute", bson.M{"range": bson.A{"unbounded", "current"}, "unit": "hour"}),
		"area":  operator("$integral", "$v", "hour", bson.M{"range": bson.A{-3, 0}, "unit": "hour"}),
	})
	require.NoError(t, err)
	require.Nil(t, rows[0]["slope"])
	require.InDelta(t, 1.0/30, rows[2]["slope"], 1e-14)
	require.EqualValues(t, 27, rows[2]["area"])

	rows, err = run(bson.D{{"x", -1}}, bson.M{"area": operator("$integral", "$v", "", nil)})
	require.NoError(t, err)
	require.EqualValues(t, -35, rows[0]["area"])
	rows, err = run(bson.D{{"same", 1}}, bson.M{"slope": operator("$derivative", "$v", "", rolling)})
	require.NoError(t, err)
	require.Nil(t, rows[2]["slope"])

	rows, err = run(bson.D{{"x", 1}}, bson.M{
		"empty": operator("$integral", "$missing", "", bson.M{"documents": bson.A{-9, -8}}),
	})
	require.NoError(t, err)
	for _, row := range rows {
		require.Nil(t, row["empty"])
	}

	for _, tc := range []struct {
		sort bson.D
		out  bson.M
	}{
		{nil, operator("$integral", "$v", "", nil)},
		{bson.D{{"x", 1}, {"_id", 1}}, operator("$integral", "$v", "", nil)},
		{bson.D{{"x", 1}}, operator("$derivative", "$v", "", nil)},
		{bson.D{{"x", 1}}, operator("$integral", "$v", "hour", nil)},
		{bson.D{{"date", 1}}, operator("$integral", "$v", "", nil)},
		{bson.D{{"date", 1}}, operator("$integral", "$v", "month", nil)},
		{bson.D{{"x", 1}}, operator("$integral", "$missing", "", nil)},
		{bson.D{{"x", 1}}, operator("$derivative", "$missing", "", rolling)},
	} {
		_, err := run(tc.sort, bson.M{"result": tc.out})
		require.Error(t, err, "%v %v", tc.sort, tc.out)
	}
}

func TestAggregateSetWindowFieldsMovingStatistics(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	const large = int64(1 << 42)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "part": "A", "x": nil, "y": 2},
		bson.M{"_id": 1, "part": "A", "x": large, "y": 1, "reading": 10},
		bson.M{"_id": 2, "part": "A", "x": large + 1, "y": 3, "reading": "ignored"},
		bson.M{"_id": 3, "part": "A", "x": large + 2, "y": 5, "reading": 22},
		bson.M{"_id": 4, "part": "A", "x": math.Inf(1), "y": 5},
		bson.M{"_id": 5, "part": "A", "x": math.Inf(-1), "y": 5},
		bson.M{"_id": 6, "part": "A", "x": math.NaN(), "y": 5},
		bson.M{"_id": 7, "part": "A", "x": large + 3, "y": 7, "reading": nil},
		bson.M{"_id": 8, "part": "A", "x": large + 4, "y": 9, "reading": 4},
		bson.M{"_id": 9, "part": "B", "x": 1, "y": nil, "reading": 100},
	})
	require.NoError(t, err)
	run := func(sort bson.D, output bson.M) ([]bson.M, error) {
		t.Helper()
		stage := bson.M{"output": output, "partitionBy": "$part"}
		if sort != nil {
			stage["sortBy"] = sort
		}
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}},
		})
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	ascending := bson.D{{"_id", 1}}
	rows, err := run(ascending, bson.M{
		"avgN":     bson.M{"$expMovingAvg": bson.M{"input": "$reading", "N": 3}},
		"avgAlpha": bson.M{"$expMovingAvg": bson.M{"input": bson.M{"$multiply": bson.A{"$y", 2}}, "alpha": 0.25}},
	})
	require.NoError(t, err)
	require.Len(t, rows, 10)
	require.Nil(t, rows[0]["avgN"])
	for i, want := range map[int]float64{1: 10, 2: 10, 3: 16, 7: 16, 8: 10, 9: 100} {
		require.InDelta(t, want, rows[i]["avgN"], 1e-14)
	}
	require.InDelta(t, 3.5, rows[1]["avgAlpha"], 1e-14)
	require.Nil(t, rows[9]["avgAlpha"])
	rows, err = run(ascending, bson.M{"avg": bson.M{"$expMovingAvg": bson.M{"input": "$reading", "alpha": 0.25}}})
	require.NoError(t, err)
	require.InDelta(t, 13, rows[3]["avg"], 1e-14)
	require.InDelta(t, 10.75, rows[8]["avg"], 1e-14)

	window := bson.M{"documents": bson.A{-1, "current"}}
	rows, err = run(ascending, bson.M{
		"pop":   bson.M{"$covariancePop": bson.A{"$x", "$y"}, "window": window},
		"samp":  bson.M{"$covarianceSamp": bson.A{"$x", bson.M{"$add": bson.A{"$y", 1}}}, "window": window},
		"range": bson.M{"$covariancePop": bson.A{"$x", "$y"}, "window": bson.M{"range": bson.A{-2, 0}}},
		"wide":  bson.M{"$covariancePop": bson.A{"$x", "$y"}, "window": bson.M{"documents": bson.A{-4, "current"}}},
	})
	require.NoError(t, err)
	require.Nil(t, rows[0]["pop"])
	require.EqualValues(t, 0, rows[1]["pop"])
	require.Nil(t, rows[1]["samp"])
	require.InDelta(t, 0.5, rows[2]["pop"], 1e-14)
	require.InDelta(t, 1, rows[2]["samp"], 1e-14)
	require.InDelta(t, 4.0/3, rows[3]["range"], 1e-14)
	require.EqualValues(t, 0, rows[4]["pop"])
	require.Nil(t, rows[4]["samp"])
	require.Nil(t, rows[5]["pop"])
	require.EqualValues(t, 0, rows[7]["pop"])
	require.True(t, math.IsInf(rows[4]["wide"].(float64), 1))
	require.True(t, math.IsNaN(rows[5]["wide"].(float64)))
	require.True(t, math.IsNaN(rows[7]["wide"].(float64)))
	require.InDelta(t, 0.5, rows[8]["pop"], 1e-14)
	require.Nil(t, rows[9]["samp"])

	rows, err = run(ascending, bson.M{
		"wrongLength": bson.M{"$covariancePop": bson.A{"$x"}},
		"scalar":      bson.M{"$covarianceSamp": "$x"},
	})
	require.NoError(t, err)
	for _, row := range rows {
		require.Nil(t, row["wrongLength"])
		require.Nil(t, row["scalar"])
	}

	for _, spec := range []bson.M{
		{"$expMovingAvg": bson.M{"input": "$reading", "N": 0}},
		{"$expMovingAvg": bson.M{"input": "$reading", "N": 2.5}},
		{"$expMovingAvg": bson.M{"input": "$reading", "alpha": 0}},
		{"$expMovingAvg": bson.M{"input": "$reading", "alpha": 1}},
		{"$expMovingAvg": bson.M{"input": "$reading", "N": 2, "alpha": 0.5}},
		{"$expMovingAvg": bson.M{"input": "$reading"}},
		{"$expMovingAvg": bson.M{"input": "$reading", "N": 2}, "window": window},
	} {
		_, err := run(ascending, bson.M{"invalid": spec})
		require.Error(t, err, "%v", spec)
	}
	_, err = run(nil, bson.M{"avg": bson.M{"$expMovingAvg": bson.M{"input": "$reading", "N": 2}}})
	require.Error(t, err)
}

func TestAggregateTopBottomAccumulators(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "limit": 2, "score": 10, "name": "z"},
		bson.M{"_id": 1, "limit": 2, "score": 10, "name": "a"},
		bson.M{"_id": 2, "limit": 2, "score": 1, "name": "b"},
		bson.M{"_id": 3, "limit": 2, "name": "c"},
		bson.M{"_id": 4, "limit": 1, "score": 20},
		bson.M{"_id": 5, "limit": 1, "score": 8, "name": "other"},
	})
	require.NoError(t, err)
	sort := bson.D{{"score", -1}, {"name", 1}}
	op := func(name string, output any, n any) bson.M {
		spec := bson.M{"sortBy": sort, "output": output}
		if n != nil {
			spec["n"] = n
		}
		return bson.M{name: spec}
	}
	run := func(pipeline bson.A) ([]bson.M, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	rows, err := run(bson.A{bson.M{"$group": bson.M{
		"_id": bson.M{"count": "$limit"}, "top": op("$top", "$name", nil), "bottom": op("$bottom", "$name", nil),
		"topN": op("$topN", "$name", "$count"), "bottomN": op("$bottomN", bson.A{"$name", "$score"}, "$count"),
	}}, bson.M{"$sort": bson.M{"_id.count": 1}}})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Nil(t, rows[0]["top"])
	require.Equal(t, "other", rows[0]["bottom"])
	require.Equal(t, bson.A{nil}, rows[0]["topN"])
	require.Equal(t, bson.A{bson.A{"other", int32(8)}}, rows[0]["bottomN"])
	require.Equal(t, "a", rows[1]["top"])
	require.Equal(t, "c", rows[1]["bottom"])
	require.Equal(t, bson.A{"a", "z"}, rows[1]["topN"])
	require.Equal(t, bson.A{bson.A{"b", int32(1)}, bson.A{"c", nil}}, rows[1]["bottomN"])

	rows, err = run(bson.A{bson.M{"$bucket": bson.M{
		"groupBy": "$limit", "boundaries": bson.A{1, 2, 3}, "output": bson.M{"top": op("$top", "$name", nil)},
	}}, bson.M{"$sort": bson.M{"_id": 1}}})
	require.NoError(t, err)
	require.Equal(t, []bson.M{{"_id": int32(1), "top": nil}, {"_id": int32(2), "top": "a"}}, rows)
	rows, err = run(bson.A{bson.M{"$bucketAuto": bson.M{
		"groupBy": "$_id", "buckets": 1, "output": bson.M{"bottom": op("$bottom", "$name", nil)},
	}}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "c", rows[0]["bottom"])

	top := op("$top", "$name", nil)
	top["window"] = bson.M{"documents": bson.A{-1, "current"}}
	bottom := op("$bottomN", "$name", 2)
	bottom["window"] = bson.M{"range": bson.A{-2, "current"}}
	empty := op("$bottom", "$name", nil)
	empty["window"] = bson.M{"documents": bson.A{1, 1}}
	rows, err = run(bson.A{bson.M{"$setWindowFields": bson.M{
		"partitionBy": "$limit", "sortBy": bson.M{"_id": 1}, "output": bson.M{"top": top, "bottom": bottom, "empty": empty},
	}}, bson.M{"$sort": bson.M{"_id": 1}}})
	require.NoError(t, err)
	require.Len(t, rows, 6)
	require.Equal(t, "z", rows[0]["top"])
	require.Equal(t, "a", rows[1]["top"])
	require.Equal(t, "b", rows[3]["top"])
	require.Equal(t, bson.A{"b", "c"}, rows[3]["bottom"])
	require.Nil(t, rows[3]["empty"])
	require.Equal(t, bson.A{nil, "other"}, rows[5]["bottom"])

	for _, invalid := range []bson.M{
		op("$topN", "$name", nil),
		op("$topN", "$name", -1),
		op("$bottom", "$name", 3),
		{"$top": bson.M{"output": "$name", "sortBy": bson.M{"score": 0}}},
		{"$bottom": bson.M{"sortBy": sort}},
	} {
		_, err := run(bson.A{bson.M{"$group": bson.M{"_id": nil, "bad": invalid}}})
		require.Error(t, err, "%v", invalid)
	}
	_, err = run(bson.A{bson.M{"$setWindowFields": bson.M{
		"sortBy": bson.M{"_id": 1}, "output": bson.M{"bad": op("$topN", "$name", "$limit")},
	}}})
	require.Error(t, err)
}

func TestAggregateTopBottomAccumulatorEmptySort(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 0}, bson.M{"_id": 1}})
	require.NoError(t, err)

	strict := true
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.M{"buildInfo": 1}).Decode(&build))
		require.GreaterOrEqual(t, len(build.VersionArray), 2)
		strict = build.VersionArray[0] > 8 || build.VersionArray[0] == 8 && build.VersionArray[1] >= 3
	}

	for _, operator := range []string{"$top", "$bottom", "$topN", "$bottomN"} {
		t.Run(operator, func(t *testing.T) {
			spec := bson.M{"output": "$_id", "sortBy": bson.D{}}
			var want any = int32(0)
			if operator == "$topN" || operator == "$bottomN" {
				spec["n"] = 2
				want = bson.A{int32(0), int32(1)}
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$sort": bson.M{"_id": 1}},
				bson.M{"$group": bson.M{"_id": nil, "chosen": bson.M{operator: spec}}},
			})
			if strict {
				var cmdErr mongo.CommandError
				require.ErrorAs(t, err, &cmdErr)
				require.Equal(t, int32(9657900), cmdErr.Code)
				require.Equal(t, "Location9657900", cmdErr.Name)
				require.Equal(t, "Value for 'sortBy' must be a non-empty object", cmdErr.Message)
				return
			}
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"_id": nil, "chosen": want}}, rows)
		})
	}

	t.Run("Window", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$setWindowFields": bson.M{
				"sortBy": bson.M{"_id": 1},
				"output": bson.M{"chosen": bson.M{"$top": bson.M{"output": "$_id", "sortBy": bson.D{}}}},
			}},
		})
		if strict {
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, int32(9657900), cmdErr.Code)
			return
		}
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 2)
	})
}

func TestAggregatePercentileMedian(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": 1, "values": bson.A{4, "skip", 8, nil, 1, 2}},
		bson.M{"_id": 1, "x": 2, "values": bson.A{nil, "skip"}},
		bson.M{"_id": 2, "x": 4, "values": 8},
		bson.M{"_id": 3, "x": 8},
		bson.M{"_id": 4, "x": "ignore"},
		bson.M{"_id": 5},
	})
	require.NoError(t, err)
	expr := func(name string, input, p any) bson.M {
		spec := bson.M{"input": input, "method": "approximate"}
		if p != nil {
			spec["p"] = p
		}
		return bson.M{name: spec}
	}
	run := func(pipeline bson.A) ([]bson.M, error) {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		if err != nil {
			return nil, err
		}
		defer cursor.Close(ctx)
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	ps := bson.A{1, 0, 0.5, 0.75, 0.26, 0.25, 0.5}
	sort := bson.M{"$sort": bson.M{"_id": 1}}
	rows, err := run(bson.A{
		bson.M{"$project": bson.M{"median": expr("$median", "$values", nil), "p": expr("$percentile", "$values", ps)}},
		sort,
	})
	require.NoError(t, err)
	require.Len(t, rows, 6)
	require.EqualValues(t, 2, rows[0]["median"])
	require.Equal(t, bson.A{float64(8), float64(1), float64(2), float64(4), float64(2), float64(1), float64(2)}, rows[0]["p"])
	require.Nil(t, rows[1]["median"])
	require.Equal(t, bson.A{nil, nil, nil, nil, nil, nil, nil}, rows[1]["p"])
	require.EqualValues(t, 8, rows[2]["median"])
	require.Equal(t, bson.A{float64(8), float64(8), float64(8), float64(8), float64(8), float64(8), float64(8)}, rows[2]["p"])
	require.Nil(t, rows[3]["median"])

	rows, err = run(bson.A{bson.M{"$group": bson.M{
		"_id": nil, "median": expr("$median", "$x", nil), "p": expr("$percentile", "$x", ps),
	}}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.EqualValues(t, 2, rows[0]["median"])
	require.Equal(t, bson.A{float64(8), float64(1), float64(2), float64(4), float64(2), float64(1), float64(2)}, rows[0]["p"])

	win := expr("$percentile", "$x", bson.A{0, 0.5, 1})
	win["window"] = bson.M{"documents": bson.A{-1, "current"}}
	med := expr("$median", "$x", nil)
	med["window"] = bson.M{"range": bson.A{-1, 0}}
	rows, err = run(bson.A{bson.M{"$setWindowFields": bson.M{
		"sortBy": bson.M{"_id": 1}, "output": bson.M{"p": win, "median": med},
	}}, sort})
	require.NoError(t, err)
	require.Equal(t, bson.A{float64(1), float64(1), float64(2)}, rows[1]["p"])
	require.EqualValues(t, 1, rows[1]["median"])
	require.EqualValues(t, 8, rows[4]["median"])
	require.Nil(t, rows[5]["median"])
	require.Equal(t, bson.A{nil, nil, nil}, rows[5]["p"])

	rows, err = run(bson.A{bson.M{"$match": bson.M{"_id": 0}}, bson.M{"$project": bson.M{
		"special": expr("$percentile", bson.A{math.Inf(-1), float64(3), math.NaN(), math.Inf(1)}, bson.A{0, 0.5, 1}),
	}}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, bson.A{math.Inf(-1), float64(3), math.Inf(1)}, rows[0]["special"])

	rows, err = run(bson.A{
		bson.M{"$match": bson.M{"_id": 0}},
		bson.M{"$project": bson.M{"numbers": bson.M{"$range": bson.A{0, 10000}}}},
		bson.M{"$unwind": "$numbers"},
		bson.M{"$group": bson.M{"_id": nil,
			"p": expr("$percentile", "$numbers", bson.A{0, 0.01, 0.5, 0.99, 1}),
		}},
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	large := rows[0]["p"].(bson.A)
	require.Len(t, large, 5)
	require.EqualValues(t, 0, large[0])
	require.InDelta(t, 99, large[1], 40)
	require.InDelta(t, 4999, large[2], 100)
	require.InDelta(t, 9899, large[3], 40)
	require.EqualValues(t, 9999, large[4])

	for _, invalid := range []bson.M{
		expr("$percentile", "$values", bson.A{}),
		expr("$percentile", "$values", bson.A{-0.1}),
		expr("$percentile", "$values", bson.A{1.1}),
		expr("$percentile", "$values", bson.A{"$x"}),
		expr("$percentile", "$values", 0.5),
		{"$median": bson.M{"input": "$values"}},
		{"$median": bson.M{"input": "$values", "method": "continuous"}},
	} {
		_, err := run(bson.A{bson.M{"$project": bson.M{"bad": invalid}}})
		require.Error(t, err, "%v", invalid)
	}
}

func TestAggregateWindowAddToSet(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"value", int32(5)}},
		bson.D{{"_id", int32(2)}, {"value", float64(5)}},
		bson.D{{"_id", int32(3)}, {"value", bson.A{float64(5)}}},
		bson.D{{"_id", int32(4)}},
		bson.D{{"_id", int32(5)}, {"value", nil}},
	})
	require.NoError(t, err)
	frame := bson.D{{"documents", bson.A{-1, "current"}}}
	pipeline := bson.A{
		bson.D{{"$setWindowFields", bson.D{
			{"sortBy", bson.D{{"_id", 1}}},
			{"output", bson.D{
				{"values", bson.D{{"$addToSet", "$value"}, {"window", frame}}},
				{"arrays", bson.D{{"$addToSet", bson.A{"$_id", "$value"}}, {"window", frame}}},
			}},
		}}},
		bson.D{{"$sort", bson.D{{"_id", 1}}}},
	}
	cursor, err := collection.Aggregate(ctx, pipeline)
	require.NoError(t, err)
	var rows []struct {
		Values bson.A
		Arrays bson.A
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 5)
	require.Equal(t, bson.A{int32(5)}, rows[0].Values)
	require.Len(t, rows[1].Values, 1)
	require.ElementsMatch(t, bson.A{float64(5), bson.A{float64(5)}}, rows[2].Values)
	require.Equal(t, bson.A{bson.A{float64(5)}}, rows[3].Values)
	require.Equal(t, bson.A{nil}, rows[4].Values)
	require.ElementsMatch(t, bson.A{bson.A{int32(4), nil}, bson.A{int32(5), nil}}, rows[4].Arrays)
}

func TestAggregateMergeObjects(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	first := bson.D{{"nested", bson.D{{"a", int32(1)}}}, {"keep", int32(7)}}
	last := bson.D{{"nested", bson.D{{"b", int32(2)}}}, {"value", nil}}
	merged := bson.D{{"nested", bson.D{{"b", int32(2)}}}, {"keep", int32(7)}, {"value", nil}}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"part", "a"}, {"patch", first}},
		bson.D{{"_id", int32(2)}, {"part", "a"}, {"patch", nil}},
		bson.D{{"_id", int32(3)}, {"part", "a"}, {"patch", last}},
		bson.D{{"_id", int32(4)}, {"part", "b"}},
	})
	require.NoError(t, err)
	run := func(t *testing.T, pipeline bson.A) []bson.D {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []bson.D
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	t.Run("Expression", func(t *testing.T) {
		rows := run(t, bson.A{
			bson.D{{"$match", bson.D{{"_id", 1}}}},
			bson.D{{"$project", bson.D{{"_id", 0},
				{"result", bson.D{{"$mergeObjects", bson.A{"$patch", "$missing", nil, last}}}},
				{"array", bson.D{{"$mergeObjects", bson.D{{"$literal", bson.A{first, last}}}}}},
			}}},
		})
		require.Equal(t, []bson.D{{{"result", merged}, {"array", merged}}}, rows)
	})
	t.Run("Group", func(t *testing.T) {
		rows := run(t, bson.A{
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
			bson.D{{"$group", bson.D{{"_id", "$part"}, {"result", bson.D{{"$mergeObjects", "$patch"}}}}}},
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
		})
		require.Equal(t, []bson.D{{{"_id", "a"}, {"result", merged}}, {{"_id", "b"}, {"result", bson.D{}}}}, rows)
	})
	t.Run("Window", func(t *testing.T) {
		if setup.IsMongoDB(t) {
			var build struct {
				VersionArray []int `bson:"versionArray"`
			}
			require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"buildInfo", 1}}).Decode(&build))
			if len(build.VersionArray) < 2 || build.VersionArray[0] < 8 ||
				build.VersionArray[0] == 8 && build.VersionArray[1] < 3 {
				t.Skip("$mergeObjects windows require MongoDB 8.3 or later")
			}
		}
		for _, frameType := range []string{"documents", "range"} {
			t.Run(frameType, func(t *testing.T) {
				rows := run(t, bson.A{
					bson.D{{"$setWindowFields", bson.D{
						{"partitionBy", "$part"}, {"sortBy", bson.D{{"_id", 1}}},
						{"output", bson.D{
							{"merged", bson.D{{"$mergeObjects", "$patch"}, {"window", bson.D{{frameType, bson.A{"unbounded", -1}}}}}},
							{"all", bson.D{{"$mergeObjects", "$patch"}}},
						}},
					}}},
					bson.D{{"$sort", bson.D{{"_id", 1}}}},
					bson.D{{"$project", bson.D{{"_id", 0}, {"merged", 1}, {"all", 1}}}},
				})
				for i, partial := range []bson.D{{}, first, first, {}} {
					full := merged
					if i == 3 {
						full = bson.D{}
					}
					require.ElementsMatch(t, bson.D{{"merged", partial}, {"all", full}}, rows[i])
				}
			})
		}
		t.Run("MovingLowerBound", func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"_id", 1}}},
					{"output", bson.D{{"result", bson.D{{"$mergeObjects", "$patch"}, {"window", bson.D{{"documents", bson.A{-1, "current"}}}}}}}},
				}}},
			})
			if err == nil {
				err = cursor.All(ctx, &[]bson.D{})
			}
			require.Error(t, err)
		})
	})
	t.Run("NonDocument", func(t *testing.T) {
		for _, operand := range []any{"$_id", bson.D{{"$literal", bson.A{first, int32(7)}}}} {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{"$mergeObjects", operand}}}}}},
			})
			if err == nil {
				err = cursor.All(ctx, &[]bson.D{})
			}
			require.Error(t, err)
		}
	})
}

func TestAggregateArrayAccumulators(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"buildInfo", 1}}).Decode(&build))
		if len(build.VersionArray) < 2 || build.VersionArray[0] < 8 ||
			build.VersionArray[0] == 8 && build.VersionArray[1] < 1 {
			t.Skip("$setUnion accumulation requires MongoDB 8.1 or later")
		}
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", int32(1)}, {"items", bson.A{int32(1), nil}}},
		bson.D{{"_id", int32(2)}, {"items", bson.A{int32(2), int32(1)}}},
		bson.D{{"_id", int32(3)}},
		bson.D{{"_id", int32(4)}, {"items", nil}},
		bson.D{{"_id", int32(5)}, {"items", "invalid"}},
	})
	require.NoError(t, err)
	for _, op := range []string{"$concatArrays", "$setUnion"} {
		t.Run(op, func(t *testing.T) {
			check := func(pipeline bson.A, want []bson.A) {
				t.Helper()
				cursor, err := collection.Aggregate(ctx, pipeline)
				require.NoError(t, err)
				var rows []struct{ Values bson.A }
				require.NoError(t, cursor.All(ctx, &rows))
				require.Len(t, rows, len(want))
				for i, row := range rows {
					if op == "$setUnion" {
						require.ElementsMatch(t, want[i], row.Values)
					} else {
						require.Equal(t, want[i], row.Values)
					}
				}
			}
			match := bson.D{{"$match", bson.D{{"_id", bson.D{{"$lt", 4}}}}}}
			sort := bson.D{{"$sort", bson.D{{"_id", 1}}}}
			first := bson.A{int32(1), nil}
			second := bson.A{int32(2), int32(1)}
			combined := append(append(bson.A{}, first...), second...)
			if op == "$setUnion" {
				combined = bson.A{int32(1), nil, int32(2)}
			}
			group := bson.D{{"$group", bson.D{{"_id", nil}, {"values", bson.D{{op, "$items"}}}}}}
			check(bson.A{match, sort, group}, []bson.A{combined})
			nested := bson.A{int32(1), bson.A{int32(1)}}
			nestedGroup := bson.D{{"$group", bson.D{{"_id", nil}, {"values", bson.D{
				{op, bson.D{{"$literal", nested}}},
			}}}}}
			check(bson.A{bson.D{{"$match", bson.D{{"_id", 1}}}}, nestedGroup}, []bson.A{nested})

			for _, frameType := range []string{"documents", "range"} {
				window := bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"_id", 1}}},
					{"output", bson.D{{"values", bson.D{{op, "$items"}, {"window", bson.D{{frameType, bson.A{-2, -1}}}}}}}},
				}}}
				check(bson.A{match, window, sort}, []bson.A{{}, first, combined})
			}
			bucket := bson.D{{"$bucket", bson.D{
				{"groupBy", "$_id"}, {"boundaries", bson.A{1, 4}},
				{"output", bson.D{{"values", bson.D{{op, "$items"}}}}},
			}}}
			check(bson.A{match, sort, bucket}, []bson.A{combined})
			for _, id := range []int{4, 5} {
				cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", id}}}}, group})
				if err == nil {
					err = cursor.All(ctx, &[]bson.D{})
				}
				require.Error(t, err, "non-array input in document %d", id)
			}
		})
	}
}

func TestAggregateMinMaxScaler(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"buildInfo", 1}}).Decode(&build))
		if len(build.VersionArray) < 2 || build.VersionArray[0] < 8 ||
			build.VersionArray[0] == 8 && build.VersionArray[1] < 2 {
			t.Skip("$minMaxScaler requires MongoDB 8.2 or later")
		}
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 1, "x": 2}, bson.M{"_id": 2, "x": 6}, bson.M{"_id": 3, "x": 10}, bson.M{"_id": 4, "x": 4},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		spec   any
		window bson.M
		want   []float64
	}{
		{name: "FullPartition", spec: bson.M{"input": "$x"}, want: []float64{0, 0.5, 1, 0.25}},
		{name: "Documents", spec: bson.M{"input": "$x"}, window: bson.M{"documents": bson.A{-1, 0}}, want: []float64{0, 1, 1, 0}},
		{name: "Range", spec: bson.M{"input": "$x"}, window: bson.M{"range": bson.A{0, 1}}, want: []float64{0, 0, 1, 0}},
		{name: "ConstantBounds", spec: bson.M{"input": bson.M{"$multiply": bson.A{"$x", -2}}, "min": bson.M{"$add": bson.A{1, 2}}, "max": 7}, want: []float64{7, 5, 3, 6}},
		{name: "EqualInputs", spec: bson.M{"input": 7, "min": 3, "max": 7}, want: []float64{3, 3, 3, 3}},
		{name: "NaNInputs", spec: bson.M{"input": math.NaN()}, want: []float64{0, 0, 0, 0}},
		{name: "MissingInput", spec: bson.M{"input": "$absent"}},
		{name: "NonNumericInput", spec: bson.M{"input": bson.M{"$literal": bson.A{}}}},
		{name: "ScalarSyntax", spec: "$x"},
		{name: "OneBound", spec: bson.M{"input": "$x", "min": 1}},
		{name: "ReversedBounds", spec: bson.M{"input": "$x", "min": 2, "max": 1}},
		{name: "DynamicBounds", spec: bson.M{"input": "$x", "min": "$x", "max": 10}},
		{name: "PastOnly", spec: bson.M{"input": "$x"}, window: bson.M{"documents": bson.A{-2, -1}}},
		{name: "FutureOnly", spec: bson.M{"input": "$x"}, window: bson.M{"range": bson.A{1, 2}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := bson.M{"$minMaxScaler": tc.spec}
			if tc.window != nil {
				output["window"] = tc.window
			}
			stage := bson.M{"output": bson.M{"scaled": output}}
			if tc.window != nil {
				stage["sortBy"] = bson.M{"_id": 1}
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}},
			})
			var rows []struct{ Scaled float64 }
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.want == nil {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, len(tc.want))
			for i, row := range rows {
				require.InDelta(t, tc.want[i], row.Scaled, 1e-12)
			}
		})
	}
	run := func(spec bson.D, empty bool) ([]bson.M, error) {
		filter := bson.M{}
		if empty {
			filter["_id"] = 0
		}
		cur, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$match": filter},
			bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{"v": bson.M{"$minMaxScaler": spec}}}},
		}, options.Aggregate().SetLet(bson.M{"factor": -1, "lower": 2}))
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	decimal := func(v string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(v)
		require.NoError(t, err)
		return d
	}
	for _, tc := range []struct {
		name string
		spec bson.D
		want bson.A
	}{
		{"Variables", bson.D{{"input", bson.M{"$multiply": bson.A{"$x", "$$factor"}}}, {"min", "$$lower"}, {"max", 6}}, bson.A{6., 4., 2., 5.}},
		{"EqualLong", bson.D{{"input", 7}, {"min", int64(2)}, {"max", 5}}, bson.A{int64(2), int64(2), int64(2), int64(2)}},
		{"EqualDefault", bson.D{{"input", decimal("3")}}, bson.A{int32(0), int32(0), int32(0), int32(0)}},
		{"DecimalInput", bson.D{{"input", bson.M{"$toDecimal": "$x"}}}, bson.A{"0", "0.5", "1", "0.25"}},
		{"DecimalBounds", bson.D{{"input", "$x"}, {"min", decimal("0.5")}, {"max", decimal("1.5")}}, bson.A{"0.5", "1", "1.5", "0.75"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := run(tc.spec, false)
			require.NoError(t, err)
			require.Len(t, rows, len(tc.want))
			for i, want := range tc.want {
				if text, ok := want.(string); ok {
					d, ok := rows[i]["v"].(primitive.Decimal128)
					require.True(t, ok, "%v", rows[i])
					got, ok := new(big.Rat).SetString(d.String())
					require.True(t, ok)
					expected, _ := new(big.Rat).SetString(text)
					require.Zero(t, got.Cmp(expected))
				} else {
					require.Equal(t, want, rows[i]["v"])
				}
			}
		})
	}
	divide := bson.M{"$divide": bson.A{1, 0}}
	for _, tc := range []struct {
		spec bson.D
		code int32
	}{
		{bson.D{}, 40414},
		{bson.D{{"extra", 1}}, 40415},
		{bson.D{{"input", 1}, {"input", 2}}, 40413},
		{bson.D{{"input", bson.M{"$unknown": 1}}}, 168},
		{bson.D{{"input", divide}}, 2},
		{bson.D{{"input", 1}, {"min", divide}, {"max", 3}}, 2},
		{bson.D{{"input", 1}, {"min", "$x"}, {"max", 3}}, 9},
		{bson.D{{"input", 1}, {"min", bson.M{"$rand": bson.M{}}}, {"max", 3}}, 9},
	} {
		_, err := run(tc.spec, true)
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, "%v", tc.spec)
		require.Equal(t, tc.code, ce.Code, "%v: %v", tc.spec, err)
	}

	for _, bounds := range []bson.A{{decimal("0.5"), 2}, {-2, decimal("-0.5")}} {
		_, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$match": bson.M{"_id": 0}},
			bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{
				"v": bson.M{"$minMaxScaler": bson.M{"input": "$x"}, "window": bson.M{"range": bounds}},
			}}},
		})
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, int32(9), ce.Code)
	}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$lookup": bson.M{
			"from": collection.Name(), "as": "results", "let": bson.M{"weight": "$_id"},
			"pipeline": bson.A{
				bson.M{"$setWindowFields": bson.M{"output": bson.M{
					"v": bson.M{"$minMaxScaler": bson.M{"input": bson.M{"$multiply": bson.A{"$x", "$$weight"}}}},
				}}},
				bson.M{"$match": bson.M{"_id": 2}},
			},
		}},
	})
	require.NoError(t, err)
	var joined []struct{ Results []bson.M }
	require.NoError(t, cursor.All(ctx, &joined))
	require.Len(t, joined, 4)
	for _, row := range joined {
		require.Len(t, row.Results, 1)
		require.Equal(t, 0.5, row.Results[0]["v"])
	}

}

func TestAggregateNonFiniteCalculus(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	inf, nan := math.Inf(1), math.NaN()
	readings := []float64{2, inf, -inf, 4, 6, nan, 8, 10}
	positions := []float64{nan, -inf, 0, 1, 2, 3, inf, inf}
	docs := make([]any, len(readings))
	for i, reading := range readings {
		docs[i] = bson.M{"_id": i, "v": reading, "x": positions[i], "same": 1}
	}
	_, err := collection.InsertMany(ctx, docs)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, sort, input, frame string
		bounds                   bson.A
		slope, area              []any
	}{
		{"Values", "_id", "$v", "documents", bson.A{-1, "current"},
			[]any{nil, inf, -inf, inf, 2., nan, nan, 2.}, []any{0., inf, nan, -inf, 5., nan, nan, 9.}},
		{"Coordinates", "x", "$_id", "documents", bson.A{-1, "current"},
			[]any{nan, nan, 0., 1., 1., 1., 0., nan}, []any{nan, nan, inf, 2.5, 3.5, 4.5, inf, nan}},
		{"NumericRange", "x", "$_id", "range", bson.A{-1, 0},
			[]any{nan, nan, nil, 1., 1., 1., nan, nan}, []any{nan, 0., 0., 2.5, 3.5, 4.5, nan, nan}},
		{"RangeCurrent", "x", "$_id", "range", bson.A{"current", "current"},
			[]any{nan, nan, nil, nil, nil, nil, nan, nan}, []any{nan, 0., 0., 0., 0., 0., 0., 0.}},
		{"SameCoordinate", "same", "$v", "documents", bson.A{"unbounded", "unbounded"},
			[]any{nil, nil, nil, nil, nil, nil, nil, nil}, []any{nan, nan, nan, nan, nan, nan, nan, nan}},
		{"Cumulative", "_id", "$v", "documents", bson.A{"unbounded", "current"},
			[]any{nil, inf, -inf, 2. / 3, 1., nan, 1., 8. / 7}, []any{0., inf, nan, nan, nan, nan, nan, nan}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stage := bson.M{"sortBy": bson.M{tc.sort: 1}, "output": bson.M{
				"slope": bson.M{"$derivative": bson.M{"input": tc.input}, "window": bson.M{tc.frame: tc.bounds}},
				"area":  bson.M{"$integral": bson.M{"input": tc.input}, "window": bson.M{tc.frame: tc.bounds}},
			}}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, len(readings))
			for i, row := range rows {
				for name, want := range map[string]any{"slope": tc.slope[i], "area": tc.area[i]} {
					got := row[name]
					if expected, ok := want.(float64); ok && math.IsNaN(expected) {
						number, ok := got.(float64)
						require.True(t, ok && math.IsNaN(number), "row %d %s: got %v, want NaN", i, name, got)
					} else {
						require.EqualValues(t, want, got, "row %d %s", i, name)
					}
				}
			}
		})
	}
}

func TestAggregateWindowRankSortKeys(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "empty"}, {"score", bson.A{}}},
		bson.D{{"_id", "missing"}},
		bson.D{{"_id", "null"}, {"score", nil}},
		bson.D{{"_id", "a"}, {"score", bson.A{2, 9}}},
		bson.D{{"_id", "b"}, {"score", bson.A{2, 5}}},
		bson.D{{"_id", "two"}, {"score", 2}},
		bson.D{{"_id", "five"}, {"score", 5}},
		bson.D{{"_id", "nine"}, {"score", 9}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		direction int32
		want      map[string][2]int32
	}{
		{"ascending", 1, map[string][2]int32{
			"empty": {1, 1}, "missing": {2, 2}, "null": {2, 2},
			"a": {4, 3}, "b": {4, 3}, "two": {4, 3}, "five": {7, 4}, "nine": {8, 5},
		}},
		{"descending", -1, map[string][2]int32{
			"a": {1, 1}, "nine": {1, 1}, "b": {3, 2}, "five": {3, 2},
			"two": {5, 3}, "missing": {6, 4}, "null": {6, 4}, "empty": {8, 5},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"score", tc.direction}}},
					{"output", bson.D{
						{"rank", bson.D{{"$rank", bson.D{}}}},
						{"dense", bson.D{{"$denseRank", bson.D{}}}},
						{"number", bson.D{{"$documentNumber", bson.D{}}}},
					}},
				}}},
			})
			require.NoError(t, err)
			var rows []struct {
				ID                  string `bson:"_id"`
				Rank, Dense, Number int32
			}
			require.NoError(t, cursor.All(ctx, &rows))
			actual := make(map[string][2]int32, len(rows))
			numbers := make([]int32, 0, len(rows))
			for _, row := range rows {
				actual[row.ID] = [2]int32{row.Rank, row.Dense}
				numbers = append(numbers, row.Number)
			}
			require.Equal(t, tc.want, actual)
			require.ElementsMatch(t, []int32{1, 2, 3, 4, 5, 6, 7, 8}, numbers)
		})
	}

	for _, tc := range []struct {
		name     string
		sortBy   bson.D
		operator bson.D
		code     int32
	}{
		{"missingSort", nil, bson.D{{"$rank", bson.D{}}}, 5371602},
		{"compoundSort", bson.D{{"score", 1}, {"_id", 1}}, bson.D{{"$denseRank", bson.D{}}}, 5371602},
		{"nonObjectArgument", bson.D{{"score", 1}}, bson.D{{"$rank", 1}}, 5371603},
		{"unexpectedArgument", bson.D{{"score", 1}}, bson.D{{"$denseRank", bson.D{{"input", "$score"}}}}, 5371603},
		{"explicitWindow", bson.D{{"score", 1}}, bson.D{{"$documentNumber", bson.D{}}, {"window", bson.D{{"documents", bson.A{"unbounded", "current"}}}}}, 5371601},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"output", bson.D{{"value", tc.operator}}}}
			if tc.sortBy != nil {
				spec = append(spec, bson.E{Key: "sortBy", Value: tc.sortBy})
			}
			_, err := collection.Aggregate(ctx, bson.A{bson.D{{"$setWindowFields", spec}}})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestAggregateDottedMultikeySort(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "a-empty-mid"}, {"a", bson.A{}}},
		bson.D{{"_id", "b-missing"}},
		bson.D{{"_id", "c-mixed"}, {"a", bson.A{bson.D{{"x", 7}}, bson.D{}}}},
		bson.D{{"_id", "d-empty-leaf"}, {"a", bson.A{bson.D{{"x", bson.A{}}}}}},
		bson.D{{"_id", "e-leaf-arrays"}, {"a", bson.A{bson.D{{"x", bson.A{4, 8}}}, bson.D{{"x", bson.A{2, 6}}}}}},
		bson.D{{"_id", "f-scalar"}, {"a", bson.D{{"x", 3}}}},
		bson.D{{"_id", "g-nested-leaf"}, {"a", bson.A{bson.D{{"x", bson.A{bson.A{1}, 5}}}}}},
		bson.D{{"_id", "h-values"}, {"a", bson.A{bson.D{{"x", 4}}, bson.D{{"x", 9}}}}},
		bson.D{{"_id", "i-same-key"}, {"a", bson.A{bson.D{{"x", 3}}, bson.D{{"x", 8}}}}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name      string
		direction int32
		order     []string
		ties      []string
	}{
		{
			"ascending", 1,
			[]string{"d-empty-leaf", "a-empty-mid", "b-missing", "c-mixed", "e-leaf-arrays", "f-scalar", "i-same-key", "h-values", "g-nested-leaf"},
			[]string{"f-scalar", "i-same-key"},
		},
		{
			"descending", -1,
			[]string{"g-nested-leaf", "h-values", "e-leaf-arrays", "i-same-key", "c-mixed", "f-scalar", "a-empty-mid", "b-missing", "d-empty-leaf"},
			[]string{"e-leaf-arrays", "i-same-key"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sortBy := bson.D{{"a.x", tc.direction}, {"_id", 1}}
			assertOrder := func(cursor *mongo.Cursor, err error) {
				t.Helper()
				require.NoError(t, err)
				var rows []struct {
					ID string `bson:"_id"`
				}
				require.NoError(t, cursor.All(ctx, &rows))
				ids := make([]string, 0, len(rows))
				for _, row := range rows {
					ids = append(ids, row.ID)
				}
				require.Equal(t, tc.order, ids)
			}
			assertOrder(collection.Find(ctx, bson.D{}, options.Find().SetSort(sortBy)))
			assertOrder(collection.Aggregate(ctx, bson.A{
				bson.D{{"$sort", sortBy}},
			}))
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"a.x", tc.direction}}},
					{"output", bson.D{{"rank", bson.D{{"$rank", bson.D{}}}}}},
				}}},
			})
			require.NoError(t, err)
			var rows []struct {
				ID   string `bson:"_id"`
				Rank int32
			}
			require.NoError(t, cursor.All(ctx, &rows))
			ranks := make(map[string]int32, len(rows))
			for _, row := range rows {
				ranks[row.ID] = row.Rank
			}
			require.Positive(t, ranks[tc.ties[0]])
			if tc.direction == 1 {
				require.Equal(t, ranks[tc.ties[0]], ranks[tc.ties[1]])
			} else {
				require.ElementsMatch(t, []int32{3, 4}, []int32{ranks[tc.ties[0]], ranks[tc.ties[1]]})
			}
		})
	}
	t.Run("nestedArrayLevels", func(t *testing.T) {
		_, err := collection.InsertMany(ctx, []any{
			bson.M{"_id": "nested-a", "a": bson.A{
				bson.M{"b": bson.A{bson.M{"x": 4}, bson.M{"x": 2}}},
				bson.M{"b": bson.A{bson.M{"x": 8}}},
			}},
			bson.M{"_id": "nested-b", "a": bson.A{bson.M{"b": bson.A{bson.M{"x": 3}}}}},
			bson.M{"_id": "nested-c", "a": bson.A{bson.M{"b": bson.A{bson.M{}}}}},
		})
		require.NoError(t, err)
		cursor, err := collection.Find(ctx, bson.D{{"_id", bson.D{{"$gte", "nested-a"}}}},
			options.Find().SetSort(bson.D{{"a.b.x", 1}}))
		require.NoError(t, err)
		var rows []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(ctx, &rows))
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		require.Equal(t, []string{"nested-c", "nested-a", "nested-b"}, ids)
	})

}

func TestAggregateCorrelatedCompoundSort(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "a", "rows": bson.A{bson.M{"x": 1, "y": 9}, bson.M{"x": 2, "y": 0}}},
		bson.M{"_id": "b", "rows": bson.A{bson.M{"x": 1, "y": 5}}},
		bson.M{"_id": "c", "rows": bson.A{bson.M{"x": 1, "y": 7}, bson.M{"x": 3, "y": 1}}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		direction int32
		want      []string
	}{
		{"ascending", 1, []string{"b", "c", "a"}},
		{"mixed", -1, []string{"a", "c", "b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sortBy := bson.D{{"rows.x", 1}, {"rows.y", tc.direction}}
			assertOrder := func(want []string, cursor *mongo.Cursor, err error) {
				t.Helper()
				require.NoError(t, err)
				var rows []struct {
					ID string `bson:"_id"`
				}
				require.NoError(t, cursor.All(ctx, &rows))
				ids := make([]string, 0, len(rows))
				for _, row := range rows {
					ids = append(ids, row.ID)
				}
				require.Equal(t, want, ids)
			}
			cursor, err := collection.Find(ctx, bson.D{}, options.Find().SetSort(sortBy))
			assertOrder(tc.want, cursor, err)
			cursor, err = collection.Find(ctx, bson.D{}, options.Find().SetSort(sortBy).SetLimit(2))
			assertOrder(tc.want[:2], cursor, err)
			cursor, err = collection.Aggregate(ctx, bson.A{bson.D{{"$sort", sortBy}}})
			assertOrder(tc.want, cursor, err)

			cursor, err = collection.Aggregate(ctx, bson.A{
				bson.D{{"$group", bson.D{{"_id", nil}, {"chosen", bson.D{{"$topN", bson.D{
					{"n", 2}, {"sortBy", sortBy}, {"output", "$_id"},
				}}}}}}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, bson.A{tc.want[0], tc.want[1]}, rows[0]["chosen"])
		})
	}

	t.Run("parallelAndAmbiguous", func(t *testing.T) {
		_, err := collection.InsertMany(ctx, []any{
			bson.M{"_id": "invalid", "check": true, "x": bson.A{1}, "y": bson.A{2},
				"numeric": bson.A{bson.M{"0": 4}}},
			bson.M{"_id": "valid", "check": true, "x": 1, "y": 2, "numeric": bson.A{3}},
		})
		require.NoError(t, err)
		for _, tc := range []struct {
			name string
			sort bson.D
			code int32
		}{
			{"parallel", bson.D{{"x", 1}, {"y", 1}}, 2},
			{"ambiguous", bson.D{{"numeric.0", 1}}, 16746},
		} {
			t.Run(tc.name, func(t *testing.T) {
				filter := bson.D{{"check", true}}
				_, err := collection.Find(ctx, filter, options.Find().SetSort(tc.sort).SetLimit(1))
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				_, err = collection.Aggregate(ctx, bson.A{
					bson.D{{"$match", filter}},
					bson.D{{"$sort", tc.sort}},
				})
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	})
}

// TestAggregateSetWindowFieldsDecimalMovingAverage checks decimal promotion and weights.
func TestAggregateSetWindowFieldsDecimalMovingAverage(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}},
		bson.D{{"_id", 2}, {"n", 0}},
		bson.D{{"_id", 3}, {"n", decimal("1.00")}},
		bson.D{{"_id", 4}, {"n", "ignored"}},
		bson.D{{"_id", 5}, {"n", 2}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, weight string
		value        any
		first, last  string
	}{
		{"DecimalAlpha", "alpha", decimal("0.1"), "0.100", "0.2900"},
		{"DoubleAlpha", "alpha", 0.1, "0.10000000000000000", "0.29000000000000000000000000000000"},
		{"DecimalN", "N", decimal("2"), "0.6666666666666666666666666666666667", "1.555555555555555555555555555555555"},
		{"TinyAlpha", "alpha", decimal("1E-400"), "1.00E-400", "3.000000000000000000000000000000000E-400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$setWindowFields", bson.D{
					{"sortBy", bson.D{{"_id", 1}}},
					{"output", bson.D{{"avg", bson.D{{"$expMovingAvg", bson.D{{"input", "$n"}, {tc.weight, tc.value}}}}}}},
				}}},
				bson.D{{"$sort", bson.D{{"_id", 1}}}},
				bson.D{{"$project", bson.D{{"_id", 0}, {"avg", 1}}}},
			})
			require.NoError(t, err)
			var rows []bson.D
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.D{
				{{"avg", nil}}, {{"avg", float64(0)}},
				{{"avg", decimal(tc.first)}}, {{"avg", decimal(tc.first)}},
				{{"avg", decimal(tc.last)}},
			}, rows)
		})
	}
}

// TestAggregateSetWindowFieldsDecimalCovariance checks BSON promotion and
// covariance of mixed numeric pairs in a sliding frame.
func TestAggregateSetWindowFieldsDecimalCovariance(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": 1, "y": 2},
		bson.M{"_id": 1, "x": decimal("3"), "y": 6},
		bson.M{"_id": 2, "x": 5, "y": 10},
		bson.M{"_id": 3, "x": 7, "y": 14},
	})
	require.NoError(t, err)
	window := bson.M{"documents": bson.A{-1, "current"}}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"_id", 1}}, "output": bson.M{
			"pop":  bson.M{"$covariancePop": bson.A{"$x", "$y"}, "window": window},
			"samp": bson.M{"$covarianceSamp": bson.A{"$x", "$y"}, "window": window},
		}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 4)
	require.Equal(t, float64(0), rows[0]["pop"])
	require.Nil(t, rows[0]["samp"])
	for _, row := range rows[1:] {
		for key, want := range map[string]int64{"pop": 2, "samp": 4} {
			got, ok := row[key].(primitive.Decimal128)
			require.True(t, ok, "%s was %T in %v", key, row[key], row)
			rat, ok := new(big.Rat).SetString(got.String())
			require.True(t, ok)
			require.Equal(t, new(big.Rat).SetInt64(want), rat)
		}
	}
}

// TestAggregateDecimalPercentileMedian checks numeric coercion in expressions,
// grouped accumulators, and sliding windows.
func TestAggregateDecimalPercentileMedian(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": decimal("1.5")},
		bson.M{"_id": 1, "x": 2},
		bson.M{"_id": 2, "x": decimal("3.5")},
		bson.M{"_id": 3, "x": decimal("NaN")},
	})
	require.NoError(t, err)
	p := bson.A{decimal("0"), decimal("0.5"), decimal("1")}
	percentile := func(input any) bson.M {
		return bson.M{"$percentile": bson.M{"input": input, "p": p, "method": "approximate"}}
	}
	median := bson.M{"$median": bson.M{"input": "$x", "method": "approximate"}}
	run := func(pipeline bson.A) []bson.M {
		t.Helper()
		cursor, err := collection.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		defer cursor.Close(ctx)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}
	rows := run(bson.A{bson.M{"$match": bson.M{"_id": 0}}, bson.M{"$project": bson.M{
		"p": percentile(bson.A{decimal("-1E+400"), decimal("1E-6176"), decimal("NaN"), decimal("1E+400")}),
	}}})
	require.Len(t, rows, 1)
	require.Equal(t, bson.A{math.Inf(-1), float64(0), math.Inf(1)}, rows[0]["p"])

	rows = run(bson.A{bson.M{"$group": bson.M{"_id": nil, "p": percentile("$x"), "m": median}}})
	require.Len(t, rows, 1)
	require.Equal(t, bson.A{1.5, float64(2), 3.5}, rows[0]["p"])
	require.Equal(t, float64(2), rows[0]["m"])

	window := bson.M{"documents": bson.A{-1, "current"}}
	percentileWindow := percentile("$x")
	percentileWindow["window"] = window
	median["window"] = window
	rows = run(bson.A{
		bson.M{"$match": bson.M{"_id": bson.M{"$lt": 3}}},
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"_id", 1}}, "output": bson.M{"p": percentileWindow, "m": median}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.Len(t, rows, 3)
	require.Equal(t, bson.A{1.5, 1.5, float64(2)}, rows[1]["p"])
	require.Equal(t, 1.5, rows[1]["m"])
	require.Equal(t, bson.A{float64(2), float64(2), 3.5}, rows[2]["p"])
	require.Equal(t, float64(2), rows[2]["m"])
}

func TestAggregateDecimalDerivative(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": decimal("1E+400"), "v": decimal("1.5"), "plain": 1, "date": primitive.DateTime(0)},
		bson.M{"_id": 1, "x": decimal("2E+400"), "v": decimal("4.5"), "plain": 3, "date": primitive.DateTime(1000)},
		bson.M{"_id": 2, "x": decimal("3E+400"), "v": 8, "plain": 7, "date": primitive.DateTime(1500)},
	})
	require.NoError(t, err)

	window := bson.M{"documents": bson.A{-1, "current"}}
	slope := func(input string, unit string) bson.M {
		spec := bson.M{"input": input}
		if unit != "" {
			spec["unit"] = unit
		}
		return bson.M{"$derivative": spec, "window": window}
	}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"x", 1}}, "output": bson.M{
			"slope": slope("$v", ""), "plainSlope": slope("$plain", ""),
		}}},
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"date", 1}}, "output": bson.M{"perSecond": slope("$v", "second")}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 3)
	require.Nil(t, rows[0]["slope"])
	require.Nil(t, rows[0]["perSecond"])
	require.Equal(t, decimal("3.0E-400"), rows[1]["slope"])
	require.Equal(t, decimal("2E-400"), rows[1]["plainSlope"])
	require.Equal(t, decimal("3.5E-400"), rows[2]["slope"])
	for i, want := range map[int]int64{1: 3, 2: 7} {
		got, ok := rows[i]["perSecond"].(primitive.Decimal128)
		require.True(t, ok)
		rat, ok := new(big.Rat).SetString(got.String())
		require.True(t, ok)
		require.Equal(t, new(big.Rat).SetInt64(want), rat)
	}
}

func TestAggregateDecimalIntegral(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": decimal("1E+400"), "v": decimal("1.5"), "date": primitive.DateTime(0)},
		bson.M{"_id": 1, "x": decimal("2E+400"), "v": decimal("4.5"), "date": primitive.DateTime(1000)},
		bson.M{"_id": 2, "x": decimal("3E+400"), "v": 8, "date": primitive.DateTime(1500)},
		bson.M{"_id": 3, "x": decimal("4E+400"), "v": 12, "date": primitive.DateTime(2500)},
		bson.M{"_id": 4, "x": decimal("5E+400"), "v": decimal("NaN"), "date": primitive.DateTime(3500)},
		bson.M{"_id": 5, "x": decimal("6E+400"), "v": 14, "date": primitive.DateTime(4500)},
		bson.M{"_id": 6, "x": decimal("7E+400"), "v": 16, "date": primitive.DateTime(5500)},
	})
	require.NoError(t, err)
	window := bson.M{"documents": bson.A{-1, "current"}}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"x", 1}}, "output": bson.M{
			"area": bson.M{"$integral": bson.M{"input": "$v"}, "window": window},
		}}},
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"date", 1}}, "output": bson.M{
			"areaSeconds": bson.M{"$integral": bson.M{"input": "$v", "unit": "second"}, "window": window},
		}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 7)
	require.EqualValues(t, 0, rows[0]["area"])
	for _, check := range []struct {
		index      int
		key, value string
	}{
		{1, "area", "3E+400"}, {2, "area", "6.25E+400"}, {3, "area", "1E+401"},
		{1, "areaSeconds", "3"}, {2, "areaSeconds", "3.125"}, {6, "area", "1.5E+401"},
	} {
		got, ok := rows[check.index][check.key].(primitive.Decimal128)
		require.True(t, ok, "%v was %T", check, rows[check.index][check.key])
		actual, ok := new(big.Rat).SetString(got.String())
		require.True(t, ok)
		want, ok := new(big.Rat).SetString(check.value)
		require.True(t, ok)
		require.Equal(t, want, actual)
	}
	for i := 4; i <= 5; i++ {
		got, ok := rows[i]["area"].(float64)
		require.True(t, ok && math.IsNaN(got))
	}
	require.Equal(t, float64(10), rows[3]["areaSeconds"])
	require.Equal(t, float64(15), rows[6]["areaSeconds"])
}

func TestAggregateDecimalLinearFill(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": decimal("9E+399"), "date": primitive.DateTime(0)},
		bson.M{"_id": 1, "x": decimal("1E+400"), "date": primitive.DateTime(1000), "v": decimal("1.5"), "plain": 2},
		bson.M{"_id": 2, "x": decimal("2E+400"), "date": primitive.DateTime(2000), "v": nil},
		bson.M{"_id": 3, "x": decimal("3E+400"), "date": primitive.DateTime(4000), "v": 6, "plain": 8},
		bson.M{"_id": 4, "x": decimal("4E+400"), "date": primitive.DateTime(5000)},
	})
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"x", 1}}, "output": bson.M{
			"windowValue": bson.M{"$linearFill": "$v"},
			"windowPlain": bson.M{"$linearFill": "$plain"},
		}}},
		bson.M{"$fill": bson.M{"sortBy": bson.D{{"date", 1}}, "output": bson.M{"v": bson.M{"method": "linear"}}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 5)
	for _, key := range []string{"windowValue", "windowPlain", "v"} {
		require.Nil(t, rows[0][key])
		require.Nil(t, rows[4][key])
	}
	require.Equal(t, decimal("1.5"), rows[1]["windowValue"])
	require.Equal(t, int32(6), rows[3]["v"])
	for key, expected := range map[string]string{"windowValue": "3.75", "windowPlain": "5", "v": "3"} {
		got, ok := rows[2][key].(primitive.Decimal128)
		require.True(t, ok, "%s was %T", key, rows[2][key])
		rat, ok := new(big.Rat).SetString(got.String())
		require.True(t, ok)
		want, ok := new(big.Rat).SetString(expected)
		require.True(t, ok)
		require.Equal(t, want, rat)
	}
}

func TestAggregateNonFiniteLinearFill(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "part": 0, "x": 0, "v": math.Inf(1)},
		bson.M{"_id": 1, "part": 0, "x": 1},
		bson.M{"_id": 2, "part": 0, "x": 2, "v": 4},
		bson.M{"_id": 3, "part": 1, "x": 0, "v": decimal("1")},
		bson.M{"_id": 4, "part": 1, "x": 1, "v": nil},
		bson.M{"_id": 5, "part": 1, "x": 2, "v": decimal("Infinity")},
		bson.M{"_id": 6, "part": 2, "x": math.Inf(-1), "v": 2},
		bson.M{"_id": 7, "part": 2, "x": 0},
		bson.M{"_id": 8, "part": 2, "x": math.Inf(1), "v": 8},
		bson.M{"_id": 9, "part": 3, "x": 0, "v": decimal("NaN")},
		bson.M{"_id": 10, "part": 3, "x": 1},
		bson.M{"_id": 11, "part": 3, "x": 2, "v": 3},
	})
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"partitionBy": "$part", "sortBy": bson.D{{"x", 1}}, "output": bson.M{
			"windowValue": bson.M{"$linearFill": "$v"},
		}}},
		bson.M{"$fill": bson.M{"partitionBy": "$part", "sortBy": bson.D{{"x", 1}}, "output": bson.M{"v": bson.M{"method": "linear"}}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 12)
	for _, key := range []string{"windowValue", "v"} {
		require.Equal(t, math.Inf(1), rows[0][key])
		require.True(t, math.IsNaN(rows[1][key].(float64)))
		require.Equal(t, decimal("Infinity"), rows[4][key])
		require.True(t, math.IsNaN(rows[7][key].(float64)))
		require.True(t, rows[9][key].(primitive.Decimal128).IsNaN())
		require.True(t, rows[10][key].(primitive.Decimal128).IsNaN())
	}
}

func TestAggregatePercentileSlidingNaN(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimalNaN, err := primitive.ParseDecimal128("NaN")
	require.NoError(t, err)
	values := []any{5, math.NaN(), decimalNaN, 9, 3, nil, nil, 1}
	for i, value := range values {
		_, err := collection.InsertOne(ctx, bson.M{"_id": i, "value": value})
		require.NoError(t, err)
	}

	for kind, bounds := range map[string]bson.A{
		"documents": {-1, "current"},
		"range":     {-1, 0},
	} {
		t.Run(kind, func(t *testing.T) {
			window := bson.M{kind: bounds}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$setWindowFields": bson.M{
					"sortBy": bson.M{"_id": 1},
					"output": bson.M{
						"p":          bson.M{"$percentile": bson.M{"input": "$value", "method": "approximate", "p": bson.A{0, 0.5, 1}}, "window": window},
						"m":          bson.M{"$median": bson.M{"input": "$value", "method": "approximate"}, "window": window},
						"fullMedian": bson.M{"$median": bson.M{"input": "$value", "method": "approximate"}},
					},
				}},
				bson.M{"$sort": bson.M{"_id": 1}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			nan := math.NaN()
			want := []bson.A{
				{5.0, 5.0, 5.0},
				{5.0, 5.0, nan},
				{nan, nan, nan},
				{nan, nan, 9.0},
				{3.0, 3.0, 9.0},
				{3.0, 3.0, 3.0},
				{nil, nil, nil},
				{1.0, 1.0, 1.0},
			}
			require.Len(t, rows, len(want))
			check := func(expected, actual any) {
				t.Helper()
				if n, ok := expected.(float64); ok && math.IsNaN(n) {
					f, ok := actual.(float64)
					require.True(t, ok && math.IsNaN(f), "expected NaN, got %v", actual)
					return
				}
				require.Equal(t, expected, actual)
			}
			for i, row := range rows {
				p, ok := row["p"].(bson.A)
				require.True(t, ok)
				require.Len(t, p, 3)
				for j := range p {
					check(want[i][j], p[j])
				}
				check(want[i][1], row["m"])
				check(3.0, row["fullMedian"])
			}
		})
	}
}

func TestAggregateIntegralMixedNumericTotal(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": 0, "v": 0.1},
		bson.M{"_id": 1, "x": 1.1, "v": 0.2},
		bson.M{"_id": 2, "x": 2.1, "v": decimal("0.30")},
		bson.M{"_id": 3, "x": 3.1, "v": decimal("0.40")},
		bson.M{"_id": 4, "x": 4.1, "v": 0.5},
		bson.M{"_id": 5, "x": 5.1, "v": 0.6},
		bson.M{"_id": 6, "x": 6.1, "v": 0.7},
	})
	require.NoError(t, err)
	integral := func(lower any) bson.M {
		return bson.M{"$integral": bson.M{"input": "$v"},
			"window": bson.M{"documents": bson.A{lower, "current"}}}
	}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"x", 1}}, "output": bson.M{
			"cumulative": integral("unbounded"), "rolling": integral(-2),
		}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 7)
	for i, want := range [][2]any{
		{int32(0), int32(0)},
		{0.16500000000000004, 0.16500000000000004},
		{decimal("0.4150000000000000355271367880050093"), decimal("0.4150000000000000355271367880050093")},
		{decimal("0.7650000000000000355271367880050093"), decimal("0.600000000000000")},
		{decimal("1.215000000000000035527136788005009"), decimal("0.800000000000000")},
		{decimal("1.765000000000000079936057773011271"), decimal("1.000000000000000044408920985006262")},
		{decimal("2.414999999999999991118215802998748"), 1.2},
	} {
		require.Equal(t, want[0], rows[i]["cumulative"], "cumulative row %d", i)
		require.Equal(t, want[1], rows[i]["rolling"], "rolling row %d", i)
	}
}

func TestAggregateDecimalCovarianceRounding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": 0.1, "y": 2},
		bson.M{"_id": 1, "x": decimal("0.3"), "y": decimal("0.30")},
		bson.M{"_id": 2, "x": 0.5, "y": 0.7},
		bson.M{"_id": 3, "x": 1.1, "y": decimal("-0.05")},
		bson.M{"_id": 4, "x": 1.2, "y": 0.1},
		bson.M{"_id": 5, "x": 1.23, "y": 0.7},
		bson.M{"_id": 6, "x": 1.5, "y": -0.3},
	})
	require.NoError(t, err)
	window := func(name string, lower any) bson.M {
		return bson.M{name: bson.A{"$x", "$y"}, "window": bson.M{"documents": bson.A{lower, "current"}}}
	}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$setWindowFields": bson.M{"sortBy": bson.D{{"_id", 1}}, "output": bson.M{
			"pop": window("$covariancePop", -2), "sample": window("$covarianceSamp", "unbounded"),
		}}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 7)
	for i, want := range [][2]any{
		{float64(0), nil},
		{decimal("-0.085"), decimal("-0.170")},
		{decimal("-0.08666666666666666490881354434350213"), decimal("-0.1299999999999999973632203165152532")},
		{decimal("-0.0722222222222222025851524741647657"), decimal("-0.2966666666666666614624962387362454")},
		{decimal("-0.0949999999999999790401608524070484"), decimal("-0.311749999999999991728838466542584")},
		{decimal("0.0145000000000001027136958807293252"), decimal("-0.2405499999999999918953719202363574")},
		{decimal("-0.0413333333333331835527229807982794"), decimal("-0.3011071428571428483712141189337832")},
	} {
		require.Equal(t, want[0], rows[i]["pop"], "rolling row %d", i)
		require.Equal(t, want[1], rows[i]["sample"], "cumulative row %d", i)
	}
}

func TestAggregateMergeObjectsInvalidInput(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"scalar", 1}, {"array", bson.A{bson.D{}, 1}}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, stage string
		operand     any
		code        int32
	}{
		{"ScalarExpression", "$project", "$scalar", 40400},
		{"ArrayElementExpression", "$project", "$array", 40400},
		{"ScalarAccumulator", "$group", "$scalar", 5911200},
		{"ArrayAccumulator", "$group", "$array", 5911200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"result", bson.D{{"$mergeObjects", tc.operand}}}}
			if tc.stage == "$group" {
				spec = append(bson.D{{"_id", nil}}, spec...)
			}
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{tc.stage, spec}}})
			if err == nil {
				var rows []bson.D
				err = cursor.All(ctx, &rows)
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestAggregateMergeObjectsInvalidWindow(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) {
		var build struct {
			VersionArray []int `bson:"versionArray"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"buildInfo", 1}}).Decode(&build))
		if len(build.VersionArray) < 2 || build.VersionArray[0] < 8 ||
			build.VersionArray[0] == 8 && build.VersionArray[1] < 3 {
			t.Skip("$mergeObjects windows require MongoDB 8.3 or later")
		}
	}

	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"patch", 1}})
	require.NoError(t, err)
	for _, frame := range []string{"documents", "range"} {
		t.Run(frame, func(t *testing.T) {
			pipeline := bson.A{bson.D{{"$setWindowFields", bson.D{
				{"sortBy", bson.D{{"_id", 1}}},
				{"output", bson.D{{"result", bson.D{
					{"$mergeObjects", "$patch"},
					{"window", bson.D{{frame, bson.A{"unbounded", "current"}}}},
				}}}},
			}}}}
			cursor, err := collection.Aggregate(ctx, pipeline)
			if err == nil {
				var rows []bson.D
				err = cursor.All(ctx, &rows)
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, int32(40400), cmdErr.Code)
		})
	}
}

func TestAggregateMergeObjectsEvaluationOrder(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"scalar", 1}, {"zero", 0}, {"array", bson.A{bson.D{}}}})
	require.NoError(t, err)
	divide := bson.D{{"$divide", bson.A{1, "$zero"}}}
	for _, tc := range []struct {
		name     string
		operands bson.A
		code     int32
	}{
		{"InvalidBeforeDivide", bson.A{"$scalar", divide}, 40400},
		{"DivideBeforeInvalid", bson.A{divide, "$scalar"}, 2},
		{"ArrayBeforeDivide", bson.A{"$array", divide}, 40400},
		{"ArrayWithSecondOperand", bson.A{"$array", bson.D{}}, 40400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := bson.A{bson.D{{"$project", bson.D{{"result", bson.D{{"$mergeObjects", tc.operands}}}}}}}
			cursor, err := collection.Aggregate(ctx, pipeline)
			if err == nil {
				var rows []bson.D
				err = cursor.All(ctx, &rows)
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestAggregateMergeObjectsBucketInvalid(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"key", 1}, {"patch", 2}})
	require.NoError(t, err)
	for _, tc := range []struct {
		stage  string
		option bson.E
		code   int32
	}{
		{"$bucket", bson.E{Key: "boundaries", Value: bson.A{0, 3}}, 5911200},
		{"$bucketAuto", bson.E{Key: "buckets", Value: 1}, 8745900},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			pipeline := bson.A{bson.D{{tc.stage, bson.D{
				{"groupBy", "$key"},
				tc.option,
				{"output", bson.D{{"result", bson.D{{"$mergeObjects", "$patch"}}}}},
			}}}}
			cursor, err := collection.Aggregate(ctx, pipeline)
			if err == nil {
				var rows []bson.D
				err = cursor.All(ctx, &rows)
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestAggregateMergeObjectsConstantTiming(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"scalar", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		operands any
		code     int32
	}{
		{"EntirelyConstant", bson.A{1, bson.D{}}, 40400},
		{"ConstantBeforeField", bson.A{1, "$scalar"}, 0},
		{"ConstantAfterField", bson.A{"$scalar", 1}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := bson.A{
				bson.D{{"$match", bson.D{{"_id", "absent"}}}},
				bson.D{{"$project", bson.D{{"result", bson.D{{"$mergeObjects", tc.operands}}}}}},
			}
			cursor, err := collection.Aggregate(ctx, pipeline)
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code == 0 {
				require.NoError(t, err)
				require.Empty(t, rows)
				return
			}
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
		})
	}
}

func TestCompoundLocaleCollation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	locale := &options.Collation{Locale: "en", Strength: 1, NumericOrdering: true}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": bson.A{bson.M{"x": "z", "y": "1"}, bson.M{"x": "á", "y": "10"}}},
		bson.M{"_id": 2, "a": bson.A{bson.M{"x": "a", "y": "2"}}},
		bson.M{"_id": 3, "a": bson.A{bson.M{"x": "a", "y": "7"}, bson.M{"x": "A", "y": "3"}}},
	})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"a.x", 1}, {"a.y", 1}}, Options: options.Index().SetName("pairs").SetCollation(locale)})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		sort bson.D
		want []int32
	}{
		{"Ascending", bson.D{{"a.x", 1}, {"a.y", 1}}, []int32{2, 3, 1}},
		{"Mixed", bson.D{{"a.x", 1}, {"a.y", -1}}, []int32{1, 3, 2}},
		{"FixedElement", bson.D{{"a.x", 1}, {"a.0.y", 1}}, []int32{1, 2, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(want []int32, cur *mongo.Cursor, err error) {
				t.Helper()
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cur.All(ctx, &rows))
				require.Len(t, rows, len(want))
				for i, id := range want {
					require.Equal(t, id, rows[i]["_id"])
					if id == 1 {
						require.Equal(t, "á", rows[i]["a"].(bson.A)[1].(bson.M)["x"])
					}
				}
			}
			for _, hint := range []any{bson.D{{"$natural", 1}}, "pairs"} {
				o := options.Find().SetSort(tc.sort).SetCollation(locale).SetBatchSize(1).SetHint(hint)
				cur, err := c.Find(ctx, bson.D{}, o)
				check(tc.want, cur, err)
				cur, err = c.Find(ctx, bson.D{}, o.SetLimit(2))
				check(tc.want[:2], cur, err)
			}
			o := options.Aggregate().SetCollation(locale)
			cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$sort", tc.sort}}}, o)
			check(tc.want, cur, err)
			rank := bson.D{{"$topN", bson.D{{"n", 3}, {"sortBy", tc.sort}, {"output", "$_id"}}}}
			cur, err = c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$group", bson.D{{"_id", nil}, {"ids", rank}}}}}, o)
			require.NoError(t, err)
			var groups []struct {
				IDs []int32 `bson:"ids"`
			}
			require.NoError(t, cur.All(ctx, &groups))
			require.Len(t, groups, 1)
			require.Equal(t, tc.want, groups[0].IDs)
		})
	}
}

func TestWindowPartitionKeys(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "k": "z", "a": bson.A{bson.M{"x": 1}}},
		bson.M{"_id": 2, "k": "Á"}, bson.M{"_id": 3, "k": nil}, bson.M{"_id": 4}, bson.M{"_id": 5, "k": "a"},
	})
	require.NoError(t, err)
	type row struct {
		ID    int32 `bson:"_id"`
		Rank  int32 `bson:"r"`
		Dense int32 `bson:"d"`
	}
	run := func(key any, empty bool) ([]row, error) {
		window := bson.M{"partitionBy": key, "sortBy": bson.D{{"_id", 1}}, "output": bson.M{"r": bson.M{"$rank": bson.M{}}, "d": bson.M{"$denseRank": bson.M{}}}}
		match := bson.M{}
		if empty {
			match["_id"] = 99
		}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", match}}, bson.D{{"$setWindowFields", window}}}, options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 1}).SetBatchSize(1))
		if err != nil {
			return nil, err
		}
		var rows []row
		err = cur.All(ctx, &rows)
		return rows, err
	}
	for _, tc := range []struct {
		name string
		key  any
		want []row
	}{
		{"NullMissingAndCollation", "$k", []row{{3, 1, 1}, {4, 2, 2}, {2, 1, 1}, {5, 2, 2}, {1, 1, 1}}},
		{"NestedArray", bson.M{"a": "$a"}, []row{{2, 1, 1}, {3, 2, 2}, {4, 3, 3}, {5, 4, 4}, {1, 1, 1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := run(tc.key, false)
			require.NoError(t, err)
			require.Equal(t, tc.want, rows)
		})
	}
	for _, tc := range []struct {
		name     string
		key      any
		constant bool
	}{
		{"Field", "$a", false}, {"Dotted", "$a.x", false}, {"Computed", bson.A{"$k"}, false},
		{"EmptyArray", bson.A{}, true}, {"Literal", bson.M{"$literal": bson.A{1}}, true}, {"Folded", bson.M{"$concatArrays": bson.A{bson.A{1}, bson.A{2}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, empty := range []bool{false, true} {
				rows, err := run(tc.key, empty)
				if empty && !tc.constant {
					require.NoError(t, err)
					require.Empty(t, rows)
					continue
				}
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, int32(14), ce.Code)
			}
		})
	}
}

func TestWindowShift(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2, "x": nil}, bson.M{"_id": 3, "x": 42}})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("1.0")
	require.NoError(t, err)
	fraction, err := primitive.ParseDecimal128("1.00000000000000000001")
	require.NoError(t, err)
	run := func(spec any, window, empty bool) (bson.A, error) {
		field := bson.M{"$shift": spec}
		if window {
			field["window"] = bson.M{"documents": bson.A{0, 0}}
		}
		w := bson.M{"sortBy": bson.D{{"_id", 1}}, "output": bson.M{"v": field}}
		match := bson.M{}
		if empty {
			match["_id"] = 99
		}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$match", match}}, bson.D{{"$setWindowFields", w}}})
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		if err = cur.All(ctx, &rows); err != nil {
			return nil, err
		}
		var out bson.A
		for _, row := range rows {
			require.Contains(t, row, "v")
			out = append(out, row["v"])
		}
		return out, nil
	}
	t.Run("RemoveDefault", func(t *testing.T) {
		pipeline := bson.A{
			bson.M{"$set": bson.M{"v": 99, "nested": bson.M{"v": 99, "keep": true}}},
			bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{
				"v":        bson.M{"$shift": bson.M{"output": "$x", "by": -1, "default": "$$REMOVE"}},
				"clock":    bson.M{"$shift": bson.M{"output": "$$NOW", "by": 0}},
				"text":     bson.M{"$shift": bson.M{"output": "$missing", "by": 1, "default": bson.M{"$literal": "$$REMOVE"}}},
				"nested.v": bson.M{"$shift": bson.M{"output": "$x", "by": 1, "default": "$$REMOVE"}},
			}}},
		}
		cur, err := c.Aggregate(ctx, pipeline)
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 3)
		require.IsType(t, primitive.DateTime(0), rows[0]["clock"])
		for _, row := range rows {
			require.Equal(t, rows[0]["clock"], row["clock"])
			require.Equal(t, "$$REMOVE", row["text"])
		}
		require.NotContains(t, rows[0], "v")
		require.NotContains(t, rows[1], "v")
		require.Contains(t, rows[2], "v")
		require.Nil(t, rows[2]["v"])
		require.Equal(t, bson.M{"keep": true, "v": nil}, rows[0]["nested"])
		require.Equal(t, bson.M{"keep": true, "v": int32(42)}, rows[1]["nested"])
		require.Equal(t, bson.M{"keep": true}, rows[2]["nested"])
	})
	for _, v := range []any{"$$NOW", "$$USER_ROLES", bson.M{"$subtract": bson.A{"$$NOW", "$$NOW"}}} {
		for _, empty := range []bool{false, true} {
			_, err := run(bson.M{"output": "$x", "by": 1, "default": v}, false, empty)
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, int32(9), ce.Code)
		}
	}
	fallback := bson.M{"$add": bson.A{90, 9}}
	n := int32(99)
	divide := bson.M{"$divide": bson.A{1, 0}}
	for _, tc := range []struct {
		name string
		spec bson.D
		want bson.A
		code int32
	}{
		{"RepeatedOutput", bson.D{{"output", divide}, {"output", "$_id"}, {"by", 0}}, bson.A{int32(1), int32(2), int32(3)}, 0},
		{"RepeatedOffset", bson.D{{"output", "$_id"}, {"by", 0}, {"by", 1}}, bson.A{int32(2), int32(3), nil}, 0},
		{"RepeatedDefault", bson.D{{"output", "$x"}, {"by", 1}, {"default", 3}, {"default", bson.M{"$literal": "$fallback"}}}, bson.A{nil, int32(42), "$fallback"}, 0},
		{"EarlierDynamicDefault", bson.D{{"output", 1}, {"by", 1}, {"default", "$x"}, {"default", 4}}, nil, 9},
		{"EarlierInvalidDefault", bson.D{{"output", 1}, {"by", 1}, {"default", divide}, {"default", 4}}, nil, 2},
		{"EarlierInvalidOffset", bson.D{{"output", 1}, {"by", false}, {"by", 1}}, nil, 9},
		{"EarlierInvalidOutput", bson.D{{"output", bson.M{"$unknown": 1}}, {"output", 1}, {"by", 0}}, nil, 168},
		{"ParseBeforeFolding", bson.D{{"output", divide}, {"by", false}}, nil, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, empty := range []bool{false, true} {
				rows, err := run(tc.spec, false, empty)
				if tc.code != 0 {
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.Equal(t, tc.code, ce.Code)
				} else {
					require.NoError(t, err)
					if empty {
						require.Empty(t, rows)
					} else {
						require.Equal(t, tc.want, rows)
					}
				}
			}
		})
	}
	for _, tc := range []struct {
		name string
		by   any
		want bson.A
	}{
		{"Zero", 0, bson.A{n, nil, int32(42)}},
		{"Previous", -1, bson.A{n, n, nil}},
		{"Decimal", decimal, bson.A{nil, int32(42), n}},
		{"Min", int64(math.MinInt32), bson.A{n, n, n}},
		{"Max", int64(math.MaxInt32), bson.A{n, n, n}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := run(bson.M{"output": "$x", "by": tc.by, "default": fallback}, false, false)
			require.NoError(t, err)
			require.Equal(t, tc.want, rows)
		})
	}
	for _, tc := range []struct {
		name string
		spec bson.M
		code int32
	}{
		{"Extra", bson.M{"by": 1, "output": "$x", "extra": 1}, 9},
		{"Window", bson.M{"by": 1, "output": "$x"}, 9},
		{"Overflow", bson.M{"by": int64(math.MaxInt32) + 1, "output": "$x"}, 9},
		{"Underflow", bson.M{"by": int64(math.MinInt32) - 1, "output": "$x"}, 9},
		{"Fraction", bson.M{"by": fraction, "output": "$x"}, 9},
		{"ComputedOffset", bson.M{"by": fallback, "output": "$x"}, 9},
		{"FieldDefault", bson.M{"by": 0, "output": 1, "default": "$x"}, 9},
		{"RandomDefault", bson.M{"by": 0, "output": 1, "default": bson.M{"$rand": bson.M{}}}, 9},
		{"InvalidDefault", bson.M{"by": 0, "output": 1, "default": bson.M{"$divide": bson.A{1, 0}}}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, empty := range []bool{false, true} {
				_, err := run(tc.spec, tc.name == "Window", empty)
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code)
			}
		})
	}
}

func TestWindowDocumentBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}, bson.M{"_id": 3}})
	require.NoError(t, err)
	decimal, err := primitive.ParseDecimal128("-1.0")
	require.NoError(t, err)
	fraction, err := primitive.ParseDecimal128("-1.00000000000000000001")
	require.NoError(t, err)
	for _, tc := range []struct {
		name     string
		bounds   bson.A
		unsorted bool
		want     []int32
		code     int32
	}{
		{"Decimal", bson.A{decimal, 0}, false, []int32{1, 2, 2}, 0},
		{"Expression", bson.A{"current", bson.M{"$add": bson.A{1, 1}}}, false, []int32{3, 2, 1}, 0},
		{"UnsortedFull", bson.A{"unbounded", "unbounded"}, true, []int32{3, 3, 3}, 0},
		{"EmptyTail", bson.A{1, 1}, false, []int32{1, 1, 0}, 0},
		{"EmptyHead", bson.A{-1, -1}, false, []int32{0, 1, 1}, 0},
		{"Maximum", bson.A{0, int64(math.MaxInt32)}, false, []int32{3, 2, 1}, 0},
		{"Minimum", bson.A{int64(math.MinInt32), 0}, false, []int32{1, 1, 1}, 0},
		{"AboveMinimum", bson.A{int64(math.MinInt32) + 1, 0}, false, []int32{1, 2, 3}, 0},
		{"PastEnd", bson.A{math.MaxInt32, math.MaxInt32}, false, []int32{0, 0, 0}, 0},
		{"Reversed", bson.A{1, -1}, false, nil, 5339900},
		{"ReversedCurrent", bson.A{"current", -1}, true, nil, 5339900},
		{"MissingSort", bson.A{0, 0}, true, nil, 5339901},
		{"MissingSortUnbounded", bson.A{"unbounded", "current"}, true, nil, 5339901},
		{"Fraction", bson.A{fraction, 0}, false, nil, 9},
		{"Overflow", bson.A{0, int64(math.MaxInt32) + 1}, false, nil, 9},
		{"Underflow", bson.A{int64(math.MinInt32) - 1, 0}, false, nil, 9},
		{"Dynamic", bson.A{0, bson.M{"$add": bson.A{"$_id", 1}}}, false, nil, 9},
		{"ComputedString", bson.A{0, bson.M{"$literal": "current"}}, false, nil, 9},
		{"Divide", bson.A{bson.M{"$divide": bson.A{1, 0}}, 0}, false, nil, 2},
		{"Unknown", bson.A{0, bson.M{"$unknown": 1}}, false, nil, 168},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := bson.M{"output": bson.M{"count": bson.M{"$sum": 1, "window": bson.M{"documents": tc.bounds}}}}
			if tc.name == "Minimum" {
				w["output"].(bson.M)["first"] = bson.M{"$first": "$_id", "window": bson.M{"documents": tc.bounds}}
			}
			if !tc.unsorted {
				w["sortBy"] = bson.D{{"_id", 1}}
			}
			cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$setWindowFields", w}}})
			var rows []struct{ Count, First int32 }
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, len(tc.want))
			for i, r := range rows {
				require.Equal(t, tc.want[i], r.Count)
				if tc.name == "Minimum" {
					require.Equal(t, int32(1), r.First)
				}
			}
		})
	}
}

func TestWindowMinimumOffset(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}, bson.M{"_id": 3}})
	require.NoError(t, err)
	field := func(op string, arg any) bson.M {
		return bson.M{op: arg, "window": bson.M{"documents": bson.A{math.MinInt32, 0}}}
	}
	w := bson.M{"sortBy": bson.D{{"_id", 1}}, "output": bson.M{
		"area":   field("$integral", bson.M{"input": "$_id"}),
		"rate":   field("$derivative", bson.M{"input": "$_id"}),
		"cov":    field("$covariancePop", bson.A{"$_id", "$_id"}),
		"sample": field("$covarianceSamp", bson.A{"$_id", "$_id"}),
		"median": field("$median", bson.M{"input": "$_id", "method": "approximate"}),
		"bounds": field("$percentile", bson.M{"input": "$_id", "method": "approximate", "p": bson.A{0, 1}}),
		"first":  field("$firstN", bson.M{"input": "$_id", "n": 2}),
		"top":    field("$topN", bson.M{"output": "$_id", "sortBy": bson.M{"_id": 1}, "n": 2}),
	}}
	cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$setWindowFields", w}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 3)
	for i, row := range rows {
		id := int32(i + 1)
		require.EqualValues(t, 0, row["area"])
		require.EqualValues(t, 0, row["cov"])
		require.Contains(t, row, "sample")
		require.Nil(t, row["sample"])
		if i == 0 {
			require.Nil(t, row["rate"])
		} else {
			require.EqualValues(t, 1, row["rate"])
		}
		require.EqualValues(t, id, row["median"])
		require.Equal(t, bson.A{float64(id), float64(id)}, row["bounds"])
		require.Equal(t, bson.A{id}, row["first"])
		require.Equal(t, bson.A{id}, row["top"])
	}
}

func TestWindowRangeBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "d": time.UnixMilli(1), "v": decimal("1"), "s": "x"},
		bson.M{"_id": 2, "d": time.UnixMilli(2), "v": decimal("1.00000000000000000001"), "s": "x"},
		bson.M{"_id": 3, "d": time.UnixMilli(3), "v": decimal("1.00000000000000000003"), "s": "x"},
	})
	require.NoError(t, err)
	numeric := bson.D{{"_id", 1}}
	dates := bson.D{{"d", 1}}
	add := bson.M{"$add": bson.A{1, 1}}
	for _, tc := range []struct {
		name         string
		sort         bson.D
		lower, upper any
		unit         any
		want         []int32
		code         int32
	}{
		{"Computed", numeric, 0, add, nil, []int32{3, 2, 1}, 0},
		{"ComputedTime", dates, 0, add, "millisecond", []int32{3, 2, 1}, 0},
		{"DecimalKeys", bson.D{{"v", 1}}, 0, decimal("1E-20"), nil, []int32{2, 1, 1}, 0},
		{"DecimalOffset", numeric, 0, decimal("1.5"), nil, []int32{2, 2, 1}, 0},
		{"DecimalTime", dates, 0, decimal("1.0"), "millisecond", []int32{2, 2, 1}, 0},
		{"Infinity", numeric, 0, math.Inf(1), nil, []int32{3, 2, 1}, 0},
		{"LowerNaN", numeric, math.NaN(), 0, nil, []int32{1, 2, 3}, 0},
		{"UpperNaN", numeric, 0, math.NaN(), nil, nil, 5339900},
		{"NoSort", nil, 0, 1, nil, nil, 5339902},
		{"Compound", bson.D{{"_id", 1}, {"s", 1}}, 0, 1, nil, nil, 5339902},
		{"Descending", bson.D{{"_id", -1}}, 0, 1, nil, nil, 8947401},
		{"WrongNumber", bson.D{{"s", 1}}, 0, 1, nil, nil, 5429414},
		{"WrongDate", numeric, 0, 1, "day", nil, 5429513},
		{"Reversed", dates, "current", -1, "day", nil, 5339900},
		{"FractionalTime", dates, 0, decimal("1.00000000000000000001"), "day", nil, 9},
		{"Overflow", dates, 0, int64(math.MaxInt32) + 1, "day", nil, 9},
		{"Unit", dates, 0, 1, "invalid", nil, 9},
		{"UnitType", dates, 0, 1, 1, nil, 9},
		{"Dynamic", numeric, 0, bson.M{"$add": bson.A{"$_id", 1}}, nil, nil, 9},
		{"Unknown", numeric, 0, bson.M{"$unknown": 1}, nil, nil, 168},
		{"Divide", dates, 0, bson.M{"$divide": bson.A{1, 0}}, "day", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := bson.M{"range": bson.A{tc.lower, tc.upper}}
			if tc.unit != nil {
				frame["unit"] = tc.unit
			}
			w := bson.M{"output": bson.M{"count": bson.M{"$sum": 1, "window": frame}}}
			if tc.sort != nil {
				w["sortBy"] = tc.sort
			}
			cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$setWindowFields", w}}})
			var rows []struct{ Count int32 }
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, len(tc.want))
			for i, r := range rows {
				require.Equal(t, tc.want[i], r.Count)
			}
		})
	}

	for _, edge := range []struct {
		name   string
		millis int64
		bounds bson.A
	}{
		{"Upper", math.MaxInt64, bson.A{0, 1}},
		{"Lower", math.MinInt64, bson.A{-1, 0}},
	} {
		for _, unit := range []string{"millisecond", "second", "minute", "hour", "day", "week", "month", "quarter", "year"} {
			t.Run(edge.name+"/"+unit, func(t *testing.T) {
				frame := bson.M{"range": edge.bounds, "unit": unit}
				w := bson.M{"sortBy": bson.D{{"d", 1}}, "output": bson.M{"count": bson.M{"$sum": 1, "window": frame}}}
				cur, err := c.Aggregate(ctx, mongo.Pipeline{
					bson.D{{"$set", bson.M{"d": bson.M{"$toDate": edge.millis}}}},
					bson.D{{"$setWindowFields", w}},
				})
				if err == nil {
					err = cur.All(ctx, &[]bson.M{})
				}
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				code := int32(5166406)
				if unit == "millisecond" {
					code = 159
				}
				require.Equal(t, code, ce.Code)
			})
		}
	}
}

func TestWindowOutputPaths(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	original := bson.M{"b": int32(1), "q": int32(2)}
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "a": original}, bson.M{"_id": 2, "a": bson.A{bson.M{"b": 5}, 6, nil, bson.A{bson.M{"q": 3}}}},
		bson.M{"_id": 3, "a": 4}, bson.M{"_id": 4}, bson.M{"_id": 5, "a": bson.A{}},
	})
	require.NoError(t, err)
	run := func(output bson.D) ([]bson.M, error) {
		w := bson.M{"sortBy": bson.D{{"_id", 1}}, "output": output}
		cur, err := c.Aggregate(ctx, mongo.Pipeline{bson.D{{"$setWindowFields", w}}}, options.Aggregate().SetBatchSize(1))
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	sum := bson.M{"$sum": 1}
	rows, err := run(bson.D{{"a.b", sum}, {"a.c", bson.M{"$rank": bson.M{}}}, {"copy", bson.M{"$first": "$a"}}})
	require.NoError(t, err)
	require.Len(t, rows, 5)
	pair := func(rank int32) bson.M { return bson.M{"b": int32(5), "c": rank} }
	for i, row := range rows {
		require.NotContains(t, row, "a.b")
		require.Equal(t, original, row["copy"])
		require.Equal(t, []any{
			bson.M{"b": int32(5), "q": int32(2), "c": int32(1)},
			bson.A{pair(2), pair(2), pair(2), bson.A{bson.M{"q": int32(3), "b": int32(5), "c": int32(2)}}},
			pair(3), pair(4), bson.A{},
		}[i], row["a"])
	}
	rows, err = run(bson.D{{"a.0.x", sum}})
	require.NoError(t, err)
	require.Equal(t, bson.M{"0": bson.M{"x": int32(5)}}, rows[1]["a"].(bson.A)[1])
	for _, stage := range []string{"$set", "$addFields", "$project"} {
		t.Run(stage, func(t *testing.T) {
			cur, err := c.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$match", bson.M{"_id": 2}}},
				bson.D{{stage, bson.M{"a.b": bson.M{"$literal": 5}}}},
			})
			require.NoError(t, err)
			var got []bson.M
			require.NoError(t, cur.All(ctx, &got))
			require.Len(t, got, 1)
			member := bson.M{"b": int32(5)}
			nested := bson.M{"b": int32(5)}
			if stage != "$project" {
				nested["q"] = int32(3)
			}
			require.Equal(t, bson.A{member, member, member, bson.A{nested}}, got[0]["a"])
		})
	}
	for _, tc := range []struct {
		name   string
		fields []string
		code   int32
	}{
		{"Parent", []string{"a", "a.b"}, 6307900},
		{"Child", []string{"a.b", "a"}, 6307900},
		{"Nested", []string{"a.b", "a.b.c"}, 6307900},
		{"Empty", []string{""}, 40352},
		{"Trailing", []string{"a."}, 40353},
		{"Leading", []string{".a"}, 15998},
		{"Middle", []string{"a..b"}, 15998},
		{"Dollar", []string{"a.$b"}, 16410},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bson.D
			for _, key := range tc.fields {
				output = append(output, bson.E{Key: key, Value: sum})
			}
			_, err := run(output)
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, tc.code, ce.Code)
		})
	}
}

// TestWindowCovarianceRounding checks intermediate rounding as observations
// enter and leave the frame. The final division alone cannot reproduce it.
func TestWindowCovarianceRounding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for _, tc := range []struct {
		name        string
		values      bson.A
		lower       any
		pop, sample bson.A
	}{
		{"LargeGrowing", bson.A{1e16, 1e16 + 2, 1e16 + 4, 1e16 + 6}, "unbounded", bson.A{0., 2., 4., 5.}, bson.A{nil, 4., 6., 20. / 3}},
		{"LargeSliding", bson.A{1e16, 1e16 + 2, 1e16 + 4, 1e16 + 6}, -1, bson.A{0., 2., 2., 2.}, bson.A{nil, 4., 4., 4.}},
		{"IntegerPair", bson.A{int64(1e16), int64(1e16 + 2), int64(1e16 + 4), int64(1e16 + 6)}, -1, bson.A{0., 2., -6.666666666666665, -1.6666666666666652}, bson.A{nil, 4., -13.33333333333333, -3.3333333333333304}},
		{"FractionSliding", bson.A{0.1, 0.2, 0.3, 0.4}, -1, bson.A{0., 0.0024999999999999996, 0.0025000000000000005, 0.0025000000000000074}, bson.A{nil, 0.004999999999999999, 0.005000000000000001, 0.005000000000000015}},
		{"InfinityLeaves", bson.A{1, math.Inf(1), 3, 4, 5}, -1, bson.A{0., 0., 0., 0.25, 0.25}, bson.A{nil, nil, nil, 0.5, 0.5}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for i, x := range tc.values {
				y := x
				if tc.name == "IntegerPair" {
					y = []int{3, 7, -2, 4}[i]
				}
				_, err := c.InsertOne(ctx, bson.M{"series": tc.name, "i": i, "x": x, "y": y})
				require.NoError(t, err)
			}
			for _, kind := range []string{"documents", "range"} {
				output := bson.M{}
				for _, suffix := range []string{"Pop", "Samp"} {
					output[suffix] = bson.M{"$covariance" + suffix: bson.A{"$x", "$y"}, "window": bson.M{kind: bson.A{tc.lower, 0}}}
				}
				cur, err := c.Aggregate(ctx, bson.A{bson.M{"$match": bson.M{"series": tc.name}}, bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"i": 1}, "output": output}}, bson.M{"$sort": bson.M{"i": 1}}})
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cur.All(ctx, &rows))
				require.Len(t, rows, len(tc.values))
				for i, row := range rows {
					require.Contains(t, row, "Samp")
					require.Equal(t, tc.pop[i], row["Pop"], "%s row %d", kind, i)
					require.Equal(t, tc.sample[i], row["Samp"], "%s row %d", kind, i)
				}
			}
		})
	}
}

func TestWindowStatisticsInputs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}})
	require.NoError(t, err)
	run := func(output bson.M, empty bool) ([]bson.M, error) {
		filter := bson.M{}
		if empty {
			filter["_id"] = 0
		}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": output}}, bson.M{"$sort": bson.M{"_id": 1}}}, options.Aggregate().SetLet(bson.M{"factor": 4}))
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	input := bson.M{"$multiply": bson.A{"$_id", "$$factor"}}
	rows, err := run(bson.M{
		"avg":    bson.M{"$expMovingAvg": bson.M{"input": input, "N": 3}},
		"pop":    bson.M{"$covariancePop": bson.A{input, "$_id"}},
		"sample": bson.M{"$covarianceSamp": bson.A{input, "$_id"}},
	}, false)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, 4., rows[0]["avg"])
	require.Equal(t, 6., rows[1]["avg"])
	require.Equal(t, 1., rows[1]["pop"])
	require.Equal(t, 2., rows[1]["sample"])
	// Rebind the input for each outer document, including a different
	// multiplier for the second execution of the same foreign pipeline.
	cur, err := c.Aggregate(ctx, bson.A{
		bson.M{"$lookup": bson.M{
			"from": c.Name(), "as": "results", "let": bson.M{"factor": "$_id"},
			"pipeline": bson.A{
				bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{
					"linear": bson.M{"$linearFill": input},
					"carry":  bson.M{"$locf": input},
					"slope":  bson.M{"$derivative": bson.M{"input": input}, "window": bson.M{"documents": bson.A{-1, 0}}},
					"area":   bson.M{"$integral": bson.M{"input": input}},
					"avg":    bson.M{"$expMovingAvg": bson.M{"input": input, "alpha": 0.5}},
					"pop":    bson.M{"$covariancePop": bson.A{input, "$_id"}},
				}}},
				bson.M{"$match": bson.M{"_id": 2}},
			},
		}},
		bson.M{"$sort": bson.M{"_id": 1}},
	})
	require.NoError(t, err)
	var joined []struct{ Results []bson.M }
	require.NoError(t, cur.All(ctx, &joined))
	require.Len(t, joined, 2)
	for i, outer := range joined {
		require.Len(t, outer.Results, 1)
		require.EqualValues(t, 2*(i+1), outer.Results[0]["linear"])
		require.EqualValues(t, 2*(i+1), outer.Results[0]["carry"])
		require.Equal(t, float64(i+1), outer.Results[0]["slope"])
		require.EqualValues(t, 1.5*float64(i+1), outer.Results[0]["area"])
		require.Equal(t, 1.5*float64(i+1), outer.Results[0]["avg"])
		require.Equal(t, 0.25*float64(i+1), outer.Results[0]["pop"])
	}

	bad := bson.M{"$unknown": 1}
	divide := bson.M{"$divide": bson.A{1, 0}}
	avg := func(input, n any) bson.M { return bson.M{"$expMovingAvg": bson.M{"input": input, "N": n}} }
	for _, tc := range []struct {
		field bson.M
		code  int32
	}{
		{avg(bad, 0), 168}, {avg(divide, 0), 9}, {avg(divide, 2), 2},
		{avg(1, "$$factor"), 9}, {avg(1, bson.M{"$add": bson.A{1, 1}}), 9},
		{bson.M{"$expMovingAvg": bson.M{"input": 1, "alpha": 1}}, 9},
		{bson.M{"$expMovingAvg": bson.M{"input": 1, "N": 1}, "window": bson.M{"documents": bson.A{0, 1}}}, 9},
		{bson.M{"$covariancePop": bson.A{divide, 1}}, 2},
		{bson.M{"$covarianceSamp": bad}, 168},
	} {
		for _, empty := range []bool{false, true} {
			_, err := run(bson.M{"v": tc.field}, empty)
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce, "%v", tc.field)
			require.Equal(t, tc.code, ce.Code, "%v empty=%v: %v", tc.field, empty, err)
		}
	}
}

func TestWindowCalculusInputs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 1, "d": time.Unix(1, 0), "bad": "a"},
		bson.M{"_id": 2, "d": time.Unix(3, 0), "bad": "b"},
	})
	require.NoError(t, err)
	run := func(key string, out bson.M, empty bool) ([]bson.M, error) {
		filter := bson.M{}
		if empty {
			filter["_id"] = 0
		}
		stage := bson.M{"output": out}
		if key != "" {
			stage["sortBy"] = bson.M{key: 1}
		}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}}}, options.Aggregate().SetLet(bson.M{"factor": 4}))
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	field := func(op string, input, unit any) bson.M {
		spec := bson.M{"input": input}
		if unit != nil {
			spec["unit"] = unit
		}
		return bson.M{op: spec, "window": bson.M{"documents": bson.A{-1, 0}}}
	}
	input := bson.M{"$multiply": bson.A{"$_id", "$$factor"}}
	for _, tc := range []struct {
		key         string
		unit        any
		slope, area float64
	}{
		{"_id", nil, 4, 6}, {"d", "second", 2, 12},
	} {
		rows, err := run(tc.key, bson.M{"slope": field("$derivative", input, tc.unit), "area": field("$integral", input, tc.unit), "dates": field("$derivative", "$d", tc.unit)}, false)
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.Nil(t, rows[0]["dates"])
		require.Equal(t, tc.slope, rows[1]["slope"])
		require.EqualValues(t, tc.area, rows[1]["area"])
		require.Equal(t, tc.slope*500, rows[1]["dates"])
	}
	for _, op := range []string{"$derivative", "$integral"} {
		for _, tc := range []struct {
			key             string
			input, unit     any
			deriv, integral int32
			runtime         bool
		}{
			{"_id", input, "month", 5490710, 5490710, false},
			{"_id", input, "$$factor", 9, 9, false},
			{"_id", input, 2, 9, 9, false},
			{"", input, nil, 9, 9, false},
			{"_id", bson.M{"$unknown": 1}, nil, 168, 168, false},
			{"_id", bson.M{"$divide": bson.A{1, 0}}, nil, 2, 2, false},
			{"_id", input, "second", 5624900, 5423901, true},
			{"d", input, nil, 5624901, 5423902, true},
			{"bad", input, nil, 5624902, 5423900, true},
			{"_id", "$missing", nil, 5624903, 5423900, true},
			{"_id", "$bad", nil, 14, 5423900, true},
		} {
			for _, empty := range []bool{false, true} {
				out := bson.M{"v": field(op, tc.input, tc.unit)}
				rows, err := run(tc.key, out, empty)
				if empty && tc.runtime {
					require.NoError(t, err)
					require.Empty(t, rows)
					continue
				}
				want := tc.deriv
				if op == "$integral" {
					want = tc.integral
				}
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce, "%v %v", tc.key, out)
				require.Equal(t, want, ce.Code, "%v %v empty=%v: %v", tc.key, out, empty, err)
			}
		}
	}
}

func TestWindowFillInputs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.M{"_id": 0, "x": 1, "large": 1e308, "dup": 1, "bad": "a"},
		bson.M{"_id": 1, "dup": 1, "bad": "b"},
		bson.M{"_id": 2, "x": nil, "dup": 2, "bad": "c"},
		bson.M{"_id": 3, "x": 2, "large": -1e308, "dup": 3, "bad": "d"},
	})
	require.NoError(t, err)
	run := func(stage, key string, out bson.M, empty bool) ([]bson.M, error) {
		filter := bson.M{}
		if empty {
			filter["_id"] = 100
		}
		config := bson.M{"output": out}
		if key != "" {
			config["sortBy"] = bson.M{key: 1}
		}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{stage: config}, bson.M{"$sort": bson.M{"_id": 1}}}, options.Aggregate().SetLet(bson.M{"scale": 2}))
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	input := bson.M{"$multiply": bson.A{"$x", "$$scale"}}
	for _, stage := range []string{"$setWindowFields", "$fill"} {
		field := func(key string) bson.M {
			if stage == "$fill" {
				return bson.M{"method": "linear"}
			}
			return bson.M{"$linearFill": "$" + key}
		}
		out := bson.M{"x": field("x"), "large": field("large")}
		if stage == "$setWindowFields" {
			out["scaled"] = bson.M{"$linearFill": input}
			out["carried"] = bson.M{"$locf": input}
		}
		rows, err := run(stage, "_id", out, false)
		require.NoError(t, err)
		require.Len(t, rows, 4)
		for i, want := range []float64{1.3333333333333333, 1.6666666666666665} {
			require.Equal(t, want, rows[i+1]["x"])
			require.Equal(t, math.Inf(-1), rows[i+1]["large"])
			if stage == "$setWindowFields" {
				require.Equal(t, want*2, rows[i+1]["scaled"])
				require.EqualValues(t, 2, rows[i+1]["carried"])
			}
		}
		for _, tc := range []struct {
			key, field string
			code       int32
		}{
			{"", "x", 605001}, {"dup", "x", 6050106}, {"bad", "x", 14}, {"_id", "bad", 14},
		} {
			_, err := run(stage, tc.key, bson.M{tc.field: field(tc.field)}, false)
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce, "%s %v", stage, tc)
			require.Equal(t, tc.code, ce.Code, "%s %v: %v", stage, tc, err)
		}
	}
	for _, op := range []string{"$linearFill", "$locf"} {
		for _, tc := range []struct {
			field bson.M
			code  int32
		}{
			{bson.M{op: bson.M{"$divide": bson.A{1, 0}}}, 2},
			{bson.M{op: bson.M{"$unknown": 1}}, 168},
			{bson.M{op: "$x", "window": bson.M{"documents": bson.A{-1, 0}}}, 9},
		} {
			for _, empty := range []bool{false, true} {
				_, err := run("$setWindowFields", "_id", bson.M{"v": tc.field}, empty)
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce, "%v", tc.field)
				require.Equal(t, tc.code, ce.Code, "%v: %v", tc.field, err)
			}
		}
	}
}

func TestWindowAccumulatorInputs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}, bson.M{"_id": 3}})
	require.NoError(t, err)
	recent := !setup.IsMongoDB(t) || mongoVersionAtLeast(t, ctx, c, 9, 0)
	stage := func(output bson.M) bson.M {
		return bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": output}}
	}
	run := func(pipeline bson.A) ([]bson.M, error) {
		cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetLet(bson.M{"levels": bson.A{0, 0.5, 1}, "factor": 4}))
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cur.All(ctx, &rows)
		return rows, err
	}
	input := bson.M{"$multiply": bson.A{"$_id", "$$factor"}}
	percentile := func(input, p any) bson.M {
		return bson.M{"$percentile": bson.M{"input": input, "method": "approximate", "p": p}}
	}
	output := func(p any) bson.M {
		out := bson.M{"median": bson.M{"$median": bson.M{"input": input, "method": "approximate"}}, "levels": percentile(input, p), "unique": bson.M{"$addToSet": input}}
		sliding := percentile(input, p)
		sliding["window"] = bson.M{"documents": bson.A{-1, 0}}
		out["sliding"] = sliding
		if recent {
			out["combined"] = bson.M{"$concatArrays": bson.A{input}}
			out["union"] = bson.M{"$setUnion": bson.A{input}}
			out["merged"] = bson.M{"$mergeObjects": bson.M{"v": input}}
		}
		return out
	}
	check := func(row bson.M, n int32) {
		t.Helper()
		require.Equal(t, float64(2*n), row["median"])
		require.Equal(t, bson.A{float64(n), float64(2 * n), float64(3 * n)}, row["levels"])
		require.Equal(t, bson.A{float64(2 * n), float64(2 * n), float64(3 * n)}, row["sliding"])
		require.ElementsMatch(t, bson.A{n, 2 * n, 3 * n}, row["unique"])
		if recent {
			require.Equal(t, bson.A{n, 2 * n, 3 * n}, row["combined"])
			require.ElementsMatch(t, bson.A{n, 2 * n, 3 * n}, row["union"])
			require.Equal(t, bson.M{"v": 3 * n}, row["merged"])
		}
	}
	rows, err := run(bson.A{stage(output("$$levels")), bson.M{"$match": bson.M{"_id": 3}}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	check(rows[0], 4)
	lookup := func(p any) bson.M {
		return bson.M{"$lookup": bson.M{"from": c.Name(), "as": "joined", "let": bson.M{"factor": "$_id", "local": bson.A{0, 1}}, "pipeline": bson.A{stage(output(p)), bson.M{"$match": bson.M{"_id": 3}}}}}
	}
	rows, err = run(bson.A{lookup(bson.A{0, 0.5, 1})})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		joined := row["joined"].(bson.A)
		require.Len(t, joined, 1)
		check(joined[0].(bson.M), row["_id"].(int32))
	}
	_, err = run(bson.A{lookup("$$local")})
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, int32(7750300), ce.Code)
	for _, tc := range []struct {
		expr any
		code int32
	}{
		{bson.M{"$divide": bson.A{1, 0}}, 2}, {bson.M{"$unknown": 1}, 168},
	} {
		for _, op := range []string{"$median", "$percentile", "$addToSet", "$concatArrays", "$setUnion", "$mergeObjects"} {
			var arg any = tc.expr
			switch op {
			case "$median":
				arg = bson.M{"input": arg, "method": "approximate"}
			case "$percentile":
				arg = bson.M{"input": arg, "method": "approximate", "p": bson.A{0.5}}
			case "$addToSet":
			default:
				if !recent {
					continue
				}
			}
			_, err := run(bson.A{bson.M{"$match": bson.M{"_id": 0}}, stage(bson.M{"v": bson.M{op: arg}})})
			require.ErrorAs(t, err, &ce, "%s", op)
			require.Equal(t, tc.code, ce.Code, "%s %v", op, err)
		}
	}
}

func TestWindowBoundVariables(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}, bson.M{"_id": 3}})
	require.NoError(t, err)
	vars := bson.M{"limits": bson.M{"before": 1, "after": 1}}
	for _, kind := range []string{"documents", "range"} {
		stage := func(bounds bson.A) bson.M {
			return bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{
				"total": bson.M{"$sum": "$_id", "window": bson.M{kind: bounds}},
			}}}
		}
		for _, tc := range []struct {
			name   string
			bounds bson.A
			want   []int32
			code   int32
		}{
			{"Both", bson.A{bson.M{"$multiply": bson.A{-1, "$$limits.before"}}, bson.M{"$add": bson.A{"$$limits.after", 0}}}, []int32{3, 6, 5}, 0},
			{"Current", bson.A{bson.M{"$subtract": bson.A{0, "$$limits.before"}}, "current"}, []int32{1, 3, 5}, 0},
			{"Bare", bson.A{"$$limits.before", 0}, nil, 9},
			{"Unknown", bson.A{bson.M{"$add": bson.A{"$$unknown", 0}}, 0}, nil, 17276},
			{"Literal", bson.A{bson.M{"$literal": "$$limits.before"}, 0}, nil, 9},
			{"Clock", bson.A{bson.M{"$subtract": bson.A{"$$NOW", "$$NOW"}}, 0}, nil, 9},
			{"Field", bson.A{bson.M{"$subtract": bson.A{"$_id", "$$limits.before"}}, 0}, nil, 9},
			{"Reversed", bson.A{bson.M{"$add": bson.A{"$$limits.before", 0}}, 0}, nil, 5339900},
		} {
			t.Run(kind+tc.name, func(t *testing.T) {
				pipeline := bson.A{stage(tc.bounds)}
				cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetLet(vars))
				var rows []struct{ Total int32 }
				if err == nil {
					err = cur.All(ctx, &rows)
				}
				explain := bson.D{{"aggregate", c.Name()}, {"pipeline", pipeline}, {"let", vars}, {"cursor", bson.M{}}}
				planErr := c.Database().RunCommand(ctx, bson.D{{"explain", explain}, {"verbosity", "queryPlanner"}}).Err()
				for _, e := range []error{err, planErr} {
					if tc.code != 0 {
						var ce mongo.CommandError
						require.ErrorAs(t, e, &ce)
						require.Equal(t, tc.code, ce.Code, "%v", e)
					} else {
						require.NoError(t, e)
					}
				}
				if tc.code == 0 {
					require.Len(t, rows, len(tc.want))
					for i, row := range rows {
						require.Equal(t, tc.want[i], row.Total)
					}
				}
			})
		}
		for _, name := range []string{"lookup", "shadow", "facet", "union"} {
			t.Run(kind+name, func(t *testing.T) {
				child := bson.A{stage(bson.A{bson.M{"$subtract": bson.A{0, "$$limits.before"}}, "current"})}
				lookup := bson.M{"from": c.Name(), "as": "results", "pipeline": child}
				pipeline := bson.A{bson.M{"$limit": 1}, bson.M{"$lookup": lookup}}
				switch name {
				case "shadow":
					lookup["let"] = bson.M{"limits": bson.M{"before": 1}}
				case "facet":
					pipeline = bson.A{bson.M{"$facet": bson.M{"results": child}}}
				case "union":
					pipeline = bson.A{bson.M{"$match": bson.M{"_id": 0}}, bson.M{"$unionWith": bson.M{"coll": c.Name(), "pipeline": child}}}
				}
				explain := bson.D{{"aggregate", c.Name()}, {"pipeline", pipeline}, {"let", vars}, {"cursor", bson.M{}}}
				planErr := c.Database().RunCommand(ctx, bson.D{{"explain", explain}, {"verbosity", "queryPlanner"}}).Err()
				cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetLet(vars))
				if name == "shadow" {
					for _, e := range []error{err, planErr} {
						var ce mongo.CommandError
						require.ErrorAs(t, e, &ce)
						require.Equal(t, int32(9), ce.Code)
					}
					return
				}
				require.NoError(t, planErr)
				require.NoError(t, err)
				type row struct{ Total int32 }
				var rows []row
				if name == "union" {
					require.NoError(t, cur.All(ctx, &rows))
				} else {
					var outer []struct{ Results []row }
					require.NoError(t, cur.All(ctx, &outer))
					require.Len(t, outer, 1)
					rows = outer[0].Results
				}
				require.Equal(t, []row{{1}, {3}, {5}}, rows)
			})
		}
		_, err := c.Aggregate(ctx, bson.A{bson.M{"$lookup": bson.M{"from": c.Name(), "as": "results", "let": bson.M{"local": -1}, "pipeline": bson.A{stage(bson.A{bson.M{"$add": bson.A{"$$local", 0}}, 0})}}}})
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, int32(9), ce.Code)
	}
}

func TestWindowExtrema(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	dec, err := primitive.ParseDecimal128("1.0")
	require.NoError(t, err)
	a, b := int32(1), int64(1)
	_, err = c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2, "x": nil}, bson.M{"_id": 3, "x": a}, bson.M{"_id": 4, "x": b}, bson.M{"_id": 5, "x": dec}, bson.M{"_id": 6}, bson.M{"_id": 7, "x": 3}, bson.M{"_id": 8, "x": 0}})
	require.NoError(t, err)
	t.Run("CollatedTies", func(t *testing.T) {
		field := func(op string, start any) bson.M {
			return bson.M{op: bson.M{"input": "$word", "n": 2}, "window": bson.M{"documents": bson.A{start, 0}}}
		}
		pipeline := bson.A{
			bson.M{"$match": bson.M{"_id": bson.M{"$lte": 3}}},
			bson.M{"$set": bson.M{"word": bson.M{"$arrayElemAt": bson.A{bson.A{"", "RED", "Red", "red"}, "$_id"}}}},
			bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{
				"large": field("$maxN", -2), "small": field("$minN", -2), "growing": field("$maxN", "unbounded"),
			}}},
		}
		cur, err := c.Aggregate(ctx, pipeline, options.Aggregate().SetCollation(&options.Collation{Locale: "en", Strength: 2}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, 3)
		require.Equal(t, bson.A{"red", "Red"}, rows[2]["large"])
		require.Equal(t, bson.A{"RED", "Red"}, rows[2]["small"])
		require.Equal(t, bson.A{"Red", "RED"}, rows[2]["growing"])
	})
	for _, kind := range []string{"documents", "range"} {
		t.Run(kind, func(t *testing.T) {
			field := func(op string, start, end any) bson.M {
				return bson.M{op: "$x", "window": bson.M{kind: bson.A{start, end}}}
			}
			output := bson.M{"low": field("$min", -2, 0), "high": field("$max", -2, 0), "running": field("$max", "unbounded", 0), "ahead": field("$max", 1, 2)}
			for _, tc := range []struct {
				name, op string
				start    any
				n        int
			}{
				{"small", "$minN", -2, 2}, {"large", "$maxN", -2, 2}, {"growing", "$maxN", "unbounded", 2}, {"single", "$maxN", -2, 1},
			} {
				output[tc.name] = bson.M{tc.op: bson.M{"input": "$x", "n": tc.n}, "window": bson.M{kind: bson.A{tc.start, 0}}}
			}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": output}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			for key, want := range map[string]bson.A{
				"small":   {bson.A{}, bson.A{}, bson.A{a}, bson.A{a, b}, bson.A{a, b}, bson.A{b, dec}, bson.A{dec, int32(3)}, bson.A{int32(0), int32(3)}},
				"large":   {bson.A{}, bson.A{}, bson.A{a}, bson.A{b, a}, bson.A{dec, b}, bson.A{dec, b}, bson.A{int32(3), dec}, bson.A{int32(3), int32(0)}},
				"growing": {bson.A{}, bson.A{}, bson.A{a}, bson.A{b, a}, bson.A{b, a}, bson.A{b, a}, bson.A{int32(3), b}, bson.A{int32(3), b}},
				"single":  {bson.A{}, bson.A{}, bson.A{a}, bson.A{b}, bson.A{dec}, bson.A{dec}, bson.A{int32(3)}, bson.A{int32(3)}},
				"low":     {nil, nil, a, a, a, b, dec, int32(0)},
				"high":    {nil, nil, a, b, dec, dec, int32(3), int32(3)},
				"running": {nil, nil, a, a, a, a, int32(3), int32(3)},
				"ahead":   {a, b, dec, dec, int32(3), int32(3), int32(0), nil},
			} {
				var got bson.A
				for _, row := range rows {
					require.Contains(t, row, key)
					got = append(got, row[key])
				}
				require.Equal(t, want, got, key)
			}
		})
	}
}

func TestWindowRankTies(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	var docs []any
	for i, score := range []int{1, 1, 1, 2, 1} {
		docs = append(docs, bson.M{"_id": i + 1, "score": score})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	rank := func(op string) bson.M {
		spec := bson.M{"sortBy": bson.M{"score": 1}, "output": "$_id"}
		if op == "$topN" || op == "$bottomN" {
			spec["n"] = 2
		}
		return bson.M{op: spec}
	}
	cur, err := c.Aggregate(ctx, bson.A{bson.M{"$sort": bson.M{"_id": 1}}, bson.M{"$group": bson.M{"_id": nil, "pair": rank("$bottomN"), "first": rank("$top")}}})
	require.NoError(t, err)
	var groups []bson.M
	require.NoError(t, cur.All(ctx, &groups))
	require.Equal(t, []bson.M{{"_id": nil, "pair": bson.A{int32(2), int32(4)}, "first": int32(1)}}, groups)
	for _, kind := range []string{"documents", "range"} {
		t.Run(kind, func(t *testing.T) {
			field := func(op string, start any) bson.M {
				f := rank(op)
				f["window"] = bson.M{kind: bson.A{start, 0}}
				return f
			}
			output := bson.M{"top": field("$top", -2), "bottom": field("$bottom", -2), "topN": field("$topN", -2), "bottomN": field("$bottomN", -2), "last": field("$bottom", "unbounded"), "pair": field("$bottomN", "unbounded")}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": bson.M{"sortBy": bson.M{"_id": 1}, "output": output}}})
			require.NoError(t, err)
			var rows []struct {
				Top, Bottom, Last   int32
				TopN, BottomN, Pair []int32
			}
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 5)
			for i, row := range rows {
				require.Equal(t, []int32{1, 1, 1, 2, 3}[i], row.Top)
				require.Equal(t, []int32{1, 2, 3, 4, 4}[i], row.Bottom)
				require.Equal(t, []int32{1, 1, 1, 4, 4}[i], row.Last)
				require.Equal(t, [][]int32{{1}, {1, 2}, {1, 2}, {2, 3}, {3, 5}}[i], row.TopN)
				require.Equal(t, [][]int32{{1}, {1, 2}, {2, 3}, {3, 4}, {5, 4}}[i], row.BottomN)
				require.Equal(t, [][]int32{{1}, {1, 2}, {1, 2}, {2, 4}, {2, 4}}[i], row.Pair)
			}
		})
	}
}

// TestWindowSelectionInputs verifies that an expression belongs to a row
// even when several frames include that row. No random value is predicted.
func TestWindowSelectionInputs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	var docs []any
	for i := 1; i <= 6; i++ {
		docs = append(docs, bson.M{"_id": i, "part": (i - 1) / 3})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	n, err := primitive.ParseDecimal128("9223372036854775807")
	require.NoError(t, err)
	ops := []string{"$firstN", "$lastN", "$minN", "$maxN", "$topN", "$bottomN", "$top", "$bottom", "$push", "$addToSet"}
	if !setup.IsMongoDB(t) || mongoVersionAtLeast(t, ctx, c, 9, 0) {
		ops = append(ops, "$concatArrays", "$setUnion")
	}
	for _, op := range ops {
		t.Run(op, func(t *testing.T) {
			v := bson.D{{"id", "$_id"}, {"sample", bson.M{"$rand": bson.M{}}}}
			var arg any = v
			switch op {
			case "$firstN", "$lastN", "$minN", "$maxN":
				arg = bson.M{"input": v, "n": "$$count"}
			case "$top", "$bottom", "$topN", "$bottomN":
				cfg := bson.M{"output": v, "sortBy": bson.M{"_id": 1}}
				if op == "$topN" || op == "$bottomN" {
					cfg["n"] = "$$count"
				}
				arg = cfg
			case "$concatArrays", "$setUnion":
				arg = bson.A{v}
			}
			output := bson.M{"whole": bson.M{op: arg}}
			for name, bounds := range map[string]bson.M{
				"recent":  {"documents": bson.A{-1, "current"}},
				"future":  {"range": bson.A{0, 1}},
				"growing": {"documents": bson.A{"unbounded", "current"}},
			} {
				output[name] = bson.M{op: arg, "window": bounds}
			}
			stage := bson.M{"partitionBy": "$part", "sortBy": bson.M{"_id": 1}, "output": output}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}}}, options.Aggregate().SetLet(bson.M{"count": n}))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 6)
			for name := range output {
				seen := map[int32]float64{}
				for i, row := range rows {
					lo, hi := max(i-1, i/3*3), i
					if name == "future" {
						lo, hi = i, min(i+1, i/3*3+2)
					}
					if name == "growing" {
						lo = i / 3 * 3
					}
					if name == "whole" {
						lo, hi = i/3*3, i/3*3+2
					}
					if op == "$top" {
						hi = lo
					}
					if op == "$bottom" {
						lo = hi
					}
					values, ok := row[name].(bson.A)
					if !ok {
						values = bson.A{row[name]}
					}
					require.Len(t, values, hi-lo+1)
					var ids, want []int32
					for j := lo; j <= hi; j++ {
						want = append(want, int32(j+1))
					}
					for _, raw := range values {
						item := raw.(bson.M)
						id, sample := item["id"].(int32), item["sample"].(float64)
						ids = append(ids, id)
						if prev, ok := seen[id]; ok {
							require.Equal(t, prev, sample, "%s row %d", name, id)
						}
						seen[id] = sample
					}
					require.ElementsMatch(t, want, ids)
				}
			}
		})
	}

	// The first row never contributes to a forward-only frame.
	divide := bson.M{"$divide": bson.A{1, bson.M{"$subtract": bson.A{"$_id", 1}}}}
	for _, lower := range []int{1, 0} {
		field := bson.M{"$firstN": bson.M{"input": divide, "n": 2}, "window": bson.M{"documents": bson.A{lower, 2}}}
		stage := bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{"result": field}}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}})
		var rows []bson.M
		if err == nil {
			err = cur.All(ctx, &rows)
		}
		if lower == 0 {
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.EqualValues(t, 2, cmdErr.Code)
			continue
		}
		require.NoError(t, err)
		require.Len(t, rows, 6)
		require.Equal(t, bson.A{1.0, 0.5}, rows[0]["result"])
		require.Equal(t, bson.A{}, rows[5]["result"])
	}
}

// TestWindowNumericInputs checks that growing frames reuse earlier operands.
// Only the first two rows contribute numbers, so the result must stabilize.
func TestWindowNumericInputs(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	var docs []any
	for i := 0; i < 8; i++ {
		docs = append(docs, bson.M{"_id": i, "part": i / 4, "k": i % 4 / 2})
	}
	_, err := c.InsertMany(ctx, docs)
	require.NoError(t, err)
	for _, op := range []string{"$sum", "$avg", "$stdDevPop", "$stdDevSamp", "$median", "$percentile"} {
		t.Run(op, func(t *testing.T) {
			input := bson.M{"$cond": bson.A{bson.M{"$eq": bson.A{"$k", 0}}, bson.M{"$rand": bson.M{}}, nil}}
			if op == "$median" || op == "$percentile" {
				input = bson.M{"input": input, "method": "approximate"}
				if op == "$percentile" {
					input["p"] = bson.A{0, 0.5, 1}
				}
			}
			out := bson.M{
				"whole":   bson.M{op: input},
				"growing": bson.M{op: input, "window": bson.M{"documents": bson.A{"unbounded", "current"}}},
				"peers":   bson.M{op: input, "window": bson.M{"range": bson.A{"unbounded", 0}}},
			}
			stage := bson.M{"partitionBy": "$part", "sortBy": bson.M{"k": 1}, "output": out}
			cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 8)
			for start := 0; start < len(rows); start += 4 {
				for _, name := range []string{"whole", "growing", "peers"} {
					first := start
					if name == "growing" {
						first++
					}
					if op == "$percentile" {
						require.IsType(t, bson.A{}, rows[first][name])
						require.Len(t, rows[first][name], 3)
						for _, value := range rows[first][name].(bson.A) {
							require.IsType(t, float64(0), value)
						}
					} else {
						require.IsType(t, float64(0), rows[first][name])
					}
					for j := first + 1; j < start+4; j++ {
						require.Equal(t, rows[first][name], rows[j][name], "%s frame row %d", name, j)
					}
				}
			}
		})
	}
	t.Run("MixedTypes", func(t *testing.T) {
		decimal := func(s string) primitive.Decimal128 {
			d, err := primitive.ParseDecimal128(s)
			require.NoError(t, err)
			return d
		}
		input := bson.A{nil, int32(1), int64(2), decimal("3.00"), 0.5, nil, decimal("1.00")}
		var rowsIn bson.A
		for i, v := range input {
			rowsIn = append(rowsIn, bson.M{"i": i, "v": v})
		}
		field := func(op string) bson.M {
			return bson.M{op: "$v", "window": bson.M{"documents": bson.A{"unbounded", "current"}}}
		}
		stage := bson.M{"sortBy": bson.M{"i": 1}, "output": bson.M{"s": field("$sum"), "a": field("$avg")}}
		cur, err := c.Database().Aggregate(ctx, bson.A{bson.M{"$documents": rowsIn}, bson.M{"$setWindowFields": stage}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Len(t, rows, len(input))
		sums := bson.A{int32(0), int32(1), int64(3), decimal("6.00"), decimal("6.50"), decimal("6.50"), decimal("7.50")}
		averages := bson.A{nil, 1.0, 1.5, decimal("2.00"), decimal("1.625"), decimal("1.625"), decimal("1.50")}
		for i, row := range rows {
			require.Equal(t, sums[i], row["s"], "sum at row %d", i)
			require.Equal(t, averages[i], row["a"], "average at row %d", i)
		}
	})
	// A negative upper offset leaves the last input outside every frame.
	for _, end := range []int{-1, 0} {
		divide := bson.M{"$divide": bson.A{1, bson.M{"$subtract": bson.A{7, "$_id"}}}}
		field := bson.M{"$sum": divide, "window": bson.M{"documents": bson.A{"unbounded", end}}}
		stage := bson.M{"sortBy": bson.M{"_id": 1}, "output": bson.M{"total": field}}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}})
		var rows []bson.M
		if err == nil {
			err = cur.All(ctx, &rows)
		}
		if end == 0 {
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.EqualValues(t, 2, ce.Code)
			continue
		}
		require.NoError(t, err)
		require.Len(t, rows, 8)
		require.Equal(t, int32(0), rows[0]["total"])
		require.Equal(t, 1.0/7, rows[1]["total"])
	}
}

// TestWindowPercentileGrowth covers empty frames, ignored samples and
// successive reads of a digest after it starts compacting observations.
func TestWindowPercentileGrowth(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	decimal, err := primitive.ParseDecimal128("1.2")
	require.NoError(t, err)
	values := []any{nil, math.NaN(), decimal, 4, math.Inf(1), math.NaN(), math.Inf(-1)}
	var docs []any
	for i, v := range values {
		docs = append(docs, bson.M{"_id": i, "v": v, "part": 0})
	}
	for i := 1; i <= 500; i++ {
		docs = append(docs, bson.M{"_id": i + 10, "v": i, "part": 1})
	}
	_, err = c.InsertMany(ctx, docs)
	require.NoError(t, err)
	field := func(op string, end any) bson.M {
		spec := bson.M{"input": "$v", "method": "approximate"}
		if op == "$percentile" {
			spec["p"] = bson.A{0, 0.5, 1}
		}
		return bson.M{op: spec, "window": bson.M{"documents": bson.A{"unbounded", end}}}
	}
	stage := bson.M{"partitionBy": "$part", "sortBy": bson.M{"_id": 1}, "output": bson.M{
		"p": field("$percentile", "current"), "previous": field("$percentile", -1), "m": field("$median", "current"),
	}}
	cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}, bson.M{"$sort": bson.M{"_id": 1}}})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, len(docs))
	empty := bson.A{nil, nil, nil}
	want := []bson.A{empty, empty, {1.2, 1.2, 1.2}, {1.2, 1.2, 4.0}, {1.2, 4.0, math.Inf(1)}, {1.2, 4.0, math.Inf(1)}, {math.Inf(-1), 1.2, math.Inf(1)}}
	for i, row := range rows {
		previous := any(empty)
		if i != 0 && i != len(values) {
			previous = rows[i-1]["p"]
		}
		require.Equal(t, previous, row["previous"], "row %d", i)
		sample := row["p"].(bson.A)
		require.Equal(t, sample[1], row["m"])
		if i < len(want) {
			require.Equal(t, want[i], sample)
			continue
		}
		count := i - len(values) + 1
		require.Equal(t, 1.0, sample[0])
		require.Equal(t, float64(count), sample[2])
		require.InDelta(t, float64((count+1)/2), sample[1], math.Max(1, 0.03*float64(count)))
	}
}

// TestWindowCovarianceFrames checks that only contributing rows evaluate the pair.
func TestWindowCovarianceFrames(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"k": 1}, bson.M{"k": 2}, bson.M{"k": 3}})
	require.NoError(t, err)
	for _, op := range []string{"$covariancePop", "$covarianceSamp"} {
		var single any = 0.0
		two := -0.125
		if op == "$covarianceSamp" {
			single = nil
			two = -0.25
		}
		for _, kind := range []string{"documents", "range"} {
			for _, tc := range []struct {
				name   string
				bounds bson.A
				bad    int
				want   bson.A
			}{
				{"previous", bson.A{"unbounded", -1}, 3, bson.A{nil, single, two}},
				{"following", bson.A{1, 2}, 1, bson.A{two, single, nil}},
				{"empty", bson.A{4, 5}, 1, bson.A{nil, nil, nil}},
				{"included", bson.A{1, 2}, 3, nil},
			} {
				t.Run(op+"/"+kind+"/"+tc.name, func(t *testing.T) {
					x := bson.M{"$divide": bson.A{1, bson.M{"$subtract": bson.A{"$k", tc.bad}}}}
					v := bson.M{op: bson.A{x, "$k"}, "window": bson.M{kind: tc.bounds}}
					stage := bson.M{"sortBy": bson.M{"k": 1}, "output": bson.M{"v": v}}
					cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}})
					var rows []bson.M
					if err == nil {
						err = cur.All(ctx, &rows)
					}
					if tc.want == nil {
						var ce mongo.CommandError
						require.ErrorAs(t, err, &ce)
						require.EqualValues(t, 2, ce.Code)
						return
					}
					require.NoError(t, err)
					require.Len(t, rows, len(tc.want))
					for i, value := range tc.want {
						require.Contains(t, rows[i], "v")
						require.Equal(t, value, rows[i]["v"])
					}
				})
			}
		}
	}
}

// TestWindowCalculusFrames checks sort key validation at document frame boundaries.
func TestWindowCalculusFrames(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.M{"tail": 1, "head": 1}, bson.M{"tail": 2, "head": 2}, bson.M{"tail": "bad", "head": nil}})
	require.NoError(t, err)
	for _, op := range []string{"$integral", "$derivative"} {
		var single any = 0.0
		two, code := 1.0, 5423900
		if op == "$derivative" {
			single = nil
			two, code = 0, 5624902
		}
		for _, tc := range []struct {
			name, key string
			bounds    bson.A
			want      bson.A
		}{
			{"previous", "tail", bson.A{"unbounded", -1}, bson.A{nil, single, two}},
			{"following", "head", bson.A{1, 2}, bson.A{two, single, nil}},
			{"empty", "tail", bson.A{4, 5}, bson.A{nil, nil, nil}},
			{"includedTail", "tail", bson.A{1, 2}, nil},
			{"includedHead", "head", bson.A{"unbounded", -1}, nil},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				v := bson.M{op: bson.M{"input": 1}, "window": bson.M{"documents": tc.bounds}}
				stage := bson.M{"sortBy": bson.M{tc.key: 1}, "output": bson.M{"v": v}}
				cur, err := c.Aggregate(ctx, bson.A{bson.M{"$setWindowFields": stage}})
				var rows []bson.M
				if err == nil {
					err = cur.All(ctx, &rows)
				}
				if tc.want == nil {
					var ce mongo.CommandError
					require.ErrorAs(t, err, &ce)
					require.EqualValues(t, code, ce.Code)
					return
				}
				require.NoError(t, err)
				require.Len(t, rows, len(tc.want))
				for i, value := range tc.want {
					require.Contains(t, rows[i], "v")
					require.EqualValues(t, value, rows[i]["v"])
				}
			})
		}
	}
}
