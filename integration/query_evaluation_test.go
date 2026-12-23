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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/FerretDB/FerretDB/integration/shareddata"
)

func TestQueryEvaluationRegex(t *testing.T) {
	// Move to compat.
	// TODO https://github.com/FerretDB/FerretDB/issues/1576

	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars)

	_, err := collection.InsertMany(ctx, []any{
		bson.D{{"_id", "multiline-string"}, {"v", "bar\nfoo"}},
		bson.D{
			{"_id", "document-nested-strings"},
			{"v", bson.D{{"foo", bson.D{{"bar", "quz"}}}}},
		},
	})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		filter      any   // required
		expectedIDs []any // optional
	}{
		"Regex": {
			filter:      bson.D{{"v", bson.D{{"$regex", primitive.Regex{Pattern: "foo"}}}}},
			expectedIDs: []any{"multiline-string", "string"},
		},
		"RegexNested": {
			filter:      bson.D{{"v.foo.bar", bson.D{{"$regex", primitive.Regex{Pattern: "quz"}}}}},
			expectedIDs: []any{"document-nested-strings"},
		},
		"RegexWithOption": {
			filter:      bson.D{{"v", bson.D{{"$regex", primitive.Regex{Pattern: "42", Options: "i"}}}}},
			expectedIDs: []any{"string-double", "string-whole"},
		},
		"RegexStringOptionMatchCaseInsensitive": {
			filter:      bson.D{{"v", bson.D{{"$regex", "foo"}, {"$options", "i"}}}},
			expectedIDs: []any{"multiline-string", "regex", "string"},
		},
		"RegexStringOptionMatchLineEnd": {
			filter:      bson.D{{"v", bson.D{{"$regex", "b.*foo"}, {"$options", "s"}}}},
			expectedIDs: []any{"multiline-string"},
		},
		"RegexStringOptionMatchMultiline": {
			filter:      bson.D{{"v", bson.D{{"$regex", "^foo"}, {"$options", "m"}}}},
			expectedIDs: []any{"multiline-string", "string"},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tc.filter, "filter must not be nil")

			cursor, err := collection.Find(ctx, tc.filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

func TestQueryEvaluationExprErrors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Composites)

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		filter bson.D // required, aggregation pipeline stages

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
	}{
		"TooManyFields": {
			filter: bson.D{{"$expr", bson.D{{"$type", "v"}, {"$op", "v"}}}},
			err: &mongo.CommandError{
				Code:    15983,
				Name:    "Location15983",
				Message: `An object representing an expression must have exactly one field: { $type: "v", $op: "v" }`,
			},
			altMessage: "An object representing an expression must have exactly one field",
		},
		"TypeWrongLen": {
			filter: bson.D{{"$expr", bson.D{{"$type", bson.A{"foo", "bar"}}}}},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Expression $type takes exactly 1 arguments. 2 were passed in.",
			},
		},
		"InvalidExpression": {
			filter: bson.D{{"$expr", bson.D{{"$type", bson.D{{"$type", bson.A{"foo", "bar"}}}}}}},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Expression $type takes exactly 1 arguments. 2 were passed in.",
			},
		},
		"InvalidNestedExpression": {
			filter: bson.D{{"$expr", bson.D{{"$type", bson.D{{"$non-existent", "foo"}}}}}},
			err: &mongo.CommandError{
				Code:    168,
				Name:    "InvalidPipelineOperator",
				Message: "Unrecognized expression '$non-existent'",
			},
		},
		"EmptyPath": {
			filter: bson.D{{"$expr", "$"}},
			err: &mongo.CommandError{
				Code:    16872,
				Name:    "Location16872",
				Message: "'$' by itself is not a valid FieldPath",
			},
		},
		"EmptyVariable": {
			filter: bson.D{{"$expr", "$$"}},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "empty variable names are not allowed",
			},
		},
		"InvalidVariable$": {
			filter: bson.D{{"$expr", "$$$"}},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "'$' starts with an invalid character for a user variable name",
			},
		},
		"InvalidVariable$s": {
			filter: bson.D{{"$expr", "$$$s"}},
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "'$s' starts with an invalid character for a user variable name",
			},
		},
		"Recursive": {
			filter: bson.D{{"$expr", bson.D{{"$expr", int32(1)}}}},
			err: &mongo.CommandError{
				Code:    168,
				Name:    "InvalidPipelineOperator",
				Message: "Unrecognized expression '$expr'",
			},
		},
		"ExpressionWithinField": {
			filter: bson.D{{"v", bson.D{{"$expr", int32(1)}}}},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "unknown operator: $expr",
			},
		},
		"GtNotArray": {
			filter: bson.D{{"$expr", bson.D{{"$gt", 1}}}},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Expression $gt takes exactly 2 arguments. 1 were passed in.",
			},
		},
		"GtOneParameter": {
			filter: bson.D{{"$expr", bson.D{{"$gt", bson.A{1}}}}},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Expression $gt takes exactly 2 arguments. 1 were passed in.",
			},
		},
		"GtThreeParameters": {
			filter: bson.D{{"$expr", bson.D{{"$gt", bson.A{1, 2, 3}}}}},
			err: &mongo.CommandError{
				Code:    16020,
				Name:    "Location16020",
				Message: "Expression $gt takes exactly 2 arguments. 3 were passed in.",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tc.filter, "filter must not be nil")

			_, err := collection.Find(ctx, tc.filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

// TestReadExpressionValidation exercises commands with no documents to scan
// and branches that can short-circuit before the expression is evaluated.
func TestReadExpressionValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	for _, state := range []string{"empty", "populated"} {
		shapes := []string{"direct", "$and", "$or", "$nor"}
		if state == "populated" {
			_, err := c.InsertOne(ctx, bson.M{"k": 1, "label": "$a..b"})
			require.NoError(t, err)
			shapes = []string{"$or"}
		}
		for _, tc := range []struct {
			name string
			expr any
			code int32
		}{
			{"Path", "$a..b", 15998},
			{"Root", "$$ROOT.", 40353},
			{"Undefined", "$$unknown", 17276},
			{"Arity", bson.M{"$gt": bson.A{1}}, 16020},
			{"Unknown", bson.M{"$unknown": 1}, 168},
			{"Branch", bson.M{"$cond": bson.A{true, true, "$a."}}, 40353},
			{"Constant", bson.M{"$divide": bson.A{1, 0}}, 2},
			{"Dynamic", bson.M{"$divide": bson.A{"$k", 0}}, 0},
			{"Literal", bson.M{"$literal": "$a."}, 0},
			{"Local", bson.M{"$let": bson.M{"vars": bson.M{"x": 1}, "in": bson.M{"$eq": bson.A{"$$x", 1}}}}, 0},
		} {
			for _, shape := range shapes {
				filter := bson.M{"$expr": tc.expr}
				if shape != "direct" {
					filter = bson.M{shape: bson.A{bson.M{"label": "$a..b"}, filter}}
				}
				for _, cmd := range []bson.D{
					{{"aggregate", c.Name()}, {"pipeline", bson.A{bson.M{"$match": filter}}}, {"cursor", bson.M{}}},
					{{"find", c.Name()}, {"filter", filter}},
					{{"count", c.Name()}, {"query", filter}},
					{{"distinct", c.Name()}, {"key", "k"}, {"query", filter}},
				} {
					t.Run(state+"/"+tc.name+"/"+shape+"/"+cmd[0].Key, func(t *testing.T) {
						for _, request := range []bson.D{cmd, {{"explain", cmd}, {"verbosity", "queryPlanner"}}} {
							err := c.Database().RunCommand(ctx, request).Err()
							if tc.code == 0 {
								require.NoError(t, err)
								continue
							}
							var ce mongo.CommandError
							require.ErrorAs(t, err, &ce, "%v", request)
							require.Equal(t, tc.code, ce.Code, ce.Message)
						}
					})
				}
			}
		}
	}
}

func TestWriteExpressionValidation(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.M{"_id": 1, "k": 1})
	require.NoError(t, err)
	u := bson.M{"$set": bson.M{"changed": true}}
	for _, tc := range []struct {
		name string
		expr any
		code int
	}{
		{"Path", "$a..b", 15998},
		{"Undefined", "$$unknown", 17276},
		{"Arity", bson.M{"$gt": bson.A{1}}, 16020},
		{"Unknown", bson.M{"$unknown": 1}, 168},
		{"Constant", bson.M{"$divide": bson.A{1, 0}}, 2},
		{"Dynamic", bson.M{"$divide": bson.A{"$k", 0}}, 0},
		{"BoundZero", bson.M{"$divide": bson.A{1, "$$zero"}}, 2},
		{"Bound", bson.M{"$eq": bson.A{"$$zero", 0}}, 0},
		{"Literal", bson.M{"$literal": "$a."}, 0},
	} {
		q := bson.D{{"_id", 99}, {"$or", bson.A{bson.M{"k": 1}, bson.M{"$expr": tc.expr}}}}
		for _, cmd := range []bson.D{
			{{"update", c.Name()}, {"updates", bson.A{bson.M{"q": q, "u": u}}}},
			{{"delete", c.Name()}, {"deletes", bson.A{bson.M{"q": q, "limit": 1}}}},
			{{"findAndModify", c.Name()}, {"query", q}, {"update", u}},
			{{"findAndModify", c.Name()}, {"query", q}, {"remove", true}},
		} {
			mode := cmd[len(cmd)-1].Key
			if tc.name == "BoundZero" || tc.name == "Bound" {
				cmd = append(cmd, bson.E{Key: "let", Value: bson.M{"zero": 0}})
			}
			t.Run(tc.name+"/"+cmd[0].Key+"/"+mode, func(t *testing.T) {
				for _, explain := range []bool{false, true} {
					request := cmd
					if explain {
						request = bson.D{{"explain", cmd}, {"verbosity", "queryPlanner"}}
					}
					err := c.Database().RunCommand(ctx, request).Err()
					if tc.code == 0 {
						require.NoError(t, err)
						continue
					}
					if explain || cmd[0].Key == "findAndModify" {
						var ce mongo.CommandError
						require.ErrorAs(t, err, &ce)
						require.Equal(t, int32(tc.code), ce.Code, ce.Message)
					} else {
						var we mongo.WriteException
						require.ErrorAs(t, err, &we)
						require.Len(t, we.WriteErrors, 1)
						require.Equal(t, tc.code, we.WriteErrors[0].Code)
						require.Equal(t, 0, we.WriteErrors[0].Index)
					}
				}
			})
		}
	}
	var doc bson.M
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 1}).Decode(&doc))
	require.NotContains(t, doc, "changed")
}

