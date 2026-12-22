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

func TestOplogRetryReplay(t *testing.T) {
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, c := s.Ctx, s.Collection
	db, name := c.Database(), c.Name()
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	run := func(n int64, cmd bson.D) bson.M {
		t.Helper()
		var reply bson.M
		require.NoError(t, db.RunCommand(tx, append(cmd, bson.E{"txnNumber", n})).Decode(&reply))
		return reply
	}
	id := func(i int) bson.M { return bson.M{"_id": i} }
	insert := func(a, b int) bson.D {
		return bson.D{{"insert", name}, {"documents", bson.A{id(a), id(b)}}, {"stmtIds", bson.A{a, b}}}
	}
	run(100, insert(2, 4))
	require.Equal(t, bson.A{int32(2), int32(4)}, run(100, insert(2, 4))["retriedStmtIds"])
	mixed := run(100, insert(4, 6))
	require.EqualValues(t, 2, mixed["n"])
	require.Equal(t, bson.A{int32(4)}, mixed["retriedStmtIds"])
	inc := bson.M{"$inc": bson.M{"x": 1}}
	update := bson.D{{"update", name}, {"updates", bson.A{
		bson.M{"q": id(2), "u": inc}, bson.M{"q": id(3), "u": inc, "upsert": true}, bson.M{"q": id(8), "u": inc},
	}}}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 2}}).Err())
	run(101, update)
	reply := run(101, update)
	require.EqualValues(t, 2, reply["n"])
	require.EqualValues(t, 1, reply["nModified"])
	require.Equal(t, bson.A{int32(0), int32(1)}, reply["retriedStmtIds"])
	require.Equal(t, bson.A{bson.M{"index": int32(1), "_id": int32(3)}}, reply["upserted"])
	// Measure the unmatched statement alone. Storage engines differ in
	// how many candidates they return for a missing numeric _id.
	run(101, bson.D{{"update", name}, {"updates", bson.A{bson.M{"q": id(8), "u": inc}}}, {"stmtId", 2}})
	modify := bson.D{{"findAndModify", name}, {"query", id(2)}, {"update", inc}}
	first := run(102, modify)
	require.EqualValues(t, 1, first["value"].(bson.M)["x"])
	again := run(102, modify)
	require.Equal(t, first["value"], again["value"])
	require.EqualValues(t, 0, again["retriedStmtId"])
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}}).Err())
	profiles, err := db.Collection("system.profile").Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var samples []bson.M
	require.NoError(t, profiles.All(ctx, &samples))
	require.Len(t, samples, 5)
	// Only the unmatched statement executes during a partial replay.
	require.Greater(t, samples[0]["docsExamined"].(int64), samples[1]["docsExamined"].(int64))
	require.Equal(t, samples[2]["docsExamined"], samples[1]["docsExamined"])
	require.EqualValues(t, 1, samples[3]["docsExamined"])
	require.NotContains(t, samples[4], "docsExamined")
	require.NotContains(t, samples[4], "nModified")
	var actual bson.M
	require.NoError(t, c.FindOne(ctx, id(2)).Decode(&actual))
	require.EqualValues(t, 2, actual["x"])
	del := bson.D{{"delete", name}, {"deletes", bson.A{bson.M{"q": id(2), "limit": 1}, bson.M{"q": id(8), "limit": 1}}}}
	run(103, del)
	replay := run(103, del)
	require.EqualValues(t, 1, replay["n"])
	require.Equal(t, bson.A{int32(0)}, replay["retriedStmtIds"])

	var sid bson.M
	require.NoError(t, bson.Unmarshal(sess.ID(), &sid))
	log := db.Client().Database("local").Collection("oplog.rs")
	cur, err := log.Find(ctx, bson.M{"lsid.id": sid["id"], "txnNumber": int64(100)}, options.Find().SetSort(bson.D{{"ts", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 2)
	require.Equal(t, rows[0]["ts"], rows[1]["prevOpTime"].(bson.M)["ts"])
	require.EqualValues(t, 6, rows[1]["stmtId"])

	noop := bson.D{{"update", name}, {"updates", bson.A{bson.M{"q": id(3), "u": bson.M{"$set": bson.M{"x": 1}}}}}}
	require.EqualValues(t, 0, run(104, noop)["nModified"])
	require.NotContains(t, run(104, noop), "retriedStmtIds")
	var ce mongo.CommandError
	require.ErrorAs(t, db.RunCommand(tx, append(del, bson.E{"txnNumber", int64(103)})).Err(), &ce)
	require.EqualValues(t, 225, ce.Code)
}
