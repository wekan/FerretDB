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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/FerretDB/FerretDB/integration/shareddata"
)

func TestAggregateAddFieldsErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		pipeline bson.A // required, aggregation pipeline stages

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
		skip       string              // optional, skip test with a specified reason
	}{
		"NotDocument": {
			pipeline: bson.A{
				bson.D{{"$addFields", "not-document"}},
			},
			err: &mongo.CommandError{
				Code:    40272,
				Name:    "Location40272",
				Message: "$addFields specification stage must be an object, got string",
			},
			altMessage: "$addFields specification stage must be an object, got string",
		},
		"InvalidFieldPath": {
			pipeline: bson.A{
				bson.D{{"$addFields", bson.D{{"$foo", "v"}}}},
			},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "Invalid $addFields :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$foo'.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			_, err := collection.Aggregate(ctx, tc.pipeline)

			if tc.altMessage != "" {
				AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
				return
			}

			AssertEqualCommandError(t, *tc.err, err)
		})
	}
}

func TestAggregateGroupErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct {
		pipeline bson.A // required, aggregation pipeline stages

		err        *mongo.CommandError // required, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
	}{
		"UnaryOperatorSum": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{{"sum", bson.D{{"$sum", bson.A{}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    40237,
				Name:    "Location40237",
				Message: "The $sum accumulator is a unary operator",
			},
			altMessage: "The $sum accumulator is a unary operator",
		},
		"TypeEmpty": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{{"v", bson.D{}}}}},
			},
			err: &mongo.CommandError{
				Code:    40234,
				Name:    "Location40234",
				Message: "The field 'v' must be an accumulator object",
			},
		},
		"TwoOperators": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{{"_id", bson.D{{"$type", int32(42)}, {"$op", int32(42)}}}}}},
			},
			err: &mongo.CommandError{
				Code:    15983,
				Name:    "Location15983",
				Message: "An object representing an expression must have exactly one field: { $type: 42, $op: 42 }",
			},
			altMessage: "An object representing an expression must have exactly one field",
		},
		"TypeInvalidLen": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{{"_id", bson.D{{"$type", bson.A{"foo", "bar"}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Expression $type takes exactly 1 arguments. 2 were passed in.",
			},
		},
		"NonExistentOperator": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{{"_id", bson.D{{"$non-existent", "foo"}}}}}},
			},
			err: &mongo.CommandError{
				Code:    168,
				Name:    "InvalidPipelineOperator",
				Message: "Unrecognized expression '$non-existent'",
			},
		},
		"SumEmptyExpression": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"$sum", "$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    16872,
				Name:    "Location16872",
				Message: "'$' by itself is not a valid FieldPath",
			},
		},
		"SumEmptyVariable": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"$sum", "$$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "empty variable names are not allowed",
			},
		},
		"SumDollarVariable": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"$sum", "$$$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "'$' starts with an invalid character for a user variable name",
			},
		},
		"RecursiveNonExistentOperator": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{{"_id", bson.D{{"$type", bson.D{{"$non-existent", "foo"}}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    168,
				Name:    "InvalidPipelineOperator",
				Message: "Unrecognized expression '$non-existent'",
			},
		},
		"IDExpressionDuplicateFields": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{
						{"v", "$v"},
						{"v", "$non-existent"},
					}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    16406,
				Name:    "Location16406",
				Message: "duplicate field name specified in object literal: { v: \"$v\", v: \"$non-existent\" }",
			},
		},
		"IDExpressionEmptyPath": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"v", "$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    16872,
				Name:    "Location16872",
				Message: "'$' by itself is not a valid FieldPath",
			},
		},
		"IDExpressionEmptyVariable": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"v", "$$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "empty variable names are not allowed",
			},
		},
		"IDExpressionInvalidVariable$": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"v", "$$$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "'$' starts with an invalid character for a user variable name",
			},
		},
		"IDExpressionInvalidVariable$s": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"v", "$$$s"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "'$s' starts with an invalid character for a user variable name",
			},
			altMessage: "'$' starts with an invalid character for a user variable name",
		},
		"IDExpressionNonExistingVariable": {
			pipeline: bson.A{
				bson.D{{"$group", bson.D{
					{"_id", bson.D{{"v", "$$s"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    17276,
				Name:    "Location17276",
				Message: "Use of undefined variable: s",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			res, err := collection.Aggregate(ctx, tc.pipeline)

			assert.Nil(t, res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestAggregateProjectErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct {
		pipeline bson.A // required, aggregation pipeline stages

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
		skip       string              // optional, skip test with a specified reason
	}{
		"EmptyPipeline": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{}}},
			},
			err: &mongo.CommandError{
				Code:    51272,
				Name:    "Location51272",
				Message: "Invalid $project :: caused by :: projection specification must have at least one field",
			},
		},
		"EmptyNestedProjectionField": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v", bson.D{{"nested", bson.D{}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    51270,
				Name:    "Location51270",
				Message: "Invalid $project :: caused by :: Invalid empty sub-projection: nested",
			},
		},
		"TrailingDot": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v.", true}}}},
			},
			err: &mongo.CommandError{
				Code:    40353,
				Name:    "Location40353",
				Message: "Invalid $project :: caused by :: FieldPath must not end with a '.'.",
			},
		},
		"InvalidPathBeforeFolding": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v..d", bson.D{{"$divide", bson.A{1, 0}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "Invalid $project :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not be empty strings.",
			},
		},
		"EmptyKey": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"", true}}}},
			},
			err: &mongo.CommandError{
				Code: 40352,
				Name: "Location40352",
				Message: "Invalid $project :: caused by :: " +
					"FieldPath cannot be constructed with empty string",
			},
		},
		"EmptyPath": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v..d", true}}}},
			},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "Invalid $project :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not be empty strings.",
			},
		},
		"ExcludeInclude": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"foo", false}, {"bar", true}}}},
			},
			err: &mongo.CommandError{
				Code:    31253,
				Name:    "Location31253",
				Message: "Invalid $project :: caused by :: Cannot do inclusion on field bar in exclusion projection",
			},
			altMessage: "Cannot do inclusion on field bar in exclusion projection",
		},
		"IncludeExclude": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"foo", true}, {"bar", false}}}},
			},
			err: &mongo.CommandError{
				Code:    31254,
				Name:    "Location31254",
				Message: "Invalid $project :: caused by :: Cannot do exclusion on field bar in inclusion projection",
			},
			altMessage: "Cannot do exclusion on field bar in inclusion projection",
		},
		"PositionalOperatorMultiple": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v.$.foo.$", true}}}},
			},
			err: &mongo.CommandError{
				Code: 31324,
				Name: "Location31324",
				Message: "Invalid $project :: caused by :: " +
					"Cannot use positional projection in aggregation projection",
			},
		},
		"PositionalOperatorMiddle": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v.$.foo", true}}}},
			},
			err: &mongo.CommandError{
				Code: 31394,
				Name: "Location31394",
				Message: "Invalid $project :: caused by :: " +
					"As of 4.4, it's illegal to specify positional operator " +
					"in the middle of a path.Positional projection may only be " +
					"used at the end, for example: a.b.$. If the query previously " +
					"used a form like a.b.$.d, remove the parts following the '$' and " +
					"the results will be equivalent.",
			},
			altMessage: "Invalid $project :: caused by :: " +
				"Positional projection may only be used at the end, " +
				"for example: a.b.$. If the query previously used a form " +
				"like a.b.$.d, remove the parts following the '$' and " +
				"the results will be equivalent.",
		},
		"PositionalOperatorWrongLocations": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"$.v.$.foo", true}}}},
			},
			err: &mongo.CommandError{
				Code: 31394,
				Name: "Location31394",
				Message: "Invalid $project :: caused by :: " +
					"As of 4.4, it's illegal to specify positional operator " +
					"in the middle of a path.Positional projection may only be " +
					"used at the end, for example: a.b.$. If the query previously " +
					"used a form like a.b.$.d, remove the parts following the '$' and " +
					"the results will be equivalent.",
			},
			altMessage: "Invalid $project :: caused by :: " +
				"Positional projection may only be used at the end, " +
				"for example: a.b.$. If the query previously used a form " +
				"like a.b.$.d, remove the parts following the '$' and " +
				"the results will be equivalent.",
		},
		"PositionalOperatorEmptyPath": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v..$", true}}}},
			},
			err: &mongo.CommandError{
				Code: 31324,
				Name: "Location31324",
				Message: "Invalid $project :: caused by :: " +
					"Cannot use positional projection in aggregation projection",
			},
		},
		"PositionalOperatorDollarKey": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"$", true}}}},
			},
			err: &mongo.CommandError{
				Code: 16410,
				Name: "Location16410",
				Message: "Invalid $project :: caused by :: " +
					"Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$'.",
			},
		},
		"PositionalOperatorDollarInKey": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"$v", true}}}},
			},
			err: &mongo.CommandError{
				Code: 16410,
				Name: "Location16410",
				Message: "Invalid $project :: caused by :: " +
					"Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$v'.",
			},
		},
		"PositionalOperatorDollarPrefix": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"$.foo", true}}}},
			},
			err: &mongo.CommandError{
				Code: 16410,
				Name: "Location16410",
				Message: "Invalid $project :: caused by :: " +
					"Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$'.",
			},
		},
		"PositionalOperatorDotDollarInKey": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v.$foo", true}}}},
			},
			err: &mongo.CommandError{
				Code: 16410,
				Name: "Location16410",
				Message: "Invalid $project :: caused by :: " +
					"Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$foo'.",
			},
		},
		"PositionalOperatorPrefixSuffix": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"$.v.$", true}}}},
			},
			err: &mongo.CommandError{
				Code: 31324,
				Name: "Location31324",
				Message: "Invalid $project :: caused by :: " +
					"Cannot use positional projection in aggregation projection",
			},
		},
		"PositionalOperatorExclusion": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v.$", false}}}},
			},
			err: &mongo.CommandError{
				Code: 31324,
				Name: "Location31324",
				Message: "Invalid $project :: caused by :: " +
					"Cannot use positional projection in aggregation projection",
			},
		},
		"ProjectPositionalOperator": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v.$", true}}}},
			},
			err: &mongo.CommandError{
				Code:    31324,
				Name:    "Location31324",
				Message: "Invalid $project :: caused by :: Cannot use positional projection in aggregation projection",
			},
		},
		"ProjectTypeEmpty": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v", bson.D{}}}}},
			},
			err: &mongo.CommandError{
				Code:    51270,
				Name:    "Location51270",
				Message: "Invalid $project :: caused by :: Invalid empty sub-projection: v",
			},
		},
		"ProjectTwoOperators": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v", bson.D{{"$type", int32(42)}, {"$op", int32(42)}}}}}},
			},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "Invalid $project :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$type'.",
			},
		},
		"ProjectTypeInvalidLen": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v", bson.D{{"$type", bson.A{"foo", "bar"}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Invalid $project :: caused by :: Expression $type takes exactly 1 arguments. 2 were passed in.",
			},
		},
		"ProjectNonExistentOperator": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v", bson.D{{"$non-existent", "foo"}}}}}},
			},
			altMessage: "Invalid $project :: caused by :: Unrecognized expression '$non-existent'",
			err: &mongo.CommandError{
				Code:    31325,
				Name:    "Location31325",
				Message: "Invalid $project :: caused by :: Unknown expression $non-existent",
			},
		},
		"ProjectRecursiveNonExistentOperator": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{{"v", bson.D{{"$type", bson.D{{"$non-existent", "foo"}}}}}}}},
			},
			err: &mongo.CommandError{
				Code:    168,
				Name:    "InvalidPipelineOperator",
				Message: "Invalid $project :: caused by :: Unrecognized expression '$non-existent'",
			},
		},
		"SumEmptyExpression": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{
					{"sum", bson.D{{"$sum", "$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    16872,
				Name:    "Location16872",
				Message: "Invalid $project :: caused by :: '$' by itself is not a valid FieldPath",
			},
		},
		"SumEmptyVariable": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{
					{"sum", bson.D{{"$sum", "$$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Invalid $project :: caused by :: empty variable names are not allowed",
			},
		},
		"SumDollarVariable": {
			pipeline: bson.A{
				bson.D{{"$project", bson.D{
					{"sum", bson.D{{"$sum", "$$$"}}},
				}}},
			},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Invalid $project :: caused by :: '$' starts with an invalid character for a user variable name",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			_, err := collection.Aggregate(ctx, tc.pipeline)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestAggregateProjectPermittedDollarPaths(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "price$": 2})
	require.NoError(t, err)

	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$set": bson.M{"metadata.$recordId": "value"}},
		bson.M{"$project": bson.M{"_id": 0, "price$": 1, "metadata.$recordId": 1}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"price$": int32(2), "metadata": bson.M{"$recordId": "value"}}}, rows)
}

func TestAggregateProject(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t, shareddata.Scalars)

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		pipeline bson.A // required, aggregation pipeline stages

		res  []bson.D // required, expected response
		skip string   // optional, skip test with a specified reason
	}{
		"IDFalseValueTrue": {
			pipeline: bson.A{
				bson.D{{"$match", bson.D{{"_id", "int32"}}}},
				bson.D{{"$project", bson.D{{"_id", false}, {"v", true}}}},
			},
			res: []bson.D{{{"v", int32(42)}}},
		},
		"ValueTrueIDFalse": {
			pipeline: bson.A{
				bson.D{{"$match", bson.D{{"_id", "int32"}}}},
				bson.D{{"$project", bson.D{{"v", true}, {"_id", false}}}},
			},
			res: []bson.D{{{"v", int32(42)}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.res, "res must not be nil")

			cursor, err := collection.Aggregate(ctx, tc.pipeline)
			require.NoError(t, err)
			defer cursor.Close(ctx)

			var res []bson.D
			err = cursor.All(ctx, &res)
			require.NoError(t, err)
			require.Equal(t, tc.res, res)
		})
	}
}

