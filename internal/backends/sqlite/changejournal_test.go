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

package sqlite

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/decorators/oplog"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestChangeJournalCommittedMutations(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := "file:" + t.TempDir() + "/"
	logger := testutil.Logger(t)
	open := func() backends.Backend {
		return oplog.NewBackend(must.NotFail(NewBackend(&NewBackendParams{
			URI: uri, L: logger, P: must.NotFail(state.NewProvider("")), BatchSize: 1,
		})), logger)
	}
	backend := open()
	t.Cleanup(func() { backend.Close() })
	db := must.NotFail(backend.Database("journal"))
	collection := must.NotFail(db.Collection("items"))
	d := func(id string, value int32) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "value", value))
	}
	_, err := collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{d("existing", 0)}})
	require.NoError(t, err)
	journal, err := collection.(backends.ChangeJournalCollection).OpenChangeJournal(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, journal.CollectionID())
	require.Zero(t, journal.Position())

	_, err = collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{d("rolled-back", 1), d("existing", 2)}})
	require.Error(t, err)
	require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID))
	batch, err := journal.Read(ctx, 0, 100)
	require.NoError(t, err)
	require.Empty(t, batch.Records, "the first insert in the failed transaction must leave no event")
	require.Zero(t, batch.Latest)

	count, err := collection.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	require.EqualValues(t, 1, count.Count, "the failed batch must roll back its document as well")

	_, err = collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{d("live", 1)}})
	require.NoError(t, err)
	_, err = collection.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{d("live", 2), d("absent", 1)}})
	require.NoError(t, err)
	_, err = collection.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{d("live", 2)}})
	require.NoError(t, err)
	_, err = collection.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{"live", "absent"}})
	require.NoError(t, err)

	page, err := journal.Read(ctx, 0, 1)
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	insert := page.Records[0]
	require.Equal(t, "insert", insert.Operation)
	require.Nil(t, insert.Before)
	require.Equal(t, int32(1), must.NotFail(insert.After.Get("value")))
	require.NotZero(t, insert.WallTime)
	require.NotZero(t, insert.ClusterTime)
	require.Equal(t, insert.Sequence, page.Earliest)
	require.Greater(t, page.Latest, page.Earliest)

	id := journal.CollectionID()
	backend.Close()
	backend = open()
	db = must.NotFail(backend.Database("journal"))
	collection = must.NotFail(db.Collection("items"))
	journal, err = collection.(backends.ChangeJournalCollection).OpenChangeJournal(ctx)
	require.NoError(t, err)
	require.Equal(t, id, journal.CollectionID())
	require.Equal(t, page.Latest, journal.Position())
	batch, err = journal.Read(ctx, insert.Sequence, 100)
	require.NoError(t, err)
	require.Len(t, batch.Records, 2, "missing documents and no-op updates must leave no events")
	update, deleteEvent := batch.Records[0], batch.Records[1]
	require.Greater(t, update.ClusterTime, insert.ClusterTime)
	require.Greater(t, deleteEvent.ClusterTime, update.ClusterTime)
	require.Equal(t, "update", update.Operation)
	require.Equal(t, int32(1), must.NotFail(update.Before.Get("value")))
	require.Equal(t, int32(2), must.NotFail(update.After.Get("value")))
	require.Equal(t, "delete", deleteEvent.Operation)
	require.Equal(t, "live", must.NotFail(deleteEvent.Before.Get("_id")))
	require.Nil(t, deleteEvent.After)
	require.Equal(t, page.Latest, deleteEvent.Sequence)

	_, err = collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{d("after-reopen", 3)}})
	require.NoError(t, err)
	reopened, err := journal.Read(ctx, deleteEvent.Sequence, 1)
	require.NoError(t, err)
	require.Len(t, reopened.Records, 1)
	require.Greater(t, reopened.Records[0].ClusterTime, deleteEvent.ClusterTime)

	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "items"}))
	terminal, err := journal.Read(ctx, reopened.Latest, 100)
	require.NoError(t, err)
	require.True(t, terminal.Retired)
	require.Len(t, terminal.Records, 2)
	require.Equal(t, "drop", terminal.Records[0].Operation)
	require.Equal(t, "invalidate", terminal.Records[1].Operation)
	backend.Close()
	backend = open()
	db = must.NotFail(backend.Database("journal"))
	collection = must.NotFail(db.Collection("items"))
	archive, successor, err := collection.(backends.ChangeJournalArchive).OpenArchivedChangeJournal(ctx, id)
	require.NoError(t, err)
	require.NotEmpty(t, successor)
	replayed, err := archive.Read(ctx, reopened.Latest, 100)
	require.NoError(t, err)
	require.Equal(t, terminal, replayed)
	_, err = collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{d("new-incarnation", 0)}})
	require.NoError(t, err)
	recreated, err := collection.(backends.ChangeJournalCollection).OpenChangeJournal(ctx)
	require.NoError(t, err)
	require.Equal(t, successor, recreated.CollectionID())
	require.EqualValues(t, 2, recreated.Position())

	for i := 0; i < backends.RetiredChangeJournalLimit; i++ {
		require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "items"}))
		if i+1 < backends.RetiredChangeJournalLimit {
			_, err = collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{d("recreated", 0)}})
			require.NoError(t, err)
		}
	}
	expired, _, err := collection.(backends.ChangeJournalArchive).OpenArchivedChangeJournal(ctx, id)
	require.NoError(t, err)
	require.Nil(t, expired)
}

