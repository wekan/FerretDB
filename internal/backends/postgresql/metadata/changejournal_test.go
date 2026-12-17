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

package metadata

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestChangeJournalTransactions(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, os.Getenv("TEST_POSTGRESQL_URL"))
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(func() {
		if r != nil {
			r.Close()
		}
	})

	dbName, name := "journal_test", "items"
	p, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	j, err := r.OpenChangeJournal(ctx, dbName, name)
	require.NoError(t, err)
	require.Zero(t, j.Position())

	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES ($1)",
		pgx.Identifier{dbName, c.TableName}.Sanitize(), DefaultColumn)
	document := func(id int32) []byte {
		t.Helper()
		d, err := types.NewDocument("_id", id)
		require.NoError(t, err)
		data, err := sjson.Marshal(d)
		require.NoError(t, err)
		return data
	}
	tx, err := p.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, q, document(1))
	require.NoError(t, err)
	batch, err := j.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Empty(t, batch.Records, "uncommitted writes are invisible")
	require.NoError(t, tx.Rollback(ctx))

	first, err := p.Begin(ctx)
	require.NoError(t, err)
	defer first.Rollback(ctx)
	_, err = first.Exec(ctx, q, document(2))
	require.NoError(t, err)
	secondDoc := document(3)
	secondConn, err := p.Acquire(ctx)
	require.NoError(t, err)
	secondPID := secondConn.Conn().PgConn().PID()
	second := make(chan error, 1)
	go func() {
		defer secondConn.Release()
		_, err := secondConn.Exec(ctx, q, secondDoc)
		second <- err
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		err := p.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1)) > 0", int32(secondPID)).Scan(&blocked)
		return err == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "second writer waits for the first transaction")

	require.NoError(t, first.Commit(ctx))
	require.NoError(t, <-second)

	batch, err = j.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, batch.Earliest)
	require.EqualValues(t, 2, batch.Latest)
	require.Len(t, batch.Records, 2)
	for i, record := range batch.Records {
		require.EqualValues(t, i+1, record.Sequence)
		require.False(t, record.WallTime.IsZero())
		require.NotZero(t, record.ClusterTime)

		id, err := record.After.Get("_id")
		require.NoError(t, err)
		require.EqualValues(t, i+2, id)
	}

	// Reopening the registry loads collection metadata and reads persisted events.
	r.Close()
	r = nil
	r2, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	defer r2.Close()
	resumed, err := r2.OpenChangeJournal(ctx, dbName, name)
	require.NoError(t, err)
	require.Equal(t, j.CollectionID(), resumed.CollectionID())
	require.EqualValues(t, 2, resumed.Position())
	page, err := resumed.Read(ctx, 1, 1)
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	require.Equal(t, batch.Records[1], page.Records[0])
	dropped, err := r2.CollectionDrop(ctx, dbName, name)
	require.NoError(t, err)
	require.True(t, dropped)
	terminal, err := resumed.Read(ctx, 2, 2)
	require.NoError(t, err)
	require.True(t, terminal.Retired)
	require.Len(t, terminal.Records, 2)
	require.Equal(t, "drop", terminal.Records[0].Operation)
	require.Equal(t, "invalidate", terminal.Records[1].Operation)

	r3, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	defer r3.Close()
	archive, successor, err := r3.OpenArchivedJournal(ctx, dbName, name, j.CollectionID())
	require.NoError(t, err)
	require.NotEmpty(t, successor)
	replayed, err := archive.Read(ctx, 2, 2)
	require.NoError(t, err)
	require.Equal(t, terminal, replayed)

	for i := 0; i < backends.RetiredChangeJournalLimit; i++ {
		_, err := r3.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
		require.NoError(t, err)
		_, err = r3.CollectionDrop(ctx, dbName, name)
		require.NoError(t, err)
	}
	expired, _, err := r3.OpenArchivedJournal(ctx, dbName, name, j.CollectionID())
	require.NoError(t, err)
	require.Nil(t, expired)
}

