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
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprArithmetic covers the arithmetic aggregation expression
// operators added on top of FerretDB v1.24.2: $add, $subtract, $multiply,
// $divide, $mod, $abs, $ceil, $floor, $trunc, $round, $pow, $sqrt, $exp, $ln,
// $log, $max, $min and $avg.
func TestAggregateExprArithmetic(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	doc := bson.D{
		{"_id", "doc1"},
		{"a", int32(6)},
		{"b", int32(3)},
		{"c", 2.5},
		{"d", int64(10)},
		{"neg", int32(-7)},
		{"arr", bson.A{int32(3), int32(1), int32(2)}},
		{"nums", bson.A{int32(1), int32(2), int32(3), int32(4)}},
		{"str", "abc"},
		{"zero", int32(0)},
		{"nullField", nil},
	}

	_, err := collection.InsertOne(ctx, doc)
	require.NoError(t, err)

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any    // computed expression for field "r"
			res  bson.D // expected single result document
		}{
			"AddInts": {
				expr: bson.D{{"$add", bson.A{"$a", "$b"}}},
				res:  bson.D{{"r", int32(9)}},
			},
			"AddIntDouble": {
				expr: bson.D{{"$add", bson.A{"$a", "$c"}}},
				res:  bson.D{{"r", 8.5}},
			},
			"AddIntLong": {
				expr: bson.D{{"$add", bson.A{"$a", "$d"}}},
				res:  bson.D{{"r", int64(16)}},
			},
			"SubtractInts": {
				expr: bson.D{{"$subtract", bson.A{"$a", "$b"}}},
				res:  bson.D{{"r", int32(3)}},
			},
			"SubtractIntDouble": {
				expr: bson.D{{"$subtract", bson.A{"$a", "$c"}}},
				res:  bson.D{{"r", 3.5}},
			},
			"MultiplyInts": {
				expr: bson.D{{"$multiply", bson.A{"$a", "$b"}}},
				res:  bson.D{{"r", int32(18)}},
			},
			"MultiplyIntDouble": {
				expr: bson.D{{"$multiply", bson.A{"$a", "$c"}}},
				res:  bson.D{{"r", 15.0}},
			},
			"Divide": {
				expr: bson.D{{"$divide", bson.A{"$a", "$b"}}},
				res:  bson.D{{"r", 2.0}},
			},
			"Mod": {
				expr: bson.D{{"$mod", bson.A{"$a", "$b"}}},
				res:  bson.D{{"r", int32(0)}},
			},
			"ModNonZero": {
				expr: bson.D{{"$mod", bson.A{"$a", int32(4)}}},
				res:  bson.D{{"r", int32(2)}},
			},
			"AbsInt": {
				expr: bson.D{{"$abs", "$neg"}},
				res:  bson.D{{"r", int32(7)}},
			},
			"AbsDouble": {
				expr: bson.D{{"$abs", -2.5}},
				res:  bson.D{{"r", 2.5}},
			},
			"CeilInt": {
				expr: bson.D{{"$ceil", "$a"}},
				res:  bson.D{{"r", int32(6)}},
			},
			"CeilDouble": {
				expr: bson.D{{"$ceil", "$c"}},
				res:  bson.D{{"r", 3.0}},
			},
			"Floor": {
				expr: bson.D{{"$floor", "$c"}},
				res:  bson.D{{"r", 2.0}},
			},
			"Trunc": {
				expr: bson.D{{"$trunc", 2.9}},
				res:  bson.D{{"r", 2.0}},
			},
			"Round": {
				expr: bson.D{{"$round", 2.567}},
				res:  bson.D{{"r", 3.0}},
			},
			"RoundPlace": {
				expr: bson.D{{"$round", bson.A{2.567, int32(1)}}},
				res:  bson.D{{"r", 2.6}},
			},
			"PowInts": {
				expr: bson.D{{"$pow", bson.A{int32(2), int32(3)}}},
				res:  bson.D{{"r", int32(8)}},
			},
			"PowDouble": {
				expr: bson.D{{"$pow", bson.A{2.0, int32(3)}}},
				res:  bson.D{{"r", 8.0}},
			},
			"Sqrt": {
				expr: bson.D{{"$sqrt", int32(25)}},
				res:  bson.D{{"r", 5.0}},
			},
			"Exp": {
				expr: bson.D{{"$exp", int32(0)}},
				res:  bson.D{{"r", 1.0}},
			},
			"Ln": {
				expr: bson.D{{"$ln", 1.0}},
				res:  bson.D{{"r", 0.0}},
			},
			"Log": {
				expr: bson.D{{"$log", bson.A{int32(8), int32(2)}}},
				res:  bson.D{{"r", 3.0}},
			},
			"MaxArray": {
				expr: bson.D{{"$max", "$arr"}},
				res:  bson.D{{"r", int32(3)}},
			},
			"MinArray": {
				expr: bson.D{{"$min", "$arr"}},
				res:  bson.D{{"r", int32(1)}},
			},
			"AvgArray": {
				expr: bson.D{{"$avg", "$nums"}},
				res:  bson.D{{"r", 2.5}},
			},
			"MaxArgs": {
				expr: bson.D{{"$max", bson.A{"$a", "$b", "$c"}}},
				res:  bson.D{{"r", int32(6)}},
			},
			"AvgArgs": {
				expr: bson.D{{"$avg", bson.A{int32(2), int32(4)}}},
				res:  bson.D{{"r", 3.0}},
			},
			"MaxEmpty": {
				expr: bson.D{{"$max", bson.A{bson.A{}}}},
				res:  bson.D{{"r", nil}},
			},
			"AddNull": {
				expr: bson.D{{"$add", bson.A{"$a", "$nullField"}}},
				res:  bson.D{{"r", nil}},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
				}

				cursor, err := collection.Aggregate(ctx, pipeline)
				require.NoError(t, err)
				defer cursor.Close(ctx)

				var res []bson.D
				err = cursor.All(ctx, &res)
				require.NoError(t, err)
				require.Equal(t, []bson.D{tc.res}, res)
			})
		}
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any // computed expression that must fail
		}{
			"DivideByZero": {
				expr: bson.D{{"$divide", bson.A{"$a", "$zero"}}},
			},
			"ModByZero": {
				expr: bson.D{{"$mod", bson.A{"$a", "$zero"}}},
			},
			"AbsNonNumeric": {
				expr: bson.D{{"$abs", "$str"}},
			},
			"AddNonNumeric": {
				expr: bson.D{{"$add", bson.A{"$a", "$str"}}},
			},
			"SubtractWrongArgsLen": {
				expr: bson.D{{"$subtract", bson.A{"$a"}}},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				pipeline := bson.A{
					bson.D{{"$project", bson.D{{"_id", false}, {"r", tc.expr}}}},
				}

				cursor, err := collection.Aggregate(ctx, pipeline)
				if err == nil {
					// error may surface while draining the cursor
					err = cursor.All(ctx, &[]bson.D{})
					cursor.Close(ctx)
				}

				require.Error(t, err)
			})
		}
	})
}

