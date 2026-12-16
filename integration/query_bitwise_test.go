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
	"runtime"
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

func TestQueryBitwiseAllClear(t *testing.T) {
	if runtime.GOARCH == "arm64" {
		t.Skip("TODO https://github.com/FerretDB/FerretDB/issues/491")
	}

	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars)

	// Move to compat.
	// TODO https://github.com/FerretDB/FerretDB/issues/508
	_, err := collection.DeleteOne(ctx, bson.D{{"_id", "binary"}})
	require.NoError(t, err)
	_, err = collection.DeleteOne(ctx, bson.D{{"_id", "binary-empty"}})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		value       any   // required, used for $bitsAllClear filter value
		expectedIDs []any // optional

		err        *mongo.CommandError // optional, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"Array": {
			value: primitive.A{1, 5},
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-min", "int32-zero",
				"int64-3", "int64-big", "int64-double-big",
				"int64-min", "int64-zero",
			},
		},
		"ArrayNegativeBitPositionValue": {
			value: primitive.A{int32(-1)},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "Failed to parse bit position. Expected a non-negative number in: 0: -1",
			},
		},
		"ArrayFloatWholeBitPositionValue": {
			value: primitive.A{1.0},
			expectedIDs: []any{
				"double-1", "double-3", "double-big",
				"double-zero",
				"int32-1", "int32-2", "int32-3", "int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3", "int64-big",
				"int64-double-big", "int64-min", "int64-zero",
			},
		},
		"ArrayFloatNotWholeBitPositionValue": {
			value: primitive.A{1.2},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "Failed to parse bit position. Expected an integer: 0: 1.2",
			},
		},
		"ArrayStringBitPositionValue": {
			value: primitive.A{"123"},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `Failed to parse bit position. Expected a number in: 0: "123"`,
			},
		},

		"Double": {
			value: 1.2,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected an integer: $bitsAllClear: 1.2",
			},
		},
		"DoubleWhole": {
			value: 2.0,
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-1", "int32-2", "int32-3", "int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3",
				"int64-big", "int64-double-big", "int64-min", "int64-zero",
			},
		},
		"DoubleNegativeValue": {
			value: float64(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAllClear: -1.0",
			},
		},

		"String": {
			value: "123",
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `v takes an Array, a number, or a BinData but received: $bitsAllClear: "123"`,
			},
			altMessage: `value takes an Array, a number, or a BinData but received: $bitsAllClear: "123"`,
		},

		"Binary": {
			value: primitive.Binary{Data: []byte{2}},
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-1", "int32-2", "int32-3", "int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3",
				"int64-big", "int64-double-big", "int64-min", "int64-zero",
			},
		},
		"BinaryWithZeroBytes": {
			value: primitive.Binary{Data: []byte{0, 0, 2}},
			expectedIDs: []any{
				"double-1", "double-2", "double-big",
				"double-whole", "double-zero",
				"int32", "int32-1", "int32-min", "int32-zero",
				"int64", "int64-1", "int64-big", "int64-double-big",
				"int64-min", "int64-zero",
			},
		},
		"Binary9Bytes": {
			value: primitive.Binary{Data: []byte{1, 2, 3, 4, 5, 6, 7, 8, 9}},
			expectedIDs: []any{
				"double-big", "double-whole", "double-zero",
				"int32", "int32-zero",
				"int64", "int64-1", "int64-big", "int64-double-big", "int64-zero",
			},
		},

		"Int32": {
			value: int32(2),
			expectedIDs: []any{
				"double-1", "double-3", "double-big",
				"double-zero",
				"int32-1", "int32-2", "int32-3",
				"int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3", "int64-big",
				"int64-double-big", "int64-min", "int64-zero",
			},
		},
		"Int32NegativeValue": {
			value: int32(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAllClear: -1",
			},
		},

		"Int64Max": {
			value: math.MaxInt64,
			expectedIDs: []any{
				"double-1",
				"double-zero",
				"int32-zero",
				"int64-min",
				"int64-zero",
			},
		},
		"Int64NegativeValue": {
			value: int64(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAllClear: -1",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.value, "value must not be nil")

			filter := bson.D{{"v", bson.D{{"$bitsAllClear", tc.value}}}}
			cursor, err := collection.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			if tc.err != nil {
				assert.Nil(t, cursor)
				AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

				return
			}

			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

func TestQueryBitwiseAllSet(t *testing.T) {
	if runtime.GOARCH == "arm64" {
		t.Skip("TODO https://github.com/FerretDB/FerretDB/issues/491")
	}

	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars)

	// Move to compat.
	// TODO https://github.com/FerretDB/FerretDB/issues/508
	_, err := collection.DeleteOne(ctx, bson.D{{"_id", "binary"}})
	require.NoError(t, err)
	_, err = collection.DeleteOne(ctx, bson.D{{"_id", "binary-empty"}})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		value       any   // required, used for $bitsAllSet filter value
		expectedIDs []any // optional

		err        *mongo.CommandError // optional, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"Array": {
			value:       primitive.A{1, 5},
			expectedIDs: []any{"double-2", "double-whole", "int32", "int32-max", "int64", "int64-max"},
		},
		"ArrayNegativeBitPositionValue": {
			value: primitive.A{-1},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "Failed to parse bit position. Expected a non-negative number in: 0: -1",
			},
		},
		"ArrayBadValue": {
			value: primitive.A{"123"},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `Failed to parse bit position. Expected a number in: 0: "123"`,
			},
		},

		"Double": {
			value: 1.2,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected an integer: $bitsAllSet: 1.2",
			},
		},
		"DoubleWhole": {
			value:       2.0,
			expectedIDs: []any{"double-2", "double-whole", "int32", "int32-max", "int64", "int64-max"},
		},
		"DoubleNegativeValue": {
			value: -1.0,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAllSet: -1.0",
			},
		},

		"String": {
			value: "123",
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `v takes an Array, a number, or a BinData but received: $bitsAllSet: "123"`,
			},
			altMessage: `value takes an Array, a number, or a BinData but received: $bitsAllSet: "123"`,
		},

		"Binary": {
			value:       primitive.Binary{Data: []byte{2}},
			expectedIDs: []any{"double-2", "double-whole", "int32", "int32-max", "int64", "int64-max"},
		},
		"BinaryWithZeroBytes": {
			value:       primitive.Binary{Data: []byte{0, 0, 2}},
			expectedIDs: []any{"double-3", "int32-2", "int32-3", "int32-max", "int64-2", "int64-3", "int64-max"},
		},

		"Int32": {
			value:       int32(2),
			expectedIDs: []any{"double-2", "double-whole", "int32", "int32-max", "int64", "int64-max"},
		},
		"Int32NegativeValue": {
			value: int32(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAllSet: -1",
			},
		},

		"Int64Max": {
			value:       math.MaxInt64,
			expectedIDs: []any{"int64-max"},
		},
		"Int64NegativeValue": {
			value: int64(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAllSet: -1",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.value, "value must not be nil")

			filter := bson.D{{"v", bson.D{{"$bitsAllSet", tc.value}}}}
			cursor, err := collection.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			if tc.err != nil {
				assert.Nil(t, cursor)
				AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

				return
			}

			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

func TestQueryBitwiseAnyClear(t *testing.T) {
	if runtime.GOARCH == "arm64" {
		t.Skip("TODO https://github.com/FerretDB/FerretDB/issues/491")
	}

	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars)

	// Move to compat.
	// TODO https://github.com/FerretDB/FerretDB/issues/508
	_, err := collection.DeleteOne(ctx, bson.D{{"_id", "binary"}})
	require.NoError(t, err)
	_, err = collection.DeleteOne(ctx, bson.D{{"_id", "binary-empty"}})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		value       any   // required, used for $bitsAnyClear filter value
		expectedIDs []any // optional

		err        *mongo.CommandError // optional, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"Array": {
			value: primitive.A{1, 5},
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-1", "int32-2", "int32-3",
				"int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3",
				"int64-big", "int64-double-big", "int64-min", "int64-zero",
			},
		},
		"ArrayNegativeBitPositionValue": {
			value: primitive.A{-1},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "Failed to parse bit position. Expected a non-negative number in: 0: -1",
			},
		},
		"ArrayBadValue": {
			value: primitive.A{"123"},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `Failed to parse bit position. Expected a number in: 0: "123"`,
			},
		},

		"Double": {
			value: 1.2,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected an integer: $bitsAnyClear: 1.2",
			},
		},
		"DoubleWhole": {
			value: 2.0,
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-1", "int32-2", "int32-3",
				"int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3",
				"int64-big", "int64-double-big", "int64-min", "int64-zero",
			},
		},
		"DoubleNegativeValue": {
			value: -1.0,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAnyClear: -1.0",
			},
		},

		"String": {
			value: "123",
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `v takes an Array, a number, or a BinData but received: $bitsAnyClear: "123"`,
			},
			altMessage: `value takes an Array, a number, or a BinData but received: $bitsAnyClear: "123"`,
		},

		"Binary": {
			value: primitive.Binary{Data: []byte{2}},
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-1", "int32-2", "int32-3",
				"int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3",
				"int64-big", "int64-double-big", "int64-min", "int64-zero",
			},
		},
		"BinaryWithZeroBytes": {
			value: primitive.Binary{Data: []byte{0, 0, 2}},
			expectedIDs: []any{
				"double-1", "double-2",
				"double-big", "double-whole", "double-zero",
				"int32", "int32-1", "int32-min", "int32-zero",
				"int64", "int64-1", "int64-big", "int64-double-big",
				"int64-min", "int64-zero",
			},
		},

		"Int32": {
			value: int32(2),
			expectedIDs: []any{
				"double-1", "double-3",
				"double-big", "double-zero",
				"int32-1", "int32-2", "int32-3",
				"int32-min", "int32-zero",
				"int64-1", "int64-2", "int64-3",
				"int64-big", "int64-double-big", "int64-min", "int64-zero",
			},
		},
		"Int32NegativeValue": {
			value: int32(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAnyClear: -1",
			},
		},

		"Int64Max": {
			value: math.MaxInt64,
			expectedIDs: []any{
				"double-1", "double-2", "double-3",
				"double-big", "double-whole", "double-zero",
				"int32", "int32-1", "int32-2", "int32-3", "int32-max", "int32-min", "int32-zero",
				"int64", "int64-1", "int64-2", "int64-3", "int64-big", "int64-double-big",
				"int64-min", "int64-zero",
			},
		},
		"Int64NegativeValue": {
			value: int64(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAnyClear: -1",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.value, "value must not be nil")

			filter := bson.D{{"v", bson.D{{"$bitsAnyClear", tc.value}}}}
			cursor, err := collection.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			if tc.err != nil {
				assert.Nil(t, cursor)
				AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

				return
			}

			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

func TestQueryBitwiseAnySet(t *testing.T) {
	if runtime.GOARCH == "arm64" {
		t.Skip("TODO https://github.com/FerretDB/FerretDB/issues/491")
	}

	t.Parallel()
	ctx, collection := setup.Setup(t, shareddata.Scalars)

	// Move to compat.
	// TODO https://github.com/FerretDB/FerretDB/issues/508
	_, err := collection.DeleteOne(ctx, bson.D{{"_id", "binary"}})
	require.NoError(t, err)
	_, err = collection.DeleteOne(ctx, bson.D{{"_id", "binary-empty"}})
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		value       any   // required, used for $bitsAnySet filter value
		expectedIDs []any // optional

		err        *mongo.CommandError // optional, expected error from MongoDB
		altMessage string              // optional, alternative error message for FerretDB, ignored if empty
		skip       string              // optional, skip test with a specified reason
	}{
		"Array": {
			value: primitive.A{1, 5},
			expectedIDs: []any{
				"double-2", "double-whole",
				"int32", "int32-1", "int32-2", "int32-3", "int32-max",
				"int64", "int64-1", "int64-2", "int64-max",
			},
		},
		"ArrayNegativeBitPositionValue": {
			value: primitive.A{-1},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: "Failed to parse bit position. Expected a non-negative number in: 0: -1",
			},
		},
		"ArrayBadValue": {
			value: primitive.A{"123"},
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `Failed to parse bit position. Expected a number in: 0: "123"`,
			},
		},

		"Double": {
			value: 1.2,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected an integer: $bitsAnySet: 1.2",
			},
		},
		"DoubleWhole": {
			value: 2.0,
			expectedIDs: []any{
				"double-2", "double-whole",
				"int32", "int32-max",
				"int64", "int64-max",
			},
		},
		"DoubleNegativeValue": {
			value: -1.0,
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAnySet: -1.0",
			},
		},

		"String": {
			value: "123",
			err: &mongo.CommandError{
				Code:    2,
				Name:    "BadValue",
				Message: `v takes an Array, a number, or a BinData but received: $bitsAnySet: "123"`,
			},
			altMessage: `value takes an Array, a number, or a BinData but received: $bitsAnySet: "123"`,
		},

		"Binary": {
			value:       primitive.Binary{Data: []byte{2}},
			expectedIDs: []any{"double-2", "double-whole", "int32", "int32-max", "int64", "int64-max"},
		},
		"BinaryWithZeroBytes": {
			value:       primitive.Binary{Data: []byte{0, 0, 2}},
			expectedIDs: []any{"double-3", "int32-2", "int32-3", "int32-max", "int64-2", "int64-3", "int64-max"},
		},

		"Int32": {
			value: int32(2),
			expectedIDs: []any{
				"double-2", "double-whole",
				"int32", "int32-max",
				"int64", "int64-max",
			},
		},
		"Int32NegativeValue": {
			value: int32(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAnySet: -1",
			},
		},

		"Int64Max": {
			value: math.MaxInt64,
			expectedIDs: []any{
				"double-2", "double-3",
				"double-big", "double-whole",
				"int32", "int32-1", "int32-2", "int32-3", "int32-max", "int32-min",
				"int64", "int64-1", "int64-2", "int64-3", "int64-big",
				"int64-double-big", "int64-max",
			},
		},
		"Int64NegativeValue": {
			value: int64(-1),
			err: &mongo.CommandError{
				Code:    9,
				Name:    "FailedToParse",
				Message: "Expected a non-negative number in: $bitsAnySet: -1",
			},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			t.Parallel()

			require.NotNil(t, tc.value, "value must not be nil")

			filter := bson.D{{"v", bson.D{{"$bitsAnySet", tc.value}}}}
			cursor, err := collection.Find(ctx, filter, options.Find().SetSort(bson.D{{"_id", 1}}))
			if tc.err != nil {
				assert.Nil(t, cursor)
				AssertEqualAltCommandError(t, *tc.err, tc.altMessage, err)

				return
			}

			require.NoError(t, err)

			var actual []bson.D
			err = cursor.All(ctx, &actual)
			require.NoError(t, err)
			assert.Equal(t, tc.expectedIDs, CollectIDs(t, actual))
		})
	}
}

