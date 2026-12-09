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

//go:build ferretdb_enterprise_sql

package ferretdb_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/FerretDB/FerretDB/ferretdb"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestOracle(t *testing.T) {
	uri := os.Getenv("FERRETDB_ORACLE_URL")
	if uri == "" {
		t.Skip("set FERRETDB_ORACLE_URL to a dedicated test database")
	}
	testSQLHandler(t, &ferretdb.Config{Handler: "oracle", OracleURL: uri})
}

func TestFirebird(t *testing.T) {
	uri := os.Getenv("FERRETDB_FIREBIRD_URL")
	if uri == "" {
		t.Skip("set FERRETDB_FIREBIRD_URL to a dedicated test database")
	}
	testSQLHandler(t, &ferretdb.Config{Handler: "firebird", FirebirdURL: uri})
}

func TestHANA(t *testing.T) {
	uri := os.Getenv("FERRETDB_HANA_SQL_URL")
	if uri == "" {
		t.Skip("set FERRETDB_HANA_SQL_URL to a dedicated test database")
	}
	testSQLHandler(t, &ferretdb.Config{Handler: "hana-sql", HANASQLURL: uri})
}

func TestSQLServer(t *testing.T) {
	uri := os.Getenv("FERRETDB_SQLSERVER_URL")
	if uri == "" {
		t.Skip("set FERRETDB_SQLSERVER_URL to a dedicated test database")
	}
	testSQLHandler(t, &ferretdb.Config{Handler: "sqlserver", SQLServerURL: uri})
}

func testSQLHandler(t *testing.T, config *ferretdb.Config) {
	t.Helper()

	config.Listener.TCP = "127.0.0.1:0"
	f, err := ferretdb.New(config)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	client, err := mongo.Connect(options.Client().ApplyURI(f.MongoDBURI()))
	require.NoError(t, err)
	db := client.Database("ferret_test_" + uuid.NewString())
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, db.Drop(cleanup))
		require.NoError(t, client.Disconnect(cleanup))
	})

	c := db.Collection("documents")
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "stage", Value: 1}}})
	require.NoError(t, err)
	indexes, err := c.Indexes().ListSpecifications(ctx)
	require.NoError(t, err)
	require.Len(t, indexes, 2)

	_, err = c.InsertMany(ctx, []any{
		bson.M{"_id": "a", "stage": "open", "tags": []string{"hot", "new"}},
		bson.M{"_id": "b", "stage": "done"},
	})
	require.NoError(t, err)

	filter := bson.M{"tags": bson.M{"$in": []string{"hot"}}, "stage": "open"}
	var doc bson.M
	require.NoError(t, c.FindOne(ctx, filter).Decode(&doc))
	require.Equal(t, "a", doc["_id"])

	update, err := c.UpdateOne(ctx, filter, bson.M{"$set": bson.M{"stage": "done"}})
	require.NoError(t, err)
	require.EqualValues(t, 1, update.ModifiedCount)
	count, err := c.CountDocuments(ctx, bson.M{"stage": "done"})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)

	require.NoError(t, c.Indexes().DropOne(ctx, "stage_1"))
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "stage", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)

	_, err = c.UpdateOne(ctx, bson.M{"_id": "a"}, bson.M{"$set": bson.M{"account": bson.M{"code": "first"}}})
	require.NoError(t, err)
	_, err = c.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "account.code", Value: 1}},
		Options: options.Index().SetUnique(true),
	})
	require.NoError(t, err)
	_, err = c.InsertOne(ctx, bson.M{"_id": "c", "account": bson.M{"code": "first"}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
	_, err = c.UpdateOne(ctx, bson.M{"_id": "b"}, bson.M{"$set": bson.M{"account.code": "first"}})
	require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)

	deleted, err := c.DeleteOne(ctx, bson.M{"_id": "a"})
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted.DeletedCount)
	_, err = c.InsertOne(ctx, bson.M{"_id": "c", "account": bson.M{"code": "first"}})
	require.NoError(t, err)
	// The collection lock and database constraint must arbitrate concurrent
	// clients attempting to claim the same unique key.
	results := make(chan error, 2)
	for _, id := range []string{"parallel-one", "parallel-two"} {
		go func() {
			_, err := c.InsertOne(ctx, bson.M{"_id": id, "account": bson.M{"code": "contended"}})
			results <- err
		}()
	}
	var succeeded, rejected int
	for range 2 {
		err := <-results
		if err == nil {
			succeeded++
		} else {
			require.True(t, mongo.IsDuplicateKeyError(err), "%v", err)
			rejected++
		}
	}
	require.Equal(t, 1, succeeded)
	require.Equal(t, 1, rejected)
	require.NoError(t, c.Indexes().DropOne(ctx, "account.code_1"))
	_, err = c.InsertOne(ctx, bson.M{"_id": "d", "account": bson.M{"code": "first"}})
	require.NoError(t, err)

	boards := db.Collection("boards")
	_, err = boards.InsertMany(ctx, []any{
		bson.M{"_id": "actual", "members": bson.A{bson.M{"userId": "member", "isActive": true}}},
		bson.M{"_id": "different-elements", "members": bson.A{
			bson.M{"userId": "member", "isActive": false}, bson.M{"userId": "someone-else", "isActive": true},
		}},
		bson.M{"_id": "other", "members": bson.A{bson.M{"userId": "someone-else", "isActive": true}}},
	})
	require.NoError(t, err)
	for _, field := range []string{"members.userId", "members.isActive"} {
		_, err = boards.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: field, Value: 1}}})
		require.NoError(t, err)
	}

	member := bson.M{"members": bson.M{"$elemMatch": bson.M{"userId": "member", "isActive": true}}}
	count, err = boards.CountDocuments(ctx, member)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.NoError(t, boards.FindOne(ctx, member).Decode(&doc))
	require.Equal(t, "actual", doc["_id"])

	dotted := bson.M{"members.userId": bson.M{"$in": bson.A{"member"}}}
	count, err = boards.CountDocuments(ctx, dotted)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	_, err = boards.UpdateOne(ctx, bson.M{"_id": "other"}, bson.M{"$push": bson.M{
		"members": bson.M{"userId": "member", "isActive": true},
	}})
	require.NoError(t, err)
	count, err = boards.CountDocuments(ctx, member)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
}