func TestAggregateAddedFieldPathValidation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	for _, stage := range []string{"$addFields", "$set"} {
		t.Run(stage, func(t *testing.T) {
			for _, tc := range []struct {
				name, path, detail string
				code               int32
			}{
				{"Empty", "", "FieldPath cannot be constructed with empty string", 40352},
				{"TrailingDot", "a.", "FieldPath must not end with a '.'.", 40353},
				{"LeadingDot", ".a", "FieldPath field names may not be empty strings.", 15998},
				{"EmptyComponent", "a..b", "FieldPath field names may not be empty strings.", 15998},
				{"DollarComponent", "a.$invalid.b", "FieldPath field names may not start with '$', given '$invalid'.", 16410},
				{"DepthLimit", strings.Repeat("a.", 200) + "b", "FieldPath is too long", 15},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, err := collection.Aggregate(ctx, bson.A{
						bson.M{"$match": bson.M{"_id": 0}},
						bson.M{stage: bson.M{tc.path: bson.M{"$divide": bson.A{1, 0}}}},
					})
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
					if tc.name == "DepthLimit" {
						require.Equal(t, "Overflow", commandErr.Name)
					}
					require.Contains(t, commandErr.Message, "Invalid "+stage+" :: caused by :: ")
					require.Contains(t, commandErr.Message, tc.detail)
				})
			}

			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{stage: bson.M{"metadata.$recordId": "value"}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Len(t, rows, 1)
			require.Equal(t, bson.M{"$recordId": "value"}, rows[0]["metadata"])
		})
	}
}

func TestAggregateSetErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		pipeline bson.A // required, aggregation pipeline stages

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
		skip       string              // optional, skip test with a specified reason
	}{
		"NotDocument": {
			pipeline: bson.A{
				bson.D{{"$set", "not-document"}},
			},
			err: &mongo.CommandError{
				Code:    40272,
				Name:    "Location40272",
				Message: "$set specification stage must be an object, got string",
			},
			altMessage: "$set specification stage must be an object, got string",
		},
		"InvalidFieldPath": {
			pipeline: bson.A{
				bson.D{{"$set", bson.D{{"$foo", "v"}}}},
			},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "Invalid $set :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$foo'.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			_, err := collection.Aggregate(ctx, tc.pipeline)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestAggregateUnsetErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		pipeline bson.A // required, aggregation pipeline stages

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
		skip       string              // optional, skip test with a specified reason
	}{
		"EmptyString": {
			pipeline: bson.A{
				bson.D{{"$unset", ""}},
			},
			err: &mongo.CommandError{
				Code:    40352,
				Name:    "Location40352",
				Message: "Invalid $unset :: caused by :: FieldPath cannot be constructed with empty string",
			},
		},
		"InvalidType": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.D{}}},
			},
			err: &mongo.CommandError{
				Code:    31002,
				Name:    "Location31002",
				Message: "$unset specification must be a string or an array",
			},
		},
		"PathEmptyKey": {
			pipeline: bson.A{
				bson.D{{"$unset", "v..foo"}},
			},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "Invalid $unset :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not be empty strings.",
			},
		},
		"PathEmptySuffixKey": {
			pipeline: bson.A{
				bson.D{{"$unset", "v."}},
			},
			err: &mongo.CommandError{
				Code:    40353,
				Name:    "Location40353",
				Message: "Invalid $unset :: caused by :: FieldPath must not end with a '.'.",
			},
		},
		"PathEmptyPrefixKey": {
			pipeline: bson.A{
				bson.D{{"$unset", ".v"}},
			},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "Invalid $unset :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not be empty strings.",
			},
		},
		"PathDollarPrefix": {
			pipeline: bson.A{
				bson.D{{"$unset", "$v"}},
			},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "Invalid $unset :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$v'.",
			},
		},
		"PositionalPath": {
			pipeline: bson.A{bson.D{{"$unset", "v.$"}}},
			err: &mongo.CommandError{
				Code:    31324,
				Name:    "Location31324",
				Message: "Invalid $unset :: caused by :: Cannot use positional projection in aggregation projection",
			},
		},
		"ArrayTypeBeforePath": {
			pipeline: bson.A{bson.D{{"$unset", bson.A{"$invalid", 1}}}},
			err: &mongo.CommandError{
				Code:    31120,
				Name:    "Location31120",
				Message: "$unset specification must be a string or an array containing only string values",
			},
		},
		"ArrayDeepCollision": {
			pipeline: bson.A{bson.D{{"$unset", bson.A{"v.a", "v.a.b"}}}},
			err: &mongo.CommandError{
				Code:    31249,
				Name:    "Location31249",
				Message: "Invalid $unset :: caused by :: Path collision at v.a.b remaining portion a.b",
			},
		},
		"ArrayEmpty": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{}}},
			},
			err: &mongo.CommandError{
				Code:    31119,
				Name:    "Location31119",
				Message: "$unset specification must be a string or an array with at least one field",
			},
			altMessage: "$unset specification must be a string or an array with at least one field",
		},
		"ArrayInvalidType": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"field1", 1}}},
			},
			err: &mongo.CommandError{
				Code:    31120,
				Name:    "Location31120",
				Message: "$unset specification must be a string or an array containing only string values",
			},
		},
		"ArrayEmptyString": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{""}}},
			},
			err: &mongo.CommandError{
				Code:    40352,
				Name:    "Location40352",
				Message: "Invalid $unset :: caused by :: FieldPath cannot be constructed with empty string",
			},
		},
		"ArrayPathDuplicate": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"v", "v"}}},
			},
			err: &mongo.CommandError{
				Code:    31250,
				Name:    "Location31250",
				Message: "Invalid $unset :: caused by :: Path collision at v",
			},
		},
		"ArrayPathOverwrites": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"v", "v.foo"}}},
			},
			err: &mongo.CommandError{
				Code:    31249,
				Name:    "Location31249",
				Message: "Invalid $unset :: caused by :: Path collision at v.foo remaining portion foo",
			},
		},
		"ArrayPathOverwritesRemaining": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"v", "v.foo.bar"}}},
			},
			err: &mongo.CommandError{
				Code:    31249,
				Name:    "Location31249",
				Message: "Invalid $unset :: caused by :: Path collision at v.foo.bar remaining portion foo.bar",
			},
		},
		"ArrayPathCollision": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"v.foo", "v"}}},
			},
			err: &mongo.CommandError{
				Code:    31250,
				Name:    "Location31250",
				Message: "Invalid $unset :: caused by :: Path collision at v",
			},
		},
		"ArrayPathEmptyKey": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"v..foo"}}},
			},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "Invalid $unset :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not be empty strings.",
			},
		},
		"ArrayPathEmptySuffixKey": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"v."}}},
			},
			err: &mongo.CommandError{
				Code:    40353,
				Name:    "Location40353",
				Message: "Invalid $unset :: caused by :: FieldPath must not end with a '.'.",
			},
		},
		"ArrayPathEmptyPrefixKey": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{".v"}}},
			},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "Invalid $unset :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not be empty strings.",
			},
		},
		"ArrayPathDollarPrefix": {
			pipeline: bson.A{
				bson.D{{"$unset", bson.A{"$v"}}},
			},
			err: &mongo.CommandError{
				Code:    16410,
				Name:    "Location16410",
				Message: "Invalid $unset :: caused by :: Consider using $getField or $setField for a field path with '.' or '$'. :: caused by :: FieldPath field names may not start with '$', given '$v'.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			_, err := collection.Aggregate(ctx, tc.pipeline)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestAggregateSortErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		pipeline bson.A // required, aggregation pipeline stages

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
		skip       string              // optional, skip test with a specified reason
	}{
		"DotNotationMissingField": {
			pipeline: bson.A{bson.D{{"$sort", bson.D{
				{"v..foo", 1},
			}}}},
			err: &mongo.CommandError{
				Code:    15998,
				Name:    "Location15998",
				Message: "FieldPath field names may not be empty strings.",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.pipeline, "pipeline must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			_, err := collection.Aggregate(ctx, tc.pipeline)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestAggregateCommandMaxTimeMSErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		command bson.D // required, command to run

		err        *mongo.CommandError // required, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"NegativeLong": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", int64(-1)},
			},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'maxTimeMS' value must be >= 0, actual value '-1'",
			},
		},
		"MaxLong": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", math.MaxInt64},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "9223372036854775807 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "9223372036854775807 value for maxTimeMS is out of range",
		},
		"Double": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", 1000.5},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS has non-integral value",
			},
		},
		"NegativeDouble": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", -14245345234123245.55},
			},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'maxTimeMS' value must be >= 0, actual value '-14245345234123246'",
			},
			altMessage: "BSON field 'maxTimeMS' value must be >= 0, actual value '-1.424534523412325e+16'",
		},
		"BigDouble": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", math.MaxFloat64},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "9223372036854775807 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "1.797693134862316e+308 value for maxTimeMS is out of range",
		},
		"BigNegativeDouble": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", -math.MaxFloat64},
			},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'maxTimeMS' value must be >= 0, actual value '-9223372036854775808'",
			},
			altMessage: "BSON field 'maxTimeMS' value must be >= 0, actual value '-1.797693134862316e+308'",
		},
		"NegativeInt32": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", -1123123},
			},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'maxTimeMS' value must be >= 0, actual value '-1123123'",
			},
		},
		"MaxIntPlus": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", math.MaxInt32 + 1},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "2147483648 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "2147483648 value for maxTimeMS is out of range",
		},
		"Null": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", nil},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS must be a number",
			},
		},
		"String": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", "string"},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'aggregate.maxTimeMS' is the wrong type 'string', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'aggregate.maxTimeMS' is the wrong type 'string', expected types '[long, int, decimal, double]'",
		},
		"Array": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", bson.A{int32(42), "foo", nil}},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'aggregate.maxTimeMS' is the wrong type 'array', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'aggregate.maxTimeMS' is the wrong type 'array', expected types '[long, int, decimal, double]'",
		},
		"Document": {
			command: bson.D{
				{"aggregate", collection.Name()},
				{"pipeline", bson.A{}},
				{"cursor", bson.D{}},
				{"maxTimeMS", bson.D{{"foo", int32(42)}}},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'aggregate.maxTimeMS' is the wrong type 'object', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'aggregate.maxTimeMS' is the wrong type 'object', expected types '[long, int, decimal, double]'",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			require.NotNil(t, tc.err, "err must not be nil")

			var res bson.D
			err := collection.Database().RunCommand(ctx, tc.command).Decode(&res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
			require.Nil(t, res)
		})
	}
}

