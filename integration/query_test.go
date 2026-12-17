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

	"github.com/AlekSi/pointer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/internal/util/testutil"

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/FerretDB/FerretDB/integration/shareddata"
)

func TestQueryCommandWithMinKeyComment(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	db := collection.Database()

	require.NoError(t, db.RunCommand(ctx, bson.D{{"ping", 1}, {"comment", primitive.MinKey{}}}).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"ping", 1}}).Err())
}

func TestQueryDuplicateCommandField(t *testing.T) {
	t.Parallel()
	setup.SkipForMongoDB(t, "native command validation")
	ctx, collection := setup.Setup(t)
	db := collection.Database()

	err := db.RunCommand(ctx, bson.D{{"ping", 1}, {"comment", "one"}, {"comment", "two"}}).Err()
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, "FailedToParse", commandErr.Name)
	require.Contains(t, commandErr.Message, "comment")
	require.NoError(t, db.RunCommand(ctx, bson.D{{"ping", 1}}).Err())
}

func TestQueryBadFindType(t *testing.T) {
	t.Parallel()
	s := setup.SetupWithOpts(t, nil)

	ctx, collection := s.Ctx, s.Collection

	for name, tc := range map[string]struct {
		value      any
		err        *mongo.CommandError
		altMessage string
	}{
		"Document": {
			value: bson.D{},
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type object",
		},
		"Array": {
			value: primitive.A{},
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type array",
		},
		"Double": {
			value: 3.14,
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type double",
		},
		"Binary": {
			value: primitive.Binary{},
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type binData",
		},
		"ObjectID": {
			value: primitive.ObjectID{},
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type objectId",
		},
		"Bool": {
			value: true,
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type bool",
		},
		"Date": {
			value: time.Now(),
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type date",
		},
		"Null": {
			value: nil,
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type null",
		},
		"Regex": {
			value: primitive.Regex{Pattern: "/foo/"},
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type regex",
		},
		"Int": {
			value: int32(42),
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type int",
		},
		"Timestamp": {
			value: primitive.Timestamp{},
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type timestamp",
		},
		"Long": {
			value: int64(42),
			err: &mongo.CommandError{
				Code:    73,
				Name:    "InvalidNamespace",
				Message: "Failed to parse namespace element",
			},
			altMessage: "collection name has invalid type long",
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tc.err, "err must not be nil")

			cmd := bson.D{
				{"find", tc.value},
			}

			var res bson.D
			err := collection.Database().RunCommand(ctx, cmd).Decode(&res)

			require.Nil(t, res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestQuerySortErrors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars, shareddata.Composites)

	for name, tc := range map[string]struct {
		command bson.D // required, command to run

		err        *mongo.CommandError // required
		altMessage string              // optional, alternative error message
		skip       string              // optional, skip test with a specified reason
	}{
		"SortTypeDouble": {
			command: bson.D{
				{"find", collection.Name()},
				{"projection", bson.D{{"v", "some"}}},
				{"sort", 42.13},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "Expected field sortto be of type object",
			},
			altMessage: "BSON field 'find.sort' is the wrong type 'double', expected type 'object'",
		},
		"SortTypeString": {
			command: bson.D{
				{"find", collection.Name()},
				{"projection", bson.D{{"v", "some"}}},
				{"sort", "123"},
			},
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "Expected field sortto be of type object",
			},
			altMessage: "BSON field 'find.sort' is the wrong type 'string', expected type 'object'",
		},
		"SortStringValue": {
			command: bson.D{
				{"find", collection.Name()},
				{"projection", bson.D{{"v", 42}}},
				{"sort", bson.D{{"asc", "123"}}},
			},
			err: &mongo.CommandError{
				Code:    15974,
				Name:    "Location15974",
				Message: `Illegal key in $sort specification: asc: "123"`,
			},
			altMessage: `Illegal key in $sort specification: asc: 123`,
		},
		"DoubleValue": {
			command: bson.D{
				{"find", collection.Name()},
				{"projection", bson.D{{"v", 42}}},
				{"sort", bson.D{{"asc", 42.12}}},
			},
			err: &mongo.CommandError{
				Code:    15975,
				Name:    "Location15975",
				Message: `$sort key ordering must be 1 (for ascending) or -1 (for descending)`,
			},
		},
		"IncorrectIntValue": {
			command: bson.D{
				{"find", collection.Name()},
				{"projection", bson.D{{"v", 42}}},
				{"sort", bson.D{{"asc", int32(12)}}},
			},
			err: &mongo.CommandError{
				Code:    15975,
				Name:    "Location15975",
				Message: `$sort key ordering must be 1 (for ascending) or -1 (for descending)`,
			},
		},
		"ExceedIntValue": {
			command: bson.D{
				{"find", collection.Name()},
				{"projection", bson.D{{"v", 42}}},
				{"sort", bson.D{{"asc", int64(math.MaxInt64)}}},
			},
			err: &mongo.CommandError{
				Code:    15975,
				Name:    "Location15975",
				Message: `$sort key ordering must be 1 (for ascending) or -1 (for descending)`,
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.command, "command must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			var res bson.D
			err := collection.Database().RunCommand(ctx, tc.command).Decode(&res)

			assert.Nil(t, res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestQueryMaxTimeMSErrors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)

	for name, tc := range map[string]struct {
		command bson.D // required, command to run

		err        *mongo.CommandError // required, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"BadMaxTimeMSTypeDouble": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", 43.15},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS has non-integral value",
			},
			altMessage: "maxTimeMS has non-integral value",
		},
		"BadMaxTimeMSNegativeDouble": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", -14245345234123245.55},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "-14245345234123246 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "-14245345234123246 value for maxTimeMS is out of range",
		},
		"BadMaxTimeMSTypeString": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", "string"},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS must be a number",
			},
		},
		"BadMaxTimeMSMaxInt64": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", math.MaxInt64},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "9223372036854775807 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "9223372036854775807 value for maxTimeMS is out of range",
		},
		"BadMaxTimeMSMinInt64": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", math.MinInt64},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "-9223372036854775808 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "-9223372036854775808 value for maxTimeMS is out of range",
		},
		"BadMaxTimeMSNull": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", nil},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS must be a number",
			},
		},
		"BadMaxTimeMSArray": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", bson.A{int32(42), "foo", nil}},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS must be a number",
			},
		},
		"BadMaxTimeMSDocument": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", bson.D{{"foo", int32(42)}, {"42", "foo"}, {"array", bson.A{int32(42), "foo", nil}}}},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "maxTimeMS must be a number",
			},
		},
		"BadMaxTimeMSTypeNegativeInt32": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", -1123123},
			},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "-1123123 value for maxTimeMS is out of range " + shareddata.Int32Interval,
			},
			altMessage: "-1123123 value for maxTimeMS is out of range",
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.command, "command must not be nil")
			require.NotNil(t, tc.err, "err must not be nil")

			var res bson.D
			err := collection.Database().RunCommand(ctx, tc.command).Decode(&res)

			assert.Nil(t, res)
			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
		})
	}
}

func TestQueryMaxTimeMSAvailableValues(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars, shareddata.Composites)

	for name, tc := range map[string]struct {
		command any
	}{
		"Double": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", float64(10000)},
			},
		},
		"DoubleZero": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", float64(0)},
			},
		},
		"Int32": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", int32(10000)},
			},
		},
		"Int32Zero": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", int32(0)},
			},
		},
		"Int64": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", int64(10000)},
			},
		},
		"Int64Zero": {
			command: bson.D{
				{"find", collection.Name()},
				{"maxTimeMS", int64(0)},
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var actual bson.D
			err := collection.Database().RunCommand(ctx, tc.command).Decode(&actual)
			require.NoError(t, err)
		})
	}
}

