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
	"database/sql"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/readconcern"

	"github.com/FerretDB/FerretDB/integration/setup"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

// TestSessionsTransactions checks wire session commands, missing transactions,
// and acceptance of retryable-write session fields.
func TestSessionsTransactions(t *testing.T) {
	t.Parallel()

	ctx, collection := setup.Setup(t)
	db := collection.Database()

	// a well-formed 16-byte UUID value for lsid.id
	lsidUUID := primitive.Binary{
		Subtype: 4, // UUID
		Data:    []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10},
	}
	lsid := bson.D{{"id", lsidUUID}}

	// RunCommand supplies its own lsid. The explicit ID is only used as
	// an argument to session-management commands.

	t.Run("StartSession", func(t *testing.T) {
		t.Parallel()

		var res struct {
			ID struct {
				ID primitive.Binary `bson:"id"`
			} `bson:"id"`
			TimeoutMinutes int32   `bson:"timeoutMinutes"`
			OK             float64 `bson:"ok"`
		}

		err := db.RunCommand(ctx, bson.D{{"startSession", 1}}).Decode(&res)
		require.NoError(t, err)
		assert.Equal(t, float64(1), res.OK)
		assert.NotEmpty(t, res.ID.ID.Data, "startSession must return a session id binary")
		assert.Equal(t, byte(4), res.ID.ID.Subtype, "session id must be a UUID binary")
	})

	t.Run("CommitTransaction", func(t *testing.T) {
		t.Parallel()

		err := db.Client().Database("admin").RunCommand(ctx, bson.D{
			{"commitTransaction", 1},
			{"txnNumber", int64(1)},
			{"autocommit", false},
		}).Err()
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 251, commandErr.Code)
	})

	t.Run("AbortTransaction", func(t *testing.T) {
		t.Parallel()

		err := db.Client().Database("admin").RunCommand(ctx, bson.D{
			{"abortTransaction", 1},
			{"txnNumber", int64(1)},
			{"autocommit", false},
		}).Err()
		var commandErr mongo.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.EqualValues(t, 251, commandErr.Code)
	})

	t.Run("EndSessions", func(t *testing.T) {
		t.Parallel()

		var res bson.D
		err := db.RunCommand(ctx, bson.D{
			{"endSessions", bson.A{lsid}},
		}).Decode(&res)
		require.NoError(t, err)

		m := res.Map()
		assert.Equal(t, float64(1), m["ok"])
	})

	t.Run("RefreshSessions", func(t *testing.T) {
		t.Parallel()

		var res bson.D
		err := db.RunCommand(ctx, bson.D{
			{"refreshSessions", bson.A{lsid}},
		}).Decode(&res)
		require.NoError(t, err)

		m := res.Map()
		assert.Equal(t, float64(1), m["ok"])
	})

	t.Run("RetryableWriteInsert", func(t *testing.T) {
		t.Parallel()

		// An `insert` carrying `lsid` and `txnNumber` (as a retryable write does)
		// must be accepted and must actually insert the document.
		var res struct {
			N  int32   `bson:"n"`
			OK float64 `bson:"ok"`
		}

		err := db.RunCommand(ctx, bson.D{
			{"insert", collection.Name()},
			{"documents", bson.A{bson.D{{"_id", "retryable1"}, {"v", int32(1)}}}},
			{"txnNumber", int64(2)},
		}).Decode(&res)
		require.NoError(t, err)
		assert.Equal(t, float64(1), res.OK)
		assert.Equal(t, int32(1), res.N)

		var found bson.D
		err = collection.FindOne(ctx, bson.D{{"_id", "retryable1"}}).Decode(&found)
		require.NoError(t, err)
		AssertEqualDocuments(t, bson.D{{"_id", "retryable1"}, {"v", int32(1)}}, found)
	})

	t.Run("PlainSession", func(t *testing.T) {
		t.Parallel()

		// A plain logical session (NOT a transaction): the driver attaches lsid to
		// the operations. This exercises lsid on real InsertOne/FindOne ops.
		sess, err := collection.Database().Client().StartSession()
		require.NoError(t, err)
		defer sess.EndSession(ctx)

		err = mongo.WithSession(ctx, sess, func(sc mongo.SessionContext) error {
			if _, e := collection.InsertOne(sc, bson.D{{"_id", "sessdoc"}, {"v", int32(2)}}); e != nil {
				return e
			}

			return collection.FindOne(sc, bson.D{{"_id", "sessdoc"}}).Err()
		})
		require.NoError(t, err)
	})

	t.Run("UnknownCommandStillErrors", func(t *testing.T) {
		t.Parallel()

		// Negative: an unrelated unknown command must still error, proving command
		// dispatch/parsing was not loosened.
		err := db.RunCommand(ctx, bson.D{{"totallyBogusCommand", 1}}).Err()
		require.Error(t, err)

		var cmdErr mongo.CommandError
		require.ErrorAs(t, err, &cmdErr)
		assert.Equal(t, int32(59), cmdErr.Code, "unknown command should return CommandNotFound (59)")
	})
}

func TestMultiDocumentTransaction(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires SQLite or native PostgreSQL")
	}

	ctx, first := setup.Setup(t)
	db := first.Database()
	second := db.Collection(first.Name() + "_second")
	t.Cleanup(func() { _ = second.Drop(ctx) })
	require.NoError(t, db.CreateCollection(ctx, first.Name()))
	require.NoError(t, db.CreateCollection(ctx, second.Name()))

	stream, err := first.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetMaxAwaitTime(25*time.Millisecond))
	require.NoError(t, err)
	defer stream.Close(ctx)

	session, err := db.Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	doc := bson.D{{"_id", "transaction"}}

	require.NoError(t, session.StartTransaction())
	_, err = first.InsertOne(txCtx, doc)
	require.NoError(t, err)
	_, err = second.InsertOne(txCtx, doc)
	require.NoError(t, err)
	require.NoError(t, first.FindOne(txCtx, doc).Err())
	require.ErrorIs(t, first.FindOne(ctx, doc).Err(), mongo.ErrNoDocuments)
	require.False(t, stream.TryNext(ctx), "uncommitted insert appeared in the change stream")
	require.NoError(t, stream.Err())
	require.NoError(t, session.CommitTransaction(ctx))
	require.NoError(t, session.CommitTransaction(ctx))
	require.NoError(t, first.FindOne(ctx, doc).Err())
	require.NoError(t, second.FindOne(ctx, doc).Err())

	eventCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	require.True(t, stream.Next(eventCtx), "%v", stream.Err())
	require.Equal(t, "insert", stream.Current.Lookup("operationType").StringValue())
	require.Equal(t, "transaction", stream.Current.Lookup("documentKey").Document().Lookup("_id").StringValue())

	require.NoError(t, session.StartTransaction())
	_, err = first.DeleteOne(txCtx, doc)
	require.NoError(t, err)
	require.ErrorIs(t, first.FindOne(txCtx, doc).Err(), mongo.ErrNoDocuments)
	require.NoError(t, session.AbortTransaction(ctx))
	require.NoError(t, first.FindOne(ctx, doc).Err())

	require.False(t, stream.TryNext(ctx), "aborted delete appeared in the change stream")
	require.NoError(t, stream.Err())

	failed := bson.D{{"_id", "doomed"}}
	require.NoError(t, session.StartTransaction())
	_, err = second.InsertOne(txCtx, failed)
	require.NoError(t, err)
	_, err = first.InsertOne(txCtx, doc)
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	require.ErrorIs(t, second.FindOne(ctx, failed).Err(), mongo.ErrNoDocuments)
	var commandErr mongo.CommandError
	require.ErrorAs(t, session.CommitTransaction(ctx), &commandErr)
	require.EqualValues(t, 251, commandErr.Code)
	require.True(t, commandErr.HasErrorLabel("TransientTransactionError"))

	missing := db.Collection(first.Name() + "_missing")
	require.NoError(t, session.StartTransaction())
	_, err = missing.InsertOne(txCtx, doc)
	require.NoError(t, err)
	require.NoError(t, session.AbortTransaction(ctx))
	names, err := db.ListCollectionNames(ctx, bson.D{{"name", missing.Name()}})
	require.NoError(t, err)
	require.Empty(t, names)

}

func TestTransactionCursor(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires SQLite or native PostgreSQL")
	}

	ctx, collection := setup.Setup(t)
	db := collection.Database()
	require.NoError(t, db.CreateCollection(ctx, collection.Name()))

	session, err := db.Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	require.NoError(t, session.StartTransaction())
	_, err = collection.InsertMany(txCtx, []any{bson.D{{"_id", "a"}}, bson.D{{"_id", "b"}}, bson.D{{"_id", "c"}}})
	require.NoError(t, err)

	find := options.Find().SetSort(bson.D{{"_id", 1}}).SetBatchSize(1)
	cursor, err := collection.Find(txCtx, bson.D{}, find)
	require.NoError(t, err)
	require.NotZero(t, cursor.ID())
	getMore := func(id int64) bson.D {
		return bson.D{{"getMore", id}, {"collection", collection.Name()}, {"batchSize", int32(1)}}
	}

	// An unrelated session cannot read the uncommitted results even with the cursor ID.
	var commandErr mongo.CommandError
	err = db.RunCommand(ctx, getMore(cursor.ID())).Err()
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 50738, commandErr.Code)
	_, err = collection.UpdateOne(txCtx, bson.D{{"_id", "c"}}, bson.D{{"$set", bson.D{{"updated", true}}}})
	require.NoError(t, err)
	require.NoError(t, collection.FindOne(txCtx, bson.D{{"_id", "c"}, {"updated", true}}).Err())
	for _, id := range []string{"a", "b", "c"} {
		require.True(t, cursor.Next(txCtx), "%v", cursor.Err())
		require.Equal(t, id, cursor.Current.Lookup("_id").StringValue())
	}
	require.False(t, cursor.Next(txCtx))
	require.NoError(t, cursor.Err())
	require.NoError(t, cursor.Close(txCtx))

	// Closing an active cursor in the transaction must not abort it.
	closed, err := collection.Find(txCtx, bson.D{}, find)
	require.NoError(t, err)
	closedID := closed.ID()
	require.NotZero(t, closedID)
	require.NoError(t, closed.Close(txCtx))
	require.NoError(t, collection.FindOne(txCtx, bson.D{{"_id", "a"}}).Err())

	// Commit while another cursor is still open, then confirm the server removes both.
	pending, err := collection.Find(txCtx, bson.D{}, find)
	require.NoError(t, err)
	pendingID := pending.ID()
	require.NotZero(t, pendingID)
	require.NoError(t, session.CommitTransaction(ctx))
	requireClosed := func(id int64) {
		t.Helper()
		require.Eventually(t, func() bool {
			var e mongo.CommandError
			return errors.As(db.RunCommand(txCtx, getMore(id)).Err(), &e) && e.Code == 43
		}, time.Second, 10*time.Millisecond)
	}
	requireClosed(pendingID)
	requireClosed(closedID)
	require.NoError(t, pending.Close(ctx))

	require.NoError(t, session.StartTransaction())
	aborted, err := collection.Find(txCtx, bson.D{}, find)
	require.NoError(t, err)
	id := aborted.ID()
	require.NotZero(t, id)
	require.NoError(t, session.AbortTransaction(ctx))
	requireClosed(id)
	require.NoError(t, aborted.Close(ctx))

	// A cursor created before StartTransaction cannot be continued in it.
	outside, err := collection.Find(txCtx, bson.D{}, find)
	require.NoError(t, err)
	defer outside.Close(txCtx)
	require.NoError(t, session.StartTransaction())
	require.NoError(t, collection.FindOne(txCtx, bson.D{{"_id", "a"}}).Err())
	err = db.RunCommand(txCtx, getMore(outside.ID())).Err()
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 50739, commandErr.Code)
}