func TestAggregateCommandCursor(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	// the number of documents is set above the default batchSize of 101
	// for testing unset batchSize returning default batchSize
	arr, _ := GenerateDocuments(0, 110)
	_, err := collection.InsertMany(ctx, arr)
	require.NoError(t, err)

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		pipeline any // optional, defaults to bson.A{}
		cursor   any // optional, nil to leave cursor unset

		firstBatch primitive.A         // optional, expected firstBatch
		err        *mongo.CommandError // optional, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"Int": {
			cursor:     bson.D{{"batchSize", 1}},
			firstBatch: arr[:1],
		},
		"Long": {
			cursor:     bson.D{{"batchSize", int64(2)}},
			firstBatch: arr[:2],
		},
		"LongZero": {
			cursor:     bson.D{{"batchSize", int64(0)}},
			firstBatch: bson.A{},
		},
		"LongNegative": {
			cursor: bson.D{{"batchSize", int64(-1)}},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'batchSize' value must be >= 0, actual value '-1'",
			},
			altMessage: "BSON field 'batchSize' value must be >= 0, actual value '-1'",
		},
		"DoubleZero": {
			cursor:     bson.D{{"batchSize", float64(0)}},
			firstBatch: bson.A{},
		},
		"DoubleNegative": {
			cursor: bson.D{{"batchSize", -1.1}},
			err: &mongo.CommandError{
				Code:    51024,
				Name:    "Location51024",
				Message: "BSON field 'batchSize' value must be >= 0, actual value '-1'",
			},
		},
		"DoubleFloor": {
			cursor:     bson.D{{"batchSize", 1.9}},
			firstBatch: arr[:1],
		},
		"Bool": {
			cursor:     bson.D{{"batchSize", true}},
			firstBatch: arr[:1],
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "BSON field 'cursor.batchSize' is the wrong type 'bool', expected types '[long, int, decimal, double']",
			},
			altMessage: "BSON field 'aggregate.batchSize' is the wrong type 'bool', expected types '[long, int, decimal, double]'",
		},
		"Unset": {
			cursor:     nil,
			firstBatch: arr[:101],
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "The 'cursor' option is required, except for aggregate with the explain argument",
			},
		},
		"Empty": {
			cursor:     bson.D{},
			firstBatch: arr[:101],
		},
		"String": {
			cursor:     "invalid",
			firstBatch: arr[:101],
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "cursor field must be missing or an object",
			},
			altMessage: "BSON field 'cursor' is the wrong type 'string', expected type 'object'",
		},
		"LargeBatchSize": {
			cursor:     bson.D{{"batchSize", 102}},
			firstBatch: arr[:102],
		},
		"LargeBatchSizeMatch": {
			pipeline: bson.A{
				bson.D{{"$match", bson.D{{"_id", bson.D{{"$in", bson.A{0, 1, 2, 3, 4, 5}}}}}}},
			},
			cursor:     bson.D{{"batchSize", 102}},
			firstBatch: arr[:6],
		},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			var pipeline any = bson.A{}
			if tc.pipeline != nil {
				pipeline = tc.pipeline
			}

			var rest bson.D
			if tc.cursor != nil {
				rest = append(rest, bson.E{Key: "cursor", Value: tc.cursor})
			}

			command := append(
				bson.D{
					{"aggregate", collection.Name()},
					{"pipeline", pipeline},
				},
				rest...,
			)

			var res bson.D
			err := collection.Database().RunCommand(ctx, command).Decode(&res)
			if tc.err != nil {
				assert.Nil(t, res)
				AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

				return
			}

			require.NoError(t, err)

			v, ok := res.Map()["cursor"]
			require.True(t, ok)

			cursor, ok := v.(bson.D)
			require.True(t, ok)

			// do not check the value of cursor id, FerretDB has a different id
			cursorID := cursor.Map()["id"]
			assert.NotNil(t, cursorID)

			firstBatch, ok := cursor.Map()["firstBatch"]
			require.True(t, ok)
			require.Equal(t, tc.firstBatch, firstBatch)
		})
	}
}

