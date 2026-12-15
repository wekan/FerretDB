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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestDBStatsScale(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	const badScale = "Scale factor must be greater than zero"
	const boundedScale = badScale + " and less than or equal to 2^50"
	const legacyTypeError = "BSON field 'dbStats.scale' is the wrong type '%s', expected types '[long, int, double, decimal']"

	for _, tc := range []struct {
		name    string
		scale   any
		code    int32
		message string
	}{
		{"Zero", int32(0), 2, badScale},
		{"Negative", int32(-100), 2, badScale},
		{"SubUnitFraction", 0.5, 2, badScale},
		{"MinFloat", -math.MaxFloat64, 2, badScale},
		{"NegativeInfinity", math.Inf(-1), 2, badScale},
		{"NaN", math.NaN(), 2, badScale},
		{"String", "1", 14, fmt.Sprintf(legacyTypeError, "string")},
		{"Object", bson.D{{"a", 1}}, 14, fmt.Sprintf(legacyTypeError, "object")},
		{"Boolean", true, 14, fmt.Sprintf(legacyTypeError, "bool")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := collection.Database().RunCommand(ctx, bson.D{{"dbStats", 1}, {"scale", tc.scale}}).Err()
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			message := boundedScale
			if tc.code == 14 {
				message = strings.ReplaceAll(tc.message, "decimal']", "decimal]'")
			}
			messages := []string{message}
			if setup.IsMongoDB(t) {
				// MongoDB 8.3 tightened the range and corrected the type-list punctuation.
				messages = append(messages, tc.message)
			}
			require.Contains(t, messages, commandErr.Message)
		})
	}

	for _, tc := range []struct {
		name  string
		scale any
		want  int64
	}{
		{"NullDefaultsToBytes", nil, 1},
		{"PositiveInteger", int32(4), 4},
		{"PositiveFraction", 3.8, 3},
		{"LongScale", int64(4294967297), 4294967297},
		{"MaxScale", int64(1 << 50), 1 << 50},
		{"FractionAtLimit", float64(1<<50) + 0.5, 1 << 50},
		{"AboveLimit", int64(1<<50) + 1, (1 << 50) + 1},
		{"MaxLong", int64(math.MaxInt64), math.MaxInt64},
		{"MaxFloat", math.MaxFloat64, math.MaxInt64},
		{"PositiveInfinity", math.Inf(1), math.MaxInt64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var result struct {
				ScaleFactor any `bson:"scaleFactor"`
			}
			err := collection.Database().RunCommand(ctx, bson.D{{"dbStats", 1}, {"scale", tc.scale}}).Decode(&result)
			if tc.want > 1<<50 && (!setup.IsMongoDB(t) || err != nil) {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, int32(2), commandErr.Code)
				require.Equal(t, boundedScale, commandErr.Message)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, result.ScaleFactor)
		})
	}
}
