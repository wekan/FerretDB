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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestAggregateExprString covers the string aggregation expression operators
// added on top of FerretDB v1.24.2: $concat, $toUpper, $toLower, $strLenCP,
// $strLenBytes, $strcasecmp, $substr, $substrCP, $substrBytes, $split, $trim,
// $ltrim, $rtrim, $indexOfCP, $indexOfBytes, $replaceOne, $replaceAll and
// $regexMatch.
func TestAggregateExprString(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	// "aébc" mixes a multi-byte code point (é is 2 bytes) with ASCII, so the CP
	// and byte variants of the operators return different results.
	doc := bson.D{
		{"_id", "doc1"},
		{"s", "Hello"},
		{"multi", "aébc"},
		{"csv", "a,b,c"},
		{"padded", "--Hello--"},
		{"spaced", "  Hello  "},
		{"sentence", "the cat sat"},
		{"num", int32(42)},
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
			"Concat": {
				expr: bson.D{{"$concat", bson.A{"$s", " ", "World"}}},
				res:  bson.D{{"r", "Hello World"}},
			},
			"ConcatNull": {
				expr: bson.D{{"$concat", bson.A{"$s", "$nullField"}}},
				res:  bson.D{{"r", nil}},
			},
			"ToUpper": {
				expr: bson.D{{"$toUpper", "$s"}},
				res:  bson.D{{"r", "HELLO"}},
			},
			"ToUpperInt": {
				expr: bson.D{{"$toUpper", "$num"}},
				res:  bson.D{{"r", "42"}},
			},
			"ToUpperDouble": {
				expr: bson.D{{"$toUpper", 1.23456789012345}},
				res:  bson.D{{"r", "1.23457"}},
			},
			"ToLowerInfinity": {
				expr: bson.D{{"$toLower", math.Inf(1)}},
				res:  bson.D{{"r", "inf"}},
			},
			"ToLowerDate": {
				expr: bson.D{{"$toLower", primitive.DateTime(123)}},
				res:  bson.D{{"r", "1970-01-01t00:00:00.123z"}},
			},
			"ToUpperASCIIOnly": {
				expr: bson.D{{"$toUpper", "aé"}},
				res:  bson.D{{"r", "Aé"}},
			},
			"ToUpperNull": {
				expr: bson.D{{"$toUpper", "$nullField"}},
				res:  bson.D{{"r", ""}},
			},
			"ToLower": {
				expr: bson.D{{"$toLower", "$s"}},
				res:  bson.D{{"r", "hello"}},
			},
			"StrLenCP": {
				expr: bson.D{{"$strLenCP", "$multi"}},
				res:  bson.D{{"r", int32(4)}},
			},
			"StrLenBytes": {
				expr: bson.D{{"$strLenBytes", "$multi"}},
				res:  bson.D{{"r", int32(5)}},
			},
			"StrcasecmpEqual": {
				expr: bson.D{{"$strcasecmp", bson.A{"$s", "HELLO"}}},
				res:  bson.D{{"r", int32(0)}},
			},
			"StrcasecmpLess": {
				expr: bson.D{{"$strcasecmp", bson.A{"$s", "world"}}},
				res:  bson.D{{"r", int32(-1)}},
			},
			"Substr": {
				expr: bson.D{{"$substr", bson.A{"$s", int32(0), int32(2)}}},
				res:  bson.D{{"r", "He"}},
			},
			"SubstrBytes": {
				expr: bson.D{{"$substrBytes", bson.A{"$multi", int32(0), int32(3)}}},
				res:  bson.D{{"r", "aé"}},
			},
			"SubstrCP": {
				expr: bson.D{{"$substrCP", bson.A{"$multi", int32(0), int32(3)}}},
				res:  bson.D{{"r", "aéb"}},
			},
			"Split": {
				expr: bson.D{{"$split", bson.A{"$csv", ","}}},
				res:  bson.D{{"r", bson.A{"a", "b", "c"}}},
			},
			"SplitNoMatch": {
				expr: bson.D{{"$split", bson.A{"$s", "x"}}},
				res:  bson.D{{"r", bson.A{"Hello"}}},
			},
			"Trim": {
				expr: bson.D{{"$trim", bson.D{{"input", "$spaced"}}}},
				res:  bson.D{{"r", "Hello"}},
			},
			"TrimChars": {
				expr: bson.D{{"$trim", bson.D{{"input", "$padded"}, {"chars", "-"}}}},
				res:  bson.D{{"r", "Hello"}},
			},
			"Ltrim": {
				expr: bson.D{{"$ltrim", bson.D{{"input", "$padded"}, {"chars", "-"}}}},
				res:  bson.D{{"r", "Hello--"}},
			},
			"Rtrim": {
				expr: bson.D{{"$rtrim", bson.D{{"input", "$padded"}, {"chars", "-"}}}},
				res:  bson.D{{"r", "--Hello"}},
			},
			"IndexOfCPHit": {
				expr: bson.D{{"$indexOfCP", bson.A{"$multi", "b"}}},
				res:  bson.D{{"r", int32(2)}},
			},
			"IndexOfCPMiss": {
				expr: bson.D{{"$indexOfCP", bson.A{"$multi", "z"}}},
				res:  bson.D{{"r", int32(-1)}},
			},
			"IndexOfBytes": {
				expr: bson.D{{"$indexOfBytes", bson.A{"$multi", "b"}}},
				res:  bson.D{{"r", int32(3)}},
			},
			"IndexOfCPStart": {
				expr: bson.D{{"$indexOfCP", bson.A{"$sentence", "t", int32(1)}}},
				res:  bson.D{{"r", int32(6)}},
			},
			"ReplaceOne": {
				expr: bson.D{{"$replaceOne", bson.D{{"input", "$sentence"}, {"find", "cat"}, {"replacement", "dog"}}}},
				res:  bson.D{{"r", "the dog sat"}},
			},
			"ReplaceAll": {
				expr: bson.D{{"$replaceAll", bson.D{{"input", "$csv"}, {"find", ","}, {"replacement", "-"}}}},
				res:  bson.D{{"r", "a-b-c"}},
			},
			"ReplaceOneNull": {
				expr: bson.D{{"$replaceOne", bson.D{{"input", "$nullField"}, {"find", "a"}, {"replacement", "b"}}}},
				res:  bson.D{{"r", nil}},
			},
			"RegexMatchTrue": {
				expr: bson.D{{"$regexMatch", bson.D{{"input", "$s"}, {"regex", "ell"}}}},
				res:  bson.D{{"r", true}},
			},
			"RegexMatchFalse": {
				expr: bson.D{{"$regexMatch", bson.D{{"input", "$s"}, {"regex", "xyz"}}}},
				res:  bson.D{{"r", false}},
			},
			"RegexMatchInsensitive": {
				expr: bson.D{{"$regexMatch", bson.D{{"input", "$s"}, {"regex", "hello"}, {"options", "i"}}}},
				res:  bson.D{{"r", true}},
			},
			"RegexMatchInsensitiveFalse": {
				expr: bson.D{{"$regexMatch", bson.D{{"input", "$s"}, {"regex", "hello"}}}},
				res:  bson.D{{"r", false}},
			},
			"RegexMatchBSONRegex": {
				expr: bson.D{{"$regexMatch", bson.D{{"input", "$s"}, {"regex", primitive.Regex{Pattern: "HELLO", Options: "i"}}}}},
				res:  bson.D{{"r", true}},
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

	t.Run("MissingStringLengthInput", func(t *testing.T) {
		_, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$project", bson.D{{"r", bson.D{{"$strLenCP", "$missing"}}}}}},
		})
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, int32(34471), commandErr.Code)
		require.Contains(t, commandErr.Message, "found: missing")
	})

	t.Run("Negative", func(t *testing.T) {
		t.Parallel()

		for name, tc := range map[string]struct {
			expr any // computed expression that must fail
		}{
			"ConcatNonString": {
				expr: bson.D{{"$concat", bson.A{"$s", "$num"}}},
			},
			"StrcasecmpWrongArgsLen": {
				expr: bson.D{{"$strcasecmp", bson.A{"$s"}}},
			},
			"SplitEmptyDelimiter": {
				expr: bson.D{{"$split", bson.A{"$csv", ""}}},
			},
			"ToUpperBoolean": {
				expr: bson.D{{"$toUpper", true}},
			},
			"SubstrWrongArgsLen": {
				expr: bson.D{{"$substr", bson.A{"$s", int32(0)}}},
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

// TestAggregateStringReplacement checks replacement evaluation and error timing.
func TestAggregateStringReplacement(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"text", "é"}})
	require.NoError(t, err)

	pipeline := func(name string, spec any, id int) bson.A {
		return bson.A{
			bson.D{{"$match", bson.D{{"_id", id}}}},
			bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{name, spec}}}}}},
		}
	}
	for _, name := range []string{"$replaceOne", "$replaceAll"} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				name        string
				replacement any
				want        any
			}{
				{"null", nil, nil},
				{"missing", "$missing", nil},
				{"emptyFind", "-", "-é"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					find := "é"
					want := tc.want
					if tc.name == "emptyFind" {
						find = ""
						if name == "$replaceAll" {
							want = "-\xc3-\xa9-"
						}
					}
					spec := bson.D{{"input", "$text"}, {"find", find}, {"replacement", tc.replacement}}
					cursor, err := collection.Aggregate(ctx, pipeline(name, spec, 1))
					require.NoError(t, err)
					var rows []bson.D
					require.NoError(t, cursor.All(ctx, &rows))
					require.Equal(t, []bson.D{{{"result", want}}}, rows)
				})
			}

			for _, tc := range []struct {
				name string
				spec any
				code int32
				id   int
			}{
				{"nonObject", true, 51751, 2},
				{"arrayInsteadOfObject", bson.A{bson.D{{"input", "a"}, {"find", "a"}, {"replacement", "b"}}}, 51751, 2},
				{"unknown", bson.D{{"extra", 1}}, 51750, 2},
				{"missingInput", bson.D{}, 51749, 2},
				{"missingFind", bson.D{{"input", "a"}}, 51748, 2},
				{"missingReplacement", bson.D{{"input", "a"}, {"find", "a"}}, 51747, 2},
				{"invalidInput", bson.D{{"input", 1}, {"find", nil}, {"replacement", nil}}, 51746, 1},
				{"invalidFind", bson.D{{"input", nil}, {"find", 1}, {"replacement", nil}}, 51745, 1},
				{"invalidReplacement", bson.D{{"input", nil}, {"find", nil}, {"replacement", 1}}, 51744, 1},
				{"constantErrorDeferred", bson.D{{"input", nil}, {"find", nil}, {"replacement", 1}}, 0, 2},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cursor, err := collection.Aggregate(ctx, pipeline(name, tc.spec, tc.id))
					if err == nil {
						err = cursor.All(ctx, &[]bson.D{})
					}
					if tc.code == 0 {
						require.NoError(t, err)
						return
					}
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
				})
			}
		})
	}
}

