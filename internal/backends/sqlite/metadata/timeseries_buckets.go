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

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const (
	timeSeriesBucketAssign           = "__ferretdb_bucket_assign_memory"
	timeSeriesPreviousCacheAssign    = "__ferretdb_bucket_assign_cache_pressure"
	timeSeriesPreviousSchemaAssign   = "__ferretdb_bucket_assign_reopen_schema"
	timeSeriesPreviousPendingAssign  = "__ferretdb_bucket_assign_pending"
	timeSeriesPreviousReopenAssign   = "__ferretdb_bucket_assign_reopen_index"
	timeSeriesPreviousUnsortedAssign = "__ferretdb_bucket_assign_unsorted_stats"
	timeSeriesPreviousLargeAssign    = "__ferretdb_bucket_assign_large_stats"
	timeSeriesPreviousMetadataAssign = "__ferretdb_bucket_assign_metadata_stats"
	timeSeriesPreviousQueryAssign    = "__ferretdb_bucket_assign_query_stats"
	timeSeriesPreviousWindowAssign   = "__ferretdb_bucket_assign_time_windows"
	timeSeriesPreviousTimeAssign     = "__ferretdb_bucket_assign_time_rollover"
	timeSeriesPreviousClosureAssign  = "__ferretdb_bucket_assign_closure"
	timeSeriesPreviousCountAssign    = "__ferretdb_bucket_assign_count_closure"

	timeSeriesClosedByCount          = 1
	timeSeriesClosedBySchema         = 2
	timeSeriesClosedBySize           = 3
	timeSeriesClosedByTimeForward    = 4
	timeSeriesArchivedByTimeBackward = 5
	timeSeriesClosedByReopening      = 6
	timeSeriesClosedBySchemaOnReopen = 7
	timeSeriesClosedByCache          = 8
	timeSeriesArchivedByMemory       = 9
	timeSeriesClosedByMemory         = 10
	timeSeriesBucketStart            = "_ferretdb_bucket_start"
	timeSeriesBucketID               = "_ferretdb_bucket_id"
	timeSeriesBucketLimit            = 1000
	timeSeriesBucketMinCount         = 10
	timeSeriesBucketTargetSize       = 125 * 1024
	timeSeriesBucketMaxSize          = 12 * 1024 * 1024
)

// EnsureTimeSeriesBucketAssignment adds storage and an insert trigger for
// bucket membership. Old rows keep their membership or grace-period behavior.
func EnsureTimeSeriesBucketAssignment(ctx context.Context, tx *fsql.Tx, table string, opts backends.TimeSeriesOptions) error {
	return ensureTimeSeriesBucketAssignment(ctx, tx, table, opts, false)
}