func TestDatabaseChangeJournalCommitOrder(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, os.Getenv("TEST_POSTGRESQL_URL"))
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(func() {
		if r != nil {
			r.Close()
		}
	})

	dbName := "database_journal_test"
	journal, err := r.OpenDatabaseJournal(ctx, dbName)
	require.NoError(t, err)
	require.Zero(t, journal.Position())
	id := journal.CollectionID()

	create := func(name string) string {
		t.Helper()
		_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
		require.NoError(t, err)
		c, err := r.CollectionGet(ctx, dbName, name)
		require.NoError(t, err)
		return fmt.Sprintf("INSERT INTO %s (%s) VALUES ($1)", pgx.Identifier{dbName, c.TableName}.Sanitize(), DefaultColumn)
	}
	firstInsert, secondInsert := create("first"), create("second")
	created, err := journal.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, created.Records, 2)
	require.Equal(t, "create", created.Records[0].Operation)
	require.Equal(t, "create", created.Records[1].Operation)
	deployment, err := r.OpenDeploymentJournal(ctx)
	require.NoError(t, err)
	require.Zero(t, deployment.Position(), "events before the first deployment watch are not copied")
	deploymentID := deployment.CollectionID()
	for _, system := range []string{"admin", "config", "local"} {
		_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: system, Name: "internal"})
		require.NoError(t, err)
	}
	head := created.Latest
	firstJournal, err := r.OpenChangeJournal(ctx, dbName, "first")
	require.NoError(t, err)

	document := func(id string) []byte {
		t.Helper()
		doc, err := types.NewDocument("_id", id)
		require.NoError(t, err)
		data, err := sjson.Marshal(doc)
		require.NoError(t, err)
		return data
	}
	secondDoc := document("second")

	p, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	first, err := p.Begin(ctx)
	require.NoError(t, err)
	defer first.Rollback(ctx)
	_, err = first.Exec(ctx, firstInsert, document("rolled back"))
	require.NoError(t, err)
	require.NoError(t, first.Rollback(ctx))

	first, err = p.Begin(ctx)
	require.NoError(t, err)
	defer first.Rollback(ctx)
	_, err = first.Exec(ctx, firstInsert, document("first"))
	require.NoError(t, err)

	secondConn, err := p.Acquire(ctx)
	require.NoError(t, err)
	pid := int32(secondConn.Conn().PgConn().PID())
	second := make(chan error, 1)
	go func() {
		defer secondConn.Release()
		_, err := secondConn.Exec(ctx, secondInsert, secondDoc)
		second <- err
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		err := p.QueryRow(ctx, "SELECT cardinality(pg_blocking_pids($1)) > 0", pid).Scan(&blocked)
		return err == nil && blocked
	}, 5*time.Second, 10*time.Millisecond, "a writer in another collection must wait for the journal head")

	invisible, err := deployment.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Empty(t, invisible.Records, "system namespaces, rolled back and uncommitted changes are invisible")
	page, err := journal.Read(ctx, head, 10)
	require.NoError(t, err)
	require.Empty(t, page.Records)
	require.NoError(t, first.Commit(ctx))
	require.NoError(t, <-second)

	page, err = journal.Read(ctx, head, 10)
	require.NoError(t, err)
	require.Len(t, page.Records, 2)
	require.Equal(t, head+1, page.Records[0].Sequence)
	require.Equal(t, head+2, page.Records[1].Sequence)
	require.Equal(t, "first", page.Records[0].Collection)
	require.Equal(t, "second", page.Records[1].Collection)

	firstPage, err := firstJournal.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, firstPage.Records, 1)
	require.NotZero(t, page.Records[0].ClusterTime)
	require.Equal(t, page.Records[0].ClusterTime, firstPage.Records[0].ClusterTime)
	require.Greater(t, page.Records[1].ClusterTime, page.Records[0].ClusterTime)
	pending, err := r.OpenChangeJournal(ctx, dbName, "after_restart")
	require.NoError(t, err)
	require.Zero(t, pending.Position())

	r.Close()
	r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	journal, err = r.OpenDatabaseJournal(ctx, dbName)
	require.NoError(t, err)
	deployment, err = r.OpenDeploymentJournal(ctx)
	require.NoError(t, err)
	require.Equal(t, deploymentID, deployment.CollectionID())
	require.EqualValues(t, 2, deployment.Position())
	replay, err := deployment.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, replay.Records, 2)
	for i, event := range replay.Records {
		require.Equal(t, dbName, event.Database)
		require.Equal(t, page.Records[i].Collection, event.Collection)
		require.Equal(t, page.Records[i].ClusterTime, event.ClusterTime)
	}
	require.Equal(t, id, journal.CollectionID())
	require.Equal(t, head+2, journal.Position())
	resumed, err := journal.Read(ctx, head+1, 10)
	require.NoError(t, err)
	require.Equal(t, page.Records[1:], resumed.Records)

	p, err = r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	_, err = p.Exec(ctx, create("after_restart"), document("after restart"))
	require.NoError(t, err)
	active, err := r.OpenChangeJournal(ctx, dbName, "after_restart")
	require.NoError(t, err)
	require.Equal(t, pending.CollectionID(), active.CollectionID())
	require.EqualValues(t, 2, active.Position())
	firstEvent, err := active.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, firstEvent.Records, 2)
	require.Equal(t, "create", firstEvent.Records[0].Operation)
	gotID, err := firstEvent.Records[1].After.Get("_id")
	require.NoError(t, err)
	require.Equal(t, "after restart", gotID)
	after, err := journal.Read(ctx, resumed.Latest, 10)
	require.NoError(t, err)
	require.Len(t, after.Records, 2)
	require.Greater(t, after.Records[0].ClusterTime, page.Records[1].ClusterTime)
	for i, event := range firstEvent.Records {
		require.Equal(t, event.ClusterTime, after.Records[i].ClusterTime)
	}

	// Force the last increment of a future second, then cross the boundary
	// within one statement. Each row has two AFTER triggers.
	_, err = p.Exec(ctx, "UPDATE "+changeClockTable+" SET tick=4000000000::numeric*4294967296+4294967294")
	require.NoError(t, err)
	_, err = p.Exec(ctx, firstInsert+", ($2)", document("multi1"), document("multi2"))
	require.NoError(t, err)
	multi, err := journal.Read(ctx, after.Latest, 10)
	require.NoError(t, err)
	require.Len(t, multi.Records, 2)
	firstJournal, err = r.OpenChangeJournal(ctx, dbName, "first")
	require.NoError(t, err)
	local, err := firstJournal.Read(ctx, firstPage.Latest, 10)
	require.NoError(t, err)
	require.Len(t, local.Records, 2)
	for i, event := range multi.Records {
		require.Equal(t, types.Timestamp(uint64(4000000001)<<32-1+uint64(i)), event.ClusterTime)
		require.Equal(t, event.ClusterTime, local.Records[i].ClusterTime)
	}

	// A different FerretDB database must continue beyond the synthetic
	// future timestamp, even after the registry is reopened.
	r.Close()
	r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	const otherDB = "other_clock"
	other, err := r.OpenDatabaseJournal(ctx, otherDB)
	require.NoError(t, err)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: otherDB, Name: "items"})
	require.NoError(t, err)
	otherPage, err := other.Read(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, otherPage.Records, 1)
	require.Greater(t, otherPage.Records[0].ClusterTime, multi.Records[1].ClusterTime)
	p, err = r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	_, err = p.Exec(ctx, firstInsert, document("after other database"))
	require.NoError(t, err)
	journal, err = r.OpenDatabaseJournal(ctx, dbName)
	require.NoError(t, err)
	last, err := journal.Read(ctx, multi.Latest, 10)
	require.NoError(t, err)
	require.Len(t, last.Records, 1)
	require.Greater(t, last.Records[0].ClusterTime, otherPage.Records[0].ClusterTime)

}

