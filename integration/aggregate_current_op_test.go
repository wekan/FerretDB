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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/FerretDB/FerretDB/integration/setup"
)

func TestAggregateCurrentOp(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	admin := collection.Database().Client().Database("admin")
	source := bson.M{"$currentOp": bson.M{"localOps": true}}
	cursor, err := admin.Aggregate(ctx, bson.A{
		source,
		bson.M{"$match": bson.M{"active": true, "command.aggregate": 1}},
		bson.M{"$project": bson.M{"type": 1, "opid": 1, "secs_running": 1}},
	})
	require.NoError(t, err)
	var rows []struct {
		Type    string
		OpID    int64
		Seconds int64 `bson:"secs_running"`
	}
	require.NoError(t, cursor.All(ctx, &rows))
	require.NotEmpty(t, rows)
	for _, row := range rows {
		require.Equal(t, "op", row.Type)
		require.NotZero(t, row.OpID)
		require.GreaterOrEqual(t, row.Seconds, int64(0))
	}

	_, err = collection.Database().Aggregate(ctx, bson.A{source})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(73), commandErr.Code)
	_, err = admin.Aggregate(ctx, bson.A{bson.M{"$documents": bson.A{bson.M{}}}, source})
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, int32(40602), commandErr.Code)
}

func TestKillActiveGetMore(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	client := collection.Database().Client()

	session, err := client.StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	sessionCtx := mongo.NewSessionContext(ctx, session)
	stream, err := collection.Watch(sessionCtx, mongo.Pipeline{})
	require.NoError(t, err)
	defer stream.Close(sessionCtx)
	cursorID := stream.ID()
	require.NotZero(t, cursorID)

	waitCtx, cancel := context.WithTimeout(sessionCtx, 12*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- collection.Database().RunCommand(waitCtx, bson.D{
			{"getMore", cursorID}, {"collection", collection.Name()}, {"maxTimeMS", int64(8000)},
		}).Err()
	}()

	interruptGetMore(t, ctx, waitCtx, collection, cursorID, result, nil)
	require.NoError(t, client.Ping(ctx, nil))
}

func TestCurrentOpIdleConnections(t *testing.T) {
	t.Parallel()
	setupResult := setup.SetupWithOpts(t, &setup.SetupOpts{})
	ctx := setupResult.Ctx
	observer := setupResult.Collection.Database().Client().Database("admin")
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(setupResult.MongoDBURI).SetMaxPoolSize(1))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	var hello struct {
		ConnectionID int32 `bson:"connectionId"`
	}
	require.NoError(t, client.Database("admin").RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
	require.NotZero(t, hello.ConnectionID)

	list := func(includeIdle bool) []bson.M {
		t.Helper()
		cursor, err := observer.Aggregate(ctx, bson.A{
			bson.M{"$currentOp": bson.M{"idleConnections": includeIdle}},
			bson.M{"$match": bson.M{"connectionId": hello.ConnectionID, "active": false}},
		})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}

	require.Empty(t, list(false))
	require.Len(t, list(true), 1)
	require.NoError(t, client.Disconnect(ctx))
	require.Eventually(t, func() bool {
		return len(list(true)) == 0
	}, 5*time.Second, 25*time.Millisecond)
}

func TestCurrentOpIdleCursors(t *testing.T) {
	t.Parallel()
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{bson.M{"_id": 1}, bson.M{"_id": 2}, bson.M{"_id": 3}})
	require.NoError(t, err)
	clientCursor, err := collection.Find(ctx, bson.M{}, options.Find().SetSort(bson.M{"_id": 1}).SetBatchSize(1))
	require.NoError(t, err)
	defer clientCursor.Close(ctx)
	id := clientCursor.ID()
	require.NotZero(t, id)
	admin := collection.Database().Client().Database("admin")

	type idleCursor struct {
		Active    bool
		Namespace string `bson:"ns"`
		Cursor    struct {
			ID         int64     `bson:"cursorId"`
			Batches    int64     `bson:"nBatchesReturned"`
			Docs       int64     `bson:"nDocsReturned"`
			LastAccess time.Time `bson:"lastAccessDate"`
		}
	}
	list := func(includeIdle bool) []idleCursor {
		t.Helper()
		cursor, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$currentOp": bson.M{"idleCursors": includeIdle}},
			bson.M{"$match": bson.M{"type": "idleCursor", "cursor.cursorId": id}},
		})
		require.NoError(t, err)
		var rows []idleCursor
		require.NoError(t, cursor.All(ctx, &rows))
		return rows
	}

	require.Empty(t, list(false))
	first := list(true)
	require.Len(t, first, 1)
	require.False(t, first[0].Active)
	require.Equal(t, collection.Database().Name()+"."+collection.Name(), first[0].Namespace)
	require.Equal(t, id, first[0].Cursor.ID)
	require.Equal(t, int64(1), first[0].Cursor.Batches)
	require.Equal(t, int64(1), first[0].Cursor.Docs)
	require.False(t, first[0].Cursor.LastAccess.IsZero())

	require.True(t, clientCursor.Next(ctx))
	require.True(t, clientCursor.Next(ctx))
	second := list(true)
	require.Len(t, second, 1)
	require.Equal(t, int64(2), second[0].Cursor.Batches)
	require.Equal(t, int64(2), second[0].Cursor.Docs)
	require.False(t, second[0].Cursor.LastAccess.Before(first[0].Cursor.LastAccess))

	require.NoError(t, clientCursor.Close(ctx))
	require.Empty(t, list(true))
}

func TestAggregateCurrentOpIdleSessions(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires SQLite or native PostgreSQL")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	admin := db.Client().Database("admin")
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, sess)
	check := func(spec bson.M, count int) {
		t.Helper()
		cursor, err := admin.Aggregate(ctx, bson.A{bson.M{"$currentOp": spec}, bson.M{"$match": bson.M{"type": "idleSession", "lsid.id": sess.ID().Lookup("id")}}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cursor.All(ctx, &rows))
		require.Len(t, rows, count)
		for _, row := range rows {
			require.Equal(t, false, row["active"])
			tx := row["transaction"].(bson.M)
			params := tx["parameters"].(bson.M)
			require.Equal(t, false, params["autocommit"])
			require.IsType(t, int64(0), params["txnNumber"])
			require.NotNil(t, tx["startWallClockTime"])
			require.NotNil(t, tx["expiryTime"])
			require.Equal(t, tx["timeOpenMicros"], tx["timeActiveMicros"].(int64)+tx["timeInactiveMicros"].(int64))
		}
	}
	for _, commit := range []bool{false, true} {
		require.NoError(t, sess.StartTransaction())
		_, err = coll.InsertOne(txCtx, bson.M{"_id": 1})
		require.NoError(t, err)
		check(bson.M{}, 1)
		check(bson.M{"idleSessions": true}, 1)
		check(bson.M{"idleSessions": false}, 0)
		if commit {
			require.NoError(t, sess.CommitTransaction(ctx))
		} else {
			require.NoError(t, sess.AbortTransaction(ctx))
		}
		check(bson.M{}, 0)
	}
}

func interruptGetMore(t *testing.T, ctx, waitCtx context.Context, collection *mongo.Collection, cursorID int64, result <-chan error, interrupt bson.D) {
	t.Helper()
	admin := collection.Database().Client().Database("admin")
	var opID int64
	require.Eventually(t, func() bool {
		cursor, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$currentOp": bson.M{}},
			bson.M{"$match": bson.M{
				"active": true, "command.getMore": cursorID,
				"ns": collection.Database().Name() + "." + collection.Name(),
			}},
		})
		if err != nil {
			return false
		}
		var ops []struct {
			ID int64 `bson:"opid"`
		}
		if err = cursor.All(ctx, &ops); err != nil || len(ops) == 0 {
			return false
		}
		opID = ops[0].ID
		return opID != 0
	}, 5*time.Second, 25*time.Millisecond)

	idle, err := admin.Aggregate(ctx, bson.A{
		bson.M{"$currentOp": bson.M{"idleCursors": true}},
		bson.M{"$match": bson.M{"type": "idleCursor", "cursor.cursorId": cursorID}},
	})
	require.NoError(t, err)
	require.False(t, idle.Next(ctx))
	require.NoError(t, idle.Err())
	require.NoError(t, idle.Close(ctx))

	want := int32(43)
	if interrupt == nil {
		interrupt = bson.D{{"killOp", 1}, {"op", opID}}
		want = 11601
	}
	require.NoError(t, admin.RunCommand(ctx, interrupt).Err())
	select {
	case err := <-result:
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, want, commandErr.Code)
	case <-waitCtx.Done():
		t.Fatal("getMore did not return after interruption")
	}
}

func TestInterruptTransactionGetMore(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	for _, command := range []string{"killOp", "killSessions", "endSessions"} {
		t.Run(command, func(t *testing.T) {
			ctx, collection := setup.Setup(t)
			db := collection.Database()
			require.NoError(t, db.CreateCollection(ctx, collection.Name()))
			session, err := db.Client().StartSession()
			require.NoError(t, err)
			defer session.EndSession(ctx)
			txCtx := mongo.NewSessionContext(ctx, session)
			require.NoError(t, session.StartTransaction())
			doc := bson.D{{"_id", "pending"}}
			_, err = collection.InsertOne(txCtx, doc)
			require.NoError(t, err)
			// A zero-size first batch defers evaluation until getMore.
			fn := bson.D{{"body", "function() { var end = Date.now() + 8000; while (Date.now() < end) {} return 1; }"}, {"args", bson.A{}}, {"lang", "js"}}
			pipeline := mongo.Pipeline{{{"$project", bson.D{{"slow", bson.D{{"$function", fn}}}}}}}
			var reply struct{ Cursor struct{ ID int64 } }
			require.NoError(t, db.RunCommand(txCtx, bson.D{{"aggregate", collection.Name()}, {"pipeline", pipeline}, {"cursor", bson.D{{"batchSize", 0}}}}).Decode(&reply))
			id := reply.Cursor.ID
			require.NotZero(t, id)
			get := bson.D{{"getMore", id}, {"collection", collection.Name()}}
			waitCtx, cancel := context.WithTimeout(txCtx, 12*time.Second)
			defer cancel()
			result := make(chan error, 1)
			var interrupt bson.D
			if command != "killOp" {
				interrupt = bson.D{{command, bson.A{session.ID()}}}
			}
			go func() { result <- db.RunCommand(waitCtx, get).Err() }()
			interruptGetMore(t, ctx, waitCtx, collection, id, result, interrupt)
			var ce mongo.CommandError
			require.ErrorAs(t, session.CommitTransaction(ctx), &ce)
			require.EqualValues(t, 251, ce.Code)
			require.Equal(t, command == "killOp", ce.HasErrorLabel("TransientTransactionError"))
			require.ErrorAs(t, db.RunCommand(txCtx, get).Err(), &ce)
			require.EqualValues(t, 43, ce.Code)
			// The same key is writable once rollback releases the mutation lock.
			writeCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			_, err = collection.InsertOne(writeCtx, doc)
			require.NoError(t, err)
		})
	}
}