func TestAggregateAssignmentPathConflicts(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)

	for _, stage := range []string{"$addFields", "$set"} {
		t.Run(stage, func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				spec   bson.D
				code   int32
				detail string
			}{
				{"ParentFirst", bson.D{{"a", 1}, {"a.b", 2}}, 40176, "Cannot specify both 'a.b' and 'a'"},
				{"ChildFirst", bson.D{{"a.b", 1}, {"a", 2}}, 40176, "Cannot specify both 'a' and 'a.b'"},
				{"Duplicate", bson.D{{"a", 1}, {"a", 2}}, 40176, "Cannot specify both 'a' and 'a'"},
				{"NestedAndDotted", bson.D{{"a", bson.D{{"b", 1}}}, {"a.b", 2}}, 40176, "Cannot specify both 'a.b' and 'a.b'"},
				{"ExpressionIsLeaf", bson.D{{"a.x", 1}, {"a", bson.D{{"$literal", bson.D{{"b", 2}}}}}}, 40176, "Cannot specify both 'a' and 'a.x'"},
				{"NestedDottedKey", bson.D{{"a", bson.D{{"b.c", 1}}}}, 40183, "cannot use dotted field name 'b.c' in a sub object"},
				{"MixedExpression", bson.D{{"a", bson.D{{"$literal", 1}, {"b", 2}}}}, 40181, "an expression specification must contain exactly one field"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					_, err := collection.Aggregate(ctx, bson.A{
						bson.D{{"$match", bson.D{{"_id", 0}}}},
						bson.D{{stage, tc.spec}},
					})
					var commandErr mongo.CommandError
					require.ErrorAs(t, err, &commandErr)
					require.Equal(t, tc.code, commandErr.Code)
					require.Contains(t, commandErr.Message, "Invalid "+stage+" :: caused by :: ")
					require.Contains(t, commandErr.Message, tc.detail)
				})
			}

			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{stage, bson.D{
					{"a", bson.D{{"b", 1}}},
					{"a.c", 2},
					{"literal", bson.D{{"$literal", bson.D{{"d.e", 3}}}}},
				}}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{
				"_id": int32(1), "a": bson.M{"b": int32(1), "c": int32(2)}, "literal": bson.M{"d.e": int32(3)},
			}}, rows)
		})
	}
}