func TestDatabaseChangeJournalPersistsAcrossRestart(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := "file:" + t.TempDir() + "/"
	logger := testutil.Logger(t)
	open := func() backends.Backend {
		return must.NotFail(NewBackend(&NewBackendParams{
			URI: uri, L: logger, P: must.NotFail(state.NewProvider("")), BatchSize: 1,
		}))
	}
	doc := func(id string) *types.Document {
		return must.NotFail(types.NewDocument("_id", id))
	}

	backend := open()
	t.Cleanup(func() { backend.Close() })
	db := must.NotFail(backend.Database("journal"))
	journal, err := db.(backends.ChangeJournalDatabase).OpenDatabaseChangeJournal(ctx)
	require.NoError(t, err)
	require.Zero(t, journal.Position())
	id := journal.CollectionID()

	first := must.NotFail(db.Collection("first"))
	_, err = first.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("committed")}})
	require.NoError(t, err)
	_, err = first.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("rolled-back"), doc("committed")}})
	require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)

	page, err := journal.Read(ctx, 0, 100)
	require.NoError(t, err)
	require.Len(t, page.Records, 2)
	require.Equal(t, "create", page.Records[0].Operation)
	require.Equal(t, "insert", page.Records[1].Operation)
	require.Equal(t, "first", page.Records[1].Collection)
	token := page.Latest

	second := must.NotFail(db.Collection("second"))
	pending, err := second.(backends.ChangeJournalCollection).OpenChangeJournal(ctx)
	require.NoError(t, err)
	require.Zero(t, pending.Position())

	backend.Close()
	backend = open()
	db = must.NotFail(backend.Database("journal"))
	second = must.NotFail(db.Collection("second"))
	_, err = second.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("after-restart")}})
	require.NoError(t, err)
	journal, err = db.(backends.ChangeJournalDatabase).OpenDatabaseChangeJournal(ctx)
	require.NoError(t, err)
	require.Equal(t, id, journal.CollectionID())
	require.Equal(t, token+2, journal.Position())

	page, err = journal.Read(ctx, token, 100)
	require.NoError(t, err)
	require.Len(t, page.Records, 2)
	require.Equal(t, "create", page.Records[0].Operation)
	require.Equal(t, "insert", page.Records[1].Operation)
	require.Equal(t, "second", page.Records[1].Collection)
	require.Equal(t, "after-restart", must.NotFail(page.Records[1].After.Get("_id")))

	active, err := second.(backends.ChangeJournalCollection).OpenChangeJournal(ctx)
	require.NoError(t, err)
	require.Equal(t, pending.CollectionID(), active.CollectionID())
	require.EqualValues(t, 2, active.Position())
	firstEvent, err := active.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, firstEvent.Records, 2)
	require.Equal(t, "create", firstEvent.Records[0].Operation)
	require.Equal(t, "after-restart", must.NotFail(firstEvent.Records[1].After.Get("_id")))

}

func TestTransactionCollectionMutations(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	logger := testutil.Logger(t)
	backend := oplog.NewBackend(must.NotFail(NewBackend(&NewBackendParams{
		URI: "file:" + t.TempDir() + "/", L: logger, P: must.NotFail(state.NewProvider("")), BatchSize: 1,
	})), logger)
	t.Cleanup(func() { backend.Close() })
	db := must.NotFail(backend.Database("journal"))
	first := must.NotFail(db.Collection("first"))
	second := must.NotFail(db.Collection("second"))

	insert := func(ctx context.Context, collection backends.Collection, id string) {
		t.Helper()
		doc := must.NotFail(types.NewDocument("_id", id))
		_, err := collection.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
		require.NoError(t, err)
	}
	for _, collection := range []backends.Collection{first, second} {
		insert(ctx, collection, "existing")
	}
	journal, err := first.(backends.ChangeJournalCollection).OpenChangeJournal(ctx)
	require.NoError(t, err)
	position := journal.Position()

	for _, commit := range []bool{false, true} {
		tx, err := db.(backends.TransactionDatabase).BeginTransaction(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })
		txCtx := tx.Context(ctx)
		for _, collection := range []backends.Collection{first, second} {
			insert(txCtx, collection, "pending")
			count, err := collection.CountAll(txCtx, new(backends.CountAllParams))
			require.NoError(t, err)
			require.EqualValues(t, 2, count.Count)
			count, err = collection.CountAll(ctx, new(backends.CountAllParams))
			require.NoError(t, err)
			require.EqualValues(t, 1, count.Count)
		}
		before, err := journal.Read(ctx, position, 10)
		require.NoError(t, err)
		require.Empty(t, before.Records)
		if commit {
			require.NoError(t, tx.Commit())
		} else {
			require.NoError(t, tx.Rollback())
		}
		expected := 0
		if commit {
			expected = 1
		}
		after, err := journal.Read(ctx, position, 10)
		require.NoError(t, err)
		require.Len(t, after.Records, expected)
		for _, collection := range []backends.Collection{first, second} {
			count, err := collection.CountAll(ctx, new(backends.CountAllParams))
			require.NoError(t, err)
			require.EqualValues(t, 1+expected, count.Count)
		}
	}
}

