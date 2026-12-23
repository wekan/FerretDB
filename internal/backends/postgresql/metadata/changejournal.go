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
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
)

func changeJournalName(dbName, id string) string {
	return pgx.Identifier{dbName, "_ferretdb_changes_" + strings.ReplaceAll(id, "-", "")}.Sanitize()
}

// OpenChangeJournal enables collection recording and reads its starting position.
// An absent collection gets a reserved journal that activates on first creation.
func (r *Registry) OpenChangeJournal(ctx context.Context, dbName, name string) (backends.ChangeJournal, error) {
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

	j := &changeJournal{pool: p, dbName: dbName, name: name}
	var c Collection
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
			return err
		}
		if err := ensureRetiredJournals(ctx, tx, dbName); err != nil {
			return err
		}
		key, err := sjson.MarshalJSONBValue(name)
		if err != nil {
			return err
		}
		metadata := pgx.Identifier{dbName, metadataTableName}.Sanitize()
		q := fmt.Sprintf("SELECT %s FROM %s WHERE %s = $1", DefaultColumn, metadata, IDColumn)
		err = tx.QueryRow(ctx, q, key).Scan(&c)
		if errors.Is(err, pgx.ErrNoRows) {
			j.pending = true
			return j.reserve(ctx, tx)
		}
		if err != nil {
			return err
		}

		source := pgx.Identifier{dbName, c.TableName}.Sanitize()
		if _, err := tx.Exec(ctx, "LOCK TABLE "+source+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		legacy := c.UUID == ""
		if legacy {
			c.UUID = uuid.NewString()
		}
		j.id = c.changeJournalID()
		j.table = changeJournalName(dbName, j.id)
		var installed bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", j.table).Scan(&installed); err != nil {
			return err
		}
		if !installed {
			if err := j.install(ctx, tx, source); err != nil {
				return err
			}
		}
		if legacy {
			doc, err := sjson.MarshalJSONB(c.marshal())
			if err != nil {
				return err
			}
			q := fmt.Sprintf("UPDATE %s SET %s = $1 WHERE %s = $2", metadata, DefaultColumn, IDColumn)
			if _, err := tx.Exec(ctx, q, doc, key); err != nil {
				return err
			}
		}
		return tx.QueryRow(ctx, "SELECT total FROM "+j.table+" WHERE seq = 0").Scan(&j.position)
	})
	if err != nil {
		return nil, err
	}
	if !j.pending {
		r.colls[dbName][name] = &c
	}
	return j, nil
}

type changeJournal struct {
	pool                              *pgxpool.Pool
	dbName, name, id, table           string
	position                          int64
	databaseWide, pending, deployment bool
}

func (j *changeJournal) CollectionID() string { return j.id }
func (j *changeJournal) Position() int64      { return j.position }

func (j *changeJournal) install(ctx context.Context, tx pgx.Tx, source string) error {
	if err := j.create(ctx, tx); err != nil {
		return err
	}
	return j.installTriggers(ctx, tx, source)
}

// A dot cannot occur in a MongoDB database name. This private schema is
// independent of every user database and survives dropDatabase.
const deploymentSchema = `"_ferretdb.deployment"`
const changeClockTable = deploymentSchema + `."change_clock"`

// Locking the singleton before journal heads orders writes across schemas.
// The clock rolls back with its transaction. Each second has 2^32 increments.
const advanceChangeClock = "UPDATE " + changeClockTable + ` SET tick = greatest(tick+1,
 floor(extract(epoch FROM clock_timestamp())) * 4294967296 + 1)`

const packedChangeTime = `((div(tick,4294967296)::bigint << 32) | mod(tick,4294967296)::bigint)`

