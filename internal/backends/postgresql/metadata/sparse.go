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
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
)

func sparseKeyFunction(schema string) string {
	return pgx.Identifier{schema, backends.ReservedPrefix + "sparse_path"}.Sanitize()
}

// SparsePredicate renders the exact predicate shared by partial index DDL and reads.
func SparsePredicate(schema string, index IndexInfo) string {
	terms := make([]string, len(index.Key))
	for i, key := range index.Key {
		parts := strings.Split(key.Field, ".")
		for j, part := range parts {
			parts[j] = quoteString(part)
		}
		terms[i] = fmt.Sprintf("%s((%s - '$s'), ARRAY[%s])", sparseKeyFunction(schema), DefaultColumn, strings.Join(parts, ", "))
	}
	return "(" + strings.Join(terms, " OR ") + ")"
}

// The search stops at a value even if that value is JSON null or an empty
// terminal array. At intermediate arrays it follows canonical existing slots
// or traverses immediate document children, matching B-tree key extraction.
func sparseKeyFunctionSQL(schema string) string {
	return fmt.Sprintf(`CREATE OR REPLACE FUNCTION %[1]s(value jsonb, path text[]) RETURNS boolean
LANGUAGE plpgsql IMMUTABLE STRICT SET search_path = pg_catalog AS $fn$
DECLARE
    field text := path[1];
    pos bigint;
    child jsonb;
BEGIN
    IF cardinality(path) = 0 THEN
        RETURN true;
    END IF;
    IF jsonb_typeof(value) = 'object' THEN
        RETURN coalesce(%[1]s(value -> field, path[2:]), false);
    END IF;
    IF jsonb_typeof(value) <> 'array' THEN
        RETURN false;
    END IF;
    IF char_length(field) <= 10 AND field ~ '^(0|[1-9][0-9]*)$' THEN
        pos := field::bigint;
        IF pos < jsonb_array_length(value) THEN
            RETURN %[1]s(value -> pos::int, path[2:]);
        END IF;
    END IF;
    FOR child IN SELECT elem FROM jsonb_array_elements(value) AS elem LOOP
        IF jsonb_typeof(child) = 'object' AND %[1]s(child, path) THEN
            RETURN true;
        END IF;
    END LOOP;
    RETURN false;
END;
$fn$`, sparseKeyFunction(schema))
}
