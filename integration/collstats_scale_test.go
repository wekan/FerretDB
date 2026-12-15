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

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestCollectionStatsScale(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"payload", "example"}})
	require.NoError(t, err)

	type stats struct {
		Factor any   `bson:"scaleFactor"`
		Size   int64 `bson:"size"`
	}
	commandStats := func(scale bson.D) (stats, error) {
		command := append(bson.D{{"collStats", collection.Name()}}, scale...)
		var result stats
		err := collection.Database().RunCommand(ctx, command).Decode(&result)
		return result, err
	}
	stageStats := func(scale bson.D) (stats, error) {
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$collStats": bson.M{"storageStats": scale}}})
		if err != nil {
			return stats{}, err
		}
		var rows []struct {
			Storage stats `bson:"storageStats"`
		}
		if err = cursor.All(ctx, &rows); err != nil {
			return stats{}, err
		}
		require.Len(t, rows, 1)
		return rows[0].Storage, nil
	}

	for _, target := range []struct {
		name  string
		field string
		types string
		read  func(bson.D) (stats, error)
	}{
		{"Command", "collStats.scale", "long, int, double, decimal", commandStats},
		{"Stage", "$collStats.storageStats.scale", "decimal, double, int, long", stageStats},
	} {
		t.Run(target.name, func(t *testing.T) {
			base, err := target.read(bson.D{})
			require.NoError(t, err)
			require.Equal(t, int32(1), base.Factor)
			require.Positive(t, base.Size)

			for _, tc := range []struct {
				name  string
				scale any
				want  int32
			}{
				{"ExplicitNull", nil, 1},
				{"Fraction", 3.8, 3},
				{"LongOverflow", int64(math.MaxInt64), math.MaxInt32},
				{"FloatOverflow", 2147483648.5, math.MaxInt32},
				{"Infinity", math.Inf(1), math.MaxInt32},
			} {
				t.Run(tc.name, func(t *testing.T) {
					got, err := target.read(bson.D{{"scale", tc.scale}})
					require.NoError(t, err)
					require.Equal(t, tc.want, got.Factor)
					require.Equal(t, base.Size/int64(tc.want), got.Size)
				})
			}

			const rangeError = "BSON field 'scale' value must be >= 1, actual value '%d'"
			for _, tc := range []struct {
				name    string
				scale   any
				code    int32
				message string
			}{
				{"Zero", int32(0), 2, fmt.Sprintf(rangeError, 0)},
				{"PositiveSubunit", 0.5, 2, fmt.Sprintf(rangeError, 0)},
				{"NegativeSubunit", -0.5, 2, fmt.Sprintf(rangeError, 0)},
				{"NegativeFraction", -4.7, 2, fmt.Sprintf(rangeError, -4)},
				{"NaN", math.NaN(), 2, fmt.Sprintf(rangeError, 0)},
				{"NegativeInfinity", math.Inf(-1), 2, fmt.Sprintf(rangeError, math.MinInt32)},
				{"NegativeLongOverflow", int64(math.MinInt64), 2, fmt.Sprintf(rangeError, math.MinInt32)},
				{"Nonnumeric", "1", 14, fmt.Sprintf("BSON field '%s' is the wrong type 'string', expected types '[%s']", target.field, target.types)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, err := target.read(bson.D{{"scale", tc.scale}})
					var cmd mongo.CommandError
					require.ErrorAs(t, err, &cmd)
					require.Equal(t, tc.code, cmd.Code)
					require.Equal(t, tc.message, cmd.Message)
				})
			}
		})
	}
}