func TestAggregateRoundAndTrunc(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"number", 2.5}, {"place", 0}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		args           bson.A
		want           any
		code           int32
	}{
		{"halfEven", "$round", bson.A{"$number", "$place"}, float64(2), 0},
		{"negativeHalfEven", "$round", bson.A{-3.5}, float64(-4), 0},
		{"decimalBelowHalf", "$round", bson.A{1.005, 2}, float64(1), 0},
		{"binaryBelowDecimalTie", "$round", bson.A{2.675, 2}, float64(2.67), 0},
		{"truncatesBinaryValue", "$trunc", bson.A{1.15, 2}, float64(1.14), 0},
		{"negativeZero", "$trunc", bson.A{-0.05, 0}, math.Copysign(0, -1), 0},
		{"int64Exact", "$trunc", bson.A{int64(9007199254740999), -1}, int64(9007199254740990), 0},
		{"int32Promotion", "$round", bson.A{int32(math.MaxInt32), -1}, int64(2147483650), 0},
		{"negativeInt32Boundary", "$round", bson.A{int32(math.MinInt32), -1}, int32(2147483646), 0},
		{"int64Overflow", "$round", bson.A{int64(math.MaxInt64), -1}, nil, 51080},
		{"minimumPrecision", "$round", bson.A{int64(math.MaxInt64), -20}, int64(0), 0},
		{"infinity", "$round", bson.A{math.Inf(1), 2}, math.Inf(1), 0},
		{"nan", "$trunc", bson.A{math.NaN(), 2}, math.NaN(), 0},
		{"precisionBeyondCoefficient", "$round", bson.A{1e34, 1}, float64(1e34), 0},
		{"nullPrecision", "$round", bson.A{"$number", nil}, nil, 0},
		{"invalidNumber", "$round", bson.A{true}, nil, 51081},
		{"precisionType", "$trunc", bson.A{"$number", "a"}, nil, 16004},
		{"fractionalPrecision", "$round", bson.A{1, 1.25}, nil, 51082},
		{"widePrecision", "$trunc", bson.A{1, int64(1) << 31}, nil, 51082},
		{"precisionTooLow", "$round", bson.A{1, -21}, nil, 51083},
		{"precisionTooHigh", "$trunc", bson.A{1, 101}, nil, 51083},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{tc.operator, tc.args}}}}}},
			})
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Len(t, rows[0], 1)
			got := rows[0][0].Value
			if want, ok := tc.want.(float64); ok {
				actual, ok := got.(float64)
				require.True(t, ok)
				if math.IsNaN(want) {
					require.True(t, math.IsNaN(actual))
				} else {
					require.Equal(t, math.Float64bits(want), math.Float64bits(actual))
				}
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAggregateLogAndPow(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"number", int64(9007199254740993)}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		args           bson.A
		want           any
		code           int32
	}{
		{"logFractionalBase", "$log", bson.A{0.25, 0.5}, float64(2), 0},
		{"logNaN", "$log", bson.A{math.NaN(), 2}, math.NaN(), 0},
		{"logNull", "$log", bson.A{"$missing", false}, nil, 0},
		{"logArgumentType", "$log", bson.A{false, 2}, nil, 28756},
		{"logBaseType", "$log", bson.A{2, false}, nil, 28757},
		{"logZero", "$log", bson.A{0, 2}, nil, 28758},
		{"logNegative", "$log", bson.A{-1, 2}, nil, 28758},
		{"logBaseOne", "$log", bson.A{2, 1}, nil, 28759},
		{"logBaseZero", "$log", bson.A{2, 0}, nil, 28759},
		{"powExactLong", "$pow", bson.A{"$number", 1}, int64(9007199254740993), 0},
		{"powExactProduct", "$pow", bson.A{int64(94906267), 2}, int64(9007199515875289), 0},
		{"powMinLong", "$pow", bson.A{-2, 63}, int64(math.MinInt64), 0},
		{"powOverflowsLong", "$pow", bson.A{2, 63}, float64(1 << 63), 0},
		{"powOverflowsInt", "$pow", bson.A{2, 31}, int64(1 << 31), 0},
		{"powLongExponent", "$pow", bson.A{2, int64(2)}, int64(4), 0},
		{"powHugeOddExponent", "$pow", bson.A{-1, int64(math.MaxInt64)}, int64(-1), 0},
		{"powNegativeOddExponent", "$pow", bson.A{-1, -3}, int32(-1), 0},
		{"powNegativeExponent", "$pow", bson.A{2, -3}, 0.125, 0},
		{"powZeroToZero", "$pow", bson.A{0, 0}, int32(1), 0},
		{"powZeroToNegative", "$pow", bson.A{0, -1}, nil, 28764},
		{"powNegativeFractional", "$pow", bson.A{-1, 0.5}, math.NaN(), 0},
		{"powBaseType", "$pow", bson.A{false, 2}, nil, 28762},
		{"powExponentType", "$pow", bson.A{2, false}, nil, 28763},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{tc.operator, tc.args}}}}}},
			})
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Len(t, rows[0], 1)
			got := rows[0][0].Value
			if want, ok := tc.want.(float64); ok && math.IsNaN(want) {
				actual, ok := got.(float64)
				require.True(t, ok)
				require.True(t, math.IsNaN(actual))
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAggregateUnaryArithmeticDomains(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"number", int64(-9007199254740993)}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		operand        any
		want           any
		code           int32
	}{
		{"absExactLong", "$abs", "$number", int64(9007199254740993), 0},
		{"absInt32Promotion", "$abs", int32(math.MinInt32), int64(1 << 31), 0},
		{"absLongOverflow", "$abs", int64(math.MinInt64), nil, 28680},
		{"absWrongType", "$abs", true, nil, 28765},
		{"ceilExactLong", "$ceil", int64(math.MaxInt64), int64(math.MaxInt64), 0},
		{"ceilWrongType", "$ceil", true, nil, 28765},
		{"floorExactLong", "$floor", "$number", int64(-9007199254740993), 0},
		{"floorWrongType", "$floor", true, nil, 28765},
		{"expWrongType", "$exp", true, nil, 28765},
		{"sqrtWrongType", "$sqrt", true, nil, 28765},
		{"sqrtNegative", "$sqrt", "$number", nil, 28714},
		{"sqrtNegativeZero", "$sqrt", math.Copysign(0, -1), math.Copysign(0, -1), 0},
		{"sqrtNaN", "$sqrt", math.NaN(), math.NaN(), 0},
		{"lnZero", "$ln", 0, nil, 28766},
		{"lnWrongType", "$ln", true, nil, 28765},
		{"lnNaN", "$ln", math.NaN(), math.NaN(), 0},
		{"lnMissing", "$ln", "$missing", nil, 0},
		{"log10Negative", "$log10", -1, nil, 28761},
		{"log10WrongType", "$log10", true, nil, 28765},
		{"log10Positive", "$log10", 100, float64(2), 0},
		{"log10Infinity", "$log10", math.Inf(1), math.Inf(1), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{tc.operator, tc.operand}}}}}},
			})
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Len(t, rows[0], 1)
			got := rows[0][0].Value
			if want, ok := tc.want.(float64); ok {
				actual, ok := got.(float64)
				require.True(t, ok)
				if math.IsNaN(want) {
					require.True(t, math.IsNaN(actual))
				} else {
					require.Equal(t, math.Float64bits(want), math.Float64bits(actual))
				}
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAggregateNumericOverflow(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"number", int64(math.MaxInt64)}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		args           bson.A
		want           any
		code           int32
	}{
		{"subtractOverflow", "$subtract", bson.A{"$number", -1}, float64(1 << 63), 0},
		{"subtractUnderflow", "$subtract", bson.A{int64(math.MinInt64), 1}, -float64(1 << 63), 0},
		{"subtractIntPromotion", "$subtract", bson.A{int32(math.MinInt32), 1}, int64(math.MinInt32) - 1, 0},
		{"subtractDateDate", "$subtract", bson.A{primitive.DateTime(1234), primitive.DateTime(35)}, int64(1199), 0},
		{"subtractDateFraction", "$subtract", bson.A{primitive.DateTime(20), -2.5}, primitive.DateTime(23), 0},
		{"subtractDateOverflow", "$subtract", bson.A{primitive.DateTime(math.MaxInt64), -1}, nil, 15},
		{"subtractDateInfinity", "$subtract", bson.A{primitive.DateTime(0), math.Inf(1)}, nil, 15},
		{"subtractDatesBeyondLong", "$subtract", bson.A{primitive.DateTime(math.MaxInt64), primitive.DateTime(-1)}, int64(math.MinInt64), 0},
		{"multiplyIdentity", "$multiply", bson.A{}, int32(1), 0},
		{"multiplyOverflow", "$multiply", bson.A{"$number", 2}, float64(1 << 64), 0},
		{"multiplyMinByNegativeOne", "$multiply", bson.A{int64(math.MinInt64), -1}, float64(1 << 63), 0},
		{"multiplyMinByOne", "$multiply", bson.A{int64(math.MinInt64), 1}, int64(math.MinInt64), 0},
		{"multiplyRetainsDoubleAfterOverflow", "$multiply", bson.A{"$number", 2, 0}, float64(0), 0},
		{"multiplyLongZero", "$multiply", bson.A{int64(0), 1}, int64(0), 0},
		{"multiplyDouble", "$multiply", bson.A{int32(3), 0.5}, 1.5, 0},
		{"modLongBoundary", "$mod", bson.A{int64(math.MinInt64), -1}, int64(0), 0},
		{"modNegativeDividend", "$mod", bson.A{-13, 9}, int32(-4), 0},
		{"modDoubleDivisor", "$mod", bson.A{13, float64(4)}, float64(1), 0},
		{"modZero", "$mod", bson.A{4, 0}, nil, 16610},
		{"modInvalidType", "$mod", bson.A{4, true}, nil, 16611},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{tc.operator, tc.args}}}}}},
			})
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
		})
	}
}

