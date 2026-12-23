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

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func timeSeriesBucketCatalog(table string) string {
	return journalIdentifier(table + timeSeriesCatalogSuffix)
}

const (
	timeSeriesCatalogSuffix  = "__ferretdb_bucket_catalog"
	timeSeriesCounterSuffix  = "__ferretdb_bucket_counters"
	timeSeriesClosureTrigger = "__ferretdb_bucket_closed_memory"
)

func timeSeriesBucketCounters(table string) string {
	return journalIdentifier(table + timeSeriesCounterSuffix)
}

func ensureTimeSeriesBucketCounters(ctx context.Context, tx *fsql.Tx, table string) error {
	_, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+timeSeriesBucketCounters(table)+` (
		id INTEGER PRIMARY KEY CHECK (id = 1), inserts INTEGER NOT NULL,
		updates INTEGER NOT NULL, measurements INTEGER NOT NULL, closed_count INTEGER NOT NULL DEFAULT 0,
		closed_schema INTEGER NOT NULL DEFAULT 0, closed_size INTEGER NOT NULL DEFAULT 0,
		closed_time_forward INTEGER NOT NULL DEFAULT 0, reopened INTEGER NOT NULL DEFAULT 0,
		archived_time_backward INTEGER NOT NULL DEFAULT 0, closed_reopening INTEGER NOT NULL DEFAULT 0,
		fetched INTEGER NOT NULL DEFAULT 0, queried INTEGER NOT NULL DEFAULT 0, queries_failed INTEGER NOT NULL DEFAULT 0,
		opened_metadata INTEGER NOT NULL DEFAULT 0, kept_open_large INTEGER NOT NULL DEFAULT 0,
		converted_unsorted INTEGER NOT NULL DEFAULT 0, closed_cache INTEGER NOT NULL DEFAULT 0,
 archived_memory INTEGER NOT NULL DEFAULT 0, closed_memory INTEGER NOT NULL DEFAULT 0,
 cache_target INTEGER NOT NULL DEFAULT 0, batch_watermark INTEGER
	) STRICT`)
	return err
}

// ensureTimeSeriesCounterColumns adds counters introduced after the table
// was created without resetting its existing totals.
func ensureTimeSeriesCounterColumns(ctx context.Context, tx *fsql.Tx, table string) error {
	for _, column := range []string{"closed_count", "closed_schema", "closed_size", "closed_time_forward", "reopened", "archived_time_backward", "closed_reopening", "fetched", "queried", "queries_failed", "opened_metadata", "kept_open_large", "converted_unsorted", "closed_cache", "cache_target", "archived_memory", "closed_memory"} {
		var exists bool
		q := "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)"
		if err := tx.QueryRowContext(ctx, q, table+timeSeriesCounterSuffix, column).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			q = "ALTER TABLE " + timeSeriesBucketCounters(table) + " ADD COLUMN " + column + " INTEGER NOT NULL DEFAULT 0"
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
	}
	var hasWatermark bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = 'batch_watermark')",
		table+timeSeriesCounterSuffix).Scan(&hasWatermark); err != nil {
		return err
	}
	if !hasWatermark {
		_, err := tx.ExecContext(ctx, "ALTER TABLE "+timeSeriesBucketCounters(table)+" ADD COLUMN batch_watermark INTEGER")
		return err
	}
	return nil
}

