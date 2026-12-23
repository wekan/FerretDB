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
	"context"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateExprHash(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, collection, 8, 3) {
		t.Skip("$hash and $hexHash require MongoDB 8.3")
	}
	id := int32(7)
	_, err := collection.InsertOne(ctx, bson.D{{"_id", id}, {"input", "Hello World"}, {"algorithm", "xxh64"}})
	require.NoError(t, err)

	for _, tc := range []struct {
		name             string
		input, algorithm any
		digest           string
	}{
		{"Fields", "$input", "$algorithm", "6334D20719245BC2"},
		{"Binary", primitive.Binary{Subtype: 0x80, Data: []byte("hey")}, "xxh64", "5AFE4CF2315E12FE"},
		{"Empty", primitive.Binary{}, "sha256", "E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855"},
		{"UTF8", "🧐🤓😎", bson.D{{"$concat", bson.A{"md", "5"}}}, "B0064530DF2D0B5893B8EC659E8A8226"},
		{"NullShortCircuits", nil, false, ""},
		{"Missing", "$missing", "sha256", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := bson.D{{"input", tc.input}, {"algorithm", tc.algorithm}}
			cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
				bson.D{{"$project", bson.D{{"_id", 0}, {"bytes", bson.D{{"$hash", spec}}}, {"hex", bson.D{{"$hexHash", spec}}}}}},
			})
			require.NoError(t, err)
			var results []bson.D
			require.NoError(t, cursor.All(ctx, &results))
			want := bson.D{{"bytes", nil}, {"hex", nil}}
			if tc.digest != "" {
				bytes, err := hex.DecodeString(tc.digest)
				require.NoError(t, err)
				want = bson.D{{"bytes", primitive.Binary{Data: bytes}}, {"hex", tc.digest}}
			}
			require.Equal(t, []bson.D{want}, results)
		})
	}

	for _, tc := range []struct {
		name    string
		operand any
		code    int32
	}{
		{"RawArray", bson.A{bson.D{{"input", "hi"}, {"algorithm", "sha256"}}}, 9},
		{"MissingAlgorithm", bson.D{{"input", "hi"}}, 9},
		{"MissingInput", bson.D{{"algorithm", "sha256"}}, 9},
		{"UnknownParameter", bson.D{{"input", "hi"}, {"algorithm", "sha256"}, {"extra", true}}, 9},
		{"BadInput", bson.D{{"input", 3}, {"algorithm", false}}, 10754000},
		{"BadAlgorithmType", bson.D{{"input", "hi"}, {"algorithm", nil}}, 10754001},
		{"BadAlgorithm", bson.D{{"input", "hi"}, {"algorithm", "XXH64"}}, 10754002},
	} {
		for _, name := range []string{"$hash", "$hexHash"} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				_, err := collection.Aggregate(ctx, mongo.Pipeline{
					bson.D{{"$project", bson.D{{"result", bson.D{{name, tc.operand}}}}}},
				})
				var commandError mongo.CommandError
				require.ErrorAs(t, err, &commandError)
				require.Equal(t, tc.code, commandError.Code)
			})
		}
	}

	// Hash errors from valid operands are evaluated only for rows that reach the expression.
	cursor, err := collection.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$match", bson.D{{"_id", int32(-1)}}}},
		bson.D{{"$project", bson.D{{"result", bson.D{{"$hash", bson.D{{"input", 3}, {"algorithm", "sha256"}}}}}}}},
	})
	require.NoError(t, err)
	require.False(t, cursor.Next(ctx))
	require.NoError(t, cursor.Err())
	require.NoError(t, cursor.Close(ctx))

	_, err = collection.UpdateOne(ctx, bson.D{{"_id", id}}, mongo.Pipeline{
		bson.D{{"$set", bson.D{{"digest", bson.D{{"$hexHash", bson.D{{"input", "$input"}, {"algorithm", "$algorithm"}}}}}}}},
	})
	require.NoError(t, err)
	var stored bson.M
	require.NoError(t, collection.FindOne(ctx, bson.D{{"_id", id}}).Decode(&stored))
	require.Equal(t, "6334D20719245BC2", stored["digest"])
}

// checkEmptyExpression distinguishes parse and optimization failures from
// errors deferred until the projection receives a document.
func checkEmptyExpression(t *testing.T, ctx context.Context, c *mongo.Collection, op string, args bson.D, code int32) {
	t.Helper()
	cursor, err := c.Aggregate(ctx, mongo.Pipeline{
		bson.D{{"$match", bson.D{{"absent", 1}}}},
		bson.D{{"$project", bson.D{{"x", bson.D{{op, args}}}}}},
	})
	var rows []bson.D
	if err == nil {
		err = cursor.All(ctx, &rows)
	}
	if code == 0 {
		require.NoError(t, err)
		require.Empty(t, rows)
		return
	}
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, code, ce.Code)
}

func TestAggregateExprHashFolding(t *testing.T) {
	t.Parallel()
	ctx, c := setup.Setup(t)
	if setup.IsMongoDB(t) && !mongoVersionAtLeast(t, ctx, c, 8, 3) {
		t.Skip("$hash and $hexHash require MongoDB 8.3")
	}
	_, err := c.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	divide := bson.D{{"$divide", bson.A{1, 0}}}
	sqrt := bson.D{{"$sqrt", -1}}
	unknown := bson.D{{"$unknownExpression", 1}}
	for _, op := range []string{"$hash", "$hexHash"} {
		for _, tc := range []struct {
			name string
			args bson.D
			code int32
		}{
			{"InputFirst", bson.D{{"algorithm", sqrt}, {"input", divide}}, 2},
			{"NullInput", bson.D{{"input", nil}, {"algorithm", divide}}, 2},
			{"DynamicInput", bson.D{{"input", "$x"}, {"algorithm", divide}}, 2},
			{"InvalidExpressionFirst", bson.D{{"input", unknown}, {"extra", 1}}, 168},
			{"InvalidOptionFirst", bson.D{{"extra", 1}, {"input", unknown}}, 9},
			{"InvalidAlgorithmBeforeMissingInput", bson.D{{"algorithm", unknown}}, 168},
			{"DeferredInputType", bson.D{{"input", 1}, {"algorithm", "sha256"}}, 0},
			{"DeferredAlgorithm", bson.D{{"input", "a"}, {"algorithm", "bad"}}, 0},
		} {
			t.Run(op+"/"+tc.name, func(t *testing.T) { checkEmptyExpression(t, ctx, c, op, tc.args, tc.code) })
		}
	}
}