func TestTransactionAggregate(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires a transaction-capable backend")
	}

	ctx, collection := setup.Setup(t)
	if setup.IsMongoDB(t) {
		var hello struct {
			SetName string `bson:"setName"`
		}
		require.NoError(t, collection.Database().RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
		if hello.SetName == "" {
			t.Skip("requires a MongoDB replica set")
		}
	}
	db := collection.Database()
	foreign := db.Collection(collection.Name() + "_foreign")
	t.Cleanup(func() { _ = foreign.Drop(ctx) })
	require.NoError(t, db.CreateCollection(ctx, collection.Name()))
	require.NoError(t, db.CreateCollection(ctx, foreign.Name()))

	session, err := db.Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	require.NoError(t, session.StartTransaction())

	count, err := collection.CountDocuments(txCtx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)

	docs := []any{bson.D{{"_id", "a"}}, bson.D{{"_id", "b"}}}
	_, err = collection.InsertMany(txCtx, docs)
	require.NoError(t, err)
	_, err = foreign.InsertMany(txCtx, docs)
	require.NoError(t, err)

	pipeline := mongo.Pipeline{
		{{"$sort", bson.D{{"_id", 1}}}},
		{{"$lookup", bson.D{{"from", foreign.Name()}, {"localField", "_id"}, {"foreignField", "_id"}, {"as", "joined"}}}},
	}
	cursor, err := collection.Aggregate(txCtx, pipeline, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	defer cursor.Close(txCtx)
	require.NotZero(t, cursor.ID())
	for _, id := range []string{"a", "b"} {
		require.True(t, cursor.Next(txCtx), "%v", cursor.Err())
		require.Equal(t, id, cursor.Current.Lookup("_id").StringValue())
		joined, err := cursor.Current.Lookup("joined").Array().Values()
		require.NoError(t, err)
		require.Len(t, joined, 1)
		require.Equal(t, id, joined[0].Document().Lookup("_id").StringValue())
	}
	require.False(t, cursor.Next(txCtx))
	require.NoError(t, cursor.Err())
	count, err = foreign.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)

	// A collectionless pipeline also uses the transaction cursor machinery.
	docsOnly, err := db.Aggregate(txCtx, mongo.Pipeline{{{"$documents", docs}}}, options.Aggregate().SetBatchSize(1))
	require.NoError(t, err)
	var rows []bson.D
	require.NoError(t, docsOnly.All(txCtx, &rows))
	require.Len(t, rows, 2)

	// A restricted stage inside a real subpipeline aborts the transaction.
	_, err = collection.Aggregate(txCtx, mongo.Pipeline{
		{{"$lookup", bson.D{{"from", foreign.Name()}, {"as", "joined"}, {"pipeline", mongo.Pipeline{
			{{"$unionWith", collection.Name()}},
		}}}}},
	})
	var commandErr mongo.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.EqualValues(t, 263, commandErr.Code)
	require.Contains(t, commandErr.Message, "$unionWith")

	count, err = collection.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)
	count, err = foreign.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestTransactionVectorSearch(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) || os.Getenv("TEST_POSTGRESQL_VECTOR") == "" {
		t.Skip("requires PostgreSQL with pgvector")
	}
	ctx, collection := setup.Setup(t)
	_, err := collection.InsertMany(ctx, []any{
		bson.M{"_id": "committed", "embedding": bson.A{1, 0}, "tenant": "mine"},
		bson.M{"_id": "float64-only", "embedding": bson.A{1e100, 0}, "tenant": "mine"},
	})
	require.NoError(t, err)
	require.NoError(t, collection.Database().RunCommand(ctx, bson.D{
		{"createSearchIndexes", collection.Name()},
		{"indexes", bson.A{bson.M{
			"name": "ann", "type": "vectorSearch",
			"definition": bson.M{"fields": bson.A{
				bson.M{"type": "vector", "path": "embedding", "numDimensions": 2, "similarity": "dotProduct", "indexingMethod": "hnsw"},
				bson.M{"type": "filter", "path": "tenant"},
			}},
		}}},
	}).Err())

	session, err := collection.Database().Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	require.NoError(t, session.StartTransaction())
	_, err = collection.InsertMany(txCtx, []any{
		bson.M{"_id": "second", "embedding": bson.A{3, 0}, "tenant": "mine"},
		bson.M{"_id": "nearest", "embedding": bson.A{4, 0}, "tenant": "other"},
	})
	require.NoError(t, err)

	find := func(queryCtx context.Context, tenant bool, want string) {
		t.Helper()
		spec := bson.M{"index": "ann", "path": "embedding", "queryVector": bson.A{1, 0}, "limit": 1, "numCandidates": 1}
		if tenant {
			spec["filter"] = bson.M{"tenant": "mine"}
		}
		cursor, err := collection.Aggregate(queryCtx, mongo.Pipeline{{{"$vectorSearch", spec}}})
		require.NoError(t, err)
		var hits []struct {
			ID string `bson:"_id"`
		}
		require.NoError(t, cursor.All(queryCtx, &hits))
		require.Len(t, hits, 1)
		require.Equal(t, want, hits[0].ID)
	}
	find(txCtx, false, "nearest")
	find(txCtx, true, "second")
	find(txCtx, true, "second")
	find(ctx, true, "committed")
	require.NoError(t, session.AbortTransaction(txCtx))
	find(ctx, false, "committed")
}

func TestTransactionReadConcern(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	session, err := db.Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	var number int64
	find := func(start bool, concern any) error {
		if start {
			number++
		}
		cmd := bson.D{{"find", coll.Name()}, {"txnNumber", number}, {"autocommit", false}, {"readConcern", concern}}
		if start {
			cmd = append(cmd, bson.E{Key: "startTransaction", Value: true})
		}
		return db.RunCommand(txCtx, cmd).Err()
	}
	finish := func(name string, concern any) error {
		cmd := bson.D{{name, 1}, {"txnNumber", number}, {"autocommit", false}}
		if concern != nil {
			cmd = append(cmd, bson.E{Key: "readConcern", Value: concern})
		}
		return db.Client().Database("admin").RunCommand(txCtx, cmd).Err()
	}
	defer func() { _ = finish("abortTransaction", nil) }()
	check := func(err error, code int32) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, code, ce.Code)
	}
	for _, level := range []string{"local", "majority", "snapshot"} {
		require.NoError(t, find(true, bson.D{{"level", level}}))
		require.NoError(t, find(false, bson.D{}))
		require.NoError(t, finish("commitTransaction", nil))
	}
	for _, level := range []string{"linearizable", "available"} {
		check(find(true, bson.D{{"level", level}}), 72)
	}
	check(find(true, "snapshot"), 14)
	check(find(true, bson.D{{"extra", 1}}), 40415)
	check(find(true, bson.D{{"afterOpTime", bson.D{}}}), 40414)
	check(find(true, bson.D{{"level", 1}}), 14)
	check(find(true, bson.D{{"afterOpTime", bson.D{{"ts", primitive.Timestamp{T: 1, I: 1}}, {"t", int64(1)}}}}), 72)
	ts := primitive.Timestamp{T: 1, I: 1}
	check(find(true, bson.D{{"level", "unknown"}}), 2)
	check(find(true, bson.D{{"atClusterTime", ts}}), 72)
	check(find(true, bson.D{{"level", "snapshot"}, {"atClusterTime", ts}, {"afterClusterTime", ts}}), 72)
	check(find(true, bson.D{{"level", "snapshot"}, {"atClusterTime", ts}}), 263)
	check(find(true, bson.D{{"afterClusterTime", 1}}), 14)
	check(find(true, bson.D{{"afterClusterTime", primitive.Timestamp{}}}), 72)
	require.NoError(t, find(true, bson.D{{"afterClusterTime", ts}}))
	require.NoError(t, finish("abortTransaction", nil))
	rc := bson.D{{"level", "snapshot"}}
	require.NoError(t, find(true, rc))
	check(find(false, rc), 72)
	check(finish("commitTransaction", rc), 72)
	check(finish("abortTransaction", rc), 72)
	require.NoError(t, finish("abortTransaction", nil))
}

func TestTransactionValidation(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	_, err := c.InsertMany(ctx, []any{bson.M{"_id": 0, "qty": 1}, bson.M{"_id": 1, "qty": 1}})
	require.NoError(t, err)
	setMinimum := func(n int) {
		t.Helper()
		require.NoError(t, db.RunCommand(ctx, bson.D{{"collMod", c.Name()}, {"validator", bson.M{"qty": bson.M{"$gte": n}}}}).Err())
	}
	setMinimum(1)
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	for _, op := range []string{"insert", "update", "duplicate"} {
		t.Run(op, func(t *testing.T) {
			require.NoError(t, sess.StartTransaction(options.Transaction().SetReadConcern(readconcern.Snapshot())))
			defer sess.AbortTransaction(ctx)
			_, err := c.InsertOne(tx, bson.M{"_id": "prior", "qty": 2})
			require.NoError(t, err)
			if op == "duplicate" {
				_, err = c.InsertMany(tx, []any{
					bson.M{"_id": 2, "qty": 2}, bson.M{"_id": 1, "qty": 2}, bson.M{"_id": 4, "qty": 0},
				}, options.InsertMany().SetOrdered(false))
			} else if op == "insert" {
				_, err = c.InsertMany(tx, []any{
					bson.M{"_id": 2, "qty": 2}, bson.M{"_id": 3, "qty": 0}, bson.M{"_id": 4, "qty": 0},
				}, options.InsertMany().SetOrdered(false))
			} else {
				update := func(id, qty int) mongo.WriteModel {
					return mongo.NewUpdateOneModel().SetFilter(bson.M{"_id": id}).SetUpdate(bson.M{"$set": bson.M{"qty": qty}})
				}
				_, err = c.BulkWrite(tx, []mongo.WriteModel{update(0, 3), update(1, 0), update(0, 0)}, options.BulkWrite().SetOrdered(false))
			}
			var bulk mongo.BulkWriteException
			require.ErrorAs(t, err, &bulk)
			require.Len(t, bulk.WriteErrors, 1)
			require.Equal(t, 1, bulk.WriteErrors[0].Index)
			if op == "duplicate" {
				require.Equal(t, 11000, bulk.WriteErrors[0].Code)
			} else {
				require.Equal(t, 121, bulk.WriteErrors[0].Code)
				require.Equal(t, "$gte", bulk.WriteErrors[0].Details.Lookup("details", "operatorName").StringValue())
			}
			var ce mongo.CommandError
			require.ErrorAs(t, sess.CommitTransaction(ctx), &ce)
			require.Equal(t, int32(251), ce.Code)
			n, err := c.CountDocuments(ctx, bson.M{"qty": bson.M{"$ne": 1}})
			require.NoError(t, err)
			require.Zero(t, n)
		})
	}
	setMinimum(3)
	require.NoError(t, sess.StartTransaction())
	defer sess.AbortTransaction(ctx)
	_, err = c.InsertOne(tx, bson.M{"_id": "prior", "qty": 2})
	var rejected mongo.WriteException
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.HasErrorCode(121))
}

