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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateRegexFind(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "input": "é ab 😀 A", "wrong": 1})
	require.NoError(t, err)

	first := bson.M{"match": "ab", "idx": int32(2), "captures": bson.A{"b"}}
	second := bson.M{"match": "A", "idx": int32(7), "captures": bson.A{nil}}
	match := bson.M{"input": "$input", "regex": primitive.Regex{Pattern: "a(b)?", Options: "i"}}
	noMatch := bson.M{"input": "$input", "regex": "z"}
	missing := bson.M{"input": "$missing", "regex": "z"}
	zeroWidth := bson.M{"input": "é x", "regex": "^|$"}
	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$project": bson.M{
			"_id": 0, "first": bson.M{"$regexFind": match}, "all": bson.M{"$regexFindAll": match},
			"noFirst": bson.M{"$regexFind": noMatch}, "noAll": bson.M{"$regexFindAll": noMatch},
			"missing": bson.M{"$regexFindAll": missing}, "zeroWidth": bson.M{"$regexFindAll": zeroWidth},
		}},
	})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cursor.All(ctx, &docs))
	require.Equal(t, []bson.M{{
		"first": first, "all": bson.A{first, second}, "noFirst": nil, "noAll": bson.A{}, "missing": bson.A{},
		"zeroWidth": bson.A{
			bson.M{"match": "", "idx": int32(0), "captures": bson.A{}},
			bson.M{"match": "", "idx": int32(3), "captures": bson.A{}},
		},
	}}, docs)

	for _, tc := range []struct {
		name string
		spec bson.M
		code int32
	}{
		{"WrongInput", bson.M{"input": "$wrong", "regex": "."}, 51104},
		{"UnknownOption", bson.M{"input": "$input", "regex": ".", "extra": true}, 31024},
		{"DuplicateOptions", bson.M{"input": "$input", "regex": primitive.Regex{Pattern: ".", Options: "i"}, "options": ""}, 51107},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"all": bson.M{"$regexFindAll": tc.spec}}},
			})
			if err == nil {
				err = cursor.All(ctx, &[]bson.M{})
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestAggregateRegexConstantValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "input": "a", "options": "q"})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, operator string
		pattern        any
		options        any
		code           int32
	}{
		{"InvalidPattern", "$regexMatch", "[", nil, 51111},
		{"FoldedPattern", "$regexFind", bson.M{"$concat": bson.A{"[", "a"}}, nil, 51111},
		{"InvalidFlag", "$regexFindAll", ".", "q", 51108},
		{"InvalidPatternType", "$regexMatch", 1, nil, 51105},
		{"NullPatternInvalidOptionType", "$regexMatch", nil, 1, 51106},
		{"DuplicateFlags", "$regexMatch", primitive.Regex{Pattern: ".", Options: "i"}, "m", 51107},
		{"NulPattern", "$regexFind", "a\x00b", nil, 51109},
		{"NulOptions", "$regexFindAll", ".", "i\x00", 51110},
		{"DynamicPattern", "$regexMatch", "$pattern", "q", 0},
		{"DynamicOptions", "$regexFind", "[", "$options", 0},
		{"ValidPattern", "$regexFindAll", ".", "i", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.M{"input": "$input", "regex": tc.pattern}
			if tc.options != nil {
				spec["options"] = tc.options
			}
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"_id": 0}},
				bson.M{"$project": bson.M{"result": bson.M{tc.operator: spec}}},
			})
			if tc.code == 0 {
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cursor.All(ctx, &rows))
				require.Empty(t, rows)
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestRegexExtendedOption(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name    string
		pattern string
		match   string
		miss    string
		options string
	}{
		{"NonNewlineInDotAll", `(?s)^a\Nb$`, "a😀b", "a\nb", ""},
		{"RepeatedNonNewline", `(?s)^\N{2}\z`, "é😀", "é\n", ""},
		{"UnicodeCodePoint", `^\N{U+1F600}\z`, "😀", "🙂", ""},
		{"OctalCodePoint", `^[\o{101}\o{373000}]\z`, "😀", "B", ""},
		{"ControlCharacter", `^\cA[\cz]\z`, "\x01\x1a", "Az", ""},
		{"HorizontalWhitespace", `^\h+\z`, " ᠎ 　", " \n", ""},
		{"VerticalWhitespace", `^\v+\z`, "\r\n\u0085\u2028\u2029", " ", ""},
		{"NonHorizontalWhitespace", `^\H+\z`, "a\n😀", "a\t😀", ""},
		{"NonVerticalWhitespace", `^\V+\z`, "a\t😀", "a\r😀", ""},
		{"WhitespaceInClass", `^[\h\v#]+\z`, " #\n", "a", ""},
		{"ComplementInClass", `^[\H ]+\z`, "a 😀", "a ", ""},
		{"NegatedClass", `(?xx)^[ ^ \V ]+\z`, "\f\u2028", "\t", ""},
		{"QuotedWhitespaceEscape", `^\Q\h\E\z`, `\h`, " ", ""},
		{"EscapedBackslash", `^\\v\z`, `\v`, "\v", ""},
		{"InlineComment", `^ a(?# whitespace and [ brackets) b$`, " a b", " ab", ""},
		{"CommentBetweenAtomAndQuantifier", `^a(?# repeat the a)+$`, "aaa", "a+", ""},
		{"CommentInExtendedMode", "(?x)^ a (?# a # b) b $", "ab", "a b", ""},
		{"EscapedCommentInLiteral", `^\Q(?#literal)\E$`, "(?#literal)", "", ""},
		{"CommentInClass", `^[(?#)]+$`, "(?#)", "x", ""},
		{"ResetGlobalOptions", `^a(?^) b$`, "A b", "A B", "ix"},
		{"ResetScopedOptions", `^(?ix: a (?^: B ) c )$`, "A B C", "A b C", ""},
		{"ResetAndReenableExtended", `(?i)^a(?^x: B )c$`, "ABc", "Abc", ""},
		{"ResetAndReenableCaseFold", `(?x)^a(?^i: B )c$`, "a b c", "abc", ""},
		{"Comments", "^ a # a comment with [\n b $", "ab", "a b", "x"},
		{"EscapedCharacters", `^ a\ \# b $`, "a #b", "ab", "x"},
		{"CharacterClass", `^ [ #] [[:digit:] #] $`, " #", " a", "x"},
		{"QuotedLiteral", `^ \Qa # b\E $`, "a # b", "ab", "x"},
		{"NonASCIIWhitespace", "^ a  b $", "a b", "ab", "x"},
		{"TrailingComment", "^ a $ # trailing [", "a", "ab", "x"},
		{"InlineEnable", "(?x)^ a # comment\n b $", "ab", "a b", ""},
		{"InlineDisable", `^ a (?-x: # ) b $`, "a # b", "a#b", "x"},
		{"NestedScope", `^a(?x: b (?-x: # ) c ) d$`, "ab # c d", "ab # cd", ""},
		{"CombinedFlags", `^(?ix:a b)(?-ix: # )c$`, "Ab # c", "Ab#c", ""},
		{"BareToggleInsideGroup", "(?x)^ (?:a (?-x) # ) b $", "a # b", "a#b", ""},
		{"InlineDoubleX", "(?xx)^[ \t# a ]+$", "#aa", "a a", ""},
		{"DoubleXPreservesNewline", "(?xx)^[ a\n ]+$", "a\na", "a a", ""},
		{"DoubleXEscapedWhitespace", `(?xx)^[ a\ ]+$`, "a a", "a\ta", ""},
		{"DoubleXScoped", `^(?xx:[ a b ])(?x:[ # ])$`, "a ", " a", ""},
		{"DoubleXDisabled", `(?xx)^[ a b ](?-x:[ a b ])[ a b ]$`, "a b", "a  ", ""},
		{"DoubleXWithSingleX", `(?xx)(?x)^[ a ]$`, " ", "b", ""},
		{"DoubleXNegatedClass", `(?xx)^[ ^ ] a ]$`, "b", "]", ""},
		{"DoubleXPosixClass", `(?xx)^[ [:digit:] # ]+$`, "3#", "3 #", ""},
		{"LiteralToggle", `^ (?x) \Q(?-x) #\E $`, " (?-x) #", "(?-x) #", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.InsertMany(ctx, []any{
				bson.M{"case": tc.name, "input": tc.match},
				bson.M{"case": tc.name, "input": tc.miss},
			})
			require.NoError(t, err)
			regex := primitive.Regex{Pattern: tc.pattern, Options: tc.options}
			var found bson.M
			require.NoError(t, collection.FindOne(ctx, bson.M{"case": tc.name, "input": regex}).Decode(&found))
			require.Equal(t, tc.match, found["input"])
			count, err := collection.CountDocuments(ctx, bson.M{"case": tc.name, "input": bson.M{"$regex": tc.pattern, "$options": tc.options}})
			require.NoError(t, err)
			require.Equal(t, int64(1), count)

			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$match": bson.M{"case": tc.name, "input": tc.match}},
				bson.M{"$project": bson.M{"_id": 0,
					"result": bson.M{"$regexMatch": bson.M{"input": "$input", "regex": tc.pattern, "options": tc.options}},
					"first":  bson.M{"$regexFind": bson.M{"input": "$input", "regex": regex}},
					"all":    bson.M{"$regexFindAll": bson.M{"input": "$input", "regex": tc.pattern, "options": tc.options}},
				}},
			})
			require.NoError(t, err)
			var docs []bson.M
			require.NoError(t, cursor.All(ctx, &docs))
			match := bson.M{"match": tc.match, "idx": int32(0), "captures": bson.A{}}
			require.Equal(t, []bson.M{{"result": true, "first": match, "all": bson.A{match}}}, docs)
		})
	}
}