func TestChangeJournalDeployment(t *testing.T) {
	t.Parallel()
	t.Run("file", func(t *testing.T) { checkDeployment(t, false) })
	t.Run("memory", func(t *testing.T) { checkDeployment(t, true) })
}

func checkDeployment(t *testing.T, memory bool) {
	ctx := testutil.Ctx(t)
	uri := "file:" + t.TempDir() + "/"
	if memory {
		uri += "?mode=memory"
	}
	open := func() backends.Backend {
		return must.NotFail(NewBackend(&NewBackendParams{URI: uri, L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1}))
	}
	owner := open()
	t.Cleanup(func() { owner.Close() })
	watch := func() backends.ChangeJournal {
		admin := must.NotFail(owner.Database("admin"))
		return must.NotFail(admin.(backends.DeploymentChangeJournal).OpenDeploymentChangeJournal(ctx))
	}
	db := must.NotFail(owner.Database("first"))
	items := must.NotFail(db.Collection("items"))
	insert := func(ctx context.Context, c backends.Collection, id string) error {
		_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{must.NotFail(types.NewDocument("_id", id))}})
		return err
	}
	require.NoError(t, insert(ctx, items, "before"))
	second := owner
	if !memory {
		second = open()
		defer second.Close()
	}
	other := must.NotFail(must.NotFail(second.Database("second")).Collection("items"))
	require.NoError(t, insert(ctx, other, "before"))
	deployment := watch()
	require.Zero(t, deployment.Position())
	identity := deployment.CollectionID()
	for _, system := range []string{"admin", "config", "local"} {
		c := must.NotFail(must.NotFail(owner.Database(system)).Collection("internal"))
		require.NoError(t, insert(ctx, c, "ignored"))
	}
	tx, err := db.(backends.TransactionDatabase).BeginTransaction(ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	require.NoError(t, insert(tx.Context(ctx), items, "rollback"))
	require.Empty(t, must.NotFail(deployment.Read(ctx, 0, 10)).Records)
	require.NoError(t, tx.Rollback())
	local := must.NotFail(items.(backends.ChangeJournalCollection).OpenChangeJournal(ctx))
	require.NoError(t, insert(ctx, items, "one"))
	page := must.NotFail(deployment.Read(ctx, 0, 10))
	require.Len(t, page.Records, 1)
	require.Equal(t, "first", page.Records[0].Database)
	require.Equal(t, must.NotFail(local.Read(ctx, 0, 1)).Records[0].ClusterTime, page.Records[0].ClusterTime)
	if !memory {
		owner.Close()
	} else {
		isolated := open()
		defer isolated.Close()
		admin := must.NotFail(isolated.Database("admin"))
		journal := must.NotFail(admin.(backends.DeploymentChangeJournal).OpenDeploymentChangeJournal(ctx))
		require.NotEqual(t, identity, journal.CollectionID())
		require.Zero(t, journal.Position())
	}
	require.NoError(t, insert(ctx, other, "offline"))
	if !memory {
		owner = open()
	}
	deployment = watch()
	require.Equal(t, identity, deployment.CollectionID())
	replay := must.NotFail(deployment.Read(ctx, page.Latest, 10))
	require.Len(t, replay.Records, 1)
	require.Equal(t, "second", replay.Records[0].Database)
	require.Greater(t, replay.Records[0].ClusterTime, page.Records[0].ClusterTime)
	items = must.NotFail(must.NotFail(owner.Database("first")).Collection("items"))
	errors := make(chan error, 2)
	for _, c := range []backends.Collection{items, other} {
		go func() {
			for _, id := range []string{"a", "b", "c", "d"} {
				if err := insert(ctx, c, id); err != nil {
					errors <- err
					return
				}
			}
			errors <- nil
		}()
	}
	firstErr, secondErr := <-errors, <-errors
	require.NoError(t, firstErr)
	require.NoError(t, secondErr)
	concurrent := must.NotFail(deployment.Read(ctx, replay.Latest, 10))
	require.Len(t, concurrent.Records, 8)
	prev := replay.Records[0].ClusterTime
	for _, record := range concurrent.Records {
		require.Greater(t, record.ClusterTime, prev)
		prev = record.ClusterTime
	}
}