// TestTransactionValidationConflict changes a validator through another
// PostgreSQL connection after a transaction has established its snapshot.
func TestTransactionValidationConflict(t *testing.T) {
	if !setup.IsPostgreSQL(t) {
		t.Skip("requires native PostgreSQL")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	cfg, err := pgx.ParseConfig(flag.Lookup("postgresql-url").Value.String())
	require.NoError(t, err)
	cfg.Database = testutil.DirectoryName(t)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"create", coll.Name()}, {"validator", bson.M{"qty": bson.M{"$gt": 0}}}, {"validationLevel", "off"}}).Err())
	prior := db.Collection("prior")
	require.NoError(t, db.CreateCollection(ctx, prior.Name()))
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	require.NoError(t, sess.StartTransaction())
	defer sess.AbortTransaction(ctx)
	_, err = prior.InsertOne(tx, bson.M{"_id": 1})
	require.NoError(t, err)
	// A second connection bypasses the single server's mutation gate.
	catalog := pgx.Identifier{db.Name(), "_ferretdb_database_metadata"}.Sanitize()
	tag, err := conn.Exec(ctx, `UPDATE `+catalog+` SET _jsonb=jsonb_set(_jsonb,'{validationLevel}','"strict"') WHERE _jsonb->>'_id'=$1`, coll.Name())
	require.NoError(t, err)
	require.EqualValues(t, 1, tag.RowsAffected())
	invalid := bson.M{"_id": 1, "qty": 0}
	_, err = coll.InsertOne(tx, invalid)
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 112, ce.Code)
	require.True(t, ce.HasErrorLabel("TransientTransactionError"))
	require.ErrorAs(t, sess.CommitTransaction(ctx), &ce)
	require.EqualValues(t, 251, ce.Code)
	require.ErrorIs(t, prior.FindOne(ctx, bson.M{}).Err(), mongo.ErrNoDocuments)
	require.NoError(t, sess.StartTransaction())
	_, err = coll.InsertOne(tx, invalid)
	var rejected mongo.WriteException
	require.ErrorAs(t, err, &rejected)
	require.True(t, rejected.HasErrorCode(121))
	require.ErrorIs(t, coll.FindOne(ctx, bson.M{}).Err(), mongo.ErrNoDocuments)
}

func TestTransactionMissingHistory(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, sess)
	for _, name := range []string{"find", "insert", "commitTransaction", "abortTransaction"} {
		target := db
		cmd := bson.D{{name, coll.Name()}}
		switch name {
		case "insert":
			cmd = append(cmd, bson.E{Key: "documents", Value: bson.A{bson.D{{"_id", 1}}}})
		case "commitTransaction", "abortTransaction":
			target = db.Client().Database("admin")
			cmd = bson.D{{name, 1}}
		}
		cmd = append(cmd, bson.E{Key: "txnNumber", Value: int64(1)}, bson.E{Key: "autocommit", Value: false})
		var ce mongo.CommandError
		require.ErrorAs(t, target.RunCommand(txCtx, cmd).Err(), &ce, name)
		require.EqualValues(t, 251, ce.Code, name)
		require.Equal(t, "NoSuchTransaction", ce.Name, name)
		require.Equal(t, name == "insert" || name == "find", ce.HasErrorLabel("TransientTransactionError"), name)
		require.False(t, ce.HasErrorLabel("RetryableWriteError"), name)
	}
	// A lower, live transaction record distinguishes a newer unstarted
	// transaction from an entirely lost session history.
	admin := db.Client().Database("admin")
	start := bson.D{{"insert", coll.Name()}, {"documents", bson.A{bson.D{{"_id", 2}}}}, {"txnNumber", int64(2)}, {"startTransaction", true}, {"autocommit", false}}
	require.NoError(t, db.RunCommand(txCtx, start).Err())
	finish := func(name string, number int64) error {
		return admin.RunCommand(txCtx, bson.D{{name, 1}, {"txnNumber", number}, {"autocommit", false}}).Err()
	}
	defer func() { _ = finish("abortTransaction", 2) }()
	for _, name := range []string{"commitTransaction", "abortTransaction"} {
		var ce mongo.CommandError
		require.ErrorAs(t, finish(name, 3), &ce)
		require.EqualValues(t, 251, ce.Code)
		require.True(t, ce.HasErrorLabel("TransientTransactionError"), name)
		require.ErrorAs(t, finish(name, 1), &ce)
		require.EqualValues(t, 225, ce.Code)
		require.False(t, ce.HasErrorLabel("TransientTransactionError"), name)
	}
	require.NoError(t, finish("abortTransaction", 2))
	n, err := coll.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestTransactionWriteConcern(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	session, err := db.Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	var number, attempt int64
	run := func(name string, start bool, concern any) error {
		target := db.Client().Database("admin")
		cmd := bson.D{{name, 1}}
		if name == "insert" {
			target = db
			attempt++
			cmd = bson.D{{name, coll.Name()}, {"documents", bson.A{bson.D{{"_id", attempt}}}}}
		}
		if start {
			number++
			cmd = append(cmd, bson.E{Key: "startTransaction", Value: true})
		}
		cmd = append(cmd, bson.E{Key: "txnNumber", Value: number}, bson.E{Key: "autocommit", Value: false})
		if concern != nil {
			cmd = append(cmd, bson.E{Key: "writeConcern", Value: concern})
		}
		return target.RunCommand(txCtx, cmd).Err()
	}
	defer func() { _ = run("abortTransaction", false, nil) }()
	check := func(err error, code int32) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, code, ce.Code)
	}
	majority := bson.D{{"w", "majority"}, {"wtimeout", 1000}}
	check(run("insert", true, majority), 72)
	check(run("insert", true, bson.M{"w": 51}), 9)
	check(run("insert", true, bson.M{"w": true}), 9)
	check(run("insert", true, bson.M{"j": 0}), 72)
	check(run("insert", true, bson.M{"wtimeout": -1}), 72)
	require.NoError(t, run("insert", true, nil))
	committedID := attempt
	check(run("insert", false, bson.D{{"w", 1}}), 72)
	for _, name := range []string{"commitTransaction", "abortTransaction"} {
		check(run(name, false, "majority"), 14)
		check(run(name, false, bson.D{{"j", true}, {"fsync", true}}), 9)
		check(run(name, false, bson.D{{"w", 51}}), 9)
		check(run(name, false, bson.D{{"w", 2}}), 263)
		check(run(name, false, bson.D{{"w", "region"}}), 263)
		check(run(name, false, bson.D{{"provenance", "bad"}}), 2)
		check(run(name, false, bson.D{{"w", false}}), 9)
		check(run(name, false, bson.D{{"fsync", "yes"}}), 14)
		check(run(name, false, bson.D{{"unknown", true}}), 40415)
	}
	require.NoError(t, run("commitTransaction", false, majority))
	// A committed transaction may only be retried with commitTransaction.
	for _, name := range []string{"abortTransaction", "insert"} {
		var ce mongo.CommandError
		require.ErrorAs(t, run(name, false, nil), &ce)
		require.EqualValues(t, 256, ce.Code)
		require.Equal(t, "TransactionCommitted", ce.Name)
		require.False(t, ce.HasErrorLabel("TransientTransactionError"))
		require.False(t, ce.HasErrorLabel("UnknownTransactionCommitResult"))
		require.NoError(t, run("commitTransaction", false, majority))
	}
	// A retry cannot retroactively request a stronger guarantee.
	check(run("commitTransaction", false, bson.D{{"j", true}}), 263)
	check(run("commitTransaction", false, bson.M{"j": 1}), 263)
	require.NoError(t, run("insert", true, bson.M{"provenance": "clientSupplied", "wtimeout": "ignored"}))
	require.NoError(t, run("abortTransaction", false, bson.M{"j": true}))
	require.NoError(t, run("insert", true, bson.D{}))
	require.NoError(t, run("abortTransaction", false, bson.D{{"w", 1}}))
	n, err := coll.CountDocuments(ctx, bson.D{})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", committedID}}).Err())
	for _, key := range []string{"j", "fsync"} {
		require.NoError(t, run("insert", true, nil))
		wc := bson.D{{key, true}}
		if setup.IsPostgreSQL(t) && os.Getenv("TEST_POSTGRESQL_FSYNC_OFF") == "1" {
			check(run("commitTransaction", false, wc), 263)
			require.NoError(t, run("abortTransaction", false, nil))
			continue
		}
		require.NoError(t, run("commitTransaction", false, wc))
		require.NoError(t, run("commitTransaction", false, wc))
		require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", attempt}}).Err())
	}
}

func TestTransactionSessionExpiry(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{TestSessionTimeout: time.Second}})
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	session, err := db.Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	txCtx := mongo.NewSessionContext(ctx, session)
	require.NoError(t, session.StartTransaction())
	doc := bson.D{{"_id", "pending"}}
	_, err = coll.InsertOne(txCtx, doc)
	require.NoError(t, err)
	cursor, err := coll.Find(txCtx, bson.D{}, options.Find().SetBatchSize(1).SetNoCursorTimeout(true))
	require.NoError(t, err)
	id := cursor.ID()
	require.NotZero(t, id)
	defer cursor.Close(ctx)
	// No requests on the original session. Only the background reaper can
	// release the transaction gate and let a different session reuse this ID.
	writeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	_, err = coll.InsertOne(writeCtx, doc)
	require.NoError(t, err)
	var ce mongo.CommandError
	require.ErrorAs(t, session.CommitTransaction(ctx), &ce)
	require.EqualValues(t, 251, ce.Code)
	require.False(t, ce.HasErrorLabel("TransientTransactionError"))
	require.ErrorAs(t, db.RunCommand(txCtx, bson.D{{"getMore", id}, {"collection", coll.Name()}}).Err(), &ce)
	require.EqualValues(t, 43, ce.Code)
}

