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

package cursors

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

// TestTailableCursorsBetweenSessions verifies that a tailable cursor can only
// be resumed from the session that opened it.
func TestTailableCursorsBetweenSessions(t *testing.T) {
	t.Parallel()
	s := setup.SetupWithOpts(t, nil)
	db, ctx := s.Collection.Database(), s.Ctx
	opts := options.CreateCollection().SetCapped(true).SetSizeInBytes(10000)
	require.NoError(t, db.CreateCollection(ctx, s.Collection.Name(), opts))
	_, err := s.Collection.InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}})
	require.NoError(t, err)

	owner, err := db.Client().StartSession()
	require.NoError(t, err)
	defer owner.EndSession(ctx)
	other, err := db.Client().StartSession()
	require.NoError(t, err)
	defer other.EndSession(ctx)

	var reply struct{ Cursor struct{ ID int64 } }
	find := bson.D{{Key: "find", Value: s.Collection.Name()}, {Key: "batchSize", Value: 1}, {Key: "tailable", Value: true}}
	require.NoError(t, mongo.WithSession(ctx, owner, func(sc mongo.SessionContext) error {
		return db.RunCommand(sc, find).Decode(&reply)
	}))
	id := reply.Cursor.ID
	require.NotZero(t, id)
	defer func() {
		require.NoError(t, db.RunCommand(ctx, bson.D{{Key: "killCursors", Value: s.Collection.Name()}, {Key: "cursors", Value: bson.A{id}}}).Err())
	}()

	getMore := bson.D{{Key: "getMore", Value: id}, {Key: "collection", Value: s.Collection.Name()}, {Key: "batchSize", Value: 1}}
	err = mongo.WithSession(ctx, other, func(sc mongo.SessionContext) error {
		return db.RunCommand(sc, getMore).Err()
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 50738, commandErr.Code)
	require.NoError(t, mongo.WithSession(ctx, owner, func(sc mongo.SessionContext) error {
		return db.RunCommand(sc, getMore).Err()
	}))
}