func TestQueryExactMatches(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars, shareddata.Composites)

	_, err := collection.InsertMany(ctx, []any{
		bson.D{
			{"_id", "document-two-fields"},
			{"foo", "bar"},
			{"baz", int32(42)},
		},
		bson.D{
			{"_id", "document-value-two-fields"},
			{"v", bson.D{{"foo", "bar"}, {"baz", int32(42)}}},
		},
	})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		filter      bson.D
		expectedIDs []any
	}{
		"Document": {
			filter:      bson.D{{"foo", "bar"}, {"baz", int32(42)}},
			expectedIDs: []any{"document-two-fields"},
		},
		"DocumentChangedFieldsOrder": {
			filter:      bson.D{{"baz", int32(42)}, {"foo", "bar"}},
			expectedIDs: []any{"document-two-fields"},
		},
		"DocumentValueFields": {
			filter:      bson.D{{"v", bson.D{{"foo", "bar"}, {"baz", int32(42)}}}},
			expectedIDs: []any{"document-value-two-fields"},
		},

		"Array": {
			filter:      bson.D{{"v", bson.A{int32(42), "foo", nil}}},
			expectedIDs: []any{"array-three"},
		},
		"ArrayChangedOrder": {
			filter:      bson.D{{"v", bson.A{int32(42), nil, "foo"}}},
			expectedIDs: []any{},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cursor, err := collection.Find(ctx, tc.filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

func TestDotNotation(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)

	_, err := collection.InsertMany(
		ctx,
		[]any{
			bson.D{
				{"_id", "document-deeply-nested"},
				{
					"foo",
					bson.D{
						{
							"bar",
							bson.D{{
								"baz",
								bson.D{{"qux", bson.D{{"quz", int32(42)}}}},
							}},
						},
						{
							"qaz",
							bson.A{bson.D{{"baz", int32(1)}}},
						},
					},
				},
				{
					"wsx",
					bson.A{bson.D{{"edc", bson.A{bson.D{{"rfv", int32(1)}}}}}},
				},
			},
			bson.D{{"_id", bson.D{{"foo", "bar"}}}},
		},
	)
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		filter      bson.D
		expectedIDs []any
	}{
		"DeeplyNested": {
			filter:      bson.D{{"foo.bar.baz.qux.quz", int32(42)}},
			expectedIDs: []any{"document-deeply-nested"},
		},
		"DottedField": {
			filter:      bson.D{{"foo.bar.baz", bson.D{{"qux.quz", int32(42)}}}},
			expectedIDs: []any{},
		},
		"FieldArrayField": {
			filter:      bson.D{{"foo.qaz.0.baz", int32(1)}},
			expectedIDs: []any{"document-deeply-nested"},
		},
		"FieldArrayFieldArrayField": {
			filter:      bson.D{{"wsx.0.edc.0.rfv", int32(1)}},
			expectedIDs: []any{"document-deeply-nested"},
		},
		"FieldID": {
			filter:      bson.D{{"_id.foo", "bar"}},
			expectedIDs: []any{bson.D{{"foo", "bar"}}},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			cursor, err := collection.Find(ctx, tc.filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

// TestQueryNonExistingCollection tests that a query to a non existing collection doesn't fail but returns an empty result.
func TestQueryNonExistingCollection(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)

	cursor, err := collection.Database().Collection("doesnotexist").Find(ctx, bson.D{})
	require.NoError(t, err)

	var actual []bson.D
	err = cursor.All(ctx, &actual)
	require.NoError(t, err)
	require.Len(t, actual, 0)
}

func TestQueryCommandLimitPushDown(t *testing.T) {
	t.Parallel()

	// must use a collection of documents which does not support filter pushdown to test limit pushdown
	s := setup.SetupWithOpts(t, &setup.SetupOpts{Providers: []shareddata.Provider{shareddata.Composites}})
	ctx, collection := s.Ctx, s.Collection

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		filter  bson.D // optional, defaults to bson.D{}
		limit   int64  // optional, defaults to zero which is unlimited
		sort    bson.D // optional, nil to leave sort unset
		optSkip *int64 // optional, nil to leave optSkip unset

		len            int                 // expected length of results
		filterPushdown resultPushdown      // optional, defaults to noPushdown
		limitPushdown  resultPushdown      // optional, defaults to noPushdown
		err            *mongo.CommandError // optional, expected error from MongoDB
		altMessage     string              // optional, alternative error message for FerretDB, ignored if empty
		skip           string              // optional, skip test with a specified reason
	}{
		"Simple": {
			limit:         1,
			len:           1,
			limitPushdown: allPushdown,
		},
		"AlmostAll": {
			limit:         int64(len(shareddata.Composites.Docs()) - 1),
			len:           len(shareddata.Composites.Docs()) - 1,
			limitPushdown: allPushdown,
		},
		"All": {
			limit:         int64(len(shareddata.Composites.Docs())),
			len:           len(shareddata.Composites.Docs()),
			limitPushdown: allPushdown,
		},
		"More": {
			limit:         int64(len(shareddata.Composites.Docs()) + 1),
			len:           len(shareddata.Composites.Docs()),
			limitPushdown: allPushdown,
		},
		"Big": {
			limit:         1000,
			len:           len(shareddata.Composites.Docs()),
			limitPushdown: allPushdown,
		},
		"Zero": {
			limit:         0,
			len:           len(shareddata.Composites.Docs()),
			limitPushdown: noPushdown,
		},
		"IDFilter": {
			filter:         bson.D{{"_id", "array"}},
			limit:          3,
			len:            1,
			filterPushdown: allPushdown,
			limitPushdown:  noPushdown,
		},
		"ValueFilter": {
			filter:         bson.D{{"v", 42}},
			sort:           bson.D{{"_id", 1}},
			limit:          3,
			len:            3,
			filterPushdown: pgPushdown,
			limitPushdown:  noPushdown,
		},
		"DotNotationFilter": {
			filter:         bson.D{{"v.foo", 42}},
			limit:          3,
			len:            3,
			filterPushdown: noPushdown,
			limitPushdown:  noPushdown,
		},
		"ObjectFilter": {
			filter:         bson.D{{"v", bson.D{{"foo", nil}}}},
			limit:          3,
			len:            1,
			filterPushdown: noPushdown,
			limitPushdown:  noPushdown,
		},
		"Sort": {
			sort:           bson.D{{"_id", 1}},
			limit:          2,
			len:            2,
			filterPushdown: noPushdown,
			limitPushdown:  noPushdown,
		},
		"IDFilterSort": {
			filter:         bson.D{{"_id", "array"}},
			sort:           bson.D{{"_id", 1}},
			limit:          3,
			len:            1,
			filterPushdown: allPushdown,
			limitPushdown:  noPushdown,
		},
		"ValueFilterSort": {
			filter:         bson.D{{"v", 42}},
			sort:           bson.D{{"_id", 1}},
			limit:          3,
			len:            3,
			filterPushdown: pgPushdown,
			limitPushdown:  noPushdown,
		},
		"DotNotationFilterSort": {
			filter:         bson.D{{"v.foo", 42}},
			sort:           bson.D{{"_id", 1}},
			limit:          3,
			len:            3,
			filterPushdown: noPushdown,
			limitPushdown:  noPushdown,
		},
		"ObjectFilterSort": {
			filter:         bson.D{{"v", bson.D{{"foo", nil}}}},
			sort:           bson.D{{"_id", 1}},
			limit:          3,
			len:            1,
			filterPushdown: noPushdown,
			limitPushdown:  noPushdown,
		},
		"Skip": {
			optSkip:       pointer.ToInt64(1),
			limit:         2,
			len:           2,
			limitPushdown: noPushdown,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var rest bson.D
			if tc.sort != nil {
				rest = append(rest, bson.E{Key: "sort", Value: tc.sort})
			}

			if tc.optSkip != nil {
				rest = append(rest, bson.E{Key: "skip", Value: tc.optSkip})
			}

			filter := tc.filter
			if filter == nil {
				filter = bson.D{}
			}

			query := append(
				bson.D{
					{"find", collection.Name()},
					{"filter", filter},
					{"limit", tc.limit},
				},
				rest...,
			)

			t.Run("Explain", func(t *testing.T) {
				setup.SkipForMongoDB(t, "pushdown is FerretDB specific feature")

				var res bson.D
				err := collection.Database().RunCommand(ctx, bson.D{{"explain", query}}).Decode(&res)
				if tc.err != nil {
					assert.Nil(t, res)
					AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

					return
				}

				assert.NoError(t, err)

				doc := ConvertDocument(t, res)
				limitPushdown, _ := doc.Get("limitPushdown")
				assert.Equal(t, tc.limitPushdown.PushdownExpected(t), limitPushdown)

				var msg string

				if setup.PushdownDisabled() {
					tc.filterPushdown = noPushdown
					msg = "Filter pushdown is disabled, but target resulted with pushdown"
				}

				filterPushdown, _ := ConvertDocument(t, res).Get("filterPushdown")
				assert.Equal(t, tc.filterPushdown.PushdownExpected(t), filterPushdown, msg)
			})

			t.Run("Find", func(t *testing.T) {
				cursor, err := collection.Database().RunCommandCursor(ctx, query)
				if tc.err != nil {
					AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

					return
				}

				defer cursor.Close(ctx)

				require.NoError(t, err)

				docs := FetchAll(t, ctx, cursor)

				// do not check the content, limit without sort returns randomly ordered documents
				require.Len(t, docs, tc.len)
			})
		})
	}
}

// TestQueryIDDoc checks that the order of fields in the _id document matters.
func TestQueryIDDoc(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	_, err := collection.InsertOne(ctx, bson.D{
		{"_id", bson.D{{"a", int32(1)}, {"z", int32(2)}}},
		{"v", int32(1)},
	})
	require.NoError(t, err)
	_, err = collection.InsertOne(ctx, bson.D{
		{"_id", bson.D{{"a", int32(3)}, {"z", int32(4)}}},
		{"v", int32(2)},
	})
	require.NoError(t, err)

	expected := []bson.D{{
		{"_id", bson.D{{"a", int32(3)}, {"z", int32(4)}}},
		{"v", int32(2)},
	}}
	actual := FilterAll(t, ctx, collection, bson.D{{"_id", bson.D{{"a", int32(3)}, {"z", int32(4)}}}})
	AssertEqualDocumentsSlice(t, expected, actual)

	expected = []bson.D{}
	actual = FilterAll(t, ctx, collection, bson.D{{"_id", bson.D{{"z", int32(4)}, {"a", int32(3)}}}})
	AssertEqualDocumentsSlice(t, expected, actual)
}

func TestQueryShowRecordID(t *testing.T) {
	t.Parallel()

	provider := shareddata.Scalars
	ctx, collection := setup.Setup(t, provider)

	cName := testutil.CollectionName(t) + "capped"
	opts := options.CreateCollection().SetCapped(true).SetSizeInBytes(1000)

	err := collection.Database().CreateCollection(ctx, cName, opts)
	assert.NoError(t, err)

	cappedCollection := collection.Database().Collection(cName)

	res, err := cappedCollection.InsertMany(ctx, shareddata.Docs(provider))
	require.NoError(t, err)
	require.Len(t, res.InsertedIDs, len(provider.Docs()))

	for name, tc := range map[string]struct { //nolint:vet // used for testing only
		collection   *mongo.Collection
		showRecordID bool

		nonZeroRecordID bool // if true, asserts recordID is not zero
	}{
		"CappedCollectionShowRecordID": {
			showRecordID:    true,
			collection:      cappedCollection,
			nonZeroRecordID: true,
		},
		"CappedCollectionShowRecordIDFalse": {
			showRecordID: false,
			collection:   cappedCollection,
		},
		"ShowRecordID": {
			showRecordID: true,
			collection:   collection,
		},
		"ShowRecordIDFalse": {
			showRecordID: false,
			collection:   collection,
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tc.collection, "collection must be set")

			// small batch size is set to ensure getMore sets recordID
			opts := options.Find().SetShowRecordID(tc.showRecordID).SetBatchSize(2)
			cursor, err := tc.collection.Find(ctx, bson.D{}, opts)
			require.NoError(t, err)

			var res []bson.D
			err = cursor.All(ctx, &res)
			require.NoError(t, cursor.Close(ctx))
			require.NoError(t, err)

			for i, r := range res {
				doc := ConvertDocument(t, r)
				recordID, _ := doc.Get("$recordId")
				t.Logf("%dth document with recordID %v", i, recordID)

				if !tc.showRecordID {
					require.Nil(t, recordID)
					return
				}

				require.NotNil(t, recordID)
				if tc.nonZeroRecordID {
					require.NotZero(t, recordID)
				}
			}
		})
	}
}

