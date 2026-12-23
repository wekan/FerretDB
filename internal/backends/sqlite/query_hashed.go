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
	"fmt"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// hashedCandidates selects a superset for scalar equality. MongoDB equality
// is still applied by the handler because BSON hashes may collide.
func hashedCandidates(meta *metadata.Collection, filter *types.Document, requiredIndex string) (string, []any, string, []string) {
	condition, args, index, fields := singleHashCandidates(meta, filter, requiredIndex)
	if condition != "" || requiredIndex != "" || len(meta.Settings.Indexes) < 2 || filter.Len() == 0 {
		return condition, args, index, fields
	}
	usedHash := false
	condition, args, fields = backends.HashUnion(filter, func(branch *types.Document) (string, []any, []string) {
		cond, values, _, keys := singleHashCandidates(meta, branch, "")
		if cond != "" {
			usedHash = true
			return cond, values, keys
		}
		for _, idx := range meta.Settings.Indexes {
			info, err := idx.BackendInfo()
			if err != nil || idx.TimeSeriesTTL {
				continue
			}
			field, terms := backends.OrdinaryUnionValues(info, branch)
			if field == "" {
				field, bounds := backends.OrdinaryUnionRange(info, branch)
				if field != "" {
					sql, args := unionRangeCondition(field, bounds)
					return sql, args, []string{field}
				}
				continue
			}
			if backends.NumericUnion(terms) {
				sql, args := hashEqualityCondition(field, terms, true)
				if sql == "" {
					continue
				}
				expr := jsonPathExpr(field)
				return backends.UnionPathCondition(field, expr, "("+sql+" OR ("+expr+" >= '[' AND "+expr+" < '\\'))"), args, []string{field}
			}
			if sql, args, ok := inCondition(jsonPathExpr(field), field, must.NotFail(types.NewArray(terms...))); ok {
				return backends.UnionPathCondition(field, jsonPathExpr(field), sql), args, []string{field}
			}
		}
		return "", nil, nil
	})
	if !usedHash {
		return "", nil, "", nil
	}
	// Leave INDEXED BY unset so SQLite can use MULTI-INDEX OR.
	return condition, args, "", fields
}

func singleHashCandidates(meta *metadata.Collection, filter *types.Document, requiredIndex string) (string, []any, string, []string) {
	if filter.Len() == 0 {
		return "", nil, "", nil
	}
	for _, index := range meta.Settings.Indexes {
		name := meta.TableName + "_" + index.Name
		if index.Hidden || (requiredIndex != "" && name != requiredIndex) {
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
			operands := backends.HashedEqualityValues(filter, key.Field)
			if requiredIndex != "" && len(operands) == 0 {
				// Search across prefix values without removing residual conditions.
				continue
			}
			condition, values := hashedPrefixCondition(key.Field, operands)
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

		hashes := backends.ScalarEqualityHashes(values)
		if len(hashes) == 0 || len(args)+len(hashes) > 512 {
			continue
		}

		expr := metadata.HashedKeyExpr(field, index.Key)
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
func hashedPrefixCondition(field string, values []any) (string, []any) {
	return hashEqualityCondition(field, values, false)
}

func hashEqualityCondition(field string, values []any, ordinary bool) (string, []any) {
	var args []any
	var hasNull, numeric, decimal bool
	var tags []string
	for _, raw := range values {
		value, tag := backends.HashPrefixJSON(raw)
		if tag != "" {
			tags = append(tags, tag)
			continue
		}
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
		case types.Decimal128:
			decimal = true
			continue
		case int32, int64, float64:
			numeric = true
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
	var clauses []string
	if hasNull {
		args = append(args, marshalPushdownValue(types.Null))
	}
	if len(args) != 0 {
		clauses = append(clauses, hashedLookupCondition(expr, len(args)))
	}
	if hasNull {
		clauses = append(clauses, expr+" IS NULL")
	}
	if numeric || decimal || len(tags) > 0 {
		typeExpr := metadata.DefaultColumn
		for _, part := range strings.Split(field, ".") {
			typeExpr += `->'$."$s"'->'p'->` + quoteJSONLabel(part)
		}
		if len(tags) > 0 {
			clauses = append(clauses, typeExpr+"->>'t'"+" IN ("+strings.Join(tags, ",")+")")

		}
		if !ordinary && (numeric || decimal) {
			clauses = append(clauses, typeExpr+"->>'t'"+backends.HashedNumericTypeCondition(decimal))
		} else if numeric || decimal {
			// Keep the type fallback searchable through the JSON expression
			// index. Decimal128 is quoted hex and finite JSON numbers start
			// with a minus sign or decimal digit.
			bounds := fmt.Sprintf(`%[1]s >= '"00000000000000000000000000000000"' AND %[1]s <= '"ffffffffffffffffffffffffffffffff"'`, expr)
			kind := typeExpr + "->>'t'" + backends.HashedNumericTypeCondition(decimal)
			clauses = append(clauses, "("+bounds+" AND "+kind+")")
			if decimal {
				clauses = append(clauses, "("+expr+" >= '-' AND "+expr+" < ':' AND "+kind+")")
			}
		}
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// Keep arrays even when no individual element satisfies both bounds.
// Quoted payloads can represent Decimal128 or nonfinite doubles.
func unionRangeCondition(field string, bounds []backends.UnionRangeBound) (string, []any) {
	expr := jsonPathExpr(field)
	// Retain embedded NULs even on SQLite versions that truncate
	// decoded JSON strings at the first zero byte.
	decoded := "CAST(json_extract(" + expr + ", '$') AS BLOB)"
	if checks, args := backends.UnionTextRange(bounds, decoded, func() string { return "?" }); checks != "" {
		text := "(" + expr + " >= '\"' AND " + expr + " < '#' AND (instr(" + expr + ", '\\u0000') > 0 OR (" + checks + ")))"
		array := "(" + expr + " >= '[' AND " + expr + " < '\\')"
		return backends.UnionPathCondition(field, expr, "("+text+" OR "+array+")"), args
	}
	var checks []string
	var args []any
	finite, quoted := backends.UnionNumericArms(bounds)
	for _, bound := range bounds {
		if !finite || bound.AllFinite {
			continue
		}
		checks = append(checks, "CAST("+expr+" AS REAL) "+bound.SQL+" ?")
		args = append(args, bound.Endpoint)
	}
	arms := []string{"(" + expr + " >= '[' AND " + expr + " < '\\')"}
	if finite {
		numbers := expr + " >= '-' AND " + expr + " < ':'"
		if len(checks) > 0 {
			numbers += " AND " + strings.Join(checks, " AND ")
		}
		arms = append(arms, "("+numbers+")")
	}
	if quoted {
		arms = append(arms, "("+expr+" >= '\"' AND "+expr+" < '#')")
	}
	return backends.UnionPathCondition(field, expr, "("+strings.Join(arms, " OR ")+")"), args
}
