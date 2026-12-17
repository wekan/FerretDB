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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestOplogTransactionChain(t *testing.T) {
	if !setup.IsMongoDB(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires transactions with oplog writes")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, db := s.Ctx, s.Collection.Database()
	name := primitive.NewObjectID().Hex()
	require.NoError(t, db.CreateCollection(ctx, name))
	coll := db.Collection(name)
	defer coll.Drop(ctx)
	log := db.Client().Database("local").Collection("oplog.rs")
	filter := bson.D{{"o.applyOps.ns", db.Name() + "." + name}}
	entries := func() []bson.M {
		t.Helper()
		cur, err := log.Find(ctx, filter, options.Find().SetSort(bson.D{{"ts", 1}}).SetProjection(bson.D{{"o.applyOps.o.payload", 0}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	payload := strings.Repeat("x", 8*1024*1024+1024)
	for _, commit := range []bool{false, true} {
		require.NoError(t, sess.StartTransaction())
		for i := 0; i < 2; i++ {
			_, err = coll.InsertOne(tx, bson.D{{"_id", i}, {"payload", payload}})
			require.NoError(t, err)
		}
		require.Empty(t, entries())
		if !commit {
			require.NoError(t, sess.AbortTransaction(tx))
			require.Empty(t, entries())
			continue
		}
		require.NoError(t, sess.CommitTransaction(tx))
	}
	rows := entries()
	require.Len(t, rows, 2)
	var id bson.M
	require.NoError(t, bson.Unmarshal(sess.ID(), &id))
	prev := bson.M{"ts": primitive.Timestamp{}, "t": int64(-1)}
	for i, row := range rows {
		require.Equal(t, "admin.$cmd", row["ns"])
		require.Equal(t, "c", row["op"])
		require.Equal(t, id["id"], row["lsid"].(bson.M)["id"])
		require.Equal(t, rows[0]["txnNumber"], row["txnNumber"])
		require.Equal(t, prev, row["prevOpTime"])
		prev = bson.M{"ts": row["ts"], "t": row["t"]}
		body := row["o"].(bson.M)
		ops := body["applyOps"].(bson.A)
		require.Len(t, ops, 1)
		op := ops[0].(bson.M)
		require.Equal(t, "i", op["op"])
		require.Equal(t, bson.M{"_id": int32(i)}, op["o2"])
		if i == 0 {
			require.Equal(t, true, body["partialTxn"])
			require.NotContains(t, body, "count")
		} else {
			require.NotContains(t, body, "partialTxn")
			require.EqualValues(t, 2, body["count"])
		}
	}
}