func TestAggregateProjectPathCollisions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name, message string
		spec          bson.D
		code          int32
	}{
		{"ParentFirst", "Path collision at a.b remaining portion b", bson.D{{"a", 1}, {"a.b", 1}}, 31249},
		{"ChildFirst", "Path collision at a", bson.D{{"a.b", 1}, {"a", 1}}, 31250},
		{"Duplicate", "Path collision at a", bson.D{{"a", 1}, {"a", 1}}, 31250},
		{"NestedAndDotted", "Path collision at a.b", bson.D{{"a", bson.D{{"b", 1}}}, {"a.b", 1}}, 31250},
		{"DottedAndNested", "Path collision at b", bson.D{{"a.b", 1}, {"a", bson.D{{"b", 1}}}}, 31250},
		{"DeepPrefix", "Path collision at a.b.c remaining portion b.c", bson.D{{"a.b", 1}, {"a.b.c", 1}}, 31249},
		{"NestedBranchUnderLeaf", "Path collision at a", bson.D{{"a", 1}, {"a", bson.D{{"b", 1}}}}, 31250},
		{"ComputedLeaf", "Path collision at a.c remaining portion c", bson.D{
			{"a", bson.D{{"$literal", bson.D{{"b", 1}}}}}, {"a.c", 1},
		}, 31249},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, bson.A{bson.D{{"$project", tc.spec}}})
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
			require.Equal(t, "Invalid $project :: caused by :: "+tc.message, cmdErr.Message)
		})
	}

	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "a": bson.M{"b": 1, "c": 2, "d": 3}})
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		spec bson.D
		want bson.M
	}{
		{"Include", bson.D{{"_id", 0}, {"a.b", 1}, {"a", bson.D{{"c", 1}}}}, bson.M{"b": int32(1), "c": int32(2)}},
		{"Exclude", bson.D{{"_id", 0}, {"a.b", 0}, {"a", bson.D{{"c", 0}}}}, bson.M{"d": int32(3)}},
		{"Compute", bson.D{{"_id", 0}, {"a.b", 1}, {"a", bson.D{{"c", "$a.d"}}}}, bson.M{"b": int32(1), "c": int32(3)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$project", tc.spec}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"a": tc.want}}, rows)
		})
	}
}

func TestAggregateProjectPartialID(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", bson.D{{"tenant", "one"}, {"local", 7}}}, {"value", 42}},
		bson.D{{"_id", "scalar"}, {"value", 17}},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		value int
		spec  bson.D
		want  bson.M
	}{
		{"DottedInclusion", 42, bson.D{{"_id.tenant", 1}}, bson.M{"_id": bson.M{"tenant": "one"}}},
		{"NestedInclusion", 42, bson.D{{"_id", bson.M{"tenant": 1}}, {"value", 1}}, bson.M{
			"_id": bson.M{"tenant": "one"}, "value": int32(42),
		}},
		{"DottedExclusion", 42, bson.D{{"_id.tenant", 0}}, bson.M{
			"_id": bson.M{"local": int32(7)}, "value": int32(42),
		}},
		{"NestedExclusion", 42, bson.D{{"_id", bson.M{"local": 0}}}, bson.M{
			"_id": bson.M{"tenant": "one"}, "value": int32(42),
		}},
		{"ComputedComponent", 42, bson.D{{"_id.new", "$value"}, {"_id.tenant", 1}}, bson.M{
			"_id": bson.M{"new": int32(42), "tenant": "one"},
		}},
		{"MissingComponent", 42, bson.D{{"_id.missing", 1}}, bson.M{"_id": bson.M{}}},
		{"ScalarIDInclusion", 17, bson.D{{"_id.part", 1}, {"value", 1}}, bson.M{"value": int32(17)}},
		{"ScalarIDExclusion", 17, bson.D{{"_id.part", 0}}, bson.M{"_id": "scalar", "value": int32(17)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.D{{"$match", bson.M{"value": tc.value}}},
				bson.D{{"$project", tc.spec}},
			})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{tc.want}, rows)
		})
	}
}