func TestInterruptSessionRead(t *testing.T) {
	if setup.IsMongoDB(t) {
		t.Skip("requires local JavaScript execution")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	admin := db.Client().Database("admin")
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	fn := bson.M{"body": "function() { var end = Date.now() + 8000; while (Date.now() < end) {} return 1; }", "args": bson.A{}, "lang": "js"}
	cmd := bson.D{{"aggregate", coll.Name()}, {"pipeline", bson.A{bson.M{"$project": bson.M{"slow": bson.M{"$function": fn}}}}}, {"cursor", bson.M{}}}
	for _, name := range []string{"killSessions", "endSessions"} {
		t.Run(name, func(t *testing.T) {
			readCtx, cancel := context.WithTimeout(mongo.NewSessionContext(ctx, sess), 12*time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- db.RunCommand(readCtx, cmd).Err() }()
			require.Eventually(t, func() bool {
				c, err := admin.Aggregate(ctx, bson.A{
					bson.M{"$currentOp": bson.M{}},
					bson.M{"$match": bson.M{"active": true, "command.aggregate": coll.Name(), "ns": db.Name() + "." + coll.Name()}},
				})
				if err != nil {
					return false
				}
				defer c.Close(ctx)
				return c.Next(ctx)
			}, 4*time.Second, 25*time.Millisecond)
			require.NoError(t, admin.RunCommand(ctx, bson.D{{name, bson.A{sess.ID()}}}).Err())
			select {
			case err := <-result:
				var ce mongo.CommandError
				require.ErrorAs(t, err, &ce)
				require.EqualValues(t, 11601, ce.Code)
			case <-time.After(3 * time.Second):
				t.Fatal("first batch still running after session termination")
			}
			require.NoError(t, coll.FindOne(mongo.NewSessionContext(ctx, sess), bson.M{}).Err())
		})
	}
}

// TestInterruptSessionWrite holds the mutation gate until the queued command
// has returned, so cancellation cannot be confused with ordinary completion.
func TestInterruptSessionWrite(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	admin := db.Client().Database("admin")
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	holder, err := db.Client().StartSession()
	require.NoError(t, err)
	defer holder.EndSession(ctx)
	writer, err := db.Client().StartSession()
	require.NoError(t, err)
	defer writer.EndSession(ctx)
	require.NoError(t, holder.StartTransaction())
	_, err = coll.InsertOne(mongo.NewSessionContext(ctx, holder), bson.M{"_id": 2})
	require.NoError(t, err)
	interrupt := func(cmd bson.D, name string, ready func() bool) {
		t.Helper()
		writeCtx, cancel := context.WithTimeout(mongo.NewSessionContext(ctx, writer), 10*time.Second)
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- db.RunCommand(writeCtx, cmd).Err() }()
		require.Eventually(t, func() bool {
			c, err := admin.Aggregate(ctx, bson.A{
				bson.M{"$currentOp": bson.M{}},
				bson.M{"$match": bson.M{"active": true, "command." + cmd[0].Key: coll.Name(), "ns": db.Name() + "." + coll.Name()}},
			})
			if err != nil {
				return false
			}
			defer c.Close(ctx)
			return c.Next(ctx) && (ready == nil || ready())
		}, 4*time.Second, 25*time.Millisecond)
		require.NoError(t, admin.RunCommand(ctx, bson.D{{name, bson.A{writer.ID()}}}).Err())
		select {
		case err := <-result:
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.EqualValues(t, 11601, ce.Code)
		case <-time.After(3 * time.Second):
			t.Fatalf("%s still waiting after %s", cmd[0].Key, name)
		}
	}
	for i, cmd := range []bson.D{
		{{"insert", coll.Name()}, {"documents", bson.A{bson.M{"_id": 3}}}},
		{{"update", coll.Name()}, {"updates", bson.A{bson.M{"q": bson.M{}, "u": bson.M{"$set": bson.M{"changed": true}}}}}},
		{{"delete", coll.Name()}, {"deletes", bson.A{bson.M{"q": bson.M{}, "limit": 1}}}},
		{{"findAndModify", coll.Name()}, {"query", bson.M{}}, {"remove", true}},
	} {
		interrupt(cmd, []string{"killSessions", "endSessions"}[i%2], nil)
	}
	require.NoError(t, holder.AbortTransaction(ctx))
	// Now interrupt an update evaluating an expression with the gate free.
	fn := bson.M{"body": "function() { var end = Date.now() + 8000; while (Date.now() < end) {} return 1; }", "args": bson.A{}, "lang": "js"}
	pipeline := bson.A{bson.M{"$set": bson.M{"changed": bson.M{"$function": fn}}}}
	interrupt(bson.D{{"update", coll.Name()}, {"updates", bson.A{bson.M{"q": bson.M{"_id": 1}, "u": pipeline}}}}, "killSessions", nil)
	_, err = coll.InsertOne(mongo.NewSessionContext(ctx, writer), bson.M{"_id": 3})
	require.NoError(t, err)
	n, err := coll.CountDocuments(ctx, bson.M{"changed": bson.M{"$exists": false}})
	require.NoError(t, err)
	require.EqualValues(t, 2, n)

	// Wait for the first statement to be visible outside the command.
	// Interrupt the slow second update before the third can run.
	step := func(id int, update any) bson.M {
		return bson.M{"q": bson.M{"_id": id}, "u": update}
	}
	mark := bson.M{"$inc": bson.M{"hits": 1}}
	batch := bson.A{step(1, mark), step(1, pipeline), step(3, mark)}
	interrupt(bson.D{{"update", coll.Name()}, {"ordered", false}, {"updates", batch}}, "endSessions", func() bool {
		return coll.FindOne(ctx, bson.M{"_id": 1, "hits": 1}).Err() == nil
	})
	require.NoError(t, coll.FindOne(ctx, bson.M{"_id": 1, "hits": 1, "changed": bson.M{"$exists": false}}).Err())
	require.NoError(t, coll.FindOne(ctx, bson.M{"_id": 3, "hits": bson.M{"$exists": false}}).Err())
}

func TestOperationPrivileges(t *testing.T) {
	for _, role := range []string{"hostManager", "clusterAdmin"} {
		t.Run(role, func(t *testing.T) { testOperationPrivileges(t, role) })
	}
}

func testOperationPrivileges(t *testing.T, role string) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM and change streams")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	user := "operation_observer"
	monitor := bson.M{"role": "clusterMonitor", "db": "admin"}
	host := bson.M{"role": "hostManager", "db": "admin"}
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{monitor}}}).Err())
	defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", user}}).Err()) }()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	admin := client.Database("admin")
	denied := func(err error) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 13, ce.Code)
	}
	_, err = coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	stream, err := coll.Watch(tx, mongo.Pipeline{})
	require.NoError(t, err)
	defer stream.Close(tx)
	id := stream.ID()
	require.NotZero(t, id)
	list := func(all bool, filter bson.M) []bson.M {
		t.Helper()
		c, err := admin.Aggregate(ctx, bson.A{bson.M{"$currentOp": bson.M{"allUsers": all, "idleCursors": true}}, bson.M{"$match": filter}})
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, c.All(ctx, &rows))
		return rows
	}
	idle := bson.M{"type": "idleCursor", "cursor.cursorId": id}
	require.Empty(t, list(false, idle))
	require.Len(t, list(true, idle), 1)
	for _, all := range []bool{false, true} {
		c, err := admin.Aggregate(ctx, bson.A{
			bson.M{"$currentOp": bson.M{"allUsers": all, "idleCursors": true}},
			bson.M{"$facet": bson.M{"visible": bson.A{bson.M{"$match": idle}}}},
		})
		require.NoError(t, err)
		var rows []struct{ Visible []bson.Raw }
		require.NoError(t, c.All(ctx, &rows))
		require.Len(t, rows, 1)
		if all {
			require.Len(t, rows[0].Visible, 1)
		} else {
			require.Empty(t, rows[0].Visible)
		}
	}
	wait, cancel := context.WithTimeout(tx, 12*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- db.RunCommand(wait, bson.D{{"getMore", id}, {"collection", coll.Name()}, {"maxTimeMS", int64(8000)}}).Err()
	}()
	filter := bson.M{"command.getMore": id}
	var op any
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if rows := list(true, filter); len(rows) == 1 {
			op = rows[0]["opid"]
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	require.NotNil(t, op)
	require.Empty(t, list(false, filter))
	legacy := func(own bool) bool {
		t.Helper()
		var res struct {
			Ops []bson.M `bson:"inprog"`
		}
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"currentOp", 1}, {"$ownOps", own}}).Decode(&res))
		for _, row := range res.Ops {
			if row["opid"] == op {
				return true
			}
		}
		return false
	}
	require.True(t, legacy(false))
	require.False(t, legacy(true))
	kill := bson.D{{"killOp", 1}, {"op", op}}
	denied(admin.RunCommand(ctx, kill).Err())
	cursor, err := admin.Aggregate(ctx, bson.A{bson.M{"$currentOp": bson.M{"allUsers": true}}}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(ctx)
	require.True(t, cursor.Next(ctx))
	require.NotZero(t, cursor.ID())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"roles", bson.A{host}}}).Err())
	require.False(t, cursor.Next(ctx))
	denied(cursor.Err())
	_, err = admin.Aggregate(ctx, bson.A{bson.M{"$currentOp": bson.M{"allUsers": true}}})
	denied(err)
	var info bson.M
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"rolesInfo", "hostManager"}, {"showPrivileges", true}}).Decode(&info))
	require.Equal(t, bson.A{bson.M{"resource": bson.M{"cluster": true}, "actions": bson.A{"killAnyCursor", "killAnySession", "killop"}}}, info["roles"].(bson.A)[0].(bson.M)["privileges"])
	denied(admin.RunCommand(ctx, bson.D{{"currentOp", 1}}).Err())
	require.False(t, legacy(true))
	denied(client.Database(db.Name()).Collection(coll.Name()).FindOne(ctx, bson.M{}).Err())
	if role == "clusterAdmin" {
		grant := bson.M{"role": role, "db": "admin"}
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"roles", bson.A{grant}}}).Err())
		require.True(t, legacy(false))
		denied(client.Database(db.Name()).Collection(coll.Name()).FindOne(ctx, bson.M{}).Err())
		denied(admin.RunCommand(ctx, bson.D{{"rolesInfo", "hostManager"}}).Err())
	}
	require.NoError(t, admin.RunCommand(ctx, kill).Err())
	select {
	case err := <-result:
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 11601, ce.Code)
	case <-wait.Done():
		t.Fatal("cross-user killOp did not interrupt getMore")
	}
}