func TestAggregateStringSearchBounds(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"text", "éab"}, {"bad", 10}})
	require.NoError(t, err)

	for _, op := range []struct {
		name                 string
		inputCode, tokenCode int32
		crossing, terminal   int32
	}{
		{"$indexOfBytes", 40091, 40092, -1, 4},
		{"$indexOfCP", 40093, 40094, 1, -1},
	} {
		t.Run(op.name, func(t *testing.T) {
			terminal := 4
			crossingEnd := 3
			if op.name == "$indexOfCP" {
				terminal = 3
				crossingEnd = 2
			}
			for _, tc := range []struct {
				name string
				args bson.A
				want any
				code int32
			}{
				{"crossingEnd", bson.A{"$text", "ab", 0, crossingEnd}, op.crossing, 0},
				{"emptyAtTerminal", bson.A{"$text", "", terminal}, op.terminal, 0},
				{"emptyPastTerminal", bson.A{"$text", "", terminal + 1}, int32(-1), 0},
				{"emptyBeforeStart", bson.A{"$text", "", 2, 1}, int32(-1), 0},
				{"emptyInput", bson.A{"", ""}, int32(0), 0},
				{"missingInput", bson.A{"$missing", nil, -1}, nil, 0},
				{"invalidInput", bson.A{"$bad", ""}, nil, op.inputCode},
				{"nullToken", bson.A{"$text", nil}, nil, op.tokenCode},
				{"missingToken", bson.A{"$text", "$missing"}, nil, op.tokenCode},
				{"validDynamicToken", bson.A{"$text", "$text"}, int32(0), 0},
				{"negativeStart", bson.A{"$text", "", -1}, nil, 40097},
				{"negativeEnd", bson.A{"$text", "", 0, -1}, nil, 40097},
				{"nullEnd", bson.A{"$text", "", 0, nil}, nil, 40096},
				{"fractionalStart", bson.A{"$text", "", 1.5}, nil, 40096},
				{"wideEnd", bson.A{"$text", "", 0, int64(1) << 31}, nil, 40096},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cursor, err := collection.Aggregate(ctx, bson.A{
						bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{op.name, tc.args}}}}}},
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
		})
	}
}

