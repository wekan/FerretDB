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

func TestAggregateTimestampParts(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	stamp := primitive.Timestamp{T: 0xfedcba98, I: 0xffffffff}
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1, "stamp": stamp, "invalid": primitive.DateTime(0)})
	require.NoError(t, err)

	for _, tc := range []struct {
		op   string
		want int64
		code int32
	}{
		{"$tsSecond", int64(stamp.T), 5687301},
		{"$tsIncrement", int64(stamp.I), 5687302},
	} {
		t.Run(tc.op, func(t *testing.T) {
			project := func(field any) bson.M { return bson.M{tc.op: field} }
			cursor, err := collection.Aggregate(ctx, bson.A{
				bson.M{"$project": bson.M{"_id": 0, "part": project("$stamp"), "literal": project(stamp), "missing": project("$missing"), "null": project(nil)}},
			})
			require.NoError(t, err)
			var got []bson.M
			require.NoError(t, cursor.All(ctx, &got))
			require.Equal(t, []bson.M{{"part": tc.want, "literal": tc.want, "missing": nil, "null": nil}}, got)

			t.Run("DocumentDependentError", func(t *testing.T) {
				cursor, err := collection.Aggregate(ctx, bson.A{
					bson.M{"$project": bson.M{"part": project("$invalid")}},
				})
				if err == nil {
					err = cursor.All(ctx, &[]bson.M{})
				}
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				require.Contains(t, commandErr.Message, "Argument to "+tc.op+" must be a timestamp, but is date")
			})

			t.Run("ConstantErrorWithoutInput", func(t *testing.T) {
				_, err := collection.Aggregate(ctx, bson.A{
					bson.M{"$match": bson.M{"_id": -1}},
					bson.M{"$project": bson.M{"part": project(primitive.DateTime(0))}},
				})
				var commandErr mongo.CommandError
				require.ErrorAs(t, err, &commandErr)
				require.Equal(t, tc.code, commandErr.Code)
				require.Contains(t, commandErr.Message, "Failed to optimize pipeline")
			})
		})
	}
}
