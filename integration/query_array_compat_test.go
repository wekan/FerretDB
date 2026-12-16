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

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestQueryArrayCompatSize(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"float64": {
			filter: bson.D{{"v", bson.D{{"$size", float64(2)}}}},
		},
		"int32": {
			filter: bson.D{{"v", bson.D{{"$size", int32(2)}}}},
		},
		"int64": {
			filter: bson.D{{"v", bson.D{{"$size", int64(2)}}}},
		},
		"Infinity": {
			filter:     bson.D{{"v", bson.D{{"$size", math.Inf(+1)}}}},
			resultType: emptyResult,
		},
		"InvalidUse": {
			filter:     bson.D{{"$size", 2}},
			resultType: emptyResult,
		},
		"InvalidType": {
			filter:     bson.D{{"v", bson.D{{"$size", bson.D{{"$gt", 1}}}}}},
			resultType: emptyResult,
		},
		"Negative": {
			filter:     bson.D{{"v", bson.D{{"$size", -1}}}},
			resultType: emptyResult,
		},
		"NotFound": {
			filter:     bson.D{{"v", bson.D{{"$size", 4}}}},
			resultType: emptyResult,
		},
		"NotWhole": {
			filter:     bson.D{{"v", bson.D{{"$size", 2.1}}}},
			resultType: emptyResult,
		},
		"Zero": {
			filter: bson.D{{"v", bson.D{{"$size", 0}}}},
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryArrayCompatDotNotation(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"PositionIndexGreaterThanArrayLength": {
			filter:     bson.D{{"v.5", bson.D{{"$type", "double"}}}},
			resultType: emptyResult,
		},
		"PositionIndexAtTheEndOfArray": {
			filter: bson.D{{"v.1", bson.D{{"$type", "string"}}}},
		},
		"PositionTypeNull": {
			filter: bson.D{{"v.0", bson.D{{"$type", "null"}}}},
		},
		"PositionRegex": {
			filter: bson.D{{"v.1", primitive.Regex{Pattern: "foo"}}},
		},
		"NoSuchFieldPosition": {
			filter:     bson.D{{"v.some.0", bson.A{42}}},
			resultType: emptyResult,
		},
		"Field": {
			filter: bson.D{{"v.array", int32(42)}},
		},
		"FieldPosition": {
			filter: bson.D{{"v.array.0", int32(42)}},
		},
		"FieldPositionQuery": {
			filter: bson.D{{"v.array.0", bson.D{{"$gte", int32(42)}}}},
		},
		"FieldPositionQueryNonArray": {
			filter:     bson.D{{"v.document.0", bson.D{{"$lt", int32(42)}}}},
			resultType: emptyResult,
		},
		"DocumentDotNotationArrayDocument": {
			filter: bson.D{{"v.0.foo.0.bar", "hello"}},
		},
		"DocumentDotNotationArrayDocumentNoIndexNin": {
			filter: bson.D{
				{"v.foo.bar", bson.D{{"$nin", bson.A{"baz"}}}},
			},
		},
		"DocumentDotNotationArrayDocumentNoIndex": {
			filter: bson.D{{"v.foo.bar", "hello"}},
		},
		"FieldArrayIndex": {
			filter: bson.D{{"v.foo[0]", int32(42)}},
		},
		"FieldArrayAsterix": {
			filter: bson.D{{"v.foo[*]", int32(42)}},
		},
		"FieldAsterix": {
			filter: bson.D{{"v.*", int32(42)}},
		},
		"FieldAt": {
			filter: bson.D{{"v.@", int32(42)}},
		},
		"FieldComma": {
			filter: bson.D{{"v.f,oo", int32(42)}},
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryArrayCompatElemMatch(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"DoubleTarget": {
			filter: bson.D{
				{"_id", "double"},
				{"v", bson.D{{"$elemMatch", bson.D{{"$gt", int32(0)}}}}},
			},
			resultType:     emptyResult,
			resultPushdown: pgPushdown,
		},
		"GtZero": {
			filter: bson.D{{"v", bson.D{{"$elemMatch", bson.D{{"$gt", int32(0)}}}}}},
		},
		"GtZeroWithTypeArray": {
			filter: bson.D{
				{"v", bson.D{
					{"$elemMatch", bson.D{
						{"$gt", int32(0)},
					}},
					{"$type", "array"},
				}},
			},
		},
		"GtZeroWithTypeString": {
			// A document like {"v":[42, "foo"]} matches this filter (there is an elem >0 and an elem of type string)
			filter: bson.D{
				{"v", bson.D{
					{"$elemMatch", bson.D{
						{"$gt", int32(0)},
					}},
					{"$type", "string"},
				}},
			},
		},
		"GtLt": {
			filter: bson.D{
				{"v", bson.D{
					{"$elemMatch", bson.D{
						{"$gt", int32(0)},
						{"$lt", int32(43)},
					}},
				}},
			},
		},
		"UnexpectedFilterString": {
			filter:     bson.D{{"v", bson.D{{"$elemMatch", "foo"}}}},
			resultType: emptyResult,
		},
		"WhereInsideElemMatch": {
			filter:     bson.D{{"v", bson.D{{"$elemMatch", bson.D{{"$where", "123"}}}}}},
			resultType: emptyResult,
		},
		"TextInsideElemMatch": {
			filter:     bson.D{{"v", bson.D{{"$elemMatch", bson.D{{"$text", "123"}}}}}},
			resultType: emptyResult,
		},
		"GtField": {
			filter: bson.D{{"v", bson.D{
				{
					"$elemMatch",
					bson.D{
						{"$gt", int32(0)},
						{"foo", int32(42)},
					},
				},
			}}},
			resultType: emptyResult,
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryArrayCompatEquality(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"One": {
			filter: bson.D{{"v", bson.A{int32(42)}}},
		},
		"Two": {
			filter:     bson.D{{"v", bson.A{42, "foo"}}},
			resultType: emptyResult,
		},
		"Three": {
			filter: bson.D{{"v", bson.A{int32(42), "foo", nil}}},
		},
		"Three-reverse": {
			filter: bson.D{{"v", bson.A{nil, "foo", int32(42)}}},
		},
		"Empty": {
			filter: bson.D{{"v", bson.A{}}},
		},
		"Null": {
			filter: bson.D{{"v", bson.A{nil}}},
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryArrayCompatAll(t *testing.T) {
	t.Parallel()

	testCases := map[string]queryCompatTestCase{
		"String": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{"foo"}}}}},
		},
		"StringRepeated": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{"foo", "foo", "foo"}}}}},
		},
		"StringEmpty": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{""}}}}},
		},
		"Whole": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{int32(42)}}}}},
		},
		"WholeNotFound": {
			filter:     bson.D{{"v", bson.D{{"$all", bson.A{int32(46)}}}}},
			resultType: emptyResult,
		},
		"Zero": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{0}}}}},
		},
		"Double": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{42.13}}}}},
		},
		"DoubleMax": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{math.MaxFloat64}}}}},
		},
		"DoubleMin": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{math.SmallestNonzeroFloat64}}}}},
		},
		"MultiAll": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{"foo", 42}}}}},
		},
		"MultiAllWithNil": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{"foo", nil}}}}},
		},
		"Empty": {
			filter:     bson.D{{"v", bson.D{{"$all", bson.A{}}}}},
			resultType: emptyResult,
		},
		"NotFound": {
			filter:     bson.D{{"v", bson.D{{"$all", bson.A{"hello"}}}}},
			resultType: emptyResult,
		},
		"WholeInTheMiddle": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{int32(43)}}}}},
		},
		"WholeTwoRepeated": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{int32(42), int32(43), int32(43), int32(42)}}}}},
		},
		"Nil": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{nil}}}}},
		},
		"NilRepeated": {
			filter: bson.D{{"v", bson.D{{"$all", bson.A{nil, nil, nil}}}}},
		},
	}

	testQueryCompat(t, testCases)
}

