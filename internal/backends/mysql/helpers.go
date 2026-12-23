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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/exp/maps"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// explainQuery preserves native JSON plans when supported. Some wire-compatible
// servers only support tabular or text EXPLAIN.
func explainQuery(ctx context.Context, db *fsql.DB, query selectStatement, format string) (*types.Document, error) {
	switch format {
	case "row":
		return explainRows(ctx, db.QueryContext, "EXPLAIN "+query.sql, query.args)
	case "TREE":
		return explainRows(ctx, db.QueryContext, "EXPLAIN FORMAT=TREE "+query.sql, query.args)
	}

	var raw []byte
	err := db.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+query.sql, query.args...).Scan(&raw)
	if err != nil {
		return nil, err
	}
	plan, err := unmarshalExplain(raw)
	if err != nil {
		return nil, err
	}

	// MySQL's JSON v2 output can fold a unique lookup into a constant.
	// The traditional output still exposes the key chosen by the optimizer.
	if access, _ := plan.GetByPath(types.NewStaticPath("query_plan", "access_type")); access == "rows_fetched_before_execution" {
		traditional, err := explainRows(ctx, db.QueryContext, "EXPLAIN FORMAT=TRADITIONAL "+query.sql, query.args)
		if err != nil {
			return nil, err
		}
		plan.Set("traditional", traditional)
	}
	return plan, nil
}