func TestAggregateAddDateAndNumericPromotion(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"date", primitive.DateTime(20)}, {"offset", 0.5}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		args bson.A
		want any
		code int32
	}{
		{"dateWithIntegers", bson.A{1, "$date", int64(-3)}, primitive.DateTime(18), 0},
		{"roundBeforeDate", bson.A{0.5, 0.5, "$date"}, primitive.DateTime(21), 0},
		{"roundAfterDate", bson.A{"$date", "$offset", 0.5}, primitive.DateTime(22), 0},
		{"negativeHalf", bson.A{"$date", -0.5}, primitive.DateTime(19), 0},
		{"dateAlone", bson.A{"$date"}, primitive.DateTime(20), 0},
		{"twoDates", bson.A{"$date", primitive.DateTime(10)}, nil, 16612},
		{"nullOperand", bson.A{"$date", "$missing", primitive.DateTime(10)}, nil, 0},
		{"invalidType", bson.A{"$date", true}, nil, 14},
		{"dateOverflow", bson.A{primitive.DateTime(math.MaxInt64), 1}, nil, 15},
		{"dateUnderflow", bson.A{primitive.DateTime(math.MinInt64), -1}, nil, 15},
		{"offsetInfinity", bson.A{"$date", math.Inf(1)}, nil, 15},
		{"offsetNaN", bson.A{math.NaN(), "$date"}, nil, 15},
		{"priorNumericOverflow", bson.A{int64(math.MaxInt64), 1, "$date"}, nil, 15},
		{"numericIdentity", bson.A{}, int32(0), 0},
		{"int32Promotion", bson.A{int32(math.MaxInt32), 1}, int64(math.MaxInt32) + 1, 0},
		{"int64InputPreserved", bson.A{int64(1), -1}, int64(0), 0},
		{"doublePromotionInOrder", bson.A{int64(9007199254740993), float64(0), int64(-9007199254740992)}, float64(0), 0},
		{"int64OverflowIsSticky", bson.A{int64(math.MaxInt64), 1, -1}, float64(1 << 63), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{"$add", tc.args}}}}}},
			})
			var rows []bson.D
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			if tc.code != 0 {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
		})
	}
}

