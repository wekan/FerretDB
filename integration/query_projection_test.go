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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/FerretDB/FerretDB/integration/shareddata"
)

func TestQueryProjectionErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t, shareddata.Scalars, shareddata.Composites)

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		filter     bson.D // required
		projection any    // required

		err        *mongo.CommandError // required, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"EmptyKey": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"", true}},
			err: &mongo.CommandError{
				Code:    40352,
				Name:    "Location40352",
				Message: "FieldPath cannot be constructed with empty string",
			},
		},
		"EmptyPath": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"v..d", true}},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "FieldPath field names may not be empty strings.",
			},
		},
		"ExcludeInclude": {
			filter:     bson.D{},
			projection: bson.D{{"foo", false}, {"bar", true}},
			err: &mongo.CommandError{
				Code:    31253,
				Name:    "Location31253",
				Message: "Cannot do inclusion on field bar in exclusion projection",
			},
		},
		"IncludeExclude": {
			filter:     bson.D{},
			projection: bson.D{{"foo", true}, {"bar", false}},
			err: &mongo.CommandError{
				Code:    31254,
				Name:    "Location31254",
				Message: "Cannot do exclusion on field bar in inclusion projection",
			},
		},
		"PositionalOperatorMultiple": {
			filter:     bson.D{{"_id", "array-numbers-asc"}},
			projection: bson.D{{"v.$.foo.$", true}},
			err: &mongo.CommandError{
				Code: 31394,
				Name: "Location31394",
				Message: "As of 4.4, it's illegal to specify positional operator " +
					"in the middle of a path.Positional projection may only be " +
					"used at the end, for example: a.b.$. If the query previously " +
					"used a form like a.b.$.d, remove the parts following the '$' and " +
					"the results will be equivalent.",
			},
			altMessage: "Positional projection may only be used at the end, " +
				"for example: a.b.$. If the query previously used a form " +
				"like a.b.$.d, remove the parts following the '$' and " +
				"the results will be equivalent.",
		},
		"PositionalOperatorMiddle": {
			filter:     bson.D{{"_id", "array-numbers-asc"}},
			projection: bson.D{{"v.$.foo", true}},
			err: &mongo.CommandError{
				Code: 31394,
				Name: "Location31394",
				Message: "As of 4.4, it's illegal to specify positional operator " +
					"in the middle of a path.Positional projection may only be " +
					"used at the end, for example: a.b.$. If the query previously " +
					"used a form like a.b.$.d, remove the parts following the '$' and " +
					"the results will be equivalent.",
			},
			altMessage: "Positional projection may only be used at the end, " +
				"for example: a.b.$. If the query previously used a form " +
				"like a.b.$.d, remove the parts following the '$' and " +
				"the results will be equivalent.",
		},
		"PositionalOperatorWrongLocations": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"$.v.$.foo", true}},
			err: &mongo.CommandError{
				Code: 31394,
				Name: "Location31394",
				Message: "As of 4.4, it's illegal to specify positional operator " +
					"in the middle of a path.Positional projection may only be " +
					"used at the end, for example: a.b.$. If the query previously " +
					"used a form like a.b.$.d, remove the parts following the '$' and " +
					"the results will be equivalent.",
			},
			altMessage: "Positional projection may only be " +
				"used at the end, for example: a.b.$. If the query previously " +
				"used a form like a.b.$.d, remove the parts following the '$' and " +
				"the results will be equivalent.",
		},
		"PositionalOperatorEmptyFilter": {
			filter:     bson.D{},
			projection: bson.D{{"v.$", true}},
			err: &mongo.CommandError{
				Code: 51246,
				Name: "Location51246",
				Message: "Executor error during find command :: caused by :: " +
					"positional operator '.$' couldn't find a matching element in the array",
			},
		},
		"PositionalOperatorEmptyArrayID": {
			filter:     bson.D{{"_id", "array-empty"}},
			projection: bson.D{{"v.$", true}},
			err: &mongo.CommandError{
				Code:    51246,
				Name:    "Location51246",
				Message: "Executor error during find command :: caused by :: positional operator '.$' couldn't find a matching element in the array",
			},
		},
		"PositionalOperatorFilterMissingPath": {
			// it returns error only if collection contains a doc that matches the filter
			// and the filter does not contain positional operator path,
			// e.g. missing {v: <val>} in the filter.
			filter:     bson.D{{"_id", "array"}},
			projection: bson.D{{"v.$", true}},
			err: &mongo.CommandError{
				Code:    51246,
				Name:    "Location51246",
				Message: "Executor error during find command :: caused by :: positional operator '.$' couldn't find a matching element in the array",
			},
		},
		"PositionalOperatorMismatch": {
			// positional projection only handles one array at the suffix,
			// path prefixes cannot contain array.
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"v.foo.$", true}},
			err: &mongo.CommandError{
				Code:    51247,
				Name:    "Location51247",
				Message: "Executor error during find command :: caused by :: positional operator '.$' element mismatch",
			},
		},
		"PositionalOperatorEmptyPath": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"v..$", true}},
			err: &mongo.CommandError{
				Code:    40353,
				Name:    "Location40353",
				Message: "FieldPath must not end with a '.'.",
			},
		},
		"PositionalOperatorDollarKey": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"$", true}},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "FieldPath field names may not start with '$'. Consider using $getField or $setField.",
			},
		},
		"PositionalOperatorDollarInKey": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"$v", true}},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "FieldPath field names may not start with '$'. Consider using $getField or $setField.",
			},
		},
		"PositionalOperatorDollarPrefix": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"$.foo", true}},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "FieldPath field names may not start with '$'. Consider using $getField or $setField.",
			},
		},
		"PositionalOperatorDotNotationDollarInKey": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"v.$foo", true}},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "FieldPath field names may not start with '$'. Consider using $getField or $setField.",
			},
		},
		"PositionalOperatorPrefixSuffix": {
			filter:     bson.D{{"_id", "array-numbers-asc"}},
			projection: bson.D{{"$.foo.$", true}},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "FieldPath field names may not start with '$'. Consider using $getField or $setField.",
			},
		},
		"PositionalOperatorExclusion": {
			filter:     bson.D{{"v", 42}},
			projection: bson.D{{"v.$", false}},
			err: &mongo.CommandError{
				Code:    31395,
				Name:    "Location31395",
				Message: "positional projection cannot be used with exclusion",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.filter, "filter should be set")
			require.NotNil(t, tc.projection, "projection should be set")
			require.NotNil(t, tc.err, "err should be set")

			res, err := collection.Find(ctx, tc.filter, options.Find().SetProjection(tc.projection))

			assert.Nil(t, res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestQueryProjectionSuccess(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars)

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		filter     bson.D   // required
		projection any      // required
		res        []bson.D // required

		skip string // optional, skip test with a specified reason
	}{
		"QueryProjectionOfFieldV": {
			filter:     bson.D{{"_id", "int32"}},
			projection: bson.D{{"v", true}, {"_id", false}},
			res: []bson.D{
				{{"v", int32(42)}},
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.filter, "filter should be set")
			require.NotNil(t, tc.projection, "projection should be set")
			require.NotNil(t, tc.res, "res should be set")

			cursor, err := collection.Find(ctx, tc.filter, options.Find().SetProjection(tc.projection))
			require.NoError(t, err)
			defer cursor.Close(ctx)

			var res []bson.D
			err = cursor.All(ctx, &res)
			require.NoError(t, err)
			assert.Equal(t, tc.res, res)
		})
	}
}

func TestQueryProjectionValidationCombinations(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	elemMatch := bson.M{"$elemMatch": bson.M{"$gt": 0}}
	for _, tc := range []struct {
		name       string
		projection bson.D
		code       int32
		message    string
	}{
		{"MultiplePositional", bson.D{{"arr.$", 1}, {"other.$", 1}}, 31276, "Cannot specify more than one positional projection per query."},
		{"ElemMatchAfterPositional", bson.D{{"arr.$", 1}, {"other", elemMatch}}, 31255, "Cannot specify positional operator and $elemMatch."},
		{"PositionalAfterElemMatch", bson.D{{"other", elemMatch}, {"arr.$", 1}}, 31256, "Cannot specify positional operator and $elemMatch."},
		{"ExpressionOnPositional", bson.D{{"arr.$", bson.M{"$slice": 1}}}, 31271, "positional projection cannot be used with an expression or sub object"},
		{"SameTarget", bson.D{{"arr", 1}, {"arr.$", 1}}, 31250, "Path collision at arr"},
		{"SameTargetReverse", bson.D{{"arr.$", 1}, {"arr", 1}}, 31250, "Path collision at arr"},
		{"ParentFirst", bson.D{{"a.b", 1}, {"a.b.c", 1}}, 31249, "Path collision at a.b.c remaining portion b.c"},
		{"ChildFirst", bson.D{{"a.b.c", 1}, {"a.b", 1}}, 31250, "Path collision at a.b"},
		{"InvalidElemMatch", bson.D{{"other", bson.M{"$elemMatch": 1}}}, 31274, "elemMatch: Invalid argument, object required, but got int"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.M{"arr": 1}, options.Find().SetProjection(tc.projection))
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Equal(t, tc.message, commandErr.Message)
		})
	}

	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"keep", 1}, {"drop$part", 1}, {"literal$", 2}})
	require.NoError(t, err)
	var got bson.D
	require.NoError(t, collection.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(bson.D{{"drop$part", 0}, {"literal$", 0}})).Decode(&got))
	require.Equal(t, bson.D{{"_id", int32(1)}, {"keep", int32(1)}}, got)
}

func TestQueryComputedFindProjection(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", 1}, {"hidden", 10}, {"label", "a"}, {"obj", bson.D{{"a", 2}, {"b", 3}}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		projection bson.D
		want       bson.D
	}{
		{"Expressions", bson.D{
			{"computed", bson.M{"$sum": bson.A{"$hidden", "$obj.a"}}},
			{"kind", bson.M{"$type": "$hidden"}}, {"alias", "$label"}, {"absent", "$missing"},
		}, bson.D{{"_id", int32(1)}, {"computed", int32(12)}, {"kind", "int"}, {"alias", "a"}}},
		{"LiteralsAndArray", bson.D{
			{"_id", 0}, {"literal", "hello"}, {"array", bson.A{"$hidden", "$missing"}},
			{"object", bson.M{"$literal": bson.D{{"a", 1}}}},
		}, bson.D{{"literal", "hello"}, {"array", bson.A{int32(10), nil}}, {"object", bson.D{{"a", int32(1)}}}}},
		{"ReplaceID", bson.D{{"_id", bson.M{"$literal": "changed"}}}, bson.D{{"_id", "changed"}}},
		{"KeepAndCompute", bson.D{{"alias", "$label"}, {"hidden", 1}}, bson.D{{"_id", int32(1)}, {"hidden", int32(10)}, {"alias", "a"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.D
			require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(tc.projection)).Decode(&got))
			require.Equal(t, tc.want, got)
		})
	}

	for _, tc := range []struct {
		name       string
		projection bson.D
		code       int32
	}{
		{"UnknownExpression", bson.D{{"x", bson.M{"$nope": 1}}}, 31325},
		{"ExclusionAfterExpression", bson.D{{"computed", bson.M{"$sum": "$hidden"}}, {"label", 0}}, 31254},
		{"ExclusionAfterComputedID", bson.D{{"_id", bson.M{"$literal": "changed"}}, {"label", 0}}, 31254},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.M{"_id": -1}, options.Find().SetProjection(tc.projection))
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
		})
	}
}

