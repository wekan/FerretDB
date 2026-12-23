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
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
)

const databaseJournalState = backends.ReservedPrefix + "database_journal"

// OpenDatabaseJournal enables recording and reads one durable head for the database.
func (r *Registry) OpenDatabaseJournal(ctx context.Context, dbName string) (backends.ChangeJournal, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, err
	}
	if r.YugabyteDB() {
		return nil, backends.ErrChangeJournalUnsupported
	}
	r.rw.Lock()
	defer r.rw.Unlock()

	if _, err := r.databaseGetOrCreate(ctx, p, dbName); err != nil {
		return nil, err
	}
	journal := &changeJournal{pool: p, dbName: dbName, databaseWide: true}
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
			return err
		}
		if err := ensureRetiredJournals(ctx, tx, dbName); err != nil {
			return err
		}
		id, err := databaseJournalID(ctx, tx, dbName)
		if err != nil {
			return err
		}
		if id == "" {
			id = uuid.NewString()
			journal.id = id
			journal.table = changeJournalName(dbName, id)
			if err := journal.installDatabase(ctx, tx); err != nil {
				return err
			}
		} else {
			journal.id = id
			journal.table = changeJournalName(dbName, id)
		}
		return tx.QueryRow(ctx, "SELECT total FROM "+journal.table+" WHERE seq = 0").Scan(&journal.position)
	})
	if err != nil {
		return nil, err
	}
	return journal, nil
}

// Lock database-journal bootstrap against collection creation and removal, even
// when separate FerretDB processes share a PostgreSQL schema.
func lockDatabaseJournalDDL(ctx context.Context, tx pgx.Tx, dbName string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock_shared(hashtext('ferretdb deployment journal'))"); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('ferretdb database journal'), hashtext($1))", dbName)
	return err
}

func databaseJournalID(ctx context.Context, tx pgx.Tx, dbName string) (string, error) {
	name := pgx.Identifier{dbName, databaseJournalState}.Sanitize()
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&exists); err != nil || !exists {
		return "", err
	}
	var id string
	err := tx.QueryRow(ctx, "SELECT id FROM "+name+" WHERE slot = 1").Scan(&id)
	return id, err
}

func (j *changeJournal) installDatabase(ctx context.Context, tx pgx.Tx) error {
	state := pgx.Identifier{j.dbName, databaseJournalState}.Sanitize()
	if _, err := tx.Exec(ctx, "CREATE TABLE "+state+" (slot integer PRIMARY KEY CHECK (slot = 1), id text NOT NULL)"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO "+state+" (slot, id) VALUES (1, $1)", j.id); err != nil {
		return err
	}
	if err := j.create(ctx, tx); err != nil {
		return err
	}

	// Read persisted registrations under the DDL lock to include collections
	// added by another process, regardless of the local registry snapshot.
	metadata := pgx.Identifier{j.dbName, metadataTableName}.Sanitize()
	q := fmt.Sprintf("SELECT %[1]s->>'table' FROM %[2]s ORDER BY %[1]s->>'table'", DefaultColumn, metadata)
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return err
	}
	sources, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, source := range sources {
		if err := j.installTriggers(ctx, tx, pgx.Identifier{j.dbName, source}.Sanitize()); err != nil {
			return err
		}
	}
	return nil
}

func installDatabaseJournalTriggers(ctx context.Context, tx pgx.Tx, dbName, tableName string) error {
	id, err := databaseJournalID(ctx, tx, dbName)
	if err == nil && id == "" && deploymentDatabase(dbName) {
		active, err := deploymentActive(ctx, tx)
		if err != nil || !active {
			return err
		}
		return enableDeploymentDatabase(ctx, tx, dbName)
	}
	if err != nil || id == "" {
		return err
	}
	journal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, id), databaseWide: true}
	return journal.installTriggers(ctx, tx, pgx.Identifier{dbName, tableName}.Sanitize())
}

// recordCollectionChange appends a namespace event to the shared transaction head.
type lifecycleEvent struct {
	backends.CollectionChange
	prefix string
}

func recordCollectionChange(ctx context.Context, tx pgx.Tx, dbName string, change *lifecycleEvent) error {
	if !change.Visible() {
		return nil
	}
	id, err := databaseJournalID(ctx, tx, dbName)
	if err != nil || id == "" {
		return err
	}
	return appendLifecycleEvent(ctx, tx, id, dbName, change, true)
}