func TestQueryShowRecordIDErrors(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)

	opts := options.CreateCollection().SetCapped(true).SetSizeInBytes(1000)
	err := collection.Database().CreateCollection(ctx, testutil.CollectionName(t), opts)
	assert.NoError(t, err)

	for name, tc := range map[string]struct {
		showRecordID any

		err        *mongo.CommandError // optional, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"Nil": {
			showRecordID: nil,
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "Field 'showRecordId' should be a boolean value, but found: null",
			},
			altMessage: "BSON field 'find.showRecordId' is the wrong type 'null', expected type 'bool'",
		},
		"Int32": {
			showRecordID: int32(0),
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "Field 'showRecordId' should be a boolean value, but found: int",
			},
			altMessage: "BSON field 'find.showRecordId' is the wrong type 'int', expected type 'bool'",
		},
		"String": {
			showRecordID: "string",
			err: &mongo.CommandError{
				Code:    14,
				Name:    "TypeMismatch",
				Message: "Field 'showRecordId' should be a boolean value, but found: string",
			},
			altMessage: "BSON field 'find.showRecordId' is the wrong type 'string', expected type 'bool'",
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			require.NotNil(t, tc.err, "err must not be nil")

			var res bson.D
			err := collection.Database().RunCommand(ctx, bson.D{
				{"find", collection.Name()},
				{"showRecordId", tc.showRecordID},
			}).Decode(&res)

			AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)
			require.Nil(t, res)
		})
	}
}

func TestFindExactIDSortShortcut(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "target", "x": bson.A{1}, "y": bson.A{2}, "tag": "match"},
		bson.M{"_id": "other", "x": bson.A{3}, "y": 2, "tag": "other"},
		bson.M{"_id": bson.D{{"key", int32(1)}}, "x": bson.A{1}, "y": bson.A{2}},
		bson.M{"_id": 8, "x": bson.A{1}, "y": bson.A{2}},
	})
	require.NoError(t, err)

	sortBy := bson.D{{"x", 1}, {"y", 1}}
	for _, tc := range []struct {
		name      string
		filter    bson.D
		configure func(*options.FindOptions)
		code      int32
	}{
		{"literal", bson.D{{"_id", "target"}}, nil, 0},
		{"literalLimited", bson.D{{"_id", "target"}}, func(o *options.FindOptions) { o.SetLimit(1) }, 0},
		{"literalObject", bson.D{{"_id", bson.D{{"key", int32(1)}}}}, nil, 0},
		{"literalNumeric", bson.D{{"_id", 8}}, nil, 0},
		{"explicitEquality", bson.D{{"_id", bson.D{{"$eq", "target"}}}}, nil, 2},
		{"extraPredicate", bson.D{{"_id", "target"}, {"tag", "match"}}, nil, 2},
		{"skip", bson.D{{"_id", "target"}}, func(o *options.FindOptions) { o.SetSkip(1) }, 2},
		{"hint", bson.D{{"_id", "target"}}, func(o *options.FindOptions) { o.SetHint("_id_") }, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Find().SetSort(sortBy).SetProjection(bson.D{{"_id", 1}})
			if tc.configure != nil {
				tc.configure(opts)
			}
			cursor, err := collection.Find(ctx, tc.filter, opts)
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
			require.EqualValues(t, tc.filter[0].Value, rows[0][0].Value)
		})
	}

	t.Run("invalidSortSpecification", func(t *testing.T) {
		_, err := collection.Find(ctx, bson.D{{"_id", "target"}}, options.Find().SetSort(bson.D{{"x", 0}}))
		require.Error(t, err)
	})
}

func TestQuerySortKeyProjection(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"a", bson.A{4, 2}}, {"pairs", bson.A{bson.D{{"x", 1}, {"y", 7}}, bson.D{{"x", 2}, {"y", 3}}}}},
		bson.D{{"_id", 2}}, bson.D{{"_id", 3}, {"a", bson.A{}}},
	})
	require.NoError(t, err)
	projection := bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "sortKey"}}}}
	for _, tc := range []struct {
		name         string
		filter, sort bson.D
		want         []bson.M
	}{
		{"Compound", bson.D{}, bson.D{{"a", 1}, {"_id", -1}}, []bson.M{
			{"_id": int32(3), "k": bson.A{primitive.Undefined{}, int32(3)}},
			{"_id": int32(2), "k": bson.A{nil, int32(2)}},
			{"_id": int32(1), "k": bson.A{int32(2), int32(1)}},
		}},
		{"Descending", bson.D{{"_id", 1}}, bson.D{{"a", -1}}, []bson.M{{"_id": int32(1), "k": bson.A{int32(4)}}}},
		{"SameElement", bson.D{{"_id", 1}}, bson.D{{"pairs.x", 1}, {"pairs.y", 1}}, []bson.M{{"_id": int32(1), "k": bson.A{int32(1), int32(7)}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Find(ctx, tc.filter, options.Find().SetSort(tc.sort).SetProjection(projection).SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, tc.want, rows)
		})
	}
	t.Run("MetadataOnly", func(t *testing.T) {
		var row bson.M
		err := c.FindOne(ctx, bson.D{{"_id", 3}}, options.FindOne().SetProjection(projection[1:]).SetSort(bson.D{{"_id", 1}})).Decode(&row)
		require.NoError(t, err)
		require.Equal(t, bson.M{"_id": int32(3), "a": bson.A{}, "k": bson.A{int32(3)}}, row)
	})
	for _, sort := range []bson.D{{}, {{"$natural", 1}}} {
		_, err := c.Find(ctx, bson.D{{"_id", 99}}, options.Find().SetProjection(projection).SetSort(sort))
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, int32(2), ce.Code)
	}
}

