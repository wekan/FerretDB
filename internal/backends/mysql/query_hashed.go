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
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
)

// hashedNarrowing uses native hash columns only to select candidates. Exact
// BSON equality, including rechecking hash collisions, stays in the handler.
func hashedNarrowing(filter *types.Document, indexes metadata.Indexes, hinted bool) (string, []any, []string, metadata.IndexInfo) {
	if filter.Len() == 0 {
		return "", nil, nil, metadata.IndexInfo{}
	}
	for _, index := range indexes {
		if index.Hidden {
			continue
		}
		var clauses, fields []string
		var args []any
		for _, key := range index.Key {
			values := backends.HashedEqualityValues(filter, key.Field)
			// A hint can scan the hash buckets across unconstrained prefixes.
			// Keep any non-equality condition in the residual filter.
			if hinted && !key.Hashed && len(values) == 0 {
				// FORCE INDEX alone may still produce a table scan. Include
				// every generated leading value, including missing fields.
				if len(clauses) == 0 {
					col := metadata.QuoteIdent(metadata.SafeColumnName(key.Field))
					clauses = append(clauses, "("+col+" IS NULL OR "+col+" >= '')")
				}
				continue
			}
			if len(values) == 0 || len(args)+len(values) > 512 {
				break
			}
			fields = append(fields, key.Field)
			if !key.Hashed {
				cond, prefixArgs := hashedPrefixCondition(key.Field, values)
				if cond == "" || len(args)+len(prefixArgs) > 512 {
					break
				}
				clauses = append(clauses, cond)
				args = append(args, prefixArgs...)
				continue
			}

			hashes := backends.ScalarEqualityHashes(values)
			if len(hashes) == 0 || len(args)+len(hashes) > 512 {
				break
			}
			clauses = append(clauses, hashedColumnCondition(metadata.QuoteIdent(index.HashedColumn()), len(hashes), "?"))
			return strings.Join(clauses, " AND "), append(args, hashes...), fields, index
		}
	}
	return "", nil, nil, metadata.IndexInfo{}
}

func hashedPrefixCondition(field string, values []any) (string, []any) {
	var args []any
	var null, numeric, decimal bool
	var tags []string
	for _, raw := range values {
		value, tag := backends.HashPrefixJSON(raw)
		if tag != "" {
			tags = append(tags, tag)
			continue
		}
		switch value := value.(type) {
		case types.NullType:
			null = true
			continue
		case bool, time.Time, types.Timestamp:
		case types.Binary:
			if len(value.B) == 0 {
				// Empty SJSON binary payloads can use either JSON spelling.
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
		default:
			if !certainText(value) {
				return "", nil
			}
		}

		encoded := jsonValue(value)
		// Legacy indexes may still use VARCHAR(255) generated columns.
		if len(encoded) > 255 {
			return "", nil
		}
		args = append(args, encoded)
	}

	col := metadata.QuoteIdent(metadata.SafeColumnName(field))
	// The generated text column uses the server's JSON text for numeric values.
	const marker = "CAST(JSON_EXTRACT(?, '$') AS CHAR)"
	var clauses []string
	if null {
		args = append(args, "null")
	}
	if len(args) != 0 {
		clauses = append(clauses, hashedColumnCondition(col, len(args), marker))
	}
	if null {
		clauses = append(clauses, col+" IS NULL")
	}
	if numeric || decimal || len(tags) > 0 {
		path := "$"
		for _, part := range strings.Split(field, ".") {
			path += `."$s"."p"` + strings.TrimPrefix(jsonPath(part), "$")
		}
		typeExpr := "JSON_UNQUOTE(JSON_EXTRACT(" + metadata.DefaultColumn + ", ?))"
		if len(tags) > 0 {
			clauses = append(clauses, typeExpr+" IN ("+strings.Join(tags, ",")+")")
			args = append(args, path+`."t"`)
		}
		if numeric || decimal {
			condition := typeExpr + backends.HashedNumericTypeCondition(decimal)
			if !decimal {
				// Decimal128 is stored as a quoted, lowercase 32-digit hex string.
				// Bound the type fallback so the ordinary numeric alternatives can
				// still seek through both parts of a compound hashed index.
				const bounds = ` BETWEEN '"00000000000000000000000000000000"' AND '"ffffffffffffffffffffffffffffffff"' AND `
				condition = "(" + col + bounds + condition + ")"
			}
			clauses = append(clauses, condition)
			args = append(args, path+`."t"`)
		}
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

func hashedColumnCondition(column string, count int, marker string) string {
	if count == 1 {
		return column + " = " + marker
	}
	return column + " IN (" + strings.Repeat(marker+", ", count-1) + marker + ")"
}

// Keep arrays even when no individual element satisfies both bounds.
// Quoted payloads can represent Decimal128 or nonfinite doubles.
func unionRangeCondition(field string, bounds []backends.UnionRangeBound) (string, []any) {
	expr := metadata.QuoteIdent(metadata.SafeColumnName(field))
	decoded := "CAST(JSON_UNQUOTE(" + expr + ") AS BINARY)"
	if checks, args := backends.UnionTextRange(bounds, decoded, func() string { return "?" }); checks != "" {
		text := "(" + expr + " LIKE '\"%' AND " + checks + ")"
		return backends.UnionPathCondition(field, expr, "("+text+" OR "+expr+" LIKE '[%')"), args
	}
	var checks []string
	var args []any
	finite, quoted := backends.UnionNumericArms(bounds)
	for _, bound := range bounds {
		if !finite || bound.AllFinite {
			continue
		}
		checks = append(checks, "("+expr+" + 0e0) "+bound.SQL+" ?")
		args = append(args, bound.Endpoint)
	}
	arms := []string{"(" + expr + " LIKE '[%')"}
	if finite {
		numbers := expr + " >= '-' AND " + expr + " < ':'"
		if len(checks) > 0 {
			numbers += " AND " + strings.Join(checks, " AND ")
		}
		arms = append(arms, "("+numbers+")")
	}
	if quoted {
		arms = append(arms, "("+expr+" LIKE '\"%')")
	}

	return backends.UnionPathCondition(field, expr, "("+strings.Join(arms, " OR ")+")"), args
}
