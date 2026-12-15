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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprStdDev(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "values": bson.A{1, 3, "ignored", bson.A{100}}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		input      any
		population any
		sample     any
	}{
		{"SingleArray", "$values", float64(1), math.Sqrt(2)},
		{"MultipleOperands", bson.A{"$values", 4, 8}, float64(2), math.Sqrt(8)},
		{"SingleOperandList", bson.A{"$values"}, float64(1), math.Sqrt(2)},
		{"ConstantList", bson.A{4, 8}, float64(2), math.Sqrt(8)},
		{"Empty", bson.A{}, nil, nil},
		{"Missing", "$missing", nil, nil},
		{"Singleton", bson.A{4}, float64(0), nil},
		{"SingletonInfinity", bson.A{math.Inf(1)}, math.NaN(), nil},
		{"SingletonNaN", bson.A{math.NaN()}, math.NaN(), nil},
		{"MixedInfinity", bson.A{math.Inf(1), 1}, math.NaN(), math.NaN()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$project": bson.M{
				"population": bson.M{"$stdDevPop": tc.input}, "sample": bson.M{"$stdDevSamp": tc.input},
			}}})
			require.NoError(t, err)
			var docs []bson.M
			require.NoError(t, cursor.All(ctx, &docs))
			require.Len(t, docs, 1)
			for field, want := range map[string]any{"population": tc.population, "sample": tc.sample} {
				got, exists := docs[0][field]
				require.True(t, exists, "missing %s", field)
				if value, ok := want.(float64); ok && math.IsNaN(value) {
					require.IsType(t, float64(0), got)
					require.True(t, math.IsNaN(got.(float64)))
				} else {
					require.Equal(t, want, got, field)
				}
			}
		})
	}
	t.Run("GroupAccumulatorIgnoresArray", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$group": bson.M{
			"_id":        nil,
			"population": bson.M{"$stdDevPop": "$values"},
			"sample":     bson.M{"$stdDevSamp": "$values"},
		}}})
		require.NoError(t, err)
		var docs []bson.M
		require.NoError(t, cursor.All(ctx, &docs))
		require.Equal(t, []bson.M{{"_id": nil, "population": nil, "sample": nil}}, docs)
	})
}
