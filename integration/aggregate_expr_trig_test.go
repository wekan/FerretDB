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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprTrig covers the trigonometric, hyperbolic, angle-conversion
// and $log10 aggregation expression operators added on top of FerretDB v1:
// $sin, $cos, $tan, $asin, $acos, $atan, $atan2, $sinh, $cosh, $tanh, $asinh,
// $acosh, $atanh, $degreesToRadians, $radiansToDegrees and $log10.
func TestAggregateExprTrig(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	doc := bson.D{
		{"_id", "doc1"},
		{"zero", int32(0)},
		{"one", int32(1)},
		{"hundred", int32(100)},
		{"pi", math.Pi},
		{"str", "abc"},
		{"nullField", nil},
	}

	_, err := collection.InsertOne(ctx, doc)
	require.NoError(t, err)

	t.Run("Positive", func(t *testing.T) {
		t.Parallel()

		// exactCases assert an exact double result.
		for name, tc := range map[string]struct {
			expr any
			res  float64
		}{
			"Sin0":               {expr: bson.D{{"$sin", "$zero"}}, res: 0.0},
			"Cos0":               {expr: bson.D{{"$cos", "$zero"}}, res: 1.0},
			"Tan0":               {expr: bson.D{{"$tan", "$zero"}}, res: 0.0},
			"Asin0":              {expr: bson.D{{"$asin", "$zero"}}, res: 0.0},
			"Acos1":              {expr: bson.D{{"$acos", "$one"}}, res: 0.0},
			"Atan0":              {expr: bson.D{{"$atan", "$zero"}}, res: 0.0},
			"Sinh0":              {expr: bson.D{{"$sinh", "$zero"}}, res: 0.0},
			"Cosh0":              {expr: bson.D{{"$cosh", "$zero"}}, res: 1.0},
			"Tanh0":              {expr: bson.D{{"$tanh", "$zero"}}, res: 0.0},
			"Asinh0":             {expr: bson.D{{"$asinh", "$zero"}}, res: 0.0},
			"Acosh1":             {expr: bson.D{{"$acosh", "$one"}}, res: 0.0},
			"Atanh0":             {expr: bson.D{{"$atanh", "$zero"}}, res: 0.0},
			"Log10Hundred":       {expr: bson.D{{"$log10", "$hundred"}}, res: 2.0},
			"RadiansToDegreesPi": {expr: bson.D{{"$radiansToDegrees", "$pi"}}, res: 180.0},
			"DegreesToRadians0":  {expr: bson.D{{"$degreesToRadians", "$zero"}}, res: 0.0},
			"Atan2Zero":          {expr: bson.D{{"$atan2", bson.A{"$zero", "$one"}}}, res: 0.0},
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
				require.Equal(t, []bson.D{{{"r", tc.res}}}, res)
			})
		}

		// deltaCases assert an irrational double result within a tolerance.
		for name, tc := range map[string]struct {
			expr any
			res  float64
		}{
			"Sin1":                {expr: bson.D{{"$sin", "$one"}}, res: math.Sin(1)},
			"Cos1":                {expr: bson.D{{"$cos", "$one"}}, res: math.Cos(1)},
			"DegreesToRadians180": {expr: bson.D{{"$degreesToRadians", int32(180)}}, res: math.Pi},
			"Atan2OneOne":         {expr: bson.D{{"$atan2", bson.A{"$one", "$one"}}}, res: math.Atan2(1, 1)},
			"AsinhHalf":           {expr: bson.D{{"$asinh", 0.5}}, res: math.Asinh(0.5)},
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
				require.Len(t, res, 1)
				require.Len(t, res[0], 1)

				actual, ok := res[0][0].Value.(float64)
				require.True(t, ok, "expected float64 result, got %T", res[0][0].Value)
				assert.InDelta(t, tc.res, actual, 1e-9)
			})
		}

		// nullCases assert null input yields null.
		for name, tc := range map[string]struct {
			expr any
		}{
			"SinNull":   {expr: bson.D{{"$sin", "$nullField"}}},
			"Atan2Null": {expr: bson.D{{"$atan2", bson.A{"$nullField", "$one"}}}},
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
				require.Equal(t, []bson.D{{{"r", nil}}}, res)
			})
		}
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any
		}{
			"SinNonNumeric":    {expr: bson.D{{"$sin", "$str"}}},
			"Log10NonNumeric":  {expr: bson.D{{"$log10", "$str"}}},
			"Atan2NonNumeric":  {expr: bson.D{{"$atan2", bson.A{"$one", "$str"}}}},
			"Atan2TooFewArgs":  {expr: bson.D{{"$atan2", bson.A{"$one"}}}},
			"Atan2TooManyArgs": {expr: bson.D{{"$atan2", bson.A{int32(1), int32(2), int32(3)}}}},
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

func TestAggregateTrigonometricDomains(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"outside", 2}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		operand        any
		want           any
		code           int32
	}{
		{"sinInfinity", "$sin", math.Inf(1), nil, 50989},
		{"cosInfinity", "$cos", math.Inf(-1), nil, 50989},
		{"tanInfinity", "$tan", math.Inf(1), nil, 50989},
		{"sinNaN", "$sin", math.NaN(), math.NaN(), 0},
		{"asinOutside", "$asin", "$outside", nil, 50989},
		{"acosOutside", "$acos", -2, nil, 50989},
		{"atanhOutside", "$atanh", 2, nil, 50989},
		{"acoshOutside", "$acosh", 0.5, nil, 50989},
		{"asinEndpoint", "$asin", 1, math.Pi / 2, 0},
		{"acosEndpoint", "$acos", -1, math.Pi, 0},
		{"acoshEndpoint", "$acosh", 1, float64(0), 0},
		{"acoshInfinity", "$acosh", math.Inf(1), math.Inf(1), 0},
		{"atanhLowerEndpoint", "$atanh", -1, math.Inf(-1), 0},
		{"atanhUpperEndpoint", "$atanh", 1, math.Inf(1), 0},
		{"atanhNaN", "$atanh", math.NaN(), math.NaN(), 0},
		{"atanInfinity", "$atan", math.Inf(1), math.Pi / 2, 0},
		{"unaryType", "$sinh", false, nil, 28765},
		{"degreesType", "$degreesToRadians", false, nil, 28765},
		{"degreesLarge", "$degreesToRadians", float64(math.MaxFloat64), float64(math.MaxFloat64) * (math.Pi / 180), 0},
		{"radiansLarge", "$radiansToDegrees", float64(1e306), float64(1e306) * (180 / math.Pi), 0},
		{"atan2FirstType", "$atan2", bson.A{false, nil}, nil, 51044},
		{"atan2SecondType", "$atan2", bson.A{1, false}, nil, 51045},
		{"atan2NullFirst", "$atan2", bson.A{nil, false}, nil, 0},
		{"atan2NullSecond", "$atan2", bson.A{1, nil}, nil, 0},
		{"atan2SignedZero", "$atan2", bson.A{math.Copysign(0, -1), -1}, -math.Pi, 0},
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
				switch {
				case math.IsNaN(want):
					require.True(t, math.IsNaN(actual))
				case math.IsInf(want, 0) || want == 0:
					require.Equal(t, math.Float64bits(want), math.Float64bits(actual))
				default:
					require.InEpsilon(t, want, actual, 1e-14)
				}
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAggregateDecimalAngleConversions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.D{{"degrees", decimal("180")}, {"radians", decimal("1E+400")}})
	require.NoError(t, err)
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.D{{"$project", bson.D{
			{"_id", 0},
			{"radians", bson.D{{"$degreesToRadians", "$degrees"}}},
			{"degrees", bson.D{{"$radiansToDegrees", "$radians"}}},
			{"zero", bson.D{{"$degreesToRadians", decimal("-0")}}},
			{"inf", bson.D{{"$radiansToDegrees", decimal("-Infinity")}}},
			{"nan", bson.D{{"$degreesToRadians", decimal("NaN")}}},
		}}},
	})
	require.NoError(t, err)
	defer cursor.Close(ctx)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{
		"radians": decimal("3.141592653589793238462643383279503"),
		"degrees": decimal("5.729577951308232087679815481410517E+401"),
		"zero":    decimal("-0E-35"),
		"inf":     decimal("-Infinity"),
		"nan":     decimal("NaN"),
	}}, rows)
}