func TestQueryNestedFindProjection(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	id := bson.D{{"a", int32(1)}, {"b", int32(2)}}
	obj := bson.D{{"a", bson.D{{"x", int32(1)}, {"y", int32(2)}}}, {"b", int32(3)}}
	arr := bson.A{bson.D{{"x", int32(1)}, {"y", int32(2)}}, bson.D{{"y", int32(3)}}, int32(9)}
	_, err := collection.InsertOne(ctx, bson.D{{"_id", id}, {"obj", obj}, {"arr", arr}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		projection bson.D
		want       bson.D
	}{
		{"NestedObject", bson.D{{"obj", bson.D{{"a", bson.D{{"x", 1}}}}}},
			bson.D{{"_id", id}, {"obj", bson.D{{"a", bson.D{{"x", int32(1)}}}}}}},
		{"NestedDottedKey", bson.D{{"obj", bson.D{{"a.x", 1}}}},
			bson.D{{"_id", id}, {"obj", bson.D{{"a", bson.D{{"x", int32(1)}}}}}}},
		{"NestedExclusion", bson.D{{"obj", bson.D{{"a.x", 0}}}},
			bson.D{{"_id", id}, {"obj", bson.D{{"a", bson.D{{"y", int32(2)}}}, {"b", int32(3)}}}, {"arr", arr}}},
		{"IncludeArrayFields", bson.D{{"arr", bson.D{{"x", 1}}}},
			bson.D{{"_id", id}, {"arr", bson.A{bson.D{{"x", int32(1)}}, bson.D{}}}}},
		{"ExcludeArrayFields", bson.D{{"arr", bson.D{{"x", 0}}}},
			bson.D{{"_id", id}, {"obj", obj}, {"arr", bson.A{bson.D{{"y", int32(2)}}, bson.D{{"y", int32(3)}}, int32(9)}}}},
		{"IncludeIDField", bson.D{{"_id", bson.D{{"b", 1}}}},
			bson.D{{"_id", bson.D{{"b", int32(2)}}}}},
		{"ExcludeIDField", bson.D{{"_id", bson.D{{"b", 0}}}},
			bson.D{{"_id", bson.D{{"a", int32(1)}}}, {"obj", obj}, {"arr", arr}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.D
			require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(tc.projection)).Decode(&got))
			require.Equal(t, tc.want, got)
		})
	}

	for _, tc := range []struct {
		name       string
		projection bson.D
		code       int32
		message    string
	}{
		{"MixedInclusion", bson.D{{"_id", bson.D{{"b", 0}}}, {"obj", 1}}, 31253, "Cannot do inclusion on field obj in exclusion projection"},
		{"EmptyField", bson.D{{"obj", bson.D{{"", 1}}}}, 40352, "FieldPath cannot be constructed with empty string"},
		{"EmptySubProjection", bson.D{{"obj", bson.D{{"a", bson.D{}}}}}, 51270, "Invalid empty sub-projection: a"},
		{"PositionalSubProjection", bson.D{{"obj.$", bson.D{{"a", 1}}}}, 31271, "positional projection cannot be used with an expression or sub object"},
		{"DuplicatePath", bson.D{{"obj", bson.D{{"a", 1}}}, {"obj.a", 1}}, 31250, "Path collision at obj.a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.D{}, options.Find().SetProjection(tc.projection))
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Equal(t, tc.message, commandErr.Message)
		})
	}
}

func TestQueryDottedComputedProjection(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	n := int32(10)
	obj := bson.D{{"a", int32(2)}}
	rows := bson.A{
		int32(9), bson.D{{"old", int32(1)}}, int32(8),
		bson.D{{"old", int32(3)}, {"leaf", bson.A{int32(7), bson.D{{"keep", int32(2)}}}}},
	}
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", 1}, {"hidden", n}, {"obj", obj}, {"rows", rows}, {"empty", bson.A{}},
	})
	require.NoError(t, err)

	computed := bson.D{{"new", n}}
	both := bson.D{{"new", n}, {"second", true}}
	leaf := bson.D{{"leaf", computed}}
	empty := bson.D{}
	for _, tc := range []struct {
		name       string
		projection bson.D
		want       bson.D
	}{
		{"ArrayShape", bson.D{{"rows.new", "$hidden"}},
			bson.D{{"rows", bson.A{computed, computed, computed, computed}}}},
		{"PlainNestedArray", bson.D{{"rows.old", 1}, {"rows.leaf", 1}},
			bson.D{{"rows", bson.A{bson.D{{"old", int32(1)}}, rows[3]}}}},
		{"MultipleSiblings", bson.D{{"rows", bson.D{{"old", 1}, {"new", "$hidden"}, {"second", bson.M{"$literal": true}}}}},
			bson.D{{"rows", bson.A{both, bson.D{{"old", int32(1)}, {"new", n}, {"second", true}},
				both,
				bson.D{{"old", int32(3)}, {"new", n}, {"second", true}}}}}},
		{"DeepArrays", bson.D{{"rows.leaf", bson.D{{"keep", 1}, {"new", "$hidden"}}}},
			bson.D{{"rows", bson.A{leaf, leaf, leaf, bson.D{{"leaf", bson.A{computed, bson.D{{"keep", int32(2)}, {"new", n}}}}}}}}},
		{"MissingExpression", bson.D{{"rows.new", "$missing"}, {"obj.new", "$missing"}, {"missing.new", "$missing"}, {"hidden.new", "$missing"}},
			bson.D{{"hidden", empty}, {"obj", empty}, {"rows", bson.A{empty, empty, empty, empty}}, {"missing", empty}}},
		{"EmptyScalarAndMissingParents", bson.D{{"empty.new", "$hidden"}, {"hidden.new", "$hidden"}, {"new.branch.leaf", "$hidden"}},
			bson.D{{"hidden", computed}, {"empty", bson.A{}}, {"new", bson.D{{"branch", bson.D{{"leaf", n}}}}}}},
		{"OriginalOperand", bson.D{{"obj.new", "$hidden"}, {"obj.a", 1}, {"copy", "$obj"}},
			bson.D{{"obj", bson.D{{"a", int32(2)}, {"new", n}}}, {"copy", obj}}},
		{"ComputedIDChild", bson.D{{"_id.part", "$hidden"}, {"copy", "$_id"}},
			bson.D{{"_id", bson.D{{"part", n}}}, {"copy", int32(1)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if tc.name != "ComputedIDChild" {
				want = append(bson.D{{"_id", int32(1)}}, want...)
			}
			var got bson.D
			require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(tc.projection)).Decode(&got))
			require.Equal(t, want, got)
		})
	}
}

func TestQueryValidateNestedComputedProjection(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	unknown := bson.M{"$nope": 1}
	for _, tc := range []struct {
		name    string
		value   any
		code    int32
		message string
	}{
		{"NestedOperator", bson.M{"$sum": unknown}, 168, "Unrecognized expression '$nope'"},
		{"ArrayOperand", bson.A{unknown}, 168, "Unrecognized expression '$nope'"},
		{"UnreachableBranch", bson.M{"$cond": bson.A{true, 1, unknown}}, 168, "Unrecognized expression '$nope'"},
		{"NestedArity", bson.M{"$sum": bson.M{"$divide": bson.A{1}}}, 16020, "Expression $divide takes exactly 2 arguments. 1 were passed in."},
		{"MultipleNestedOperators", bson.M{"$sum": bson.D{{"$sum", 1}, {"$abs", 2}}}, 15983, "An object representing an expression must have exactly one field:"},
		{"NamedOperand", bson.M{"$map": bson.D{{"input", bson.A{1}}, {"as", "item"}, {"in", unknown}}}, 168, "Unrecognized expression '$nope'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.M{"_id": -1}, options.Find().SetProjection(bson.D{{"value", tc.value}}))
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}

	t.Run("LiteralPayload", func(t *testing.T) {
		projection := bson.D{
			{"_id", 0}, {"array", bson.M{"$literal": bson.A{unknown}}}, {"object", bson.M{"$const": unknown}},
			{"mapped", bson.M{"$map": bson.D{{"input", bson.A{1}}, {"as", "item"}, {"in", "$$item"}}}},
		}
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(projection)).Decode(&got))
		require.Equal(t, bson.D{
			{"array", bson.A{bson.D{{"$nope", int32(1)}}}}, {"object", bson.D{{"$nope", int32(1)}}},
			{"mapped", bson.A{int32(1)}},
		}, got)
	})
}

func TestQueryComputedProjectionVariableScope(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name       string
		expression any
		code       int32
		message    string
	}{
		{"UndefinedVariablePath", "$$missing.path", 17276, "Use of undefined variable: missing"},
		{"EmptyVariable", "$$", 9, "empty variable names are not allowed"},
		{"InvalidVariable", "$$$x", 9, "'$x' starts with an invalid character"},
		{"EmptyPath", "$", 16872, "'$' by itself is not a valid FieldPath"},
		{"EmptyPathElement", "$a..b", 15998, "FieldPath field names may not be empty strings"},
		{"TrailingDot", "$$ROOT.", 40353, "FieldPath must not end with a '.'"},
		{"DollarPathElement", "$_id.$bad", 16410, "FieldPath field names may not start with '$'"},
		{"MapInput", bson.M{"$map": bson.M{"input": "$$item", "as": "item", "in": "$$item"}}, 17276, "Use of undefined variable: item"},
		{"FilterLimit", bson.M{"$filter": bson.M{"input": bson.A{1}, "limit": "$$this", "cond": true}}, 17276, "Use of undefined variable: this"},
		{"ReduceInitializer", bson.M{"$reduce": bson.M{"input": bson.A{1}, "initialValue": "$$value", "in": "$$value"}}, 17276, "Use of undefined variable: value"},
		{"LetSibling", bson.M{"$let": bson.M{"vars": bson.D{{"a", 1}, {"b", "$$a"}}, "in": "$$b"}}, 17276, "Use of undefined variable: a"},
		{"InvalidAlias", bson.M{"$map": bson.M{"input": bson.A{1}, "as": "Bad", "in": 1}}, 9, "'Bad' starts with an invalid character"},
		{"EmptyAlias", bson.M{"$map": bson.M{"input": bson.A{1}, "as": "", "in": "$$this"}}, 9, "empty variable names are not allowed"},
		{"InvalidBinding", bson.M{"$let": bson.M{"vars": bson.M{"Bad": 1}, "in": 1}}, 9, "'Bad' starts with an invalid character"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.M{"_id": -1}, options.Find().SetProjection(bson.D{{"value", tc.expression}}))
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}

	t.Run("NestedBindings", func(t *testing.T) {
		projection := bson.D{
			{"_id", 0},
			{"mapped", bson.M{"$let": bson.M{"vars": bson.M{"item": 2}, "in": bson.M{"$map": bson.M{
				"input": bson.A{"$$item", 3}, "as": "item", "in": bson.M{"$multiply": bson.A{"$$item", 2}},
			}}}}},
			{"filtered", bson.M{"$filter": bson.M{"input": bson.A{1, 2}, "cond": bson.M{"$gt": bson.A{"$$this", 1}}}}},
			{"reduced", bson.M{"$reduce": bson.M{"input": bson.A{1, 2}, "initialValue": 10, "in": bson.M{"$add": bson.A{"$$value", "$$this"}}}}},
			{"literal", bson.M{"$let": bson.M{"vars": bson.M{"item": 2}, "in": bson.M{"$literal": "$$item"}}}},
			{"boundString", bson.M{"$let": bson.M{"vars": bson.M{"item": bson.M{"$literal": "$_id"}}, "in": "$$item"}}},
			{"rootID", "$$ROOT._id"}, {"removed", "$$REMOVE"},
		}
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(projection)).Decode(&got))
		require.Equal(t, bson.D{
			{"mapped", bson.A{int32(4), int32(6)}}, {"filtered", bson.A{int32(2)}}, {"reduced", int32(13)},
			{"literal", "$$item"}, {"boundString", "$_id"}, {"rootID", int32(1)},
		}, got)
	})
}

