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

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateDensify(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	jan := time.Date(2024, time.January, 31, 0, 0, 0, 0, time.UTC)
	mar := time.Date(2024, time.March, 31, 0, 0, 0, 0, time.UTC)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "a1", "group": bson.M{"device": "a"}, "seq": 1, "other": true},
		bson.M{"_id": "a5", "group": bson.M{"device": "a"}, "seq": 5},
		bson.M{"_id": "b3", "group": bson.M{"device": "b"}, "seq": 3},
		bson.M{"_id": "b7", "group": bson.M{"device": "b"}, "seq": 7},
		bson.M{"_id": "missing", "group": bson.M{"device": "b"}},
		bson.M{"_id": "jan", "date": jan},
		bson.M{"_id": "mar", "date": mar},
		bson.M{"_id": "big", "big": int64(math.MaxInt64 - 2)},
	})
	require.NoError(t, err)

	densify := func(filter, spec bson.M) ([]bson.M, error) {
		cursor, err := collection.Aggregate(ctx, []bson.M{{"$match": filter}, {"$densify": spec}})
		if err != nil {
			return nil, err
		}
		var rows []bson.M
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	t.Run("partition scopes", func(t *testing.T) {
		for _, tc := range []struct {
			bounds any
			wantA  []int32
			wantB  []int32
		}{
			{"partition", []int32{3}, []int32{5}},
			{"full", []int32{3, 7}, []int32{1, 5}},
			{bson.A{int32(1), int32(7)}, []int32{3}, []int32{1, 5}},
			{bson.A{int32(4), int32(4)}, nil, nil},
		} {
			rows, err := densify(bson.M{"group": bson.M{"$exists": true}}, bson.M{
				"field": "seq", "partitionByFields": bson.A{"group.device"},
				"range": bson.M{"step": int32(2), "bounds": tc.bounds},
			})
			require.NoError(t, err)
			generated := make(map[string][]int32)
			var original int
			for _, row := range rows {
				if _, exists := row["_id"]; exists {
					original++
					if row["_id"] == "a1" {
						require.Equal(t, true, row["other"])
					}
					continue
				}
				require.Len(t, row, 2)
				group := row["group"].(bson.M)
				generated[group["device"].(string)] = append(generated[group["device"].(string)], row["seq"].(int32))
			}
			require.Equal(t, 5, original, "preserve documents outside the bounds and without the field")
			require.ElementsMatch(t, tc.wantA, generated["a"])
			require.ElementsMatch(t, tc.wantB, generated["b"])
		}
	})
	t.Run("calendar months", func(t *testing.T) {
		rows, err := densify(bson.M{"date": bson.M{"$exists": true}}, bson.M{
			"field": "date", "range": bson.M{"step": 1, "unit": "month", "bounds": "full"},
		})
		require.NoError(t, err)
		var dates []primitive.DateTime
		for _, row := range rows {
			if _, existing := row["_id"]; !existing {
				dates = append(dates, row["date"].(primitive.DateTime))
			}
		}
		require.Equal(t, []primitive.DateTime{
			primitive.NewDateTimeFromTime(time.Date(2024, time.February, 29, 0, 0, 0, 0, time.UTC)),
			primitive.NewDateTimeFromTime(time.Date(2024, time.March, 29, 0, 0, 0, 0, time.UTC)),
		}, dates)
	})
	t.Run("int64 precision near the upper limit", func(t *testing.T) {
		rows, err := densify(bson.M{"big": bson.M{"$exists": true}}, bson.M{
			"field": "big", "range": bson.M{
				"step": int64(1), "bounds": bson.A{int64(math.MaxInt64 - 2), int64(math.MaxInt64)},
			},
		})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.Equal(t, int64(math.MaxInt64-1), rows[1]["big"])
	})
	t.Run("invalid specification and input", func(t *testing.T) {
		for _, tc := range []struct {
			field     string
			rangeSpec bson.M
			want      string
		}{
			{"seq", bson.M{"step": 0, "bounds": "full"}, "positive finite"},
			{"seq", bson.M{"step": 1, "bounds": "partition"}, "partitionByFields"},
			{"seq", bson.M{"step": int64(1), "bounds": bson.A{int32(1), int32(5)}}, "same BSON type"},
			{"date", bson.M{"step": 1, "bounds": "full"}, "matching range.unit"},
			{"date", bson.M{"step": 0.5, "unit": "day", "bounds": "full"}, "positive integer"},
		} {
			_, err := densify(bson.M{}, bson.M{"field": tc.field, "range": tc.rangeSpec})
			require.ErrorContains(t, err, tc.want)
		}
	})
}