func TestQueryIndexKeyProjection(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.D{{"_id", 1}, {"a", bson.A{4, 2}}}, bson.D{{"_id", 2}}, bson.D{{"_id", 3}, {"a", bson.A{}}}})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"a", 1}}})
	require.NoError(t, err)
	compound := bson.D{{"a", 1}, {"_id", -1}}
	meta := bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}}
	for _, tc := range []struct {
		name   string
		filter bson.D
		opts   *options.FindOptions
		want   []bson.M
	}{
		{"Scan", bson.D{}, options.Find().SetReturnKey(true), []bson.M{{}, {}, {}}},
		{"ScanMeta", bson.D{}, options.Find().SetProjection(meta), []bson.M{{"_id": int32(1)}, {"_id": int32(2)}, {"_id": int32(3)}}},
		{"Hint", bson.D{}, options.Find().SetReturnKey(true).SetHint("a_1").SetProjection(bson.D{{"_id", 1}}), []bson.M{{"a": primitive.Undefined{}}, {"a": nil}, {"a": int32(2)}}},
		{"Reverse", bson.D{}, options.Find().SetReturnKey(true).SetHint(bson.D{{"a", 1}}).SetSort(bson.D{{"a", -1}}), []bson.M{{"a": int32(4)}, {"a": nil}, {"a": primitive.Undefined{}}}},
		{"Equality", bson.D{{"a", 4}}, options.Find().SetReturnKey(true), []bson.M{{"a": int32(4)}}},
		{"EqualityMeta", bson.D{{"a", 4}}, options.Find().SetProjection(meta), []bson.M{{"_id": int32(1), "k": bson.M{"a": int32(4)}}}},
		{"ID", bson.D{{"_id", 1}}, options.Find().SetReturnKey(true), []bson.M{{"_id": int32(1)}}},
		{"IDMeta", bson.D{{"_id", 1}}, options.Find().SetProjection(meta), []bson.M{{"_id": int32(1)}}},
		{"Bound", bson.D{}, options.Find().SetHint("a_1").SetMin(bson.D{{"a", 3}}).SetReturnKey(true), []bson.M{{"a": int32(4)}}},
		{"SortMeta", bson.D{}, options.Find().SetReturnKey(true).SetHint("a_1").SetSort(bson.D{{"_id", 1}}).SetProjection(bson.D{{"k", bson.D{{"$meta", "sortKey"}}}}).SetLimit(1), []bson.M{{"a": int32(2), "k": bson.A{int32(1)}}}},
		{"Compound", bson.D{{"a", 4}}, options.Find().SetHint(compound).SetReturnKey(true), []bson.M{{"a": int32(4), "_id": int32(1)}}},
		{"CompoundMeta", bson.D{}, options.Find().SetHint(compound).SetProjection(meta).SetLimit(1), []bson.M{{"_id": int32(3), "k": bson.M{"a": primitive.Undefined{}, "_id": int32(3)}}}},
	} {
		if tc.name == "Compound" {
			_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: compound})
			require.NoError(t, err)
		}
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Find(ctx, tc.filter, tc.opts.SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, tc.want, rows)
		})
	}
}

func TestQueryIndexKeyCompoundBounds(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"t", 1}, {"a", bson.A{2, 4, 6}}, {"p", bson.A{
		bson.D{{"x", 1}, {"y", 2}}, bson.D{{"x", 1}, {"y", 4}}, bson.D{{"x", 2}, {"y", 6}},
	}}})
	require.NoError(t, err)
	ta := bson.D{{"t", 1}, {"a", 1}}
	xy := bson.D{{"p.x", 1}, {"p.y", 1}}
	for _, keys := range []bson.D{ta, xy} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		name         string
		hint, filter bson.D
		want         int32
	}{
		{"Equality", ta, bson.D{{"t", 1}, {"a", 4}}, 4},
		{"SuffixOnly", ta, bson.D{{"a", 4}}, 2},
		{"Range", ta, bson.D{{"t", 1}, {"a", bson.D{{"$gt", 3}}}}, 4},
		{"In", ta, bson.D{{"t", 1}, {"a", bson.D{{"$in", bson.A{4, 6}}}}}, 4},
		{"And", ta, bson.D{{"$and", bson.A{bson.D{{"t", 1}}, bson.D{{"a", 4}}}}}, 4},
		{"IndependentRanges", ta, bson.D{{"t", 1}, {"a", bson.D{{"$gt", 3}, {"$lt", 6}}}}, 2},
		{"ElemRange", ta, bson.D{{"t", 1}, {"a", bson.D{{"$elemMatch", bson.D{{"$gt", 3}, {"$lt", 5}}}}}}, 4},
		{"IndependentPaths", xy, bson.D{{"p.x", 1}, {"p.y", 4}}, 2},
		{"SeparateElements", xy, bson.D{{"p.x", 1}, {"p.y", 6}}, 2},
		{"SameElement", xy, bson.D{{"p", bson.D{{"$elemMatch", bson.D{{"x", 1}, {"y", 4}}}}}}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var row bson.M
			err := c.FindOne(ctx, tc.filter, options.FindOne().SetHint(tc.hint).SetReturnKey(true)).Decode(&row)
			require.NoError(t, err)
			require.Equal(t, bson.M{tc.hint[0].Key: int32(1), tc.hint[1].Key: tc.want}, row)
		})
	}
	for _, tc := range []struct {
		name   string
		filter bson.D
		opts   *options.FindOneOptions
		want   int32
	}{
		{"ReverseSuffix", bson.D{{"t", 1}}, options.FindOne().SetSort(bson.D{{"a", -1}}), 6},
		{"ExplicitMin", bson.D{{"t", 1}, {"a", 4}}, options.FindOne().SetMin(bson.D{{"t", 1}, {"a", 1}}), 2},
		{"OtherElementInBounds", bson.D{{"t", 1}, {"a", 2}}, options.FindOne().SetMin(bson.D{{"t", 1}, {"a", 3}}), 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var row bson.M
			err := c.FindOne(ctx, tc.filter, tc.opts.SetHint(ta).SetReturnKey(true)).Decode(&row)
			require.NoError(t, err)
			require.Equal(t, bson.M{"t": int32(1), "a": tc.want}, row)
		})
	}
	_, err = c.InsertOne(ctx, bson.D{{"_id", 2}, {"t", 1}, {"a", bson.A{1, 5}}})
	require.NoError(t, err)
	cur, err := c.Find(ctx, bson.D{{"t", 1}, {"a", bson.D{{"$gte", 4}}}}, options.Find().SetHint(ta).SetProjection(bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}}).SetBatchSize(1))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Equal(t, []bson.M{
		{"_id": int32(1), "k": bson.M{"t": int32(1), "a": int32(4)}},
		{"_id": int32(2), "k": bson.M{"t": int32(1), "a": int32(5)}},
	}, rows)
}

func TestQueryIndexKeyAlternatives(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	pairs := bson.A{bson.D{{"x", 1}, {"y", 2}}, bson.D{{"x", 1}, {"y", 4}}, bson.D{{"x", 2}, {"y", 6}}}
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"t", 1}, {"a", bson.A{2, 4, 6}}, {"g", bson.A{bson.D{{"p", pairs}}}}})
	require.NoError(t, err)
	single := bson.D{{"a", 1}}
	compound := bson.D{{"t", 1}, {"a", 1}}
	nested := bson.D{{"g.p.x", 1}, {"g.p.y", 1}}
	for _, keys := range []bson.D{single, compound, nested} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
		require.NoError(t, err)
	}
	choices := bson.A{bson.D{{"a", 6}}, bson.D{{"a", 4}}}
	elem := func(x, y int) bson.D { return bson.D{{"$elemMatch", bson.D{{"x", x}, {"y", y}}}} }
	for _, tc := range []struct {
		name         string
		hint, filter bson.D
		want         bson.M
	}{
		{"Automatic", nil, bson.D{{"$or", choices}}, bson.M{"a": int32(4)}},
		{"And", single, bson.D{{"$and", bson.A{bson.D{{"$or", choices}}}}}, bson.M{"a": int32(4)}},
		{"Range", single, bson.D{{"$or", bson.A{bson.D{{"a", bson.D{{"$gt", 3}}}}, bson.D{{"a", 1}}}}}, bson.M{"a": int32(4)}},
		{"Unbounded", single, bson.D{{"$or", bson.A{bson.D{{"a", 4}}, bson.D{{"t", 2}}}}}, bson.M{"a": int32(2)}},
		{"Suffix", compound, bson.D{{"t", 1}, {"$or", choices}}, bson.M{"t": int32(1), "a": int32(4)}},
		{"Inner", nested, bson.D{{"g.p", elem(1, 4)}}, bson.M{"g.p.x": int32(1), "g.p.y": int32(4)}},
		{"Outer", nested, bson.D{{"g", bson.D{{"$elemMatch", bson.D{{"p.x", 1}, {"p.y", 4}}}}}}, bson.M{"g.p.x": int32(1), "g.p.y": int32(2)}},
		{"Both", nested, bson.D{{"g", bson.D{{"$elemMatch", bson.D{{"p", elem(2, 6)}}}}}}, bson.M{"g.p.x": int32(2), "g.p.y": int32(6)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.FindOne().SetReturnKey(true)
			if tc.hint != nil {
				opts.SetHint(tc.hint)
			}
			var row bson.M
			require.NoError(t, c.FindOne(ctx, tc.filter, opts).Decode(&row))
			require.Equal(t, tc.want, row)
		})
	}
}