func TestQueryAllRegex(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	caseInsensitive := primitive.Regex{Pattern: "^ALPHA$", Options: "i"}
	beta := primitive.Regex{Pattern: "^beta$"}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "scalar", "value": "alpha"},
		bson.M{"_id": "array", "value": bson.A{"alpha", "beta"}},
		bson.M{"_id": "nested", "value": bson.A{bson.A{"alpha"}}},
		bson.M{"_id": "regex", "value": caseInsensitive},
		bson.M{"_id": "regexArray", "value": bson.A{caseInsensitive, "beta"}},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		all  bson.A
		ids  []string
	}{
		{"Single", bson.A{caseInsensitive}, []string{"scalar", "array", "regex", "regexArray"}},
		{"Multiple", bson.A{caseInsensitive, beta}, []string{"array", "regexArray"}},
		{"Mixed", bson.A{caseInsensitive, "beta"}, []string{"array", "regexArray"}},
		{"Unmatched", bson.A{caseInsensitive, "missing"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{"value", bson.D{{"$all", tc.all}}}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestQueryElemMatchElementBinding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "split", "values": bson.A{1, 9}, "rows": bson.A{bson.M{"active": true, "score": 1}, bson.M{"active": false, "score": 9}}},
		bson.M{"_id": "same", "values": bson.A{5}, "rows": bson.A{bson.M{"active": true, "score": 5}}},
		bson.M{"_id": "empty", "values": bson.A{}, "rows": bson.A{}},
		bson.M{"_id": "scalar", "values": 5, "rows": bson.M{"active": true, "score": 5}},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, field string
		criteria    bson.D
		ids         []string
	}{
		{"SameScalar", "values", bson.D{{"$gte", 3}, {"$lte", 6}}, []string{"same"}},
		{"ScalarNe", "values", bson.D{{"$ne", 5}}, []string{"split"}},
		{"ScalarNot", "values", bson.D{{"$not", bson.M{"$gte": 5}}}, []string{"split"}},
		{"ScalarNin", "values", bson.D{{"$nin", bson.A{1, 5}}}, []string{"split"}},
		{"DocumentAnd", "rows", bson.D{{"$and", bson.A{bson.M{"active": true}, bson.M{"score": bson.M{"$gte": 3}}}}}, []string{"same"}},
		{"DocumentOr", "rows", bson.D{{"$or", bson.A{bson.M{"score": 1}, bson.M{"score": 5}}}}, []string{"same", "split"}},
		{"DocumentNor", "rows", bson.D{{"$nor", bson.A{bson.M{"score": 1}, bson.M{"active": false}}}}, []string{"same"}},
		{"EmptyDocument", "rows", bson.D{}, []string{"same", "split"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := collection.Find(ctx, bson.M{tc.field: bson.M{"$elemMatch": tc.criteria}})
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cur.All(ctx, &rows))
			ids := make([]string, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestQueryElemMatchProjectionBinding(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", 1}, {"values", bson.A{1, 5, 9}}, {"detail", bson.D{{"values", bson.A{1, 5, 9}}}},
		{"rows", bson.A{bson.D{{"a", 1}}, bson.D{{"b", 2}}, bson.D{{"a", 3}}}}, {"label", "first"},
	})
	require.NoError(t, err)
	project := func(field string, condition bson.M) bson.E {
		return bson.E{Key: field, Value: bson.M{"$elemMatch": condition}}
	}
	values := bson.E{Key: "values", Value: bson.A{int32(5)}}
	rows := bson.E{Key: "rows", Value: bson.A{bson.D{{"b", int32(2)}}}}
	for _, tc := range []struct {
		name               string
		projection, fields bson.D
	}{
		{"Scalar", bson.D{project("values", bson.M{"$gt": 3})}, bson.D{values}},
		{"Negation", bson.D{project("values", bson.M{"$ne": 1})}, bson.D{values}},
		{"Bounded", bson.D{project("values", bson.M{"$gte": 4, "$lte": 6})}, bson.D{values}},
		{"NoSingleMatch", bson.D{project("values", bson.M{"$gte": 8, "$lte": 2})}, nil},
		{"DocumentOr", bson.D{project("rows", bson.M{"$or": bson.A{bson.M{"b": 2}, bson.M{"a": 3}}})}, bson.D{rows}},
		{"FieldOrder", bson.D{project("values", bson.M{"$gt": 3}), {"label", 1}, project("rows", bson.M{"b": 2})},
			bson.D{{"label", "first"}, values, rows}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.D
			require.NoError(t, collection.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(tc.projection)).Decode(&got))
			require.Equal(t, append(bson.D{{"_id", int32(1)}}, tc.fields...), got)
		})
	}
	var got bson.D
	err = collection.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(bson.D{
		project("detail.values", bson.M{"$gt": 3}),
	})).Decode(&got)
	var serverErr mongo.ServerError
	require.ErrorAs(t, err, &serverErr)
	require.True(t, serverErr.HasErrorCode(31275), "%v", err)
}

