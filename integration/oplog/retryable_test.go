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
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestOplogRetryableWrites(t *testing.T) {
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	var id bson.M
	require.NoError(t, bson.Unmarshal(sess.ID(), &id))
	name := coll.Name()
	run := func(n int64, cmd bson.D, code int32) {
		t.Helper()
		err := db.RunCommand(tx, append(cmd, bson.E{Key: "txnNumber", Value: n})).Err()
		if code == 0 {
			require.NoError(t, err)
			return
		}
		var we mongo.WriteException
		require.ErrorAs(t, err, &we)
		require.Len(t, we.WriteErrors, 1)
		require.EqualValues(t, code, we.WriteErrors[0].Code)
	}
	item := func(i int) bson.D { return bson.D{{"_id", i}} }
	update := func(i int) bson.D { return bson.D{{"q", item(i)}, {"u", bson.D{{"$set", bson.D{{"x", 1}}}}}} }
	del := func(i int) bson.D { return bson.D{{"q", item(i)}, {"limit", 1}} }
	run(50, bson.D{{"insert", name}, {"documents", bson.A{item(1)}}, {"stmtId", 3}}, 0)
	run(51, bson.D{{"insert", name}, {"documents", bson.A{item(2), item(3)}}, {"stmtIds", bson.A{7, 9}}}, 0)
	run(52, bson.D{{"update", name}, {"updates", bson.A{update(1), update(2)}}, {"stmtId", 11}}, 0)
	run(53, bson.D{{"delete", name}, {"deletes", bson.A{del(1), del(2)}}, {"stmtIds", bson.A{6, 8}}}, 0)
	run(54, bson.D{{"findAndModify", name}, {"query", item(3)}, {"update", bson.D{{"$set", bson.D{{"x", 2}}}}}, {"stmtId", 45}}, 0)
	run(55, bson.D{{"update", name}, {"updates", bson.A{append(update(3), bson.E{Key: "multi", Value: true})}}}, 72)
	run(56, bson.D{{"delete", name}, {"deletes", bson.A{bson.D{{"q", bson.D{}}, {"limit", 0}}}}}, 72)
	require.NoError(t, coll.FindOne(ctx, bson.D{{"x", 2}}).Err())
	log := db.Client().Database("local").Collection("oplog.rs")
	cur, err := log.Find(ctx, bson.D{{"lsid.id", id["id"]}, {"txnNumber", bson.D{{"$gte", 50}}}}, options.Find().SetSort(bson.D{{"ts", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 7)
	for i, row := range rows {
		n := []int64{50, 51, 52, 52, 53, 53, 54}[i]
		require.Equal(t, n, row["txnNumber"])
		require.Len(t, row["lsid"].(bson.M)["uid"].(primitive.Binary).Data, 32)
		prev := bson.M{"ts": primitive.Timestamp{}, "t": int64(-1)}
		if i > 0 && rows[i-1]["txnNumber"] == n {
			prev = bson.M{"ts": rows[i-1]["ts"], "t": rows[i-1]["t"]}
		}
		require.Equal(t, prev, row["prevOpTime"])
		if i == 1 {
			require.EqualValues(t, 1, row["multiOpType"])
			ops := row["o"].(bson.M)["applyOps"].(bson.A)
			require.Len(t, ops, 2)
			for j, op := range ops {
				require.EqualValues(t, 7+2*j, op.(bson.M)["stmtId"])
			}
			continue
		}
		require.EqualValues(t, []int{3, 0, 11, 12, 6, 8, 45}[i], row["stmtId"])
		require.Equal(t, rows[0]["ui"], row["ui"])
	}
	for _, tc := range []struct {
		args bson.D
		code int32
	}{
		{bson.D{{"stmtIds", bson.A{1}}}, 16},
		{bson.D{{"stmtIds", bson.A{1, "bad"}}}, 14},
		{bson.D{{"stmtId", "bad"}}, 14},
		{bson.D{{"stmtIds", bson.A{1, 2}}, {"stmtId", 1}}, 72},
	} {
		cmd := append(bson.D{{"insert", name}, {"documents", bson.A{item(4), item(5)}}}, tc.args...)
		var ce mongo.CommandError
		require.ErrorAs(t, db.RunCommand(ctx, cmd).Err(), &ce)
		require.Equal(t, tc.code, ce.Code)
	}
	n, err := coll.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)

	// An unordered duplicate must leave a gap in the recorded statement IDs.
	run(57, bson.D{{"insert", name}, {"documents", bson.A{item(4), item(3), item(5)}}, {"ordered", false}, {"stmtIds", bson.A{20, 23, 28}}}, 11000)
	cur, err = log.Find(ctx, bson.D{{"lsid.id", id["id"]}, {"txnNumber", int64(57)}}, options.Find().SetSort(bson.D{{"ts", 1}}))
	require.NoError(t, err)
	var retryRows []bson.M
	require.NoError(t, cur.All(ctx, &retryRows))
	var ids []int32
	for _, row := range retryRows {
		if row["op"] == "c" {
			for _, op := range row["o"].(bson.M)["applyOps"].(bson.A) {
				ids = append(ids, op.(bson.M)["stmtId"].(int32))
			}
		} else {
			ids = append(ids, row["stmtId"].(int32))
		}
	}
	require.Equal(t, []int32{20, 28}, ids)
}