func TestQueryIndexKeyBranchScans(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"a", 2}, {"b", 5}},
		bson.D{{"_id", 2}, {"a", 2}, {"b", 4}},
		bson.D{{"_id", 3}, {"a", 3}, {"b", 5}},
	})
	require.NoError(t, err)
	for _, field := range []string{"a", "b"} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, 1}}})
		require.NoError(t, err)
	}
	a, b := bson.D{{"a", 2}}, bson.D{{"b", 5}}
	meta := bson.D{{"_id", 1}, {"key", bson.D{{"$meta", "indexKey"}}}}
	ka, kb := bson.M{"a": int32(2)}, bson.M{"b": int32(5)}
	for _, tc := range []struct {
		name     string
		branches bson.A
		opts     *options.FindOptions
		want     []bson.M
	}{
		{"Overlap", bson.A{a, b}, options.Find().SetReturnKey(true), []bson.M{ka, ka, kb}},
		{"Reverse", bson.A{b, a}, options.Find().SetProjection(meta), []bson.M{{"_id": int32(1), "key": ka}, {"_id": int32(2), "key": ka}, {"_id": int32(3), "key": kb}}},
		{"Skip", bson.A{a, b}, options.Find().SetReturnKey(true).SetSkip(2).SetLimit(1), []bson.M{kb}},
		{"Unindexed", bson.A{a, bson.D{{"c", 1}}}, options.Find().SetReturnKey(true), []bson.M{{}, {}}},
		{"Sort", bson.A{a, b}, options.Find().SetReturnKey(true).SetSort(bson.D{{"_id", 1}}), []bson.M{{"_id": int32(1)}, {"_id": int32(2)}, {"_id": int32(3)}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Find(ctx, bson.D{{"$or", tc.branches}}, tc.opts.SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, tc.want, rows)
		})
	}

	t.Run("TypedIDs", func(t *testing.T) {
		_, err := c.InsertOne(ctx, bson.D{{"_id", "1"}, {"a", 2}, {"b", 5}})
		require.NoError(t, err)
		cur, err := c.Find(ctx, bson.D{{"$or", bson.A{a, b}}}, options.Find().SetProjection(meta).SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.ElementsMatch(t, []bson.M{{"_id": int32(1), "key": ka}, {"_id": "1", "key": ka}, {"_id": int32(2), "key": ka}, {"_id": int32(3), "key": kb}}, rows)
	})
}

func TestQueryIndexKeyCompoundBranches(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"t", 1}, {"a", bson.A{2, 4, 6}}})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"t", 1}, {"a", 1}}})
	require.NoError(t, err)
	for _, first := range []int32{4, 6} {
		filter := bson.D{{"$or", bson.A{bson.D{{"t", 1}, {"a", first}}, bson.D{{"t", 1}, {"a", 10 - first}}}}}
		cur, err := c.Find(ctx, filter, options.Find().SetReturnKey(true))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Equal(t, []bson.M{{"t": int32(1), "a": first}}, rows)
	}
}

func TestQueryIndexKeySortedUnion(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"a", 2}, {"b", 5}, {"r", 2}},
		bson.D{{"_id", 2}, {"a", 2}, {"b", 4}, {"r", 3}},
		bson.D{{"_id", 3}, {"a", 3}, {"b", 5}, {"r", 1}},
	})
	require.NoError(t, err)
	for _, field := range []string{"a", "b"} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, 1}}})
		require.NoError(t, err)
	}
	a, b := bson.D{{"a", 2}}, bson.D{{"b", 5}}
	union := bson.D{{"$or", bson.A{a, b}}}
	bound := bson.D{{"r", bson.D{{"$lte", 2}}}}
	ka, kb := bson.M{"a": int32(2)}, bson.M{"b": int32(5)}
	meta := bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}, {"s", bson.D{{"$meta", "sortKey"}}}}
	asc := bson.D{{"r", 1}}
	for _, tc := range []struct {
		name   string
		filter bson.D
		opts   *options.FindOptions
		want   []bson.M
	}{
		{"FullSort", union, options.Find().SetSort(asc).SetReturnKey(true), []bson.M{kb, ka, ka}},
		{"Descending", union, options.Find().SetSort(bson.D{{"r", -1}}).SetReturnKey(true), []bson.M{ka, ka, kb}},
		{"Page", union, options.Find().SetSort(asc).SetProjection(meta).SetSkip(1).SetLimit(1), []bson.M{{"_id": int32(1), "k": ka, "s": bson.A{int32(2)}}}},
		{"Compound", union, options.Find().SetSort(bson.D{{"r", 1}, {"_id", 1}}).SetProjection(meta), []bson.M{
			{"_id": int32(3), "k": kb, "s": bson.A{int32(1), int32(3)}},
			{"_id": int32(1), "k": ka, "s": bson.A{int32(2), int32(1)}},
			{"_id": int32(2), "k": ka, "s": bson.A{int32(3), int32(2)}},
		}},
		{"OuterAnd", bson.D{{"$and", bson.A{union, bound}}}, options.Find().SetSort(asc).SetReturnKey(true), []bson.M{kb, ka}},
		{"BranchAnd", bson.D{{"$or", bson.A{bson.D{{"$and", bson.A{a, bson.D{{"r", 3}}}}}, b}}}, options.Find().SetSort(asc).SetReturnKey(true), []bson.M{kb, kb, ka}},
		{"NestedOr", bson.D{{"$or", bson.A{a, bson.D{{"$or", bson.A{b, bson.D{{"a", 8}}}}}}}}, options.Find().SetSort(asc).SetReturnKey(true), []bson.M{kb, ka, ka}},
		{"Unindexed", bson.D{{"$or", bson.A{a, bson.D{{"other", 1}}}}}, options.Find().SetSort(asc).SetReturnKey(true), []bson.M{{}, {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := c.Find(ctx, tc.filter, tc.opts.SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, tc.want, rows)
		})
	}
}

func TestQueryIndexKeyPlanar(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"p", bson.A{1, 2}}, {"a", 4}},
		bson.D{{"_id", 2}, {"p", bson.A{2, 1}}},
		bson.D{{"_id", 3}, {"p", bson.A{0, 0}}, {"a", bson.A{1, 2}}},
		bson.D{{"_id", 4}, {"p", bson.A{-180, 180}}},
		bson.D{{"_id", 5}},
		bson.D{{"_id", 6}, {"p", bson.A{bson.A{3, 3}, bson.A{1, 1}}}},
	})
	require.NoError(t, err)
	keys := bson.D{{"p", "2d"}, {"a", 1}}
	name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
	require.NoError(t, err)
	hash := func(b ...byte) primitive.Binary { return primitive.Binary{Subtype: 128, Data: b} }
	expected := []bson.M{
		{"p": hash(85, 85, 85, 85, 85, 85, 80, 0), "a": nil},
		{"p": hash(192, 0, 0, 0, 0, 0, 0, 0), "a": bson.A{int32(1), int32(2)}},
		{"p": hash(192, 0, 207, 60, 0, 207, 48, 0), "a": nil},
		{"p": hash(192, 1, 158, 120, 1, 158, 112, 0), "a": int32(4)},
		{"p": hash(192, 2, 109, 180, 2, 109, 176, 0), "a": nil},
	}
	for _, hint := range []any{name, keys} {
		cur, err := c.Find(ctx, bson.D{}, options.Find().SetHint(hint).SetReturnKey(true).SetBatchSize(1))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		require.Equal(t, expected, rows)
	}
	filter := bson.D{{"p", bson.D{{"$geoWithin", bson.D{{"$box", bson.A{bson.A{0, 0}, bson.A{4, 4}}}}}}}}
	cur, err := c.Find(ctx, filter, options.Find().SetProjection(bson.D{{"_id", 1}, {"key", bson.D{{"$meta", "indexKey"}}}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Equal(t, []bson.M{{"_id": int32(3), "key": expected[1]}, {"_id": int32(6), "key": expected[2]}, {"_id": int32(1), "key": expected[3]}, {"_id": int32(2), "key": expected[4]}}, rows)
}

func TestQueryIndexKeyPlanarPrecision(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"p", bson.A{1, 2}}})
	require.NoError(t, err)
	name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"p", "2d"}}, Options: options.Index().SetMin(0).SetMax(16).SetBits(4)})
	require.NoError(t, err)
	var row bson.M
	require.NoError(t, c.FindOne(ctx, bson.D{}, options.FindOne().SetHint(name).SetReturnKey(true)).Decode(&row))
	require.Equal(t, bson.M{"p": primitive.Binary{Subtype: 128, Data: []byte{6, 0, 0, 0, 0, 0, 0, 0}}}, row)
}

func TestQueryIndexKeySpecialScans(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		keys, filter bson.D
	}{
		{"Text", bson.D{{"title", "text"}}, bson.D{{"$text", bson.D{{"$search", "apple"}}}}},
		{"Near", bson.D{{"p", "2d"}}, bson.D{{"p", bson.D{{"$near", bson.A{0, 0}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			_, err := c.InsertOne(ctx, bson.D{{"_id", 1}, {"title", "apple"}, {"p", bson.A{1, 1}}})
			require.NoError(t, err)
			_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: tc.keys})
			require.NoError(t, err)
			var row bson.M
			require.NoError(t, c.FindOne(ctx, tc.filter, options.FindOne().SetReturnKey(true)).Decode(&row))
			require.Empty(t, row)
			projection := bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}}
			require.NoError(t, c.FindOne(ctx, tc.filter, options.FindOne().SetProjection(projection)).Decode(&row))
			require.Equal(t, bson.M{"_id": int32(1)}, row)
		})
	}
}