func TestAggregateCodePointMalformedUTF8(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		args           any
		want           any
		code           int32
	}{
		{"lengthIgnoresContinuation", "$strLenCP", "a\x80b", int32(2), 0},
		{"searchChecksTrailingContinuation", "$indexOfCP", bson.A{"a\x80", "a"}, nil, 40095},
		{"searchSkipsByLeadByte", "$indexOfCP", bson.A{"\xc3ab", "b"}, int32(1), 0},
		{"substringPreservesBytes", "$substrCP", bson.A{"\xc3ab", 0, 1}, "\xc3a", 0},
		{"substringKeepsTruncatedPoint", "$substrCP", bson.A{"\xc3", 0, 1}, "\xc3", 0},
		{"substringIgnoresUnscannedBytes", "$substrCP", bson.A{"a\x80", 0, 1}, "a", 0},
		{"substringContinuationBeforeStart", "$substrCP", bson.A{"\x80a", 1, 0}, nil, 34456},
		{"substringInvalidWidthBeforeStart", "$substrCP", bson.A{"\xf8a", 1, 0}, nil, 34457},
		{"substringContinuationInRange", "$substrCP", bson.A{"a\x80", 0, 2}, nil, 34458},
		{"substringInvalidWidthInRange", "$substrCP", bson.A{"\xf8a", 0, 1}, nil, 34459},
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

func TestAggregateSubstringArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	dec := func(text string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(text)
		require.NoError(t, err)
		return d
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"start", 1}, {"text", "éa"}, {"offset", dec("1.00")}, {"size", dec("1.5")}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		args           bson.A
		want           any
		code           int32
	}{
		{"decimalCPField", "$substrCP", bson.A{"$text", "$offset", dec("1.0")}, "a", 0},
		{"decimalCPZero", "$substrCP", bson.A{"éa", dec("-0.00"), dec("1.00")}, "é", 0},
		{"decimalCPFraction", "$substrCP", bson.A{"abc", dec("1.00000000000000000001"), 1}, nil, 34451},
		{"decimalCPLength", "$substrCP", bson.A{"abc", 0, "$size"}, nil, 34453},
		{"decimalCPWide", "$substrCP", bson.A{"abc", 0, dec("2147483648")}, nil, 34453},
		{"decimalCPMax", "$substrCP", bson.A{"abc", 0, dec("2147483647")}, "abc", 0},
		{"decimalCPNegative", "$substrCP", bson.A{"abc", dec("-1.0"), 1}, nil, 34455},
		{"decimalCPNaN", "$substrCP", bson.A{"abc", dec("NaN"), 1}, nil, 34451},
		{"decimalByteTieUp", "$substrBytes", bson.A{"abcd", "$size", "$size"}, "cd", 0},
		{"decimalByteTieDown", "$substr", bson.A{"abcd", dec("2.5"), dec("0.5")}, "", 0},
		{"decimalByteAboveTie", "$substrBytes", bson.A{"abcd", dec("2.50000000000000000001"), 1}, "d", 0},
		{"decimalByteBelowTie", "$substrBytes", bson.A{"abcd", dec("1.49999999999999999999"), 1}, "b", 0},
		{"decimalByteNegativeZero", "$substrBytes", bson.A{"abc", dec("-0.5"), dec("-0.8")}, "abc", 0},
		{"decimalByteNegative", "$substrBytes", bson.A{"abc", dec("-0.8"), 1}, nil, 50752},
		{"decimalByteMax", "$substrBytes", bson.A{"abc", dec("9223372036854775807"), 1}, "", 0},
		{"decimalByteOverflow", "$substrBytes", bson.A{"abc", dec("9223372036854775808"), 1}, nil, 50752},
		{"decimalByteInfinity", "$substrBytes", bson.A{"abc", 1, dec("Infinity")}, "bc", 0},
		{"decimalByteNaN", "$substrBytes", bson.A{"abc", dec("NaN"), 1}, nil, 50752},
		{"decimalByteContinuation", "$substr", bson.A{"$text", dec("0.9"), 1}, nil, 28656},
		{"byteNumberInput", "$substrBytes", bson.A{12345, 1, 2}, "23", 0},
		{"codePointNumberInput", "$substrCP", bson.A{12345, "$start", 2}, "23", 0},
		{"negativeInfinityInput", "$substrBytes", bson.A{math.Inf(-1), 0, 4}, "-inf", 0},
		{"nanInput", "$substrCP", bson.A{math.NaN(), 0, 3}, "nan", 0},
		{"dateInput", "$substrCP", bson.A{primitive.DateTime(0), 0, 10}, "1970-01-01", 0},
		{"nullInput", "$substrBytes", bson.A{nil, 0, 2}, "", 0},
		{"missingInput", "$substrCP", bson.A{"$missing", 0, 2}, "", 0},
		{"invalidInput", "$substrBytes", bson.A{true, 0, 2}, nil, 16007},
		{"byteFraction", "$substrBytes", bson.A{"abc", 1.9, 1.9}, "b", 0},
		{"byteNegativeLength", "$substr", bson.A{"$text", 2, -1}, "a", 0},
		{"byteNegativeStart", "$substr", bson.A{"$text", -1, 1}, nil, 50752},
		{"byteNullStart", "$substrBytes", bson.A{"$text", nil, 1}, nil, 16034},
		{"byteNullLength", "$substrBytes", bson.A{"$text", 0, nil}, nil, 16035},
		{"byteOutOfRangeDouble", "$substrBytes", bson.A{"abc", 1e30, 1}, nil, 31109},
		{"byteContinuationStart", "$substr", bson.A{"$text", "$start", 1}, nil, 28656},
		{"byteContinuationEnd", "$substrBytes", bson.A{"$text", 0, "$start"}, nil, 28657},
		{"codePointFractionStart", "$substrCP", bson.A{"abc", 1.5, 1}, nil, 34451},
		{"codePointFractionLength", "$substrCP", bson.A{"abc", 0, 1.5}, nil, 34453},
		{"codePointWideStart", "$substrCP", bson.A{"abc", int64(1) << 31, 1}, nil, 34451},
		{"codePointNullStart", "$substrCP", bson.A{"abc", nil, 1}, nil, 34450},
		{"codePointMissingLength", "$substrCP", bson.A{"abc", 0, "$missing"}, nil, 34452},
		{"codePointNegativeLength", "$substrCP", bson.A{"abc", 0, -1}, nil, 34454},
		{"codePointNegativeStart", "$substrCP", bson.A{"abc", -1, 1}, nil, 34455},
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

func TestAggregateStringCaseBytes(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"number", 123}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		args           any
		want           any
		code           int32
	}{
		{"numericComparison", "$strcasecmp", bson.A{"$number", "123"}, int32(0), 0},
		{"dateComparison", "$strcasecmp", bson.A{primitive.DateTime(0), "1970-01-01t00:00:00.000z"}, int32(0), 0},
		{"missingComparison", "$strcasecmp", bson.A{"$missing", ""}, int32(0), 0},
		{"unsupportedOperand", "$strcasecmp", bson.A{"abc", true}, nil, 16007},
		{"asciiPrefixOrdering", "$strcasecmp", bson.A{"a", "AB"}, int32(-1), 0},
		{"nonASCIIComparison", "$strcasecmp", bson.A{"é", "É"}, int32(1), 0},
		{"malformedComparison", "$strcasecmp", bson.A{"a\x81", "A\x80"}, int32(1), 0},
		{"upperPreservesBytes", "$toUpper", "a\x80é", "A\x80é", 0},
		{"lowerPreservesBytes", "$toLower", "A\x80É", "a\x80É", 0},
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
	t.Run("documentDependentErrorDeferred", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.D{{"$match", bson.D{{"_id", 2}}}},
			bson.D{{"$project", bson.D{{"result", bson.D{{"$strcasecmp", bson.A{"$number", true}}}}}}},
		})
		require.NoError(t, err)
		var rows []bson.D
		require.NoError(t, cursor.All(ctx, &rows))
		require.Empty(t, rows)
	})

}