func TestQueryFindCommandLet(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"value", 10}, {"label", "$$tag"}},
		bson.D{{"_id", 2}, {"value", 13}, {"label", "$$tag"}},
		bson.D{{"_id", 3}, {"value", 1}, {"label", "$$tag"}},
		bson.D{{"_id", 4}, {"value", 20}, {"label", "elsewhere"}},
	})
	require.NoError(t, err)

	t.Run("FilterProjectionAndGetMore", func(t *testing.T) {
		vars := bson.D{
			{"min", 5}, {"threshold", bson.M{"$add": bson.A{"$$min", 3}}},
			{"tag", bson.M{"$literal": "$value"}},
			{"settings", bson.D{{"active", true}}},
			{"limit", bson.M{"$map": bson.M{"input": bson.A{1}, "in": bson.M{"$add": bson.A{"$$this", "$$min"}}}}},
		}
		filter := bson.M{"$and": bson.A{
			bson.M{"label": "$$tag"},
			bson.M{"$expr": bson.M{"$gte": bson.A{"$value", "$$threshold"}}},
		}}
		projection := bson.D{
			{"label", 1},
			{"report", bson.D{{"total", bson.M{"$add": bson.A{"$value", "$$threshold"}}}}},
			{"tag", "$$tag"}, {"active", "$$settings.active"}, {"limit", "$$limit"},
			{"local", bson.M{"$let": bson.M{"vars": bson.M{"min": 100}, "in": "$$min"}}},
		}
		command := bson.D{
			{"find", collection.Name()}, {"filter", filter}, {"projection", projection},
			{"let", vars}, {"sort", bson.D{{"_id", 1}}}, {"batchSize", 1},
		}
		cursor, err := collection.Database().RunCommandCursor(ctx, command)
		require.NoError(t, err)
		require.NotZero(t, cursor.ID())
		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Len(t, got, 2)
		for i, total := range []int32{18, 21} {
			require.Equal(t, bson.D{
				{"_id", int32(i + 1)}, {"label", "$$tag"}, {"report", bson.D{{"total", total}}},
				{"tag", "$value"}, {"active", true}, {"limit", bson.A{int32(6)}}, {"local", int32(100)},
			}, got[i])
		}
	})

	for _, tc := range []struct {
		name                     string
		vars, filter, projection bson.D
		code                     int32
		message                  string
	}{
		{"InputDocumentInBinding", bson.D{{"a", "$value"}}, bson.D{}, bson.D{}, 4890500, "Command let Expression tried to access a field"},
		{"InputDocumentInsideArrayExpression", bson.D{{"a", bson.M{"$map": bson.M{"input": bson.A{1}, "in": "$value"}}}}, bson.D{}, bson.D{}, 4890500, "Command let Expression tried to access a field"},
		{"InvalidBindingName", bson.D{{"Bad", 1}}, bson.D{}, bson.D{}, 9, "'Bad' starts with an invalid character"},
		{"UndefinedInitializer", bson.D{{"a", "$$never"}}, bson.D{}, bson.D{}, 17276, "Use of undefined variable: never"},
		{"UndefinedFilterVariable", bson.D{{"a", 1}}, bson.D{{"$expr", bson.M{"$eq": bson.A{"$_id", "$$never"}}}}, bson.D{}, 17276, "Use of undefined variable: never"},
		{"UndefinedProjectionVariable", bson.D{{"a", 1}}, bson.D{}, bson.D{{"x", "$$never"}}, 17276, "Use of undefined variable: never"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := bson.D{{"find", collection.Name()}, {"filter", tc.filter}, {"projection", tc.projection}, {"let", tc.vars}}
			err := collection.Database().RunCommand(ctx, command).Err()
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}
}

func TestQueryFindSystemNow(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	past := time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)
	future := time.Date(2300, time.January, 1, 0, 0, 0, 0, time.UTC)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"date", past}},
		bson.D{{"_id", 2}, {"date", past}},
		bson.D{{"_id", 3}, {"date", future}},
	})
	require.NoError(t, err)

	type row struct {
		ID      int32     `bson:"_id"`
		Now     time.Time `bson:"now"`
		Again   time.Time `bson:"again"`
		Literal string    `bson:"literal"`
	}
	filter := bson.M{"$expr": bson.M{"$lte": bson.A{"$date", "$$NOW"}}}
	cursor, err := collection.Find(ctx, filter, options.Find().
		SetSort(bson.D{{"_id", 1}}).
		SetProjection(bson.D{{"now", "$$NOW"}, {"again", "$$NOW"}, {"literal", bson.M{"$literal": "$$NOW"}}}).
		SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	require.NotZero(t, cursor.ID())
	require.True(t, cursor.Next(ctx), "first batch: %v", cursor.Err())
	var first row
	require.NoError(t, cursor.Decode(&first))
	require.Equal(t, int32(1), first.ID)
	require.False(t, first.Now.IsZero())
	require.Equal(t, first.Now, first.Again)
	require.Equal(t, "$$NOW", first.Literal)

	// Cross the BSON datetime clock resolution before issuing getMore.
	time.Sleep(20 * time.Millisecond)
	require.True(t, cursor.Next(ctx), "getMore: %v", cursor.Err())
	var second row
	require.NoError(t, cursor.Decode(&second))
	require.Equal(t, int32(2), second.ID)
	require.Equal(t, first.Now, second.Now)
	require.Equal(t, first.Now, second.Again)
	require.False(t, cursor.Next(ctx))
	require.NoError(t, cursor.Err())

	command := bson.D{
		{"find", collection.Name()}, {"filter", bson.M{"_id": 1}},
		{"let", bson.D{{"rowID", 1}}},
		{"projection", bson.D{{"now", "$$NOW"}, {"again", "$$NOW"}, {"_id", "$$rowID"}}},
	}
	var reply struct {
		Cursor struct {
			FirstBatch []row `bson:"firstBatch"`
		}
	}
	require.NoError(t, collection.Database().RunCommand(ctx, command).Decode(&reply))
	require.Len(t, reply.Cursor.FirstBatch, 1)
	latest := reply.Cursor.FirstBatch[0]
	require.Equal(t, latest.Now, latest.Again)
	require.True(t, latest.Now.After(first.Now))

	command = bson.D{
		{"find", collection.Name()}, {"let", bson.D{{"started", "$$NOW"}}},
	}
	var commandErr mongo.CommandError
	require.ErrorAs(t, collection.Database().RunCommand(ctx, command).Err(), &commandErr)
	require.Equal(t, int32(51144), commandErr.Code)
	require.Equal(t, "Builtin variable '$$NOW' is not available", commandErr.Message)
}

func TestQueryReboundCurrentVariable(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", 1}, {"number", 9},
		{"nested", bson.D{{"number", 3}, {"deeper", bson.D{{"number", 2}}}}},
		{"items", bson.A{bson.D{{"number", 4}}, bson.D{{"number", 5}}}},
	})
	require.NoError(t, err)

	rebound := bson.M{"$let": bson.M{
		"vars": bson.D{{"CURRENT", "$nested"}, {"before", "$number"}},
		"in": bson.D{
			{"implicit", "$number"}, {"explicit", "$$CURRENT.number"}, {"root", "$$ROOT.number"}, {"before", "$$before"},
			{"child", bson.M{"$let": bson.M{"vars": bson.M{"CURRENT": "$deeper"}, "in": "$number"}}},
			{"literal", bson.M{"$literal": "$number"}},
		},
	}}
	mapped := bson.M{"$map": bson.M{
		"input": "$items", "as": "CURRENT", "in": bson.M{"$add": bson.A{"$number", "$$ROOT.number"}},
	}}
	filtered := bson.M{"$filter": bson.M{
		"input": "$items", "as": "CURRENT", "cond": bson.M{"$gt": bson.A{"$number", 4}},
	}}
	array := bson.M{"$let": bson.M{"vars": bson.M{"CURRENT": "$items"}, "in": "$number"}}
	projection := bson.D{{"_id", 0}, {"rebound", rebound}, {"mapped", mapped}, {"filtered", filtered}, {"array", array}}
	want := bson.D{
		{"rebound", bson.D{
			{"implicit", int32(3)}, {"explicit", int32(3)}, {"root", int32(9)}, {"before", int32(9)},
			{"child", int32(2)}, {"literal", "$number"},
		}},
		{"mapped", bson.A{int32(13), int32(14)}},
		{"filtered", bson.A{bson.D{{"number", int32(5)}}}},
		{"array", bson.A{int32(4), int32(5)}},
	}

	t.Run("Find", func(t *testing.T) {
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(projection)).Decode(&got))
		require.Equal(t, want, got)
	})

	t.Run("CommandBindings", func(t *testing.T) {
		projection := append(append(bson.D{}, projection...), bson.E{Key: "bound", Value: "$$binding"})
		command := bson.D{
			{"find", collection.Name()}, {"projection", projection},
			{"let", bson.M{"binding": bson.M{"$let": bson.M{
				"vars": bson.M{"CURRENT": bson.D{{"number", 18}}}, "in": "$number",
			}}}},
		}
		var result struct {
			Cursor struct {
				FirstBatch []bson.D `bson:"firstBatch"`
			}
		}
		require.NoError(t, collection.Database().RunCommand(ctx, command).Decode(&result))
		require.Equal(t, []bson.D{append(append(bson.D{}, want...), bson.E{Key: "bound", Value: int32(18)})}, result.Cursor.FirstBatch)
	})

	t.Run("Pipeline", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$project": projection}})
		require.NoError(t, err)
		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.D{want}, got)
	})
}

func TestQueryMissingReboundVariable(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", 1}, {"absent", "root value"}, {"nested", bson.D{{"explicitNull", nil}}},
	})
	require.NoError(t, err)

	bind := func(value any) bson.M {
		return bson.M{"$let": bson.M{"vars": bson.M{"CURRENT": "$nested"}, "in": value}}
	}
	projection := bson.D{
		{"_id", 0}, {"missing", bind("$absent")}, {"explicitRemove", "$$REMOVE"}, {"rootValue", "$absent"}, {"explicitNull", bind("$explicitNull")},
		{"missingType", bind(bson.M{"$type": "$$CURRENT.absent"})},
		{"nullType", bind(bson.M{"$type": "$explicitNull"})},
		{"letType", bson.M{"$type": bind("$absent")}},
		{"fallback", bind(bson.M{"$ifNull": bson.A{"$absent", "fallback"}})},
		{"object", bind(bson.D{{"missing", "$absent"}, {"explicitNull", "$explicitNull"}})},
		{"array", bind(bson.A{"$absent", "$explicitNull"})},
		{"local", bson.M{"$let": bson.M{"vars": bson.M{"value": "$nested"}, "in": "$$value.absent"}}},
	}
	want := bson.D{
		{"rootValue", "root value"}, {"explicitNull", nil}, {"missingType", "missing"}, {"nullType", "null"}, {"letType", "missing"},
		{"fallback", "fallback"}, {"object", bson.D{{"explicitNull", nil}}}, {"array", bson.A{nil, nil}},
	}

	t.Run("Find", func(t *testing.T) {
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(projection)).Decode(&got))
		require.Equal(t, want, got)
	})

	t.Run("AggregateProject", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$project": projection}})
		require.NoError(t, err)
		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.D{want}, got)
	})

	t.Run("AggregateAddFields", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$set": bson.D{{"absent", bind("$absent")}, {"explicitNull", bind("$explicitNull")}}},
			bson.M{"$project": bson.D{{"_id", 0}, {"absent", 1}, {"explicitNull", 1}}},
		})
		require.NoError(t, err)
		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.D{{{"explicitNull", nil}}}, got)
	})
}