func TestQueryPositionalProjectionLogicalMatch(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	rows := []bson.D{
		{{"a", int32(1)}, {"b", int32(0)}}, {{"a", int32(0)}, {"b", int32(1)}}, {{"a", int32(1)}, {"b", int32(1)}},
	}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"active", true}, {"rows", bson.A{rows[0], rows[1], rows[2]}},
		{"other", bson.A{10, 20, 30}}, {"short", bson.A{10}}})
	require.NoError(t, err)
	a, b := bson.D{{"rows.a", 1}}, bson.D{{"rows.b", 1}}
	for _, tc := range []struct {
		name, field string
		filter      bson.D
		index, code int
	}{
		{"And", "rows", bson.D{{"$and", bson.A{a, b}}}, 1, 0},
		{"ElemMatch", "rows", bson.D{{"rows", bson.M{"$elemMatch": bson.M{"a": 1, "b": 1}}}}, 2, 0},
		{"Or", "rows", bson.D{{"$or", bson.A{b, bson.D{{"rows.b", 0}}}}}, 0, 0},
		{"Scalar", "rows", bson.D{{"active", true}}, -1, 51246},
		{"CrossArray", "rows", bson.D{{"other", 20}}, 1, 0},
		{"CrossArrayOutOfBounds", "short", bson.D{{"other", 20}}, -1, 51247},
		{"BothArrays", "rows", bson.D{{"other", 20}, {"rows.a", 1}}, 0, 0},
		{"Negated", "rows", bson.D{{"rows.a", bson.M{"$ne": 99}}}, -1, 51246},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.D
			err := collection.FindOne(ctx, tc.filter, options.FindOne().SetProjection(bson.M{tc.field + ".$": 1})).Decode(&got)
			if tc.code != 0 {
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(tc.code), "%v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, bson.D{{"_id", int32(1)}, {"rows", bson.A{rows[tc.index]}}}, got)
		})
	}
}