func TestRegexMalformedPatterns(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"input", "a"}})
	require.NoError(t, err)
	for _, pattern := range []string{`\o{8}`, `\N{LATIN SMALL LETTER A}`, `\N{U+D800}`, `[\N]`, `\c😀`, `(?<=a+)b`, `(?<=a{1,2})b`, `\9`} {
		t.Run(pattern, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.D{{"input", primitive.Regex{Pattern: pattern}}})
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"matches", bson.M{"$regexMatch": bson.M{"input": "$input", "regex": pattern}}}}}},
			})
			if err == nil {
				err = cursor.All(ctx, &[]bson.D{})
			}
			require.ErrorAs(t, err, &commandErr)
		})
	}
}

func TestRegexPCREMatching(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name, pattern, input, miss, options string
		matches                             bson.A
	}{
		{"quotedMode", `\Q(*UCP)\E\w`, "(*UCP)a", "(*UCP)é", "",
			bson.A{bson.M{"match": "(*UCP)a", "idx": int32(0), "captures": bson.A{}}}},
		{"asciiExternalPosix", `[[:word:]]+`, "Ka", "Kſ", "i",
			bson.A{bson.M{"match": "a", "idx": int32(1), "captures": bson.A{}}}},
		{"unicodeBoundary", `(*UCP)é\b`, "é\u0301", "é_", "",
			bson.A{bson.M{"match": "é", "idx": int32(0), "captures": bson.A{}}}},
		{"upperProperty", `\p{Lu}+`, "éÉ", "éǅ", "i",
			bson.A{bson.M{"match": "É", "idx": int32(1), "captures": bson.A{}}}},
		{"titleProperty", `(?i)[\p{Lt}]+`, "Aǅ", "aA", "",
			bson.A{bson.M{"match": "ǅ", "idx": int32(1), "captures": bson.A{}}}},
		{"asciiWordCase", `\w+`, "Ka", "Kſ", "i",
			bson.A{bson.M{"match": "a", "idx": int32(1), "captures": bson.A{}}}},
		{"asciiPosixCase", `(?i:[[:upper:]]+)`, "ſa", "Kſ", "",
			bson.A{bson.M{"match": "a", "idx": int32(1), "captures": bson.A{}}}},
		{"unicodeWord", `(*UCP)\b\w+\b`, "‿é_٢\u0301", "‿\u0301", "",
			bson.A{bson.M{"match": "é_٢", "idx": int32(1), "captures": bson.A{}}}},
		{"unicodeNonWord", `(*UCP)\W+`, "a\u0301‿", "é_٢", "",
			bson.A{bson.M{"match": "\u0301‿", "idx": int32(1), "captures": bson.A{}}}},
		{"unicodeInterior", `(*UCP)é\B_`, "é_", "é\u0301_", "",
			bson.A{bson.M{"match": "é_", "idx": int32(0), "captures": bson.A{}}}},
		{"unicodeWordProperty", `\p{Xwd}+`, "‿é", "\u0301", "",
			bson.A{bson.M{"match": "é", "idx": int32(1), "captures": bson.A{}}}},
		{"unicodeWordClass", `(*UCP)[[:word:]]+`, "‿é", "\u0301", "",
			bson.A{bson.M{"match": "é", "idx": int32(1), "captures": bson.A{}}}},
		{"unicodeComplementClass", `(*UCP)[\W]+`, "a‿_", "é_٢", "",
			bson.A{bson.M{"match": "‿", "idx": int32(1), "captures": bson.A{}}}},
		{"extendedVerticalTab", "a\vb", "ab", "a\vb", "x",
			bson.A{bson.M{"match": "ab", "idx": int32(0), "captures": bson.A{}}}},
		{"asciiSpace", `\s+`, "é\v\t", "\u00a0", "",
			bson.A{bson.M{"match": "\v\t", "idx": int32(1), "captures": bson.A{}}}},
		{"asciiNonSpaceClass", `[\S]+`, "\v\u00a0", "\v", "",
			bson.A{bson.M{"match": "\u00a0", "idx": int32(1), "captures": bson.A{}}}},
		{"scriptExtensions", `\p{Katakana}+`, "🙂カー", "あ", "",
			bson.A{bson.M{"match": "カー", "idx": int32(1), "captures": bson.A{}}}},
		{"negativeScript", `\P{Hiragana}+`, "ーZ", "あー", "",
			bson.A{bson.M{"match": "Z", "idx": int32(1), "captures": bson.A{}}}},
		{"tenthCapture", `(a)(b)(c)(d)(e)(f)(g)(h)(i)(j)\10`, "abcdefghijj", "abcdefghij\b", "",
			bson.A{bson.M{"match": "abcdefghijj", "idx": int32(0), "captures": bson.A{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"}}}},
		{"octalWithoutCapture", `\10`, "\b", "8", "",
			bson.A{bson.M{"match": "\b", "idx": int32(0), "captures": bson.A{}}}},
		{"lookaround", `(?<=é)(a)(?=b)`, "éab ab", "éac ab", "u",
			bson.A{bson.M{"match": "a", "idx": int32(1), "captures": bson.A{"a"}}}},
		{"negativeLookaround", `(?<!x)ab(?!z)`, "xab ab abz", "xab abz", "",
			bson.A{bson.M{"match": "ab", "idx": int32(4), "captures": bson.A{}}}},
		{"numbered", `^([a-z]+)-\1\z`, "Ab-aB", "Ab-bA", "i",
			bson.A{bson.M{"match": "Ab-aB", "idx": int32(0), "captures": bson.A{"Ab"}}}},
		{"mixedCaptureOrder", `(?<head>é)(a)\1\2`, "🙂éaéa", "🙂éaaé", "",
			bson.A{bson.M{"match": "éaéa", "idx": int32(1), "captures": bson.A{"é", "a"}}}},
		{"namedAlternatives", `(?:(?<a>a)\k<a>|(?<b>b)\k<b>)`, "aa bb", "ab ba", "",
			bson.A{
				bson.M{"match": "aa", "idx": int32(0), "captures": bson.A{"a", nil}},
				bson.M{"match": "bb", "idx": int32(3), "captures": bson.A{nil, "b"}},
			}},
		{"dollarBeforeFinalNewline", `^a$`, "a\n", "a\nb", "",
			bson.A{bson.M{"match": "a", "idx": int32(0), "captures": bson.A{}}}},
		{"strictEnd", `^a\z`, "a", "a\n", "",
			bson.A{bson.M{"match": "a", "idx": int32(0), "captures": bson.A{}}}},
		{"multilineStart", `(?m:^)$`, "a\n\n", "a\n", "",
			bson.A{bson.M{"match": "", "idx": int32(2), "captures": bson.A{}}}},
		{"zeroWidth", `(?=a)`, "a😀a", "b😀b", "",
			bson.A{
				bson.M{"match": "", "idx": int32(0), "captures": bson.A{}},
				bson.M{"match": "", "idx": int32(2), "captures": bson.A{}},
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.InsertMany(ctx, []any{
				bson.D{{"case", tc.name}, {"input", tc.input}},
				bson.D{{"case", tc.name}, {"input", tc.miss}},
			})
			require.NoError(t, err)
			regex := primitive.Regex{Pattern: tc.pattern, Options: tc.options}
			filter := bson.D{{"case", tc.name}, {"input", regex}}
			count, err := collection.CountDocuments(ctx, filter)
			require.NoError(t, err)
			require.EqualValues(t, 1, count)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$match", bson.D{{"case", tc.name}}}},
				bson.D{{"$project", bson.D{{"_id", false}, {"input", true},
					{"matched", bson.M{"$regexMatch": bson.M{"input": "$input", "regex": regex}}},
					{"first", bson.M{"$regexFind": bson.M{"input": "$input", "regex": regex}}},
					{"all", bson.M{"$regexFindAll": bson.M{"input": "$input", "regex": regex}}},
				}}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.ElementsMatch(t, []bson.M{
				{"input": tc.input, "matched": true, "first": tc.matches[0], "all": tc.matches},
				{"input": tc.miss, "matched": false, "first": nil, "all": bson.A{}},
			}, rows)
		})
	}
	t.Run("BSONRegexEquality", func(t *testing.T) {
		input := primitive.Regex{Pattern: `(?<=a)b`}
		_, err := collection.InsertMany(ctx, []any{
			bson.D{{"case", "literal"}, {"input", input}},
			bson.D{{"case", "literal"}, {"input", primitive.Regex{Pattern: `(?<=A)b`, Options: "i"}}},
		})
		require.NoError(t, err)
		count, err := collection.CountDocuments(ctx, bson.D{{"case", "literal"}, {"input", input}})
		require.NoError(t, err)
		require.EqualValues(t, 1, count)
	})

}

func TestRegexNoAutoCapture(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"input", "abcd"}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, pattern string
		captures      bson.A
	}{
		{"scoped", `(?n)^(a)(?<named>b)(?-n:(c))(d)$`, bson.A{"b", "c"}},
		{"reset", `(?n)^(a)(?^:(b))(c)(d)$`, bson.A{"b"}},
		{"restore", `^(?n:(a)(?P<named>b))(c)(d)$`, bson.A{"b", "c", "d"}},
		{"extended", `(?nx)^ (a) (?-n:(b)) (c) (d) $`, bson.A{"b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			regex := primitive.Regex{Pattern: tc.pattern}
			count, err := collection.CountDocuments(ctx, bson.D{{"input", regex}})
			require.NoError(t, err)
			require.EqualValues(t, 1, count)
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$project", bson.D{{"_id", false},
					{"first", bson.M{"$regexFind": bson.M{"input": "$input", "regex": regex}}},
					{"all", bson.M{"$regexFindAll": bson.M{"input": "$input", "regex": regex}}},
				}}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			match := bson.M{"match": "abcd", "idx": int32(0), "captures": tc.captures}
			require.Equal(t, []bson.M{{"first": match, "all": bson.A{match}}}, rows)
		})
	}
}