func TestChangeJournalImageTriggerUpgrade(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, os.Getenv("TEST_POSTGRESQL_URL"))
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(func() {
		if r != nil {
			r.Close()
		}
	})

	const dbName, name = "image_trigger_upgrade", "items"
	p, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	collection, err := r.OpenChangeJournal(ctx, dbName, name)
	require.NoError(t, err)
	database, err := r.OpenDatabaseJournal(ctx, dbName)
	require.NoError(t, err)

	// Simulate the per-schema clock with a high-water mark beyond wall time.
	oldClock := pgx.Identifier{dbName, backends.ReservedPrefix + "change_clock"}.Sanitize()
	_, err = p.Exec(ctx, "CREATE TABLE "+oldClock+" AS SELECT 4000000000::numeric*4294967296 AS tick")
	require.NoError(t, err)
	for _, journal := range []*changeJournal{collection.(*changeJournal), database.(*changeJournal)} {
		legacy := strings.ReplaceAll(journal.triggerFunctionSQL(), changeClockTable, oldClock)
		legacy = strings.ReplaceAll(legacy, "IS DISTINCT FROM ''true''", "= ''false''")
		legacy = strings.ReplaceAll(legacy, "collection_uuid", "unused_uuid")
		legacy = strings.ReplaceAll(legacy, "->>''uuid''", "->>''unusedUUID''")
		_, err = p.Exec(ctx, legacy)
		require.NoError(t, err)
	}

	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES ($1)", pgx.Identifier{dbName, c.TableName}.Sanitize(), DefaultColumn)
	insert := func(id string) {
		t.Helper()
		doc, err := types.NewDocument("_id", id)
		require.NoError(t, err)
		data, err := sjson.Marshal(doc)
		require.NoError(t, err)
		_, err = p.Exec(ctx, q, data)
		require.NoError(t, err)
	}
	insert("before upgrade")
	r.Close()
	r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	p, err = r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	// Neither trigger should still access the old table.
	_, err = p.Exec(ctx, "DROP TABLE "+oldClock)
	require.NoError(t, err)
	insert("after upgrade")

	reopenedCollection, err := r.OpenChangeJournal(ctx, dbName, name)
	require.NoError(t, err)
	reopenedDatabase, err := r.OpenDatabaseJournal(ctx, dbName)
	require.NoError(t, err)
	for _, journal := range []backends.ChangeJournal{reopenedCollection, reopenedDatabase} {
		page, err := journal.Read(ctx, 0, 10)
		require.NoError(t, err)
		require.Len(t, page.Records, 2)
		require.Equal(t, types.Timestamp(uint64(4000000000)<<32+1), page.Records[0].ClusterTime)
		require.Greater(t, page.Records[1].ClusterTime, page.Records[0].ClusterTime)
		require.False(t, page.Records[0].ImagesDisabled)
		require.Empty(t, page.Records[0].CollectionUUID.B)
		require.True(t, page.Records[1].ImagesDisabled)
		require.Len(t, page.Records[1].CollectionUUID.B, 16)
	}
}