func TestTransactionDurability(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"wal", "delete", "memory", "off"} {
		t.Run(mode, func(t *testing.T) {
			ctx := testutil.Ctx(t)
			path := t.TempDir() + "/test.sqlite"
			if mode == "memory" {
				path = ":memory:"
			}
			raw, err := sql.Open("sqlite", path)
			require.NoError(t, err)
			raw.SetMaxOpenConns(1)
			db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
			defer db.Close()
			_, err = raw.ExecContext(ctx, "PRAGMA journal_mode="+mode)
			require.NoError(t, err)
			_, err = raw.ExecContext(ctx, "PRAGMA synchronous=NORMAL")
			require.NoError(t, err)
			restored := func() {
				t.Helper()
				require.Zero(t, raw.Stats().InUse)
				var level int
				require.NoError(t, raw.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&level))
				require.Equal(t, 1, level)
			}
			for _, commit := range []bool{false, true} {
				tx, err := beginSQLiteTransaction(ctx, db, nil)
				require.NoError(t, err)
				err = tx.(backends.DurableTransaction).RequireDurableCommit(ctx)
				if mode == "memory" || mode == "off" {
					require.ErrorIs(t, err, backends.ErrDurableCommitUnsupported)
				} else {
					require.NoError(t, err)
				}
				if commit {
					require.NoError(t, tx.Commit())
				} else {
					require.NoError(t, tx.Rollback())
				}
				restored()
			}
			failure := errors.New("enlistment failed")
			db.OnBegin = func(context.Context, *fsql.Tx) (func() error, error) { return nil, failure }
			_, err = beginSQLiteTransaction(ctx, db, nil)
			require.ErrorIs(t, err, failure)
			restored()
		})
	}
}

func TestTransactionEmptyDatabase(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	root := t.TempDir()
	backend := must.NotFail(NewBackend(&NewBackendParams{
		URI: "file:" + root + "/", L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1,
	}))
	t.Cleanup(func() { backend.Close() })
	db := must.NotFail(backend.Database("missing"))
	coll := must.NotFail(db.Collection("items"))
	tx := must.NotFail(db.(backends.TransactionDatabase).BeginTransaction(ctx))
	bound := tx.Context(ctx)
	count, err := coll.CountAll(bound, new(backends.CountAllParams))
	require.NoError(t, err)
	require.Zero(t, count.Count)
	require.Empty(t, must.NotFail(os.ReadDir(root)))
	// A concurrent creator must not change this transaction's empty snapshot.
	doc := must.NotFail(types.NewDocument("_id", int32(1)))
	_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
	require.NoError(t, err)
	count, err = coll.CountAll(bound, new(backends.CountAllParams))
	require.NoError(t, err)
	require.Zero(t, count.Count)
	require.ErrorIs(t, tx.(backends.WriteTransaction).PrepareWrite(ctx), backends.ErrTransactionsUnsupported)
	require.NoError(t, tx.Commit())
	count, err = coll.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	require.EqualValues(t, 1, count.Count)
}

func TestTransactionEmptyDatabaseReopen(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	root := t.TempDir()
	open := func() backends.Backend {
		return must.NotFail(NewBackend(&NewBackendParams{
			URI: "file:" + root + "/", L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1,
		}))
	}
	backend := open()
	defer func() { backend.Close() }()
	visible := func(want int) {
		t.Helper()
		res, err := backend.ListDatabases(ctx, &backends.ListDatabasesParams{Name: "pending"})
		require.NoError(t, err)
		require.Len(t, res.Databases, want)
	}
	for _, commit := range []bool{false, true} {
		db := must.NotFail(backend.Database("pending"))
		coll := must.NotFail(db.Collection("items"))
		tx := must.NotFail(db.(backends.TransactionDatabase).BeginTransaction(ctx))
		if lazy, ok := tx.(backends.WriteTransaction); ok {
			require.NoError(t, lazy.PrepareWrite(ctx))
		}
		doc := must.NotFail(types.NewDocument("_id", int32(1)))
		_, err := coll.InsertAll(tx.Context(ctx), &backends.InsertAllParams{Docs: []*types.Document{doc}})
		require.NoError(t, err)
		visible(0)
		if commit {
			require.NoError(t, tx.Commit())
		} else {
			require.NoError(t, tx.Rollback())
		}
		backend.Close()
		backend = open()
		if commit {
			visible(1)
		} else {
			visible(0)
		}
	}
	db := must.NotFail(backend.Database("pending"))
	coll := must.NotFail(db.Collection("items"))
	count, err := coll.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	require.EqualValues(t, 1, count.Count)
}

