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
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
)

// hashedCandidates selects a superset for scalar equality. MongoDB equality
// is still applied by the handler because BSON hashes may collide.
func hashedCandidates(meta *metadata.Collection, filter *types.Document) (string, []any, string, []string) {
	if filter.Len() == 0 {
		return "", nil, "", nil
	}
	for _, index := range meta.Settings.Indexes {
		if index.Hidden {
			continue
		}
		var field string
		var clauses, fields []string
		var args []any
		for _, key := range index.Key {
			if key.Hashed {
				field = key.Field
				break
			}
			condition, values := hashedPrefixCondition(filter, key.Field)
			if condition == "" || len(args)+len(values) > 512 {
				break
			}
			clauses = append(clauses, condition)
			args = append(args, values...)
			fields = append(fields, key.Field)
		}
		if field == "" {
			continue
		}
		values := backends.HashedEqualityValues(filter, field)

		hashes := make([]any, 0, len(values))
		for _, value := range values {
			hash, ok := backends.ScalarEqualityHash(value)
			if !ok {
				break
			}
			hashes = append(hashes, hash)
		}
		if len(hashes) == 0 || len(hashes) != len(values) {
			continue
		}

		expr := metadata.HashedKeyExpr(field, index.Key)
		name := meta.TableName + "_" + index.Name
		clauses = append(clauses, hashedLookupCondition(expr, len(hashes)))
		return strings.Join(clauses, " AND "), append(args, hashes...), name, append(fields, field)
	}
	return "", nil, "", nil
}

func hashedLookupCondition(expr string, count int) string {
	if count == 1 {
		return expr + " = ?"
	}
	return expr + " IN (" + strings.Repeat("?, ", count-1) + "?)"
}

// Compound hashed indexes reject arrays along every indexed path. Null
// equality keeps both absent fields and explicitly stored JSON null.
func hashedPrefixCondition(filter *types.Document, field string) (string, []any) {
	values := backends.HashedEqualityValues(filter, field)
	var args []any
	var hasNull bool
	for _, value := range values {
		switch v := value.(type) {
		case string:
			if !pushdownSafeString(v) {
				return "", nil
			}
		case types.ObjectID, bool, time.Time, types.Timestamp:
		case types.Binary:
			if len(v.B) == 0 {
				// SJSON can encode an empty binary payload as either null or "".
				args = append(args, "null", `""`)
				continue
			}
		case int32, int64, float64:
			var ok bool
			args, ok = backends.AppendNumericEqualityJSON(args, value)
			if !ok {
				return "", nil
			}
			continue
		case types.NullType:
			hasNull = true
			continue
		default:
			return "", nil
		}
		args = append(args, marshalPushdownValue(value))
	}

	expr := jsonPathExpr(field)
	if !hasNull {
		if len(args) == 0 {
			return "", nil
		}
		return hashedLookupCondition(expr, len(args)), args
	}

	args = append(args, marshalPushdownValue(types.Null))
	return "(" + hashedLookupCondition(expr, len(args)) + " OR " + expr + " IS NULL)", args
}
