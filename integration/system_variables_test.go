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

func TestRedactSystemVariables(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	keep := bson.M{"level": "keep", "child": bson.M{"level": "private"}}
	private := bson.M{"level": "private"}
	input := bson.M{"_id": int32(1), "deny": "private", "items": bson.A{private, bson.A{private, "scalar", keep}}, "remove": private}
	_, err := collection.InsertMany(ctx, []any{input, bson.M{"_id": 2, "deny": "private", "level": "private"}})
	require.NoError(t, err)

	expr := bson.M{"$switch": bson.M{
		"branches": bson.A{
			bson.M{"case": bson.M{"$eq": bson.A{"$$CURRENT.level", "$$ROOT.deny"}}, "then": "$$PRUNE"},
			bson.M{"case": bson.M{"$eq": bson.A{"$level", "keep"}}, "then": "$$KEEP"},
		},
		"default": "$$DESCEND",
	}}
	cursor, err := collection.Aggregate(ctx, bson.A{bson.M{"$redact": expr}})
	require.NoError(t, err)
	var docs []bson.M
	require.NoError(t, cursor.All(ctx, &docs))
	require.Equal(t, []bson.M{
		{"_id": int32(1), "deny": "private", "items": bson.A{bson.A{"scalar", keep}}},
	}, docs)

	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$redact": "invalid"}})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(17053), commandErr.Code)
}