func ensureTimeSeriesClosureTrigger(ctx context.Context, tx *fsql.Tx, table string) error {
	trigger := journalIdentifier(table + timeSeriesClosureTrigger)
	for _, suffix := range []string{"__ferretdb_bucket_closed_cache_pressure", "__ferretdb_bucket_closed_reopen_schema", "__ferretdb_bucket_closed", "__ferretdb_bucket_closed_lookup_stats"} {
		if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+journalIdentifier(table+suffix)); err != nil {
			return err
		}
	}
	q := fmt.Sprintf(`CREATE TRIGGER IF NOT EXISTS %[1]s AFTER UPDATE OF closure_reason ON %[2]s
		WHEN OLD.closure_reason <> NEW.closure_reason BEGIN
			INSERT INTO %[3]s (id, inserts, updates, measurements, closed_count, closed_schema, closed_size, closed_time_forward, reopened, archived_time_backward, closed_reopening, fetched, queried,closed_cache,archived_memory,closed_memory)
			VALUES (1, 0, 0, 0, NEW.closure_reason = %[4]d, NEW.closure_reason IN (%[5]d, %[10]d), NEW.closure_reason = %[6]d,
				NEW.closure_reason = %[7]d, OLD.closure_reason IN (%[7]d, %[8]d, %[9]d,%[12]d,%[13]d) AND NEW.closure_reason IN (0, %[10]d),
				NEW.closure_reason = %[8]d, NEW.closure_reason = %[9]d,
				OLD.closure_reason IN (%[8]d,%[12]d) AND NEW.closure_reason IN (0, %[10]d),
				OLD.closure_reason IN (%[7]d, %[9]d,%[13]d) AND NEW.closure_reason IN (0, %[10]d), NEW.closure_reason = %[11]d, NEW.closure_reason = %[12]d, NEW.closure_reason = %[13]d)
			ON CONFLICT(id) DO UPDATE SET closed_count = closed_count + excluded.closed_count, closed_cache=closed_cache+excluded.closed_cache,
 archived_memory=archived_memory+excluded.archived_memory, closed_memory=closed_memory+excluded.closed_memory,
				closed_schema = closed_schema + excluded.closed_schema, closed_size = closed_size + excluded.closed_size,
				closed_time_forward = closed_time_forward + excluded.closed_time_forward, reopened = reopened + excluded.reopened,
				archived_time_backward = archived_time_backward + excluded.archived_time_backward,
				closed_reopening = closed_reopening + excluded.closed_reopening,
				fetched = fetched + excluded.fetched, queried = queried + excluded.queried;
		END`, trigger, timeSeriesBucketCatalog(table), timeSeriesBucketCounters(table),
		timeSeriesClosedByCount, timeSeriesClosedBySchema, timeSeriesClosedBySize, timeSeriesClosedByTimeForward,
		timeSeriesArchivedByTimeBackward, timeSeriesClosedByReopening, timeSeriesClosedBySchemaOnReopen, timeSeriesClosedByCache, timeSeriesArchivedByMemory, timeSeriesClosedByMemory)
	_, err := tx.ExecContext(ctx, q)
	return err
}

// TimeSeriesInsertWatermark records the last live measurement before a batch
// so assignment can distinguish pending measurements from committed ones.
func TimeSeriesInsertWatermark(ctx context.Context, tx *fsql.Tx, table string) (int64, error) {
	q := fmt.Sprintf("SELECT COALESCE(max(%s), 0) FROM %s", RecordIDColumn, journalIdentifier(table))
	var watermark int64
	if err := tx.QueryRowContext(ctx, q).Scan(&watermark); err != nil {
		return 0, err
	}
	// Reserve half of the connection page cache for other work. SQLite
	// expresses negative cache sizes in KiB and positive ones in pages.
	// Sample once per batch so measurements in one write share a target.
	q = fmt.Sprintf(`INSERT INTO %s (id,inserts,updates,measurements,batch_watermark,cache_target)
 VALUES (1,0,0,0,?,(SELECT min(%d,max(1,
 (CASE WHEN cache_size < 0 THEN -cache_size * 1024 ELSE cache_size * page_size END)
 / 2 / max(1,(SELECT count(*) FROM %s WHERE closure_reason IN (0,%d,%d)))))
 FROM pragma_cache_size, pragma_page_size))
 ON CONFLICT(id) DO UPDATE SET batch_watermark=excluded.batch_watermark,cache_target=excluded.cache_target`,
		timeSeriesBucketCounters(table), timeSeriesBucketTargetSize, timeSeriesBucketCatalog(table), timeSeriesArchivedByTimeBackward, timeSeriesArchivedByMemory)
	_, err := tx.ExecContext(ctx, q, watermark)
	return watermark, err
}