func TestAggregateDecimalHyperbolicTangent(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		operator, input, want string
	}{
		{"$tanh", "0.5", "0.4621171572600097585023184836436726"},
		{"$atanh", "-0.5", "-0.5493061443340548456976226184612628"},
		{"$atanh", "0.9999999999999999999999999999999999", "39.49052017117874928301447079036328"},
		{"$atanh", "1.000000000000000000000000000000001", ""},
		{"$atanh", "-1", "-Infinity"},
		{"$atanh", "1", "Infinity"},
		{"$tanh", "-Infinity", "-1"},
		{"$tanh", "1E+400", "1"},
		{"$tanh", "1E-6176", "1E-6176"},
		{"$atanh", "-0", "-0E-6176"},
		{"$tanh", "NaN", "NaN"},
	} {
		t.Run(tc.operator+"/"+tc.input, func(t *testing.T) {
			input, err := primitive.ParseDecimal128(tc.input)
			require.NoError(t, err)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.operator, input}}}}}},
			})
			if tc.want == "" {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 50989, commandErr.Code)
				return
			}
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			got, ok := rows[0]["result"].(primitive.Decimal128)
			require.True(t, ok)
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestAggregateDecimalHyperbolicSineCosine(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		operator, input, want string
	}{
		{"$sinh", "-14150", "-9.244617257381687763023063770892395E+6144"},
		{"$sinh", "-10", "-11013.23287470339337723652455484637"},
		{"$cosh", "-1E-20", "1"},
		{"$sinh", "-1", "-1.175201193643801456882381850595601"},
		{"$cosh", "1", "1.543080634815243778477905620757062"},
		{"$sinh", "-1E-6176", "-1E-6176"},
		{"$cosh", "1E-6176", "1.000000000000000000000000000000000"},
		{"$sinh", "-0", "-0E-40"},
		{"$sinh", "-Infinity", "-Infinity"},
		{"$cosh", "-Infinity", "Infinity"},
		{"$sinh", "NaN", "NaN"},
		{"$cosh", "14150", "9.244617257381687763023063770892395E+6144"},
		{"$sinh", "-14151", "-Infinity"},
		{"$cosh", "1E+400", "Infinity"},
	} {
		t.Run(tc.operator+"/"+tc.input, func(t *testing.T) {
			input, err := primitive.ParseDecimal128(tc.input)
			require.NoError(t, err)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.operator, input}}}}}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			got, ok := rows[0]["result"].(primitive.Decimal128)
			require.True(t, ok)
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestAggregateDecimalInverseHyperbolic(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		operator, input, want string
	}{
		{"$asinh", "-1E+35", "-81.28362543535154425004693303541093"},
		{"$asinh", "1E-10", "9.999999999999999999983333333333334E-11"},
		{"$asinh", "1.031249999999999999999999999999999", "0.9032989496887816104458463818959200"},
		{"$asinh", "1.03125", "0.9032989496887816104458463818959207"},
		{"$asinh", "1.031250000000000000000000000000001", "0.9032989496887816104458463818959214"},
		{"$asinh", "1E+35", "81.28362543535154425004693303541093"},
		{"$acosh", "1.031249999999999999999999999999999", "0.2493534938428854878514390754100149"},
		{"$acosh", "1.03125", "0.2493534938428854878514390754100189"},
		{"$acosh", "1.031250000000000000000000000000001", "0.2493534938428854878514390754100227"},
		{"$acosh", "1E+35", "81.28362543535154425004693303541093"},
		{"$asinh", "-0.5", "-0.4812118250596034474977589134243684"},
		{"$asinh", "-1E-6176", "-0"},
		{"$asinh", "3.237587559719012555462219479113823E-4966", "0"},
		{"$asinh", "3.237587559719012555462219479113824E-4966", "6.475175119438025110924438958227647E-4966"},
		{"$asinh", "4E-4966", "6.475175119438025110924438958227647E-4966"},
		{"$asinh", "1E-4965", "1.295035023887605022184887791645529E-4965"},
		{"$asinh", "1E-4964", "9.712762679157037666386658437341470E-4965"},
		{"$asinh", "1E-4950", "9.999999999999997805429550186170765E-4951"},
		{"$asinh", "1E-4933", "9.999999999999999999999999999999977E-4934"},
		{"$asinh", "3.362103143112093506262677817321752E-4932", "3.362103143112093506262677817321752E-4932"},
		{"$asinh", "1E-4932", "1.000000000000000000000000000000000E-4932"},
		{"$asinh", "4E-4932", "4.000000000000000000000000000000000E-4932"},
		{"$asinh", "1E-4931", "1.000000000000000000000000000000000E-4931"},
		{"$asinh", "1E-400", "1.000000000000000000000000000000000E-400"},
		{"$asinh", "1E-18", "1.000000000000000000000000000000000E-18"},
		{"$asinh", "9.712762679157037666386658437341470E-4966", "1.295035023887605022184887791645529E-4965"},
		{"$asinh", "9.712762679157037666386658437341471E-4966", "1.295035023887605022184887791645529E-4965"},
		{"$asinh", "2.555555555555555555555555555555555E-4932", "2.555555555555555555555555555555555E-4932"},
		{"$asinh", "9.999999999999999999999999999999999E-4933", "9.999999999999999999999999999999996E-4933"},
		{"$asinh", "1.234567890123456789012345678901234E-200", "1.234567890123456789012345678901234E-200"},
		{"$asinh", "9.999999999999999999999999999999999E-20", "9.999999999999999999999999999999999E-20"},
		{"$asinh", "-1E-4951", "-9.999999999999971904729072434070322E-4952"},
		{"$asinh", "-1E-4965", "-1.295035023887605022184887791645529E-4965"},
		{"$asinh", "-1E-4966", "-0"},
		{"$asinh", "-0", "-0E-6176"},
		{"$asinh", "-Infinity", "-Infinity"},
		{"$asinh", "1E+6144", "14147.77595853597662791595672970219"},
		{"$acosh", "1E+6144", "14147.77595853597662791595672970219"},
		{"$acosh", "Infinity", "Infinity"},
		{"$acosh", "NaN", "NaN"},
		{"$acosh", "2", "1.316957896924816708625046347307968"},
		{"$acosh", "1.000000000000000000000000000000001", "4.472135954999579392818347337462552E-17"},
		{"$acosh", "1", "0"},
		{"$acosh", "0.9999999999999999999999999999999999", ""},
		{"$acosh", "-Infinity", ""},
	} {
		t.Run(tc.operator+"/"+tc.input, func(t *testing.T) {
			input, err := primitive.ParseDecimal128(tc.input)
			require.NoError(t, err)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.operator, input}}}}}},
			})
			if tc.want == "" {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 50989, commandErr.Code)
				return
			}
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			got, ok := rows[0]["result"].(primitive.Decimal128)
			require.True(t, ok)
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestAggregateDecimalArctangent(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	for _, tc := range []struct {
		name, operator string
		input          any
		want           string
	}{
		{"binaryRounding", "$atan", decimal("0.1"), "0.09966865249116202737844611987802060"},
		{"ratioBelowThreshold", "$atan2", bson.A{decimal("1E-41"), 1}, "1E-41"},
		{"ratioAtThreshold", "$atan2", bson.A{decimal("1E-36"), 1}, "9.999999999999999999999999999999999E-37"},
		{"unary", "$atan", decimal("1"), "0.7853981633974483096156608458198757"},
		{"small", "$atan", decimal("-1E-6176"), "-1E-6176"},
		{"zero", "$atan", decimal("-0"), "-0"},
		{"infinity", "$atan", decimal("-Infinity"), "-1.570796326794896619231321691639751"},
		{"quadrant1", "$atan2", bson.A{1, decimal("1")}, "0.7853981633974483096156608458198757"},
		{"quadrant2", "$atan2", bson.A{decimal("1"), -1}, "2.356194490192344928846982537459627"},
		{"quadrant3", "$atan2", bson.A{decimal("-1"), -1}, "-2.356194490192344928846982537459627"},
		{"quadrant4", "$atan2", bson.A{-1, decimal("1")}, "-0.7853981633974483096156608458198757"},
		{"zeroNegativeX", "$atan2", bson.A{decimal("-0"), -1}, "-3.141592653589793238462643383279503"},
		{"zeroPositiveX", "$atan2", bson.A{decimal("-0"), 1}, "-0E-6176"},
		{"positiveYNegativeZero", "$atan2", bson.A{1, decimal("-0")}, "1.570796326794896619231321691639751"},
		{"oppositeInfinities", "$atan2", bson.A{decimal("-Infinity"), math.Inf(1)}, "-0.785398163397448309615660845819876"},
		{"mixedDouble", "$atan2", bson.A{float64(4), decimal("3")}, "0.9272952180016122324285124629224287"},
		{"extremeRatio", "$atan2", bson.A{decimal("1E+6144"), decimal("-1E-6176")}, "1.570796326794896619231321691639751"},
		{"smallRatio", "$atan2", bson.A{decimal("1E-6000"), int64(2)}, "5E-6001"},
		{"nan", "$atan2", bson.A{decimal("NaN"), 1}, "NaN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.operator, tc.input}}}}}},
			})
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			got, ok := rows[0]["result"].(primitive.Decimal128)
			require.True(t, ok)
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestAggregateDecimalInverseCircular(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		operator, input, want string
	}{
		{"$asin", "1E-20", "1.000000000000000000000000000000000E-20"},
		{"$asin", "0.7", "0.7753974966107530637403533527149871"},
		{"$asin", "0.7000000000000000000000000000000001", "0.7753974966107530637403533527149872"},
		{"$asin", "-0.8", "-0.9272952180016122324285124629224288"},
		{"$acos", "1E-20", "1.570796326794896619221321691639751"},
		{"$acos", "0.7", "0.7953988301841435554909683389247644"},
		{"$acos", "0.7000000000000000000000000000000001", "0.7953988301841435554909683389247642"},
		{"$acos", "-0.8", "2.498091544796508851659834154562180"},
		{"$asin", "-0.5", "-0.5235987755982988730771072305465838"},
		{"$acos", "0.5", "1.047197551196597746154214461093168"},
		{"$asin", "-0", "-0E-40"},
		{"$asin", "-0.00", "-0E-42"},
		{"$asin", "1E-6176", "1E-6176"},
		{"$asin", "1", "1.570796326794896619231321691639751"},
		{"$asin", "-1", "-1.570796326794896619231321691639751"},
		{"$acos", "1", "0E-6176"},
		{"$acos", "-1", "3.141592653589793238462643383279503"},
		{"$acos", "0", "1.570796326794896619231321691639751"},
		{"$asin", "0.9999999999999999999999999999999999", "1.570796326794896605089186067908801"},
		{"$acos", "0.9999999999999999999999999999999999", "1.414213562373095048801688724209698E-17"},
		{"$acos", "1.000000000000000000000000000000001", ""},
		{"$asin", "-1.000000000000000000000000000000001", ""},
		{"$acos", "NaN", "NaN"},
		{"$asin", "Infinity", ""},
	} {
		t.Run(tc.operator+"/"+tc.input, func(t *testing.T) {
			input, err := primitive.ParseDecimal128(tc.input)
			require.NoError(t, err)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.operator, input}}}}}},
			})
			if tc.want == "" {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 50989, commandErr.Code)
				return
			}
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			got, ok := rows[0]["result"].(primitive.Decimal128)
			require.True(t, ok)
			require.Equal(t, tc.want, got.String())
		})
	}
}