func TestAggregateDecimalDensify(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	const day = 86_400_000
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": 0, "tiny": decimal("1E-6176"), "mixed": 1, "date": primitive.DateTime(0)},
		bson.M{"_id": 1, "large": decimal("1E+400"), "mixed": decimal("2.5"), "date": primitive.DateTime(5 * day)},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		field string
		spec  bson.M
		want  []any
	}{
		{"tiny", bson.M{"step": decimal("1E-6176"), "bounds": bson.A{decimal("1E-6176"), decimal("4E-6176")}},
			[]any{decimal("2E-6176"), decimal("3E-6176")}},
		{"large", bson.M{"step": decimal("1E+400"), "bounds": bson.A{decimal("1E+400"), decimal("4E+400")}},
			[]any{decimal("2E+400"), decimal("3E+400")}},
		{"mixed", bson.M{"step": decimal("0.5"), "bounds": "full"},
			[]any{decimal("1.5"), decimal("2.0")}},
		{"date", bson.M{"step": decimal("2.00"), "bounds": "full", "unit": "day"},
			[]any{primitive.DateTime(2 * day), primitive.DateTime(4 * day)}},
	} {
		t.Run(tc.field, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{tc.field: bson.M{"$exists": true}}},
				bson.M{"$densify": bson.M{"field": tc.field, "range": tc.spec}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			var generated []any
			for _, row := range rows {
				if _, existing := row["_id"]; !existing {
					generated = append(generated, row[tc.field])
				}
			}
			// Compare Decimal128 values exactly while allowing equivalent exponents.
			normalize := func(values []any) []any {
				result := make([]any, len(values))
				for i, value := range values {
					if d, ok := value.(primitive.Decimal128); ok {
						rat, ok := new(big.Rat).SetString(d.String())
						require.True(t, ok)
						result[i] = rat.RatString()
					} else {
						result[i] = value
					}
				}
				return result
			}
			require.ElementsMatch(t, normalize(tc.want), normalize(generated))
		})
	}
}

func TestAggregateDensifyExplicitRangeEdgeCases(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "missing", "part": "metadata"},
		bson.M{"_id": "null", "x": nil, "part": "metadata"},
		bson.M{"_id": "first", "x": int32(1), "part": "observations"},
		bson.M{"_id": "offGrid", "x": 2.5, "part": "observations"},
		bson.M{"_id": "next", "x": int32(5), "part": "observations"},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name      string
		filter    bson.M
		partition bool
		bounds    any
		generated []int32
		originals []string
	}{
		{"emptyExplicit", bson.M{"part": "absent"}, false, bson.A{1, 7}, []int32{1, 3, 5}, nil},
		{"emptyEqualBounds", bson.M{"part": "absent"}, false, bson.A{1, 1}, nil, nil},
		{"emptyFull", bson.M{"part": "absent"}, false, "full", nil, nil},
		{"emptyPartitioned", bson.M{"part": "absent"}, true, bson.A{1, 7}, nil, nil},
		{"nullOnly", bson.M{"part": "metadata"}, false, bson.A{1, 7}, []int32{1, 3, 5}, []string{"missing", "null"}},
		{"nullOnlyPartitioned", bson.M{"part": "metadata"}, true, bson.A{1, 7}, nil, []string{"missing", "null"}},
		{"offGrid", bson.M{"part": "observations"}, false, bson.A{1, 7}, []int32{3}, []string{"first", "offGrid", "next"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{"field": "x", "range": bson.M{"step": 2, "bounds": tc.bounds}}
			if tc.partition {
				spec["partitionByFields"] = bson.A{"part"}
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": tc.filter}, bson.M{"$densify": spec},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			var generated []int32
			var originals []string
			for _, row := range rows {
				if id, ok := row["_id"].(string); ok {
					originals = append(originals, id)
				} else {
					x, ok := row["x"].(int32)
					require.True(t, ok)
					generated = append(generated, x)
				}
			}
			require.Equal(t, tc.generated, generated)
			require.ElementsMatch(t, tc.originals, originals)
		})
	}
}
