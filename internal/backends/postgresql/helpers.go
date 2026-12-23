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
	"encoding/json"
	"errors"
	"fmt"

	"golang.org/x/exp/maps"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// unmarshalExplain unmarshalls the plan from EXPLAIN postgreSQL command.
// EXPLAIN result is not sjson, so it cannot be unmarshaled by sjson.Unmarshal.
func unmarshalExplain(b []byte) (*types.Document, error) {
	var plans []map[string]any
	if err := json.Unmarshal(b, &plans); err != nil {
		return nil, lazyerrors.Error(err)
	}

	if len(plans) == 0 {
		return nil, lazyerrors.Error(errors.New("no execution plan returned"))
	}

	return convertJSON(plans[0]).(*types.Document), nil
}

type queryPlanNode struct {
	Condition string          `json:"Index Cond"`
	Filter    string          `json:"Filter"`
	Kind      string          `json:"Node Type"`
	Table     string          `json:"Relation Name"`
	Index     string          `json:"Index Name"`
	Plans     []queryPlanNode `json:"Plans"`
}

// queryPlanIndexes collects registered index names in plan order, including
// index scans below bitmap heap scans and other parent nodes.
func queryPlanIndexes(data []byte, indexes []metadata.IndexInfo, table string, params *backends.QueryParams) []string {
	stats := params.PlanStats
	var statements []struct{ Plan *queryPlanNode }
	if err := json.Unmarshal(data, &statements); err != nil || len(statements) != 1 || statements[0].Plan == nil {
		return nil
	}

	names := make(map[string]metadata.IndexInfo, len(indexes))
	for _, index := range indexes {
		if index.PgIndex != "" {
			names[index.PgIndex] = index
		}
	}
	used := make([]string, 0)
	// A bitmap heap filter or multiple index branches can discard
	// keys before the document iterator sees them.
	var residual bool
	var scans int
	var bitmapOr, bitmapAnd bool
	var paths []backends.IndexInfo
	var bitmapIndex string
	sameBitmap := true
	var visit func(queryPlanNode)
	visit = func(node queryPlanNode) {
		bitmapOr = bitmapOr || node.Kind == "BitmapOr"
		if node.Kind == "BitmapAnd" {
			bitmapAnd = true
			sameBitmap = false
		}
		residual = residual || node.Filter != ""
		if node.Index != "" {
			scans++
			if bitmapIndex == "" {
				bitmapIndex = node.Index
			}
			sameBitmap = sameBitmap && node.Index == bitmapIndex && node.Kind == "Bitmap Index Scan" && node.Condition != ""
		}
		if node.Kind == "Seq Scan" && node.Table == table && stats.Summary == "" {
			stats.Summary = "COLLSCAN"
		}
		if index, ok := names[node.Index]; ok {
			info := index.BackendInfo()
			stats.AddIndex(info)
			if node.Kind == "Bitmap Index Scan" && node.Condition != "" {
				paths = append(paths, info)
			}
			lookup := params.ProfileLookup(info, func(extra *types.Document) bool {
				var placeholder metadata.Placeholder
				where, _, err := prepareWhereClause(&placeholder, extra)
				if err != nil || where != "" {
					return false
				}
				if params.IndexHint == nil {
					if mk, _ := multikeyWhere(&placeholder, &metadata.Collection{Indexes: indexes}, extra); mk != "" {
						return false
					}
				}
				return true
			})
			stats.KeyPerCandidate = node.Condition != "" && (node.Kind == "Index Scan" || node.Kind == "Bitmap Index Scan") && lookup.KeyPerCandidateLookup(info)
			used = append(used, index.Name)
			delete(names, node.Index)
		}
		for _, child := range node.Plans {
			visit(child)
		}
	}
	visit(*statements[0].Plan)
	// Heap filters can recheck scalar and array arms of the same predicate.
	// The profiler requires every branch to map to a complete index prefix.
	if bitmapOr && !bitmapAnd && len(paths) > 1 && len(paths) == len(used) {
		stats.UnionIndexes = paths
	}
	// A compound hash prefix may be a separate SQL filter (for example
	// numeric equality with a decimal fallback). The caller verifies the
	// whole filter was consumed and rechecks the prefix before counting.
	// Null and absent prefix fields can use separate branches of the
	// same index. BitmapOr returns each candidate row only once.
	oneLookup := scans == 1 || stats.HashPrefix != nil && bitmapOr && sameBitmap
	// Scalar equality can also probe the array range of the same ordinary
	// index. The heap rechecks the indexed field and merges duplicate rows.
	// Extra fields have already passed the after-read check above.
	ordinaryBitmap := bitmapOr && sameBitmap && stats.HashPrefix == nil && !stats.KeyPerCandidate
	if stats.LookupFilter != nil && !ordinaryBitmap && (!oneLookup || residual) {
		stats.KeyPerCandidate = false
		stats.LookupFilter = nil
	}
	stats.KeyPerCandidate = stats.KeyPerCandidate && oneLookup && (!residual || stats.HashPrefix != nil)
	return used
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
		panic(fmt.Sprintf("unsupported type: %[1]T (%[1]v)", value))
	}
}