func TestTransactionMissingCollection(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	ctx, existing := setup.Setup(t)
	db := existing.Database()
	require.NoError(t, db.CreateCollection(ctx, existing.Name()))
	missing := db.Collection(existing.Name() + "_missing")
	t.Cleanup(func() { _ = missing.Drop(ctx) })
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	require.NoError(t, sess.StartTransaction())
	require.ErrorIs(t, missing.FindOne(tx, bson.D{}).Err(), mongo.ErrNoDocuments)
	count, err := missing.CountDocuments(tx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, count)
	values, err := missing.Distinct(tx, "x", bson.D{})
	require.NoError(t, err)
	require.Empty(t, values)
	del, err := missing.DeleteMany(tx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, del.DeletedCount)
	update := bson.D{{"$set", bson.D{{"x", 1}}}}
	res, err := missing.UpdateMany(tx, bson.D{}, update)
	require.NoError(t, err)
	require.Zero(t, res.MatchedCount)
	require.ErrorIs(t, missing.FindOneAndUpdate(tx, bson.D{}, update).Err(), mongo.ErrNoDocuments)
	_, err = existing.InsertOne(tx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	values, err = existing.Distinct(tx, "_id", bson.D{})
	require.NoError(t, err)
	require.Equal(t, []any{int32(1)}, values)
	cur, err := existing.Aggregate(tx, mongo.Pipeline{{{"$lookup", bson.D{{"from", missing.Name()}, {"localField", "_id"}, {"foreignField", "_id"}, {"as", "joined"}}}}})
	require.NoError(t, err)
	var rows []struct{ Joined []bson.D }
	require.NoError(t, cur.All(tx, &rows))
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Joined)
	require.Empty(t, rows[0].Joined)
	require.NoError(t, sess.CommitTransaction(ctx))
	require.NoError(t, existing.FindOne(ctx, bson.D{{"_id", 1}}).Err())
	for _, op := range []func() error{
		func() error {
			_, err := missing.UpdateOne(tx, bson.D{}, update, options.Update().SetUpsert(true))
			return err
		},
		func() error {
			return missing.FindOneAndUpdate(tx, bson.D{}, update, options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Err()
		},
	} {
		require.NoError(t, sess.StartTransaction())
		require.NoError(t, op())
		require.NoError(t, missing.FindOne(tx, bson.D{{"x", 1}}).Err())
		require.NoError(t, sess.AbortTransaction(ctx))
	}
	names, err := db.ListCollectionNames(ctx, bson.D{{"name", missing.Name()}})
	require.NoError(t, err)
	require.Empty(t, names)
}

func TestTransactionCreateCollection(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires transactional collection creation")
	}
	ctx, anchor := setup.Setup(t)
	db := anchor.Database()
	require.NoError(t, db.CreateCollection(ctx, anchor.Name()))
	coll := db.Collection(anchor.Name() + "_created")
	t.Cleanup(func() { _ = coll.Drop(ctx) })
	stream, err := db.Watch(ctx, mongo.Pipeline{}, options.ChangeStream().SetShowExpandedEvents(true).SetMaxAwaitTime(25*time.Millisecond))
	require.NoError(t, err)
	defer stream.Close(ctx)
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	absent := func() {
		t.Helper()
		names, err := db.ListCollectionNames(ctx, bson.D{{"name", coll.Name()}})
		require.NoError(t, err)
		require.Empty(t, names)
		require.False(t, stream.TryNext(ctx))
		require.NoError(t, stream.Err())
		require.ErrorIs(t, coll.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
	}
	doc := bson.D{{"_id", 1}}
	for _, mode := range []string{"abort", "duplicate", "commit"} {
		require.NoError(t, sess.StartTransaction())
		if mode != "duplicate" {
			require.NoError(t, db.CreateCollection(tx, coll.Name()))
		}
		_, err = coll.InsertOne(tx, doc)
		require.NoError(t, err)
		require.NoError(t, coll.FindOne(tx, doc).Err())
		absent()
		switch mode {
		case "abort":
			require.NoError(t, sess.AbortTransaction(ctx))
			absent()
		case "duplicate":
			_, err = coll.InsertOne(tx, doc)
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			require.NoError(t, sess.AbortTransaction(ctx))
			absent()
		case "commit":
			require.NoError(t, sess.CommitTransaction(ctx))
			require.NoError(t, coll.FindOne(ctx, doc).Err())
			eventCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			for _, operation := range []string{"create", "insert"} {
				require.True(t, stream.Next(eventCtx), "%v", stream.Err())
				require.Equal(t, operation, stream.Current.Lookup("operationType").StringValue())
				require.Equal(t, coll.Name(), stream.Current.Lookup("ns", "coll").StringValue())
			}
			_, err = coll.InsertOne(ctx, doc)
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
		}
	}
}

func TestTransactionCreateByUpsert(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires transactional collection creation")
	}
	ctx, anchor := setup.Setup(t)
	db := anchor.Database()
	require.NoError(t, db.CreateCollection(ctx, anchor.Name()))
	first, second := db.Collection(anchor.Name()+"_one"), db.Collection(anchor.Name()+"_two")
	t.Cleanup(func() { _ = first.Drop(ctx); _ = second.Drop(ctx) })
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	require.NoError(t, sess.StartTransaction())
	key := bson.D{{"_id", 1}}
	update := bson.D{{"$set", bson.D{{"active", true}}}}
	result, err := first.UpdateOne(tx, key, update, options.Update().SetUpsert(true))
	require.NoError(t, err)
	require.EqualValues(t, 1, result.UpsertedCount)
	require.NoError(t, second.FindOneAndUpdate(tx, key, update, options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Err())
	for _, coll := range []*mongo.Collection{first, second} {
		require.NoError(t, coll.FindOne(tx, key).Err())
		require.ErrorIs(t, coll.FindOne(ctx, key).Err(), mongo.ErrNoDocuments)
	}
	require.NoError(t, sess.CommitTransaction(ctx))
	for _, coll := range []*mongo.Collection{first, second} {
		require.NoError(t, coll.FindOne(ctx, key).Err())
		_, err = coll.InsertOne(ctx, key)
		require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	}
}

func TestTransactionCrossDatabase(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	ctx, first := setup.Setup(t)
	db := first.Database()
	other := db.Client().Database("tx_" + primitive.NewObjectID().Hex())
	require.NoError(t, db.CreateCollection(ctx, first.Name()))
	require.NoError(t, other.CreateCollection(ctx, first.Name()))
	t.Cleanup(func() { _ = other.Drop(ctx) })
	second := other.Collection(first.Name())
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	key := bson.D{{"_id", 1}}
	for _, commit := range []bool{false, true} {
		require.NoError(t, sess.StartTransaction())
		_, err = first.InsertOne(tx, key)
		require.NoError(t, err)
		_, err = second.InsertOne(tx, key)
		if setup.IsSQLite(t) {
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.EqualValues(t, 263, ce.Code)
			require.NoError(t, sess.AbortTransaction(ctx))
			require.ErrorIs(t, first.FindOne(ctx, key).Err(), mongo.ErrNoDocuments)
			require.ErrorIs(t, second.FindOne(ctx, key).Err(), mongo.ErrNoDocuments)
			return
		}
		require.NoError(t, err)
		a, b := db.Collection("new_"+first.Name()), other.Collection("new_"+first.Name())
		if commit {
			t.Cleanup(func() { _ = a.Drop(ctx) })
		}
		for _, c := range []*mongo.Collection{a, b} {
			_, err = c.InsertOne(tx, bson.D{{"_id", c.Database().Name()}})
			require.NoError(t, err)
		}
		for _, c := range []*mongo.Collection{a, b} {
			require.NoError(t, c.FindOne(tx, bson.D{{"_id", c.Database().Name()}}).Err())
			require.ErrorIs(t, c.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
		}
		for _, c := range []*mongo.Collection{first, second} {
			require.NoError(t, c.FindOne(tx, key).Err())
			require.ErrorIs(t, c.FindOne(ctx, key).Err(), mongo.ErrNoDocuments)
		}
		if commit {
			require.NoError(t, sess.CommitTransaction(ctx))
		} else {
			require.NoError(t, sess.AbortTransaction(ctx))
		}
		for _, c := range []*mongo.Collection{first, second, a, b} {
			err = c.FindOne(ctx, bson.D{}).Err()
			if commit {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, mongo.ErrNoDocuments)
			}
		}
	}

	// Continue a cursor from the second database after a write to the first.
	// Fetch beyond the PostgreSQL cursor's initial eight-row buffer.
	require.NoError(t, sess.StartTransaction())
	var docs []any
	for i := 2; i <= 12; i++ {
		docs = append(docs, bson.D{{"_id", i}})
	}
	_, err = first.InsertOne(tx, bson.D{{"_id", 2}})
	require.NoError(t, err)
	_, err = second.InsertMany(tx, docs)
	require.NoError(t, err)
	cursor, err := second.Find(tx, bson.D{}, options.Find().SetBatchSize(2))
	require.NoError(t, err)
	require.NotZero(t, cursor.ID())
	_, err = first.UpdateOne(tx, key, bson.D{{"$set", bson.D{{"changed", true}}}})
	require.NoError(t, err)
	var rows []bson.D
	require.NoError(t, cursor.All(tx, &rows))
	require.Len(t, rows, 12)
	_, err = second.InsertOne(tx, key)
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	var ce mongo.CommandError
	require.ErrorAs(t, sess.CommitTransaction(ctx), &ce)
	require.EqualValues(t, 251, ce.Code)
	for _, c := range []*mongo.Collection{first, second} {
		n, err := c.CountDocuments(ctx, bson.D{})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	require.ErrorIs(t, first.FindOne(ctx, bson.D{{"changed", true}}).Err(), mongo.ErrNoDocuments)
}

func TestTransactionMissingDatabase(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	ctx, anchor := setup.Setup(t)
	client := anchor.Database().Client()
	db := client.Database("empty_" + primitive.NewObjectID().Hex())
	coll := db.Collection("items")
	cleanup := func(database *mongo.Database) {
		t.Cleanup(func() { _ = database.Drop(ctx) })
	}
	cleanup(db)
	sess, err := client.StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	absent := func() {
		t.Helper()
		names, err := client.ListDatabaseNames(ctx, bson.D{{"name", db.Name()}})
		require.NoError(t, err)
		require.Empty(t, names)
		require.ErrorIs(t, coll.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
	}
	require.NoError(t, sess.StartTransaction())
	require.ErrorIs(t, coll.FindOne(tx, bson.D{}).Err(), mongo.ErrNoDocuments)
	n, err := coll.CountDocuments(tx, bson.D{})
	require.NoError(t, err)
	require.Zero(t, n)
	vals, err := coll.Distinct(tx, "x", bson.D{})
	require.NoError(t, err)
	require.Empty(t, vals)
	require.NoError(t, sess.CommitTransaction(ctx))
	absent()
	doc := bson.D{{"_id", 1}}
	require.NoError(t, sess.StartTransaction())
	_, err = coll.InsertOne(tx, doc)
	require.NoError(t, err)
	require.NoError(t, coll.FindOne(tx, doc).Err())
	absent()
	require.NoError(t, sess.AbortTransaction(ctx))
	absent()
	if setup.IsSQLite(t) {
		db = client.Database("commit_" + primitive.NewObjectID().Hex())
		cleanup(db)
		coll = db.Collection("items")
		require.NoError(t, sess.StartTransaction())
		require.ErrorIs(t, coll.FindOne(tx, doc).Err(), mongo.ErrNoDocuments)
		require.NoError(t, db.CreateCollection(tx, coll.Name()))
		_, err = coll.InsertOne(tx, doc)
		require.NoError(t, err)
		absent()
		require.NoError(t, sess.CommitTransaction(ctx))
		require.NoError(t, coll.FindOne(ctx, doc).Err())

		db = client.Database("upsert_" + primitive.NewObjectID().Hex())
		cleanup(db)
		coll = db.Collection("items")
		require.NoError(t, sess.StartTransaction())
		update := bson.D{{"$set", bson.D{{"x", 1}}}}
		result, err := coll.UpdateOne(tx, doc, update, options.Update().SetUpsert(true))
		require.NoError(t, err)
		require.EqualValues(t, 1, result.UpsertedCount)
		absent()
		require.NoError(t, sess.CommitTransaction(ctx))
		require.NoError(t, coll.FindOne(ctx, doc).Err())
		return
	}
	require.NoError(t, anchor.Database().CreateCollection(ctx, anchor.Name()))
	require.NoError(t, sess.StartTransaction())
	_, err = anchor.InsertOne(tx, doc)
	require.NoError(t, err)
	require.ErrorIs(t, coll.FindOne(tx, doc).Err(), mongo.ErrNoDocuments)
	require.NoError(t, db.CreateCollection(tx, coll.Name()))
	_, err = coll.InsertOne(tx, doc)
	require.NoError(t, err)
	require.NoError(t, anchor.FindOne(tx, doc).Err())
	absent()
	require.NoError(t, sess.CommitTransaction(ctx))
	require.NoError(t, coll.FindOne(ctx, doc).Err())
	require.NoError(t, anchor.FindOne(ctx, doc).Err())
}

func TestTransactionNewDatabases(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) {
		t.Skip("requires native PostgreSQL schema creation")
	}
	ctx, anchor := setup.Setup(t)
	client := anchor.Database().Client()
	session, err := client.StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, session)
	require.NoError(t, session.StartTransaction())
	var collections []*mongo.Collection
	for _, prefix := range []string{"sales_", "shipping_"} {
		db := client.Database(prefix + primitive.NewObjectID().Hex())
		t.Cleanup(func() { _ = db.Drop(ctx) })
		for _, name := range []string{"items", "history"} {
			coll := db.Collection(name)
			_, err = coll.InsertOne(tx, bson.D{{"_id", db.Name()}})
			require.NoError(t, err)
			collections = append(collections, coll)
		}
	}
	for _, coll := range collections {
		require.ErrorIs(t, coll.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
		require.NoError(t, coll.FindOne(tx, bson.D{{"_id", coll.Database().Name()}}).Err())
	}
	require.NoError(t, session.CommitTransaction(ctx))
	for _, coll := range collections {
		require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", coll.Database().Name()}}).Err())
	}
}

func TestTransactionCappedReads(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	ctx, base := setup.Setup(t)
	db := base.Database()
	capped := db.Collection(base.Name() + "_capped")
	t.Cleanup(func() { _ = capped.Drop(ctx) })
	require.NoError(t, db.CreateCollection(ctx, capped.Name(), options.CreateCollection().SetCapped(true).SetSizeInBytes(65536)))
	doc := bson.D{{"_id", 1}}
	for _, coll := range []*mongo.Collection{base, capped} {
		_, err := coll.InsertOne(ctx, doc)
		require.NoError(t, err)
	}
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	lookup := bson.D{{"$lookup", bson.D{{"from", capped.Name()}, {"localField", "_id"}, {"foreignField", "_id"}, {"as", "joined"}}}}
	for _, rc := range []*readconcern.ReadConcern{readconcern.Local(), readconcern.Majority()} {
		require.NoError(t, sess.StartTransaction(options.Transaction().SetReadConcern(rc)))
		require.NoError(t, capped.FindOne(tx, doc).Err())
		values, err := capped.Distinct(tx, "_id", doc)
		require.NoError(t, err)
		require.Len(t, values, 1)
		cursor, err := base.Aggregate(tx, mongo.Pipeline{lookup})
		require.NoError(t, err)
		var rows []struct{ Joined []bson.M }
		require.NoError(t, cursor.All(tx, &rows))
		require.Len(t, rows, 1)
		require.Len(t, rows[0].Joined, 1)
		require.NoError(t, sess.CommitTransaction(ctx))
	}
	graph := bson.D{{"$graphLookup", bson.D{{"from", capped.Name()}, {"startWith", "$_id"}, {"connectFromField", "_id"}, {"connectToField", "_id"}, {"as", "joined"}}}}
	for _, pipeline := range []mongo.Pipeline{nil, {lookup}, {graph}, {{{"$facet", bson.D{{"nested", mongo.Pipeline{lookup}}}}}}} {
		require.NoError(t, sess.StartTransaction(options.Transaction().SetReadConcern(readconcern.Snapshot())))
		require.NoError(t, base.FindOne(tx, doc).Err())
		if pipeline == nil {
			err = capped.FindOne(tx, doc).Err()
		} else {
			_, err = base.Aggregate(tx, pipeline)
		}
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.EqualValues(t, 263, ce.Code)
		require.NoError(t, sess.AbortTransaction(ctx))
	}
	require.NoError(t, sess.StartTransaction())
	_, err = capped.InsertOne(tx, bson.D{{"_id", 2}})
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 263, ce.Code)
	require.NoError(t, sess.AbortTransaction(ctx))
}

func TestTransactionTimeSeriesReads(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) {
		t.Skip("requires time-series collections and transactions")
	}
	ctx, series := setup.Setup(t)
	db := series.Database()
	spec := options.TimeSeries().SetTimeField("time").SetMetaField("sensor")
	require.NoError(t, db.CreateCollection(ctx, series.Name(), options.CreateCollection().SetTimeSeriesOptions(spec)))
	doc := bson.D{{"sensor", "wind"}, {"time", time.Now()}, {"speed", 5}}
	_, err := series.InsertOne(ctx, doc)
	require.NoError(t, err)
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	filter := bson.D{{"sensor", "wind"}}
	require.NoError(t, sess.StartTransaction(options.Transaction().SetReadConcern(readconcern.Snapshot())))
	require.NoError(t, series.FindOne(tx, filter).Err())
	n, err := series.CountDocuments(tx, filter)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.NoError(t, sess.CommitTransaction(ctx))
	require.NoError(t, sess.StartTransaction())
	require.NoError(t, series.FindOne(tx, filter).Err())
	_, err = series.InsertOne(tx, doc)
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 263, ce.Code)
	require.NoError(t, sess.AbortTransaction(ctx))
	n, err = series.CountDocuments(ctx, filter)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// TestTransactionWriteConflict uses a second PostgreSQL connection to