func TestAggregateProjectComputedArrayPaths(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{
		"_id": 1, "value": "root",
		"items": bson.A{
			bson.M{"keep": 1, "discard": 9}, 5, nil,
			bson.A{bson.M{"keep": 2}, 6}, bson.A{},
		},
	})
	require.NoError(t, err)

	computed := bson.D{{"items.tag", "$value"}}
	include := bson.D{{"items.keep", 1}}
	for _, tc := range []struct {
		name string
		spec bson.D
		want bson.A
	}{
		{"ComputedThenIncluded", append(append(bson.D{{"_id", 0}}, computed...), include...), bson.A{
			bson.M{"keep": int32(1), "tag": "root"}, bson.M{"tag": "root"}, bson.M{"tag": "root"},
			bson.A{bson.M{"keep": int32(2), "tag": "root"}, bson.M{"tag": "root"}}, bson.A{},
		}},
		{"IncludedThenComputed", append(append(bson.D{{"_id", 0}}, include...), computed...), bson.A{
			bson.M{"keep": int32(1), "tag": "root"}, bson.M{"tag": "root"}, bson.M{"tag": "root"},
			bson.A{bson.M{"keep": int32(2), "tag": "root"}, bson.M{"tag": "root"}}, bson.A{},
		}},
		{"NestedComputed", bson.D{{"_id", 0}, {"items.meta.tag", "$value"}}, bson.A{
			bson.M{"meta": bson.M{"tag": "root"}}, bson.M{"meta": bson.M{"tag": "root"}}, bson.M{"meta": bson.M{"tag": "root"}},
			bson.A{bson.M{"meta": bson.M{"tag": "root"}}, bson.M{"meta": bson.M{"tag": "root"}}}, bson.A{},
		}},
		{"MissingComputed", bson.D{{"_id", 0}, {"items.tag", "$missing"}}, bson.A{
			bson.M{}, bson.M{}, bson.M{}, bson.A{bson.M{}, bson.M{}}, bson.A{},
		}},
		{"LiteralNull", bson.D{{"_id", 0}, {"items.tag", nil}}, bson.A{
			bson.M{"tag": nil}, bson.M{"tag": nil}, bson.M{"tag": nil},
			bson.A{bson.M{"tag": nil}, bson.M{"tag": nil}}, bson.A{},
		}},
		{"IncludeOnly", bson.D{{"_id", 0}, {"items.keep", 1}}, bson.A{
			bson.M{"keep": int32(1)}, bson.A{bson.M{"keep": int32(2)}}, bson.A{},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$project", tc.spec}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{{"items": tc.want}}, rows)
		})
	}
}

func TestAggregateUnsetPermittedDollarPaths(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "price$": 2})
	require.NoError(t, err)

	cursor, err := collection.Aggregate(ctx, bson.A{
		bson.M{"$set": bson.M{"metadata.$recordId": "value", "metadata.keep": true}},
		bson.M{"$unset": bson.A{"metadata.$recordId", "price$"}},
	})
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cursor.All(ctx, &rows))
	require.Equal(t, []bson.M{{"_id": int32(1), "metadata": bson.M{"keep": true}}}, rows)
}

func TestAggregateProjectNestedMode(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	for _, tc := range []struct {
		name, detail string
		spec         bson.D
		code         int32
	}{
		{"NestedExclusion", "Cannot do exclusion on field second in inclusion projection",
			bson.D{{"a", bson.D{{"first", 1}, {"second", 0}}}}, 31254},
		{"NestedInclusion", "Cannot do inclusion on field second in exclusion projection",
			bson.D{{"a", bson.D{{"first", 0}, {"second", 1}}}}, 31253},
		{"DottedExclusion", "Cannot do exclusion on field a.second in inclusion projection",
			bson.D{{"a.first", 1}, {"a.second", 0}}, 31254},
		{"ExpressionInExclusion", "Cannot use expression other than $meta in exclusion projection",
			bson.D{{"a", bson.D{{"first", 0}, {"second", bson.D{{"$divide", bson.A{1, 0}}}}}}}, 31252},
		{"LiteralInExclusion", "Cannot use an expression second: \"value\" in an exclusion projection",
			bson.D{{"a", bson.D{{"first", 0}, {"second", "value"}}}}, 31310},
		{"ComputedIdInExclusion", "Cannot use expression other than $meta in exclusion projection",
			bson.D{{"a", 0}, {"_id", bson.D{{"$literal", 1}}}}, 31252},
		{"NestedIdIsNotExempt", "Cannot do exclusion on field _id in inclusion projection",
			bson.D{{"a", bson.D{{"name", 1}, {"_id", 0}}}}, 31254},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, bson.A{bson.D{{"$project", tc.spec}}})
			var cmdErr mongo.CommandError
			require.ErrorAs(t, err, &cmdErr)
			require.Equal(t, tc.code, cmdErr.Code)
			require.Equal(t, "Invalid $project :: caused by :: "+tc.detail, cmdErr.Message)
		})
	}

	zero, err := primitive.ParseDecimal128("-0.00")
	require.NoError(t, err)
	one, err := primitive.ParseDecimal128("1")
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.M{"_id": 1, "a": bson.M{"left": 2, "right": 3}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name string
		spec bson.D
		want bson.M
	}{
		{"DecimalInclusion", bson.D{{"_id", zero}, {"a", bson.D{{"left", one}}}}, bson.M{"a": bson.M{"left": int32(2)}}},
		{"DecimalExclusion", bson.D{{"_id", one}, {"a", bson.D{{"left", zero}}}}, bson.M{
			"_id": int32(1), "a": bson.M{"right": int32(3)},
		}},
		{"ComputedIdSelectsInclusion", bson.D{{"_id", bson.D{{"$literal", 9}}}}, bson.M{"_id": int32(9)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, bson.A{bson.D{{"$project", tc.spec}}})
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cursor.All(ctx, &rows))
			require.Equal(t, []bson.M{tc.want}, rows)
		})
	}
}