func TestAggregateTrimArguments(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"text", "éaé"}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		spec           any
		want           any
		code           int32
	}{
		{"defaultUnicode", "$trim", bson.D{{"input", "\x00\u00a0\u1680\u2003x\u200a\x00"}}, "x", 0},
		{"nonDefaultWhitespace", "$trim", bson.D{{"input", " \u202fx\u3000 "}}, "\u202fx\u3000", 0},
		{"left", "$ltrim", bson.D{{"input", "$text"}, {"chars", "é"}}, "aé", 0},
		{"right", "$rtrim", bson.D{{"input", "$text"}, {"chars", "é"}}, "éa", 0},
		{"emptyChars", "$trim", bson.D{{"input", " a "}, {"chars", ""}}, " a ", 0},
		{"nullChars", "$trim", bson.D{{"input", "$text"}, {"chars", nil}}, nil, 0},
		{"missingChars", "$trim", bson.D{{"input", "$text"}, {"chars", "$missing"}}, nil, 0},
		{"missingInput", "$trim", bson.D{{"input", "$missing"}, {"chars", 1}}, nil, 0},
		{"nonObject", "$trim", bson.A{bson.D{{"input", "$text"}}}, nil, 50696},
		{"unknownArgument", "$rtrim", bson.D{{"input", "$text"}, {"extra", true}}, nil, 50694},
		{"missingArgument", "$ltrim", bson.D{{"chars", "é"}}, nil, 50695},
		{"invalidInput", "$trim", bson.D{{"input", 4}, {"chars", nil}}, nil, 50699},
		{"invalidChars", "$trim", bson.D{{"input", "$text"}, {"chars", 4}}, nil, 50700},
		{"unexpectedContinuation", "$trim", bson.D{{"input", "a"}, {"chars", "x\x80"}}, nil, 5156305},
		{"truncatedChars", "$trim", bson.D{{"input", "a"}, {"chars", "\xc3"}}, nil, 5156304},
		{"rawByteMatching", "$rtrim", bson.D{{"input", "a\xc3z"}, {"chars", "\xc3z"}}, "a", 0},
		{"preserveMalformedInput", "$trim", bson.D{{"input", "\x80a\x81"}, {"chars", "�"}}, "\x80a\x81", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false}, {"result", bson.D{{tc.operator, tc.spec}}}}}},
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

	for _, tc := range []struct {
		name, charsField string
		deferred         bool
	}{
		{"documentDependentErrorDeferred", "$text", true},
		{"constantErrorBeforeScan", "é", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"input", 4}, {"chars", tc.charsField}}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$match", bson.D{{"_id", 2}}}},
				bson.D{{"$project", bson.D{{"result", bson.D{{"$trim", spec}}}}}},
			})
			if !tc.deferred {
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, int32(50699), commandErr.Code)
				return
			}
			require.NoError(t, err)
			var rows []bson.D
			require.NoError(t, cursor.All(ctx, &rows))
			require.Empty(t, rows)
		})
	}
}