// modify a row outside the in-process mutation lock after a snapshot read.
func TestTransactionWriteConflict(t *testing.T) {
	if !setup.IsPostgreSQL(t) {
		t.Skip("requires native PostgreSQL")
	}
	ctx, coll := setup.Setup(t)
	cfg, err := pgx.ParseConfig(flag.Lookup("postgresql-url").Value.String())
	require.NoError(t, err)
	cfg.Database = testutil.DirectoryName(t)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	defer conn.Close(ctx)
	doc := bson.D{{"_id", "original"}}
	_, err = coll.InsertOne(ctx, doc)
	require.NoError(t, err)
	var table string
	require.NoError(t, conn.QueryRow(ctx, "SELECT table_name FROM information_schema.columns WHERE table_schema=$1 AND column_name='_jsonb' AND starts_with(table_name,lower($2))", coll.Database().Name(), coll.Name()).Scan(&table))
	target := pgx.Identifier{coll.Database().Name(), table}.Sanitize()
	for _, op := range []string{"create", "insert", "upsert", "findAndModify"} {
		t.Run("deadlock-"+op, func(t *testing.T) { checkCreateDeadlock(t, ctx, coll, conn, target, op) })
	}
	interfere := func() {
		t.Helper()
		tag, err := conn.Exec(ctx, "UPDATE "+target+" SET _jsonb=_jsonb WHERE _jsonb->>'_id'='original'")
		require.NoError(t, err)
		require.EqualValues(t, 1, tag.RowsAffected())

	}
	sess, err := coll.Database().Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	for _, op := range []string{"update", "delete"} {
		require.NoError(t, sess.StartTransaction())
		require.NoError(t, coll.FindOne(tx, doc).Err())
		interfere()
		if op == "update" {
			_, err = coll.UpdateOne(tx, doc, bson.D{{"$set", bson.D{{"changed", true}}}})
		} else {
			_, err = coll.DeleteOne(tx, doc)
		}
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, op)
		require.EqualValues(t, 112, ce.Code, op)
		require.Equal(t, "WriteConflict", ce.Name)
		require.True(t, ce.HasErrorLabel("TransientTransactionError"))
		require.False(t, ce.HasErrorLabel("UnknownTransactionCommitResult"))
		require.NoError(t, sess.AbortTransaction(ctx))
		require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", "original"}, {"changed", bson.D{{"$exists", false}}}}).Err())
	}

	attempts := 0
	retryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err = sess.WithTransaction(retryCtx, func(tx mongo.SessionContext) (any, error) {
		attempts++
		if err := coll.FindOne(tx, doc).Err(); err != nil {
			return nil, err
		}
		if attempts == 1 {
			interfere()
		}
		return coll.UpdateOne(tx, doc, bson.D{{"$inc", bson.D{{"count", 1}}}})
	})
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", "original"}, {"count", 1}}).Err())
}

// checkCreateDeadlock takes locks in opposite order on two connections.
// The transaction reads the original collection and needs a catalog write.
// The competing connection holds the catalog lock and needs the data table.
func checkCreateDeadlock(t *testing.T, parent context.Context, coll *mongo.Collection, conn *pgx.Conn, target, op string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	db := coll.Database()
	pending := db.Collection("pending_" + op)
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	require.NoError(t, sess.StartTransaction())
	require.NoError(t, coll.FindOne(tx, bson.D{}).Err())
	catalog := pgx.Identifier{db.Name(), "_ferretdb_database_metadata"}.Sanitize()
	blocker, err := conn.Begin(ctx)
	require.NoError(t, err)
	defer blocker.Rollback(parent)
	_, err = blocker.Exec(ctx, "LOCK TABLE "+catalog+" IN SHARE MODE")
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() {
		// Let the server start its deadlock timer on the catalog wait first.
		// Wait for that specific lock request before closing the cycle.
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			var waiting bool
			const blocked = "SELECT EXISTS (SELECT 1 FROM pg_locks WHERE relation=$1::regclass " +
				"AND NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))"
			err := blocker.QueryRow(ctx, blocked, catalog).Scan(&waiting)
			if err != nil {
				result <- err
				return
			}
			if waiting {
				break
			}
			select {
			case <-ctx.Done():
				result <- ctx.Err()
				return
			case <-ticker.C:
			}
		}
		_, err := blocker.Exec(ctx, "LOCK TABLE "+target+" IN ACCESS EXCLUSIVE MODE")
		result <- err
	}()
	doc := bson.D{{"_id", "new"}}
	update := bson.D{{"$set", bson.D{{"v", 1}}}}
	create := func() error {
		switch op {
		case "create":
			return db.CreateCollection(tx, pending.Name())
		case "insert":
			_, err := pending.InsertOne(tx, doc)
			return err
		case "upsert":
			_, err := pending.UpdateOne(tx, doc, update, options.Update().SetUpsert(true))
			return err
		case "findAndModify":
			return pending.FindOneAndUpdate(tx, doc, update, options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Err()
		default:
			panic(op)
		}
	}
	err = create()
	require.NoError(t, <-result)
	require.NoError(t, blocker.Rollback(ctx))
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 112, ce.Code)
	require.True(t, ce.HasErrorLabel("TransientTransactionError"))
	require.False(t, ce.HasErrorLabel("UnknownTransactionCommitResult"))
	require.NoError(t, sess.AbortTransaction(ctx))
	names, err := db.ListCollectionNames(ctx, bson.D{{"name", pending.Name()}})
	require.NoError(t, err)
	require.Empty(t, names)
	require.NoError(t, sess.StartTransaction())
	require.NoError(t, create())
	if op == "create" {
		_, err = pending.InsertOne(tx, doc)
		require.NoError(t, err)
	}
	require.NoError(t, sess.CommitTransaction(ctx))
	require.NoError(t, pending.FindOne(ctx, doc).Err())
}

func TestTransactionSQLiteBusy(t *testing.T) {
	if !setup.IsSQLite(t) {
		t.Skip("requires SQLite locking")
	}
	for _, phase := range []string{"begin", "insert", "update", "delete", "create", "commit"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			uri := "file:" + filepath.ToSlash(root) + "/?_pragma=busy_timeout(25)"
			switch phase {
			case "insert", "update", "delete", "create":
				uri += "&_txlock=deferred"
			case "commit":
				uri += "&_pragma=journal_mode(delete)"
			}
			result := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{SQLiteURL: uri}})
			ctx, coll := result.Ctx, result.Collection
			_, err := coll.InsertOne(ctx, bson.D{{"_id", "original"}})
			require.NoError(t, err)
			file := filepath.Join(root, coll.Database().Name()+".sqlite")
			external, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?mode=rw")
			require.NoError(t, err)
			defer external.Close()
			_, err = external.ExecContext(ctx, "CREATE TABLE probe (v INTEGER)")
			require.NoError(t, err)
			sess, err := coll.Database().Client().StartSession()
			require.NoError(t, err)
			defer sess.EndSession(ctx)
			tx := mongo.NewSessionContext(ctx, sess)
			pending := bson.D{{"_id", "pending"}}
			require.NoError(t, sess.StartTransaction())
			var lock *sql.Tx
			if phase != "begin" && phase != "commit" {
				require.NoError(t, coll.FindOne(tx, bson.D{}).Err())
				_, err = external.ExecContext(ctx, "INSERT INTO probe VALUES (1)")
				require.NoError(t, err)
			} else {
				lock, err = external.BeginTx(ctx, nil)
				require.NoError(t, err)
				defer lock.Rollback()
				if phase == "begin" {
					_, err = lock.ExecContext(ctx, "INSERT INTO probe VALUES (1)")
					require.NoError(t, err)
				} else {
					var n int
					require.NoError(t, lock.QueryRowContext(ctx, "SELECT count(*) FROM probe").Scan(&n))
				}
			}
			original := bson.D{{"_id", "original"}}
			switch phase {
			case "update":
				_, err = coll.UpdateOne(tx, original, bson.D{{"$set", bson.D{{"changed", true}}}})
			case "delete":
				_, err = coll.DeleteOne(tx, original)
			case "create":
				err = coll.Database().CreateCollection(tx, "pending_collection")
			default:
				_, err = coll.InsertOne(tx, pending)
			}
			if phase == "commit" {
				require.NoError(t, err)
				err = sess.CommitTransaction(ctx)
			}
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce)
			require.EqualValues(t, 112, ce.Code)
			require.True(t, ce.HasErrorLabel("TransientTransactionError"))
			require.False(t, ce.HasErrorLabel("UnknownTransactionCommitResult"))
			if phase != "commit" {
				require.NoError(t, sess.AbortTransaction(ctx))
			}
			if lock != nil {
				require.NoError(t, lock.Rollback())
			}
			require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", "original"}, {"changed", bson.D{{"$exists", false}}}}).Err())
			if phase == "create" {
				names, err := coll.Database().ListCollectionNames(ctx, bson.D{{"name", "pending_collection"}})
				require.NoError(t, err)
				require.Empty(t, names)
			}
			require.ErrorIs(t, coll.FindOne(ctx, pending).Err(), mongo.ErrNoDocuments)
			require.NoError(t, sess.StartTransaction())
			_, err = coll.InsertOne(tx, pending)
			require.NoError(t, err)
			require.NoError(t, sess.CommitTransaction(ctx))
			require.NoError(t, coll.FindOne(ctx, pending).Err())
			if phase == "commit" {
				// Keep a reader until the driver restarts the entire transaction.
				reader, err := external.BeginTx(ctx, nil)
				require.NoError(t, err)
				defer reader.Rollback()
				var n int
				require.NoError(t, reader.QueryRowContext(ctx, "SELECT count(*) FROM probe").Scan(&n))
				attempts := 0
				retryCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				_, err = sess.WithTransaction(retryCtx, func(tx mongo.SessionContext) (any, error) {
					attempts++
					if attempts == 2 {
						require.NoError(t, reader.Rollback())
					}
					return coll.UpdateOne(tx, original, bson.D{{"$inc", bson.D{{"count", 1}}}})
				})
				require.NoError(t, err)
				require.Equal(t, 2, attempts)
				require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", "original"}, {"count", 1}}).Err())
			}
		})
	}
}