func TestQueryIndexKeySphere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		version       int32
		first, second any
	}{
		{"V1", 1, "0f20000000000000", "0f20000123130023"},
		{"V2", 2, "0f20000000000000", "0f20000123130023"},
		{"V3", 3, int64(1152921504606846977), int64(1153886977999746825)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			point := bson.D{{"type", "Point"}, {"coordinates", bson.A{1, 2}}}
			_, err := c.InsertMany(ctx, []any{bson.D{{"_id", 1}, {"p", bson.A{0, 0}}}, bson.D{{"_id", 2}, {"p", point}}})
			require.NoError(t, err)
			keys := bson.D{{"p", "2dsphere"}}
			name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: options.Index().SetSphereVersion(tc.version)})
			require.NoError(t, err)
			for _, hint := range []any{name, keys} {
				cur, err := c.Find(ctx, bson.D{}, options.Find().SetHint(hint).SetReturnKey(true))
				require.NoError(t, err)
				var rows []bson.M
				require.NoError(t, cur.All(ctx, &rows))
				require.Equal(t, []bson.M{{"p": tc.first}, {"p": tc.second}}, rows)
			}
			if tc.version != 3 {
				return
			}
			for _, expr := range []bson.D{
				{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{1, 2}, 0.01}}}}},
				{{"$geoIntersects", bson.D{{"$geometry", point}}}},
			} {
				var row bson.M
				err := c.FindOne(ctx, bson.D{{"p", expr}}, options.FindOne().SetProjection(bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}})).Decode(&row)
				require.NoError(t, err)
				require.Equal(t, bson.M{"_id": int32(2), "k": bson.M{"p": tc.second}}, row)
			}
		})
	}
}

func TestQueryIndexKeyPartialPlanar(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{bson.D{{"_id", 1}, {"p", bson.A{0, 0}}, {"active", true}}, bson.D{{"_id", 2}, {"p", bson.A{2, 2}}, {"active", false}}})
	require.NoError(t, err)
	keys := bson.D{{"p", "2d"}}
	name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys, Options: options.Index().SetPartialFilterExpression(bson.D{{"active", true}})})
	require.NoError(t, err)
	box := bson.D{{"p", bson.D{{"$geoWithin", bson.D{{"$box", bson.A{bson.A{-1, -1}, bson.A{3, 3}}}}}}}}
	key := bson.M{"p": primitive.Binary{Subtype: 128, Data: []byte{192, 0, 0, 0, 0, 0, 0, 0}}}
	for _, tc := range []struct {
		name   string
		filter bson.D
		hint   any
		want   []bson.M
	}{
		{"Hint", bson.D{}, name, []bson.M{key}},
		{"Pattern", box, keys, []bson.M{key}},
		{"Ineligible", box, nil, []bson.M{{}, {}}},
		{"Eligible", append(box, bson.E{"active", true}), nil, []bson.M{key}},
		{"Excluded", bson.D{{"active", false}}, name, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Find().SetReturnKey(true)
			if tc.hint != nil {
				opts.SetHint(tc.hint)
			}
			cur, err := c.Find(ctx, tc.filter, opts)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, tc.want, rows)
		})
	}
}

func TestQueryIndexKeySphereCompound(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"t", 1}, {"p", bson.A{1, 2}}},
		bson.D{{"t", 1}, {"p", bson.A{0, -80}}},
		bson.D{{"t", 1}},
	})
	require.NoError(t, err)
	keys := bson.D{{"t", 1}, {"p", "2dsphere"}}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
	require.NoError(t, err)
	cur, err := c.Find(ctx, bson.D{}, options.Find().SetHint(keys).SetReturnKey(true).SetBatchSize(1))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Equal(t, []bson.M{
		{"t": int32(1), "p": int64(-5728711389669580829)},
		{"t": int32(1), "p": int64(1153886977999746825)},
	}, rows)
}

func TestQueryIndexKeySphereMultiple(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"t", bson.A{4, 2}}, {"p", bson.A{0, 0}}, {"q", bson.A{1, 2}}},
		bson.D{{"_id", 2}, {"t", 1}, {"p", bson.A{1, 2}}},
		bson.D{{"_id", 3}, {"t", 3}, {"q", bson.A{0, 0}}},
		bson.D{{"_id", 4}, {"t", 2}},
		bson.D{{"_id", 5}, {"t", bson.A{}}, {"p", bson.A{0, 0}}, {"q", nil}},
	})
	require.NoError(t, err)
	keys := bson.D{{"t", 1}, {"p", "2dsphere"}, {"q", "2dsphere"}}
	name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
	require.NoError(t, err)
	origin, other := int64(1152921504606846977), int64(1153886977999746825)
	all := []bson.M{
		{"t": primitive.Undefined{}, "p": origin, "q": nil},
		{"t": int32(1), "p": other, "q": nil},
		{"t": int32(2), "p": origin, "q": other},
		{"t": int32(3), "p": nil, "q": origin},
	}
	within := bson.D{{"$geoWithin", bson.D{{"$centerSphere", bson.A{bson.A{0, 0}, 1}}}}}
	for _, tc := range []struct {
		name   string
		hint   any
		filter bson.D
		want   []bson.M
	}{
		{"ByName", name, bson.D{}, all},
		{"ByPattern", keys, bson.D{}, all},
		{"FullScan", name, bson.D{{"t", 4}}, all[2:3]},
		{"BoundPrefix", nil, bson.D{{"t", 4}, {"q", within}}, []bson.M{{"t": int32(4), "p": origin, "q": other}}},
		{"NoPrefix", nil, bson.D{{"q", within}}, []bson.M{{}, {}}},
		{"SecondPointOnly", name, bson.D{{"t", 3}, {"q", within}}, all[3:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := options.Find().SetReturnKey(true).SetBatchSize(1)
			if tc.hint != nil {
				opts.SetHint(tc.hint)
			}
			cur, err := c.Find(ctx, tc.filter, opts)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Equal(t, tc.want, rows)
		})
	}
}

func TestQueryIndexKeySphereArraySuffix(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertOne(ctx, bson.D{{"p", bson.A{0, 0}}, {"q", bson.A{1, 2}}, {"t", bson.A{2, 4}}})
	require.NoError(t, err)
	keys := bson.D{{"p", "2dsphere"}, {"q", "2dsphere"}, {"t", -1}}
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: keys})
	require.NoError(t, err)
	var row bson.M
	projection := bson.D{{"_id", 0}, {"k", bson.D{{"$meta", "indexKey"}}}, {"t", 1}}
	err = c.FindOne(ctx, bson.D{}, options.FindOne().SetHint(keys).SetProjection(projection)).Decode(&row)
	require.NoError(t, err)
	require.Equal(t, bson.M{"t": bson.A{int32(2), int32(4)}, "k": bson.M{"p": int64(1152921504606846977), "q": int64(1153886977999746825), "t": int32(4)}}, row)
}

func TestQueryIndexKeySphereGeometries(t *testing.T) {
	t.Parallel()
	line := bson.A{bson.A{1, 2}, bson.A{2, 3}}
	polygon := bson.A{bson.A{bson.A{1, 2}, bson.A{2, 2}, bson.A{2, 3}, bson.A{1, 2}}}
	geometry := func(kind string, coords bson.A) bson.D { return bson.D{{"type", kind}, {"coordinates", coords}} }
	shapes := []bson.D{
		geometry("LineString", line), geometry("Polygon", polygon), geometry("MultiPoint", line),
		geometry("MultiLineString", bson.A{line, bson.A{bson.A{4, 4}, bson.A{5, 5}}}),
		geometry("MultiPolygon", bson.A{polygon}),
		{{"type", "GeometryCollection"}, {"geometries", bson.A{geometry("Point", bson.A{1, 2}), geometry("Point", bson.A{2, 3})}}},
	}
	for _, tc := range []struct {
		name    string
		version int32
		want    []any
	}{
		{"V3", 3, []any{int64(1153870383141617664), int64(1153870383141617664), int64(1153886978089943040), int64(1153870383141617664), int64(1153870383141617664), int64(1153886978089943040)}},
		{"V2", 2, []any{"0f20000122330", "0f2000012233", "0f20000123130023", "0f2000012233", "0f2000012233", "0f20000123130023"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			for i, shape := range shapes {
				_, err := c.InsertOne(ctx, bson.D{{"_id", i}, {"p", shape}})
				require.NoError(t, err)
			}
			name, err := c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"p", "2dsphere"}}, Options: options.Index().SetSphereVersion(tc.version)})
			require.NoError(t, err)
			projection := bson.D{{"_id", 1}, {"key", bson.D{{"$meta", "indexKey"}}}}
			cur, err := c.Find(ctx, bson.D{}, options.Find().SetHint(name).SetProjection(projection).SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, len(shapes))
			for _, row := range rows {
				id := row["_id"].(int32)
				assert.Equal(t, bson.M{"p": tc.want[id]}, row["key"], "geometry %d", id)
			}
			for _, query := range []struct {
				shape   bson.D
				legacy  []any
				current []any
			}{
				{geometry("Point", bson.A{1, 2}), []any{"0f20000123130", "0f2000012313", "0f20000123130023", "0f2000012313", "0f2000012313", "0f20000123130023"}, []any{int64(1153887975327662080), int64(1153887975327662080), int64(1153886978089943040), int64(1153887975327662080), int64(1153887975327662080), int64(1153886978089943040)}},
				{geometry("Point", bson.A{2, 3}), []any{"0f20003113201", "0f2000311320", "0f20003113201132", "0f20003113201", "0f2000311320", "0f20003113201132"}, []any{int64(1160504561425711104), int64(1160504836303618048), int64(1160504546661761024), int64(1160503736791990272), int64(1160504836303618048), int64(1160504546661761024)}},
				{geometry("MultiPoint", bson.A{bson.A{2, 3}, bson.A{8, 8}}), []any{"0f20003113201", "0f2000311320", "0f20003113201132", "0f20003113201", "0f2000311320", "0f20003113201132"}, []any{int64(1160504561425711104), int64(1160504836303618048), int64(1160504546661761024), int64(1160503736791990272), int64(1160504836303618048), int64(1160504546661761024)}},
				{geometry("LineString", bson.A{bson.A{1.8, 1}, bson.A{1.8, 4}}),
					[]any{"0f2000312033", "0f20000212", nil, "0f2000312033", "0f20000212", nil},
					[]any{int64(1160555413838495744), int64(1154276102932267008), nil, int64(1160555413838495744), int64(1154276102932267008), nil}},
				{geometry("Polygon", bson.A{bson.A{bson.A{1.7, 1}, bson.A{2.5, 1}, bson.A{2.5, 4}, bson.A{1.7, 4}, bson.A{1.7, 1}}}),
					[]any{"0f200002110011", "0f200002102", "0f20003113201132", "0f200002110011", "0f200002102", "0f20003113201132"},
					[]any{int64(1154224082288377856), int64(1154210132234600448), int64(1160504546661761024), int64(1154240918560178176), int64(1154210132234600448), int64(1160504546661761024)}},
			} {
				want := query.current
				if tc.version == 2 {
					want = query.legacy
				}
				filter := bson.D{{"p", bson.D{{"$geoIntersects", bson.D{{"$geometry", query.shape}}}}}}
				cur, err = c.Find(ctx, filter, options.Find().SetProjection(projection))
				require.NoError(t, err)
				rows = nil
				require.NoError(t, cur.All(ctx, &rows))
				var expected []bson.M
				for id, k := range want {
					if k != nil {
						expected = append(expected, bson.M{"_id": int32(id), "key": bson.M{"p": k}})
					}
				}
				assert.ElementsMatch(t, expected, rows, "intersect with %v", query.shape)
			}
		})
	}
}