func TestQueryAllElemMatch(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "split", "rows": bson.A{bson.M{"score": 1}, bson.M{"score": 9}}, "numbers": bson.A{1, 9}},
		bson.M{"_id": "low", "rows": bson.A{bson.M{"score": 1}}, "numbers": bson.A{1}},
		bson.M{"_id": "scalar", "rows": bson.M{"score": 1}, "numbers": 1},
		bson.M{"_id": "dotted", "nested": bson.A{
			bson.M{"rows": bson.A{bson.M{"score": 1}}},
			bson.M{"rows": bson.A{bson.M{"score": 9}}},
		}},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)
	elem := func(value any) bson.D { return bson.D{{"$elemMatch", value}} }
	documents := bson.A{elem(bson.D{{"score", bson.D{{"$lt", 3}}}}), elem(bson.D{{"score", bson.D{{"$gt", 7}}}})}
	scalars := bson.A{elem(bson.D{{"$lt", 3}}), elem(bson.D{{"$gt", 7}})}
	for _, tc := range []struct {
		field string
		all   bson.A
		id    string
	}{
		{"rows", documents, "split"},
		{"nested.rows", documents, "dotted"},
		{"numbers", scalars, "split"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			filter := bson.D{{tc.field, bson.D{{"$all", tc.all}}}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, tc.id, rows[0].ID)
		})
	}

	empty := collection.Database().Collection(collection.Name() + "_empty")
	for _, tc := range []struct {
		name, message string
		all           bson.A
	}{
		{"MixedElemMatchFirst", "$all/$elemMatch has to be consistent", bson.A{elem(bson.D{}), 1}},
		{"MixedLiteralFirst", "no $ expressions in $all", bson.A{1, elem(bson.D{})}},
		{"BadElemMatch", "$elemMatch needs an Object", bson.A{elem(1)}},
		{"OtherFieldOperator", "no $ expressions in $all", bson.A{bson.D{{"$gt", 1}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := empty.FindOne(ctx, bson.D{{"rows", bson.D{{"$all", tc.all}}}}).Err()
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, int32(2), commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}
}

func TestQueryAllDottedBranches(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "split", "a": bson.A{bson.M{"v": "alpha"}, bson.M{"v": "beta"}}},
		bson.M{"_id": "missing", "a": bson.A{bson.M{"v": "alpha"}, bson.M{}}},
		bson.M{"_id": "nested", "a": bson.A{bson.A{"alpha", "beta"}}},
		bson.M{"_id": "scalar", "a": bson.A{"alpha"}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, path string
		predicates bson.D
		ids        []string
	}{
		{"SeparateBranches", "a.v", bson.D{{"$all", bson.A{"alpha", primitive.Regex{Pattern: "^beta$"}}}}, []string{"split"}},
		{"MissingBranch", "a.v", bson.D{{"$all", bson.A{"alpha", nil}}}, []string{"missing"}},
		{"PositionalScalar", "a.0", bson.D{{"$all", bson.A{"alpha"}}}, []string{"scalar"}},
		{"PositionalRegex", "a.0", bson.D{{"$all", bson.A{primitive.Regex{Pattern: "^alpha$"}}}}, []string{"scalar"}},
		{"PositionalWholeArray", "a.0", bson.D{{"$all", bson.A{bson.A{"alpha", "beta"}}}}, []string{"nested"}},
		{"NegatedPositionalScalar", "a.0", bson.D{{"$not", bson.D{{"$all", bson.A{"alpha"}}}}}, []string{"split", "missing", "nested"}},
		{"SiblingNegation", "a.v", bson.D{{"$all", bson.A{"alpha"}}, {"$ne", "beta"}}, []string{"missing"}},
		{"Empty", "a.v", bson.D{{"$all", bson.A{}}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{tc.path, tc.predicates}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestQueryElemMatchDottedPositions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "slot", "a": bson.A{bson.A{1, 9}}},
		bson.M{"_id": "document", "a": bson.A{"scalar", bson.M{"0": bson.A{1, 9}}}},
		bson.M{"_id": "split", "a": bson.A{bson.A{1}, bson.M{"0": bson.A{9}}}},
		bson.M{"_id": "scalar", "a": bson.A{1, 9}},
	})
	require.NoError(t, err)

	empty := collection.Database().Collection(collection.Name() + "_empty")
	err = empty.FindOne(ctx, bson.D{{"a.0", bson.D{{"$elemMatch", 1}}}}).Err()
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 2, commandErr.Code)
	require.Contains(t, commandErr.Message, "$elemMatch needs an Object")

	low := bson.D{{"$lt", 3}}
	high := bson.D{{"$gt", 7}}
	elem := func(operand bson.D) bson.D { return bson.D{{"$elemMatch", operand}} }
	for _, tc := range []struct {
		name      string
		predicate bson.D
		ids       []string
	}{
		{"Low", elem(low), []string{"slot", "document", "split"}},
		{"High", elem(high), []string{"slot", "document", "split"}},
		{"All", bson.D{{"$all", bson.A{elem(low), elem(high)}}}, []string{"slot", "document", "split"}},
		{"Negation", bson.D{{"$not", elem(high)}}, []string{"scalar"}},
		{"WithEquality", bson.D{{"$elemMatch", low}, {"$eq", bson.A{1, 9}}}, []string{"slot", "document"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Find(ctx, bson.D{{"a.0", tc.predicate}})
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestQuerySizeModBitsDottedPositions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "slot-array", "a": bson.A{bson.A{9}}},
		bson.M{"_id": "slot-scalar", "a": bson.A{9}},
		bson.M{"_id": "document-array", "a": bson.A{"other", bson.M{"0": bson.A{9}}}},
		bson.M{"_id": "document-scalar", "a": bson.A{"other", bson.M{"0": 9}}},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)
	err = collection.FindOne(ctx, bson.D{{"a.9", bson.D{{"$size", "bad"}}}}).Err()
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 2, commandErr.Code)

	for _, tc := range []struct {
		name      string
		predicate bson.D
		ids       []string
	}{
		{"Size", bson.D{{"$size", 1}}, []string{"slot-array", "document-array"}},
		{"Mod", bson.D{{"$mod", bson.A{2, 1}}}, []string{"slot-scalar", "document-array", "document-scalar"}},
		{"Bits", bson.D{{"$bitsAllSet", 1}}, []string{"slot-scalar", "document-array", "document-scalar"}},
		{"SizeAndMod", bson.D{{"$size", 1}, {"$mod", bson.A{2, 1}}}, []string{"document-array"}},
		{"NegatedMod", bson.D{{"$not", bson.D{{"$mod", bson.A{2, 1}}}}}, []string{"slot-array", "missing"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Find(ctx, bson.D{{"a.0", tc.predicate}})
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestQueryTypeDottedPositions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "slot-array", "a": bson.A{bson.A{9, nil}}},
		bson.M{"_id": "slot-scalar", "a": bson.A{9}},
		bson.M{"_id": "slot-null", "a": bson.A{nil}},
		bson.M{"_id": "document-array", "a": bson.A{"other", bson.M{"0": bson.A{9, nil}}}},
		bson.M{"_id": "document-scalar", "a": bson.A{"other", bson.M{"0": 9}}},
		bson.M{"_id": "missing"},
		bson.M{"_id": "mixed", "a": bson.A{bson.M{"v": "present"}, bson.M{}}},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, path string
		predicate  bson.D
		ids        []string
	}{
		{"Array", "a.0", bson.D{{"$type", "array"}}, []string{"slot-array", "document-array"}},
		{"Number", "a.0", bson.D{{"$type", bson.A{"int", "long"}}}, []string{"slot-scalar", "document-array", "document-scalar"}},
		{"Null", "a.0", bson.D{{"$type", bson.A{"null"}}}, []string{"slot-null", "document-array"}},
		{"NumericNull", "a.0", bson.D{{"$type", 10}}, []string{"slot-null", "document-array"}},
		{"NegatedNumber", "a.0", bson.D{{"$not", bson.D{{"$type", "number"}}}}, []string{"slot-array", "slot-null", "missing", "mixed"}},
		{"NullOrMissingSibling", "a.v", bson.D{{"$type", "string"}, {"$eq", nil}}, []string{"mixed"}},
		{"NoDottedNull", "a.v", bson.D{{"$type", 10}}, nil},
		{"NoTopLevelNull", "absent", bson.D{{"$type", 10}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Find(ctx, bson.D{{tc.path, tc.predicate}})
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}

func TestQueryMembershipOperandValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	empty := collection.Database().Collection(collection.Name() + "_empty")
	_, err := collection.InsertOne(ctx, bson.M{"v": "actual"})
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		operand any
		code    int32
	}{
		{"NonArray", int32(7), 2},
		{"Null", nil, 2},
		{"InvalidRegex", bson.A{primitive.Regex{Pattern: "("}}, 51091},
		{"InvalidRegexAfterNonMatch", bson.A{"other", primitive.Regex{Pattern: "("}}, 51091},
		{"InvalidRegexAfterMatch", bson.A{"actual", primitive.Regex{Pattern: "("}}, 51091},
	} {
		for _, operator := range []string{"$all", "$in", "$nin"} {
			t.Run(operator+"/"+tc.name, func(t *testing.T) {
				filter := bson.D{{"v", bson.D{{operator, tc.operand}}}}
				for _, coll := range []*mongo.Collection{empty, collection} {
					err := coll.FindOne(ctx, filter).Err()
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
				}
				_, err := empty.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}})
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	}
}

func TestQueryMembershipDocumentOperands(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	ref := bson.D{{"$ref", "items"}, {"$id", 1}, {"$db", "example"}}
	literal := bson.D{{"name", "literal"}, {"$gt", 1}}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "ref", "v": ref},
		bson.M{"_id": "other", "v": "actual"},
	})
	require.NoError(t, err)
	pipeline := bson.A{
		bson.D{{"$documents", bson.D{{"$literal", bson.A{bson.D{{"v", literal}}}}}}},
		bson.D{{"$match", bson.D{{"v", bson.D{{"$in", bson.A{literal}}}}}}},
	}
	literalCursor, err := collection.Database().Aggregate(ctx, pipeline)
	require.NoError(t, err)
	var literalRows []bson.D
	require.NoError(t, literalCursor.All(ctx, &literalRows))
	require.Len(t, literalRows, 1)

	for _, tc := range []struct {
		operator string
		ids      []string
	}{
		{"$in", []string{"ref"}},
		{"$nin", []string{"other"}},
	} {
		t.Run(tc.operator, func(t *testing.T) {
			filter := bson.D{{"v", bson.D{{tc.operator, bson.A{ref}}}}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)

			invalid := bson.D{{"v", bson.D{{tc.operator, bson.A{"actual", bson.D{{"$gt", 1}}}}}}}
			empty := collection.Database().Collection(collection.Name() + "_empty")
			for _, coll := range []*mongo.Collection{collection, empty} {
				err := coll.FindOne(ctx, invalid).Err()
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.EqualValues(t, 2, commandErr.Code)
				require.Contains(t, commandErr.Message, "cannot nest $ under $in")
			}
		})
	}
}