// Exercise the actual commit and connection cleanup of each linked driver.
func TestTransactionDurabilityBusy(t *testing.T) {
	for _, driver := range sql.Drivers() {
		if driver != "sqlite" && driver != "sqlite3" {
			continue
		}
		t.Run(driver, func(t *testing.T) {
			ctx := testutil.Ctx(t)
			file := t.TempDir() + "/busy.sqlite"
			raw, err := sql.Open(driver, file)
			require.NoError(t, err)
			raw.SetMaxOpenConns(1)
			db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
			defer db.Close()
			for _, stmt := range []string{"PRAGMA journal_mode=DELETE", "PRAGMA busy_timeout=10", "CREATE TABLE items (id INTEGER PRIMARY KEY)", "INSERT INTO items VALUES(1)"} {
				_, err = raw.ExecContext(ctx, stmt)
				require.NoError(t, err)
			}
			_, err = raw.ExecContext(ctx, "INSERT INTO items VALUES(1)")
			require.Error(t, err)
			require.NotErrorIs(t, transactionConflict(err), backends.ErrTransactionConflict)
			other, err := sql.Open(driver, file)
			require.NoError(t, err)
			defer other.Close()
			reader, err := other.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer reader.Rollback()
			var count int
			require.NoError(t, reader.QueryRowContext(ctx, "SELECT count(*) FROM items").Scan(&count))
			tx, err := beginSQLiteTransaction(ctx, db, nil)
			require.NoError(t, err)
			_, err = db.ExecContext(tx.Context(ctx), "INSERT INTO items VALUES(2)")
			require.NoError(t, err)
			require.ErrorIs(t, tx.Commit(), backends.ErrTransactionConflict)
			require.Zero(t, raw.Stats().InUse)
			require.NoError(t, reader.Rollback())
			require.NoError(t, raw.QueryRowContext(ctx, "SELECT count(*) FROM items").Scan(&count))
			require.Equal(t, 1, count)
			_, err = raw.ExecContext(ctx, "INSERT INTO items VALUES(2)")
			require.NoError(t, err)
		})
	}
}

func TestTransactionDurabilityConstraint(t *testing.T) {
	for _, driver := range sql.Drivers() {
		if driver != "sqlite" && driver != "sqlite3" {
			continue
		}
		t.Run(driver, func(t *testing.T) {
			ctx := testutil.Ctx(t)
			raw, err := sql.Open(driver, t.TempDir()+"/constraint.sqlite")
			require.NoError(t, err)
			raw.SetMaxOpenConns(1)
			db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
			defer db.Close()
			for _, q := range []string{
				"PRAGMA foreign_keys=ON",
				"CREATE TABLE parent (id INTEGER PRIMARY KEY)",
				"CREATE TABLE child (id INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED)",
			} {
				_, err = raw.ExecContext(ctx, q)
				require.NoError(t, err)
			}
			tx, err := beginSQLiteTransaction(ctx, db, nil)
			require.NoError(t, err)
			_, err = db.ExecContext(tx.Context(ctx), "INSERT INTO child VALUES (1)")
			require.NoError(t, err)
			err = tx.Commit()
			require.ErrorIs(t, err, backends.ErrCommitRejected)
			require.NotErrorIs(t, err, backends.ErrTransactionConflict)
			require.NotErrorIs(t, err, backends.ErrCommitResultUnknown)
			require.Zero(t, raw.Stats().InUse)
			var n int
			require.NoError(t, raw.QueryRowContext(ctx, "SELECT count(*) FROM child").Scan(&n))
			require.Zero(t, n)
			_, err = raw.ExecContext(ctx, "INSERT INTO parent VALUES (1)")
			require.NoError(t, err)
			_, err = raw.ExecContext(ctx, "INSERT INTO child VALUES (1)")
			require.NoError(t, err)
		})
	}
}

// Bound capacity inside a scratch database. Never exhaust the host disk.
func TestTransactionDurabilityFull(t *testing.T) {
	for _, driver := range sql.Drivers() {
		if driver != "sqlite" && driver != "sqlite3" {
			continue
		}
		t.Run(driver, func(t *testing.T) {
			ctx := testutil.Ctx(t)
			for _, path := range []string{t.TempDir() + "/full.sqlite", ":memory:"} {
				raw, err := sql.Open(driver, path)
				require.NoError(t, err)
				raw.SetMaxOpenConns(1)
				db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
				defer db.Close()
				_, err = raw.ExecContext(ctx, "CREATE TABLE items (data BLOB)")
				require.NoError(t, err)
				_, err = raw.ExecContext(ctx, "PRAGMA max_page_count=2")
				require.NoError(t, err)
				var full error
				db.OnBegin = func(ctx context.Context, tx *fsql.Tx) (func() error, error) {
					return func() error {
						_, full = tx.ExecContext(ctx, "INSERT INTO items VALUES (zeroblob(1048576))")
						return full
					}, nil
				}
				tx, err := beginSQLiteTransaction(ctx, db, nil)
				require.NoError(t, err)
				_, err = db.ExecContext(tx.Context(ctx), "INSERT INTO items VALUES (1)")
				require.NoError(t, err)
				err = tx.Commit()
				require.ErrorIs(t, err, backends.ErrOutOfDiskSpace)
				require.NotErrorIs(t, err, backends.ErrCommitResultUnknown)
				require.ErrorIs(t, commitError(true, full), backends.ErrCommitResultUnknown)
				if path != ":memory:" {
					require.Zero(t, raw.Stats().OpenConnections)
				}
				var count int
				require.NoError(t, raw.QueryRowContext(ctx, "SELECT count(*) FROM items").Scan(&count))
				require.Zero(t, count)
				_, err = raw.ExecContext(ctx, "INSERT INTO items VALUES (2)")
				require.NoError(t, err)
			}
		})
	}
}

