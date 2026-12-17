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
	"crypto/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateListLocalSessions(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	admin := collection.Database().Client().Database("admin")
	id := make([]byte, 16)
	_, err := rand.Read(id)
	require.NoError(t, err)
	wireID := primitive.Binary{Subtype: 4, Data: id}
	require.NoError(t, admin.RunCommand(ctx, bson.D{
		{"refreshSessions", bson.A{bson.D{{"id", wireID}}}},
	}).Err())

	type row struct {
		ID struct {
			ID  primitive.Binary
			UID primitive.Binary
		} `bson:"_id"`
		LastUse time.Time `bson:"lastUse"`
	}
	list := func(t *testing.T) []row {
		t.Helper()
		cursor, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$listLocalSessions": bson.M{}},
			bson.M{"$match": bson.M{"_id.id": wireID}},
		}, options.Aggregate().SetBatchSize(1))
		require.NoError(t, err)
		var rows []row
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}

	rows := list(t)
	require.Len(t, rows, 1)
	require.Equal(t, wireID, rows[0].ID.ID)
	require.Equal(t, uint8(0), rows[0].ID.UID.Subtype)
	require.Len(t, rows[0].ID.UID.Data, 32)
	require.False(t, rows[0].LastUse.IsZero())

	_, err = collection.Aggregate(ctx, bson.A{bson.M{"$listLocalSessions": bson.M{}}})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(73), commandErr.Code)

	_, err = admin.Aggregate(ctx, bson.A{bson.M{"$documents": bson.A{bson.M{}}}, bson.M{"$listLocalSessions": bson.M{}}})
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(40602), commandErr.Code)

	if !setup.IsMongoDB(t) {
		_, err = admin.Aggregate(ctx, bson.A{bson.M{"$listLocalSessions": bson.M{
			"users": bson.A{bson.M{"user": "someone-else", "db": "admin"}},
		}}})
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, int32(13), commandErr.Code)

		require.NoError(t, admin.RunCommand(ctx, bson.D{
			{"endSessions", bson.A{bson.D{{"id", wireID}}}},
		}).Err())
		require.Empty(t, list(t))
	}
}

func TestAggregateListSessions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMySQL(t) && !setup.IsHANA(t) && !setup.IsSQLStore(t) && !setup.IsMongoDB(t) {
		t.Skip("persistent session catalog is unavailable on this backend")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{
		BackendOptions: &setup.BackendOpts{SessionRefreshInterval: 100 * time.Millisecond},
	})
	ctx := s.Ctx
	client := s.Collection.Database().Client()
	catalog := client.Database("config").Collection("system.sessions")
	pipeline := mongo.Pipeline{{{"$listSessions", bson.D{}}}}
	_, err := s.Collection.Aggregate(ctx, pipeline)
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 73, commandErr.Code)
	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$match", bson.D{}}}, pipeline[0]})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 40602, commandErr.Code)
	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", false}}})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 14, commandErr.Code)
	cursor, err := catalog.Aggregate(ctx, pipeline)
	require.NoError(t, err)
	require.NoError(t, cursor.Close(ctx))
	if setup.IsMongoDB(t) {
		return
	}

	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", bson.D{{"allUsers", true}}}}})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 13, commandErr.Code)
	others := bson.D{{"users", bson.A{bson.D{{"user", "someone-else"}, {"db", "admin"}}}}}
	_, err = catalog.Aggregate(ctx, mongo.Pipeline{{{"$listSessions", others}}})
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 13, commandErr.Code)

	id := make([]byte, 16)
	_, err = rand.Read(id)
	require.NoError(t, err)
	wireID := primitive.Binary{Subtype: 4, Data: id}
	sessions := bson.A{bson.D{{"id", wireID}}}
	admin := client.Database("admin")
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"refreshSessions", sessions}}).Err())
	pipeline = append(pipeline, bson.D{{"$match", bson.D{{"_id.id", wireID}}}})
	list := func() ([]bson.Raw, error) {
		cursor, err := catalog.Aggregate(ctx, pipeline, options.Aggregate().SetBatchSize(1))
		if err != nil {
			return nil, err
		}
		var rows []bson.Raw
		err = cursor.All(ctx, &rows)
		return rows, err
	}
	require.EventuallyWithT(t, func(t *assert.CollectT) {
		rows, err := list()
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Positive(t, rows[0].Lookup("lastUse").DateTime())
	}, 5*time.Second, 50*time.Millisecond)
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"endSessions", sessions}}).Err())
	require.EventuallyWithT(t, func(t *assert.CollectT) {
		rows, err := list()
		require.NoError(t, err)
		require.Empty(t, rows)
	}, 5*time.Second, 50*time.Millisecond)
}

// TestSessionKillPatterns runs serially because a selector-free pattern clears the registry.
func TestSessionKillPatterns(t *testing.T) {
	if setup.IsMongoDB(t) {
		t.Skip("requires an isolated local session registry")
	}
	ctx, coll := setup.Setup(t)
	admin := coll.Database().Client().Database("admin")
	newID := func() primitive.Binary {
		id := primitive.Binary{Subtype: 4, Data: make([]byte, 16)}
		_, err := rand.Read(id.Data)
		require.NoError(t, err)
		return id
	}
	a, b := newID(), newID()
	refresh := func() {
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"refreshSessions", bson.A{bson.M{"id": a}, bson.M{"id": b}}}}).Err())
	}
	list := func() []bson.M {
		t.Helper()
		cur, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$listLocalSessions": bson.M{}},
			bson.M{"$match": bson.M{"_id.id": bson.M{"$in": bson.A{a, b}}}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	kill := func(patterns ...any) error {
		return admin.RunCommand(ctx, bson.D{{"killAllSessionsByPattern", bson.A(patterns)}}).Err()
	}
	refresh()
	rows := list()
	require.Len(t, rows, 2)
	uid := rows[0]["_id"].(bson.M)["uid"].(primitive.Binary)
	other := primitive.Binary{Data: append([]byte(nil), uid.Data...)}
	other.Data[0] ^= 1
	lsid := bson.M{"id": a, "uid": uid}
	users := bson.A{bson.M{"user": "audit", "db": "admin"}}
	require.NoError(t, kill(bson.M{"lsid": lsid, "users": users}))
	rows = list()
	require.Len(t, rows, 1)
	require.Equal(t, b, rows[0]["_id"].(bson.M)["id"])
	refresh()
	for _, pattern := range []bson.D{
		{{"uid", other}, {"lsid", lsid}}, {{"lsid", lsid}, {"uid", other}},
		{{"uid", other}, {"roles", bson.A{bson.M{"role": "read", "db": "test"}}}},
	} {
		require.NoError(t, kill(pattern))
		require.Len(t, list(), 2)
	}
	for _, bad := range []bson.M{{"roles": "read"}, {"roles": bson.A{bson.M{"role": "read"}}}, {"uid": other, "lsid": false}} {
		require.Error(t, kill(bson.M{}, bad))
		require.Len(t, list(), 2)
	}
	for _, pattern := range []bson.M{
		{"uid": uid}, {}, {"users": users}, {"roles": bson.A{bson.M{"role": "read", "db": "test"}}},
	} {
		refresh()
		require.NoError(t, kill(pattern))
		require.Empty(t, list())
	}
}