func TestQueryDBRefEquality(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	ref := bson.D{{"$ref", "items"}, {"$id", 1}}
	otherRef := bson.D{{"$ref", "items"}, {"$id", 2}}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "scalar", "v": ref},
		bson.M{"_id": "array", "v": bson.A{otherRef, ref}},
		bson.M{"_id": "dotted", "a": bson.A{bson.M{"v": otherRef}, bson.M{"v": ref}}},
		bson.M{"_id": "other", "v": otherRef},
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, path string
		operand    any
		ids        []string
	}{
		{"Direct", "v", ref, []string{"scalar", "array"}},
		{"Dotted", "a.v", ref, []string{"dotted"}},
		{"Explicit", "v", bson.D{{"$eq", ref}}, []string{"scalar", "array"}},
		{"FieldOrder", "v", bson.D{{"$id", 1}, {"$ref", "items"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{tc.path, tc.operand}}
			cursor, err := collection.Find(ctx, filter)
			require.NoError(t, err)
			var rows []struct {
				ID string `bson:"_id"`
			}
			require.NoError(t, cursor.All(ctx, &rows))
			var ids []string
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)

			cursor, err = collection.Aggregate(ctx, bson.A{bson.D{{"$match", filter}}})
			require.NoError(t, err)
			rows = nil
			require.NoError(t, cursor.All(ctx, &rows))
			ids = nil
			for _, row := range rows {
				ids = append(ids, row.ID)
			}
			require.ElementsMatch(t, tc.ids, ids)
		})
	}
}