func TestQueryMissingConditionalResult(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", 1}, {"take", true}, {"zero", 0}, {"drop", "old"}, {"nilField", nil},
	})
	require.NoError(t, err)

	// A runtime error in an unselected branch must not affect the result.
	unreachable := bson.M{"$divide": bson.A{1, "$zero"}}
	condMissing := bson.M{"$cond": bson.A{"$take", "$absent", unreachable}}
	switchMissing := bson.M{"$switch": bson.D{
		{"branches", bson.A{
			bson.D{{"case", "$absent"}, {"then", unreachable}},
			bson.D{{"case", "$take"}, {"then", "$absent"}},
			bson.D{{"case", true}, {"then", "wrong branch"}},
		}},
		{"default", "wrong default"},
	}}
	defaultMissing := bson.M{"$switch": bson.D{
		{"branches", bson.A{bson.D{{"case", false}, {"then", "wrong branch"}}}}, {"default", "$absent"},
	}}
	fallbackMissing := bson.M{"$ifNull": bson.A{"$absent", "$nilField", "$stillAbsent"}}
	convertMissing := bson.M{"$convert": bson.M{"input": "$drop", "to": "int", "onError": "$absent", "onNull": unreachable}}
	convertRemove := bson.M{"$convert": bson.M{"input": "$nilField", "to": "int", "onNull": "$$REMOVE", "onError": unreachable}}
	convertNull := bson.M{"$convert": bson.M{"input": "$absent", "to": "int", "onNull": "$nilField"}}
	reduce := func(input bson.A, initial, body any) bson.M {
		return bson.M{"$reduce": bson.M{"input": input, "initialValue": initial, "in": body}}
	}
	reduceEmpty := reduce(bson.A{}, "$absent", unreachable)
	reduceMissing := reduce(bson.A{1}, 0, "$absent")
	reduceNext := reduce(bson.A{true, false}, 0, bson.M{"$cond": bson.A{"$$this", "$$REMOVE", bson.M{"$type": "$$value"}}})
	projection := bson.D{
		{"_id", 0}, {"condMissing", condMissing}, {"switchMissing", switchMissing},
		{"defaultMissing", defaultMissing}, {"fallbackMissing", fallbackMissing},
		{"condType", bson.M{"$type": condMissing}}, {"switchType", bson.M{"$type": switchMissing}},
		{"fallbackType", bson.M{"$type": fallbackMissing}},
		{"reduceEmpty", reduceEmpty}, {"reduceMissing", reduceMissing},
		{"reduceType", bson.M{"$type": reduceMissing}}, {"reduceNext", reduceNext},
		{"reduceInitial", reduce(bson.A{1}, "$absent", bson.M{"$type": "$$value"})},
		{"reduceNull", reduce(bson.A{1}, 0, "$nilField")}, {"reduceArray", bson.A{reduceEmpty, reduceMissing}},
		{"convertMissing", convertMissing}, {"convertRemove", convertRemove},
		{"errorType", bson.M{"$type": convertMissing}}, {"nullType", bson.M{"$type": convertRemove}},
		{"convertNull", convertNull}, {"convertArray", bson.A{convertMissing, convertRemove}},
		{"explicitNull", bson.M{"$cond": bson.A{false, unreachable, "$nilField"}}},
		{"nullFallback", bson.M{"$ifNull": bson.A{"$absent", nil}}},
		{"valueFallback", bson.M{"$ifNull": bson.A{switchMissing, "$nilField", "kept", unreachable}}},
		{"array", bson.M{"$cond": bson.A{true, bson.A{condMissing, switchMissing, fallbackMissing}, unreachable}}},
	}
	want := bson.D{
		{"condType", "missing"}, {"switchType", "missing"}, {"fallbackType", "missing"},
		{"reduceType", "missing"}, {"reduceNext", "missing"}, {"reduceInitial", "missing"},
		{"reduceNull", nil}, {"reduceArray", bson.A{nil, nil}},
		{"errorType", "missing"}, {"nullType", "missing"}, {"convertNull", nil}, {"convertArray", bson.A{nil, nil}},
		{"explicitNull", nil}, {"nullFallback", nil}, {"valueFallback", "kept"}, {"array", bson.A{nil, nil, nil}},
	}

	t.Run("Find", func(t *testing.T) {
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(projection)).Decode(&got))
		require.Equal(t, want, got)
	})

	t.Run("AggregateProject", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$project": projection}})
		require.NoError(t, err)
		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.D{want}, got)
	})

	t.Run("AggregateSet", func(t *testing.T) {
		cursor, err := collection.Aggregate(ctx, bson.A{
			bson.M{"$set": bson.M{"drop": switchMissing, "zero": convertMissing, "take": convertRemove, "nilField": reduceMissing}},
			bson.M{"$project": bson.D{{"_id", 1}, {"drop", 1}, {"zero", 1}, {"take", 1}, {"nilField", 1}}},
		})
		require.NoError(t, err)
		var got []bson.D
		require.NoError(t, cursor.All(ctx, &got))
		require.Equal(t, []bson.D{{{"_id", int32(1)}}}, got)
	})
}

