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

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const databaseJournalState = backends.ReservedPrefix + "database_journal"

// OpenDatabaseJournal enables durable recording of mutations across the database,
// including future collections. The head and the trigger installation are atomic.
func (r *Registry) OpenDatabaseJournal(ctx context.Context, dbName string) (*ChangeJournal, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	db, err := r.databaseGetOrCreate(ctx, dbName)
	if err != nil {
		return nil, err
	}
	journal := &ChangeJournal{db: db, databaseWide: true, collectionName: backends.DatabaseChangeJournalNamespace}
	err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
		return installDatabaseJournal(ctx, tx, journal)
	})
	if err != nil {
		return nil, err
	}
	return journal, nil
}

func installDatabaseJournal(ctx context.Context, tx *fsql.Tx, journal *ChangeJournal) error {
	if err := ensureRetiredJournals(ctx, tx); err != nil {
		return err
	}
	q := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %q (slot INTEGER PRIMARY KEY CHECK (slot = 1), id TEXT NOT NULL) STRICT", databaseJournalState)
	if _, err := tx.ExecContext(ctx, q); err != nil {
		return err
	}
	q = fmt.Sprintf("INSERT OR IGNORE INTO %q (slot, id) VALUES (1, ?)", databaseJournalState)
	if _, err := tx.ExecContext(ctx, q, uuid.NewString()); err != nil {
		return err
	}
	var err error
	journal.CollectionID, err = databaseJournalID(ctx, tx)
	if err != nil {
		return err
	}
	if err := createChangeJournal(ctx, tx, journal.CollectionID, true); err != nil {
		return err
	}
	q = fmt.Sprintf(`SELECT m.table_name FROM %q AS m
			JOIN sqlite_schema AS s ON s.name = m.table_name AND s.type = 'table'`, metadataTableName)
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	var sources []string
	for rows.Next() {
		var source string
		if err := rows.Scan(&source); err != nil {
			rows.Close()
			return err
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, source := range sources {
		if err := installChangeTriggers(ctx, tx, source, journal.CollectionID, changeJournalMaxEvents, changeJournalMaxBytes, true); err != nil {
			return err
		}
	}
	return tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM "+journalTable(journal.CollectionID)).Scan(&journal.Position)
}

func databaseJournalID(ctx context.Context, tx *fsql.Tx) (string, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
		databaseJournalState).Scan(&exists); err != nil || !exists {
		return "", err
	}
	var id string
	err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT id FROM %q WHERE slot = 1", databaseJournalState)).Scan(&id)
	return id, err
}

func installDatabaseJournalTriggers(ctx context.Context, tx *fsql.Tx, source string) error {
	id, err := databaseJournalID(ctx, tx)
	if err != nil || id == "" {
		return err
	}
	return installChangeTriggers(ctx, tx, source, id, changeJournalMaxEvents, changeJournalMaxBytes, true)
}

// DatabaseJournalPosition reads the database journal head in the mutation transaction.
func DatabaseJournalPosition(ctx context.Context, tx *fsql.Tx) (string, int64, error) {
	id, err := databaseJournalID(ctx, tx)
	if err != nil || id == "" {
		return id, 0, err
	}
	var position int64
	err = tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM "+journalTable(id)).Scan(&position)
	return id, position, err
}

// MarkDatabaseJournalUpdates classifies only this mutation's update records.
func MarkDatabaseJournalUpdates(ctx context.Context, tx *fsql.Tx, id, collection string, after int64, operation string) error {
	_, err := tx.ExecContext(ctx, "UPDATE "+journalTable(id)+" SET operation = substr(operation, 1, length(operation) - 6) || ?1 WHERE seq > ?2 AND substr(operation, -6) = 'update' AND collection = ?3", operation, after, collection)
	return err
}

// A DDL operation may be visible in several journals. Allocate its time
// on the first append and reuse it even across intervening invalidations.
type lifecycleEvent struct {
	backends.CollectionChange
	prefix string
}

// recordCollectionChange appends lifecycle metadata in the collection DDL transaction.
func recordCollectionChange(ctx context.Context, tx *fsql.Tx, dbName string, change *lifecycleEvent) error {
	if !change.Visible() {
		return nil
	}
	id, err := databaseJournalID(ctx, tx)
	if err != nil || id == "" {
		return err
	}

	return appendLifecycleEvent(ctx, tx, id, dbName, change, true)
}

func appendLifecycleEvent(ctx context.Context, tx *fsql.Tx, id, dbName string, change *lifecycleEvent, databaseWide bool) error {
	if change.prefix == "" {
		if err := ensureChangeClock(ctx, tx); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, advanceClock+" RETURNING '@' || ((seconds << 32) | inc) || ':'").Scan(&change.prefix); err != nil {
			return err
		}
	}
	table := journalTable(id)
	fields, values := "", ""
	args := []any{change.prefix + change.Operation}
	if databaseWide {
		fields, values = ", collection", ", ?"
		args = append(args, change.Name)
	}
	event, err := change.EventFields(dbName)
	if err != nil {
		return err
	}
	payload, err := sjson.Marshal(event)
	if err != nil {
		return err
	}
	args = append(args, string(payload), len(payload)+32)
	q := fmt.Sprintf(`INSERT INTO %[1]s (wall_time, operation%[2]s, after_doc, total_bytes)
		VALUES (MAX(CAST(unixepoch('subsec') * 1000 AS INTEGER),
		        COALESCE((SELECT wall_time FROM %[1]s ORDER BY seq DESC LIMIT 1), 0)),
		        ?%[3]s, ?, COALESCE((SELECT total_bytes FROM %[1]s ORDER BY seq DESC LIMIT 1), 0) + ?)
		RETURNING seq, total_bytes`, table, fields, values)
	var sequence, cumulativeBytes int64
	if err := tx.QueryRowContext(ctx, q, args...).
		Scan(&sequence, &cumulativeBytes); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE seq < ? AND (seq <= ? OR total_bytes <= ?)",
		sequence, sequence-changeJournalMaxEvents, cumulativeBytes-changeJournalMaxBytes)
	return err
}