// RecordTimeSeriesInserts counts one commit per touched bucket. It shares the
// measurements' transaction, so retrying a rolled-back batch counts it once.
func RecordTimeSeriesInserts(ctx context.Context, tx *fsql.Tx, table string, opts backends.TimeSeriesOptions, watermark int64) error {
	keys := newTimeSeriesBucketKeys(opts)
	// Measurements in one batch can be ordered together. A bucket becomes
	// unsorted when a new batch contains a timestamp earlier than a previously
	// committed timestamp in that bucket.
	q := fmt.Sprintf(`UPDATE %[1]s SET unsorted = 1 WHERE unsorted = 0 AND id IN (
		SELECT incoming.%[2]s FROM %[3]s AS incoming
		WHERE incoming.%[4]s > ?1 AND incoming.%[2]s <= ?1
		GROUP BY incoming.%[2]s
		HAVING min(incoming.%[5]s) < (
			SELECT max(prior.%[5]s) FROM %[3]s AS prior
			WHERE prior.%[2]s = incoming.%[2]s AND prior.%[4]s <= ?1
		)
	)`, timeSeriesBucketCatalog(table), timeSeriesBucketID, journalIdentifier(table), RecordIDColumn, keys.timestamp)
	result, err := tx.ExecContext(ctx, q, watermark)
	if err != nil {
		return err
	}
	converted, err := result.RowsAffected()
	if err != nil {
		return err
	}
	q = fmt.Sprintf(`INSERT INTO %[1]s (id, inserts, updates, measurements, converted_unsorted)
		SELECT 1, count(DISTINCT CASE WHEN %[2]s > ?1 THEN %[2]s END),
			count(DISTINCT CASE WHEN %[2]s <= ?1 THEN %[2]s END), count(*), ?2
		FROM %[3]s WHERE %[4]s > ?1 AND %[2]s IS NOT NULL
		ON CONFLICT(id) DO UPDATE SET inserts = inserts + excluded.inserts,
			updates = updates + excluded.updates, measurements = measurements + excluded.measurements,
			converted_unsorted = converted_unsorted + excluded.converted_unsorted, batch_watermark = NULL`,
		timeSeriesBucketCounters(table), timeSeriesBucketID, journalIdentifier(table), RecordIDColumn)
	if _, err = tx.ExecContext(ctx, q, watermark, converted); err != nil {
		return err
	}
	return trimBucketCatalog(ctx, tx, table)
}

// measurementBytes excludes the metadata value and its SJSON schema entry
// so repeated metadata is not charged to every measurement in the bucket.
func (keys timeSeriesBucketKeys) measurementBytes(column string) string {
	if keys.metadataPath != "" {
		schemaPath := LabelLiteral(`$."$s".p.` + keys.metadataPath)
		column = fmt.Sprintf("jsonb_remove(%s, %s, %s)", column, LabelLiteral("$."+keys.metadataPath), schemaPath)
	}
	return "length(CAST(" + column + " AS BLOB))"
}

// schemaTree traverses the SJSON schema with bucket metadata removed.
func (keys timeSeriesBucketKeys) schemaTree(column string) string {
	schema := `jsonb_extract(` + column + `, '$."$s"')`
	if keys.metadataPath != "" {
		schema = fmt.Sprintf("jsonb_remove(%s, %s)", schema, LabelLiteral("$.p."+keys.metadataPath))
	}
	return "json_tree(" + schema + ")"
}

const timeSeriesSchemaCategory = "CASE WHEN atom IN ('int', 'long', 'double') THEN 'number' ELSE atom END"

// schemaFields returns BSON type categories keyed by structural path.
func (keys timeSeriesBucketKeys) schemaFields(column string) string {
	return "SELECT fullkey AS path, " + timeSeriesSchemaCategory + " AS kind FROM " + keys.schemaTree(column) +
		" WHERE key = 't' AND type = 'text'"
}