func ensureTimeSeriesBucketAssignment(ctx context.Context, tx *fsql.Tx, table string, opts backends.TimeSeriesOptions, replace bool) error {
	rounding := opts.EffectiveRoundingSeconds() * 1000
	if rounding <= 0 {
		return nil
	}

	if err := ensureTimeSeriesBucketCounters(ctx, tx, table); err != nil {
		return err
	}

	trigger := table + timeSeriesBucketAssign
	var installed, closureInstalled bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?)`,
		trigger, table+timeSeriesClosureTrigger).Scan(&installed, &closureInstalled); err != nil {
		return err
	}
	keys := newTimeSeriesBucketKeys(opts)
	if installed && closureInstalled && !replace {
		return ensureTimeSeriesBucketCatalog(ctx, tx, table, keys, false)
	}

	if err := ensureTimeSeriesCounterColumns(ctx, tx, table); err != nil {
		return err
	}

	if installed && !replace {
		return ensureTimeSeriesClosureTrigger(ctx, tx, table)
	}

	var previousCountClosure, previousClosure, previousTimeRollover, previousWindow bool
	if err := tx.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?),
		EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name IN (?, ?, ?, ?, ?, ?, ?, ?, ?))`,
		table+timeSeriesPreviousCountAssign, table+timeSeriesPreviousClosureAssign, table+timeSeriesPreviousTimeAssign, table+timeSeriesPreviousWindowAssign, table+timeSeriesPreviousQueryAssign, table+timeSeriesPreviousMetadataAssign, table+timeSeriesPreviousLargeAssign, table+timeSeriesPreviousUnsortedAssign, table+timeSeriesPreviousReopenAssign, table+timeSeriesPreviousPendingAssign, table+timeSeriesPreviousSchemaAssign, table+timeSeriesPreviousCacheAssign).
		Scan(&previousCountClosure, &previousClosure, &previousTimeRollover, &previousWindow); err != nil {
		return err
	}

	tableID := journalIdentifier(table)
	for _, suffix := range []string{"__ferretdb_bucket_assign", "__ferretdb_bucket_assign_count", "__ferretdb_bucket_assign_bytes", "__ferretdb_bucket_assign_catalog", "__ferretdb_bucket_assign_catalog_meta_once", "__ferretdb_bucket_assign_schema", timeSeriesPreviousCountAssign, timeSeriesPreviousClosureAssign, timeSeriesPreviousTimeAssign, timeSeriesPreviousWindowAssign, timeSeriesPreviousQueryAssign, timeSeriesPreviousMetadataAssign, timeSeriesPreviousLargeAssign, timeSeriesPreviousUnsortedAssign, timeSeriesPreviousReopenAssign, timeSeriesPreviousPendingAssign, timeSeriesPreviousSchemaAssign, timeSeriesPreviousCacheAssign, timeSeriesBucketAssign} {
		if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+journalIdentifier(table+suffix)); err != nil {
			return err
		}
	}
	for _, col := range []string{timeSeriesBucketStart, timeSeriesBucketID} {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)", table, col).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s INTEGER", tableID, col)); err != nil {
				return err
			}
		}
	}

	q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s%s, %s)",
		journalIdentifier(table+"__ferretdb_bucket_members"), tableID, timeSeriesBucketStart, keys.metadata, timeSeriesBucketID)
	if _, err := tx.ExecContext(ctx, q); err != nil {
		return err
	}

	timestamp := "NEW." + keys.timestamp
	// SQLite remainder follows the dividend's sign. Floor to the previous
	// rounding boundary and saturate the tiny range below the minimum BSON date.
	remainder := fmt.Sprintf("(%s %% %d)", timestamp, rounding)
	rounded := fmt.Sprintf(`CASE WHEN %[1]s >= 0 THEN %[2]s - %[1]s
		WHEN %[2]s < -9223372036854775808 + (%[3]d + %[1]s) THEN -9223372036854775808
		ELSE %[2]s - (%[3]d + %[1]s) END`, remainder, timestamp, rounding)

	span := opts.BucketMaxSpanSeconds * 1000
	seriesConditions := func(alias string) string {
		condition := "TRUE"
		if opts.HasMetaField {
			value, schema := timeSeriesMetadataExpressions(opts.MetaField)
			condition += fmt.Sprintf(` AND EXISTS (
				SELECT 1 FROM %s AS member WHERE member.%s = %s.id
					AND member.%s IS NEW.%s AND member.%s IS NEW.%s
			)`, tableID, timeSeriesBucketID, alias, value, value, schema, schema)
		}
		return condition
	}
	inWindow := func(alias string) string {
		return fmt.Sprintf("%[1]s.start <= %[2]s AND %[2]s - %[1]s.start < %[3]d", alias, timestamp, span)
	}

	schemaConflict := fmt.Sprintf(`EXISTS (
		SELECT 1 FROM (%s) AS incoming JOIN json_each(candidate.schema) AS existing
			ON existing.key = incoming.path AND existing.value <> incoming.kind
	)`, keys.schemaFields("NEW."+DefaultColumn))

	// The catalog counts each measurement without metadata. The incoming
	// document contributes its full size so metadata is counted once.
	// The target can be exceeded below ten measurements, up to the hard cap.
	totalBytes := fmt.Sprintf("candidate.bytes + length(CAST(NEW.%s AS BLOB))", DefaultColumn)
	target := fmt.Sprintf("COALESCE((SELECT NULLIF(cache_target,0) FROM %s WHERE id=1),%d)", timeSeriesBucketCounters(table), timeSeriesBucketTargetSize)
	sizeLimit := fmt.Sprintf("(%[1]s) > %[2]d OR (candidate.measurements >= %[3]d AND (%[1]s) > %[4]s)",
		totalBytes, timeSeriesBucketMaxSize, timeSeriesBucketMinCount, target)

	catalog := timeSeriesBucketCatalog(table)
	if previousCountClosure {
		// Old closed_by_count values are 0 or 1, which are also the new
		// representation for open and count-closed buckets.
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+catalog+" RENAME COLUMN closed_by_count TO closure_reason"); err != nil {
			return err
		}
	} else if !installed && !previousClosure && !previousTimeRollover && !previousWindow {
		if err := ensureTimeSeriesBucketCatalog(ctx, tx, table, keys, true); err != nil {
			return err
		}
	}
	for _, column := range []string{"kept_open_large", "unsorted", "last_used"} {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name = ?)",
			table+timeSeriesCatalogSuffix, column).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE "+catalog+" ADD COLUMN "+column+" INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
	}
	if err := ensureTimeSeriesClosureTrigger(ctx, tx, table); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS "+journalIdentifier(table+"__ferretdb_bucket_active")); err != nil {
		return err
	}
	activeIndex := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (closure_reason, length(CAST(schema AS BLOB))) WHERE closure_reason IN (0,%d,%d)", journalIdentifier(table+"__ferretdb_bucket_memory"), catalog, timeSeriesArchivedByTimeBackward, timeSeriesArchivedByMemory)
	if _, err := tx.ExecContext(ctx, activeIndex); err != nil {
		return err
	}
	startIndex := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (start, id)",
		journalIdentifier(table+"__ferretdb_bucket_catalog_start"), timeSeriesBucketCatalog(table))
	if _, err := tx.ExecContext(ctx, startIndex); err != nil {
		return err
	}

	// Index definitions are read during insertion so createIndexes,
	// dropIndexes and hideIndex affect the next bucket lookup.
	queryIndex := timeSeriesReopeningIndex(table, opts, false)
	usableIndex := timeSeriesReopeningIndex(table, opts, true)
	reopenable := fmt.Sprintf("(%d, %d, %d,%d,%d)", timeSeriesClosedByTimeForward, timeSeriesArchivedByTimeBackward, timeSeriesClosedByReopening, timeSeriesArchivedByMemory, timeSeriesClosedByMemory)
	counters := timeSeriesBucketCounters(table)
	pending := func(alias string) string {
		return fmt.Sprintf(`EXISTS (
			SELECT 1 FROM %[1]s AS member
			WHERE member.%[2]s = %[3]s.id
				AND member.%[4]s < NEW.%[4]s
				AND member.%[4]s > (SELECT batch_watermark FROM %[5]s WHERE id = 1)
		)`, tableID, timeSeriesBucketID, alias, RecordIDColumn, counters)
	}
	canReopen := func(alias string) string {
		return fmt.Sprintf("(%[1]s.closure_reason IN (%[2]d,%[7]d) OR (%[1]s.closure_reason IN (%[3]d, %[4]d,%[8]d) AND (%[5]s OR %[6]s)))",
			alias, timeSeriesArchivedByTimeBackward, timeSeriesClosedByTimeForward, timeSeriesClosedByReopening, usableIndex, pending(alias), timeSeriesArchivedByMemory, timeSeriesClosedByMemory)
	}

	// The active bucket can close as time advances, or be archived when
	// a new earlier window is needed. Either can be reopened later. Count a
	// catalog query miss before changing bucket state. An insert into a
	// current or later window can proceed without a lookup for an older bucket.
	// A reopened bucket can immediately close on a schema conflict. Record
	// both events and close the active bucket it replaced before assignment.
	// changes() also counts whether the selected bucket was marked oversized.
	q = fmt.Sprintf(`CREATE TRIGGER %[1]s AFTER INSERT ON %[2]s BEGIN
		INSERT INTO %[22]s (id, inserts, updates, measurements, queries_failed, opened_metadata)
		SELECT 1, 0, 0, 0, %[27]s, NOT EXISTS (
			SELECT 1 FROM %[11]s AS candidate WHERE %[5]s
		)
		WHERE NOT EXISTS (
			SELECT 1 FROM %[11]s AS candidate WHERE %[5]s AND (
				(candidate.closure_reason = 0 AND candidate.start <= %[19]s)
				OR (%[28]s AND %[16]s)
			)
		)
		ON CONFLICT(id) DO UPDATE SET queries_failed = queries_failed + excluded.queries_failed,
			opened_metadata = opened_metadata + excluded.opened_metadata;

		UPDATE %[11]s SET closure_reason = %[32]d
		WHERE id = (
			SELECT candidate.id FROM (
				SELECT candidate.* FROM %[11]s AS candidate
				WHERE %[28]s AND %[5]s AND %[16]s
					AND candidate.measurements < %[7]d AND NOT (%[10]s)
					AND NOT EXISTS (
						SELECT 1 FROM %[11]s AS active
						WHERE active.closure_reason = 0 AND %[33]s
					)
				ORDER BY candidate.start DESC, candidate.id DESC LIMIT 1
			) AS candidate WHERE (%[6]s) AND NOT (%[34]s)
		);

		UPDATE %[11]s SET closure_reason = %[21]d
		WHERE changes() = 1 AND id IN (
			SELECT candidate.id FROM %[11]s AS candidate WHERE candidate.closure_reason = 0 AND %[5]s
		);

		UPDATE %[11]s SET closure_reason = incoming.reason
		FROM (
			SELECT candidate.id, CASE
				WHEN NOT (%[16]s) THEN CASE WHEN NOT EXISTS (
					SELECT 1 FROM %[11]s AS peer WHERE (peer.closure_reason = 0 OR %[29]s) AND %[17]s
				) THEN CASE WHEN %[19]s < candidate.start THEN %[20]d ELSE %[15]d END ELSE 0 END
				WHEN candidate.measurements >= %[7]d THEN %[12]d
				WHEN %[6]s THEN %[13]d
				WHEN %[10]s THEN CASE WHEN (%[35]s) > %[36]d THEN %[14]d ELSE %[37]d END
				ELSE 0 END AS reason
			FROM %[11]s AS candidate WHERE candidate.closure_reason = 0 AND %[5]s
			ORDER BY candidate.start DESC, candidate.id DESC LIMIT 1
		) AS incoming
		WHERE %[11]s.id = incoming.id AND incoming.reason <> 0;

		UPDATE %[2]s SET (%[3]s, %[4]s) = (
			SELECT start, id FROM (
				SELECT candidate.start, candidate.id, CASE WHEN candidate.closure_reason = 0 THEN 0 ELSE 1 END AS preference
				FROM %[11]s AS candidate
				WHERE (candidate.closure_reason = 0 OR %[28]s) AND %[5]s AND %[16]s
					AND NOT (%[6]s) AND candidate.measurements < %[7]d AND NOT (%[10]s)
				UNION ALL SELECT %[8]s, NEW.%[9]s, 2
			) ORDER BY preference, start DESC, id DESC LIMIT 1
		) WHERE %[9]s = NEW.%[9]s;

		UPDATE %[11]s SET kept_open_large = 1
		WHERE id = (SELECT %[4]s FROM %[2]s WHERE %[9]s = NEW.%[9]s)
			AND kept_open_large = 0 AND measurements BETWEEN 2 AND %[23]d
			AND bytes - %[24]s + length(CAST(NEW.%[25]s AS BLOB)) > %[26]s;

		INSERT INTO %[22]s (id, inserts, updates, measurements, kept_open_large)
		SELECT 1, 0, 0, 0, 1 WHERE changes() = 1
		ON CONFLICT(id) DO UPDATE SET kept_open_large = kept_open_large + excluded.kept_open_large;

		UPDATE %[11]s SET closure_reason = %[21]d
		WHERE id IN (
			SELECT candidate.id FROM %[11]s AS candidate WHERE candidate.closure_reason = 0 AND %[5]s
		) AND EXISTS (
			SELECT 1 FROM %[2]s AS measurement JOIN %[11]s AS target ON target.id = measurement.%[4]s
			WHERE measurement.%[9]s = NEW.%[9]s AND target.closure_reason IN %[18]s AND NOT (%[30]s)
		);

		UPDATE %[11]s SET closure_reason = 0 WHERE closure_reason IN %[18]s AND NOT (%[31]s) AND id = (
			SELECT %[4]s FROM %[2]s WHERE %[9]s = NEW.%[9]s
		);
	UPDATE %[11]s SET last_used = NEW.%[9]s WHERE id = (
 SELECT %[4]s FROM %[2]s WHERE %[9]s = NEW.%[9]s
 );
 END`, journalIdentifier(trigger), tableID, timeSeriesBucketStart, timeSeriesBucketID,
		seriesConditions("candidate"), schemaConflict, timeSeriesBucketLimit, rounded, RecordIDColumn, sizeLimit,
		catalog, timeSeriesClosedByCount, timeSeriesClosedBySchema, timeSeriesClosedBySize,
		timeSeriesClosedByTimeForward, inWindow("candidate"), seriesConditions("peer")+" AND "+inWindow("peer"),
		reopenable, timestamp, timeSeriesArchivedByTimeBackward, timeSeriesClosedByReopening, counters,
		timeSeriesBucketMinCount, keys.measurementBytes("NEW."+DefaultColumn), DefaultColumn, target,
		queryIndex, canReopen("candidate"), canReopen("peer"), pending("target"), pending(catalog),
		timeSeriesClosedBySchemaOnReopen, seriesConditions("active")+" AND "+inWindow("active"), pending("candidate"), totalBytes, timeSeriesBucketTargetSize, timeSeriesClosedByCache)

	_, err := tx.ExecContext(ctx, q)
	return err
}