func TestTransactionAfterClusterTime(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	reader, err := db.Client().StartSession()
	require.NoError(t, err)
	defer reader.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, reader)
	read := func(number int64, target primitive.Timestamp, ms int) ([]bson.M, error) {
		var response struct {
			Cursor struct {
				FirstBatch []bson.M `bson:"firstBatch"`
			}
		}
		err := db.RunCommand(tx, bson.D{{"find", coll.Name()}, {"txnNumber", number}, {"autocommit", false}, {"startTransaction", true},
			{"readConcern", bson.D{{"level", "snapshot"}, {"afterClusterTime", target}}}, {"maxTimeMS", ms}}).Decode(&response)
		return response.Cursor.FirstBatch, err
	}
	finish := func(number int64) error {
		return db.Client().Database("admin").RunCommand(tx, bson.D{{"abortTransaction", 1}, {"txnNumber", number}, {"autocommit", false}}).Err()
	}
	future := primitive.Timestamp{T: uint32(time.Now().Unix() + 3600), I: 1}
	_, err = read(1, future, 25)
	var ce mongo.CommandError
	require.ErrorAs(t, err, &ce)
	require.EqualValues(t, 50, ce.Code)
	require.ErrorAs(t, finish(1), &ce)
	require.EqualValues(t, 251, ce.Code)
	writer, err := db.Client().StartSession()
	require.NoError(t, err)
	defer writer.EndSession(ctx)
	require.NoError(t, writer.StartTransaction())
	_, err = coll.InsertOne(mongo.NewSessionContext(ctx, writer), bson.D{{"_id", "visible"}})
	require.NoError(t, err)
	require.NoError(t, writer.CommitTransaction(ctx))
	stamp := writer.OperationTime()
	require.NotNil(t, stamp)
	require.Less(t, stamp.T, future.T)
	rows, err := read(2, *stamp, 1000)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "visible", rows[0]["_id"])
	require.NoError(t, finish(2))
}

func TestSessionOperationTime(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local sessions")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	writer, err := db.Client().StartSession()
	require.NoError(t, err)
	defer writer.EndSession(ctx)
	write := mongo.NewSessionContext(ctx, writer)
	key := bson.D{{"_id", "item"}}
	require.ErrorIs(t, coll.FindOne(write, key).Err(), mongo.ErrNoDocuments)
	initial := writer.OperationTime()
	require.NotNil(t, initial)
	_, err = coll.InsertOne(write, key)
	require.NoError(t, err)
	stamp := writer.OperationTime()
	require.NotNil(t, stamp)
	require.True(t, initial.Compare(*stamp) < 0)
	reader, err := db.Client().StartSession()
	require.NoError(t, err)
	defer reader.EndSession(ctx)
	require.NoError(t, reader.AdvanceOperationTime(stamp))
	read := mongo.NewSessionContext(ctx, reader)
	require.NoError(t, coll.FindOne(read, key).Err())
	update := bson.D{{"$inc", bson.D{{"count", 1}}}}
	_, err = coll.UpdateOne(write, key, update)
	require.NoError(t, err)
	advanced := func() {
		t.Helper()
		now := writer.OperationTime()
		require.NotNil(t, now)
		require.True(t, stamp.Compare(*now) < 0)
		stamp = now
	}
	advanced()
	require.NoError(t, coll.FindOneAndUpdate(write, key, update).Err())
	advanced()
	commands := []bson.D{
		{{"find", coll.Name()}, {"filter", bson.D{{"count", 2}}}},
		{{"count", coll.Name()}},
		{{"distinct", coll.Name()}, {"key", "count"}},
		{{"aggregate", coll.Name()}, {"pipeline", bson.A{}}, {"cursor", bson.D{}}},
	}
	for _, cmd := range commands {
		run := func(target any) (primitive.Timestamp, error) {
			var response struct {
				Stamp primitive.Timestamp `bson:"operationTime"`
			}
			req := append(cmd, bson.E{Key: "readConcern", Value: bson.D{{"afterClusterTime", target}}}, bson.E{Key: "maxTimeMS", Value: 100})
			err := db.RunCommand(ctx, req).Decode(&response)
			return response.Stamp, err
		}
		seen, err := run(*stamp)
		require.NoError(t, err)
		require.True(t, seen.Compare(*stamp) >= 0)
		for _, tc := range []struct {
			value any
			code  int32
		}{
			{primitive.Timestamp{T: uint32(time.Now().Unix() + 3600)}, 50},
			{primitive.Timestamp{}, 72},
			{"bad", 14},
		} {
			_, err = run(tc.value)
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce, cmd)
			require.Equal(t, tc.code, ce.Code)
		}
	}
	_, err = coll.DeleteOne(write, key)
	require.NoError(t, err)
	advanced()
	require.NoError(t, reader.AdvanceOperationTime(stamp))
	require.ErrorIs(t, coll.FindOne(read, key).Err(), mongo.ErrNoDocuments)
}

func TestSessionCausalCursor(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local sessions")
	}
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	sessionCtx := mongo.NewSessionContext(ctx, sess)
	_, err = coll.InsertMany(sessionCtx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)
	for _, cmd := range []bson.D{
		{{"find", coll.Name()}, {"batchSize", 0}},
		{{"aggregate", coll.Name()}, {"pipeline", bson.A{}}, {"cursor", bson.D{{"batchSize", 0}}}},
	} {
		t.Run(cmd[0].Key, func(t *testing.T) {
			stamp := sess.OperationTime()
			require.NotNil(t, stamp)
			const budget = 250
			cmd = append(cmd, bson.E{Key: "maxTimeMS", Value: budget}, bson.E{Key: "readConcern", Value: bson.D{{"afterClusterTime", *stamp}}})
			var first struct{ Cursor struct{ ID int64 } }
			require.NoError(t, db.RunCommand(sessionCtx, cmd).Decode(&first))
			require.NotZero(t, first.Cursor.ID)
			time.Sleep((budget + 50) * time.Millisecond)
			id := first.Cursor.ID
			count := 0
			for id != 0 {
				var batch struct {
					Time   primitive.Timestamp `bson:"operationTime"`
					Cursor struct {
						ID        int64
						NextBatch []bson.M
					}
				}
				more := bson.D{{"getMore", id}, {"collection", coll.Name()}, {"batchSize", 1}}
				require.NoError(t, db.RunCommand(sessionCtx, more).Decode(&batch))
				require.True(t, batch.Time.Compare(*stamp) >= 0)
				count += len(batch.Cursor.NextBatch)
				id = batch.Cursor.ID
				require.True(t, id == 0 || len(batch.Cursor.NextBatch) > 0)
			}
			require.Equal(t, 2, count)
		})
	}
}

func TestSessionReadConcernValidation(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	ts := primitive.Timestamp{T: 1, I: 1}
	for _, tc := range []struct {
		rc   any
		code int32
	}{
		{"local", 14}, {bson.D{{"extra", true}}, 40415}, {bson.D{{"level", "unknown"}}, 2}, {bson.D{{"level", 1}}, 14},
		{bson.D{{"level", "available"}, {"afterClusterTime", ts}}, 72},
		{bson.D{{"level", "linearizable"}, {"afterClusterTime", ts}}, 72},
		{bson.D{{"atClusterTime", ts}}, 72}, {bson.D{{"atClusterTime", 1}}, 14},
		{bson.D{{"level", "snapshot"}, {"atClusterTime", primitive.Timestamp{I: 1}}}, 72},
		{bson.D{{"afterOpTime", 1}}, 10065},
		{bson.D{{"level", "local"}, {"level", "local"}}, 40413},
		{bson.D{{"afterOpTime", bson.D{{"ts", ts}, {"ts", ts}}}}, 40413}, {bson.D{{"afterOpTime", bson.D{}}}, 40414},
		{bson.D{{"afterOpTime", bson.D{{"ts", 1}}}}, 14},
		{bson.D{{"afterOpTime", bson.D{{"ts", ts}, {"t", "bad"}}}}, 14},
		{bson.D{{"afterOpTime", bson.D{{"ts", ts}}}, {"afterClusterTime", ts}}, 72},
	} {
		for _, cmd := range []bson.D{{{"find", coll.Name()}}, {{"aggregate", coll.Name()}, {"pipeline", bson.A{}}, {"cursor", bson.D{}}}, {{"distinct", coll.Name()}, {"key", "a"}}, {{"count", coll.Name()}}} {
			cmd = append(cmd, bson.E{Key: "readConcern", Value: tc.rc})
			err := coll.Database().RunCommand(ctx, cmd).Err()
			var ce mongo.CommandError
			require.ErrorAs(t, err, &ce, "%v", cmd)
			require.Equal(t, tc.code, ce.Code, "%v: %v", cmd, err)
		}
	}

	if setup.IsMongoDB(t) {
		return
	}
	for _, rc := range []bson.D{
		{{"level", "snapshot"}, {"atClusterTime", ts}},
		{{"afterOpTime", bson.D{{"ts", ts}}}},
	} {
		err := coll.Database().RunCommand(ctx, bson.D{{"find", coll.Name()}, {"readConcern", rc}}).Err()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, int32(238), ce.Code)
	}
}