func TestQueryConstantProjectionErrors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)

	divide := bson.M{"$divide": bson.A{1, 0}}
	date := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)
	dstStart := time.Date(2024, time.March, 9, 17, 0, 0, 0, time.UTC)
	dstEnd := time.Date(2024, time.March, 10, 16, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		expression any
		code       int32
		message    string
	}{
		{"EmptySplitSeparator", bson.M{"$split": bson.A{"input", ""}}, 40087, "$split requires a non-empty separator"},
		{"InvalidStringLength", bson.M{"$strLenCP": 1}, 34471, "$strLenCP requires a string argument, found: int"},
		{"NullStringByteLength", bson.M{"$strLenBytes": nil}, 34473, "$strLenBytes requires a string argument, found: null"},
		{"InvalidSplitInput", bson.M{"$split": bson.A{1, ""}}, 40085, "$split requires an expression that evaluates to a string as a first argument, found: int"},
		{"InvalidSplitSeparator", bson.M{"$split": bson.A{"input", 1}}, 40086, "$split requires an expression that evaluates to a string as a second argument, found: int"},
		{"InvalidCaseCoercion", bson.M{"$toUpper": true}, 16007, "can't convert from BSON type bool to String"},
		{"DivideByZero", divide, 2, "can't $divide by zero"},
		{"FoldedMillisecond", bson.M{"$divide": bson.A{1, bson.M{"$millisecond": date}}}, 2, "can't $divide by zero"},
		{"FoldedDateHour", bson.M{"$divide": bson.A{1, bson.M{"$hour": bson.M{
			"date": date, "timezone": "UTC",
		}}}}, 2, "can't $divide by zero"},
		{"FoldedDateDiff", bson.M{"$divide": bson.A{1, bson.M{"$dateDiff": bson.M{
			"startDate": date, "endDate": date, "unit": "day",
		}}}}, 2, "can't $divide by zero"},
		{"FoldedDateTrunc", bson.M{"$divide": bson.A{1, bson.M{"$hour": bson.M{"$dateTrunc": bson.M{
			"date": dstStart, "unit": "day",
		}}}}}, 2, "can't $divide by zero"},
		{"FoldedDateFromParts", bson.M{"$divide": bson.A{1, bson.M{"$hour": bson.M{
			"$dateFromParts": bson.M{"year": 2024},
		}}}}, 2, "can't $divide by zero"},
		{"FoldedDateFromStringFallback", bson.M{"$divide": bson.A{1, bson.M{"$dateFromString": bson.M{
			"dateString": "invalid", "onError": 0,
		}}}}, 2, "can't $divide by zero"},
		{"FoldedDateToStringFallback", bson.M{"$divide": bson.A{1, bson.M{"$dateToString": bson.M{
			"date": nil, "onNull": 0,
		}}}}, 2, "can't $divide by zero"},
		{"FoldedDateToParts", bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{
			bson.M{"$eq": bson.A{bson.M{"$type": bson.M{"$dateToParts": bson.M{"date": date}}}, "object"}}, 0, "$_id",
		}}}}, 2, "can't $divide by zero"},
		{"FoldedBitAnd", bson.M{"$divide": bson.A{1, bson.M{"$bitAnd": bson.A{int32(1), int32(2)}}}}, 2, "can't $divide by zero"},
		{"FoldedBitOr", bson.M{"$divide": bson.A{1, bson.M{"$bitOr": bson.A{}}}}, 2, "can't $divide by zero"},
		{"FoldedBitXor", bson.M{"$divide": bson.A{1, bson.M{"$bitXor": bson.A{int32(3), int64(3)}}}}, 2, "can't $divide by zero"},
		{"FoldedBitNot", bson.M{"$divide": bson.A{1, bson.M{"$bitNot": int32(-1)}}}, 2, "can't $divide by zero"},
		{"BitwiseInvalidConstant", bson.M{"$bitOr": bson.A{1.0, nil}}, 14, "$bitOr only supports int and long operands."},
		{"FoldedTrim", bson.M{"$divide": bson.A{1, bson.M{"$strLenCP": bson.M{
			"$trim": bson.M{"input": "ää", "chars": "ä"},
		}}}}, 2, "can't $divide by zero"},
		{"FoldedConcat", bson.M{"$divide": bson.A{1, bson.M{"$strLenCP": bson.M{
			"$concat": bson.A{"", ""},
		}}}}, 2, "can't $divide by zero"},
		{"FoldedCaseComparison", bson.M{"$divide": bson.A{1, bson.M{"$strcasecmp": bson.A{"a", "A"}}}}, 2, "can't $divide by zero"},
		{"FoldedToInt", bson.M{"$divide": bson.A{1, bson.M{"$toInt": "0"}}}, 2, "can't $divide by zero"},
		{"FoldedConvertOnError", bson.M{"$divide": bson.A{1, bson.M{"$convert": bson.M{
			"input": "invalid", "to": "int", "onError": 0,
		}}}}, 2, "can't $divide by zero"},
		{"FoldedConvertOnNull", bson.M{"$divide": bson.A{1, bson.M{"$convert": bson.M{
			"input": nil, "to": "int", "onNull": 0,
		}}}}, 2, "can't $divide by zero"},
		{"FoldedArraySize", bson.M{"$divide": bson.A{1, bson.M{"$size": bson.A{bson.A{}}}}}, 2, "can't $divide by zero"},
		{"FoldedBinarySize", bson.M{"$divide": bson.A{1, bson.M{"$binarySize": ""}}}, 2, "can't $divide by zero"},
		{"FoldedType", bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{
			bson.M{"$eq": bson.A{bson.M{"$type": "x"}, "string"}}, 0, "$_id",
		}}}}, 2, "can't $divide by zero"},
		{"FoldedSqrt", bson.M{"$divide": bson.A{1, bson.M{"$sqrt": 0}}}, 2, "can't $divide by zero"},
		{"FoldedSin", bson.M{"$divide": bson.A{1, bson.M{"$sin": 0}}}, 2, "can't $divide by zero"},
		{"FoldedRound", bson.M{"$divide": bson.A{1, bson.M{"$round": 0.4}}}, 2, "can't $divide by zero"},
		{"ModByZero", bson.M{"$mod": bson.A{1, 0}}, 16610, "can't $mod by zero"},
		{"ConstantCondOperand", bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{true, 0, "$value"}}}}, 2, "can't $divide by zero"},
		{"ConstantIfNullOperand", bson.M{"$divide": bson.A{1, bson.M{"$ifNull": bson.A{0, "$value"}}}}, 2, "can't $divide by zero"},
		{"NestedArithmetic", bson.M{"$divide": bson.A{1, bson.M{"$subtract": bson.A{5, 5}}}}, 2, "can't $divide by zero"},
		{"InvalidDivideType", bson.M{"$divide": bson.A{"string", 0}}, 14, "$divide only supports numeric types, not string and int"},
		{"UnselectedCond", bson.M{"$cond": bson.A{true, 1, divide}}, 2, "can't $divide by zero"},
		{"DynamicCond", bson.M{"$cond": bson.A{"$eligible", 1, divide}}, 2, "can't $divide by zero"},
		{"UnselectedIfNull", bson.M{"$ifNull": bson.A{1, divide}}, 2, "can't $divide by zero"},
		{"SwitchDefault", bson.M{"$switch": bson.M{"branches": bson.A{bson.M{"case": true, "then": 1}}, "default": divide}}, 2, "can't $divide by zero"},
		{"UnusedBinding", bson.M{"$let": bson.M{"vars": bson.M{"unused": divide}, "in": 1}}, 2, "can't $divide by zero"},
		{"EmptyMapInput", bson.M{"$map": bson.M{"input": bson.A{}, "in": divide}}, 2, "can't $divide by zero"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Find(ctx, bson.M{"_id": -1},
				options.Find().SetProjection(bson.D{{"value", tc.expression}}))
			var cmd mongo.CommandError
			require.ErrorAs(t, err, &cmd)
			require.Equal(t, tc.code, cmd.Code)
			require.Equal(t, tc.message, cmd.Message)
		})
	}

	t.Run("DocumentDependent", func(t *testing.T) {
		cursor, err := collection.Find(ctx, bson.M{"_id": -1},
			options.Find().SetProjection(bson.D{{"value", bson.M{"$divide": bson.A{"$_id", 0}}}}))
		require.NoError(t, err)
		require.False(t, cursor.Next(ctx))
		require.NoError(t, cursor.Err())
		var commandErr mongo.CommandError
		require.ErrorAs(t, collection.FindOne(ctx, bson.D{},
			options.FindOne().SetProjection(bson.D{{"value", bson.M{"$divide": bson.A{"$_id", 0}}}})).Err(), &commandErr)
		require.Equal(t, int32(2), commandErr.Code)
	})

	t.Run("HashedKeyEvaluatesOnMatch", func(t *testing.T) {
		projection := bson.D{{"value", bson.M{"$divide": bson.A{1, bson.M{"$subtract": bson.A{
			bson.M{"$toHashedIndexKey": int32(7)}, int64(9174449368162552349),
		}}}}}}
		cursor, err := collection.Find(ctx, bson.M{"_id": -1}, options.Find().SetProjection(projection))
		require.NoError(t, err)
		require.False(t, cursor.Next(ctx))
		require.NoError(t, cursor.Err())

		var cmd mongo.CommandError
		err = collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(projection)).Err()
		require.ErrorAs(t, err, &cmd)
		require.Equal(t, int32(2), cmd.Code)
	})

	checkFoldTiming := func(t *testing.T, zero any, folds bool) {
		t.Helper()
		projection := bson.D{{"value", bson.M{"$divide": bson.A{1, zero}}}}
		filter := bson.M{"_id": -1}
		streams := []struct {
			name string
			open func() (*mongo.Cursor, error)
		}{
			{"find", func() (*mongo.Cursor, error) {
				return collection.Find(ctx, filter, options.Find().SetProjection(projection))
			}},
			{"aggregate", func() (*mongo.Cursor, error) {
				return collection.Aggregate(ctx, mongo.Pipeline{
					bson.D{{"$match", filter}}, bson.D{{"$project", projection}},
				})
			}},
		}
		for _, stream := range streams {
			t.Run(stream.name, func(t *testing.T) {
				cursor, err := stream.open()
				if folds {
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, int32(2), commandErr.Code)
					require.Contains(t, commandErr.Message, "can't $divide by zero")
				} else {
					require.NoError(t, err)
					defer cursor.Close(ctx)
					require.False(t, cursor.Next(ctx))
					require.NoError(t, cursor.Err())
				}
			})
		}
	}

	t.Run("StringFoldTiming", func(t *testing.T) {
		for _, tc := range []struct {
			operator     string
			args         any
			stringResult bool
			folds        bool
		}{
			{"$indexOfBytes", bson.A{"é", "é"}, false, true},
			{"$indexOfCP", bson.A{"é", "é"}, false, true},
			{"$substr", bson.A{"é", 2, 1}, true, true},
			{"$substrBytes", bson.A{"é", 2, 1}, true, true},
			{"$substrCP", bson.A{"é", 1, 1}, true, true},
			{"$replaceOne", bson.M{"input": "é", "find": "é", "replacement": ""}, true, false},
			{"$replaceAll", bson.M{"input": "é", "find": "é", "replacement": ""}, true, false},
		} {
			t.Run(tc.operator, func(t *testing.T) {
				var zero any = bson.D{{tc.operator, tc.args}}
				if tc.stringResult {
					zero = bson.M{"$strLenCP": zero}
				}
				checkFoldTiming(t, zero, tc.folds)
			})
		}
	})

	t.Run("ArrayFoldTiming", func(t *testing.T) {
		empty := bson.A{}
		for _, tc := range []struct {
			operator string
			args     any
			output   string
			folds    bool
		}{
			{"$indexOfArray", bson.A{bson.A{1}, 1}, "number", true},
			{"$in", bson.A{1, bson.A{1}}, "boolean", true},
			{"$allElementsTrue", bson.A{bson.A{true}}, "boolean", true},
			{"$anyElementTrue", bson.A{bson.A{true}}, "boolean", true},
			{"$setEquals", bson.A{empty, empty}, "boolean", false},
			{"$setIsSubset", bson.A{empty, empty}, "boolean", true},
			{"$setDifference", bson.A{empty, empty}, "array", true},
			{"$setIntersection", bson.A{empty, empty}, "array", true},
			{"$setUnion", bson.A{empty, empty}, "array", true},
			{"$range", bson.A{0, 0}, "array", true},
			{"$zip", bson.D{{"inputs", bson.A{empty, empty}}}, "array", false},
			{"$sortArray", bson.D{{"input", empty}, {"sortBy", 1}}, "array", false},
			{"$firstN", bson.D{{"input", empty}, {"n", 1}}, "array", false},
			{"$lastN", bson.D{{"input", empty}, {"n", 1}}, "array", false},
			{"$minN", bson.D{{"input", empty}, {"n", 1}}, "array", false},
			{"$maxN", bson.D{{"input", empty}, {"n", 1}}, "array", false},
			{"$min", bson.A{0, 1}, "number", true},
			{"$max", bson.A{-1, 0}, "number", true},
			{"$objectToArray", bson.D{}, "array", true},
			{"$arrayToObject", bson.A{empty}, "object", true},
			{"$mergeObjects", bson.A{bson.D{}, bson.D{}}, "object", true},
			{"$filter", bson.D{{"input", empty}, {"cond", true}}, "array", false},
			{"$map", bson.D{{"input", empty}, {"in", "$$this"}}, "array", false},
			{"$reduce", bson.D{{"input", empty}, {"initialValue", 0}, {"in", "$$value"}}, "number", false},
		} {
			t.Run(tc.operator, func(t *testing.T) {
				var zero any = bson.D{{tc.operator, tc.args}}
				switch tc.output {
				case "array":
					zero = bson.M{"$size": zero}
				case "object":
					zero = bson.M{"$size": bson.M{"$objectToArray": zero}}
				case "boolean":
					zero = bson.M{"$cond": bson.A{zero, 0, 1}}
				}
				checkFoldTiming(t, zero, tc.folds)
			})
		}
	})

	t.Run("IndexOfArrayOperandValidation", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			args   bson.A
			filter bson.M
			code   int32
		}{
			{"constantScalar", bson.A{42, "$_id"}, bson.M{"_id": -1}, 50809},
			{"fullyConstantScalar", bson.A{42, 1}, bson.M{"_id": -1}, 40090},
			{"dynamicScalar", bson.A{"$_id", 1}, bson.M{}, 40090},
			{"negativeStart", bson.A{bson.A{1}, 1, -1}, bson.M{"_id": -1}, 40097},
			{"negativeEnd", bson.A{bson.A{1}, 1, 0, -1}, bson.M{"_id": -1}, 40097},
			{"nonintegralStart", bson.A{bson.A{1}, 1, 0.5}, bson.M{"_id": -1}, 40096},
			{"outOfRangeStart", bson.A{bson.A{1}, 1, int64(9223372036854775807)}, bson.M{"_id": -1}, 40096},
			{"outOfRangeEnd", bson.A{bson.A{1}, 1, 0, int64(2147483648)}, bson.M{"_id": -1}, 40096},
			{"boundsBeforeSearch", bson.A{bson.A{1}, bson.M{"$divide": bson.A{"$_id", 0}}, -1}, bson.M{}, 40097},
		} {
			t.Run(tc.name, func(t *testing.T) {
				projection := bson.D{{"value", bson.M{"$indexOfArray": tc.args}}}
				_, err := collection.Find(ctx, tc.filter, options.Find().SetProjection(projection))
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				_, err = collection.Aggregate(ctx, mongo.Pipeline{
					bson.D{{"$match", tc.filter}}, bson.D{{"$project", projection}},
				})
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
			})
		}
	})

	t.Run("IndexOfArrayValueComparison", func(t *testing.T) {
		projection := bson.D{
			{"_id", 0},
			{"constantNull", bson.M{"$indexOfArray": bson.A{nil, bson.M{"$divide": bson.A{"$_id", 0}}}}},
			{"arrayAndScalar", bson.M{"$indexOfArray": bson.A{bson.A{bson.A{1}, 1}, "$_id"}}},
			{"duplicateInBounds", bson.M{"$indexOfArray": bson.A{bson.A{1, 2, int64(1)}, "$_id", 1, 3}}},
			{"missingSearch", bson.M{"$indexOfArray": bson.A{bson.A{nil}, "$absent"}}},
			{"nullSearch", bson.M{"$indexOfArray": bson.A{bson.A{nil}, nil}}},
		}
		var found bson.M
		require.NoError(t, collection.FindOne(ctx, bson.M{"_id": 1}, options.FindOne().SetProjection(projection)).Decode(&found))
		require.Equal(t, bson.M{"constantNull": nil, "arrayAndScalar": int32(1), "duplicateInBounds": int32(2),
			"missingSearch": int32(-1), "nullSearch": int32(0)}, found)
	})

	t.Run("RangeMemoryLimit", func(t *testing.T) {
		projection := bson.D{{"value", bson.M{"$range": bson.A{0, 1000000000}}}}
		filter := bson.M{"_id": -1}
		_, err := collection.Find(ctx, filter, options.Find().SetProjection(projection))
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, int32(146), commandErr.Code)
		require.Contains(t, commandErr.Message, "$range would use too much memory")
		_, err = collection.Aggregate(ctx, mongo.Pipeline{
			bson.D{{"$match", filter}}, bson.D{{"$project", projection}},
		})
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, int32(146), commandErr.Code)
		require.Contains(t, commandErr.Message, "$range would use too much memory")
	})

	t.Run("SuccessfulFolds", func(t *testing.T) {
		projection := bson.D{
			{"_id", 0}, {"literal", bson.M{"$literal": divide}},
			{"null", bson.M{"$divide": bson.A{nil, 0}}},
			{"value", bson.M{"$switch": bson.M{
				"branches": bson.A{bson.M{"case": false, "then": divide}, bson.M{"case": true, "then": 7}, bson.M{"case": true, "then": divide}},
				"default":  1,
			}}},
			{"total", bson.M{"$add": bson.A{"$_id", bson.M{"$multiply": bson.A{2, 3}}}}},
			{"documentSize", bson.M{"$bsonSize": bson.M{"value": 1}}},
			{"isArray", bson.M{"$isArray": bson.A{bson.A{1, 2}}}},
			{"isNumber", bson.M{"$isNumber": "$_id"}},
			{"missingType", bson.M{"$type": "$missing"}},
			{"missingElement", bson.M{"$arrayElemAt": bson.A{bson.A{1}, -2}}},
			{"dynamicMissingElement", bson.M{"$arrayElemAt": bson.A{bson.A{1}, "$_id"}}},
			{"missingElementType", bson.M{"$type": bson.M{"$arrayElemAt": bson.A{bson.A{}, 0}}}},
			{"lastElement", bson.M{"$arrayElemAt": bson.A{bson.A{1, 2}, -1}}},
			{"array", bson.M{"$reverseArray": bson.A{bson.M{"$concatArrays": bson.A{bson.A{1}, bson.A{2}}}}}},
			{"literalDollar", bson.M{"$toString": bson.M{"$literal": "$_id"}}},
			{"dynamicFallback", bson.M{"$convert": bson.M{"input": "invalid", "to": "int", "onError": "$_id"}}},
			{"literalDollarConcat", bson.M{"$concat": bson.A{bson.M{"$literal": "$"}, "_id"}}},
			{"trimUTF8", bson.M{"$ltrim": bson.M{"input": "ääxä", "chars": "ä"}}},
			{"replaceUTF8", bson.M{"$replaceOne": bson.M{"input": "ää", "find": "ä", "replacement": "ö"}}},
			{"dynamicConcat", bson.M{"$concat": bson.A{"id=", bson.M{"$toString": "$_id"}}}},
			{"dstDayHours", bson.M{"$dateDiff": bson.M{
				"startDate": dstStart, "endDate": bson.M{"$dateAdd": bson.M{
					"startDate": dstStart, "amount": 1, "unit": "day", "timezone": "America/New_York",
				}}, "unit": "hour",
			}}},
			{"dynamicDateSubtract", bson.M{"$eq": bson.A{dstStart, bson.M{"$dateSubtract": bson.M{
				"startDate": dstEnd, "amount": "$_id", "unit": "day", "timezone": "America/New_York",
			}}}}},
			{"formattedDate", bson.M{"$dateToString": bson.M{
				"date":   bson.M{"$dateFromString": bson.M{"dateString": "2024-01-01T00:00:00Z"}},
				"format": "%Y-%m-%d", "timezone": "America/New_York",
			}}},
			{"dynamicDateFallback", bson.M{"$dateFromString": bson.M{"dateString": "invalid", "onError": "$_id"}}},
			{"longMask", bson.M{"$bitOr": bson.A{int32(-2), int64(1)}}},
			{"nullMask", bson.M{"$bitOr": bson.A{nil, 1.0}}},
			{"dynamicMask", bson.M{"$bitXor": bson.A{"$_id", bson.M{"$bitNot": int32(-4)}}}},
			{"localYear", bson.M{"$year": bson.M{"date": date, "timezone": "America/New_York"}}},
			{"isoWeekYear", bson.M{"$isoWeekYear": bson.M{"date": date, "timezone": "America/New_York"}}},
			{"dynamicHour", bson.M{"$hour": bson.M{"date": date, "timezone": bson.M{"$cond": bson.A{
				"$_id", "Asia/Kolkata", "UTC",
			}}}}},
		}
		var got bson.D
		require.NoError(t, collection.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(projection)).Decode(&got))
		require.Equal(t, bson.D{
			{"literal", bson.D{{"$divide", bson.A{int32(1), int32(0)}}}}, {"null", nil}, {"value", int32(7)}, {"total", int32(7)},
			{"documentSize", int32(16)}, {"isArray", true}, {"isNumber", true}, {"missingType", "missing"},
			{"missingElementType", "missing"}, {"lastElement", int32(2)}, {"array", bson.A{int32(2), int32(1)}},
			{"literalDollar", "$_id"}, {"dynamicFallback", int32(1)},
			{"literalDollarConcat", "$_id"}, {"trimUTF8", "xä"}, {"replaceUTF8", "öä"}, {"dynamicConcat", "id=1"},
			{"dstDayHours", int64(23)}, {"dynamicDateSubtract", true},
			{"formattedDate", "2023-12-31"}, {"dynamicDateFallback", int32(1)},
			{"longMask", int64(-1)}, {"nullMask", nil}, {"dynamicMask", int32(2)},
			{"localYear", int32(2023)}, {"isoWeekYear", int64(2023)}, {"dynamicHour", int32(5)},
		}, got)
	})
}