func TestAggregateTrimCharsByteLimit(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("trim character-set limit requires MongoDB 8.3")
	}

	boundary := strings.Repeat("é", 2048)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"text", "éaé"}, {"oversized", boundary + "x"}})
	require.NoError(t, err)

	for _, op := range []struct {
		name, want string
	}{
		{"$trim", "a"},
		{"$ltrim", "aé"},
		{"$rtrim", "éa"},
	} {
		for _, tc := range []struct {
			name, input, chars string
			want               any
			oversized          bool
		}{
			{"boundary", "$text", boundary, op.want, false},
			{"constantOversize", "éaé", boundary + "x", nil, true},
			{"fieldOversize", "$text", "$oversized", nil, true},
			{"missingInput", "$missing", "$oversized", nil, false},
		} {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				expression := bson.D{{op.name, bson.D{{"input", tc.input}, {"chars", tc.chars}}}}
				cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
					bson.D{{"$project", bson.D{{"_id", 0}, {"result", expression}}}},
				})
				var rows []bson.D
				if err == nil {
					err = cursor.All(ctx, &rows)
				}
				if tc.oversized {
					var commandError mongo.CommandError
					require.ErrorAs(t, err, &commandError)
					require.Equal(t, int32(12066800), commandError.Code)
					require.Contains(t, commandError.Message, "got 4097 bytes")
					return
				}
				require.NoError(t, err)
				require.Equal(t, []bson.D{{{"result", tc.want}}}, rows)
			})
		}
	}
}