func ensureChangeClock(ctx context.Context, tx pgx.Tx) error {
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", changeClockTable).Scan(&exists); err != nil || exists {
		return err
	}
	// Different schema locks can be held by two simultaneous first watches.
	for _, q := range []string{
		"SELECT pg_advisory_xact_lock(hashtext('ferretdb deployment clock'))",
		"CREATE SCHEMA IF NOT EXISTS " + deploymentSchema,
		"CREATE TABLE IF NOT EXISTS " + changeClockTable + " (singleton boolean PRIMARY KEY CHECK(singleton), tick numeric(20,0) NOT NULL)",
		"INSERT INTO " + changeClockTable + " VALUES (true,0) ON CONFLICT DO NOTHING",
	} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func (j *changeJournal) triggerFunctionSQL() string {
	var namespaceCondition, namespaceValue string
	if j.databaseWide {
		namespaceCondition = "IF collection_name IS NULL OR left(collection_name, 7) = 'system.' THEN RETURN NULL; END IF;"
		namespaceValue = ", collection_name"
	}
	metadata := pgx.Identifier{j.dbName, metadataTableName}.Sanitize()
	body := fmt.Sprintf(`
DECLARE
    before_doc jsonb;
    after_doc jsonb;
    op text := lower(TG_OP);
    event_seq bigint;
    shared_time bigint;
    event_bytes bigint;
    cumulative_bytes bigint;
    event_time timestamptz;
    collection_name text;
    collection_uuid text;
    images_disabled boolean;
BEGIN
    IF TG_LEVEL = 'STATEMENT' THEN
     PERFORM tick FROM %[6]s FOR UPDATE;
     PERFORM seq FROM %[1]s WHERE seq = 0 FOR UPDATE;
     RETURN NULL;
    END IF;
    SELECT %[2]s->>'_id', %[2]s->>'uuid', %[2]s->>'changeStreamImages' IS DISTINCT FROM 'true'
     INTO collection_name, collection_uuid, images_disabled FROM %[3]s
     WHERE %[2]s->'table' = to_jsonb(TG_TABLE_NAME::text);
    %[4]s
    IF TG_OP <> 'INSERT' THEN before_doc := OLD.%[2]s; END IF;
    IF TG_OP <> 'DELETE' THEN after_doc := NEW.%[2]s; END IF;
    IF TG_OP = 'UPDATE' THEN
     IF before_doc IS NOT DISTINCT FROM after_doc THEN RETURN NULL; END IF;
     IF current_setting('ferretdb.change_replacement', true) = 'on' THEN op := 'replace'; END IF;
    END IF;
    -- The database AFTER trigger fires first by name. When both journals
    -- are active the collection trigger reuses the time for this exact row.
    IF TG_NAME = '_ferretdb_change_db' OR left(collection_name,7) = 'system.' OR NOT EXISTS (
        SELECT 1 FROM pg_trigger WHERE tgrelid = TG_RELID AND tgname = '_ferretdb_change_db' AND tgenabled <> 'D'
    ) THEN
        %[7]s RETURNING %[8]s INTO STRICT shared_time;
    ELSE
        SELECT %[8]s INTO STRICT shared_time FROM %[6]s;
    END IF;
    IF images_disabled THEN op := '!' || op; END IF;
    op := '@' || shared_time || ':' || coalesce(nullif(collection_uuid, '') || '|', '') || op;
    event_bytes := coalesce(octet_length(before_doc::text), 0) + coalesce(octet_length(after_doc::text), 0);

    UPDATE %[1]s SET total = total + 1, bytes = bytes + event_bytes,
     wall_time = greatest(wall_time, clock_timestamp()) WHERE seq = 0
     RETURNING total, bytes, wall_time INTO event_seq, cumulative_bytes, event_time;

    INSERT INTO %[1]s VALUES (event_seq, event_seq, cumulative_bytes, event_time, op, before_doc, after_doc%[5]s);
    DELETE FROM %[1]s WHERE seq > 0 AND seq < event_seq AND
     (seq <= event_seq - 10000 OR bytes <= cumulative_bytes - 67108864);
    RETURN NULL;
END;
`, j.table, DefaultColumn, metadata, namespaceCondition, namespaceValue, changeClockTable, advanceChangeClock, packedChangeTime)
	return "CREATE OR REPLACE FUNCTION " + j.table + "() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS " + quoteString(body)
}