func TestAggregateDecimalCircular(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	for _, tc := range []struct {
		operator, input, want string
	}{
		{"$sin", "1E-53", "1.000000000000000000000000000000000E-53"},
		{"$sin", "1E-36", "9.999999999999999999999999999999999E-37"},
		{"$sin", "1.570796326794896619231321691639752", "1"},
		{"$sin", "3.141592653589793238462643383279503", "-1.158028306006248941790250554076922E-34"},
		{"$sin", "9.999999999999999999999999999999999E+6144", "0.5582907749092521238056875912416942"},
		{"$cos", "1E-53", "1.000000000000000000000000000000000"},
		{"$cos", "1E-36", "1"},
		{"$cos", "1.570796326794896619231321691639752", "-5.579014153003124470895125277038460E-34"},
		{"$cos", "3.141592653589793238462643383279503", "-1"},
		{"$cos", "9.999999999999999999999999999999999E+6144", "-0.8296453523350967216289114223081674"},
		{"$tan", "1E-53", "1.000000000000000000000000000000000E-53"},
		{"$tan", "1E-36", "9.999999999999999999999999999999999E-37"},
		{"$tan", "1.570796326794896619231321691639752", "-1792431373312990339055441025239162"},
		{"$tan", "3.141592653589793238462643383279503", "1.158028306006248941790250554076922E-34"},
		{"$tan", "9.999999999999999999999999999999999E+6144", "-0.6729270203682844056779140311680750"},
		{"$sin", "1", "0.8414709848078965066525023216302991"},
		{"$cos", "-2", "-0.4161468365471423869975682295007621"},
		{"$tan", "3", "-0.1425465430742778052956354105339135"},
		{"$sin", "1E+400", "-0.9985382319830977229161592806918982"},
		{"$cos", "1E+6144", "0.3993286706252226496850307517433642"},
		{"$tan", "1.570796326794896619231321691639751", "2261938930836633226244288822199802"},
		{"$sin", "-0", "-0"},
		{"$cos", "0", "1.000000000000000000000000000000000"},
		{"$tan", "-0", "-0E-40"},
		{"$tan", "-1E-6176", "-1E-6176"},
		{"$sin", "NaN", "NaN"},
		{"$cos", "-Infinity", ""},
		{"$sin", "Infinity", ""},
		{"$tan", "-Infinity", ""},
	} {
		t.Run(tc.operator+"/"+tc.input, func(t *testing.T) {
			input, err := primitive.ParseDecimal128(tc.input)
			require.NoError(t, err)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"result", bson.D{{tc.operator, input}}}}}},
			})
			if tc.want == "" {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 50989, commandErr.Code)
				return
			}
			require.NoError(t, err)
			defer cursor.Close(ctx)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			got, ok := rows[0]["result"].(primitive.Decimal128)
			require.True(t, ok)
			require.Equal(t, tc.want, got.String())
		})
	}
}