func TestQueryBitwiseBinary(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	wide := primitive.Binary{Data: []byte{1, 0, 0, 0, 0, 0, 0, 0, 0, 2}}
	short := primitive.Binary{Data: []byte{1}}
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "wide", "v": wide},
		bson.M{"_id": "short", "v": short},
		bson.M{"_id": "array", "v": bson.A{"ignore", wide}},
		bson.M{"_id": "empty", "v": primitive.Binary{}},
		bson.M{"_id": "negative", "v": int64(-1)},
		bson.M{"_id": "positive", "v": int64(1)},
		bson.M{"_id": "missing"},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, op string
		mask     any
		ids      []string
	}{
		{"WideMask", "$bitsAllSet", wide, []string{"wide", "array", "negative"}},
		{"WidePosition", "$bitsAllSet", bson.A{73}, []string{"wide", "array", "negative"}},
		{"ClearWidePosition", "$bitsAllClear", bson.A{73}, []string{"short", "empty", "positive"}},
		{"ClearOutside", "$bitsAllClear", bson.A{200}, []string{"wide", "short", "array", "empty", "positive"}},
		{"AnyClear", "$bitsAnyClear", wide, []string{"short", "empty", "positive"}},
		{"AnySet", "$bitsAnySet", bson.A{7, 73}, []string{"wide", "array", "negative"}},
		{"NumericMask", "$bitsAllSet", int32(1), []string{"wide", "short", "array", "negative", "positive"}},
		{"EmptyMaskAll", "$bitsAllSet", primitive.Binary{}, []string{"wide", "short", "array", "empty", "negative", "positive"}},
		{"EmptyMaskAny", "$bitsAnyClear", primitive.Binary{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			filter := bson.D{{"v", bson.D{{tc.op, tc.mask}}}}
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

func TestQueryBitwiseNumericOperands(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", 1}, {"v", int64(-1)}})
	require.NoError(t, err)

	decimal := func(value string) primitive.Decimal128 {
		d, err := primitive.ParseDecimal128(value)
		require.NoError(t, err)
		return d
	}
	query := func(operand any) error {
		return collection.FindOne(ctx, bson.D{{"v", bson.D{{"$bitsAllSet", operand}}}}).Err()
	}

	for _, tc := range []struct {
		name    string
		operand any
		code    int32
		message string
	}{
		{"DecimalMask", decimal("1.0"), 0, ""},
		{"LargestDecimalMask", decimal("9223372036854775807"), 0, ""},
		{"LargestSignedMask", int64(math.MaxInt64), 0, ""},
		{"DecimalPosition", bson.A{decimal("73.0")}, 0, ""},
		{"LargestPosition", bson.A{int32(math.MaxInt32)}, 0, ""},
		{"PositionTooLarge", bson.A{int64(math.MaxInt32) + 1}, 2, "Cannot represent 0: 2147483648 in an int"},
		{"PositionBelowIntRange", bson.A{int64(math.MinInt32) - 1}, 2, "Cannot represent 0: -2147483649 in an int"},
		{"NegativePosition", bson.A{int32(-1)}, 2, "Expected a non-negative number in: 0: -1"},
		{"FractionalDecimalPosition", bson.A{decimal("1.5")}, 2, "Cannot represent as a 64-bit integer: 0: 1.5"},
		{"NaNPosition", bson.A{math.NaN()}, 2, "Expected an integer, but found NaN in: 0:"},
		{"NegativeDecimalMask", decimal("-1.0"), 9, "Expected a non-negative number in: $bitsAllSet: -1.0"},
		{"FractionalDecimalMask", decimal("1.5"), 9, "Cannot represent as a 64-bit integer: $bitsAllSet: 1.5"},
		{"OverflowDecimalMask", decimal("9223372036854775808"), 9, "Cannot represent as a 64-bit integer"},
		{"OverflowDoubleMask", float64(1 << 63), 9, "Cannot represent as a 64-bit integer"},
		{"InfiniteMask", math.Inf(1), 9, "Cannot represent as a 64-bit integer"},
		{"NaNMask", math.NaN(), 9, "Expected an integer, but found NaN"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := query(tc.operand)
			if tc.code == 0 {
				require.NoError(t, err)
				return
			}
			var commandErr mongo.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code)
			require.Contains(t, commandErr.Message, tc.message)
		})
	}
}
