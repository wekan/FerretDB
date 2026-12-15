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

package mysql

import (
	"context"
	"errors"

	"github.com/go-sql-driver/mysql"

	"github.com/FerretDB/FerretDB/internal/backends"
)

// IndexAccessStats reports Performance Schema fetch counts for the physical
// indexes registered to the collection.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	db, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil || db == nil {
		return nil, err
	}
	collection, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil || collection == nil {
		return nil, err
	}

	var enabled bool
	if err := db.QueryRowContext(ctx, `
  SELECT @@performance_schema AND EXISTS (
   SELECT 1 FROM performance_schema.setup_instruments
   WHERE NAME = 'wait/io/table/sql/handler' AND ENABLED = 'YES'
  ) AND EXISTS (
   SELECT 1 FROM performance_schema.setup_consumers
   WHERE NAME = 'global_instrumentation' AND ENABLED = 'YES'
  )`).Scan(&enabled); err != nil {
		return nil, indexAccessStatsError(err)
	}
	if !enabled {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}

	rows, err := db.QueryContext(ctx, `
  SELECT usage_stats.INDEX_NAME, LEAST(usage_stats.COUNT_FETCH, 9223372036854775807)
  FROM performance_schema.table_io_waits_summary_by_index_usage AS usage_stats
  WHERE usage_stats.OBJECT_SCHEMA = ? AND usage_stats.OBJECT_NAME = ?
    AND usage_stats.INDEX_NAME IS NOT NULL
    AND EXISTS (
     SELECT 1 FROM information_schema.STATISTICS AS visible
     WHERE visible.TABLE_SCHEMA = usage_stats.OBJECT_SCHEMA
       AND visible.TABLE_NAME = usage_stats.OBJECT_NAME
       AND visible.INDEX_NAME = usage_stats.INDEX_NAME
    )
 `, c.dbName, collection.TableName)
	if err != nil {
		return nil, indexAccessStatsError(err)
	}
	defer rows.Close()

	counts := make(map[string]int64, len(collection.Indexes))
	for rows.Next() {
		var name string
		var count int64
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		counts[name] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	result := make([]backends.IndexAccessStats, 0, len(collection.Indexes))
	for _, index := range collection.Indexes {
		if count, ok := counts[index.Index]; ok {
			result = append(result, backends.IndexAccessStats{Index: index.BackendInfo(), Ops: count})
		}
	}
	return result, nil
}

func indexAccessStatsError(err error) error {
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1044, 1142, 1146:
			return backends.ErrIndexAccessStatsUnavailable
		}
	}
	return err
}