func TestQueryIndexKeySphereLevels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		version int32
		lo, hi  any
		code    int32
		want    any
	}{
		{"LineV2", 2, 6, 8, 0, "0f20000122"},
		{"LineV3", 3, 6, 8, 0, int64(1153853890467201024)},
		{"Negative", 3, -1, 8, 16747, nil},
		{"TooFine", 3, 6, 31, 16748, nil},
		{"Reversed", 3, 8, 6, 16749, nil},
		{"Fraction", 3, 6, 8.5, 2, nil},
		{"String", 3, "6", 8, 14, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			spec := bson.D{{"name", "s"}, {"key", bson.D{{"p", "2dsphere"}}}, {"2dsphereIndexVersion", tc.version}, {"coarsestIndexedLevel", tc.lo}, {"finestIndexedLevel", tc.hi}}
			err := c.Database().RunCommand(ctx, bson.D{{"createIndexes", c.Name()}, {"indexes", bson.A{spec}}}).Err()
			if tc.code != 0 {
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.Equal(t, tc.code, ce.Code)
				return
			}
			require.NoError(t, err)
			cur, err := c.Indexes().List(ctx)
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.Len(t, rows, 2)
			require.Equal(t, int32(6), rows[1]["coarsestIndexedLevel"])
			require.Equal(t, int32(8), rows[1]["finestIndexedLevel"])
			_, err = c.InsertOne(ctx, bson.D{{"p", bson.D{{"type", "LineString"}, {"coordinates", bson.A{bson.A{1, 2}, bson.A{2, 3}}}}}})
			require.NoError(t, err)
			var key bson.M
			require.NoError(t, c.FindOne(ctx, bson.D{}, options.FindOne().SetHint("s").SetReturnKey(true)).Decode(&key))
			require.Equal(t, tc.want, key["p"])
		})
	}
}

func TestQueryIndexKeyLegacySphere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		compound, sparse bool
	}{
		{"Single", false, false}, {"SingleSparse", false, true}, {"Compound", true, false}, {"CompoundSparse", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			pattern := bson.D{{"p", "2dsphere"}}
			if tc.compound {
				pattern = append(bson.D{{"a", 1}}, pattern...)
			}
			spec := bson.D{{"name", "s"}, {"key", pattern}, {"2dsphereIndexVersion", 1}, {"sparse", tc.sparse}}
			require.NoError(t, c.Database().RunCommand(ctx, bson.D{{"createIndexes", c.Name()}, {"indexes", bson.A{spec}}}).Err())
			start := bson.A{1, 2}
			end := bson.A{2, 3}
			docs := []any{
				bson.D{{"_id", 0}},
				bson.D{{"_id", 1}, {"a", 3}},
				bson.D{{"_id", 2}, {"p", start}},
				bson.D{{"_id", 3}, {"p", bson.D{{"type", "Point"}, {"coordinates", start}}}},
				bson.D{{"_id", 4}, {"p", bson.D{{"type", "LineString"}, {"coordinates", bson.A{start, end}}}}},
				bson.D{{"_id", 5}, {"p", bson.D{{"type", "Polygon"}, {"coordinates", bson.A{bson.A{start, bson.A{2, 2}, end, start}}}}}},
			}
			_, err := c.InsertMany(ctx, docs)
			require.NoError(t, err)
			cur, err := c.Find(ctx, bson.D{}, options.Find().SetHint("s").SetProjection(bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}}))
			require.NoError(t, err)
			var got []bson.M
			require.NoError(t, cur.All(ctx, &got))
			var want, keys []bson.M
			for i, v := range []any{nil, nil, "0f20000123130023", "0f20000123130023", "0f20000122330", "0f2000012233"} {
				key := bson.M{"p": v}
				if tc.compound {
					key["a"] = nil
					if i == 1 {
						key["a"] = int32(3)
					}
				}
				keys = append(keys, key)
				want = append(want, bson.M{"_id": int32(i), "k": key})
			}
			require.ElementsMatch(t, want, got)
			cur, err = c.Find(ctx, bson.D{}, options.Find().SetHint("s").SetReturnKey(true))
			require.NoError(t, err)
			var returned []bson.M
			require.NoError(t, cur.All(ctx, &returned))
			require.ElementsMatch(t, keys, returned)
		})
	}
}

func TestQueryIndexKeyConjoinedUnions(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	_, err := c.InsertMany(ctx, []any{
		bson.D{{"_id", 1}, {"a", 1}, {"c", 1}}, bson.D{{"_id", 2}, {"b", 2}, {"d", 2}},
		bson.D{{"_id", 3}, {"a", 1}, {"b", 2}, {"c", 1}, {"d", 2}}, bson.D{{"_id", 4}, {"a", 1}},
	})
	require.NoError(t, err)
	for _, field := range []string{"a", "b", "c", "d"} {
		_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, 1}}})
		require.NoError(t, err)
	}
	union := func(a, b string) bson.D { return bson.D{{"$or", bson.A{bson.D{{a, 1}}, bson.D{{b, 2}}}}} }
	ab, cd, partial := union("a", "b"), union("c", "d"), union("c", "u")
	for _, tc := range []struct {
		name          string
		first, second bson.D
		field         string
		third         bool
	}{
		{"Selective", ab, cd, "c", true}, {"Reverse", cd, ab, "c", true}, {"Incomplete", partial, ab, "a", false}, {"SameField", ab, union("c", "c"), "c", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{"$and", bson.A{tc.first, tc.second}}}
			key := bson.M{tc.field: int32(1)}
			want := []bson.M{{"_id": int32(1), "k": key}, {"_id": int32(3), "k": key}}
			keys := []bson.M{key, key}
			if tc.third {
				d := bson.M{"d": int32(2)}
				want = append(want, bson.M{"_id": int32(2), "k": d})
				keys = append(keys, d)
			}
			cur, err := c.Find(ctx, filter, options.Find().SetProjection(bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}}).SetBatchSize(1))
			require.NoError(t, err)
			var rows []bson.M
			require.NoError(t, cur.All(ctx, &rows))
			require.ElementsMatch(t, want, rows)
			cur, err = c.Find(ctx, filter, options.Find().SetReturnKey(true))
			require.NoError(t, err)
			rows = nil
			require.NoError(t, cur.All(ctx, &rows))
			require.ElementsMatch(t, keys, rows)
		})
	}

	// Documents outside the planning sample must still reach the cursor.
	var extra []any
	for i := 0; i < 110; i++ {
		extra = append(extra, bson.D{{"a", 1}})
	}
	extra = append(extra, bson.D{{"b", 2}, {"d", 2}})
	_, err = c.InsertMany(ctx, extra)
	require.NoError(t, err)
	cur, err := c.Find(ctx, bson.D{{"$and", bson.A{ab, cd}}}, options.Find().SetReturnKey(true).SetBatchSize(1))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.ElementsMatch(t, []bson.M{{"c": int32(1)}, {"c": int32(1)}, {"d": int32(2)}, {"d": int32(2)}}, rows)
}

