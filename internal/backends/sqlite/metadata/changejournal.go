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
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const (
	changeJournalMaxEvents = 10_000
	changeJournalMaxBytes  = 64 * 1024 * 1024
)

// ChangeJournal records mutations to a SQLite namespace. Its triggers run
// inside the same transaction as the corresponding data change.
type ChangeJournal struct {
	deployment     bool
	db             *fsql.DB
	collectionName string
	databaseWide   bool
	pending        bool
	// CollectionID identifies this incarnation, including across restarts.
	CollectionID string
	// Position is the last committed event at the time the journal was opened.
	Position int64
}

// ChangeRecord stores the persisted images, in the same format as the collection.
type ChangeRecord struct {
	Database       string
	Sequence       int64
	WallTimeMillis int64
	Operation      string
	Collection     string
	Before, After  []byte
}

// ChangeBatch describes a bounded page and the retained sequence range in the same snapshot.
type ChangeBatch struct {
	// Earliest is zero if no events have been recorded.
	Earliest int64
	Latest   int64
	Retired  bool
	Records  []ChangeRecord
}

// OpenChangeJournal enables recording and atomically reads the journal head.
// For an absent collection it reserves the identity used on first creation.
func (r *Registry) OpenChangeJournal(ctx context.Context, dbName, collectionName string) (*ChangeJournal, error) {
	r.rw.Lock()
	defer r.rw.Unlock()

	db, err := r.databaseGetOrCreate(ctx, dbName)
	if err != nil {
		return nil, err
	}
	journal := &ChangeJournal{db: db, collectionName: collectionName}
	var table string
	var settings Settings
	err = db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if err := ensureRetiredJournals(ctx, tx); err != nil {
			return err
		}
		q := fmt.Sprintf("SELECT table_name, settings FROM %s WHERE name = ?", metadataTableName)
		err := tx.QueryRowContext(ctx, q, collectionName).Scan(&table, &settings)
		if errors.Is(err, sql.ErrNoRows) {
			journal.pending = true
			journal.CollectionID, err = reserveCollectionJournal(ctx, tx, collectionName)
			return err
		}
		if err != nil {
			return err
		}
		if settings.UUID == "" {
			settings.UUID = uuid.NewString()
			q = fmt.Sprintf("UPDATE %s SET settings = ? WHERE name = ?", metadataTableName)
			if _, err := tx.ExecContext(ctx, q, &settings, collectionName); err != nil {
				return err
			}
		}

		journal.CollectionID = settings.changeJournalID()
		if err := installChangeJournal(ctx, tx, table, journal.CollectionID, changeJournalMaxEvents, changeJournalMaxBytes); err != nil {
			return err
		}
		q = fmt.Sprintf("SELECT COALESCE(MAX(seq), 0) FROM %s", journalTable(journal.CollectionID))
		return tx.QueryRowContext(ctx, q).Scan(&journal.Position)
	})
	if err != nil {
		return nil, err
	}
	if c := r.colls[dbName][collectionName]; c != nil && c.TableName == table {
		c.Settings.UUID = settings.UUID
		c.Settings.JournalID = settings.JournalID
	}
	return journal, nil
}

func journalIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func journalTable(id string) string {
	return journalIdentifier(backends.ReservedPrefix + "changes_" + id)
}

func installChangeJournal(ctx context.Context, tx *fsql.Tx, source, id string, maxEvents, maxBytes int) error {
	if err := createChangeJournal(ctx, tx, id, false); err != nil {
		return err
	}
	return installChangeTriggers(ctx, tx, source, id, maxEvents, maxBytes, false)
}