// SetChangeStreamImages serializes changes to image policy with collection writes.
func (r *Registry) SetChangeStreamImages(ctx context.Context, dbName, name string, enabled bool, validation backends.ValidationOptions) error {
	p, err := r.getPool(ctx)
	if err != nil {
		return err
	}
	if r.YugabyteDB() {
		return backends.ErrChangeJournalUnsupported
	}
	r.rw.Lock()
	defer r.rw.Unlock()
	c := r.collectionGet(dbName, name)
	if c == nil {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
			return err
		}
		if err := readCollectionMetadata(ctx, tx, dbName, c); err != nil {
			return err
		}
		table := pgx.Identifier{dbName, c.TableName}.Sanitize()
		if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		if err := refreshImageTriggers(ctx, tx, dbName, c); err != nil {
			return err
		}
		previous := c.Validation
		change := backends.CollectionChange{Operation: "modify", Name: c.Name, UUID: c.UUID,
			CappedSize: c.CappedSize, CappedDocuments: c.CappedDocuments,
			ImagesEnabled:  c.ChangeStreamImages != nil && *c.ChangeStreamImages,
			ModifiedImages: &enabled, Validation: validation, PreviousValidation: &previous}
		c.Validation.Apply(validation)
		c.ChangeStreamImages = &enabled
		q := fmt.Sprintf("UPDATE %[1]s SET %[2]s = $1 WHERE %[2]s->>'table' = $2",
			pgx.Identifier{dbName, metadataTableName}.Sanitize(), DefaultColumn)
		if _, err := tx.Exec(ctx, q, c, c.TableName); err != nil {
			return err
		}
		return recordWatchedCollectionChanges(ctx, tx, dbName, c.changeJournalID(), change)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return err
	}
	r.colls[dbName][name] = c
	return nil
}