func TestCursorKillPrivileges(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	_, err := coll.InsertOne(ctx, bson.M{"_id": 1})
	require.NoError(t, err)
	const user = "cursor_operator"
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{}}}).Err())
	defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", user}}).Err()) }()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	operator := client.Database(db.Name())
	setRole := func(name string) {
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"roles", bson.A{bson.M{"role": name, "db": "admin"}}}}).Err())
	}
	t.Run("Scoped", func(t *testing.T) {
		const role = "cursorCloser"
		admin := db.Client().Database("admin")
		privilege := func(scope, collection string) bson.M {
			return bson.M{"resource": bson.M{"db": scope, "collection": collection}, "actions": bson.A{"killAnyCursor"}}
		}
		local := privilege(db.Name(), coll.Name())
		wrong := privilege(db.Name(), coll.Name()+"_other")
		other := privilege(db.Name()+"_other", coll.Name())
		create := func(p bson.M) bson.D {
			return bson.D{{"createRole", role}, {"roles", bson.A{}}, {"privileges", bson.A{p}}}
		}
		var ce mongo.CommandError
		require.ErrorAs(t, db.RunCommand(ctx, create(other)).Err(), &ce)
		require.EqualValues(t, 49, ce.Code)
		require.NoError(t, db.RunCommand(ctx, create(wrong)).Err())
		defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropRole", role}}).Err()) }()
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"createRole", role}, {"roles", bson.A{bson.M{"role": role, "db": db.Name()}}}, {"privileges", bson.A{other}}}).Err())
		defer func() { require.NoError(t, admin.RunCommand(ctx, bson.D{{"dropRole", role}}).Err()) }()
		setRole(role)
		open := func() int64 {
			var first struct{ Cursor struct{ ID int64 } }
			require.NoError(t, db.RunCommand(ctx, bson.D{{"find", coll.Name()}, {"batchSize", 0}}).Decode(&first))
			require.NotZero(t, first.Cursor.ID)
			return first.Cursor.ID
		}
		kill := func(id int64, allowed bool) {
			t.Helper()
			var reply bson.M
			require.NoError(t, operator.RunCommand(ctx, bson.D{{"killCursors", coll.Name()}, {"cursors", bson.A{id}}}).Decode(&reply))
			if allowed {
				require.Equal(t, bson.A{id}, reply["cursorsKilled"])
			} else {
				require.Equal(t, bson.A{id}, reply["cursorsNotFound"])
			}
		}
		id := open()
		kill(id, false)
		edit := func(cmd string, p ...any) error {
			return db.RunCommand(ctx, bson.D{{cmd, role}, {"privileges", bson.A(p)}}).Err()
		}
		require.Error(t, edit("grantPrivilegesToRole", local, other))
		kill(id, false)
		require.NoError(t, edit("grantPrivilegesToRole", local, local))
		var status struct{ AuthInfo bson.M }
		require.NoError(t, operator.RunCommand(ctx, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}}).Decode(&status))
		require.ElementsMatch(t, bson.A{local, wrong, other}, status.AuthInfo["authenticatedUserPrivileges"])
		require.ErrorAs(t, operator.RunCommand(ctx, bson.D{{"getMore", id}, {"collection", coll.Name()}}).Err(), &ce)
		require.EqualValues(t, 13, ce.Code)
		kill(id, true)
		id = open()
		require.NoError(t, edit("revokePrivilegesFromRole", local))
		kill(id, false)
		require.NoError(t, edit("updateRole", privilege(db.Name(), "")))
		kill(id, true)
		require.NoError(t, edit("updateRole", wrong))
		for _, p := range []bson.M{privilege("", coll.Name()), privilege("", "")} {
			id = open()
			kill(id, false)
			require.NoError(t, admin.RunCommand(ctx, bson.D{{"grantPrivilegesToRole", role}, {"privileges", bson.A{p}}}).Err())
			kill(id, true)
			require.NoError(t, admin.RunCommand(ctx, bson.D{{"revokePrivilegesFromRole", role}, {"privileges", bson.A{p}}}).Err())
		}
	})
	for _, role := range []string{"hostManager", "clusterAdmin"} {
		var first struct{ Cursor struct{ ID int64 } }
		require.NoError(t, db.RunCommand(ctx, bson.D{{"find", coll.Name()}, {"batchSize", 0}}).Decode(&first))
		id := first.Cursor.ID
		require.NotZero(t, id)
		kill := func(target *mongo.Database, collection string, allowed bool) {
			t.Helper()
			var reply bson.M
			require.NoError(t, target.RunCommand(ctx, bson.D{{"killCursors", collection}, {"cursors", bson.A{id}}}).Decode(&reply))
			if allowed {
				require.Equal(t, bson.A{id}, reply["cursorsKilled"])
				require.Empty(t, reply["cursorsNotFound"])
			} else {
				require.Empty(t, reply["cursorsKilled"])
				require.Equal(t, bson.A{id}, reply["cursorsNotFound"])
			}
		}
		setRole("clusterMonitor")
		kill(operator, coll.Name(), false)
		setRole(role)
		kill(operator, coll.Name()+"_other", false)
		kill(client.Database(db.Name()+"_other"), coll.Name(), false)
		var ce mongo.CommandError
		more := bson.D{{"getMore", id}, {"collection", coll.Name()}}
		require.ErrorAs(t, operator.RunCommand(ctx, more).Err(), &ce)
		require.EqualValues(t, 13, ce.Code)
		require.Error(t, operator.RunCommand(ctx, bson.D{{"killCursors", coll.Name()}, {"cursors", bson.A{id, "bad"}}}).Err())
		setRole("clusterManager")
		kill(operator, coll.Name(), false)
		setRole(role)
		kill(operator, coll.Name(), true)
		kill(operator, coll.Name(), false)
		require.ErrorAs(t, db.RunCommand(ctx, more).Err(), &ce)
		require.EqualValues(t, 43, ce.Code)

		// The cluster privilege does not cross transaction lifetimes.
		sess, err := db.Client().StartSession()
		require.NoError(t, err)
		tx := mongo.NewSessionContext(ctx, sess)
		require.NoError(t, sess.StartTransaction())
		cur, err := coll.Find(tx, bson.D{}, options.Find().SetBatchSize(0))
		require.NoError(t, err)
		id = cur.ID()
		require.NotZero(t, id)
		kill(operator, coll.Name(), false)
		require.True(t, cur.Next(tx), cur.Err())
		require.NoError(t, cur.Close(tx))
		require.NoError(t, sess.AbortTransaction(ctx))
		sess.EndSession(ctx)
	}
}