func TestPercentileExpressionOptimization(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	percentile := func(input, p any) bson.M {
		return bson.M{"$percentile": bson.M{"input": input, "p": p, "method": "approximate"}}
	}
	median := func(input any) bson.M {
		return bson.M{"$median": bson.M{"input": input, "method": "approximate"}}
	}
	divide := bson.M{"$divide": bson.A{1, 0}}
	for _, tc := range []struct {
		name       string
		expression any
		id         int
		want       any
		code       int32
	}{
		{"median input deferred", median(divide), 2, nil, 0},
		{"median input evaluated", median(divide), 1, nil, 2},
		{"scalar NaN remains numeric", bson.M{"$type": median(math.NaN())}, 1, "double", 0},
		{"percentile input deferred", percentile(divide, bson.A{0.5}), 2, nil, 0},
		{"percentile input evaluated", percentile(divide, bson.A{0.5}), 1, nil, 2},
		{"computed probabilities", percentile(bson.A{1, 4, 9}, bson.M{"$concatArrays": bson.A{bson.A{0}, bson.A{0.5, 1}}}), 1, bson.A{float64(1), float64(4), float64(9)}, 0},
		{"command probabilities", percentile(bson.A{1, 4, 9}, "$$levels"), 1, bson.A{float64(4)}, 0},
		{"probability initialization error", percentile("$missing", bson.A{divide}), 2, nil, 2},
		{"document dependent probabilities", percentile(divide, bson.A{"$p"}), 2, nil, 7750300},
		{"local probabilities not constant", bson.M{"$let": bson.M{"vars": bson.M{"local": bson.A{0.5}}, "in": percentile(1, "$$local")}}, 2, nil, 7750300},
		{"empty probabilities", percentile(divide, bson.A{}), 2, nil, 7750301},
		{"non-array probabilities", percentile(divide, 0.5), 2, nil, 7750301},
		{"non-numeric probability", percentile(divide, bson.A{"wrong"}), 2, nil, 7750302},
		{"out-of-range probability", percentile(divide, bson.A{1.1}), 2, nil, 7750303},
		{"deferred median input validates nested probability", median(percentile(divide, bson.A{})), 2, nil, 7750301},
		{"deferred field input validates nested probability", bson.M{"$getField": bson.M{"field": "a", "input": percentile(divide, bson.A{2})}}, 2, nil, 7750303},
		{"deferred field input keeps evaluation lazy", bson.M{"$getField": bson.M{"field": "a", "input": percentile(divide, bson.A{0.5})}}, 2, nil, 0},
		{"discarded branch validates nested probability", bson.M{"$or": bson.A{true, median(percentile(divide, bson.A{"$p"}))}}, 2, nil, 7750300},
		{"nested probability before division optimization", bson.M{"$add": bson.A{divide, median(percentile(1, bson.A{}))}}, 2, nil, 7750301},
		{"nested probability can use command variables", median(percentile(bson.A{1, 4, 9}, "$$levels")), 1, float64(4), 0},
		{"nested percentile input remains deferred", median(percentile(divide, "$$levels")), 2, nil, 0},
		{"literal percentile is preserved", bson.M{"$literal": percentile(1, bson.A{})}, 1, percentile(int32(1), bson.A{}), 0},
		{"non-object percentile", bson.M{"$percentile": bson.A{}}, 2, nil, 7436200},
		{"non-object median", bson.M{"$median": bson.A{}}, 2, nil, 7436201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"_id": tc.id}
			project := bson.M{"result": tc.expression, "_id": false}
			vars := bson.M{"levels": bson.A{0.5}}
			for _, aggregate := range []bool{false, true} {
				var cursor *mongo.Cursor
				var err error
				if aggregate {
					cursor, err = coll.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$project": project}}, options.Aggregate().SetLet(vars))
				} else {
					cursor, err = coll.Find(ctx, filter, options.Find().SetProjection(project).SetLet(vars))
				}
				var docs []bson.M
				if err == nil {
					err = cursor.All(ctx, &docs)
				}
				if tc.code != 0 {
					var commandError mongo.CommandError
					require.ErrorAs(t, err, &commandError, "aggregate=%t", aggregate)
					require.Equal(t, tc.code, commandError.Code, "aggregate=%t", aggregate)
					continue
				}
				require.NoError(t, err, "aggregate=%t", aggregate)
				if tc.want == nil {
					require.Empty(t, docs)
				} else {
					require.Equal(t, []bson.M{{"result": tc.want}}, docs)
				}
			}
		})
	}
}