func TestSessionReadConcernLevels(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	_, err := coll.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	check := func(cmd bson.D, level string, valid bool) {
		t.Helper()
		target := db
		if cmd[0].Key == "listDatabases" {
			target = db.Client().Database("admin")
		}
		cmd = append(cmd, bson.E{Key: "readConcern", Value: bson.D{{"level", level}}})
		err := target.RunCommand(ctx, cmd).Err()
		if valid {
			require.NoError(t, err, "%v", cmd)
			return
		}
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, "%v", cmd)
		require.Equal(t, int32(72), ce.Code, "%v: %v", cmd, err)
	}
	for _, level := range []string{"local", "majority", "snapshot", "available", "linearizable"} {
		for _, cmd := range []bson.D{{{"listCollections", 1}}, {{"listDatabases", 1}}, {{"listIndexes", coll.Name()}}, {{"collStats", coll.Name()}}, {{"dbStats", 1}}} {
			check(cmd, level, level == "local")
		}
		check(bson.D{{"count", coll.Name()}}, level, level != "snapshot")
		if level != "majority" {
			check(bson.D{{"aggregate", coll.Name()}, {"pipeline", bson.A{bson.D{{"$changeStream", bson.D{}}}}}, {"cursor", bson.D{}}}, level, false)
		}
		check(bson.D{{"aggregate", coll.Name()}, {"pipeline", bson.A{}}, {"cursor", bson.D{}}}, level, true)
	}
	out := db.Collection(coll.Name() + "_output")
	_, err = out.InsertOne(ctx, bson.D{{"_id", 2}})
	require.NoError(t, err)
	for _, stage := range []string{"$out", "$merge"} {
		check(bson.D{{"aggregate", coll.Name()}, {"pipeline", bson.A{bson.D{{stage, out.Name()}}}}, {"cursor", bson.D{}}}, "linearizable", false)
		n, err := out.CountDocuments(ctx, bson.D{})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)
		require.NoError(t, out.FindOne(ctx, bson.D{{"_id", 2}}).Err())
	}
}

func TestSessionReadConcernExplain(t *testing.T) {
	t.Parallel()
	ctx, coll := setup.Setup(t)
	db := coll.Database()
	_, err := coll.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	check := func(cmd bson.D, code int32) {
		t.Helper()
		err := db.RunCommand(ctx, cmd).Err()
		if code == 0 {
			require.NoError(t, err, "%v", cmd)
			return
		}
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, "%v", cmd)
		require.Equal(t, code, ce.Code, "%v: %v", cmd, err)
	}
	find := bson.D{{"find", coll.Name()}}
	for _, tc := range []struct {
		rc   any
		code int32
	}{
		{nil, 0}, {"bad", 14}, {bson.D{{"level", "bad"}}, 2}, {bson.D{{"extra", 1}}, 40415},
		{bson.D{{"provenance", nil}}, 0}, {bson.D{{"provenance", 1}}, 14}, {bson.D{{"provenance", "unknown"}}, 2},
	} {
		for _, cmd := range []bson.D{find, {{"explain", find}}} {
			check(append(cmd, bson.E{Key: "readConcern", Value: tc.rc}), tc.code)
		}
	}
	for _, source := range []string{"clientSupplied", "implicitDefault", "customDefault", "getLastErrorDefaults"} {
		rc := bson.D{{"level", "majority"}, {"provenance", source}}
		check(bson.D{{"find", coll.Name()}, {"readConcern", rc}}, 0)
		check(bson.D{{"explain", find}, {"readConcern", rc}}, 0)
	}
	for _, cmd := range []bson.D{find, {{"count", coll.Name()}}, {{"distinct", coll.Name()}, {"key", "_id"}}, {{"aggregate", coll.Name()}, {"pipeline", bson.A{}}, {"cursor", bson.D{}}}} {
		var nullCode int32
		if cmd[0].Key == "distinct" {
			nullCode = 14
		}
		check(append(cmd, bson.E{Key: "readConcern", Value: nil}), nullCode)
		for _, verbosity := range []string{"queryPlanner", "executionStats"} {
			explain := func(nested any) bson.D {
				inner := append(cmd, bson.E{Key: "readConcern", Value: nested})
				return bson.D{{"explain", inner}, {"verbosity", verbosity}, {"readConcern", bson.D{{"level", "snapshot"}}}}
			}
			check(explain("bad"), 14)
			check(explain(nil), nullCode)
			check(explain(bson.D{{"level", "bad"}, {"extra", 1}}), 0)
		}
	}

	future := bson.D{{"afterClusterTime", primitive.Timestamp{T: uint32(time.Now().Unix() + 3600)}}}
	check(bson.D{{"explain", bson.D{{"find", coll.Name()}, {"readConcern", future}}}, {"maxTimeMS", 1000}}, 0)
	if !setup.IsMongoDB(t) {
		check(bson.D{{"explain", find}, {"readConcern", future}, {"maxTimeMS", 50}}, 50)
	}
}

func TestSessionReplicaClusterTime(t *testing.T) {
	t.Parallel()
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	if setup.IsMongoDB(t) {
		var hello bson.M
		require.NoError(t, db.RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
		if hello["setName"] == nil {
			t.Skip("requires replica set")
		}
	}
	_, err := coll.InsertOne(ctx, bson.D{{"_id", 1}})
	require.NoError(t, err)
	var row struct {
		Stamp primitive.Timestamp `bson:"stamp"`
	}
	require.NoError(t, coll.FindOne(ctx, bson.D{}, options.FindOne().SetProjection(bson.D{{"stamp", "$$CLUSTER_TIME"}})).Decode(&row))
	require.NotZero(t, row.Stamp.T)
	future := primitive.Timestamp{T: row.Stamp.T + 3600, I: 1}
	session, err := db.Client().StartSession(options.Session().SetCausalConsistency(false))
	require.NoError(t, err)
	defer session.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, session)
	for _, transaction := range []bool{false, true} {
		if transaction && !setup.IsMongoDB(t) && !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
			continue
		}
		read := func(target primitive.Timestamp, number int64) error {
			cmd := bson.D{{"find", coll.Name()}, {"maxTimeMS", 1000}, {"readConcern", bson.D{{"afterClusterTime", target}}}}
			if transaction {
				cmd = append(cmd, bson.E{Key: "txnNumber", Value: number}, bson.E{Key: "autocommit", Value: false}, bson.E{Key: "startTransaction", Value: true})
			}
			return db.RunCommand(tx, cmd).Err()
		}
		var ce mongo.CommandError
		require.ErrorAs(t, read(future, 101), &ce)
		require.EqualValues(t, 72, ce.Code, ce.Message)
		require.NoError(t, read(row.Stamp, 102))
		if transaction {
			require.NoError(t, db.Client().Database("admin").RunCommand(tx, bson.D{{"commitTransaction", 1}, {"txnNumber", int64(102)}, {"autocommit", false}}).Err())
		}
		require.NotNil(t, session.OperationTime())
		require.GreaterOrEqual(t, session.OperationTime().Compare(row.Stamp), 0)
		require.Less(t, session.OperationTime().Compare(future), 0)
	}
}

func TestSessionReplicaReadOnly(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transactions")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, coll := s.Ctx, s.Collection
	_, err := coll.InsertMany(ctx, []any{bson.D{{"_id", 1}}, bson.D{{"_id", 2}}})
	require.NoError(t, err)
	session, err := coll.Database().Client().StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, session)
	require.NoError(t, session.StartTransaction())
	cur, err := coll.Find(tx, bson.D{}, options.Find().SetBatchSize(1))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(tx, &rows))
	require.Len(t, rows, 2)
	require.NoError(t, session.CommitTransaction(tx))
	if setup.IsPostgreSQL(t) {
		return
	}
	for _, op := range []string{"insert", "update", "delete", "create"} {
		require.NoError(t, session.StartTransaction())
		if op != "insert" {
			require.NoError(t, coll.FindOne(tx, bson.D{}).Err())
		}
		switch op {
		case "insert":
			_, err = coll.InsertOne(tx, bson.D{{"_id", 3}})
		case "update":
			_, err = coll.UpdateMany(tx, bson.D{}, bson.D{{"$set", bson.D{{"changed", true}}}})
		case "delete":
			_, err = coll.DeleteMany(tx, bson.D{})
		case "create":
			err = coll.Database().CreateCollection(tx, "blocked")
		}
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce, op)
		require.EqualValues(t, 263, ce.Code, op)
		_ = session.AbortTransaction(tx)
	}
	n, err := coll.CountDocuments(ctx, bson.D{{"changed", bson.D{{"$exists", false}}}})
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	names, err := coll.Database().ListCollectionNames(ctx, bson.D{{"name", "blocked"}})
	require.NoError(t, err)
	require.Empty(t, names)
}