// timeSeriesReopeningIndex checks for the ascending index prefix a bucket
// query needs. Hidden indexes can trigger a lookup attempt but cannot
// supply a matching bucket.
func timeSeriesReopeningIndex(table string, opts backends.TimeSeriesOptions, visibleOnly bool) string {
	key := func(position int, field string) string {
		prefix := fmt.Sprintf("idx.value->'$.key[%d]'", position)
		return fmt.Sprintf(`%[1]s->>'$.field' = %[2]s
			AND NOT COALESCE(%[1]s->>'$.descending', 0)
			AND NOT COALESCE(%[1]s->>'$.hashed', 0)
			AND NOT COALESCE(%[1]s->>'$.text', 0)
			AND NOT COALESCE(%[1]s->>'$.sphere2d', 0)
			AND NOT COALESCE(%[1]s->>'$.plane2d', 0)`, prefix, LabelLiteral(field))
	}
	prefix := key(0, opts.TimeField)
	if opts.HasMetaField {
		prefix = key(0, opts.MetaField) + " AND " + key(1, opts.TimeField)
	}
	visibility := ""
	if visibleOnly {
		visibility = " AND NOT COALESCE(idx.value->>'$.hidden', 0)"
	}
	return fmt.Sprintf(`EXISTS (
		SELECT 1 FROM %s AS collection JOIN json_each(collection.settings, '$.indexes') AS idx
		WHERE collection.table_name = %s AND %s
			AND idx.value->>'$.partialFilterExpression' IS NULL%s
	)`, journalIdentifier(metadataTableName), LabelLiteral(table), prefix, visibility)
}