func TestWriteExpressionBatch(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"update", "delete"} {
		for _, order := range []string{"ordered", "unordered"} {
			t.Run(op+"/"+order, func(t *testing.T) {
				ctx, c := setup.Setup(t)
				_, err := c.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}})
				require.NoError(t, err)
				var models []mongo.WriteModel
				for _, filter := range []bson.M{{"_id": 1}, {"_id": 99, "$expr": "$a..b"}, {"_id": 2}, {"_id": 100, "$expr": "$$unknown"}} {
					if op == "update" {
						models = append(models, mongo.NewUpdateOneModel().SetFilter(filter).SetUpdate(bson.M{"$set": bson.M{"changed": true}}))
					} else {
						models = append(models, mongo.NewDeleteOneModel().SetFilter(filter))
					}
				}
				ordered := order == "ordered"
				result, err := c.BulkWrite(ctx, models, options.BulkWrite().SetOrdered(ordered))
				var we mongo.BulkWriteException
				require.ErrorAs(t, err, &we)
				n := 1
				if !ordered {
					n = 2
				}
				require.Len(t, we.WriteErrors, n)
				require.Equal(t, 1, we.WriteErrors[0].Index)
				require.Equal(t, 15998, we.WriteErrors[0].Code)
				if !ordered {
					require.Equal(t, 3, we.WriteErrors[1].Index)
					require.Equal(t, 17276, we.WriteErrors[1].Code)
				}
				require.Equal(t, int64(n), result.ModifiedCount+result.DeletedCount)
				remaining, err := c.CountDocuments(ctx, bson.M{"changed": bson.M{"$exists": false}})
				require.NoError(t, err)
				require.Equal(t, int64(2-n), remaining)
			})
		}
	}
}