func TestTransactionDurabilityJournalIO(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires renaming an open rollback journal")
	}
	for _, driver := range sql.Drivers() {
		if driver != "sqlite" && driver != "sqlite3" {
			continue
		}
		t.Run(driver, func(t *testing.T) {
			ctx := testutil.Ctx(t)
			path := t.TempDir() + "/journal.sqlite"
			raw, err := sql.Open(driver, path)
			require.NoError(t, err)
			raw.SetMaxOpenConns(1)
			db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
			defer db.Close()
			_, err = raw.ExecContext(ctx, "PRAGMA journal_mode=DELETE")
			require.NoError(t, err)
			_, err = raw.ExecContext(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY)")
			require.NoError(t, err)
			tx, err := beginSQLiteTransaction(ctx, db, nil)
			require.NoError(t, err)
			_, err = db.ExecContext(tx.Context(ctx), "INSERT INTO items VALUES (1)")
			require.NoError(t, err)
			// Prevent unlinking the journal during COMMIT in this disposable database.
			journal := path + "-journal"
			require.NoError(t, os.Rename(journal, journal+".saved"))
			require.NoError(t, os.Mkdir(journal, 0700))
			err = tx.Commit()
			require.ErrorIs(t, err, backends.ErrCommitResultUnknown)
			require.NotErrorIs(t, err, backends.ErrTransactionConflict)
			require.Zero(t, raw.Stats().OpenConnections)
			// Undo only the fault injected above. Let SQLite recover on reopen.
			require.NoError(t, os.Remove(journal))
			require.NoError(t, os.Rename(journal+".saved", journal))
			var integrity string
			require.NoError(t, raw.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity))
			require.Equal(t, "ok", integrity)
			tx, err = beginSQLiteTransaction(ctx, db, nil)
			require.NoError(t, err)
			_, err = db.ExecContext(tx.Context(ctx), "INSERT INTO items VALUES (2)")
			require.NoError(t, err)
			require.NoError(t, tx.Commit())
			var count int
			require.NoError(t, raw.QueryRowContext(ctx, "SELECT count(*) FROM items WHERE id=2").Scan(&count))
			require.Equal(t, 1, count)
		})
	}
}

func TestTransactionDurabilityRecovery(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	root := t.TempDir()
	open := func() backends.Backend {
		return must.NotFail(NewBackend(&NewBackendParams{URI: "file:" + root + "/", L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1}))
	}
	b := open()
	defer func() { b.Close() }()
	key := backends.CommitIdentity{ID: [16]byte{1}, User: [32]byte{2}, Number: 4}
	begin := func(name string) (backends.Transaction, error) {
		db := must.NotFail(b.Database(name))
		return db.(backends.TransactionDatabase).BeginTransaction(backends.WithCommitIdentity(ctx, key))
	}
	write := func(name string, commit bool) {
		t.Helper()
		tx := must.NotFail(begin(name))
		if lazy, ok := tx.(backends.WriteTransaction); ok {
			require.NoError(t, lazy.PrepareWrite(ctx))
		}
		coll := must.NotFail(must.NotFail(b.Database(name)).Collection("items"))
		doc := must.NotFail(types.NewDocument("_id", key.Number))
		_, err := coll.InsertAll(tx.Context(ctx), &backends.InsertAllParams{Docs: []*types.Document{doc}})
		require.NoError(t, err)
		if commit {
			if key.Number == 4 {
				require.NoError(t, tx.(backends.DurableTransaction).RequireDurableCommit(ctx))
			}
			require.NoError(t, tx.Commit())
		} else {
			require.NoError(t, tx.Rollback())
		}
		b.Close()
		b = open()
	}
	check := func(want int64, durable bool) {
		t.Helper()
		catalog, ok := b.(backends.SessionCatalogBackend).SessionCatalog().(backends.CommitCatalog)
		require.True(t, ok)
		n, d, found, err := catalog.LastCommit(ctx, key)
		require.NoError(t, err)
		require.Equal(t, want != 0, found)
		require.Equal(t, want, n)
		require.Equal(t, durable, d)
	}
	write("alpha", true)
	check(4, true)
	key.User[0]++
	check(0, false)
	key.User[0]--
	_, err := begin("beta")
	require.ErrorIs(t, err, backends.ErrAlreadyCommitted)
	key.Number++
	write("alpha", false)
	check(4, true)
	write("beta", true)
	check(5, false)
	key.Number--
	_, err = begin("alpha")
	require.ErrorIs(t, err, backends.ErrOlderTransaction)
	key.Number = 6
	read := must.NotFail(begin("alpha"))
	require.NoError(t, read.Commit())
	check(5, false)
	catalog := b.(backends.SessionCatalogBackend).SessionCatalog()
	db := catalog.(*backend).r.DatabaseGetExisting(ctx, "beta")
	_, err = db.ExecContext(ctx, "CREATE TRIGGER reject_marker BEFORE INSERT ON "+commitTable+" BEGIN SELECT RAISE(ABORT,'reject marker'); END")
	require.NoError(t, err)
	tx := must.NotFail(begin("beta"))
	coll := must.NotFail(must.NotFail(b.Database("beta")).Collection("items"))
	doc := must.NotFail(types.NewDocument("_id", key.Number))
	_, err = coll.InsertAll(tx.Context(ctx), &backends.InsertAllParams{Docs: []*types.Document{doc}})
	require.NoError(t, err)
	require.ErrorIs(t, tx.Commit(), backends.ErrCommitRejected)
	count, err := coll.CountAll(ctx, new(backends.CountAllParams))
	require.NoError(t, err)
	require.EqualValues(t, 1, count.Count)
	check(5, false)

	cutoff := time.Now().Add(time.Hour)
	record := backends.SessionRecord{User: key.User, ID: key.ID, LastUse: cutoff}
	require.NoError(t, catalog.RefreshSessions(ctx, []backends.SessionRecord{record}, cutoff))
	check(5, false)
	require.NoError(t, catalog.RefreshSessions(ctx, nil, cutoff.Add(time.Hour)))
	check(0, false)
}