const droppedDatabase = backends.ReservedPrefix + "dropped_database"

const sqliteTableExists = "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')"

// dropDatabaseWithHistory removes user tables and rotates active journals in one write transaction.
func dropDatabaseWithHistory(ctx context.Context, tx *fsql.Tx, dbName string) error {
	q := fmt.Sprintf("SELECT name, table_name, settings FROM %q ORDER BY name", metadataTableName)
	rows, err := tx.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	var collections []*Collection
	for rows.Next() {
		c := new(Collection)
		if err := rows.Scan(&c.Name, &c.TableName, &c.Settings); err != nil {
			rows.Close()
			return err
		}
		collections = append(collections, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, c := range collections {
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+journalIdentifier(c.TableName)); err != nil {
			return err
		}
		if err := dropUniqueSparseKeys(ctx, tx, c.TableName, c.Settings.Indexes); err != nil {
			return err
		}
		if err := dropUnusedMultikey(ctx, tx, c.TableName, c.Settings.Indexes, nil); err != nil {
			return err
		}
		change := &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "drop", Name: c.Name, UUID: c.Settings.UUID}}
		if _, err := retireCollectionJournal(ctx, tx, dbName, c, change); err != nil {
			return err
		}
		if err := recordCollectionChange(ctx, tx, dbName, change); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %q", metadataTableName)); err != nil {
		return err
	}
	if err := retireDatabaseJournal(ctx, tx, dbName); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "CREATE TABLE "+droppedDatabase+" (marker INTEGER) STRICT")
	return err
}

func retireDatabaseJournal(ctx context.Context, tx *fsql.Tx, dbName string) error {
	id, err := databaseJournalID(ctx, tx)
	if err != nil || id == "" {
		return err
	}
	for _, operation := range []string{"dropDatabase", "invalidate"} {
		if err := appendLifecycleEvent(ctx, tx, id, dbName, &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: operation}}, true); err != nil {
			return err
		}
	}
	next := uuid.NewString()
	if err := createChangeJournal(ctx, tx, next, true); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE "+databaseJournalState+" SET id = ? WHERE slot = 1", next); err != nil {
		return err
	}
	return archiveJournal(ctx, tx, backends.DatabaseChangeJournalNamespace, id, next)
}
