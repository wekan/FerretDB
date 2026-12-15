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
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprBitwise(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", int32(7)}, {"invalid", 1.0}})
	require.NoError(t, err)

	pipeline := func(name string, operand any) mongo.Pipeline {
		return mongo.Pipeline{bson.D{{"$project", bson.D{{"_id", 0}, {"result", bson.D{{name, operand}}}}}}}
	}

	for _, tc := range []struct {
		name string
		op   string
		arg  any
		want any
	}{
		{"And", "$bitAnd", bson.A{"$_id", int32(3)}, int32(3)},
		{"OrSignExtension", "$bitOr", bson.A{int32(-2), int64(1)}, int64(-1)},
		{"XorLong", "$bitXor", bson.A{int64(1) << 40, int32(7)}, int64(1)<<40 | 7},
		{"Not", "$bitNot", "$_id", int32(-8)},
		{"NotLong", "$bitNot", bson.A{int64(0)}, int64(-1)},
		{"EmptyAnd", "$bitAnd", bson.A{}, int32(-1)},
		{"EmptyOr", "$bitOr", bson.A{}, int32(0)},
		{"EmptyXor", "$bitXor", bson.A{}, int32(0)},
		{"Missing", "$bitAnd", bson.A{"$missing", "$_id"}, nil},
		{"Null", "$bitNot", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cursor, err := collection.Aggregate(ctx, pipeline(tc.op, tc.arg))
			require.NoError(t, err)
			var results []bson.D
			require.NoError(t, cursor.All(ctx, &results))
			require.Equal(t, []bson.D{{{"result", tc.want}}}, results)
		})
	}

	for _, tc := range []struct {
		name    string
		op      string
		arg     any
		code    int32
		message string
	}{
		{"AndDouble", "$bitAnd", bson.A{"$invalid", int32(1)}, 14, "$bitAnd only supports int and long operands."},
		{"OrDouble", "$bitOr", bson.A{"$invalid", int32(1)}, 14, "$bitOr only supports int and long operands."},
		{"NullBeforeInvalid", "$bitOr", bson.A{nil, "$invalid"}, 14, "$bitOr only supports int and long operands."},
		{"XorDouble", "$bitXor", bson.A{"$invalid", int32(1)}, 14, "$bitXor only supports int and long operands."},
		{"NotDouble", "$bitNot", "$invalid", 14, "$bitNot only supports int and long, not: double."},
		{"NotArity", "$bitNot", bson.A{}, 16020, "Expression $bitNot takes exactly 1 arguments. 0 were passed in."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := collection.Aggregate(ctx, pipeline(tc.op, tc.arg))
			var cmd mongo.CommandError
			require.ErrorAs(t, err, &cmd)
			require.Equal(t, tc.code, cmd.Code)
			require.Contains(t, cmd.Message, tc.message)
		})
	}
}