func TestTransactionDurabilityOrdering(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	root, child := os.LookupEnv("FERRETDB_TEST_COMMIT_LOCK_DIR")
	if !child {
		root = t.TempDir()
	}
	open := func() backends.Backend {
		b := must.NotFail(NewBackend(&NewBackendParams{URI: "file:" + root + "/", L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1}))
		t.Cleanup(b.Close)
		return b
	}
	left := open()
	key := backends.CommitIdentity{ID: [16]byte{1}, User: [32]byte{2}}
	start := func(b backends.Backend, name string, n int64) backends.Transaction {
		t.Helper()
		key.Number = n
		db := must.NotFail(b.Database(name))
		tx := must.NotFail(db.(backends.TransactionDatabase).BeginTransaction(backends.WithCommitIdentity(ctx, key)))
		if lazy, ok := tx.(backends.WriteTransaction); ok {
			require.NoError(t, lazy.PrepareWrite(ctx))
		}
		coll := must.NotFail(db.Collection("items"))
		doc := must.NotFail(types.NewDocument("_id", n))
		_, err := coll.InsertAll(tx.Context(ctx), &backends.InsertAllParams{Docs: []*types.Document{doc}})
		require.NoError(t, err)
		return tx
	}
	if child {
		pending := start(left, "beta", 5)
		_, err := os.Stdout.WriteString("ready\n")
		require.NoError(t, err)
		_, err = io.ReadFull(os.Stdin, make([]byte, 1))
		require.NoError(t, err)
		require.ErrorIs(t, pending.Commit(), backends.ErrTransactionConflict)
		return
	}
	right := open()
	a, b := start(left, "alpha", 1), start(right, "beta", 1)
	require.NoError(t, a.Commit())
	require.ErrorIs(t, b.Commit(), backends.ErrAlreadyCommitted)
	a, b = start(left, "alpha", 2), start(right, "beta", 3)
	require.NoError(t, b.Commit())
	require.ErrorIs(t, a.Commit(), backends.ErrOlderTransaction)
	for _, name := range []string{"alpha", "beta"} {
		coll := must.NotFail(must.NotFail(left.Database(name)).Collection("items"))
		count, err := coll.CountAll(ctx, new(backends.CountAllParams))
		require.NoError(t, err)
		require.EqualValues(t, 1, count.Count)
	}
	// Stall after the final number check, before SQL COMMIT. A separate
	// process must not be able to publish another marker in this window.
	db := left.(backends.SessionCatalogBackend).SessionCatalog().(*backend).r.DatabaseGetExisting(ctx, "alpha")
	before := db.OnBegin
	timeout, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(timeout, os.Args[0], "-test.run=^TestTransactionDurabilityOrdering$")
	cmd.Env = append(os.Environ(), "FERRETDB_TEST_COMMIT_LOCK_DIR="+root)
	input := must.NotFail(cmd.StdinPipe())
	output := bufio.NewReader(must.NotFail(cmd.StdoutPipe()))
	require.NoError(t, cmd.Start())
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()
	line, err := output.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "ready\n", line)
	var result []byte
	db.OnBegin = func(context.Context, *fsql.Tx) (func() error, error) {
		return func() error {
			if _, err := input.Write([]byte{1}); err != nil {
				return err
			}
			var err error
			result, err = io.ReadAll(output)
			if err != nil {
				return err
			}
			return cmd.Wait()
		}, nil
	}
	a = start(left, "alpha", 4)
	db.OnBegin = before
	err = a.Commit()
	require.NoError(t, err, string(result))
	require.Contains(t, string(result), "PASS")
	require.NoError(t, start(right, "beta", 5).Commit())
}