func TestAggregateCompensatedNumericTotals(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	values := bson.A{1e16, 1, -1e16, int64(9007199254740993), -9007199254740992.0, "ignored", bson.A{100}}
	for i, value := range values {
		_, err := collection.InsertOne(ctx, bson.D{{"_id", i}, {"value", value}})
		require.NoError(t, err)
	}

	for _, tc := range []struct {
		name     string
		pipeline bson.A
	}{
		{"group", bson.A{
			bson.D{{"$sort", bson.D{{"_id", 1}}}},
			bson.D{{"$group", bson.D{{"_id", nil}, {"sum", bson.D{{"$sum", "$value"}}}, {"avg", bson.D{{"$avg", "$value"}}}}}},
			bson.D{{"$project", bson.D{{"_id", false}}}},
		}},
		{"project", bson.A{
			bson.D{{"$match", bson.D{{"_id", 0}}}},
			bson.D{{"$project", bson.D{
				{"_id", false},
				{"sum", bson.D{{"$sum", bson.D{{"$literal", values}}}}},
				{"avg", bson.D{{"$avg", bson.D{{"$literal", values}}}}},
			}}},
		}},
		{"window", bson.A{
			bson.D{{"$setWindowFields", bson.D{
				{"sortBy", bson.D{{"_id", 1}}},
				{"output", bson.D{
					{"sum", bson.D{{"$sum", "$value"}, {"window", bson.D{{"documents", bson.A{"unbounded", "current"}}}}}},
					{"avg", bson.D{{"$avg", "$value"}, {"window", bson.D{{"documents", bson.A{"unbounded", "current"}}}}}},
				}},
			}}},
			bson.D{{"$match", bson.D{{"_id", len(values) - 1}}}},
			bson.D{{"$project", bson.D{{"_id", false}, {"sum", true}, {"avg", true}}}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, tc.pipeline)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"sum": float64(2), "avg": 0.4}}, rows)
		})
	}
	t.Run("constantDouble", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$group", bson.D{{"_id", nil}, {"sum", bson.D{{"$sum", 0.1}}}}}},
			bson.D{{"$project", bson.D{{"_id", false}}}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Equal(t, []bson.M{{"sum": 0.7000000000000001}}, rows)
	})

	t.Run("nonfinite", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$match", bson.D{{"_id", 0}}}},
			bson.D{{"$project", bson.D{
				{"_id", false},
				{"oneInfinity", bson.D{{"$sum", bson.A{1.0, math.Inf(1), 2}}}},
				{"oppositeInfinities", bson.D{{"$avg", bson.A{math.Inf(1), math.Inf(-1)}}}},
				{"withNaN", bson.D{{"$sum", bson.A{1, math.NaN()}}}},
				{"integerExact", bson.D{{"$sum", bson.A{int64(math.MaxInt64), int64(-1)}}}},
				{"integerOverflow", bson.D{{"$sum", bson.A{int64(math.MaxInt64), 1}}}},
				{"emptyAverage", bson.D{{"$avg", bson.A{"ignored", nil}}}},
			}}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, 1)
		require.Equal(t, math.Inf(1), rows[0]["oneInfinity"])
		require.True(t, math.IsNaN(rows[0]["oppositeInfinities"].(float64)))
		require.True(t, math.IsNaN(rows[0]["withNaN"].(float64)))
		require.Equal(t, int64(math.MaxInt64-1), rows[0]["integerExact"])
		require.Equal(t, float64(1<<63), rows[0]["integerOverflow"])
		require.Contains(t, rows[0], "emptyAverage")
		require.Nil(t, rows[0]["emptyAverage"])
	})

}