func createChangeJournal(ctx context.Context, tx *fsql.Tx, id string, databaseWide bool) error {
	table := journalTable(id)
	bytesIndex := journalIdentifier(backends.ReservedPrefix + "changes_bytes_" + id)
	namespace := ""
	if databaseWide {
		namespace = "collection TEXT NOT NULL,"
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		wall_time INTEGER NOT NULL,
		operation TEXT NOT NULL,
		%s
		before_doc ANY,
		after_doc ANY,
		total_bytes INTEGER NOT NULL
	) STRICT`, table, namespace)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (total_bytes)", bytesIndex, table))
	return err
}

// A single BEFORE trigger advances the database clock once per source row.
// Both AFTER triggers see the same value, regardless of installation order.
// Keep journal sequence numbers unchanged so existing resume tokens still work.
const changeClock = backends.ReservedPrefix + "change_clock"
const advanceClock = `UPDATE ` + changeClock + ` SET
 seconds = max(unixepoch(), seconds + (inc >> 32) + ((inc & 4294967295) = 4294967295)),
 inc = CASE WHEN unixepoch() > seconds THEN 1 ELSE (inc+1) & 4294967295 END`
const clockPrefix = `(SELECT '@' || ((seconds << 32) | inc) || ':' FROM ` + changeClock + `)`

func ensureChangeClock(ctx context.Context, tx *fsql.Tx) error {
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+changeClock+` (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), seconds INTEGER NOT NULL, inc INTEGER NOT NULL
 ) STRICT`); err != nil {
		return err
	}
	// Seed from historical journal positions when upgrading a database.
	_, err := tx.ExecContext(ctx, `INSERT INTO `+changeClock+`
 SELECT 1, unixepoch(), COALESCE((SELECT max(seq) FROM sqlite_sequence WHERE name GLOB '_ferretdb_changes_*'),0)
 WHERE NOT EXISTS (SELECT 1 FROM `+changeClock+`)`)
	return err
}

func installChangeTriggers(ctx context.Context, tx *fsql.Tx, source, id string, maxEvents, maxBytes int, databaseWide bool) error {
	table := journalTable(id)
	if err := ensureChangeClock(ctx, tx); err != nil {
		return err
	}
	triggerID := id
	var collectionColumn, collectionValue, namespaceCondition string
	metadata := fmt.Sprintf("FROM %s WHERE table_name = '%s'", journalIdentifier(metadataTableName), strings.ReplaceAll(source, "'", "''"))
	collectionPrefix := "COALESCE(NULLIF((SELECT settings->>'uuid' " + metadata + "), '') || '|', '')"
	imagePrefix := "(CASE WHEN (SELECT settings->>'changeStreamImages' " + metadata + ") IS NOT 1 THEN '!' ELSE '' END)"
	if databaseWide {
		triggerID = "db_" + id + "_" + source
		name := "(SELECT name " + metadata + ")"
		collectionColumn = ", collection"
		collectionValue = ", " + name
		namespaceCondition = name + " IS NOT NULL AND substr(" + name + ", 1, 7) <> 'system.'"
	}

	oldDoc, newDoc := "OLD."+DefaultColumn, "NEW."+DefaultColumn
	for _, mutation := range []struct {
		event, operation string
		before, after    string
		condition        string
	}{
		{"INSERT", "insert", "NULL", newDoc, ""},
		{"UPDATE", "update", oldDoc, newDoc, "WHEN " + oldDoc + " IS NOT " + newDoc},
		{"DELETE", "delete", oldDoc, "NULL", ""},
	} {
		clockTrigger := journalIdentifier(changeClock + "_" + mutation.operation + "_" + source)
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("CREATE TRIGGER IF NOT EXISTS %s BEFORE %s ON %s %s BEGIN %s; END", clockTrigger, mutation.event, journalIdentifier(source), mutation.condition, advanceClock)); err != nil {
			return err
		}
		trigger := journalIdentifier(backends.ReservedPrefix + "change_" + mutation.operation + "_" + triggerID)
		condition := mutation.condition
		if databaseWide {
			condition = "WHEN " + namespaceCondition
			if mutation.condition != "" {
				condition += " AND " + strings.TrimPrefix(mutation.condition, "WHEN ")
			}
		}
		q := fmt.Sprintf(`
			CREATE TRIGGER IF NOT EXISTS %[1]s AFTER %[2]s ON %[3]s %[4]s BEGIN
				INSERT INTO %[5]s (wall_time, operation, before_doc, after_doc, total_bytes%[11]s)
				VALUES (MAX(CAST(unixepoch('subsec') * 1000 AS INTEGER),
				            COALESCE((SELECT wall_time FROM %[5]s ORDER BY seq DESC LIMIT 1), 0)),
				        %[15]s || %[14]s || %[13]s || '%[6]s', %[7]s, %[8]s,
				        COALESCE((SELECT total_bytes FROM %[5]s ORDER BY seq DESC LIMIT 1), 0)
				        + COALESCE(length(CAST(%[7]s AS BLOB)), 0)
				        + COALESCE(length(CAST(%[8]s AS BLOB)), 0) + 32%[12]s);
				DELETE FROM %[5]s WHERE seq <= last_insert_rowid() - %[9]d;
				DELETE FROM %[5]s WHERE total_bytes <=
				    (SELECT total_bytes FROM %[5]s WHERE seq = last_insert_rowid()) - %[10]d;
			END`, trigger, mutation.event, journalIdentifier(source), condition,
			table, mutation.operation, mutation.before, mutation.after, maxEvents, maxBytes, collectionColumn, collectionValue, imagePrefix, collectionPrefix, clockPrefix)
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// SetChangeStreamImages changes the image policy atomically with journal writes.
func (r *Registry) SetChangeStreamImages(ctx context.Context, dbName, name string, enabled bool, validation backends.ValidationOptions) error {
	return r.withCollectionSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		if c.TimeSeries() {
			return backends.ErrTimeSeriesUnsupported
		}
		if err := refreshImageTriggers(ctx, tx, c); err != nil {
			return err
		}
		previous := c.Settings.Validation
		change := backends.CollectionChange{Operation: "modify", Name: c.Name, UUID: c.Settings.UUID,
			CappedSize: c.Settings.CappedSize, CappedDocuments: c.Settings.CappedDocuments,
			ImagesEnabled:  c.Settings.ChangeStreamImages != nil && *c.Settings.ChangeStreamImages,
			ModifiedImages: &enabled, Validation: validation, PreviousValidation: &previous}
		c.Settings.Validation.Apply(validation)
		c.Settings.ChangeStreamImages = &enabled
		q := fmt.Sprintf("UPDATE %q SET settings = ? WHERE name = ? AND table_name = ?", metadataTableName)
		if _, err := tx.ExecContext(ctx, q, &c.Settings, c.Name, c.TableName); err != nil {
			return err
		}
		return recordWatchedCollectionChanges(ctx, tx, dbName, c.Settings.changeJournalID(), change)
	})
}

// refreshLegacyChangeTriggers upgrades active triggers to apply the current image policy and logical clock.
func refreshLegacyChangeTriggers(ctx context.Context, tx *fsql.Tx, source, id string, databaseWide bool) error {
	triggerID := id
	if databaseWide {
		triggerID = "db_" + id + "_" + source
	}
	prefix := backends.ReservedPrefix + "change_"
	var legacy bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema
		WHERE type = 'trigger' AND name = ? AND (instr(sql, ?) = 0 OR instr(sql, ?) = 0))`,
		prefix+"insert_"+triggerID, changeClock, "settings->>'uuid'").Scan(&legacy); err != nil || !legacy {
		return err
	}
	for _, operation := range []string{"insert", "update", "delete"} {
		if _, err := tx.ExecContext(ctx, "DROP TRIGGER "+journalIdentifier(prefix+operation+"_"+triggerID)); err != nil {
			return err
		}
	}
	return installChangeTriggers(ctx, tx, source, id, changeJournalMaxEvents, changeJournalMaxBytes, databaseWide)
}