func TestRegexFindAllZeroWidth(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		input   string
		pattern string
		want    bson.A
	}{
		{"Adjacent", "a😀a", `(a*)`, bson.A{
			bson.M{"match": "a", "idx": int32(0), "captures": bson.A{"a"}},
			bson.M{"match": "", "idx": int32(1), "captures": bson.A{""}},
			bson.M{"match": "a", "idx": int32(2), "captures": bson.A{"a"}},
		}},
		{"AdjacentWithBoundary", "ab😀cd", `[a-z]+|(\b)`, bson.A{
			bson.M{"match": "ab", "idx": int32(0), "captures": bson.A{nil}},
			bson.M{"match": "", "idx": int32(2), "captures": bson.A{""}},
			bson.M{"match": "cd", "idx": int32(3), "captures": bson.A{nil}},
		}},
		{"MultilineAnchor", "a\n😀", "a\n|(?m:^)", bson.A{
			bson.M{"match": "a\n", "idx": int32(0), "captures": bson.A{}},
			bson.M{"match": "", "idx": int32(2), "captures": bson.A{}},
		}},
		{"OnlyAdjacent", "a😀", `a|\b`, bson.A{
			bson.M{"match": "a", "idx": int32(0), "captures": bson.A{}},
			bson.M{"match": "", "idx": int32(1), "captures": bson.A{}},
		}},
		{"TerminalAfterGap", "ab", `a|$`, bson.A{
			bson.M{"match": "a", "idx": int32(0), "captures": bson.A{}},
			bson.M{"match": "", "idx": int32(2), "captures": bson.A{}},
		}},
		{"EmptyLiteralPattern", "é😀", "", bson.A{
			bson.M{"match": "", "idx": int32(0), "captures": bson.A{}},
			bson.M{"match": "", "idx": int32(1), "captures": bson.A{}},
		}},
		{"EmptyInput", "", "^$", bson.A{
			bson.M{"match": "", "idx": int32(0), "captures": bson.A{}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "matches": bson.M{
					"$regexFindAll": bson.M{"input": tc.input, "regex": tc.pattern},
				}}},
			})
			require.NoError(t, err)
			var docs []bson.M
			require.NoError(t, cursor.All(ctx, &docs))
			require.Equal(t, []bson.M{{"matches": tc.want}}, docs)
		})
	}
}

