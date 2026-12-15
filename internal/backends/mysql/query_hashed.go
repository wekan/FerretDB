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
func hashedNarrowing(filter *types.Document, indexes metadata.Indexes) (string, []any, []string, metadata.IndexInfo) {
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

			hashes := make([]any, 0, len(values))
			for _, value := range values {
				hash, ok := backends.ScalarEqualityHash(value)
				if !ok {
					break
				}
				hashes = append(hashes, hash)
			}
			if len(hashes) != len(values) {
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
	var null bool
	for _, value := range values {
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
		case int32, int64, float64:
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
		// Indexed ordinary keys use VARCHAR(255) generated columns.
		if len(encoded) > 255 {
			return "", nil
		}
		args = append(args, encoded)
	}

	col := metadata.QuoteIdent(metadata.SafeColumnName(field))
	// Use the server's JSON text for each constant, the same representation
	// the generated VARCHAR column uses. Numeric SJSON variants are still
	// necessary when equal BSON integers and doubles serialize differently.
	const marker = "CAST(JSON_EXTRACT(?, '$') AS CHAR)"
	if null {
		args = append(args, "null")
		return "(" + hashedColumnCondition(col, len(args), marker) + " OR " + col + " IS NULL)", args
	}
	return hashedColumnCondition(col, len(args), marker), args
}

func hashedColumnCondition(column string, count int, marker string) string {
	if count == 1 {
		return column + " = " + marker
	}
	return column + " IN (" + strings.Repeat(marker+", ", count-1) + marker + ")"
}