func TestSessionReplicaAtomicWrites(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) {
		t.Skip("requires native cross-database transactions")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, coll := s.Ctx, s.Collection
	client := coll.Database().Client()
	suffix := primitive.NewObjectID().Hex()
	coll = coll.Database().Collection(suffix)
	other := client.Database("other_" + suffix)
	defer other.Drop(ctx)
	second := other.Collection("second")
	log := client.Database("local").Collection("oplog.rs")
	ns := coll.Database().Name() + "." + coll.Name()
	filter := bson.D{{"$or", bson.A{bson.D{{"o.applyOps.ns", ns}}, bson.D{{"ns", bson.D{{"$in", bson.A{ns, other.Name() + ".second", other.Name() + ".$cmd"}}}}}}}}
	entries := func() []bson.M {
		t.Helper()
		cur, err := log.Find(ctx, filter, options.Find().SetSort(bson.D{{"ts", 1}}))
		require.NoError(t, err)
		var rows []bson.M
		require.NoError(t, cur.All(ctx, &rows))
		return rows
	}
	session, err := client.StartSession()
	require.NoError(t, err)
	defer session.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, session)
	for _, commit := range []bool{false, true} {
		require.NoError(t, session.StartTransaction())
		_, err = coll.InsertOne(tx, bson.D{{"_id", 1}})
		require.NoError(t, err)
		require.NoError(t, other.CreateCollection(tx, second.Name()))
		_, err = second.InsertOne(tx, bson.D{{"_id", 2}})
		require.NoError(t, err)
		_, err = coll.UpdateOne(tx, bson.D{{"_id", 1}}, bson.D{{"$set", bson.D{{"changed", true}}}})
		require.NoError(t, err)
		_, err = second.DeleteOne(tx, bson.D{{"_id", 2}})
		require.NoError(t, err)
		require.Empty(t, entries())
		require.ErrorIs(t, coll.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
		if !commit {
			require.NoError(t, session.AbortTransaction(tx))
			require.Empty(t, entries())
			require.ErrorIs(t, coll.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
			continue
		}
		require.NoError(t, session.CommitTransaction(tx))
		require.NoError(t, coll.FindOne(ctx, bson.D{{"changed", true}}).Err())
		require.ErrorIs(t, second.FindOne(ctx, bson.D{}).Err(), mongo.ErrNoDocuments)
		records := entries()
		require.Len(t, records, 1)
		record := records[0]
		require.Equal(t, "admin.$cmd", record["ns"])
		require.Equal(t, "c", record["op"])
		require.EqualValues(t, 2, record["txnNumber"])
		var lsid bson.M
		require.NoError(t, bson.Unmarshal(session.ID(), &lsid))
		require.Equal(t, lsid["id"], record["lsid"].(bson.M)["id"])
		require.Len(t, record["lsid"].(bson.M)["uid"].(primitive.Binary).Data, 32)
		require.Equal(t, bson.M{"ts": primitive.Timestamp{}, "t": int64(-1)}, record["prevOpTime"])
		var rows []bson.M
		for _, op := range record["o"].(bson.M)["applyOps"].(bson.A) {
			row := op.(bson.M)
			require.EqualValues(t, 4, row["ui"].(primitive.Binary).Subtype)
			rows = append(rows, row)
		}

		require.Len(t, rows, 5)
		require.Equal(t, "c", rows[1]["op"])
		require.Equal(t, other.Name()+".$cmd", rows[1]["ns"])
		require.Equal(t, second.Name(), rows[1]["o"].(bson.M)["create"])
		rows = append(rows[:1], rows[2:]...)
		for i, op := range []string{"i", "i", "u", "d"} {
			require.Equal(t, op, rows[i]["op"])
			require.Equal(t, []string{ns, other.Name() + ".second"}[i%2], rows[i]["ns"])
		}
		require.Equal(t, true, rows[2]["o"].(bson.M)["changed"])
		require.EqualValues(t, 1, rows[2]["o2"].(bson.M)["_id"])
		require.EqualValues(t, 2, rows[3]["o"].(bson.M)["_id"])
	}

	require.NoError(t, session.StartTransaction())
	_, err = coll.InsertOne(tx, bson.D{{"_id", 3}})
	require.NoError(t, err)
	_, err = coll.InsertOne(tx, bson.D{{"_id", 1}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	_ = session.AbortTransaction(tx)
	require.Len(t, entries(), 1)
	require.ErrorIs(t, coll.FindOne(ctx, bson.D{{"_id", 3}}).Err(), mongo.ErrNoDocuments)
}

func TestTransactionReplicaWriteConcern(t *testing.T) {
	t.Parallel()
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) && !setup.IsMongoDB(t) {
		t.Skip("requires transactions")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, c := s.Ctx, s.Collection
	db := c.Database()
	admin := db.Client().Database("admin")
	if setup.IsMongoDB(t) {
		var hello bson.M
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"hello", 1}}).Decode(&hello))
		hosts, _ := hello["hosts"].(bson.A)
		if hello["setName"] == nil || len(hosts) != 1 {
			t.Skip("requires a single-member replica set")
		}
	}
	require.NoError(t, db.CreateCollection(ctx, c.Name()))
	sess, err := db.Client().StartSession(options.Session().SetCausalConsistency(false))
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	var number int64
	for _, finish := range []string{"commitTransaction", "abortTransaction"} {
		for _, tc := range []struct {
			wc   bson.M
			code int
		}{
			{bson.M{"w": 2}, 100},
			{bson.M{"w": "region"}, 79},
			{bson.M{"w": bson.M{"dc": 1}}, 4},
			{bson.M{"wtimeout": -1}, 64},
			{bson.M{"w": 0}, 0},
			{bson.M{"w": 1.9, "wtimeout": "ignored"}, 0},
		} {
			number++
			id := bson.M{"_id": number}
			// SQLite's legacy oplog currently allows only read-only transactions.
			first := bson.D{{"insert", c.Name()}, {"documents", bson.A{id}}}
			if setup.IsSQLite(t) {
				first = bson.D{{"find", c.Name()}, {"filter", id}}
			}
			first = append(first, bson.E{"startTransaction", true}, bson.E{"txnNumber", number}, bson.E{"autocommit", false})
			require.NoError(t, db.RunCommand(tx, first).Err())
			run := func(command string, wc bson.M) error {
				return admin.RunCommand(tx, bson.D{{command, 1}, {"txnNumber", number}, {"autocommit", false}, {"writeConcern", wc}}).Err()
			}
			var ce mongo.CommandError
			require.ErrorAs(t, run(finish, bson.M{"w": false}), &ce)
			require.EqualValues(t, 9, ce.Code)
			err := run(finish, tc.wc)
			if tc.code == 0 {
				require.NoError(t, err, tc.wc)
			} else {
				var we mongo.WriteException
				require.ErrorAs(t, err, &we, tc.wc)
				require.NotNil(t, we.WriteConcernError)
				require.Equal(t, tc.code, we.WriteConcernError.Code)
			}
			if !setup.IsSQLite(t) {
				err = c.FindOne(ctx, id).Err()
				if finish == "commitTransaction" {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, mongo.ErrNoDocuments)
				}
			}
			if finish == "commitTransaction" {
				require.NoError(t, run(finish, bson.M{"w": 1}))
			} else {
				require.ErrorAs(t, run(finish, bson.M{"w": 1}), &ce)
				require.EqualValues(t, 251, ce.Code)
			}
		}
	}
}

func TestRetryableWriteSupersedesTransaction(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires local transaction support")
	}
	s := setup.SetupWithOpts(t, &setup.SetupOpts{BackendOptions: &setup.BackendOpts{ReplSetName: "integration"}})
	ctx, coll := s.Ctx, s.Collection
	db := coll.Database()
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	insert := func(n int64) bson.D {
		return bson.D{{"insert", coll.Name()}, {"documents", bson.A{bson.D{{"_id", n}}}}, {"txnNumber", n}}
	}
	first := insert(10)
	if setup.IsSQLite(t) {
		// SQLite replica mode supports read-only transactions.
		first = bson.D{{"find", coll.Name()}, {"txnNumber", int64(10)}}
	}
	start := append(first, bson.E{Key: "startTransaction", Value: true}, bson.E{Key: "autocommit", Value: false})
	require.NoError(t, db.RunCommand(tx, start).Err())
	for range 2 {
		require.NoError(t, db.RunCommand(tx, insert(11)).Err())
	}
	admin := db.Client().Database("admin")
	for _, name := range []string{"commitTransaction", "abortTransaction"} {
		var ce mongo.CommandError
		require.ErrorAs(t, admin.RunCommand(tx, bson.D{{name, 1}, {"txnNumber", int64(10)}, {"autocommit", false}}).Err(), &ce)
		require.EqualValues(t, 225, ce.Code)
	}
	require.ErrorIs(t, coll.FindOne(ctx, bson.D{{"_id", 10}}).Err(), mongo.ErrNoDocuments)
	require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", 11}}).Err())
}

func TestTransactionCommitRecovery(t *testing.T) {
	t.Parallel()
	if !setup.IsPostgreSQL(t) && !setup.IsSQLite(t) {
		t.Skip("requires persistent commit catalog")
	}
	opts := &setup.SetupOpts{}
	if setup.IsSQLite(t) {
		opts.BackendOptions = &setup.BackendOpts{SQLiteURL: "file:" + filepath.ToSlash(t.TempDir()) + "/"}
	}
	result := setup.SetupWithOpts(t, opts)
	ctx, coll := result.Ctx, result.Collection
	db := coll.Database()
	admin := db.Client().Database("admin")
	require.NoError(t, db.CreateCollection(ctx, coll.Name()))
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	tx := mongo.NewSessionContext(ctx, sess)
	var id bson.M
	require.NoError(t, bson.Unmarshal(sess.ID(), &id))
	clear := func() {
		t.Helper()
		require.NoError(t, admin.RunCommand(ctx, bson.D{{"endSessions", bson.A{id}}}).Err())
	}
	start := func(n int64) error {
		return db.RunCommand(tx, bson.D{{"insert", coll.Name()}, {"documents", bson.A{bson.D{{"_id", n}}}}, {"txnNumber", n}, {"startTransaction", true}, {"autocommit", false}}).Err()
	}
	finish := func(name string, n int64, durable bool) error {
		return admin.RunCommand(tx, bson.D{{name, 1}, {"txnNumber", n}, {"autocommit", false}, {"writeConcern", bson.D{{"w", 1}, {"j", durable}}}}).Err()
	}
	check := func(err error, code int32) {
		t.Helper()
		var ce mongo.CommandError
		require.ErrorAs(t, err, &ce)
		require.Equal(t, code, ce.Code)
	}
	require.NoError(t, start(1))
	require.NoError(t, finish("commitTransaction", 1, false))
	clear()
	require.NoError(t, finish("commitTransaction", 1, false))
	check(finish("commitTransaction", 1, true), 263)
	check(finish("abortTransaction", 1, false), 256)
	check(start(1), 256)
	require.NoError(t, start(2))
	require.NoError(t, finish("abortTransaction", 2, false))
	clear()
	check(finish("commitTransaction", 2, false), 251)
	require.NoError(t, finish("commitTransaction", 1, false))
	if setup.IsSQLite(t) || os.Getenv("TEST_POSTGRESQL_FSYNC_OFF") != "1" {
		require.NoError(t, start(3))
		require.NoError(t, finish("commitTransaction", 3, true))
		clear()
		require.NoError(t, finish("commitTransaction", 3, true))
		check(finish("commitTransaction", 1, false), 225)
		check(start(1), 225)
	}
	require.NoError(t, coll.FindOne(ctx, bson.D{{"_id", 1}}).Err())
	require.ErrorIs(t, coll.FindOne(ctx, bson.D{{"_id", 2}}).Err(), mongo.ErrNoDocuments)
}

// TestProfilerTransactions checks that aborting data changes preserves diagnostics.
func TestProfilerTransactions(t *testing.T) {
	if !setup.IsSQLite(t) && !setup.IsPostgreSQL(t) {
		t.Skip("requires transactions and capped profiler storage")
	}
	ctx, c := setup.Setup(t)
	db := c.Database()
	require.NoError(t, db.CreateCollection(ctx, c.Name()))
	sess, err := db.Client().StartSession()
	require.NoError(t, err)
	defer sess.EndSession(ctx)
	sc := mongo.NewSessionContext(ctx, sess)
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 1}, {"filter", bson.M{"command.autocommit": false}}}).Err())
	for id := 1; id <= 2; id++ {
		require.NoError(t, sess.StartTransaction())
		_, err = c.InsertOne(sc, bson.M{"_id": id, "secret": "private payload"})
		require.NoError(t, err)
		require.NoError(t, c.FindOne(sc, bson.M{"_id": id}).Err())
		if id == 1 {
			require.NoError(t, sess.AbortTransaction(sc))
		} else {
			require.NoError(t, sess.CommitTransaction(sc))
		}
	}
	require.ErrorIs(t, c.FindOne(ctx, bson.M{"_id": 1}).Err(), mongo.ErrNoDocuments)
	require.NoError(t, c.FindOne(ctx, bson.M{"_id": 2}).Err())
	// A read-only transaction completes its cursor on getMore.
	require.NoError(t, sess.StartTransaction())
	batch, err := c.Find(sc, bson.D{}, options.Find().SetBatchSize(1))
	require.NoError(t, err)
	id := batch.ID()
	require.NotZero(t, id)
	var found []bson.M
	require.NoError(t, batch.All(sc, &found))
	require.Len(t, found, 1)
	require.NoError(t, sess.CommitTransaction(sc))

	// A write error rolls back storage before the client explicitly aborts.
	require.NoError(t, sess.StartTransaction())
	_, err = c.InsertOne(sc, bson.M{"_id": 2})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	require.NoError(t, sess.AbortTransaction(sc))
	require.NoError(t, db.RunCommand(ctx, bson.D{{"profile", 0}, {"filter", "unset"}}).Err())
	cur, err := db.Collection("system.profile").Find(ctx, bson.M{}, options.Find().SetSort(bson.D{{"$natural", 1}}))
	require.NoError(t, err)
	var rows []bson.M
	require.NoError(t, cur.All(ctx, &rows))
	require.Len(t, rows, 7, "%v", rows)
	require.Equal(t, id, rows[4]["cursorid"])
	require.Equal(t, id, rows[5]["cursorid"])
	require.Equal(t, true, rows[5]["cursorExhausted"])
	require.Equal(t, "getmore", rows[5]["op"])
	require.Equal(t, rows[4]["command"].(bson.M)["txnNumber"], rows[5]["command"].(bson.M)["txnNumber"])
	require.EqualValues(t, 0, rows[6]["ninserted"])
	require.Equal(t, "insert", rows[6]["op"])
	for i := 0; i < 4; i += 2 {
		require.EqualValues(t, 1, rows[i]["ninserted"])
		require.EqualValues(t, 1, rows[i+1]["nreturned"])
		insert := rows[i]["command"].(bson.M)
		find := rows[i+1]["command"].(bson.M)
		require.Equal(t, true, insert["startTransaction"])
		require.NotContains(t, find, "startTransaction")
		require.IsType(t, int64(0), find["txnNumber"])
		require.Equal(t, insert["txnNumber"], find["txnNumber"])
		require.NotContains(t, insert, "documents")
		require.NotContains(t, find, "filter")
		require.NotContains(t, insert, "lsid")
	}
}
