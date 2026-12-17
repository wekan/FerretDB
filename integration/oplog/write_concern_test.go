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

package oplog

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/writeconcern"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestOplogWriteConcern(t *testing.T) {
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}, ExtraOptions: url.Values{"maxPoolSize": {"1"}, "retryReads": {"false"}}})
	ctx, c := s.Ctx, s.Collection
	db, name := c.Database(), c.Name()
	insert := func(id int, wc any) error {
		return db.RunCommand(ctx, bson.D{{"insert", name}, {"documents", bson.A{bson.M{"_id": id}}}, {"writeConcern", wc}}).Err()
	}
	for _, tc := range []struct {
		wc   any
		code int32
	}{
		{nil, 14}, {1, 14}, {bson.M{"w": true}, 9}, {bson.M{"w": -1}, 9}, {bson.M{"w": 51}, 9}, {bson.M{"w": bson.M{}}, 9}, {bson.M{"w": bson.M{"dc": "1"}}, 9}, {bson.M{"j": "yes"}, 14}, {bson.M{"j": true, "fsync": 1}, 9}, {bson.M{"provenance": "unknown"}, 2}, {bson.M{"bad": 1}, 40415},
	} {
		var ce mongo.CommandError
		require.ErrorAs(t, insert(1, tc.wc), &ce)
		require.Equal(t, tc.code, ce.Code)
	}
	require.NoError(t, insert(1, bson.M{"w": 1.9, "j": 1, "wtimeout": "ignored"}))
	for i, tc := range []struct {
		wc   any
		code int
	}{
		{bson.M{"w": 2}, 100}, {bson.M{"w": "region"}, 79}, {bson.M{"w": bson.M{"dc": 1}}, 4}, {bson.M{"wtimeout": -1}, 64},
	} {
		var we mongo.WriteException
		require.ErrorAs(t, insert(i+2, tc.wc), &we)
		require.NotNil(t, we.WriteConcernError)
		require.Equal(t, tc.code, we.WriteConcernError.Code)
		require.NoError(t, c.FindOne(ctx, bson.M{"_id": i + 2}).Err())
	}
	q := bson.M{"_id": 1}
	inc := bson.M{"$inc": bson.M{"x": 1}}
	for i, cmd := range []bson.D{
		{{"update", name}, {"updates", bson.A{bson.M{"q": q, "u": inc}}}},
		{{"findAndModify", name}, {"query", q}, {"update", inc}},
		{{"delete", name}, {"deletes", bson.A{bson.M{"q": q, "limit": 1}}}},
	} {
		var we mongo.WriteException
		require.ErrorAs(t, db.RunCommand(ctx, append(cmd, bson.E{"writeConcern", bson.M{"w": 2}})).Err(), &we)
		require.NotNil(t, we.WriteConcernError)
		require.Equal(t, 100, we.WriteConcernError.Code)
		var row bson.M
		err := c.FindOne(ctx, q).Decode(&row)
		if i == 2 {
			require.ErrorIs(t, err, mongo.ErrNoDocuments)
		} else {
			require.NoError(t, err)
			require.EqualValues(t, i+1, row["x"])
		}
	}
	unack, err := c.Clone(options.Collection().SetWriteConcern(writeconcern.Unacknowledged()))
	require.NoError(t, err)
	_, err = unack.InsertOne(ctx, bson.M{"_id": 10})
	require.ErrorIs(t, err, mongo.ErrUnacknowledgedWrite)
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 10}).Err())
}

func TestOplogWriteConcernStandalone(t *testing.T) {
	ctx, c := setup.Setup(t)
	db := c.Database()
	var hello bson.M
	require.NoError(t, db.RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
	if hello["setName"] != nil {
		t.Skip("requires standalone server")
	}
	for _, w := range []any{2, "region"} {
		var ce mongo.CommandError
		require.ErrorAs(t, db.RunCommand(ctx, bson.D{{"insert", c.Name()}, {"documents", bson.A{bson.M{"_id": 1}}}, {"writeConcern", bson.M{"w": w}}}).Err(), &ce)
		require.EqualValues(t, 2, ce.Code)
	}
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"_id": 1}).Err(), mongo.ErrNoDocuments)
}