func TestAggregateExprSigmoid(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("requires a MongoDB release with $sigmoid enabled")
	}
	id := int32(7)
	decimal, err := primitive.ParseDecimal128("1")
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{{"_id", id}, {"score", int32(1)}, {"decimal", decimal}, {"label", "text"}})
	require.NoError(t, err)

	expr := func(input any) bson.D { return bson.D{{"$sigmoid", input}} }
	expandedDecimal := bson.D{{"$divide", bson.A{
		int32(1),
		bson.D{{"$add", bson.A{int32(1), bson.D{{"$exp", bson.D{{"$multiply", bson.A{int32(-1), "$decimal"}}}}}}}},
	}}}
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$project", bson.D{
			{"zero", expr(int32(0))}, {"field", expr("$score")}, {"negative", expr(int64(-1))},
			{"decimal", expr("$decimal")}, {"expanded", expandedDecimal},
			{"positiveInfinity", expr(math.Inf(1))}, {"negativeInfinity", expr(math.Inf(-1))},
			{"nan", expr(math.NaN())}, {"null", expr(nil)}, {"missing", expr("$absent")},
		}}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Len(t, rows, 1)
	row := rows[0]
	require.Equal(t, 0.5, row["zero"])
	require.InDelta(t, 0.7310585786300049, row["field"], 1e-15)
	require.InDelta(t, 0.2689414213699951, row["negative"], 1e-15)
	require.IsType(t, primitive.Decimal128{}, row["decimal"])
	require.Equal(t, row["expanded"], row["decimal"])
	require.Equal(t, 1.0, row["positiveInfinity"])
	require.Equal(t, 0.0, row["negativeInfinity"])
	require.True(t, math.IsNaN(row["nan"].(float64)))
	for _, key := range []string{"null", "missing"} {
		require.Contains(t, row, key)
		require.Nil(t, row[key])
	}

	for _, tc := range []struct {
		name     string
		input    any
		operator string
		empty    bool
	}{
		{"LiteralString", "text", "$sigmoid", true},
		{"RawArray", bson.A{int32(1)}, "$sigmoid", true},
		{"FieldString", "$label", "$multiply", false},
		{"NamedObject", bson.D{{"input", int32(1)}}, "$multiply", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := id
			if tc.empty {
				filter = -1
			}
			cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$match", bson.D{{"_id", filter}}}},
				bson.D{{"$project", bson.D{{"scaled", expr(tc.input)}}}},
			})
			if err == nil {
				err = cursor.All(ctx, &rows)
			}
			var commandError mongo.CommandError
			require.ErrorAs(t, err, &commandError)
			require.Equal(t, int32(14), commandError.Code)
			require.Contains(t, commandError.Message, tc.operator)
		})
	}

	_, err = collection.UpdateOne(ctx, bson.D{{"_id", id}}, mongo.Pipeline{
		bson.D{{"$set", bson.D{{"scaled", expr("$score")}}}},
	})
	require.NoError(t, err)
	var stored bson.M
	require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", id}}).Decode(&stored))
	require.Equal(t, row["field"], stored["scaled"])
}