func explainRows(ctx context.Context, read func(context.Context, string, ...any) (*fsql.Rows, error), query string, args []any) (*types.Document, error) {
	rows, err := read(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values := make([]sql.NullString, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}

	plan := types.MakeArray(0)
	for rows.Next() {
		if err = rows.Scan(dest...); err != nil {
			return nil, err
		}
		row := types.MakeDocument(len(columns))
		for i, column := range columns {
			if values[i].Valid {
				row.Set(column, values[i].String)
			} else {
				row.Set(column, types.Null)
			}
		}
		if explainRowUsesIndex(columns, values) {
			row.Set("stage", "IXSCAN")
		}
		plan.Append(row)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if plan.Len() == 0 {
		return nil, errors.New("no execution plan returned")
	}
	return types.NewDocument("rows", plan)
}

// readPlanIndexes reads selected keys from the statement's traditional EXPLAIN.
func readPlanIndexes(ctx context.Context, read func(context.Context, string, ...any) (*fsql.Rows, error), query selectStatement, meta *metadata.Collection, params *backends.QueryParams) []string {
	stats := params.PlanStats
	*stats = backends.QueryPlanStats{}
	plan, err := explainRows(ctx, read, "EXPLAIN FORMAT=TRADITIONAL "+query.sql, query.args)
	if err != nil {
		return nil
	}
	raw, _ := plan.Get("rows")
	rows := raw.(*types.Array)
	names := make(map[string]metadata.IndexInfo, len(meta.Indexes))
	for _, index := range meta.Indexes {
		names[index.Index] = index
	}
	var used []string
	for i := 0; i < rows.Len(); i++ {
		value, _ := rows.Get(i)
		row := value.(*types.Document)
		key, err := row.Get("key")
		if err != nil {
			continue
		}
		if used == nil {
			used = make([]string, 0)
		}
		table, _ := row.Get("table")
		if access, _ := row.Get("type"); table == meta.TableName && access == "ALL" && stats.Summary == "" {
			stats.Summary = "COLLSCAN"
		}
		physical, _ := key.(string)
		if table != meta.TableName || physical == "" {
			continue
		}
		keys := []string{physical}
		var paths []backends.IndexInfo
		if access, _ := row.Get("type"); access == "index_merge" {
			keys = strings.Split(physical, ",")
		}
		for _, physical := range keys {
			if index, ok := names[physical]; ok {
				info := index.BackendInfo()
				stats.AddIndex(info)
				if len(keys) > 1 {
					paths = append(paths, info)
				}
				access, _ := row.Get("type")
				// MySQL can serve the entire union with one compound hash
				// index when an ordinary arm only needs its leading fields.
				if rows.Len() == 1 && access == "range" && len(query.unionIndexes) > 1 && len(info.Key) > 1 {
					for _, key := range info.Key {
						if key.Hashed {
							stats.UnionIndexes = []backends.IndexInfo{info}
							stats.UnionFilters = []*types.Document{params.Filter}
							break
						}
					}
				}
				equality := access == "const" || access == "ref" || access == "eq_ref" || query.hashEquality && (access == "range" || access == "ref_or_null" || access == "index")
				matchingIndex := info.Name == backends.DefaultIndexName || query.hashEquality && query.hashedIndex.Index == physical
				// Repeated predicates share one hash plan for the original filter.
				var fields []string
				var checkedHash bool
				lookup := params.ProfileLookup(info, func(extra *types.Document) bool {
					where, _, err := prepareWhereClause(extra)
					if err != nil || where != "" {
						return false
					}
					if params.IndexHint != nil {
						return true
					}
					// Automatic narrowing also uses generated columns and side tables.
					// Treat every side table as ready to avoid relying on a stale cache.
					if cond, _ := indexedNarrowing(extra, indexedFields(meta.Indexes)); cond != "" {
						return false
					}
					if cond, _ := multikeyWhere("", meta, func(string) bool { return true }, extra); cond != "" {
						return false
					}
					if !checkedHash {
						_, _, fields, _ = hashedNarrowing(params.Filter, meta.HashedIndexes(), false)
						checkedHash = true
					}
					for _, field := range fields {
						if extra.Has(field) {
							return false
						}
					}
					return true
				})
				stats.KeyPerCandidate = rows.Len() == 1 && equality && matchingIndex && lookup.KeyPerCandidateLookup(info)
				used = append(used, index.Name)
				delete(names, physical)
			}
		}
		extra, _ := row.Get("Extra")
		description, _ := extra.(string)
		union := strings.Contains(description, "Using union(") || strings.Contains(description, "Using sort_union(")
		if rows.Len() == 1 && len(paths) > 1 && len(paths) == len(keys) && union && !strings.Contains(description, "intersect(") {
			stats.UnionIndexes = paths
		}
	}
	return used
}

func explainRowUsesIndex(columns []string, values []sql.NullString) bool {
	var key, accessType string
	for i, column := range columns {
		value := values[i].String
		switch column {
		case "key":
			key = value
		case "type":
			accessType = value
		case "id":
			// TiDB's tabular plan identifies actual operators in the id column.
			operator := strings.TrimLeft(value, " ├─└│")
			for _, name := range []string{"Point_Get", "Batch_Point_Get", "IndexRangeScan", "IndexFullScan"} {
				if strings.HasPrefix(operator, name+"_") {
					return true
				}
			}
		case "plan":
			// Dolt emits an operator tree, one line per row.
			for _, line := range strings.Split(value, "\n") {
				if strings.HasPrefix(strings.TrimLeft(line, " ├─└│"), "IndexedTableAccess(") {
					return true
				}
			}
		}
	}
	switch accessType {
	case "const", "eq_ref", "ref", "ref_or_null", "range", "index", "index_merge", "unique_subquery", "index_subquery":
		return key != ""
	default:
		return false
	}
}

// unmarshalExplain unmarshalls the plan from EXPLAIN MySQL command.
// EXPLAIN result is not sjson, so it cannot be unmarshaled by sjson.Unmarshal.
func unmarshalExplain(b []byte) (*types.Document, error) {
	var plans map[string]any
	if err := json.Unmarshal(b, &plans); err != nil {
		return nil, lazyerrors.Error(err)
	}

	if len(plans) == 0 {
		return nil, lazyerrors.Error(errors.New("no execution plan returned"))
	}

	return convertJSON(plans).(*types.Document), nil
}

// convertJSON transforms decoded JSON map[string]any value into *types.Document.
func convertJSON(value any) any {
	switch value := value.(type) {
	case map[string]any:
		d := types.MakeDocument(len(value))
		keys := maps.Keys(value)

		for _, k := range keys {
			v := value[k]
			d.Set(k, convertJSON(v))
		}

		return d

	case []any:
		a := types.MakeArray(len(value))
		for _, v := range value {
			a.Append(convertJSON(v))
		}

		return a

	case nil:
		return types.Null

	case float64, string, bool:
		return value

	default:
		panic(fmt.Sprintf("unsupported type: %[1]v (%[1]v)", value))
	}
}