// TestAggregateProjectInput separates syntax and constant errors from
// failures that depend on the document or a selected branch.
func TestAggregateProjectInput(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"key": 4, "yes": true, "zero": 0, "arr": bson.A{1, 2}, "text": "a:b"})
	require.NoError(t, err)
	divide := func(a, b any) bson.M { return bson.M{"$divide": bson.A{a, b}} }
	branch := func(other any) bson.M { return bson.M{"$cond": bson.A{"$yes", 1, other}} }
	for _, tc := range []struct {
		name        string
		expr        any
		want        any
		early, late int
	}{
		{"Divide", divide("$key", 2), 2.0, 0, 0},
		{"Root", divide("$$ROOT.key", 2), 2.0, 0, 0},
		{"Branch", branch(divide("$key", 0)), int32(1), 0, 0},
		{"BranchArray", branch(bson.M{"$reverseArray": "$key"}), int32(1), 0, 0},
		{"ConstantError", branch(divide(1, 0)), nil, 2, 2},
		{"BadPath", branch(bson.M{"$sum": "$"}), nil, 16872, 16872},
		{"BadOperand", divide("$key", "$"), nil, 16872, 16872},
		{"Literal", bson.M{"$sum": bson.M{"$literal": "$"}}, int32(0), 0, 0},
		{"NestedUnknown", bson.M{"$type": bson.M{"$foo": "$key"}}, nil, 168, 168},
		{"DynamicZero", divide("$key", "$zero"), nil, 0, 2},
		{"NonArray", bson.M{"$arrayElemAt": bson.A{"$key", 0}}, nil, 0, 28689},
		{"Reverse", bson.M{"$reverseArray": "$arr"}, bson.A{int32(2), int32(1)}, 0, 0},
		{"InvalidReverse", bson.M{"$reverseArray": "$key"}, nil, 0, 34435},
		{"Split", bson.M{"$split": bson.A{"$text", ":"}}, bson.A{"a", "b"}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, empty := range []bool{true, false} {
				pipeline := bson.A{}
				code := tc.late
				if empty {
					pipeline = append(pipeline, bson.M{"$match": bson.M{"key": 0}})
					code = tc.early
				}
				pipeline = append(pipeline, bson.M{"$project": bson.M{"_id": 0, "answer": tc.expr}})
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
				require.NoError(t, err, "empty=%v", empty)
				if empty {
					require.Empty(t, rows)
				} else {
					require.Equal(t, []bson.M{{"answer": tc.want}}, rows)
				}
			}
		})
	}
}

// TestExpressionReferencePaths checks references in unselected branches
// before optimization, including the root component of the path.
func TestExpressionReferencePaths(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for _, tc := range []struct {
		name, path string
		code       int
	}{
		{"EmptyPart", "$a..b", 15998},
		{"FirstEmpty", "$.a", 15998},
		{"Trailing", "$a.", 40353},
		{"Dollar", "$a.$bad", 16410},
		{"NullByte", "$a.x\x00y", 16411},
		{"Root", "$$ROOT.", 40353},
		{"Current", "$$CURRENT.a.$bad", 16410},
		{"Remove", "$$REMOVE..a", 15998},
		{"UnknownFirst", "$$unknown.a.", 17276},
		{"Depth", "$" + strings.Repeat("x.", 199) + "v", 15},
		{"RootDepth", "$$ROOT." + strings.Repeat("x.", 199) + "v", 15},
	} {
		expr := bson.M{"$cond": bson.A{true, 1, tc.path}}
		for _, stage := range []string{"$project", "$set", "$addFields", "$group", "$match", "find"} {
			t.Run(tc.name+"/"+stage, func(t *testing.T) {
				fields := bson.M{"v": expr}
				var cur *mongo.Cursor
				var err error
				if stage == "find" {
					cur, err = c.Find(ctx, bson.M{}, options.Find().SetProjection(fields))
				} else {
					if stage == "$group" {
						fields = bson.M{"_id": expr}
					}
					if stage == "$match" {
						fields = bson.M{"$expr": expr}
					}
					cur, err = c.Aggregate(ctx, bson.A{bson.M{stage: fields}})
				}
				if cur != nil {
					cur.Close(ctx)
				}
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, int32(tc.code), ce.Code, ce.Message)
				if stage == "$project" || stage == "$set" || stage == "$addFields" {
					require.Contains(t, ce.Message, "Invalid "+stage+" :: caused by :: ")
				}
			})
		}
	}
	_, err := c.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	for _, path := range []string{"$a.$ref", "$$ROOT.a.$id", "$a.$db", "$a.$recordId", "$a.$searchScore", "$" + strings.Repeat("x.", 198) + "v"} {
		expr := bson.M{"$cond": bson.A{true, bson.M{"$literal": "$a..b"}, path}}
		fields := bson.M{"_id": 0, "v": expr}
		cur, err := c.Aggregate(ctx, bson.A{bson.M{"$project": fields}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Equal(t, []bson.M{{"v": "$a..b"}}, rows)
		var row bson.M
		require.NoError(t, c.FindOne(ctx, bson.M{}, options.FindOne().SetProjection(fields)).Decode(&row))
		require.Equal(t, bson.M{"v": "$a..b"}, row)
	}
}