// ensureTimeSeriesBucketCatalog records summaries for assigned bucket IDs.
// Legacy rows without an ID retain their existing expiration behavior.
func ensureTimeSeriesBucketCatalog(ctx context.Context, tx *fsql.Tx, table string, keys timeSeriesBucketKeys, rebuild bool) error {
	catalog := timeSeriesBucketCatalog(table)
	tableID := journalIdentifier(table)
	assignmentTrigger := journalIdentifier(table + "__ferretdb_bucket_catalog_assign")
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?)",
		table+"__ferretdb_bucket_catalog_assign").Scan(&installed); err != nil {
		return err
	}
	if installed && !rebuild {
		return nil
	}
	if rebuild {
		for _, suffix := range []string{"assign", "delete", "update"} {
			if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+journalIdentifier(table+"__ferretdb_bucket_catalog_"+suffix)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+catalog); err != nil {
			return err
		}
	}

	// All definitions, initial summaries, and trigger installation commit together.
	statements := []string{
		"CREATE TABLE " + catalog + " (id INTEGER PRIMARY KEY, start INTEGER NOT NULL, earliest INTEGER, latest INTEGER, measurements INTEGER NOT NULL, bytes INTEGER NOT NULL, schema TEXT NOT NULL DEFAULT '{}', closure_reason INTEGER NOT NULL DEFAULT 0, kept_open_large INTEGER NOT NULL DEFAULT 0, unsorted INTEGER NOT NULL DEFAULT 0) STRICT",
		fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s, %s)", journalIdentifier(table+"__ferretdb_bucket_catalog_members"),
			tableID, timeSeriesBucketID, keys.timestamp),
		fmt.Sprintf("CREATE INDEX %s ON %s (latest)", journalIdentifier(table+"__ferretdb_bucket_catalog_expiry"), catalog),
		fmt.Sprintf(`INSERT INTO %[1]s (id, start, earliest, latest, measurements, bytes)
			SELECT %[2]s, min(%[3]s), min(%[4]s), max(%[4]s), count(*), sum(%[5]s)
			FROM %[6]s WHERE %[2]s IS NOT NULL GROUP BY %[2]s`,
			catalog, timeSeriesBucketID, timeSeriesBucketStart, keys.timestamp, keys.measurementBytes(DefaultColumn), tableID),
		fmt.Sprintf(`UPDATE %[1]s SET schema = COALESCE((
			SELECT json_group_object(path, kind) FROM (
				SELECT schema.fullkey AS path, CASE WHEN min(%[5]s) = max(%[5]s)
					THEN min(%[5]s) ELSE 'conflict' END AS kind
				FROM %[2]s AS member JOIN %[3]s AS schema
				WHERE member.%[4]s = %[1]s.id AND schema.key = 't' AND schema.type = 'text'
				GROUP BY schema.fullkey
			)
		), '{}')`, catalog, tableID, keys.schemaTree("member."+DefaultColumn), timeSeriesBucketID, timeSeriesSchemaCategory),
		fmt.Sprintf(`CREATE TRIGGER %[1]s AFTER UPDATE OF %[2]s ON %[3]s
			WHEN OLD.%[2]s IS NULL AND NEW.%[2]s IS NOT NULL BEGIN
				INSERT INTO %[4]s (id, start, earliest, latest, measurements, bytes, schema)
				VALUES (NEW.%[2]s, NEW.%[5]s, NEW.%[6]s, NEW.%[6]s, 1, %[7]s,
					(SELECT json_group_object(path, kind) FROM (%[8]s)))
				ON CONFLICT(id) DO UPDATE SET earliest = min(earliest, excluded.earliest),
					latest = max(latest, excluded.latest), measurements = measurements + 1, bytes = bytes + excluded.bytes,
					schema = json_patch(schema, excluded.schema);
			END`, assignmentTrigger, timeSeriesBucketID, tableID, catalog, timeSeriesBucketStart, keys.timestamp, keys.measurementBytes("NEW."+DefaultColumn),
			keys.schemaFields("NEW."+DefaultColumn)),
		fmt.Sprintf(`CREATE TRIGGER %[1]s AFTER DELETE ON %[2]s WHEN OLD.%[3]s IS NOT NULL BEGIN
			UPDATE %[4]s SET measurements = measurements - 1, bytes = bytes - %[5]s,
				earliest = CASE WHEN earliest = OLD.%[6]s THEN
					(SELECT min(%[6]s) FROM %[2]s WHERE %[3]s = OLD.%[3]s) ELSE earliest END,
				latest = CASE WHEN latest = OLD.%[6]s THEN
					(SELECT max(%[6]s) FROM %[2]s WHERE %[3]s = OLD.%[3]s) ELSE latest END
				WHERE id = OLD.%[3]s;
			DELETE FROM %[4]s WHERE id = OLD.%[3]s AND measurements = 0;
		END`, journalIdentifier(table+"__ferretdb_bucket_catalog_delete"),
			tableID, timeSeriesBucketID, catalog, keys.measurementBytes("OLD."+DefaultColumn), keys.timestamp),
		fmt.Sprintf(`CREATE TRIGGER %[1]s AFTER UPDATE OF %[2]s ON %[3]s WHEN NEW.%[4]s IS NOT NULL BEGIN
			UPDATE %[5]s SET bytes = bytes - %[7]s + %[8]s,
				earliest = CASE WHEN OLD.%[6]s IS NEW.%[6]s THEN earliest ELSE
					(SELECT min(%[6]s) FROM %[3]s WHERE %[4]s = NEW.%[4]s) END,
				latest = CASE WHEN OLD.%[6]s IS NEW.%[6]s THEN latest ELSE
					(SELECT max(%[6]s) FROM %[3]s WHERE %[4]s = NEW.%[4]s) END
				WHERE id = NEW.%[4]s;
		END`, journalIdentifier(table+"__ferretdb_bucket_catalog_update"),
			DefaultColumn, tableID, timeSeriesBucketID, catalog, keys.timestamp,
			keys.measurementBytes("OLD."+DefaultColumn), keys.measurementBytes("NEW."+DefaultColumn)),
	}
	for _, q := range statements {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// TimeSeriesBucketRows opens an ordered snapshot of the assigned measurements
// in the logical collection's bucket namespace.
func (r *Registry) TimeSeriesBucketRows(
	ctx context.Context, dbName, name string,
) (*fsql.Rows, *Collection, error) {
	db, c, err := r.timeSeriesBucketSource(ctx, dbName, name)
	if err != nil || c == nil {
		return nil, nil, err
	}

	q := fmt.Sprintf(`SELECT c.id, c.start, m.%[1]s FROM %[2]s AS c
		JOIN %[3]s AS m ON m.%[4]s = c.id ORDER BY c.id, m.%[5]s`,
		DefaultColumn, timeSeriesBucketCatalog(c.TableName), journalIdentifier(c.TableName), timeSeriesBucketID, RecordIDColumn)
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	return rows, c, nil
}

// CountTimeSeriesBuckets counts the assigned buckets in the logical
// collection's bucket namespace without decoding measurements.
func (r *Registry) CountTimeSeriesBuckets(ctx context.Context, dbName, name string) (int64, error) {
	db, c, err := r.timeSeriesBucketSource(ctx, dbName, name)
	if err != nil || c == nil {
		return 0, err
	}
	var count int64
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM "+timeSeriesBucketCatalog(c.TableName)).Scan(&count)
	return count, err
}

// TimeSeriesStats reports bucket count and average SQLite bucket data bytes.
func (r *Registry) TimeSeriesStats(ctx context.Context, dbName, name string) (*backends.TimeSeriesBucketStats, error) {
	db, c, err := r.timeSeriesBucketSource(ctx, dbName, name)
	if err != nil || c == nil {
		return nil, err
	}
	keys := newTimeSeriesBucketKeys(c.Settings.TimeSeries)
	bucketBytes := "b.bytes"
	if c.Settings.TimeSeries.HasMetaField {
		value := "m." + DefaultColumn
		bucketBytes += fmt.Sprintf(` + COALESCE((
			SELECT length(CAST(%s AS BLOB)) - %s FROM %s AS m
			WHERE m.%s = b.id LIMIT 1
		), 0)`, value, keys.measurementBytes(value), journalIdentifier(c.TableName), timeSeriesBucketID)
	}
	q := fmt.Sprintf(`SELECT count(*), COALESCE(CAST(avg(%[1]s) AS INTEGER), 0),
		COALESCE((SELECT inserts FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT updates FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT measurements FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT closed_count FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT closed_schema FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT closed_size FROM %[3]s WHERE id = 1), 0),
 COALESCE((SELECT closed_cache FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT closed_time_forward FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT reopened FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT archived_time_backward FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT closed_reopening FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT fetched FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT queried FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT queries_failed FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT opened_metadata FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT kept_open_large FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT converted_unsorted FROM %[3]s WHERE id = 1), 0),
		COALESCE((SELECT archived_memory FROM %[3]s WHERE id=1),0),
 COALESCE((SELECT closed_memory FROM %[3]s WHERE id=1),0),
 count(*) FILTER (WHERE b.closure_reason IN (0, %[4]d,%[5]d))
		FROM %[2]s AS b`, bucketBytes, timeSeriesBucketCatalog(c.TableName), timeSeriesBucketCounters(c.TableName),
		timeSeriesArchivedByTimeBackward, timeSeriesArchivedByMemory)
	var stats backends.TimeSeriesBucketStats
	if err := db.QueryRowContext(ctx, q).Scan(
		&stats.Count, &stats.AverageSize, &stats.Inserts, &stats.Updates, &stats.MeasurementsCommitted, &stats.ClosedDueToCount,
		&stats.ClosedDueToSchema, &stats.ClosedDueToSize, &stats.ClosedDueToCachePressure, &stats.ClosedDueToTimeForward, &stats.Reopened,
		&stats.ArchivedDueToTimeBackward, &stats.ClosedDueToReopening, &stats.Fetched, &stats.Queried, &stats.QueriesFailed,
		&stats.OpenedDueToMetadata, &stats.KeptOpenDueToLargeMeasurements, &stats.ConvertedToUnsorted, &stats.ArchivedDueToMemoryThreshold, &stats.ClosedDueToMemoryThreshold, &stats.Active,
	); err != nil {
		return nil, err
	}
	return &stats, nil
}

// timeSeriesBucketSource resolves the virtual bucket namespace and upgrades
// older collections that have no catalog yet.
func (r *Registry) timeSeriesBucketSource(ctx context.Context, dbName, name string) (*fsql.DB, *Collection, error) {
	c, err := r.CollectionGet(ctx, dbName, name)
	if err != nil || c == nil || !c.TimeSeries() {
		return nil, nil, err
	}

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil, nil, nil
	}

	var installed bool
	if err := db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'trigger') AND
		EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table') AND
		EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'trigger')`,
		c.TableName+timeSeriesBucketAssign, c.TableName+timeSeriesCounterSuffix, c.TableName+timeSeriesClosureTrigger).Scan(&installed); err != nil {
		return nil, nil, err
	}
	if !installed {
		err := r.withTimeSeriesSettings(ctx, dbName, name, func(tx *fsql.Tx, current *Collection) error {
			c = current
			return EnsureTimeSeriesBucketAssignment(ctx, tx, c.TableName, c.Settings.TimeSeries)
		})
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) || errors.Is(err, backends.ErrTimeSeriesRequired) {
			return nil, nil, nil
		}
		if err != nil {
			return nil, nil, err
		}
	}

	return db, c, nil
}

// trimBucketCatalog models the working set of the persistent catalog. An
// open entry holds its schema and summary. An archived entry retains only
// the identity and window needed for a direct fetch. Neither transition
// removes the stored summary or measurements.
func trimBucketCatalog(ctx context.Context, tx *fsql.Tx, table string) error {
	const archivedBytes = 32
	const summaryBytes = 128
	catalog := timeSeriesBucketCatalog(table)
	q := fmt.Sprintf(`SELECT count(*),coalesce(sum(CASE WHEN closure_reason=0 THEN %d+length(CAST(schema AS BLOB)) ELSE 0 END),0),
 (SELECT max(0,CASE WHEN cache_size<0 THEN -cache_size*1024 ELSE cache_size*page_size END)/8 FROM pragma_cache_size,pragma_page_size)
 FROM %s WHERE closure_reason IN (0,%d,%d)`, summaryBytes-archivedBytes, catalog, timeSeriesArchivedByTimeBackward, timeSeriesArchivedByMemory)
	var active, extra, budget int64
	if err := tx.QueryRowContext(ctx, q).Scan(&active, &extra, &budget); err != nil {
		return err
	}
	excess := active*archivedBytes + extra - budget
	if excess <= 0 {
		return nil
	}
	// Archive the smallest least-recently-used prefix that frees enough
	// space. The window excludes the current row so the crossing row counts.
	if extra > 0 {
		q = fmt.Sprintf(`UPDATE %[1]s SET closure_reason=%[2]d WHERE id IN (
 SELECT id FROM (SELECT id,sum(%[3]d+length(CAST(schema AS BLOB))) OVER
 (ORDER BY last_used,id ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS freed
 FROM %[1]s WHERE closure_reason=0) WHERE coalesce(freed,0) < ?)`, catalog, timeSeriesArchivedByMemory, summaryBytes-archivedBytes)
		if _, err := tx.ExecContext(ctx, q, excess); err != nil {
			return err
		}
	}
	if closeCount := active - budget/archivedBytes; closeCount > 0 {
		q = fmt.Sprintf(`UPDATE %[1]s SET closure_reason=%[2]d WHERE id IN (
 SELECT id FROM %[1]s WHERE closure_reason IN (%[3]d,%[4]d)
 ORDER BY last_used,id LIMIT ?)`, catalog, timeSeriesClosedByMemory, timeSeriesArchivedByTimeBackward, timeSeriesArchivedByMemory)
		_, err := tx.ExecContext(ctx, q, closeCount)
		return err
	}
	return nil
}