func TestLetExpressionOptimization(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	let := func(vars, body any) bson.M {
		return bson.M{"$let": bson.M{"vars": vars, "in": body}}
	}
	divide := func(denominator any) bson.M {
		return bson.M{"$divide": bson.A{1, denominator}}
	}
	for _, tc := range []struct {
		name       string
		expression any
		id         int
		want       any
		code       int32
	}{
		{"empty bindings propagate constant", divide(let(bson.D{}, 0)), 2, nil, 2},
		{"empty binding array propagates constant", divide(let(bson.A{}, 0)), 2, nil, 2},
		{"binding is not substituted during optimization", let(bson.M{"v": 0}, divide("$$v")), 2, nil, 0},
		{"bound failure on matching document", let(bson.M{"v": 0}, divide("$$v")), 1, nil, 2},
		{"binding before body", bson.M{"$let": bson.D{{"in", bson.M{"$toInt": "wrong"}}, {"vars", bson.M{"v": divide(0)}}}}, 2, nil, 2},
		{"invalid body parsed before optimization", let(bson.M{"v": divide(0)}, bson.M{"$badOperator": 1}), 2, nil, 168},
		{"nested initializer reads outer scope", let(bson.M{"v": 7}, let(bson.D{{"v", 11}, {"saved", "$$v"}}, bson.A{"$$v", "$$saved"})), 1, bson.A{int32(11), int32(7)}, 0},
		{"sibling initializer is out of scope", let(bson.D{{"v", 7}, {"sibling", "$$v"}}, "$$sibling"), 2, nil, 17276},
		{"non-object specification", bson.M{"$let": bson.A{}}, 2, nil, 16874},
		{"unknown option", bson.M{"$let": bson.M{"vars": bson.M{"v": divide(0)}, "in": 1, "other": true}}, 2, nil, 16875},
		{"missing bindings", bson.M{"$let": bson.M{"in": 1}}, 2, nil, 16876},
		{"missing body before binding type", bson.M{"$let": bson.M{"vars": 1}}, 2, nil, 16877},
		{"invalid binding type", let(1, 0), 2, nil, 10065},
		{"invalid binding array name", let(bson.A{1}, 0), 2, nil, 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.M{"_id": tc.id}
			project := bson.M{"result": tc.expression, "_id": false}
			for _, aggregate := range []bool{false, true} {
				var cursor *mongo.Cursor
				var err error
				if aggregate {
					cursor, err = coll.Aggregate(ctx, bson.A{bson.M{"$match": filter}, bson.M{"$project": project}})
				} else {
					cursor, err = coll.Find(ctx, filter, options.Find().SetProjection(project))
				}
				var docs []bson.M
				if err == nil {
					err = cursor.All(ctx, &docs)
				}
				if tc.code != 0 {
					var commandError mongo.CommandError
					require.ErrorAs(t, err, &commandError, "aggregate=%t", aggregate)
					require.Equal(t, tc.code, commandError.Code, "aggregate=%t", aggregate)
					continue
				}
				require.NoError(t, err, "aggregate=%t", aggregate)
				if tc.want == nil {
					require.Empty(t, docs)
				} else {
					require.Equal(t, []bson.M{{"result": tc.want}}, docs)
				}
			}
		})
	}
}

func TestReplaceExpressionOptimization(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	for _, operator := range []string{"$replaceOne", "$replaceAll"} {
		t.Run(operator, func(t *testing.T) {
			divide := bson.M{"$divide": bson.A{1, 0}}
			for _, tc := range []struct {
				name string
				spec any
				id   int
				code int32
			}{
				{"invalid specification", "wrong", 2, 51751},
				{"unknown option before optimization", bson.D{{"input", divide}, {"unknown", true}}, 2, 51750},
				{"child syntax before later option", bson.D{{"input", bson.M{"$badOperator": 1}}, {"unknown", true}}, 2, 168},
				{"earlier option before child syntax", bson.D{{"unknown", true}, {"input", bson.M{"$badOperator": 1}}}, 2, 51750},
				{"input optimized before find", bson.D{{"find", bson.M{"$toInt": "wrong"}}, {"input", divide}, {"replacement", "c"}}, 2, 2},
				{"missing find before optimization", bson.M{"input": divide, "replacement": "c"}, 2, 51748},
				{"constant operand error", bson.M{"input": "a", "find": divide, "replacement": "c"}, 2, 2},
				{"deferred type check with no match", bson.M{"input": 1, "find": "a", "replacement": "c"}, 2, 0},
				{"deferred type check with match", bson.M{"input": 1, "find": "a", "replacement": "c"}, 1, 51746},
			} {
				t.Run(tc.name, func(t *testing.T) {
					query := bson.M{"_id": tc.id}
					projection := bson.M{"result": bson.M{operator: tc.spec}, "_id": false}
					for _, aggregate := range []bool{false, true} {
						var cursor *mongo.Cursor
						var err error
						if aggregate {
							cursor, err = coll.Aggregate(ctx, bson.A{bson.M{"$match": query}, bson.M{"$project": projection}})
						} else {
							cursor, err = coll.Find(ctx, query, options.Find().SetProjection(projection))
						}
						var docs []bson.M
						if err == nil {
							err = cursor.All(ctx, &docs)
						}
						if tc.code == 0 {
							require.NoError(t, err, "aggregate=%t", aggregate)
							require.Empty(t, docs)
						} else {
							var commandError mongo.CommandError
							require.ErrorAs(t, err, &commandError, "aggregate=%t", aggregate)
							require.Equal(t, tc.code, commandError.Code, "aggregate=%t", aggregate)
						}
					}
				})
			}
		})
	}
}

func TestLogicalExpressionConstantFolding(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	decimalZero, err := primitive.ParseDecimal128("-0E-22")
	require.NoError(t, err)
	decimalNaN, err := primitive.ParseDecimal128("NaN")
	require.NoError(t, err)
	stamp := primitive.Timestamp{T: math.MaxUint32, I: math.MaxUint32}
	dateEquals := func(input any, ms int64) bson.M {
		return bson.M{"$eq": bson.A{bson.M{"$toDate": input}, primitive.DateTime(ms)}}
	}
	_, err = coll.InsertOne(ctx, bson.M{"_id": 1, "zero": 0, "text": "value", "decimalZero": decimalZero, "stamp": stamp, "millis": int32(1234), "overflow": float64(1 << 63)})
	require.NoError(t, err)

	perDocumentError := bson.M{"$divide": bson.A{1, "$zero"}}
	constantError := bson.M{"$divide": bson.A{1, 0}}
	for _, tc := range []struct {
		name       string
		expression any
		id         int
		want       bool
		code       int32
	}{
		{"DateConversionTimestamp", dateEquals("$stamp", 4294967295000), 1, true, 0},
		{"DateConversionTimestampConstant", dateEquals(stamp, 4294967295000), 1, true, 0},
		{"DateConversionTimestampEpoch", dateEquals(primitive.Timestamp{I: 17}, 0), 1, true, 0},
		{"DateConversionInt", bson.M{"$toDate": int32(1234)}, 2, false, 241},
		{"DateConversionIntField", bson.M{"$toDate": "$millis"}, 1, false, 241},
		{"DateConversionLong", dateEquals(int64(1234), 1234), 1, true, 0},
		{"DateConversionFraction", dateEquals(-1234.99, -1234), 1, true, 0},
		{"DateConversionMinimum", dateEquals(float64(-1<<63), math.MinInt64), 1, true, 0},
		{"DateConversionLargestDouble", dateEquals(math.Nextafter(1<<63, 0), math.MaxInt64-1023), 1, true, 0},
		{"DateConversionNaN", bson.M{"$toDate": math.NaN()}, 2, false, 241},
		{"DateConversionInfinity", bson.M{"$toDate": math.Inf(1)}, 2, false, 241},
		{"DateConversionOverflow", bson.M{"$toDate": float64(1 << 63)}, 2, false, 241},
		{"DateConversionUnderflow", bson.M{"$toDate": math.Nextafter(-1<<63, math.Inf(-1))}, 2, false, 241},
		{"DateConversionFallback", bson.M{"$convert": bson.M{"to": "date", "input": "$overflow", "onError": true}}, 1, true, 0},
		{"DateConversionGeneric", bson.M{"$eq": bson.A{bson.M{"$convert": bson.M{"to": "date", "input": "$stamp"}}, primitive.DateTime(4294967295000)}}, 1, true, 0},
		{"ConvertOrderInputTo", bson.M{"$convert": bson.D{{"to", constantError}, {"input", bson.M{"$toInt": "bad"}}}}, 2, false, 241},
		{"ConvertOrderToInput", bson.M{"$convert": bson.D{{"input", constantError}, {"to", bson.M{"$toInt": "bad"}}}}, 2, false, 2},
		{"ConvertOrderErrorNull", bson.M{"$convert": bson.D{{"onNull", constantError}, {"onError", bson.M{"$toInt": "bad"}}, {"input", 1}, {"to", "int"}}}, 2, false, 241},
		{"ConvertOrderFormatInput", bson.M{"$convert": bson.D{{"format", constantError}, {"input", bson.M{"$toInt": "bad"}}, {"to", "int"}}}, 2, false, 241},
		{"ConvertOrderFormatError", bson.M{"$convert": bson.D{{"onError", constantError}, {"format", bson.M{"$toInt": "bad"}}, {"input", 1}, {"to", "int"}}}, 2, false, 241},
		{"ConvertOrderToFormat", bson.M{"$convert": bson.D{{"format", constantError}, {"to", bson.M{"$toInt": "bad"}}, {"input", 1}}}, 2, false, 241},
		{"ConvertOrderUnknownFirst", bson.M{"$convert": bson.D{{"other", true}, {"input", bson.M{"$unknown": 1}}}}, 2, false, 9},
		{"ConvertOrderArray", bson.M{"$convert": bson.A{bson.M{"input": 1, "to": "int"}}}, 2, false, 9},
		{"ConvertOrderParse", bson.M{"$convert": bson.D{{"input", bson.M{"$unknown": 1}}, {"other", true}}}, 2, false, 168},
		{"ConversionIntOverflow", bson.M{"$toInt": int64(2147483648)}, 2, false, 241},
		{"ConversionLongParse", bson.M{"$toLong": "$text"}, 1, false, 241},
		{"ConversionDoubleParse", bson.M{"$toDouble": "wrong"}, 2, false, 241},
		{"ConversionInvalidDate", bson.M{"$toDate": "wrong"}, 2, false, 241},
		{"ConversionInvalidObjectID", bson.M{"$toObjectId": "wrong"}, 2, false, 241},
		{"ConversionFallback", bson.M{"$convert": bson.M{"to": "int", "input": "$text", "onError": true}}, 1, true, 0},
		{"CondMissingIf", bson.M{"$cond": bson.M{"then": true, "else": false}}, 2, false, 17080},
		{"CondMissingThen", bson.M{"$cond": bson.M{"if": true, "else": false}}, 2, false, 17081},
		{"CondMissingElse", bson.M{"$cond": bson.M{"if": true, "then": true}}, 2, false, 17082},
		{"CondUnknown", bson.M{"$cond": bson.M{"if": true, "then": true, "else": false, "other": 1}}, 2, false, 17083},
		{"CondInvalidFirst", bson.M{"$cond": bson.D{{"else", bson.M{"$bad": 1}}, {"other", 1}}}, 2, false, 168},
		{"CondUnknownFirst", bson.M{"$cond": bson.D{{"other", 1}, {"else", bson.M{"$bad": 1}}}}, 2, false, 17083},
		{"CondArrayOfOneObject", bson.M{"$cond": bson.A{bson.M{"if": true, "then": true, "else": false}}}, 2, false, 16020},
		{"CondArrayArity", bson.M{"$cond": bson.A{true, constantError}}, 2, false, 16020},
		{"CondInvalidTail", bson.M{"$cond": bson.A{true, true, bson.M{"$bad": 1}}}, 2, false, 168},
		{"CondOptimizeIfFirst", bson.M{"$cond": bson.D{{"else", constantError}, {"then", true}, {"if", bson.M{"$toInt": "wrong"}}}}, 2, false, 241},
		{"CondOptimizeThenFirst", bson.M{"$cond": bson.D{{"else", constantError}, {"then", bson.M{"$toInt": "wrong"}}, {"if", false}}}, 2, false, 241},
		{"CondLazyBranch", bson.M{"$cond": bson.D{{"else", perDocumentError}, {"if", "$text"}, {"then", true}}}, 1, true, 0},
		{"CondFalseBranch", bson.M{"$cond": bson.A{"$zero", perDocumentError, false}}, 1, false, 0},
		{"IfNullNoInputs", bson.M{"$ifNull": bson.A{}}, 2, false, 1257300},
		{"IfNullNoFallback", bson.M{"$ifNull": bson.A{"$text"}}, 2, false, 1257300},
		{"IfNullArityBeforeOptimization", bson.M{"$ifNull": bson.A{constantError}}, 2, false, 1257300},
		{"IfNullDynamicFirst", bson.M{"$ifNull": bson.A{"$missing", nil, primitive.Undefined{}, false, perDocumentError}}, 1, false, 0},
		{"IfNullKeepsDynamic", bson.M{"$ifNull": bson.A{"$missing", nil, bson.M{"$eq": bson.A{"$zero", 1}}, true}}, 1, false, 0},
		{"IfNullOptimizesTail", bson.M{"$ifNull": bson.A{"$missing", false, constantError}}, 2, false, 2},
		{"IfNullParsesTail", bson.M{"$ifNull": bson.A{true, bson.M{"$unknown": 1}}}, 2, false, 168},
		{"AndDominated", bson.M{"$and": bson.A{perDocumentError, nil}}, 1, false, 0},
		{"OrDominated", bson.M{"$or": bson.A{perDocumentError, 1}}, 1, true, 0},
		{"NestedAndDominated", bson.M{"$and": bson.A{perDocumentError, bson.M{"$and": bson.A{"$text", false}}}}, 1, false, 0},
		{"AndFoldedMissingDominates", bson.M{"$and": bson.A{perDocumentError, bson.M{"$arrayElemAt": bson.A{bson.A{}, 0}}}}, 1, false, 0},
		{"DecimalZeroDominates", bson.M{"$and": bson.A{perDocumentError, decimalZero}}, 1, false, 0},
		{"DecimalNaNDominates", bson.M{"$or": bson.A{perDocumentError, decimalNaN}}, 1, true, 0},
		{"DecimalZeroInDocument", bson.M{"$not": bson.A{"$decimalZero"}}, 1, true, 0},
		{"AndCoercesRemainingOperand", bson.M{"$and": bson.A{"$text", 7}}, 1, true, 0},
		{"OrCoercesRemainingOperand", bson.M{"$or": bson.A{"$missing", nil}}, 1, false, 0},
		{"AndEmpty", bson.M{"$and": bson.A{}}, 1, true, 0},
		{"OrEmpty", bson.M{"$or": bson.A{}}, 1, false, 0},
		{"AndStillParsesDiscardedChildren", bson.M{"$and": bson.A{false, bson.M{"$nope": "$text"}}}, 2, false, 168},
		{"OrStillParsesDiscardedChildren", bson.M{"$or": bson.A{true, bson.M{"$cond": bson.A{
			true, "$text", bson.M{"$nope": 1},
		}}}}, 2, false, 168},
		{"AndStillOptimizesChildren", bson.M{"$and": bson.A{false, constantError}}, 2, false, 2},
		{"OrStillOptimizesChildren", bson.M{"$or": bson.A{true, constantError}}, 2, false, 2},
		{"NotConstantPropagates", bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{
			bson.M{"$not": bson.A{true}}, "$zero", 0,
		}}}}, 2, false, 2},
		{"AndConstantPropagates", bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{
			bson.M{"$and": bson.A{perDocumentError, false}}, 1, 0,
		}}}}, 2, false, 2},
		{"OrConstantPropagates", bson.M{"$divide": bson.A{1, bson.M{"$cond": bson.A{
			bson.M{"$or": bson.A{perDocumentError, true}}, 0, 1,
		}}}}, 2, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projection := bson.M{"result": tc.expression, "_id": false}
			for _, aggregate := range []bool{false, true} {
				var docs []bson.M
				var cursor *mongo.Cursor
				var err error
				if aggregate {
					cursor, err = coll.Aggregate(ctx, bson.A{
						bson.M{"$match": bson.M{"_id": tc.id}},
						bson.M{"$project": projection},
					})
				} else {
					cursor, err = coll.Find(ctx, bson.M{"_id": tc.id}, options.Find().SetProjection(projection))
				}
				if err == nil {
					err = cursor.All(ctx, &docs)
				}
				if tc.code != 0 {
					var commandError mongo.CommandError
					require.ErrorAs(t, err, &commandError, "aggregate=%t", aggregate)
					require.Equal(t, tc.code, commandError.Code)
					continue
				}
				require.NoError(t, err, "aggregate=%t", aggregate)
				require.Equal(t, []bson.M{{"result": tc.want}}, docs)
			}
		})
	}
}