// refreshJournalTriggerFunction upgrades an existing journal without changing its history.
func (j *changeJournal) refreshJournalTriggerFunction(ctx context.Context, tx pgx.Tx) error {
	var legacy bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_proc
		WHERE oid = pg_catalog.to_regprocedure($1) AND (strpos(prosrc, 'collection_uuid') = 0 OR strpos(prosrc,$2)=0))`,
		j.table+"()", changeClockTable).Scan(&legacy); err != nil || !legacy {
		return err
	}
	if err := ensureChangeClock(ctx, tx); err != nil {
		return err
	}
	// Preserve both legacy sequence-based timestamps and the previous
	// per-schema clock, which can run ahead of wall time after rollover.
	old := pgx.Identifier{j.dbName, backends.ReservedPrefix + "change_clock"}.Sanitize()
	var hasClock bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", old).Scan(&hasClock); err != nil {
		return err
	}
	source := "SELECT floor(extract(epoch FROM wall_time))*4294967296+total FROM " + j.table + " WHERE seq=0 AND total>0"
	if hasClock {
		source = "SELECT tick FROM " + old
	}
	if _, err := tx.Exec(ctx, "UPDATE "+changeClockTable+" SET tick=greatest(tick,("+source+"))"); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, j.triggerFunctionSQL())
	return err
}

func (j *changeJournal) create(ctx context.Context, tx pgx.Tx) error {
	if err := ensureChangeClock(ctx, tx); err != nil {
		return err
	}
	var namespaceColumn string
	if j.databaseWide {
		namespaceColumn = ", collection text"
	}
	statements := []string{
		"CREATE TABLE " + j.table + ` (
   seq bigint PRIMARY KEY, total bigint NOT NULL, bytes bigint NOT NULL, wall_time timestamptz NOT NULL,
   operation text, before_image jsonb, after_image jsonb` + namespaceColumn + ")",
		"INSERT INTO " + j.table + " (seq, total, bytes, wall_time) VALUES (0, 0, 0, '-infinity')",
		j.triggerFunctionSQL(),
		"CREATE INDEX ON " + j.table + " (bytes) WHERE seq > 0",
	}

	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
	}
	if j.databaseWide && deploymentDatabase(j.dbName) {
		active, err := deploymentActive(ctx, tx)
		if err != nil {
			return err
		}
		if active {
			return j.attachDeployment(ctx, tx)
		}
	}
	return nil
}

func (j *changeJournal) installTriggers(ctx context.Context, tx pgx.Tx, source string) error {
	if err := j.refreshJournalTriggerFunction(ctx, tx); err != nil {
		return err
	}
	lock, event := "_ferretdb_changes_lock", "_ferretdb_changes"
	if j.databaseWide {
		// PostgreSQL fires triggers of the same kind in name order. Acquire
		// the shared database head before any collection journal head.
		lock, event = "_ferretdb_change_db_lock", "_ferretdb_change_db"
	}
	// The statement trigger locks the head before touching document rows.
	for _, statement := range []string{
		"CREATE TRIGGER " + lock + " BEFORE INSERT OR UPDATE OR DELETE ON " + source +
			" FOR EACH STATEMENT EXECUTE FUNCTION " + j.table + "()",
		"CREATE TRIGGER " + event + " AFTER INSERT OR UPDATE OR DELETE ON " + source +
			" FOR EACH ROW EXECUTE FUNCTION " + j.table + "()",
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (j *changeJournal) Read(ctx context.Context, sequence int64, limit int) (backends.ChangeBatch, error) {
	valid, retired, args, err := j.collectionJournalScope(sequence, limit)
	if err != nil {
		return backends.ChangeBatch{}, err
	}

	database := "''::text"
	if j.deployment {
		database = "db_name"
	}
	namespace := "''::text"
	if j.databaseWide {
		namespace = "collection"
	}

	// Read the bounds and the limited page in a single statement snapshot.
	q := fmt.Sprintf(`SELECT bounds.earliest, head.total, events.seq, events.wall_time,
  events.operation, events.before_image, events.after_image, coalesce(events.collection, ''),coalesce(events.db_name,''), (%[3]s), %[4]s
  FROM %[1]s AS head
  CROSS JOIN (SELECT coalesce(min(seq), 0) AS earliest FROM %[1]s WHERE seq > 0) AS bounds
  LEFT JOIN LATERAL (
   SELECT seq, wall_time, operation, before_image, after_image, %[2]s AS collection,%[5]s AS db_name FROM %[1]s
   WHERE seq > $1 AND seq > 0 ORDER BY seq LIMIT $2
  ) AS events ON true
  WHERE head.seq = 0 ORDER BY events.seq`, j.table, namespace, valid, retired, database)
	rows, err := j.pool.Query(ctx, q, args...)
	if err != nil {
		return backends.ChangeBatch{}, changeReadError(err)
	}
	defer rows.Close()
	var batch backends.ChangeBatch
	for rows.Next() {
		var seq *int64
		var op *string
		var before, after []byte
		var record backends.ChangeRecord
		var wallTime *time.Time
		var sameCollection bool
		if err := rows.Scan(&batch.Earliest, &batch.Latest, &seq, &wallTime, &op, &before, &after, &record.Collection, &record.Database, &sameCollection, &batch.Retired); err != nil {
			return backends.ChangeBatch{}, err
		}
		if !sameCollection {
			return backends.ChangeBatch{}, backends.ErrChangeJournalInvalidated
		}
		if seq == nil {
			continue
		}
		record.Sequence = *seq
		record.WallTime = *wallTime
		if err := record.DecodeJournalOperation(*op); err != nil {
			return backends.ChangeBatch{}, err
		}
		if before != nil {
			if record.Before, err = sjson.Unmarshal(before); err != nil {
				return backends.ChangeBatch{}, err
			}
		}
		if after != nil {
			if record.After, err = sjson.Unmarshal(after); err != nil {
				return backends.ChangeBatch{}, err
			}
		}
		batch.Records = append(batch.Records, record)
	}
	return batch, changeReadError(rows.Err())
}

func (j *changeJournal) collectionJournalScope(sequence int64, limit int) (string, string, []any, error) {
	args := []any{sequence, limit}
	if j.deployment {
		return "head.operation=$3", "false", append(args, j.id), nil
	}
	if j.databaseWide {
		state := pgx.Identifier{j.dbName, databaseJournalState}.Sanitize()
		retired := pgx.Identifier{j.dbName, retiredCollectionJournals}.Sanitize()
		closed := "EXISTS(SELECT 1 FROM " + retired + " WHERE id = $3 AND name = $4)"
		valid := "EXISTS(SELECT 1 FROM " + state + " WHERE slot = 1 AND id = $3) OR " + closed
		return valid, closed, append(args, j.id, backends.DatabaseChangeJournalNamespace), nil
	}
	key, err := sjson.MarshalJSONBValue(j.name)
	if err != nil {
		return "", "", nil, err
	}
	metadata := pgx.Identifier{j.dbName, metadataTableName}.Sanitize()
	valid := fmt.Sprintf("EXISTS(SELECT 1 FROM %s WHERE %s = $3 AND COALESCE(%s->>'journalID', %s->>'uuid') = $4)",
		metadata, IDColumn, DefaultColumn, DefaultColumn)
	retired := pgx.Identifier{j.dbName, retiredCollectionJournals}.Sanitize()
	closed := fmt.Sprintf("EXISTS(SELECT 1 FROM %s WHERE name = $5 AND id = $4)", retired)
	valid += " OR " + closed
	args = append(args, key, j.id, j.name)
	if j.pending {
		pending := pgx.Identifier{j.dbName, pendingCollectionJournals}.Sanitize()
		valid += fmt.Sprintf(" OR EXISTS(SELECT 1 FROM %s WHERE name = $5 AND id = $4)", pending)
	}
	return valid, closed, args, nil
}

func changeReadError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.UndefinedTable {
		return backends.ErrChangeJournalInvalidated
	}
	return err
}

// MarkJournalUpdate records the modifier paths on events inserted by this
// transaction. Source-table locks keep the active journals stable during the update.
func (c *Collection) MarkJournalUpdate(ctx context.Context, tx pgx.Tx, dbName string, paths backends.UpdateJournalPaths, count int32) error {
	operation, err := paths.JournalOperation()
	if err != nil {
		return err
	}
	databaseID, err := databaseJournalID(ctx, tx, dbName)
	if err != nil {
		return err
	}
	for _, id := range []string{c.changeJournalID(), databaseID} {
		if id == "" {
			continue
		}
		table := changeJournalName(dbName, id)
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			continue
		}
		q := fmt.Sprintf(`UPDATE %[1]s SET operation = left(operation, length(operation) - 6) || $1
			WHERE seq > greatest(0, (SELECT total FROM %[1]s WHERE seq = 0) - $2::bigint)
			AND right(operation, 6) = 'update' AND xmin = pg_current_xact_id()::xid`, table)
		if _, err := tx.Exec(ctx, q, operation, int64(count)); err != nil {
			return err
		}
	}
	return nil
}

// SetValidation updates the persisted collection rules.
func (r *Registry) SetValidation(ctx context.Context, dbName, name string, options backends.ValidationOptions) error {
	p, err := r.getPool(ctx)
	if err != nil {
		return err
	}
	if r.YugabyteDB() {
		return backends.ErrValidationUnsupported
	}
	r.rw.Lock()
	defer r.rw.Unlock()
	c := r.collectionGet(dbName, name)
	if c == nil {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if err := lockDatabaseJournalDDL(ctx, tx, dbName); err != nil {
			return err
		}
		if err := readCollectionMetadata(ctx, tx, dbName, c); err != nil {
			return err
		}
		table := pgx.Identifier{dbName, c.TableName}.Sanitize()
		if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		previous := c.Validation
		c.Validation.Apply(options)
		q := fmt.Sprintf("UPDATE %[1]s SET %[2]s = $1 WHERE %[2]s->>'table' = $2",
			pgx.Identifier{dbName, metadataTableName}.Sanitize(), DefaultColumn)
		if _, err := tx.Exec(ctx, q, c, c.TableName); err != nil {
			return err
		}
		change := backends.CollectionChange{Operation: "modify", Name: c.Name, UUID: c.UUID,
			Validation: options, PreviousValidation: &previous, CappedSize: c.CappedSize, CappedDocuments: c.CappedDocuments,
			ImagesEnabled: c.ChangeStreamImages != nil && *c.ChangeStreamImages}
		return recordWatchedCollectionChanges(ctx, tx, dbName, c.changeJournalID(), change)

	})
	if errors.Is(err, pgx.ErrNoRows) {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return err
	}
	r.colls[dbName][name] = c
	return nil
}

func refreshImageTriggers(ctx context.Context, tx pgx.Tx, dbName string, c *Collection) error {
	collectionJournal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, c.changeJournalID())}
	if err := collectionJournal.refreshJournalTriggerFunction(ctx, tx); err != nil {
		return err
	}
	id, err := databaseJournalID(ctx, tx, dbName)
	if err != nil {
		return err
	}
	if id != "" {
		journal := &changeJournal{dbName: dbName, table: changeJournalName(dbName, id), databaseWide: true}
		if err := journal.refreshJournalTriggerFunction(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}