func TestCustomDiagnosticRoles(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local SCRAM")
	}
	s := setup.SetupWithOpts(t, nil)
	ctx, db := s.Ctx, s.Collection.Database()
	admin := db.Client().Database("admin")
	name, user := "diagnosticReader", "diagnosticUser"
	ref := bson.M{"role": name, "db": "admin"}
	define := func(cmd string, actions ...any) bson.D {
		privileges := bson.A{}
		if len(actions) > 0 {
			privileges = append(privileges, bson.M{"resource": bson.M{"cluster": true}, "actions": bson.A(actions)})
		}
		return bson.D{{cmd, name}, {"privileges", privileges}, {"roles", bson.A{}}}
	}
	create := define("createRole", "inprog")
	drop := bson.D{{"dropRole", name}}
	require.Error(t, db.RunCommand(ctx, create).Err())
	require.Error(t, admin.RunCommand(ctx, define("createRole", "unknown")).Err())
	require.Error(t, admin.RunCommand(ctx, bson.D{{"createRole", name}, {"roles", bson.A{"unsupportedRole"}}, {"privileges", bson.A{}}}).Err())
	require.Error(t, admin.RunCommand(ctx, bson.D{{"createRole", name}, {"roles", bson.A{}}, {"privileges", bson.A{bson.M{"resource": bson.M{"db": "admin", "collection": ""}, "actions": bson.A{"inprog"}}}}}).Err())
	require.NoError(t, admin.RunCommand(ctx, create).Err())
	defer func() { require.NoError(t, admin.RunCommand(ctx, drop).Err()) }()
	require.Error(t, admin.RunCommand(ctx, create).Err())
	require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", user}, {"pwd", "test-pass"}, {"roles", bson.A{ref}}}).Err())
	defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropUser", user}}).Err()) }()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
	require.NoError(t, err)
	defer client.Disconnect(ctx)
	observer := client.Database("admin")
	denied := func(err error) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 13, ce.Code, err)
	}
	current := func() error { return observer.RunCommand(ctx, bson.D{{"currentOp", 1}}).Err() }
	sessions := func() error {
		cur, err := observer.Aggregate(ctx, bson.A{bson.M{"$listLocalSessions": bson.M{"allUsers": true}}})
		if err == nil {
			err = cur.Close(ctx)
		}
		return err
	}
	require.NoError(t, current())
	denied(sessions())
	denied(observer.RunCommand(ctx, define("updateRole", "listSessions")).Err())
	denied(observer.RunCommand(ctx, drop).Err())
	denied(observer.RunCommand(ctx, create).Err())
	denied(observer.RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
	var info struct{ Roles []bson.M }
	require.NoError(t, observer.RunCommand(ctx, bson.D{{"rolesInfo", name}, {"showPrivileges", true}}).Decode(&info))
	require.Len(t, info.Roles, 1)
	require.Equal(t, false, info.Roles[0]["isBuiltin"])
	require.Equal(t, create[1].Value, info.Roles[0]["privileges"])
	var status struct{ AuthInfo bson.M }
	require.NoError(t, observer.RunCommand(ctx, bson.D{{"connectionStatus", 1}, {"showPrivileges", true}}).Decode(&status))
	require.Equal(t, create[1].Value, status.AuthInfo["authenticatedUserPrivileges"])
	var users struct{ Users []bson.M }
	require.NoError(t, client.Database(db.Name()).RunCommand(ctx, bson.D{{"usersInfo", user}, {"showPrivileges", true}}).Decode(&users))
	require.Len(t, users.Users, 1)
	require.Equal(t, create[1].Value, users.Users[0]["inheritedPrivileges"])
	var listing struct{ Roles []bson.M }
	require.NoError(t, admin.RunCommand(ctx, bson.D{{"rolesInfo", 1}}).Decode(&listing))
	require.Len(t, listing.Roles, 1)
	require.Equal(t, name, listing.Roles[0]["role"])
	denied(observer.RunCommand(ctx, bson.D{{"rolesInfo", 1}}).Err())
	changePrivileges := func(cmd string) bson.D {
		return define(cmd, "listSessions", "listSessions")[:2]
	}
	grant := changePrivileges("grantPrivilegesToRole")
	revoke := changePrivileges("revokePrivilegesFromRole")
	denied(observer.RunCommand(ctx, grant).Err())
	denied(observer.RunCommand(ctx, revoke).Err())
	for range 2 {
		require.NoError(t, admin.RunCommand(ctx, grant).Err())
		require.NoError(t, current())
		require.NoError(t, sessions())
	}
	require.Error(t, admin.RunCommand(ctx, define("revokePrivilegesFromRole", "listSessions", "unknown")[:2]).Err())
	require.NoError(t, sessions())
	for range 2 {
		require.NoError(t, admin.RunCommand(ctx, revoke).Err())
		require.NoError(t, current())
		denied(sessions())
	}
	editCatalog := func(cmd, coll string, actions ...any) {
		privilege := bson.M{"resource": bson.M{"db": db.Name(), "collection": coll}, "actions": bson.A(actions)}
		require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"privileges", bson.A{privilege}}}).Err())
	}
	const grantCatalog, revokeCatalog = "grantPrivilegesToRole", "revokePrivilegesFromRole"
	t.Run("WatchPrivileges", func(t *testing.T) {
		const coll = "watch_grants"
		source := db.Collection(coll)
		_, err := source.InsertOne(ctx, bson.M{"v": 0})
		require.NoError(t, err)
		defer source.Drop(ctx)
		local := client.Database(db.Name())
		watch := func(target any, cluster bool, token bson.M) bson.D {
			opts := bson.M{"allChangesForCluster": cluster}
			if token != nil {
				opts["resumeAfter"] = token
			}
			return bson.D{{"aggregate", target}, {"pipeline", bson.A{bson.M{"$changeStream": opts}, bson.M{"$match": bson.M{"ns.db": db.Name(), "ns.coll": coll, "operationType": "insert"}}}}, {"cursor", bson.M{"batchSize": 0}}}
		}
		collection := watch(coll, false, nil)
		database := watch(1, false, nil)
		deployment := watch(1, true, nil)
		editCatalog(grantCatalog, coll, "changeStream")
		denied(local.RunCommand(ctx, collection).Err())
		editCatalog(grantCatalog, coll, "find")
		denied(local.RunCommand(ctx, database).Err())
		denied(local.RunCommand(ctx, watch("other", false, nil)).Err())
		require.NoError(t, local.RunCommand(ctx, bson.D{{"explain", collection}}).Err())
		open := func(reader *mongo.Database, cmd bson.D, ns string) bson.D {
			t.Helper()
			var reply struct{ Cursor struct{ ID int64 } }
			require.NoError(t, reader.RunCommand(ctx, cmd).Decode(&reply))
			require.NotZero(t, reply.Cursor.ID)
			t.Cleanup(func() { reader.RunCommand(ctx, bson.D{{"killCursors", ns}, {"cursors", bson.A{reply.Cursor.ID}}}) })
			return bson.D{{"getMore", reply.Cursor.ID}, {"collection", ns}, {"maxTimeMS", 500}, {"batchSize", 1}}
		}
		next := func(reader *mongo.Database, more bson.D, v int32) bson.M {
			t.Helper()
			_, err := source.InsertOne(ctx, bson.M{"v": v})
			require.NoError(t, err)
			var reply struct{ Cursor struct{ NextBatch []bson.M } }
			require.NoError(t, reader.RunCommand(ctx, more).Decode(&reply))
			require.Len(t, reply.Cursor.NextBatch, 1)
			event := reply.Cursor.NextBatch[0]
			require.Equal(t, v, event["fullDocument"].(bson.M)["v"])
			return event["_id"].(bson.M)
		}
		more := open(local, collection, coll)
		token := next(local, more, 1)
		editCatalog(revokeCatalog, coll, "changeStream")
		denied(local.RunCommand(ctx, more).Err())
		denied(local.RunCommand(ctx, watch(coll, false, token)).Err())
		denied(local.RunCommand(ctx, bson.D{{"explain", collection}}).Err())
		editCatalog(grantCatalog, coll, "changeStream")
		// Write during the gap and resume through a fresh authenticated
		// connection. The old cursor must not be needed to recover the event.
		require.NoError(t, local.RunCommand(ctx, bson.D{{"killCursors", coll}, {"cursors", bson.A{more[0].Value}}}).Err())
		_, err = source.InsertOne(ctx, bson.M{"v": 2})
		require.NoError(t, err)
		reconnect, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
		require.NoError(t, err)
		t.Cleanup(func() { reconnect.Disconnect(ctx) })
		fresh := reconnect.Database(db.Name())
		resumed := open(fresh, watch(coll, false, token), coll)
		var recovered struct{ Cursor struct{ NextBatch []bson.M } }
		require.NoError(t, fresh.RunCommand(ctx, resumed).Decode(&recovered))
		require.Len(t, recovered.Cursor.NextBatch, 1)
		require.EqualValues(t, 2, recovered.Cursor.NextBatch[0]["fullDocument"].(bson.M)["v"])
		editCatalog(revokeCatalog, coll, "find", "changeStream")
		editCatalog(grantCatalog, "", "find", "changeStream")
		denied(observer.RunCommand(ctx, deployment).Err())
		more = open(local, database, "$cmd.aggregate")
		next(local, more, 3)
		editCatalog(revokeCatalog, "", "find")
		denied(local.RunCommand(ctx, more).Err())
		editCatalog(revokeCatalog, "", "changeStream")
		global := bson.M{"resource": bson.M{"db": "", "collection": ""}, "actions": bson.A{"find", "changeStream"}}
		change := func(cmd string) {
			require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"privileges", bson.A{global}}}).Err())
		}
		change(grantCatalog)
		defer change(revokeCatalog)
		more = open(observer, deployment, "$cmd.aggregate")
		// Wait for BeginBatch, after authorization. A pending batch uses
		// its original grants, but the following request must see revocation.
		idle := func() bool {
			cur, err := observer.Aggregate(ctx, bson.A{
				bson.M{"$currentOp": bson.M{"idleCursors": true}},
				bson.M{"$match": bson.M{"type": "idleCursor", "cursor.cursorId": more[0].Value}},
			})
			require.NoError(t, err)
			defer cur.Close(ctx)
			found := cur.Next(ctx)
			require.NoError(t, cur.Err())
			return found
		}
		require.True(t, idle())
		more[2].Value = 8000
		result := make(chan error, 1)
		var pending struct{ Cursor struct{ NextBatch []bson.M } }
		wait, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		go func() { result <- observer.RunCommand(wait, more).Decode(&pending) }()
		for deadline := time.Now().Add(4 * time.Second); idle(); {
			require.True(t, time.Now().Before(deadline), "getMore never became active")
			time.Sleep(20 * time.Millisecond)
		}
		change(revokeCatalog)
		_, err = source.InsertOne(ctx, bson.M{"v": 4})
		require.NoError(t, err)
		require.NoError(t, <-result)
		require.Len(t, pending.Cursor.NextBatch, 1)
		event := pending.Cursor.NextBatch[0]
		require.EqualValues(t, 4, event["fullDocument"].(bson.M)["v"])
		denied(observer.RunCommand(ctx, more).Err())
		resume := watch(1, true, event["_id"].(bson.M))
		freshAdmin := reconnect.Database("admin")
		denied(freshAdmin.RunCommand(ctx, resume).Err())
		change(grantCatalog)
		next(freshAdmin, open(freshAdmin, resume, "$cmd.aggregate"), 5)
	})
	t.Run("OperationalRoles", func(t *testing.T) {
		local := client.Database(db.Name())
		const coll = "snapshot"
		defer db.Collection(coll).Drop(ctx)
		change := func(cmd, role string) {
			require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"roles", bson.A{role}}}).Err())
		}
		const grant, revoke = "grantRolesToRole", "revokeRolesFromRole"
		for _, role := range []string{"backup", "restore", "root"} {
			require.Error(t, db.RunCommand(ctx, bson.D{{"grantRolesToUser", user}, {"roles", bson.A{role}}}).Err())
		}
		run := func(cmd bson.D) error { return local.RunCommand(ctx, cmd).Err() }
		find := bson.D{{"find", coll}}
		insert := bson.D{{"insert", coll}, {"documents", bson.A{bson.M{"v": 1}}}, {"bypassDocumentValidation", true}}
		update := bson.D{{"update", coll}, {"updates", bson.A{bson.M{"q": bson.M{}, "u": bson.M{"$set": bson.M{"v": 2}}}}}}
		remove := bson.D{{"delete", coll}, {"deletes", bson.A{bson.M{"q": bson.M{}, "limit": 1}}}}
		indexes := bson.D{{"listIndexes", coll}}
		users := bson.D{{"usersInfo", 1}}
		stats := bson.D{{"dbStats", 1}}
		server := func() error { return observer.RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err() }
		checkPrivileges := func(role string, allowed, forbidden string) {
			t.Helper()
			var info struct {
				Roles []struct {
					Privileges []struct {
						Resource bson.M
						Actions  []string
					}
				}
			}
			require.NoError(t, observer.RunCommand(ctx, bson.D{{"rolesInfo", role}, {"showPrivileges", true}}).Decode(&info))
			require.Len(t, info.Roles, 1)
			var actions []string
			for _, p := range info.Roles[0].Privileges {
				if p.Resource["db"] == "" && p.Resource["collection"] == "" {
					actions = append(actions, p.Actions...)
				}
			}
			require.Contains(t, actions, allowed)
			require.NotContains(t, actions, forbidden)
		}
		change(grant, "restore")
		checkPrivileges("restore", "insert", "find")
		require.NoError(t, run(insert))
		require.NoError(t, run(bson.D{{"createIndexes", coll}, {"indexes", bson.A{bson.M{"key": bson.M{"v": 1}, "name": "v_1"}}}}))
		require.NoError(t, run(users))
		for _, cmd := range []bson.D{find, update, remove, indexes, stats} {
			denied(run(cmd))
		}
		denied(server())
		change(revoke, "restore")
		denied(run(insert))
		change(grant, "backup")
		checkPrivileges("backup", "find", "insert")
		for _, cmd := range []bson.D{find, indexes, {{"collStats", coll}}, {{"listCollections", 1}}} {
			require.NoError(t, run(cmd))
		}
		require.NoError(t, server())
		for _, cmd := range []bson.D{update, remove, users, stats, {{"insert", coll}, {"documents", bson.A{bson.M{"v": 3}}}}} {
			denied(run(cmd))
		}
		change(revoke, "backup")
		denied(run(find))
		change(grant, "root")
		checkPrivileges("root", "grantRole", "unknown")
		for _, cmd := range []bson.D{find, stats, users, update, remove} {
			require.NoError(t, run(cmd))
		}
		require.NoError(t, server())
		denied(observer.RunCommand(ctx, bson.D{{"find", "system.users"}}).Err())
		change(revoke, "root")
		denied(server())
		denied(run(find))
		denied(run(users))
	})
	t.Run("BuiltinAccountRoles", func(t *testing.T) {
		local := client.Database(db.Name())
		change := func(cmd string, role any) error {
			return db.RunCommand(ctx, bson.D{{cmd, user}, {"roles", bson.A{role}}}).Err()
		}
		const grant, revoke = "grantRolesToUser", "revokeRolesFromUser"
		list := bson.D{{"usersInfo", 1}}
		all := bson.D{{"usersInfo", bson.M{"forAllDBs": true}}, {"filter", bson.M{"user": user}}}
		data := bson.D{{"find", "owner_data"}}
		stats := bson.D{{"dbStats", 1}}
		other := client.Database("other")
		require.NoError(t, change(grant, "userAdmin"))
		require.NoError(t, local.RunCommand(ctx, list).Err())
		require.NoError(t, local.RunCommand(ctx, bson.D{{"listCollections", 1}, {"nameOnly", true}, {"authorizedCollections", true}}).Err())
		denied(local.RunCommand(ctx, bson.D{{"listCollections", 1}}).Err())
		denied(observer.RunCommand(ctx, all).Err())
		denied(other.RunCommand(ctx, list).Err())
		denied(local.RunCommand(ctx, data).Err())
		denied(local.RunCommand(ctx, stats).Err())
		create := bson.D{{"createRole", "accountHelper"}, {"roles", bson.A{"read"}}, {"privileges", bson.A{}}}
		require.NoError(t, local.RunCommand(ctx, create).Err())
		defer db.RunCommand(ctx, bson.D{{"dropRole", "accountHelper"}})
		replace := bson.D{{"updateRole", "accountHelper"}, {"roles", bson.A{}}}
		denied(local.RunCommand(ctx, replace).Err())
		var result struct {
			Roles []struct{ Privileges []struct{ Actions []string } }
		}
		require.NoError(t, local.RunCommand(ctx, bson.D{{"rolesInfo", "userAdmin"}, {"showPrivileges", true}}).Decode(&result))
		require.Len(t, result.Roles, 1)
		require.Len(t, result.Roles[0].Privileges, 1)
		require.Contains(t, result.Roles[0].Privileges[0].Actions, "createUser")
		require.NotContains(t, result.Roles[0].Privileges[0].Actions, "find")
		require.NoError(t, change(revoke, "userAdmin"))
		denied(local.RunCommand(ctx, list).Err())
		require.NoError(t, change(grant, "dbOwner"))
		require.NoError(t, local.RunCommand(ctx, list).Err())
		require.NoError(t, local.RunCommand(ctx, stats).Err())
		_, err := local.Collection("owner_data").InsertOne(ctx, bson.M{"v": 1})
		require.NoError(t, err)
		defer db.Collection("owner_data").Drop(ctx)
		require.NoError(t, local.RunCommand(ctx, data).Err())
		denied(other.RunCommand(ctx, data).Err())
		require.NoError(t, change(revoke, "dbOwner"))
		require.Error(t, change(grant, "userAdminAnyDatabase"))
		global := bson.M{"role": "userAdminAnyDatabase", "db": "admin"}
		require.NoError(t, change(grant, global))
		require.NoError(t, local.RunCommand(ctx, replace).Err())
		require.NoError(t, other.RunCommand(ctx, list).Err())
		var accounts struct{ Users []bson.M }
		require.NoError(t, observer.RunCommand(ctx, all).Decode(&accounts))
		require.Len(t, accounts.Users, 1)
		require.Equal(t, db.Name(), accounts.Users[0]["db"])
		denied(local.RunCommand(ctx, data).Err())
		denied(local.RunCommand(ctx, stats).Err())
		require.NoError(t, change(revoke, global))
		denied(observer.RunCommand(ctx, all).Err())
		require.NoError(t, admin.RunCommand(ctx, define(grantCatalog, "viewUser")[:2]).Err())
		require.NoError(t, observer.RunCommand(ctx, all).Err())
		denied(local.RunCommand(ctx, list).Err())
		require.NoError(t, admin.RunCommand(ctx, define(revokeCatalog, "viewUser")[:2]).Err())
	})
	t.Run("DelegateRoles", func(t *testing.T) {
		local := client.Database(db.Name())
		run := func(cmd bson.D) error { return local.RunCommand(ctx, cmd).Err() }
		const role = "delegatedReader"
		const other = "managedReviewer"
		create := bson.D{{"createRole", role}, {"roles", bson.A{}}, {"privileges", bson.A{}}}
		drop := bson.D{{"dropRole", role}}
		denied(run(create))
		editCatalog(grantCatalog, "", "createRole")
		denied(run(bson.D{{"createRole", role}, {"roles", bson.A{"read"}}, {"privileges", bson.A{}}}))
		require.NoError(t, run(create))
		defer db.RunCommand(ctx, drop)
		denied(run(drop))
		privilege := bson.M{"resource": bson.M{"db": db.Name(), "collection": "daily"}, "actions": bson.A{"find"}}
		add := bson.D{{"grantPrivilegesToRole", role}, {"privileges", bson.A{privilege}}}
		parent := bson.D{{"grantRolesToRole", role}, {"roles", bson.A{"read"}}}
		denied(run(add))
		denied(run(parent))
		editCatalog(grantCatalog, "", "grantRole")
		require.NoError(t, run(add))
		require.NoError(t, run(parent))
		denied(observer.RunCommand(ctx, bson.D{{"grantPrivilegesToRole", name}, {"privileges", bson.A{privilege, bson.M{"resource": bson.M{"cluster": true}, "actions": bson.A{"listSessions"}}}}}).Err())
		denied(observer.RunCommand(ctx, bson.D{{"grantRolesToRole", name}, {"roles", bson.A{"read"}}}).Err())
		add[0].Key = "revokePrivilegesFromRole"
		parent[0].Key = "revokeRolesFromRole"
		denied(run(add))
		denied(run(parent))
		editCatalog(grantCatalog, "", "revokeRole")
		require.NoError(t, run(add))
		require.NoError(t, run(parent))
		require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", other}, {"pwd", "test-pass"}, {"roles", bson.A{"read"}}}).Err())
		defer db.RunCommand(ctx, bson.D{{"dropUser", other}})
		replace := bson.D{{"updateRole", role}, {"privileges", bson.A{privilege}}, {"roles", bson.A{"read"}}}
		assign := bson.D{{"updateUser", other}, {"roles", bson.A{role}}}
		denied(run(replace))
		denied(run(assign))
		global := bson.M{"resource": bson.M{"db": "", "collection": ""}, "actions": bson.A{"revokeRole"}}
		change := func(cmd string) {
			require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"privileges", bson.A{global}}}).Err())
		}
		change(grantCatalog)
		require.NoError(t, run(replace))
		require.NoError(t, run(assign))
		denied(run(bson.D{{"updateUser", other}, {"roles", bson.A{ref}}}))
		denied(run(bson.D{{"updateRole", role}, {"authenticationRestrictions", bson.A{}}}))
		editCatalog(revokeCatalog, "", "grantRole")
		denied(run(replace))
		denied(run(assign))
		require.NoError(t, run(bson.D{{"updateUser", other}, {"roles", bson.A{}}}))
		change(revokeCatalog)
		editCatalog(revokeCatalog, "", "createRole", "revokeRole")
		editCatalog(grantCatalog, "", "dropRole")
		require.NoError(t, run(drop))
		require.NoError(t, db.RunCommand(ctx, create).Err())
		require.NoError(t, run(bson.D{{"dropAllRolesFromDatabase", 1}}))
		editCatalog(revokeCatalog, "", "dropRole")
		denied(run(bson.D{{"dropAllRolesFromDatabase", 1}}))
	})
	t.Run("DelegateAccounts", func(t *testing.T) {
		local := client.Database(db.Name())
		run := func(cmd bson.D) error { return local.RunCommand(ctx, cmd).Err() }
		const other = "managed.user"
		grant := func(actions ...any) { editCatalog(grantCatalog, "", actions...) }
		revoke := func(actions ...any) { editCatalog(revokeCatalog, "", actions...) }
		create := bson.D{{"createUser", other}, {"pwd", "test-pass"}, {"roles", bson.A{}}}
		denied(run(create))
		grant("createUser")
		denied(run(append(create, bson.E{Key: "authenticationRestrictions", Value: bson.A{}})))
		withRole := append(bson.D{}, create...)
		withRole[2].Value = bson.A{"read"}
		denied(run(withRole))
		require.NoError(t, run(create))
		defer db.RunCommand(ctx, bson.D{{"dropUser", other}})
		revoke("createUser")
		metadata := bson.D{{"updateUser", user}, {"customData", bson.M{"team": "ops"}}}
		grant("changeOwnCustomData")
		require.NoError(t, run(metadata))
		denied(run(append(metadata, bson.E{Key: "roles", Value: bson.A{}})))
		denied(run(append(metadata, bson.E{Key: "pwd", Value: "test-pass"})))
		metadata[0].Value = other
		denied(run(metadata))
		revoke("changeOwnCustomData")
		grant("changeOwnPassword")
		password := bson.D{{"updateUser", other}, {"pwd", "test-pass"}}
		denied(run(password))
		require.NoError(t, run(bson.D{{"updateUser", user}, {"pwd", "test-pass"}}))
		revoke("changeOwnPassword")
		grant("changePassword", "changeCustomData")
		require.NoError(t, run(metadata))
		require.NoError(t, run(password))
		restrictions := bson.D{{"updateUser", other}, {"authenticationRestrictions", bson.A{}}}
		denied(run(restrictions))
		grant("setAuthenticationRestriction")
		require.NoError(t, run(restrictions))
		revoke("changePassword", "changeCustomData", "setAuthenticationRestriction")
		grant("grantRole")
		assign := bson.D{{"grantRolesToUser", other}, {"roles", bson.A{"read", ref}}}
		denied(run(assign))
		assign[1].Value = bson.A{"read"}
		require.NoError(t, run(assign))
		assign[0].Key = "revokeRolesFromUser"
		denied(run(assign))
		revoke("grantRole")
		grant("revokeRole")
		require.NoError(t, run(assign))
		revoke("revokeRole")
		drop := bson.D{{"dropUser", other}}
		denied(run(drop))
		grant("dropUser")
		require.NoError(t, run(drop))
		revoke("dropUser")
	})
	t.Run("DelegateDropAll", func(t *testing.T) {
		scope := "managed_" + primitive.NewObjectID().Hex()
		owner := db.Client().Database(scope)
		clear := bson.D{{"dropAllUsersFromDatabase", 1}}
		defer owner.RunCommand(ctx, clear)
		require.NoError(t, owner.RunCommand(ctx, bson.D{{"createUser", "temporary"}, {"pwd", "test-pass"}, {"roles", bson.A{}}}).Err())
		local := client.Database(scope)
		denied(local.RunCommand(ctx, clear).Err())
		priv := bson.M{"resource": bson.M{"db": scope, "collection": ""}, "actions": bson.A{"dropUser"}}
		change := func(cmd string) {
			require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"privileges", bson.A{priv}}}).Err())
		}
		change(grantCatalog)
		var res struct{ N int }
		require.NoError(t, local.RunCommand(ctx, clear).Decode(&res))
		require.Equal(t, 1, res.N)
		change(revokeCatalog)
		denied(local.RunCommand(ctx, clear).Err())
	})
	t.Run("InspectAccounts", func(t *testing.T) {
		reader := client.Database(db.Name())
		const other = "local.reviewer"
		require.NoError(t, db.RunCommand(ctx, bson.D{{"createUser", other}, {"pwd", "test-pass"}, {"roles", bson.A{"read"}}}).Err())
		defer db.RunCommand(ctx, bson.D{{"dropUser", other}})
		listUsers := bson.D{{"usersInfo", 1}}
		listRoles := bson.D{{"rolesInfo", 1}, {"showBuiltinRoles", true}}
		editCatalog(grantCatalog, "reports", "viewUser", "viewRole")
		denied(reader.RunCommand(ctx, listUsers).Err())
		denied(reader.RunCommand(ctx, listRoles).Err())
		editCatalog(revokeCatalog, "reports", "viewUser", "viewRole")
		editCatalog(grantCatalog, "", "viewUser")
		denied(reader.RunCommand(ctx, listRoles).Err())
		denied(observer.RunCommand(ctx, listUsers).Err())
		denied(reader.RunCommand(ctx, bson.D{{"usersInfo", bson.M{"forAllDBs": true}}}).Err())
		denied(reader.RunCommand(ctx, bson.D{{"usersInfo", bson.A{other, bson.M{"user": user, "db": "admin"}}}, {"filter", bson.M{"user": other}}}).Err())
		var accounts struct{ Users []bson.M }
		require.NoError(t, reader.RunCommand(ctx, listUsers).Decode(&accounts))
		require.Len(t, accounts.Users, 2)
		for _, account := range accounts.Users {
			require.Equal(t, db.Name(), account["db"])
			require.NotContains(t, account, "credentials")
		}
		require.NoError(t, observer.RunCommand(ctx, bson.D{{"usersInfo", bson.M{"user": other, "db": db.Name()}}, {"showPrivileges", true}}).Decode(&accounts))
		require.Len(t, accounts.Users, 1)
		require.Equal(t, other, accounts.Users[0]["user"])
		require.NotEmpty(t, accounts.Users[0]["inheritedPrivileges"])
		denied(reader.RunCommand(ctx, bson.D{{"updateUser", other}, {"customData", bson.M{}}}).Err())
		editCatalog(revokeCatalog, "", "viewUser")
		editCatalog(grantCatalog, "", "viewRole")
		denied(reader.RunCommand(ctx, listUsers).Err())
		denied(reader.RunCommand(ctx, bson.D{{"usersInfo", other}}).Err())
		require.NoError(t, reader.RunCommand(ctx, bson.D{{"usersInfo", user}}).Err())
		var roles struct{ Roles []bson.M }
		require.NoError(t, reader.RunCommand(ctx, listRoles).Decode(&roles))
		require.NotEmpty(t, roles.Roles)
		denied(observer.RunCommand(ctx, listRoles).Err())
		denied(reader.RunCommand(ctx, bson.D{{"rolesInfo", bson.A{"read", bson.M{"role": "read", "db": "admin"}}}}).Err())
		require.NoError(t, observer.RunCommand(ctx, bson.D{{"rolesInfo", bson.M{"role": "read", "db": db.Name()}}}).Err())
		editCatalog(revokeCatalog, "", "viewRole")
		denied(reader.RunCommand(ctx, listRoles).Err())
	})
	t.Run("ScopedMaintenance", func(t *testing.T) {
		const coll = "maintenance"
		reader := client.Database(db.Name())
		_, err := db.Collection(coll).InsertOne(ctx, bson.M{"v": 1})
		require.NoError(t, err)
		defer db.Collection(coll).Drop(ctx)
		for _, cmd := range []bson.D{
			{{"collMod", coll}, {"validator", bson.M{"v": bson.M{"$gt": 0}}}},
			{{"validate", coll}}, {{"compact", coll}},
		} {
			action := cmd[0].Key
			denied(reader.RunCommand(ctx, cmd).Err())
			editCatalog(grantCatalog, coll, action)
			require.NoError(t, reader.RunCommand(ctx, cmd).Err(), action)
			cmd[0].Value = "other"
			denied(reader.RunCommand(ctx, cmd).Err())
			editCatalog(revokeCatalog, coll, action)
		}
		profile := bson.D{{"profile", -1}}
		editCatalog(grantCatalog, coll, "enableProfiler")
		denied(reader.RunCommand(ctx, profile).Err())
		editCatalog(revokeCatalog, coll, "enableProfiler")
		editCatalog(grantCatalog, "", "enableProfiler")
		require.NoError(t, reader.RunCommand(ctx, profile).Err())
		denied(reader.RunCommand(ctx, bson.D{{"find", "system.profile"}}).Err())
		editCatalog(revokeCatalog, "", "enableProfiler")
		size := bson.D{{"dataSize", db.Name() + "." + coll}}
		denied(observer.RunCommand(ctx, size).Err())
		editCatalog(grantCatalog, coll, "find")
		require.NoError(t, observer.RunCommand(ctx, size).Err())
		denied(observer.RunCommand(ctx, bson.D{{"dataSize", "other." + coll}}).Err())
		editCatalog(revokeCatalog, coll, "find")
	})
	t.Run("ScopedRename", func(t *testing.T) {
		const from, to = "draft", "published"
		for _, coll := range []string{from, to} {
			_, err := db.Collection(coll).InsertOne(ctx, bson.M{"name": coll})
			require.NoError(t, err)
			defer db.Collection(coll).Drop(ctx)
		}
		rename := func(src, dst string, drop bool) error {
			return observer.RunCommand(ctx, bson.D{{"renameCollection", db.Name() + "." + src}, {"to", db.Name() + "." + dst}, {"dropTarget", drop}}).Err()
		}
		editCatalog(grantCatalog, from, "renameCollectionSameDB")
		denied(rename(from, "unused", false))
		editCatalog(revokeCatalog, from, "renameCollectionSameDB")
		editCatalog(grantCatalog, "", "renameCollectionSameDB")
		denied(rename(from, to, true))
		editCatalog(grantCatalog, to, "dropCollection", "find")
		denied(rename(from, to, true))
		editCatalog(grantCatalog, from, "find")
		require.NoError(t, rename(from, to, true))
		require.NoError(t, db.Collection(to).FindOne(ctx, bson.M{"name": from}).Err())
		editCatalog(revokeCatalog, "", "renameCollectionSameDB")
		editCatalog(grantCatalog, from, "insert")
		denied(rename(to, from, false))
		editCatalog(grantCatalog, from, "createIndex")
		require.NoError(t, rename(to, from, false))
		editCatalog(revokeCatalog, from, "find", "insert", "createIndex")
		editCatalog(revokeCatalog, to, "dropCollection", "find")
	})
	t.Run("ScopedDropDatabase", func(t *testing.T) {
		target := "drop_scope_" + primitive.NewObjectID().Hex()
		owner := db.Client().Database(target)
		defer owner.Drop(ctx)
		require.NoError(t, owner.CreateCollection(ctx, "sample"))
		change := func(cmd, coll string) {
			priv := bson.M{"resource": bson.M{"db": target, "collection": coll}, "actions": bson.A{"dropDatabase"}}
			require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"privileges", bson.A{priv}}}).Err())
		}
		change(grantCatalog, "sample")
		denied(client.Database(target).Drop(ctx))
		change(revokeCatalog, "sample")
		change(grantCatalog, "")
		denied(client.Database("ungranted").Drop(ctx))
		require.NoError(t, client.Database(target).Drop(ctx))
		change(revokeCatalog, "")
	})
	t.Run("ScopedAggregationWrites", func(t *testing.T) {
		const src, dst = "role_input", "role_output"
		_, err := db.Collection(src).InsertOne(ctx, bson.M{"_id": 1})
		require.NoError(t, err)
		defer db.Collection(src).Drop(ctx)
		defer db.Collection(dst).Drop(ctx)
		reader := client.Database(db.Name())
		check := func(stage bson.M, allowed bool) {
			t.Helper()
			cmd := bson.D{{"aggregate", src}, {"pipeline", bson.A{stage}}, {"cursor", bson.M{}}}
			for _, c := range []bson.D{{{"explain", cmd}}, cmd} {
				err := reader.RunCommand(ctx, c).Err()
				if allowed {
					require.NoError(t, err)
				} else {
					denied(err)
				}
			}
		}
		out := bson.M{"$out": dst}
		merge := bson.M{"$merge": dst}
		editCatalog(grantCatalog, dst, "insert", "remove")
		check(out, false)
		editCatalog(grantCatalog, src, "find")
		check(out, true)
		check(bson.M{"$out": "other"}, false)
		check(merge, false)
		editCatalog(revokeCatalog, dst, "remove")
		check(out, false)
		editCatalog(grantCatalog, dst, "update")
		check(merge, true)
		editCatalog(revokeCatalog, dst, "insert")
		check(merge, false)
		check(bson.M{"$merge": bson.M{"into": dst, "whenNotMatched": "discard"}}, true)
		editCatalog(revokeCatalog, dst, "update")
		editCatalog(revokeCatalog, src, "find")
	})
	t.Run("ScopedWrites", func(t *testing.T) {
		const coll = "scoped_writes"
		reader := client.Database(db.Name())
		target := reader.Collection(coll)
		owner := db.Collection(coll)
		defer owner.Drop(ctx)
		run := func(cmd bson.D) error { return reader.RunCommand(ctx, cmd).Err() }
		grant := func(actions ...any) { editCatalog(grantCatalog, coll, actions...) }
		revoke := func(actions ...any) { editCatalog(revokeCatalog, coll, actions...) }
		grant("insert")
		_, err := target.InsertOne(ctx, bson.M{"_id": 1, "v": 0})
		require.NoError(t, err)
		denied(target.FindOne(ctx, bson.M{}).Err())
		denied(run(bson.D{{"insert", "other"}, {"documents", bson.A{bson.M{"v": 1}}}}))
		bypass := bson.D{{"insert", coll}, {"documents", bson.A{bson.M{"_id": 2}}}, {"bypassDocumentValidation", true}}
		denied(run(bypass))
		grant("bypassDocumentValidation")
		require.NoError(t, run(bypass))
		revoke("insert", "bypassDocumentValidation")
		grant("update")
		query := bson.M{"_id": 1}
		change := bson.M{"$set": bson.M{"v": 1}}
		upsert := bson.D{{"update", coll}, {"updates", bson.A{bson.M{"q": query, "u": change, "upsert": 1}}}}
		explain := func(cmd bson.D) error { return run(bson.D{{"explain", cmd}}) }
		denied(run(upsert))
		denied(explain(upsert))
		_, err = target.BulkWrite(ctx, []mongo.WriteModel{
			mongo.NewUpdateOneModel().SetFilter(query).SetUpdate(change),
			mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": 3}).SetUpdate(change).SetUpsert(true),
		})
		denied(err)
		require.NoError(t, owner.FindOne(ctx, bson.M{"_id": 1, "v": 0}).Err())
		_, err = target.UpdateOne(ctx, query, change)
		require.NoError(t, err)
		fam := bson.D{{"findAndModify", coll}, {"query", query}, {"update", change}}
		denied(run(fam))
		denied(explain(fam))
		grant("find")
		require.NoError(t, run(fam))
		require.NoError(t, explain(fam))
		fam = append(fam, bson.E{Key: "upsert", Value: true})
		denied(run(fam))
		grant("insert")
		require.NoError(t, run(fam))
		require.NoError(t, run(upsert))
		require.NoError(t, explain(upsert))
		remove := bson.D{{"findandmodify", coll}, {"query", query}, {"remove", true}}
		denied(run(remove))
		revoke("insert", "update", "find")
		grant("remove")
		denied(run(remove))
		_, err = target.DeleteOne(ctx, bson.M{"_id": 2})
		require.NoError(t, err)
		grant("find")
		require.NoError(t, run(remove))
		revoke("find", "remove")
		count, err := owner.CountDocuments(ctx, bson.M{})
		require.NoError(t, err)
		require.Zero(t, count)
	})
	t.Run("ScopedIndexManagement", func(t *testing.T) {
		const coll = "scoped_indexes"
		reader := client.Database(db.Name())
		defer db.Collection(coll).Drop(ctx)
		run := func(cmd bson.D) error { return reader.RunCommand(ctx, cmd).Err() }
		manage := func(action string, cmd bson.D) {
			t.Helper()
			denied(run(cmd))
			editCatalog(grantCatalog, coll, action)
			other := append(bson.D{}, cmd...)
			other[0].Value = "other"
			denied(run(other))
			denied(run(bson.D{{"find", coll}}))
			require.NoError(t, run(cmd), action)
			editCatalog(revokeCatalog, coll, action)
			denied(run(cmd))
		}
		manage("createIndex", bson.D{{"createIndexes", coll}, {"indexes", bson.A{bson.M{"key": bson.M{"v": 1}, "name": "v_1"}}}})
		manage("dropIndex", bson.D{{"dropIndexes", coll}, {"index", "v_1"}})
		def := bson.M{"fields": bson.A{bson.M{"type": "vector", "path": "embedding", "numDimensions": 2, "similarity": "cosine"}}}
		manage("createSearchIndexes", bson.D{{"createSearchIndexes", coll}, {"indexes", bson.A{bson.M{"name": "nearest", "type": "vectorSearch", "definition": def}}}})
		manage("updateSearchIndex", bson.D{{"updateSearchIndex", coll}, {"name", "nearest"}, {"definition", def}})
		for _, action := range []string{"indexStats", "listSearchIndexes", "collStats"} {
			stage := bson.M{"$" + action: bson.M{}}
			cmd := bson.D{{"aggregate", coll}, {"pipeline", bson.A{stage, bson.M{"$limit": 1}}}, {"cursor", bson.M{"batchSize": 0}}}
			denied(run(cmd))
			editCatalog(grantCatalog, coll, action)
			denied(run(bson.D{{"aggregate", coll}, {"pipeline", bson.A{stage, bson.M{"$unionWith": "other"}}}, {"cursor", bson.M{}}}))
			var result struct {
				Cursor struct {
					ID        int64
					NextBatch []bson.M
				}
			}
			require.NoError(t, reader.RunCommand(ctx, cmd).Decode(&result), action)
			require.NotZero(t, result.Cursor.ID)
			more := bson.D{{"getMore", result.Cursor.ID}, {"collection", coll}}
			editCatalog(revokeCatalog, coll, action)
			denied(run(more))
			editCatalog(grantCatalog, coll, action)
			require.NoError(t, reader.RunCommand(ctx, more).Decode(&result))
			require.Len(t, result.Cursor.NextBatch, 1)
			editCatalog(revokeCatalog, coll, action)
		}
		manage("dropSearchIndex", bson.D{{"dropSearchIndex", coll}, {"name", "nearest"}})
		manage("dropCollection", bson.D{{"drop", coll}})
		manage("createCollection", bson.D{{"create", coll}})
	})
	t.Run("ScopedCatalog", func(t *testing.T) {
		reader := client.Database(db.Name())
		for _, coll := range []string{"visible", "private"} {
			_, err := db.Collection(coll).InsertOne(ctx, bson.M{"v": 1})
			require.NoError(t, err)
			defer db.Collection(coll).Drop(ctx)
		}
		edit := editCatalog
		const grant, revoke = grantCatalog, revokeCatalog
		list := bson.D{{"listCollections", 1}, {"nameOnly", true}, {"authorizedCollections", true}}
		databases := func() []bson.M {
			var result struct{ Databases []bson.M }
			require.NoError(t, observer.RunCommand(ctx, bson.D{{"listDatabases", 1}, {"authorizedDatabases", true}, {"nameOnly", true}, {"filter", bson.M{"name": db.Name()}}}).Decode(&result))
			return result.Databases
		}
		require.Empty(t, databases())
		denied(reader.RunCommand(ctx, list).Err())
		edit(grant, "visible", "listIndexes", "collStats")
		require.Len(t, databases(), 1)
		var result struct{ Cursor struct{ FirstBatch []bson.M } }
		require.NoError(t, reader.RunCommand(ctx, list).Decode(&result))
		require.Equal(t, []bson.M{{"name": "visible", "type": "collection"}}, result.Cursor.FirstBatch)
		require.NoError(t, reader.RunCommand(ctx, append(list, bson.E{Key: "filter", Value: bson.M{"name": "private"}})).Decode(&result))
		require.Empty(t, result.Cursor.FirstBatch)
		denied(reader.RunCommand(ctx, list[:2]).Err())
		denied(reader.RunCommand(ctx, bson.D{{"listCollections", 1}, {"authorizedCollections", true}}).Err())
		denied(reader.RunCommand(ctx, bson.D{{"find", "visible"}}).Err())
		for _, cmd := range []string{"listIndexes", "collStats"} {
			require.NoError(t, reader.RunCommand(ctx, bson.D{{cmd, "visible"}}).Err())
			denied(reader.RunCommand(ctx, bson.D{{cmd, "private"}}).Err())
		}
		edit(revoke, "visible", "listIndexes", "collStats")
		require.Empty(t, databases())
		edit(grant, "visible", "listCollections", "dbStats")
		denied(reader.RunCommand(ctx, list[:1]).Err())
		denied(reader.RunCommand(ctx, bson.D{{"dbStats", 1}}).Err())
		edit(revoke, "visible", "listCollections", "dbStats")
		edit(grant, "", "listCollections", "dbStats")
		require.NoError(t, reader.RunCommand(ctx, list[:1]).Err())
		require.NoError(t, reader.RunCommand(ctx, bson.D{{"dbStats", 1}}).Err())
		denied(reader.RunCommand(ctx, bson.D{{"listIndexes", "visible"}}).Err())
		edit(revoke, "", "listCollections", "dbStats")
		denied(reader.RunCommand(ctx, list).Err())
	})
	t.Run("ScopedFind", func(t *testing.T) {
		primary, foreign := "daily", "products"
		_, err := db.Collection(primary).InsertMany(ctx, []any{bson.M{"v": 1}, bson.M{"v": 2}})
		require.NoError(t, err)
		defer db.Collection(primary).Drop(ctx)
		reader := client.Database(db.Name())
		edit := func(cmd, coll string) {
			privilege := bson.M{"resource": bson.M{"db": db.Name(), "collection": coll}, "actions": bson.A{"find"}}
			require.NoError(t, admin.RunCommand(ctx, bson.D{{cmd, name}, {"privileges", bson.A{privilege}}}).Err())
		}
		edit("grantPrivilegesToRole", primary)
		defer edit("revokePrivilegesFromRole", primary)
		for _, cmd := range []bson.D{{{"find", primary}}, {{"count", primary}}, {{"distinct", primary}, {"key", "v"}}, {{"explain", bson.D{{"find", primary}}}}} {
			require.NoError(t, reader.RunCommand(ctx, cmd).Err())
		}
		denied(reader.RunCommand(ctx, bson.D{{"find", foreign}}).Err())
		denied(reader.RunCommand(ctx, bson.D{{"delete", primary}, {"deletes", bson.A{bson.M{"q": bson.M{}, "limit": 1}}}}).Err())
		aggregate := func(stage bson.M) bson.D {
			return bson.D{{"aggregate", primary}, {"pipeline", bson.A{stage}}, {"cursor", bson.M{"batchSize": 0}}}
		}
		denied(reader.RunCommand(ctx, aggregate(bson.M{"$indexStats": bson.M{}})).Err())
		nested := aggregate(bson.M{"$facet": bson.M{"branch": bson.A{bson.M{"$unionWith": foreign}}}})
		denied(reader.RunCommand(ctx, nested).Err())
		denied(reader.RunCommand(ctx, bson.D{{"explain", nested}}).Err())
		edit("grantPrivilegesToRole", foreign)
		var result struct{ Cursor struct{ ID int64 } }
		require.NoError(t, reader.RunCommand(ctx, nested).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		more := bson.D{{"getMore", result.Cursor.ID}, {"collection", primary}}
		edit("revokePrivilegesFromRole", foreign)
		denied(reader.RunCommand(ctx, more).Err())
		edit("grantPrivilegesToRole", foreign)
		defer edit("revokePrivilegesFromRole", foreign)
		require.NoError(t, reader.RunCommand(ctx, more).Err())
		require.NoError(t, reader.RunCommand(ctx, bson.D{{"find", primary}, {"batchSize", 1}}).Decode(&result))
		require.NotZero(t, result.Cursor.ID)
		more[0].Value = result.Cursor.ID
		edit("revokePrivilegesFromRole", primary)
		denied(reader.RunCommand(ctx, more).Err())
		edit("grantPrivilegesToRole", primary)
		require.NoError(t, reader.RunCommand(ctx, more).Err())
	})
	t.Run("DropDatabaseRoles", func(t *testing.T) {
		target := "role_scope_" + primitive.NewObjectID().Hex()
		grant := bson.M{"role": "read", "db": target}
		require.NoError(t, db.RunCommand(ctx, bson.D{{"grantRolesToUser", user}, {"roles", bson.A{grant}}}).Err())
		query := func() error {
			return client.Database(target).RunCommand(ctx, bson.D{{"find", "reports"}, {"filter", bson.M{}}}).Err()
		}
		require.NoError(t, query())
		command := bson.D{{"dropAllRolesFromDatabase", 1}}
		denied(client.Database(target).RunCommand(ctx, command).Err())
		require.NoError(t, query())
		for range 2 {
			var response bson.M
			require.NoError(t, db.Client().Database(target).RunCommand(ctx, command).Decode(&response))
			require.Equal(t, int32(0), response["n"])
			denied(query())
			require.NoError(t, current())
		}
		// The built-in definition remains available for new assignments.
		require.NoError(t, db.RunCommand(ctx, bson.D{{"grantRolesToUser", user}, {"roles", bson.A{grant}}}).Err())
		require.NoError(t, query())
		require.NoError(t, db.RunCommand(ctx, bson.D{{"revokeRolesFromUser", user}, {"roles", bson.A{grant}}}).Err())
	})
	t.Run("ScopedDefinitions", func(t *testing.T) {
		target := "role_scope_" + primitive.NewObjectID().Hex()
		other := db.Client().Database(target)
		localRef := bson.M{"role": name, "db": db.Name()}
		otherRef := bson.M{"role": name, "db": target}
		localCreate := bson.D{{"createRole", name}, {"roles", bson.A{"read"}}, {"privileges", bson.A{}}}
		require.NoError(t, db.RunCommand(ctx, localCreate).Err())
		defer func() { require.NoError(t, db.RunCommand(ctx, drop).Err()) }()
		require.NoError(t, other.RunCommand(ctx, localCreate).Err())
		require.NoError(t, other.RunCommand(ctx, bson.D{{"createRole", "nested"}, {"roles", bson.A{name}}, {"privileges", bson.A{}}}).Err())
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"grantRolesToRole", name}, {"roles", bson.A{localRef, bson.M{"role": "nested", "db": target}}}}).Err())
		query := func(scope string) error {
			return client.Database(scope).RunCommand(ctx, bson.D{{"find", "reports"}, {"filter", bson.M{}}}).Err()
		}
		require.NoError(t, query(target))
		require.NoError(t, query(db.Name()))
		denied(client.Database(db.Name()).RunCommand(ctx, drop).Err())
		for _, cmd := range []bson.D{
			{{"grantRolesToRole", name}, {"roles", bson.A{otherRef}}},
			{{"updateRole", name}, {"roles", bson.A{ref}}},
			{{"grantPrivilegesToRole", name}, {"privileges", create[1].Value}},
			{{"updateRole", name}, {"roles", bson.A{name}}},
		} {
			var ce mongo.CommandError
			require.ErrorAs(t, db.RunCommand(ctx, cmd).Err(), &ce)
			require.EqualValues(t, 49, ce.Code)
		}
		var details struct{ Roles []bson.M }
		require.NoError(t, db.RunCommand(ctx, bson.D{{"rolesInfo", 1}}).Decode(&details))
		require.Len(t, details.Roles, 1)
		require.Equal(t, db.Name()+"."+name, details.Roles[0]["_id"])
		require.Equal(t, bson.A{bson.M{"role": "read", "db": db.Name()}}, details.Roles[0]["roles"])
		restrict := bson.A{bson.M{"clientSource": bson.A{"192.0.2.1"}}}
		require.NoError(t, other.RunCommand(ctx, bson.D{{"updateRole", name}, {"authenticationRestrictions", restrict}}).Err())
		login := func() error {
			c, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
			require.NoError(t, err)
			defer c.Disconnect(ctx)
			return c.Ping(ctx, nil)
		}
		require.ErrorContains(t, login(), "AuthenticationFailed")
		var response bson.M
		require.NoError(t, other.RunCommand(ctx, bson.D{{"dropAllRolesFromDatabase", 1}}).Decode(&response))
		require.Equal(t, int32(2), response["n"])
		require.NoError(t, login())
		denied(query(target))
		require.NoError(t, query(db.Name()))
		require.NoError(t, current())
		require.NoError(t, db.RunCommand(ctx, drop).Err())
		require.NoError(t, db.RunCommand(ctx, localCreate).Err())
		denied(query(db.Name()))
		require.NoError(t, current())
	})
	t.Run("LocalName", func(t *testing.T) {
		const alias = "clusterMonitor"
		require.NoError(t, db.RunCommand(ctx, bson.D{{"createRole", alias}, {"roles", bson.A{"read"}}, {"privileges", bson.A{}}}).Err())
		defer func() { require.NoError(t, db.RunCommand(ctx, bson.D{{"dropRole", alias}}).Err()) }()
		query := func() error {
			return client.Database(db.Name()).RunCommand(ctx, bson.D{{"find", "reports"}, {"filter", bson.M{}}}).Err()
		}
		denied(query())
		require.NoError(t, db.RunCommand(ctx, bson.D{{"grantRolesToUser", user}, {"roles", bson.A{alias}}}).Err())
		require.NoError(t, query())
		denied(sessions())
		denied(observer.RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateRole", alias}, {"roles", bson.A{}}}).Err())
		denied(query())
	})
	t.Run("DatabaseParents", func(t *testing.T) {
		const parent = "reportingAccess"
		target := "role_scope_" + primitive.NewObjectID().Hex()
		read := bson.M{"role": "read", "db": db.Name()}
		other := bson.M{"role": "read", "db": target}
		write := bson.M{"role": "readWrite", "db": db.Name()}
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"createRole", parent}, {"roles", bson.A{read, other, read}}, {"privileges", bson.A{}}}).Err())
		defer func() { require.NoError(t, admin.RunCommand(ctx, bson.D{{"dropRole", parent}}).Err()) }()
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"grantRolesToRole", name}, {"roles", bson.A{parent}}}).Err())
		query := func(scope string) error {
			return client.Database(scope).RunCommand(ctx, bson.D{{"find", s.Collection.Name()}, {"filter", bson.M{}}}).Err()
		}
		insert := func() error {
			_, err := client.Database(db.Name()).Collection(s.Collection.Name()).InsertOne(ctx, bson.M{"x": 1})
			return err
		}
		require.NoError(t, query(db.Name()))
		require.NoError(t, query(target))
		denied(insert())
		denied(query(target + "_other"))
		var details struct{ Roles []bson.M }
		require.NoError(t, observer.RunCommand(ctx, bson.D{{"rolesInfo", name}, {"showPrivileges", true}}).Decode(&details))
		require.Len(t, details.Roles, 1)
		require.ElementsMatch(t, bson.A{read, other, bson.M{"role": parent, "db": "admin"}}, details.Roles[0]["inheritedRoles"])
		require.Len(t, details.Roles[0]["inheritedPrivileges"], 5)
		require.NoError(t, db.Client().Database(target).RunCommand(ctx, bson.D{{"dropAllRolesFromDatabase", 1}}).Err())
		denied(query(target))
		require.NoError(t, query(db.Name()))
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"grantRolesToRole", parent}, {"roles", bson.A{write}}}).Err())
		require.NoError(t, insert())
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"revokeRolesFromRole", parent}, {"roles", bson.A{write}}}).Err())
		denied(insert())
		require.NoError(t, query(db.Name()))
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"updateRole", parent}, {"roles", bson.A{other}}}).Err())
		denied(query(db.Name()))
		require.NoError(t, query(target))
		require.NoError(t, current())
	})
	t.Run("AddressRestrictions", func(t *testing.T) {
		const parent = "limitedNetwork"
		blocked := bson.A{bson.M{"clientSource": bson.A{"192.0.2.1"}}}
		allowed := bson.A{bson.M{"clientSource": bson.A{"192.0.2.1"}}, bson.M{"serverAddress": bson.A{"0.0.0.0/0", "::/0"}}}
		login := func(ok bool) {
			t.Helper()
			c, err := mongo.Connect(ctx, options.Client().ApplyURI(s.MongoDBURI).SetAuth(options.Credential{AuthSource: db.Name(), Username: user, Password: "test-pass", AuthMechanism: "SCRAM-SHA-256"}))
			require.NoError(t, err)
			defer c.Disconnect(ctx)
			err = c.Ping(ctx, nil)
			if ok {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, "AuthenticationFailed")
			}
		}
		set := func(target string, rules bson.A) error {
			return admin.RunCommand(ctx, bson.D{{"updateRole", target}, {"authenticationRestrictions", rules}}).Err()
		}
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"createRole", parent}, {"roles", bson.A{}}, {"privileges", bson.A{}}, {"authenticationRestrictions", blocked}}).Err())
		defer func() { require.NoError(t, admin.RunCommand(ctx, bson.D{{"dropRole", parent}}).Err()) }()
		require.NoError(t, set(name, allowed))
		login(true)
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"grantRolesToRole", name}, {"roles", bson.A{parent}}}).Err())
		login(false)
		require.NoError(t, current())
		var details struct{ Roles []bson.M }
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"rolesInfo", name}, {"showAuthenticationRestrictions", true}}).Decode(&details))
		require.Len(t, details.Roles, 1)
		require.Equal(t, bson.A{allowed}, details.Roles[0]["authenticationRestrictions"])
		normalized := bson.A{bson.M{"clientSource": bson.A{"192.0.2.1/32"}}}
		require.Equal(t, bson.A{allowed, normalized}, details.Roles[0]["inheritedAuthenticationRestrictions"])
		var accounts struct{ Users []bson.M }
		require.NoError(t, db.RunCommand(ctx, bson.D{{"usersInfo", user}, {"showAuthenticationRestrictions", true}}).Decode(&accounts))
		require.Len(t, accounts.Users, 1)
		require.ElementsMatch(t, bson.A{bson.A{normalized[0], allowed[1]}, normalized}, accounts.Users[0]["inheritedAuthenticationRestrictions"])
		require.Error(t, set(parent, bson.A{bson.M{"clientSource": bson.A{"bad-address"}}}))
		login(false)
		require.NoError(t, set(parent, allowed))
		login(true)
		require.NoError(t, set(name, blocked))
		login(false)
		require.NoError(t, set(name, bson.A{}))
		login(true)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"authenticationRestrictions", blocked}}).Err())
		login(false)
		require.NoError(t, db.RunCommand(ctx, bson.D{{"updateUser", user}, {"authenticationRestrictions", bson.A{}}}).Err())
		login(true)
	})
	t.Run("Inheritance", func(t *testing.T) {
		const parent = "sessionObserver"
		const child = "combinedObserver"
		parentCmd := define("createRole", "listSessions")
		parentCmd[0].Value = parent
		require.NoError(t, admin.RunCommand(ctx, parentCmd).Err())
		dropParent := bson.D{{"dropRole", parent}}
		defer func() { require.NoError(t, admin.RunCommand(ctx, dropParent).Err()) }()
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"createRole", child}, {"roles", bson.A{parent}}, {"privileges", bson.A{}}}).Err())
		defer func() { require.NoError(t, admin.RunCommand(ctx, bson.D{{"dropRole", child}}).Err()) }()
		change := func(cmd, target string, parents ...any) bson.D {
			return bson.D{{cmd, target}, {"roles", bson.A(parents)}}
		}
		const add = "grantRolesToRole"
		const remove = "revokeRolesFromRole"
		link := change(add, name, bson.M{"role": child, "db": "admin"})
		denied(observer.RunCommand(ctx, link).Err())
		denied(observer.RunCommand(ctx, change(remove, name, child)).Err())
		require.NoError(t, admin.RunCommand(ctx, link).Err())
		require.NoError(t, admin.RunCommand(ctx, link).Err())
		require.NoError(t, current())
		require.NoError(t, sessions())
		for _, tc := range []struct {
			q    bson.D
			code int32
		}{
			{change(add, parent, name), 49},
			{change("updateRole", parent, name), 49},
			{change(add, name, name), 49},
			{change(add, name, "clusterMonitor", "missingRole"), 31},
		} {
			var ce mongo.CommandError
			require.ErrorAs(t, admin.RunCommand(ctx, tc.q).Err(), &ce)
			require.Equal(t, tc.code, ce.Code)
		}
		denied(observer.RunCommand(ctx, bson.D{{"serverStatus", 1}}).Err())
		require.Error(t, admin.RunCommand(ctx, change(add, name, bson.M{"db": db.Name(), "role": "clusterMonitor"})).Err())
		require.NoError(t, admin.RunCommand(ctx, change(add, name, parent)).Err())
		var details struct{ Roles []bson.M }
		require.NoError(t, observer.RunCommand(ctx, bson.D{{"rolesInfo", name}, {"showPrivileges", true}}).Decode(&details))
		require.Len(t, details.Roles, 1)
		role := details.Roles[0]
		require.Equal(t, create[1].Value, role["privileges"])
		require.Equal(t, define("createRole", "inprog", "listSessions")[1].Value, role["inheritedPrivileges"])
		require.ElementsMatch(t, bson.A{bson.M{"db": "admin", "role": parent}, bson.M{"db": "admin", "role": child}}, role["inheritedRoles"])
		var effective struct{ Users []bson.M }
		require.NoError(t, client.Database(db.Name()).RunCommand(ctx, bson.D{{"usersInfo", user}, {"showPrivileges", true}}).Decode(&effective))
		require.Len(t, effective.Users, 1)
		require.Equal(t, bson.A{ref}, effective.Users[0]["roles"])
		require.ElementsMatch(t, bson.A{ref, bson.M{"role": parent, "db": "admin"}, bson.M{"role": child, "db": "admin"}}, effective.Users[0]["inheritedRoles"])
		require.Equal(t, role["inheritedPrivileges"], effective.Users[0]["inheritedPrivileges"])
		require.NoError(t, admin.RunCommand(ctx, define("updateRole")[:2]).Err())
		denied(current())
		require.NoError(t, sessions())
		require.NoError(t, admin.RunCommand(ctx, define("grantPrivilegesToRole", "inprog")[:2]).Err())
		require.NoError(t, current())
		require.NoError(t, sessions())
		require.NoError(t, admin.RunCommand(ctx, change(remove, name, parent)).Err())
		require.NoError(t, sessions())
		require.NoError(t, admin.RunCommand(ctx, dropParent).Err())
		require.NoError(t, admin.RunCommand(ctx, parentCmd).Err())
		denied(sessions())
		require.NoError(t, current())
		require.NoError(t, admin.RunCommand(ctx, change("updateRole", child, "clusterMonitor")).Err())
		require.NoError(t, sessions())
		require.NoError(t, admin.RunCommand(ctx, change(remove, name, child)).Err())
		denied(sessions())
		require.NoError(t, current())
	})
	require.NoError(t, admin.RunCommand(ctx, define("updateRole", "listSessions")).Err())
	denied(current())
	require.NoError(t, sessions())
	require.NoError(t, admin.RunCommand(ctx, define("updateRole")).Err())
	denied(sessions())
	denied(observer.Collection("other").FindOne(ctx, bson.M{}).Err())
	require.NoError(t, admin.RunCommand(ctx, drop).Err())
	require.NoError(t, admin.RunCommand(ctx, create).Err())
	denied(current())
	change := func(cmd string) error { return db.RunCommand(ctx, bson.D{{cmd, user}, {"roles", bson.A{ref}}}).Err() }
	require.NoError(t, change("grantRolesToUser"))
	require.NoError(t, current())
	require.NoError(t, change("revokeRolesFromUser"))
	denied(current())
}