func TestTransactionDurabilityExclusive(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := "file:" + t.TempDir() + "/?_txlock=exclusive&_pragma=journal_mode(delete)&_pragma=busy_timeout(25)"
	b := must.NotFail(NewBackend(&NewBackendParams{URI: uri, L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1}))
	defer b.Close()
	db := must.NotFail(b.Database("exclusive"))
	coll := must.NotFail(db.Collection("items"))
	insert := func(ctx context.Context, n int64) {
		t.Helper()
		doc := must.NotFail(types.NewDocument("_id", n))
		_, err := coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc}})
		require.NoError(t, err)
	}
	insert(ctx, 1)
	key := backends.CommitIdentity{ID: [16]byte{1}, User: [32]byte{2}, Number: 1}
	tx := must.NotFail(db.(backends.TransactionDatabase).BeginTransaction(backends.WithCommitIdentity(ctx, key)))
	insert(tx.Context(ctx), 2)
	require.NoError(t, tx.Commit())
}

func TestTransactionDurabilityDropRestore(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	root, backup := t.TempDir(), t.TempDir()
	open := func(dir string) backends.Backend {
		return must.NotFail(NewBackend(&NewBackendParams{URI: "file:" + dir + "/", L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")), BatchSize: 1}))
	}
	b := open(root)
	defer func() { b.Close() }()
	key := backends.CommitIdentity{ID: [16]byte{1}, User: [32]byte{2}, Number: 7}
	begin := func() (backends.Transaction, error) {
		db := must.NotFail(b.Database("orders"))
		return db.(backends.TransactionDatabase).BeginTransaction(backends.WithCommitIdentity(ctx, key))
	}
	write := func() {
		t.Helper()
		tx := must.NotFail(begin())
		if lazy, ok := tx.(backends.WriteTransaction); ok {
			require.NoError(t, lazy.PrepareWrite(ctx))
		}
		coll := must.NotFail(must.NotFail(b.Database("orders")).Collection("items"))
		doc := must.NotFail(types.NewDocument("_id", key.Number))
		_, err := coll.InsertAll(tx.Context(ctx), &backends.InsertAllParams{Docs: []*types.Document{doc}})
		require.NoError(t, err)
		require.NoError(t, tx.Commit())
	}
	check := func(number int64, visible int) {
		t.Helper()
		catalog := b.(backends.SessionCatalogBackend).SessionCatalog().(backends.CommitCatalog)
		n, _, found, err := catalog.LastCommit(ctx, key)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, number, n)
		res, err := b.ListDatabases(ctx, &backends.ListDatabasesParams{Name: "orders"})
		require.NoError(t, err)
		require.Len(t, res.Databases, visible)
	}
	write()
	check(7, 1)
	db := b.(backends.SessionCatalogBackend).SessionCatalog().(*backend).r.DatabaseGetExisting(ctx, "orders")
	_, err := db.ExecContext(ctx, "VACUUM INTO ?", backup+"/orders.sqlite")
	require.NoError(t, err)
	key.Number++
	// A database path becomes inaccessible between the initial number
	// check and the commit. Neither the insert nor the marker may survive.
	pending := must.NotFail(begin())
	coll := must.NotFail(must.NotFail(b.Database("orders")).Collection("items"))
	doc := must.NotFail(types.NewDocument("_id", key.Number))
	_, err = coll.InsertAll(pending.Context(ctx), &backends.InsertAllParams{Docs: []*types.Document{doc}})
	require.NoError(t, err)
	bad := root + "/unavailable.sqlite"
	require.NoError(t, os.Mkdir(bad, 0700))
	require.ErrorIs(t, pending.Commit(), backends.ErrCommitRejected)
	_, err = begin()
	require.ErrorIs(t, err, backends.ErrCommitRejected)
	catalog := b.(backends.SessionCatalogBackend).SessionCatalog().(backends.CommitCatalog)
	_, _, found, err := catalog.LastCommit(ctx, key)
	require.Error(t, err)
	require.False(t, found)
	require.NoError(t, os.Remove(bad))
	check(7, 1)
	write()
	require.NoError(t, b.DropDatabase(ctx, &backends.DropDatabaseParams{Name: "orders"}))
	check(8, 0)
	b.Close()
	b = open(root)
	check(8, 0)
	_, err = begin()
	require.ErrorIs(t, err, backends.ErrAlreadyCommitted)
	// Expiration must also visit the hidden file without resurrecting it.
	cutoff := time.Now().Add(time.Hour)
	require.NoError(t, b.(backends.SessionCatalogBackend).SessionCatalog().RefreshSessions(ctx, nil, cutoff))
	_, _, found, err = b.(backends.SessionCatalogBackend).SessionCatalog().(backends.CommitCatalog).LastCommit(ctx, key)
	require.NoError(t, err)
	require.False(t, found)
	key.Number++
	write()
	check(9, 1)
	count := func() int64 {
		coll := must.NotFail(must.NotFail(b.Database("orders")).Collection("items"))
		return must.NotFail(coll.CountAll(ctx, new(backends.CountAllParams))).Count
	}
	require.EqualValues(t, 1, count())
	b.Close()
	b = open(backup)
	check(7, 1)
	require.EqualValues(t, 1, count())
	key.Number = 7
	_, err = begin()
	require.ErrorIs(t, err, backends.ErrAlreadyCommitted)
}