// JournalPosition returns the current position if recording is active for this
// collection. Use it within the same transaction as the mutation.
func (c *Collection) JournalPosition(ctx context.Context, tx *fsql.Tx) (int64, bool, error) {
	id := c.Settings.changeJournalID()
	if id == "" {
		return 0, false, nil
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
		backends.ReservedPrefix+"changes_"+id).Scan(&exists); err != nil || !exists {
		return 0, exists, err
	}
	var position int64
	err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) FROM "+journalTable(c.Settings.changeJournalID())).Scan(&position)
	return position, true, err
}

// MarkJournalUpdates classifies update events written by this transaction.
func (c *Collection) MarkJournalUpdates(ctx context.Context, tx *fsql.Tx, after int64, operation string) error {
	_, err := tx.ExecContext(ctx, "UPDATE "+journalTable(c.Settings.changeJournalID())+" SET operation = substr(operation, 1, length(operation) - 6) || ?1 WHERE seq > ?2 AND substr(operation, -6) = 'update'", operation, after)
	return err
}

// Read reads up to limit events strictly after sequence. It returns the
// retained bounds even if the requested page is empty.
func (j *ChangeJournal) Read(ctx context.Context, sequence int64, limit int) (ChangeBatch, error) {
	var batch ChangeBatch
	if sequence < 0 || limit < 1 || limit > 1000 {
		return batch, fmt.Errorf("invalid change journal read position or limit")
	}
	table := journalTable(j.CollectionID)
	database := "''"
	if j.deployment {
		table = "deployment_events"
		database = "db_name"
	}
	namespace := "''"
	if j.databaseWide {
		namespace = "collection"
	}
	valid, retired, scope := j.collectionJournalScope(3)
	args := append([]any{sequence, limit}, scope...)
	q := fmt.Sprintf(`WITH bounds AS (
		SELECT COALESCE((SELECT MIN(seq) FROM %[1]s), 0) AS earliest,
		       COALESCE((SELECT MAX(seq) FROM %[1]s), 0) AS latest
	), page AS (
		SELECT seq, wall_time, operation, before_doc, after_doc, %[3]s AS collection,%[5]s AS db_name
		FROM %[1]s WHERE seq > ?1 ORDER BY seq LIMIT ?2
	)
	SELECT earliest, latest, COALESCE(seq, 0), COALESCE(wall_time, 0), COALESCE(operation, ''), before_doc, after_doc, COALESCE(collection, ''),COALESCE(db_name,''),
	       (%[2]s), %[4]s
	FROM bounds LEFT JOIN page ON TRUE ORDER BY seq`, table, valid, namespace, retired, database)
	rows, err := j.db.QueryContext(ctx, q, args...)
	if err != nil {
		return batch, j.checkReadError(ctx, err)
	}
	defer rows.Close()
	for rows.Next() {
		var record ChangeRecord
		var sameCollection bool
		if err = rows.Scan(&batch.Earliest, &batch.Latest, &record.Sequence, &record.WallTimeMillis, &record.Operation,
			&record.Before, &record.After, &record.Collection, &record.Database, &sameCollection, &batch.Retired); err != nil {
			return ChangeBatch{}, err
		}
		if !sameCollection {
			return ChangeBatch{}, backends.ErrChangeJournalInvalidated
		}
		if record.Sequence != 0 {
			batch.Records = append(batch.Records, record)
		}
	}
	if err = rows.Err(); err != nil {
		return ChangeBatch{}, j.checkReadError(ctx, err)
	}
	return batch, nil
}