func TestPercentileOptions(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"v": 1})
	require.NoError(t, err)
	for _, tc := range []struct {
		op                      string
		arg                     any
		expression, accumulator int32
	}{
		{"$median", 1, 7436201, 7436100},
		{"$median", bson.D{{"input", 1}, {"input", 2}, {"method", "approximate"}}, 40413, 40413},
		{"$percentile", 1, 7436200, 7429703},
		{"$median", bson.M{}, 40414, 40414},
		{"$percentile", bson.M{"input": 1, "method": "approximate"}, 40414, 40414},
		{"$median", bson.M{"input": 1, "method": nil}, 40414, 40414},
		{"$percentile", bson.M{"method": 1}, 14, 14},
		{"$median", bson.M{"method": "approximate", "input": 1, "p": bson.A{0.5}}, 40415, 40415},
		{"$percentile", bson.D{{"other", 0}, {"method", "bad"}}, 40415, 40415},
		{"$percentile", bson.D{{"method", "bad"}, {"other", 0}}, 2, 2},
		{"$percentile", bson.M{"input": nil, "method": "approximate", "p": nil}, 7750301, 7750301},
		{"$median", bson.M{"input": nil, "method": "approximate"}, 0, 0},
		{"$percentile", bson.M{"input": "$v", "method": "approximate", "p": bson.A{0.5}}, 0, 0},
	} {
		expr := bson.M{tc.op: tc.arg}
		for i, stage := range []bson.M{
			{"$project": bson.M{"x": expr}},
			{"$group": bson.M{"_id": nil, "x": expr}},
			{"$setWindowFields": bson.M{"output": bson.M{"x": expr}}},
		} {
			want := tc.accumulator
			if i == 0 {
				want = tc.expression
			}
			cur, err := c.Aggregate(ctx, []bson.M{stage})
			var rows []bson.M
			if err == nil {
				err = cur.All(ctx, &rows)
			}
			if want == 0 {
				require.NoError(t, err, "%v", stage)
				require.Len(t, rows, 1)
				require.Contains(t, rows[0], "x")
				continue
			}
			var cmd mongo.CommandError
			require.ErrorAs(t, err, &cmd, "%v", stage)
			require.Equal(t, want, cmd.Code, "%v: %v", stage, err)
		}
	}
}

func TestQueryProjectionArrayDestinations(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{
		"rows":  bson.A{bson.M{"v": 1}, bson.M{"v": 2}, bson.A{3}},
		"empty": bson.A{bson.A{}, bson.A{}}, "zero": 0,
	})
	require.NoError(t, err)
	divide := bson.M{"$divide": bson.A{1, "$zero"}}
	for _, key := range []string{"empty.x", "rows.x"} {
		t.Run(key, func(t *testing.T) {
			fields := bson.M{"rows.sample": bson.M{"$rand": bson.M{}}, "rows.values": "$rows.v", key: divide}
			var result bson.M
			err := c.FindOne(ctx, bson.M{}, options.FindOne().SetProjection(fields)).Decode(&result)
			if key == "rows.x" {
				var serverErr mongo.ServerError
				require.ErrorAs(t, err, &serverErr)
				require.True(t, serverErr.HasErrorCode(2))
				return
			}
			require.NoError(t, err)
			require.Equal(t, bson.A{bson.A{}, bson.A{}}, result["empty"])
			rows := result["rows"].(bson.A)
			require.Len(t, rows, 3)
			samples := make(map[float64]bool)
			for _, item := range []any{rows[0], rows[1], rows[2].(bson.A)[0]} {
				row := item.(bson.M)
				require.Equal(t, bson.A{int32(1), int32(2)}, row["values"])
				samples[row["sample"].(float64)] = true
			}
			require.Len(t, samples, 3)
		})
	}
}

func TestQuerySliceProjection(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	all := bson.A{"a", "b", "c", "d"}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "items": all, "keep": true})
	require.NoError(t, err)
	decimal := func(s string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(s)
		require.NoError(t, err)
		return d
	}
	for _, tc := range []struct {
		name     string
		arg      any
		want     bson.A
		computed bool
		code     int
	}{
		{"Double", 1.9, all[:1], false, 0},
		{"Tail", -1.9, all[3:], false, 0},
		{"DecimalEven", decimal("2.5"), all[:2], false, 0},
		{"DecimalOdd", decimal("-1.5"), all[2:], false, 0},
		{"DecimalExact", decimal("2.500000000000000000000000000000001"), all[:3], false, 0},
		{"DecimalHuge", decimal("1E500"), all, false, 0},
		{"NaN", math.NaN(), all[:0], false, 0},
		{"Infinity", math.Inf(-1), all, false, 0},
		{"Mixed", bson.A{1.8, decimal("1.9")}, all[1:3], false, 0},
		{"Expression", bson.A{"$items", -2}, all[2:], true, 0},
		{"Three", bson.A{"$items", 1, 2}, all[1:3], true, 0},
		{"BadArity", bson.A{1}, nil, false, 28667},
		{"ZeroLimit", bson.A{1, 0}, nil, false, 28724},
		{"BadType", "bad", nil, false, 28667},
		{"MinLong", int64(math.MinInt64), all, false, 0},
		{"MaxLimit", bson.A{1, int64(math.MaxInt64)}, all[1:], false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.M
			err := c.FindOne(ctx, bson.M{}, options.FindOne().SetProjection(bson.M{"items": bson.M{"$slice": tc.arg}})).Decode(&got)
			if tc.code != 0 {
				var ce mongo.ServerError
				require.ErrorAs(t, err, &ce)
				require.True(t, ce.HasErrorCode(tc.code), "%v", err)
				return
			}
			require.NoError(t, err)
			want := bson.M{"_id": int32(1), "items": tc.want}
			if !tc.computed {
				want["keep"] = true
			}
			require.Equal(t, want, got)
		})
	}
}

func TestQuerySliceProjectionNested(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	nested := bson.A{bson.M{"b": bson.A{"c", "d"}}}
	first := bson.M{"b": bson.A{"a"}, "c": true}
	only := bson.M{"b": bson.A{"a"}}
	scalar := bson.M{"b": "x"}
	sibling := bson.M{"c": true}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "keep": true, "a": bson.A{
		bson.M{"b": bson.A{"a", "b"}, "c": true}, false, nil, nested, scalar, sibling,
	}})
	require.NoError(t, err)
	slice := bson.M{"$slice": 1}
	for _, tc := range []struct {
		name   string
		fields bson.D
		rows   bson.A
		keep   bool
	}{
		{"Alone", bson.D{{"a.b", slice}}, bson.A{first, false, nil, nested, scalar, sibling}, true},
		{"Include", bson.D{{"a.b", slice}, {"keep", 1}}, bson.A{only, nested, scalar, bson.M{}}, true},
		{"Sibling", bson.D{{"a.c", 1}, {"a.b", slice}}, bson.A{first, nested, scalar, sibling}, false},
		{"Exclude", bson.D{{"a.b", slice}, {"a.c", 0}}, bson.A{only, false, nil, nested, scalar, bson.M{}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got bson.M
			require.NoError(t, c.FindOne(ctx, bson.M{}, options.FindOne().SetProjection(tc.fields)).Decode(&got))
			want := bson.M{"_id": int32(1), "a": tc.rows}
			if tc.keep {
				want["keep"] = true
			}
			require.Equal(t, want, got)
		})
	}
}