// TestAggregateRegexValidationOrder checks syntax, folding and pattern
// compilation when no documents reach the expression.
func TestAggregateRegexValidationOrder(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	invalid := bson.D{{"$divide", bson.A{1}}}
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	power := bson.D{{"$pow", bson.A{0, -1}}}
	for _, op := range []string{"$regexMatch", "$regexFind", "$regexFindAll"} {
		for _, stage := range []string{"$project", "$set"} {
			for _, tc := range []struct {
				name string
				spec any
				code int32
			}{
				{"Array", bson.A{bson.D{{"input", "a"}, {"regex", "a"}}}, 51103},
				{"SyntaxBeforeUnknown", bson.D{{"regex", invalid}, {"other", 1}}, 16020},
				{"UnknownBeforeSyntax", bson.D{{"other", 1}, {"regex", invalid}}, 31024},
				{"OptionsBeforeMissingInput", bson.D{{"options", invalid}}, 16020},
				{"MissingRegexBeforeFolding", bson.D{{"input", divide}}, 31023},
				{"InputBeforeRegex", bson.D{{"regex", power}, {"input", divide}}, 2},
				{"RegexBeforeOptions", bson.D{{"options", power}, {"regex", divide}, {"input", "x"}}, 2},
				{"OptionsBeforeCompilation", bson.D{{"input", "x"}, {"regex", "["}, {"options", divide}}, 2},
				{"NullInputInvalidRegex", bson.D{{"input", nil}, {"regex", "["}}, 51111},
				{"DynamicOptions", bson.D{{"input", "x"}, {"regex", "["}, {"options", "$flags"}}, 0},
				{"InputTypeDeferred", bson.D{{"input", 1}, {"regex", "x"}}, 0},
			} {
				t.Run(op+"/"+stage+"/"+tc.name, func(t *testing.T) {
					cursor, err := c.Aggregate(ctx, bson.A{bson.D{{"$match", bson.D{{"_id", 0}}}}, bson.D{{stage, bson.D{{"result", bson.D{{op, tc.spec}}}}}}})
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

// TestAggregateRegexRuntimeOrder compares dynamic operand failures with
// MongoDB 8.0.40. Field references keep the operands out of constant folding.
func TestAggregateRegexRuntimeOrder(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"x", 0}, {"bad", "["}})
	require.NoError(t, err)
	divide := bson.D{{"$divide", bson.A{1, "$x"}}}
	size := bson.D{{"$size", "$x"}}
	for _, op := range []string{"$regexMatch", "$regexFind", "$regexFindAll"} {
		for _, tc := range []struct {
			name                    string
			input, pattern, options any
			code                    int32
		}{
			{"InputBeforePattern", size, divide, "", 17124},
			{"PatternBeforeOptions", "$x", divide, size, 2},
			{"OptionsBeforeTypes", "$x", "$x", size, 17124},
			{"OptionsBeforePatternType", "text", "$x", divide, 2},
			{"InputTypeBeforeCompilation", "$x", "$bad", "", 51104},
			{"InputTypeBeforePatternType", "$x", "$x", "$x", 51104},
			{"PatternTypeBeforeOptionsType", "text", "$x", "$x", 51105},
			{"NullInputStillCompiles", nil, "$bad", "", 51111},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) {
				spec := bson.D{{"options", tc.options}, {"regex", tc.pattern}, {"input", tc.input}}
				cursor, err := c.Aggregate(ctx, bson.A{bson.D{{"$project", bson.D{{"v", bson.D{{op, spec}}}}}}})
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
}