// collectionJournalScope checks the reservation or current collection in the
// same snapshot as the journal page. Activation moves the identity atomically.
func (j *ChangeJournal) collectionJournalScope(firstParam int) (string, string, []any) {
	if j.collectionName == "" {
		return "TRUE", "FALSE", nil
	}
	params := fmt.Sprintf("name = ?%d AND id = ?%d", firstParam, firstParam+1)
	valid := fmt.Sprintf("EXISTS(SELECT 1 FROM %s WHERE name = ?%d AND COALESCE(settings->>'journalID', settings->>'uuid') = ?%d)",
		metadataTableName, firstParam, firstParam+1)
	retired := fmt.Sprintf("EXISTS(SELECT 1 FROM %s WHERE %s)", retiredCollectionJournals, params)
	if j.databaseWide {
		valid = fmt.Sprintf("EXISTS(SELECT 1 FROM %s WHERE slot = 1 AND id = ?%d)", databaseJournalState, firstParam+1)
	}
	valid += " OR " + retired
	if j.pending {
		valid += fmt.Sprintf(" OR EXISTS(SELECT 1 FROM %s WHERE %s)", pendingCollectionJournals, params)
	}
	return valid, retired, []any{j.collectionName, j.CollectionID}
}

// checkReadError maps a removed journal table to namespace invalidation while
// preserving unrelated SQLite errors.
func (j *ChangeJournal) checkReadError(ctx context.Context, readErr error) error {
	if j.collectionName != "" {
		valid, _, args := j.collectionJournalScope(1)
		var present bool
		if err := j.db.QueryRowContext(ctx, "SELECT "+valid, args...).Scan(&present); err == nil && !present {
			return backends.ErrChangeJournalInvalidated
		}
	}
	return readErr
}

// SetValidation updates the persisted collection rules.
func (r *Registry) SetValidation(ctx context.Context, dbName, name string, options backends.ValidationOptions) error {
	return r.withCollectionSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		if c.TimeSeries() {
			return backends.ErrTimeSeriesUnsupported
		}
		previous := c.Settings.Validation
		c.Settings.Validation.Apply(options)
		q := fmt.Sprintf("UPDATE %q SET settings = ? WHERE name = ? AND table_name = ?", metadataTableName)
		if _, err := tx.ExecContext(ctx, q, &c.Settings, c.Name, c.TableName); err != nil {
			return err
		}
		change := backends.CollectionChange{Operation: "modify", Name: c.Name, UUID: c.Settings.UUID,
			Validation: options, PreviousValidation: &previous, CappedSize: c.Settings.CappedSize, CappedDocuments: c.Settings.CappedDocuments,
			ImagesEnabled: c.Settings.ChangeStreamImages != nil && *c.Settings.ChangeStreamImages}
		return recordWatchedCollectionChanges(ctx, tx, dbName, c.Settings.changeJournalID(), change)

	})
}

func refreshImageTriggers(ctx context.Context, tx *fsql.Tx, c *Collection) error {
	if err := refreshLegacyChangeTriggers(ctx, tx, c.TableName, c.Settings.changeJournalID(), false); err != nil {
		return err
	}
	id, err := databaseJournalID(ctx, tx)
	if err != nil {
		return err
	}
	if id != "" {
		if err := refreshLegacyChangeTriggers(ctx, tx, c.TableName, id, true); err != nil {
			return err
		}
	}
	return nil
}