func TestQueryIndexKeyUnionTrial(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		skew          bool
		first, second string
	}{
		{"Tie", false, "b", "a"}, {"LateSkew", true, "d", "c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			docs := []any{bson.D{{"_id", 1}, {"a", 1}, {"c", 1}}, bson.D{{"_id", 2}, {"b", 2}, {"d", 2}}, bson.D{{"_id", 3}, {"a", 1}, {"b", 2}, {"c", 1}, {"d", 2}}}
			for i := 0; i < 110; i++ {
				docs = append(docs, bson.D{{"other", i}})
			}
			if tc.skew {
				for i := 0; i < 12; i++ {
					docs = append(docs, bson.D{{"a", 1}})
				}
			}
			_, err := c.InsertMany(ctx, docs)
			require.NoError(t, err)
			for _, field := range []string{"d", "c", "b", "a"} {
				_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{field, 1}}})
				require.NoError(t, err)
			}
			ab := bson.D{{"$or", bson.A{bson.D{{"a", 1}}, bson.D{{"b", 2}}}}}
			cd := bson.D{{"$or", bson.A{bson.D{{"c", 1}}, bson.D{{"d", 2}}}}}
			for _, groups := range []bson.A{{ab, cd}, {cd, ab}} {
				cur, err := c.Find(ctx, bson.D{{"$and", groups}}, options.Find().SetReturnKey(true).SetBatchSize(1))
				require.NoError(t, err)
				var got []bson.M
				require.NoError(t, cur.All(ctx, &got))
				require.Equal(t, []bson.M{{tc.first: int32(2)}, {tc.first: int32(2)}, {tc.second: int32(1)}}, got)
			}
		})
	}
}

func TestQueryIndexKeyCompetingCompound(t *testing.T) {
	t.Parallel()
	for _, reverse := range []bool{false, true} {
		name := "Forward"
		if reverse {
			name = "Reverse"
		}
		t.Run(name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			var docs []any
			for i := 0; i < 30; i++ {
				docs = append(docs, bson.D{{"_id", i}, {"t", 1}, {"a", i % 5}, {"b", i % 3}, {"r", 30 - i}})
			}
			_, err := c.InsertMany(ctx, docs)
			require.NoError(t, err)
			patterns := []bson.D{{{"t", 1}, {"a", 1}}, {{"t", 1}, {"b", 1}}, {{"t", 1}, {"b", 1}, {"r", 1}}, {{"t", 1}, {"r", 1}}}
			for i := range patterns {
				j := i
				if reverse {
					j = len(patterns) - 1 - i
				}
				_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: patterns[j]})
				require.NoError(t, err)
			}
			tenant := bson.D{{"t", 1}}
			pair := bson.D{{"t", 1}, {"b", 2}}
			descending := bson.D{{"r", -1}}
			all := func(int) bool { return true }
			byB := func(i int) bool { return i%3 == 2 }
			tie := 0
			if reverse {
				tie = 3
			}
			for _, tc := range []struct {
				name         string
				filter, sort bson.D
				hint         any
				winner       int
				match        func(int) bool
			}{
				{"CatalogTie", tenant, nil, nil, tie, all},
				{"Narrow", pair, nil, nil, 1, byB},
				{"FullPrefix", bson.D{{"t", 1}, {"b", 2}, {"r", 1}}, nil, nil, 2, func(i int) bool { return i == 29 }},
				{"SortSuffix", pair, descending, nil, 2, byB},
				{"TenantSort", tenant, descending, nil, 3, all},
				{"RangeSort", bson.D{{"t", 1}, {"b", bson.D{{"$gte", 1}}}}, descending, nil, 3, func(i int) bool { return i%3 >= 1 }},
				{"Hint", pair, nil, patterns[0], 0, byB},
			} {
				t.Run(tc.name, func(t *testing.T) {
					for _, meta := range []bool{false, true} {
						opts := options.Find().SetBatchSize(2)
						if tc.sort != nil {
							opts.SetSort(tc.sort)
						}
						if tc.hint != nil {
							opts.SetHint(tc.hint)
						}
						if meta {
							opts.SetProjection(bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}})
						} else {
							opts.SetReturnKey(true)
						}
						cur, err := c.Find(ctx, tc.filter, opts)
						require.NoError(t, err)
						var rows []bson.M
						require.NoError(t, cur.All(ctx, &rows))
						var want []bson.M
						for i := 0; i < 30; i++ {
							if !tc.match(i) {
								continue
							}
							values := bson.M{"t": int32(1), "a": int32(i % 5), "b": int32(i % 3), "r": int32(30 - i)}
							k := bson.M{}
							for _, part := range patterns[tc.winner] {
								k[part.Key] = values[part.Key]
							}
							if meta {
								k = bson.M{"_id": int32(i), "k": k}
							}
							want = append(want, k)
						}
						if tc.sort != nil {
							require.Equal(t, want, rows)
						} else {
							require.ElementsMatch(t, want, rows)
						}
					}
				})
			}
		})
	}
}

func TestQueryIndexKeyCompoundSelectivity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, first, rare, winner string }{
		{"RareA", "b", "a", "a"}, {"RareB", "a", "b", "b"}, {"TieA", "a", "", "a"}, {"TieB", "b", "", "b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			var docs []any
			for i := 0; i < 60; i++ {
				a, b := i%2, i%2
				if tc.rare == "a" {
					a = i % 10
				}
				if tc.rare == "b" {
					b = i % 10
				}
				docs = append(docs, bson.D{{"_id", i}, {"t", 1}, {"a", a}, {"b", b}})
			}
			_, err := c.InsertMany(ctx, docs)
			require.NoError(t, err)
			fields := []string{"a", "b"}
			if tc.first == "b" {
				fields = []string{"b", "a"}
			}
			for _, field := range fields {
				_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{"t", 1}, {field, 1}}})
				require.NoError(t, err)
			}
			filter := bson.D{{"t", 1}, {"a", 1}, {"b", bson.D{{"$eq", 1}}}}
			for _, hint := range []bool{false, true} {
				opts := options.Find().SetBatchSize(2).SetProjection(bson.D{{"_id", 1}, {"k", bson.D{{"$meta", "indexKey"}}}})
				field := tc.winner
				if hint {
					field = tc.first
					opts.SetHint(bson.D{{"t", 1}, {field, 1}})
				}
				cur, err := c.Find(ctx, filter, opts)
				require.NoError(t, err)
				var got, want []bson.M
				require.NoError(t, cur.All(ctx, &got))
				step := 2
				if tc.rare != "" {
					step = 10
				}
				for i := 1; i < 60; i += step {
					want = append(want, bson.M{"_id": int32(i), "k": bson.M{"t": int32(1), field: int32(1)}})
				}
				require.ElementsMatch(t, want, got)
				opts.Projection = nil
				cur, err = c.Find(ctx, filter, opts.SetReturnKey(true))
				require.NoError(t, err)
				got = nil
				require.NoError(t, cur.All(ctx, &got))
				for i := range want {
					want[i] = want[i]["k"].(bson.M)
				}
				require.Equal(t, want, got)
			}
		})
	}
}

func TestQueryIndexKeyMultikeyTrial(t *testing.T) {
	t.Parallel()
	repeated := make(bson.A, 4096)
	for i := range repeated {
		repeated[i] = 1
	}
	for _, tc := range []struct {
		name   string
		values bson.A
		scalar bool
	}{
		{"LateDistinct", append(repeated, 2), true},
		{"Distinct", bson.A{1, 2, 3, 4}, true},
		{"Duplicates", bson.A{1, 1, 1, 1}, false},
		{"NumericEquivalence", bson.A{int32(1), int64(1), float64(1)}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, c := setup.Setup(t)
			var docs []any
			for i := 0; i < 18; i++ {
				docs = append(docs, bson.D{{"_id", i}, {"t", 1}, {"a", 1}, {"b", 1}, {"x", tc.values}, {"y", 5}})
			}
			_, err := c.InsertMany(ctx, docs)
			require.NoError(t, err)
			arrayIndex := bson.D{{"t", 1}, {"a", 1}, {"x", 1}}
			scalarIndex := bson.D{{"t", 1}, {"b", 1}, {"y", 1}}
			for _, pattern := range []bson.D{arrayIndex, scalarIndex} {
				_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: pattern})
				require.NoError(t, err)
			}
			for _, filter := range []bson.D{{{"t", 1}}, {{"t", 1}, {"a", 1}, {"b", 1}}, {{"t", 1}, {"a", 1}, {"b", 1}, {"x", 1}, {"y", 5}}} {
				for _, hint := range []bool{false, true} {
					opts := options.Find().SetReturnKey(true).SetBatchSize(2)
					want := bson.M{"t": int32(1), "a": int32(1), "x": int32(1)}
					if hint {
						opts.SetHint(arrayIndex)
					} else if tc.scalar && filter.Map()["x"] == nil {
						want = bson.M{"t": int32(1), "b": int32(1), "y": int32(5)}
					}
					cur, err := c.Find(ctx, filter, opts)
					require.NoError(t, err)
					var got []bson.M
					require.NoError(t, cur.All(ctx, &got))
					require.Len(t, got, len(docs))
					for _, key := range got {
						require.Equal(t, want, key)
					}
				}
			}
		})
	}
}