// TestAggregateTrimValidation separates source-order parsing from input-first
// constant evaluation and per-document type checks.
func TestAggregateTrimValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", "present"}})
	require.NoError(t, err)
	invalid := bson.D{{"$divide", bson.A{1}}}
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	power := bson.D{{"$pow", bson.A{0, -1}}}
	for _, op := range []string{"$trim", "$ltrim", "$rtrim"} {
		for _, stage := range []string{"$project", "$set"} {
			for _, tc := range []struct {
				name string
				spec bson.D
				code int32
			}{
				{"CharsBeforeUnknown", bson.D{{"chars", invalid}, {"other", 1}}, 16020},
				{"UnknownBeforeChars", bson.D{{"other", 1}, {"chars", invalid}}, 50694},
				{"CharsBeforeMissingInput", bson.D{{"chars", invalid}}, 16020},
				{"UnknownBeforeFolding", bson.D{{"input", divide}, {"other", 1}}, 50694},
				{"InputFoldsFirst", bson.D{{"chars", power}, {"input", divide}}, 2},
				{"NullStillFoldsChars", bson.D{{"input", nil}, {"chars", divide}}, 2},
				{"NullSkipsTypeCheck", bson.D{{"input", nil}, {"chars", 1}}, 0},
				{"DynamicInput", bson.D{{"input", "$field"}, {"chars", 1}}, 0},
				{"ConstantCharsType", bson.D{{"input", "x"}, {"chars", 1}}, 50700},
			} {
				t.Run(op+"/"+stage+"/"+tc.name, func(t *testing.T) {
					cursor, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", "absent"}}}}, bson.D{{stage, bson.D{{"v", bson.D{{op, tc.spec}}}}}}})
					var rows []bson.D
					if err == nil {
						err = cursor.All(ctx, &rows)
					}
					if tc.code == 0 {
						require.NoError(t, err)
						require.Empty(t, rows)
						return
					}
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
				})
			}
		}
	}
}