func appendLifecycleEvent(ctx context.Context, tx pgx.Tx, id, dbName string, change *lifecycleEvent, databaseWide bool) error {
	fields, values := "", ""
	event, err := change.EventFields(dbName)
	if err != nil {
		return err
	}
	payload, err := sjson.MarshalJSONB(event)
	if err != nil {
		return err
	}

	// A rename can touch both namespace journals and the database journal.
	if change.prefix == "" {
		var stamp int64
		if err := tx.QueryRow(ctx, advanceChangeClock+" RETURNING "+packedChangeTime).Scan(&stamp); err != nil {
			return err
		}
		change.prefix = fmt.Sprintf("@%d:", stamp)
	}
	args := []any{change.prefix + change.Operation, payload}
	if databaseWide {
		fields, values = ", collection", ", $3"
		args = append(args, change.Name)
	}
	q := fmt.Sprintf(`WITH head AS (
		UPDATE %[1]s SET total = total + 1, bytes = bytes + octet_length($2::jsonb::text),
		 wall_time = greatest(wall_time, clock_timestamp()) WHERE seq = 0
		RETURNING total, bytes, wall_time
	), event AS (
		INSERT INTO %[1]s (seq, total, bytes, wall_time, operation, after_image%[2]s)
		SELECT total, total, bytes, wall_time, $1, $2::jsonb%[3]s FROM head RETURNING seq, bytes
	)
	DELETE FROM %[1]s AS old USING event WHERE old.seq > 0 AND old.seq < event.seq AND
	 (old.seq <= event.seq - 10000 OR old.bytes <= event.bytes - 67108864)`, changeJournalName(dbName, id), fields, values)
	_, err = tx.Exec(ctx, q, args...)
	return err
}

const droppedDatabase = backends.ReservedPrefix + "dropped_database"

func dropDatabaseWithHistory(ctx context.Context, tx pgx.Tx, dbName string) error {
	metadata := pgx.Identifier{dbName, metadataTableName}.Sanitize()
	rows, err := tx.Query(ctx, "SELECT "+DefaultColumn+" FROM "+metadata+" ORDER BY "+IDColumn)
	if err != nil {
		return err
	}
	collections, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Collection, error) {
		var c Collection
		err := row.Scan(&c)
		return c, err
	})
	if err != nil {
		return err
	}

	// Acquire all collection table locks before appending events. A writer can
	// hold a collection lock while waiting for the database journal head.
	for _, c := range collections {
		source := pgx.Identifier{dbName, c.TableName}.Sanitize()
		if _, err := tx.Exec(ctx, "DROP TABLE "+source+" CASCADE"); err != nil {
			return err
		}
	}
	for i := range collections {
		c := &collections[i]
		if err := dropUniqueSparseKeys(ctx, tx, dbName, c.Indexes); err != nil {
			return err
		}
		change := &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "drop", Name: c.Name, UUID: c.UUID}}
		retired, err := retireCollectionJournal(ctx, tx, dbName, c, change)
		if err != nil {
			return err
		}
		if retired {
			if _, err := tx.Exec(ctx, "DROP FUNCTION "+changeJournalName(dbName, c.changeJournalID())+"()"); err != nil {
				return err
			}
		}
		if err := recordCollectionChange(ctx, tx, dbName, change); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "DELETE FROM "+metadata); err != nil {
		return err
	}
	if err := retireDatabaseJournal(ctx, tx, dbName); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "CREATE TABLE "+pgx.Identifier{dbName, droppedDatabase}.Sanitize()+" (marker integer)")
	return err
}

func retireDatabaseJournal(ctx context.Context, tx pgx.Tx, dbName string) error {
	id, err := databaseJournalID(ctx, tx, dbName)
	if err != nil || id == "" {
		return err
	}
	for _, operation := range []string{"dropDatabase", "invalidate"} {
		if err := appendLifecycleEvent(ctx, tx, id, dbName, &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: operation}}, true); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, "DROP FUNCTION "+changeJournalName(dbName, id)+"()"); err != nil {
		return err
	}
	next := &changeJournal{dbName: dbName, id: uuid.NewString(), databaseWide: true}
	next.table = changeJournalName(dbName, next.id)
	if err := next.create(ctx, tx); err != nil {
		return err
	}
	state := pgx.Identifier{dbName, databaseJournalState}.Sanitize()
	if _, err := tx.Exec(ctx, "UPDATE "+state+" SET id = $1 WHERE slot = 1", next.id); err != nil {
		return err
	}
	return archiveJournal(ctx, tx, dbName, backends.DatabaseChangeJournalNamespace, id, next.id)
}
