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

package sqlite

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

// IndexAccessStats reads the collection's local query-plan counters.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	meta, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil || meta == nil {
		return nil, err
	}
	if meta.Settings.UUID == "" {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}
	return c.r.IndexUsage(c.dbName, c.name, meta.Settings.UUID)
}

// planDecodeFields runs after plan selection. Trailing fields omitted by
// the client can expand a single result into several distinct index keys.
func planDecodeFields(params *backends.QueryParams) []string {
	fields := params.DecodeFields
	stats := params.PlanStats
	if stats == nil {
		return fields
	}
	if len(stats.UnionIndexes) > 1 && params.DistinctField == "" && !params.OnlyRecordIDs {
		// A branch may need trailing keys or partial membership fields
		// that the result projection omits.
		fields = nil
	}
	if idx := stats.SingleIndex; idx != nil && len(fields) > 0 && params.DistinctField == "" && !params.OnlyRecordIDs {
		if idx.PartialFilterExpression != nil {
			// Membership can depend on arbitrary non-key paths.
			fields = nil
		} else {
			fields = slices.Clone(fields)
			for _, k := range idx.Key {
				root, _, _ := strings.Cut(k.Field, ".")
				if !slices.Contains(fields, root) {
					fields = append(fields, root)
				}
			}
			slices.Sort(fields)
		}
	}
	stats.DecodedFields = fields
	return fields
}

func sqlitePlanIndexes(ctx context.Context, db *fsql.DB, meta *metadata.Collection, query string, args []any, params *backends.QueryParams) []string {
	stats := params.PlanStats
	rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	seen := make(map[string]bool)
	searches := 0
	var hashScan, union bool
	var paths []backends.IndexInfo
	indexes := make([]string, 0)
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			return nil
		}
		union = union || detail == "MULTI-INDEX OR"
		target, usage, found := strings.Cut(detail, " USING ")
		if !found {
			if stats != nil && detail == "SCAN "+meta.TableName && stats.Summary == "" {
				stats.Summary = "COLLSCAN"
			}
			continue
		}
		if target == "SEARCH "+meta.TableName {
			searches++
		}
		usage, _ = strings.CutPrefix(usage, "COVERING ")
		name, indexed := strings.CutPrefix(usage, "INDEX ")
		for _, index := range meta.Settings.Indexes {
			physical := meta.TableName + "_" + index.Name
			matched := indexed && (name == physical || strings.HasPrefix(name, physical+" ("))
			if !matched && !index.Hidden && strings.HasPrefix(usage, "PRIMARY KEY (") {
				if array, field, ok := metadata.MultikeyPath(index); ok {
					table := metadata.MultikeyTableName(meta.TableName, array, field)
					matched = target == "SEARCH "+table
				}
			}
			if !matched {
				continue
			}
			if !seen[index.Name] {
				if stats != nil {
					if info, err := index.BackendInfo(); err == nil {
						stats.AddIndex(info)
						if union {
							paths = append(paths, info)
						}
						// SQLite can scan the hinted index for a numeric prefix
						// because the SQL predicate includes all decimal spellings.
						// The BSON prefix check yields exact logical hits in either case.
						// Repeated predicates share one hash plan for the original filter.
						var fields []string
						var checkedHash bool
						lookup := params.ProfileLookup(info, func(extra *types.Document) bool {
							where, _ := prepareWhereClause(extra)
							if where != "" || params.IndexHint != nil {
								return where == ""
							}
							// An automatic plan can also narrow rows with a side table or a
							// different hashed index before the BSON matcher sees them.
							if multikeyCandidates(meta, extra).where != "" {
								return false
							}
							if !checkedHash {
								_, _, _, fields = hashedCandidates(meta, params.Filter, "")
								checkedHash = true
							}
							for _, field := range fields {
								if extra.Has(field) {
									return false
								}
							}
							return true
						})
						eligible := len(indexes) == 0 && lookup.KeyPerCandidateLookup(info)
						hashScan = eligible && target == "SCAN "+meta.TableName && info.Name != backends.DefaultIndexName
						stats.KeyPerCandidate = hashScan || eligible && target == "SEARCH "+meta.TableName
					}
				}
				seen[index.Name] = true
				indexes = append(indexes, index.Name)
			}
			// A side table may serve multiple indexes with the same leading
			// key. Attribute each lookup to the first eligible catalog entry.
			break
		}
	}
	if rows.Err() != nil {
		if stats != nil {
			stats.Summary = ""
		}
		return nil
	}
	if len(paths) > 1 && len(paths) == len(indexes) {
		stats.UnionIndexes = paths
	}
	if stats != nil && searches != 1 && stats.HashPrefix == nil && !hashScan {
		stats.KeyPerCandidate = false
	}
	return indexes
}

type indexUsageIterator struct {
	types.DocumentsIterator
	record func()
	once   sync.Once
}

// Next records the planned index usage once the statement has actually been read.
func (i *indexUsageIterator) Next() (struct{}, *types.Document, error) {
	key, doc, err := i.DocumentsIterator.Next()
	if err == nil || errors.Is(err, iterator.ErrIteratorDone) {
		i.once.Do(i.record)
	}
	return key, doc, err
}
