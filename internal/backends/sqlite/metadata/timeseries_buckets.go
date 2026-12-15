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
	timeSeriesBucketAssign     = "__ferretdb_bucket_assign_count_closure"
	timeSeriesBucketStart      = "_ferretdb_bucket_start"
	timeSeriesBucketID         = "_ferretdb_bucket_id"
	timeSeriesBucketLimit      = 1000
	timeSeriesBucketMinCount   = 10
	timeSeriesBucketTargetSize = 125 * 1024
	timeSeriesBucketMaxSize    = 12 * 1024 * 1024
)

// EnsureTimeSeriesBucketAssignment adds storage and an insert trigger for
// bucket membership. Old rows keep their membership or grace-period behavior.
func EnsureTimeSeriesBucketAssignment(ctx context.Context, tx *fsql.Tx, table string, opts backends.TimeSeriesOptions) error {
	rounding := opts.BucketRoundingSeconds * 1000
	switch opts.Granularity {
	case "seconds":
		rounding = 60000
	case "minutes":
		rounding = 3600000
	case "hours":
		rounding = 86400000
	}
	if rounding <= 0 {
		return nil
	}

	if err := ensureTimeSeriesBucketCounters(ctx, tx, table); err != nil {
		return err
	}

	trigger := table + timeSeriesBucketAssign
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?)", trigger).Scan(&installed); err != nil {
		return err
	}
	keys := newTimeSeriesBucketKeys(opts)
	if installed {
		return ensureTimeSeriesBucketCatalog(ctx, tx, table, keys, false)
	}

	if err := ensureTimeSeriesCountClosureCounter(ctx, tx, table); err != nil {
		return err
	}

	tableID := journalIdentifier(table)
	for _, suffix := range []string{"__ferretdb_bucket_assign", "__ferretdb_bucket_assign_count", "__ferretdb_bucket_assign_bytes", "__ferretdb_bucket_assign_catalog", "__ferretdb_bucket_assign_catalog_meta_once", "__ferretdb_bucket_assign_schema"} {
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

	seriesConditions := fmt.Sprintf("candidate.closed_by_count = 0 AND candidate.start <= %[1]s AND %[1]s - candidate.start < %[2]d",
		timestamp, opts.BucketMaxSpanSeconds*1000)
	if opts.HasMetaField {
		value, schema := timeSeriesMetadataExpressions(opts.MetaField)
		seriesConditions += fmt.Sprintf(` AND EXISTS (
			SELECT 1 FROM %s AS member WHERE member.%s = candidate.id
				AND member.%s IS NEW.%s AND member.%s IS NEW.%s
		)`, tableID, timeSeriesBucketID, value, value, schema, schema)
	}

	schemaConditions := fmt.Sprintf(` AND NOT EXISTS (
		SELECT 1 FROM (%s) AS incoming JOIN json_each(candidate.schema) AS existing
			ON existing.key = incoming.path AND existing.value <> incoming.kind
	)`, keys.schemaFields("NEW."+DefaultColumn))

	// The catalog counts each measurement without metadata. The incoming
	// document contributes its full size so metadata is counted once.
	// The target can be exceeded below ten measurements, up to the hard cap.
	totalBytes := fmt.Sprintf("candidate.bytes + length(CAST(NEW.%s AS BLOB))", DefaultColumn)
	sizeLimits := fmt.Sprintf(" AND (%[1]s) <= %[2]d AND (candidate.measurements < %[3]d OR (%[1]s) <= %[4]d)",
		totalBytes, timeSeriesBucketMaxSize, timeSeriesBucketMinCount, timeSeriesBucketTargetSize)

	if err := ensureTimeSeriesBucketCatalog(ctx, tx, table, keys, true); err != nil {
		return err
	}

	startIndex := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (start, id)",
		journalIdentifier(table+"__ferretdb_bucket_catalog_start"), timeSeriesBucketCatalog(table))
	if _, err := tx.ExecContext(ctx, startIndex); err != nil {
		return err
	}

	// Close the newest matching bucket only when an incoming measurement
	// would exceed its count limit. A later delete cannot reopen it.
	q = fmt.Sprintf(`CREATE TRIGGER %[1]s AFTER INSERT ON %[2]s BEGIN
		UPDATE %[11]s SET closed_by_count = 1
		WHERE id = (SELECT candidate.id FROM %[11]s AS candidate WHERE %[5]s
			ORDER BY candidate.start DESC, candidate.id DESC LIMIT 1)
			AND measurements >= %[7]d;
		INSERT INTO %[12]s (id, inserts, updates, measurements, closed_count)
			SELECT 1, 0, 0, 0, changes() WHERE changes() > 0
			ON CONFLICT(id) DO UPDATE SET closed_count = closed_count + excluded.closed_count;

		UPDATE %[2]s SET (%[3]s, %[4]s) = (
			SELECT start, id FROM (
				SELECT candidate.start, candidate.id, 0 AS fallback
				FROM %[11]s AS candidate
				WHERE %[5]s%[6]s AND candidate.measurements < %[7]d%[10]s
				UNION ALL SELECT %[8]s, NEW.%[9]s, 1
			) ORDER BY fallback, start DESC, id DESC LIMIT 1
		) WHERE %[9]s = NEW.%[9]s;
	END`, journalIdentifier(trigger), tableID, timeSeriesBucketStart, timeSeriesBucketID,
		seriesConditions, schemaConditions, timeSeriesBucketLimit, rounded, RecordIDColumn, sizeLimits,
		timeSeriesBucketCatalog(table), timeSeriesBucketCounters(table))

	_, err := tx.ExecContext(ctx, q)
	return err
}