// TestAggregateNumericOperandFolding checks error timing and left-to-right evaluation.
func TestAggregateNumericOperandFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"v": 3, "n": nil, "s": "bad"})
	require.NoError(t, err)
	type testCase struct {
		name        string
		args        bson.A
		want        any
		early, late int
	}
	for _, op := range []string{"$add", "$multiply", "$bitAnd", "$bitOr", "$bitXor"} {
		nested := func(args ...any) bson.M { return bson.M{op: args} }
		var cases []testCase
		if op == "$add" || op == "$multiply" {
			dateCode := 16612
			ordered := bson.A{"$v", 1e20, -1e20}
			result := 0.0
			total := int32(9)
			if op == "$multiply" {
				dateCode = 14
				ordered = bson.A{"$v", 1e308, 1e-308}
				result = math.Inf(1)
				total = 18
			}
			cases = []testCase{
				{"Leading", bson.A{1, 2, 3, "$v"}, total, 0, 0},
				{"InvalidFirst", bson.A{"bad", 1, "$v"}, nil, 14, 14},
				{"InvalidThird", bson.A{1, 1, "bad", "$v"}, nil, 14, 14},
				{"Single", bson.A{"bad", "$v"}, nil, 0, 14},
				{"Trailing", bson.A{1, 1, "$v", 1, "bad"}, nil, 0, 14},
				{"NullPrefix", bson.A{nil, 1, "bad", "$v"}, nil, 0, 0},
				{"NullField", bson.A{"$n", "bad", 1}, nil, 0, 0},
				{"NestedPrefix", bson.A{"$n", nested(1, "bad", "$v")}, nil, 14, 14},
				{"NestedBoundary", bson.A{1, nested("bad", "$v")}, nil, 0, 14},
				{"ChildFirst", bson.A{1, "bad", "$v", bson.M{"$divide": bson.A{1, 0}}}, nil, 2, 2},
				{"Dates", bson.A{primitive.DateTime(0), primitive.DateTime(1), "$v"}, nil, dateCode, dateCode},
				{"Order", ordered, result, 0, 0},
			}
		} else {
			result := map[string]int64{"$bitAnd": 0, "$bitOr": 7, "$bitXor": 0}[op]
			cases = []testCase{
				{"Long", bson.A{int64(5), "$v", 6}, result, 0, 0},
				{"Single", bson.A{"bad", "$v"}, nil, 0, 14},
				{"Separated", bson.A{1, "$v", "bad"}, nil, 14, 14},
				{"Trailing", bson.A{"$v", 1, "bad"}, nil, 14, 14},
				{"NullConstant", bson.A{nil, "$v", "bad"}, nil, 0, 0},
				{"InvalidFirst", bson.A{"bad", "$v", nil}, nil, 14, 14},
				{"NullDynamic", bson.A{"bad", "$n"}, nil, 0, 0},
				{"FieldOrder", bson.A{"$n", "$s"}, nil, 0, 0},
				{"ReverseOrder", bson.A{"$s", "$n"}, nil, 0, 14},
				{"Nested", bson.A{1, nested("bad", "$v")}, nil, 14, 14},
				{"NestedNull", bson.A{nil, nested("bad", "$v")}, nil, 0, 0},
				{"ChildFirst", bson.A{1, "bad", "$v", bson.M{"$divide": bson.A{1, 0}}}, nil, 2, 2},
			}
		}
		for _, tc := range cases {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				for _, empty := range []bool{true, false} {
					pipeline := bson.A{}
					code := tc.late
					if empty {
						pipeline = append(pipeline, bson.M{"$match": bson.M{"v": 0}})
						code = tc.early
					}
					pipeline = append(pipeline, bson.M{"$project": bson.M{"_id": 0, "answer": bson.M{op: tc.args}}})
					cur, err := c.Aggregate(ctx, pipeline)
					var rows []bson.M
					if err == nil {
						err = cur.All(ctx, &rows)
					}
					if code != 0 {
						var ce mongo.ServerError
						require.ErrorAs(t, err, &ce, "empty=%v", empty)
						require.True(t, ce.HasErrorCode(code), "%v", err)
						continue
					}
					require.NoError(t, err)
					if empty {
						require.Empty(t, rows)
					} else {
						require.Equal(t, []bson.M{{"answer": tc.want}}, rows)
					}
				}
			})
		}
	}
}
