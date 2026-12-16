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
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprHashedIndexKey(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", int32(7)}})
	require.NoError(t, err)

	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}

	for _, tc := range []struct {
		name string
		expr any
		want int64
	}{
		{"IntField", "$_id", 9174449368162552349},
		{"Long", int64(7), 9174449368162552349},
		{"Fraction", 7.9, 9174449368162552349},
		{"DecimalFraction", decimal("7.99"), -6200100076853976706},
		{"DecimalNegativeFraction", decimal("-0.4"), 4854801880128277513},
		{"DecimalEvenTie", decimal("8.5"), -6200100076853976706},
		{"DecimalOddTie", decimal("7.5"), -6200100076853976706},
		{"DecimalNegativeTie", decimal("-7.5"), -699288217023006158},
		{"DecimalMaxLong", decimal("9223372036854775807"), 921523596458303250},
		{"DecimalTwoTo63", decimal("9223372036854775808"), 921523596458303250},
		{"DecimalMinLong", decimal("-9223372036854775808"), 4532067210535695462},
		{"DecimalOverflow", decimal("1e6144"), 921523596458303250},
		{"DecimalUnderflow", decimal("-1e6144"), 4532067210535695462},
		{"DecimalInfinity", decimal("Infinity"), 921523596458303250},
		{"DecimalNaN", decimal("NaN"), 4854801880128277513},
		{"Boundary", float64(1 << 63), 4532067210535695462},
		{"MinLong", int64(math.MinInt64), 4532067210535695462},
		{"Infinity", math.Inf(1), 921523596458303250},
		{"NaN", math.NaN(), 4854801880128277513},
		{"EmptyDoc", bson.D{}, 7980500913326740417},
		{"Nested", bson.D{{"x", bson.A{1, bson.D{{"y", true}}, nil}}}, 3504031341478649712},
		{"ReversedKeys", bson.D{{"y", true}, {"x", 1}}, 3598480046051296716},
		{"Missing", "$missing", 2338878944348059895},
		{"Null", nil, 2338878944348059895},
		{"Undefined", primitive.Undefined{}, 40158834000849533},
		{"DBPointer", primitive.DBPointer{DB: "db.items", Pointer: primitive.ObjectID{1, 2, 3}}, -6607181554921319633},
		{"Code", primitive.JavaScript("return 1"), -5317272875782092607},
		{"Symbol", primitive.Symbol("é"), -590412542577746911},
		{"CodeWithScope", primitive.CodeWithScope{Code: "return n", Scope: bson.D{{"n", int32(7)}}}, 5446697370096351418},
		{"CodeWithScopeDouble", primitive.CodeWithScope{Code: "return n", Scope: bson.D{{"n", float64(7)}}}, 5446697370096351418},
		{"MinKey", primitive.MinKey{}, 7961148599568647290},
		{"MaxKey", primitive.MaxKey{}, 5504842513779440750},
		{"NestedUndefined", bson.D{{"x", primitive.Undefined{}}}, -4179596223444938007},
		{"String", "é", -590412542577746911},
		{"Bool", true, 6405873908747105701},
		{"Date", time.UnixMilli(-1), -9185066864950842249},
		{"Timestamp", primitive.Timestamp{T: 100, I: 5}, 5032770770992738591},
		{"ObjectID", primitive.ObjectID{1, 2}, 7858034819703692918},
		{"Binary", primitive.Binary{Subtype: 0x80, Data: []byte{1, 2, 3}}, -7716112183140371219},
		{"LegacyBinary", primitive.Binary{Subtype: 2, Data: []byte{1, 2, 3}}, 1654224754349179376},
		{"Regex", primitive.Regex{Pattern: "a+", Options: "i"}, -7582428464912605656},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{"$toHashedIndexKey", tc.expr}}}}}},
			})
			require.NoError(t, err)
			var results []bson.D
			require.NoError(t, cursor.All(ctx, &results))
			require.Len(t, results, 1)
			hash, ok := results[0][0].Value.(int64)
			require.True(t, ok)
			require.Equal(t, tc.want, hash)
		})
	}
}

func TestAggregateExprHashedIndexKeyDefersOperandEvaluation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	divide := bson.D{{"$divide", bson.A{1, 0}}}
	hash := bson.D{{"$toHashedIndexKey", divide}}
	for _, stage := range []string{"$project", "$set"} {
		t.Run(stage, func(t *testing.T) {
			output := bson.D{{stage, bson.D{{"hash", hash}}}}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$match", bson.D{{"_id", -1}}}}, output,
			})
			require.NoError(t, err)
			require.False(t, cursor.Next(ctx))
			require.NoError(t, cursor.Err())
			require.NoError(t, cursor.Close(ctx))

			_, err = collection.Aggregate(ctx, bson.A{output})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, int32(2), commandErr.Code)
			require.Contains(t, commandErr.Message, "can't $divide by zero")
			require.NotContains(t, commandErr.Message, "Failed to optimize pipeline")
		})
	}
}
