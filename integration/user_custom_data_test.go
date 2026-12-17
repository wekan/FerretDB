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

func TestUserCustomData(t *testing.T) {
	s := setup.SetupWithOpts(t, nil)
	ctx, db := s.Ctx, s.Collection.Database()
	if setup.IsMongoDB(t) {
		var status bson.M
		require.NoError(t, db.RunCommand(ctx, bson.D{{"connectionStatus", 1}}).Decode(&status))
		if len(status["authInfo"].(bson.M)["authenticatedUsers"].(bson.A)) == 0 {
			t.Skip("requires authentication")
		}
	}
	name := "metadata_" + primitive.NewObjectID().Hex()
	data := bson.M{"team": bson.M{"name": "ops"}, "tags": bson.A{"first", "second"}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", name}, {"pwd", "test-pass"}, {"roles", bson.A{}}, {"customData", data}}).Err())
	defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", name}}).Err()) }()
	query := func(selector any, opts ...bson.E) bson.A {
		t.Helper()
		var reply bson.M
		require.NoError(t, db.RunCommand(ctx, append(bson.D{{"usersInfo", selector}}, opts...)).Decode(&reply))
		return reply["users"].(bson.A)
	}
	filter := bson.E{Key: "filter", Value: bson.M{"user": name, "customData.team.name": "ops", "customData.tags": "second"}}
	require.Equal(t, data, query(1, filter)[0].(bson.M)["customData"])
	hide := bson.E{Key: "showCustomData", Value: false}
	require.Empty(t, query(name, filter, hide))
	require.NotContains(t, query(name, hide)[0].(bson.M), "customData")
	require.Empty(t, query(name, bson.E{Key: "filter", Value: bson.M{"credentials": bson.M{"$exists": true}}}))
	require.Len(t, query(name, bson.E{Key: "filter", Value: bson.M{"mechanisms": "SCRAM-SHA-256"}}), 1)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", name}, {"roles", bson.A{"read"}}}).Err())
	require.Equal(t, data, query(name)[0].(bson.M)["customData"])
	for _, replacement := range []bson.M{{"new": true}, {}} {
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", name}, {"customData", replacement}}).Err())
		require.Equal(t, replacement, query(name)[0].(bson.M)["customData"])
		require.Empty(t, query(1, filter))
	}
	for _, tc := range []struct {
		cmd  bson.D
		code int32
	}{
		{bson.D{{"usersInfo", name}, {"filter", bson.M{}}, {"showPrivileges", true}}, 20},
		{bson.D{{"usersInfo", name}, {"filter", "invalid"}}, 14},
		{bson.D{{"updateUser", name}, {"customData", "invalid"}}, 14},
	} {
		var ce mongo.CommandError
		require.ErrorAs(t, db.RunCommand(ctx, tc.cmd).Err(), &ce)
		require.Equal(t, tc.code, ce.Code)
	}
}
