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

const timeSeriesBucketStart = "_ferretdb_bucket_start"

// EnsureTimeSeriesBucketAssignment adds storage and an insert trigger for named
// granularities. Older measurements have unknown bucket membership and keep a
// null start. The trigger assigns new measurements inside their write transaction.
func EnsureTimeSeriesBucketAssignment(ctx context.Context, tx *fsql.Tx, table string, opts backends.TimeSeriesOptions) error {
	var rounding int64
	switch opts.Granularity {
	case "seconds":
		rounding = 60000
	case "minutes":
		rounding = 3600000
	case "hours":
		rounding = 86400000
	default:
		return nil
	}

	trigger := table + "__ferretdb_bucket_assign"
	var installed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'trigger' AND name = ?)", trigger).Scan(&installed); err != nil {
		return err
	}
	if installed {
		return nil
	}

	tableID := journalIdentifier(table)
	alter := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s INTEGER", tableID, timeSeriesBucketStart)
	if _, err := tx.ExecContext(ctx, alter); err != nil {
		return err
	}

	keys := newTimeSeriesBucketKeys(opts)
	assigned := timeSeriesBucketKeys{partition: timeSeriesBucketStart + keys.metadata, timestamp: keys.timestamp}
	if err := createTimeSeriesBucketIndex(ctx, tx, table, assigned); err != nil {
		return err
	}

	timestamp := "NEW." + keys.timestamp
	// SQLite remainder follows the dividend's sign. Floor to the previous
	// rounding boundary and saturate the tiny range below the minimum BSON date.
	remainder := fmt.Sprintf("(%s %% %d)", timestamp, rounding)
	rounded := fmt.Sprintf(`CASE WHEN %[1]s >= 0 THEN %[2]s - %[1]s
		WHEN %[2]s < -9223372036854775808 + (%[3]d + %[1]s) THEN -9223372036854775808
		ELSE %[2]s - (%[3]d + %[1]s) END`, remainder, timestamp, rounding)

	conditions := ""
	if opts.HasMetaField {
		value, schema := timeSeriesMetadataExpressions(opts.MetaField)
		conditions = fmt.Sprintf(" AND candidate.%s IS NEW.%s AND candidate.%s IS NEW.%s", value, value, schema, schema)
	}

	q := fmt.Sprintf(`CREATE TRIGGER %s AFTER INSERT ON %s BEGIN
		UPDATE %s SET %s = coalesce((
			SELECT candidate.%s FROM %s AS candidate
			WHERE candidate.%s <= %s AND %s - candidate.%s < %d%s
			ORDER BY candidate.%s DESC LIMIT 1
		), %s) WHERE %s = NEW.%s;
	END`, journalIdentifier(trigger), tableID,
		tableID, timeSeriesBucketStart, timeSeriesBucketStart, tableID,
		timeSeriesBucketStart, timestamp, timestamp, timeSeriesBucketStart, opts.BucketMaxSpanSeconds*1000, conditions,
		timeSeriesBucketStart, rounded, RecordIDColumn, RecordIDColumn)

	_, err := tx.ExecContext(ctx, q)
	return err
}
