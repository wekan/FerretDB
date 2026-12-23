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

package postgresql

import (
	"context"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
)

// IndexAccessStats reports PostgreSQL's native scan count for each physical
// index registered to the MongoDB collection.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	pool, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil || pool == nil {
		return nil, err
	}
	collection, err := c.r.ReadIndexCatalog(ctx, c.dbName, c.name, nil)
	if err != nil || collection == nil {
		return nil, err
	}

	var enabled, hasLastScan bool
	const capabilities = `SELECT current_setting('track_counts')::boolean,
  EXISTS (SELECT 1 FROM pg_catalog.pg_attribute
          WHERE attrelid = 'pg_catalog.pg_stat_all_indexes'::regclass
            AND attname = 'last_idx_scan' AND NOT attisdropped)`
	if err := pool.QueryRow(ctx, capabilities).Scan(&enabled, &hasLastScan); err != nil {
		return nil, err
	}
	if !enabled {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}

	lastScan := "NULL::timestamptz"
	if hasLastScan {
		lastScan = "last_idx_scan"
	}
	rows, err := pool.Query(ctx, `
  SELECT indexrelname, indexrelid, idx_scan, `+lastScan+`,
         (SELECT stats_reset FROM pg_catalog.pg_stat_database WHERE datname = current_database())
  FROM pg_catalog.pg_stat_all_indexes
  WHERE schemaname = $1 AND relname = $2
    AND pg_catalog.has_table_privilege(relid, 'SELECT')
 `, c.dbName, collection.TableName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var reset *time.Time
	scansByName := make(map[string]metadata.IndexScans, len(collection.Indexes))
	for rows.Next() {
		var name string
		var scans metadata.IndexScans
		if err := rows.Scan(&name, &scans.OID, &scans.Count, &scans.Last, &reset); err != nil {
			return nil, err
		}
		scansByName[name] = scans
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if reset != nil {
		c.r.ApplyIndexReset(c.dbName, collection, *reset, scansByName)
	}
	result := make([]backends.IndexAccessStats, 0, len(collection.Indexes))
	for _, index := range collection.Indexes {
		if scans, ok := scansByName[index.PgIndex]; ok {
			result = append(result, backends.IndexAccessStats{
				Index: index.BackendInfo(), Ops: max(0, scans.Count-index.StatsOffset), Since: index.StatsSince,
			})
		}
	}
	return result, nil
}
