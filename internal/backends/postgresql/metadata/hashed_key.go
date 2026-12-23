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

// Package metadata provides access to databases and collections information.
package metadata

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

// MapHashedIndexError maps rejected arrays to the MongoDB index error.
func MapHashedIndexError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgerrcode.CheckViolation &&
		(pgErr.Message == backends.HashedIndexArrayMessage ||
			strings.HasPrefix(pgErr.Message, backends.HashedIndexArrayMessage+". Found array at path: ")) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrHashedIndexArray, pgErr.Message)
	}
	return err
}

// HashedIndexExpr builds the same PostgreSQL expression for indexes and lookups.
func HashedIndexExpr(schema, field string, keys []IndexKeyPair) string {
	name := pgx.Identifier{schema, backends.ReservedPrefix + "hashed_key"}.Sanitize()
	paths := [][]string{strings.Split(field, ".")}
	width := len(paths[0])
	for _, key := range keys {
		if !key.Hashed {
			path := strings.Split(key.Field, ".")
			width = max(width, len(path))
			paths = append(paths, path)
		}
	}
	rows := make([]string, len(paths))
	for i, path := range paths {
		columns := make([]string, width)
		for j := range columns {
			columns[j] = "NULL"
			if j < len(path) {
				columns[j] = quoteString(path[j])
			}
		}
		rows[i] = "ARRAY[" + strings.Join(columns, ", ") + "]"
	}
	return fmt.Sprintf("%s(%s, ARRAY[%s])", name, DefaultColumn, strings.Join(rows, ", "))
}

func hashedKeyFunctions(schema string) []string {
	name := func(suffix string) string {
		return pgx.Identifier{schema, backends.ReservedPrefix + suffix}.Sanitize()
	}
	littleEndian, hashBytes, hashedKey := name("hash_le"), name("hash_bytes"), name("hashed_key")
	return []string{
		fmt.Sprintf(`CREATE OR REPLACE FUNCTION %s(n bigint, width integer) RETURNS bytea
			LANGUAGE sql IMMUTABLE STRICT SET search_path = pg_catalog AS $fn$
			SELECT decode(string_agg(lpad(to_hex(get_byte(int8send(n), i)), 2, '0'), '' ORDER BY i DESC), 'hex')
			FROM generate_series(8 - width, 7) AS i
		$fn$`, littleEndian),
		fmt.Sprintf(hashedKeyBytesSQL, hashBytes, littleEndian),
		fmt.Sprintf(hashedKeySQL, hashedKey, hashBytes),
	}
}

// refreshHashedKeyFunctions checks the encoder and extractor bodies under the
// schema DDL lock. Existing expression keys keep the same byte representation.
func refreshHashedKeyFunctions(ctx context.Context, tx pgx.Tx, schema string) error {
	statements := hashedKeyFunctions(schema)
	body := func(statement string) string {
		_, sql, _ := strings.Cut(statement, "$fn$")
		sql, _, _ = strings.Cut(sql, "$fn$")
		return sql
	}
	encoder := pgx.Identifier{schema, backends.ReservedPrefix + "hash_bytes"}.Sanitize()
	extractor := pgx.Identifier{schema, backends.ReservedPrefix + "hashed_key"}.Sanitize()
	const query = `SELECT EXISTS (
 SELECT FROM pg_catalog.pg_proc WHERE oid=pg_catalog.to_regprocedure($1) AND prosrc=$2
 ) AND EXISTS (
 SELECT FROM pg_catalog.pg_proc WHERE oid=pg_catalog.to_regprocedure($3) AND prosrc=$4
 )`
	var current bool
	if err := tx.QueryRow(ctx, query, encoder+"(jsonb,jsonb,text)", body(statements[1]),
		extractor+"(jsonb,text[])", body(statements[2])).Scan(&current); err != nil {
		return err
	}
	if current {
		return nil
	}
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// The byte stream uses MongoDB's canonical BSON type tags, not JSON types.
// SJSON carries BSON types and object key order separately from JSONB.
const hashedKeyBytesSQL = `CREATE OR REPLACE FUNCTION %[1]s(value jsonb, spec jsonb, field_name text) RETURNS bytea
LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog AS $fn$
DECLARE
	kind text := coalesce(spec ->> 't', 'null');
	field_bytes bytea := ''::bytea;
	zero bytea := decode('00', 'hex');
	payload bytea := ''::bytea;
	tag integer;
	member text;
	i integer;
	number double precision;
	integer_value bigint;
	decimal_text text;
	high_bits bigint;
	low_bits bigint;
	negative boolean;
	decimal_exp integer;
	coefficient numeric;
	scale_factor numeric;
	remainder numeric;
	whole numeric;
	subtype integer;
BEGIN
	IF field_name IS NOT NULL THEN
		field_bytes := convert_to(field_name, 'UTF8') || zero;
	END IF;
	CASE kind
	WHEN 'minKey' THEN tag := -1;
	WHEN 'maxKey' THEN tag := 127;
	WHEN 'null' THEN tag := 5;
	WHEN 'int', 'long' THEN
		tag := 10;
		payload := %[2]s((value #>> '{}')::bigint, 8);
	WHEN 'double' THEN
		tag := 10;
		number := (value #>> '{}')::double precision;
		integer_value := CASE
			WHEN number = 'NaN'::double precision THEN 0
			WHEN number = 9223372036854775808::double precision
				OR number <= -9223372036854775808::double precision THEN -9223372036854775808
			WHEN number > 9223372036854775808::double precision THEN 9223372036854775807
			ELSE trunc(number)::bigint
		END;
		payload := %[2]s(integer_value, 8);
	WHEN 'undefined' THEN tag := 0;
	WHEN 'decimal' THEN
		tag := 10;
		-- SJSON stores the original IEEE Decimal128 bits in big-endian hex.
		decimal_text := value #>> '{}';
		high_bits := ('x' || left(decimal_text, 16))::bit(64)::bigint;
		low_bits := ('x' || right(decimal_text, 16))::bit(64)::bigint;
		negative := high_bits < 0;
		IF ((high_bits >> 58) & 31) = 31 THEN
			whole := 0; -- NaN
		ELSIF ((high_bits >> 58) & 31) = 30 THEN
			whole := 9223372036854775808; -- Infinity, clamped below.
		ELSIF ((high_bits >> 61) & 3) = 3 THEN
			whole := 0; -- Noncanonical significand encoding.
		ELSE
			decimal_exp := ((high_bits >> 49) & 16383) - 6176;
			coefficient := (high_bits & 562949953421311)::numeric * 18446744073709551616 + low_bits;
			IF low_bits < 0 THEN
				coefficient := coefficient + 18446744073709551616;
			END IF;
			IF coefficient = 0 OR decimal_exp < -34 THEN
				whole := 0;
			ELSIF decimal_exp > 18 THEN
				whole := 9223372036854775808;
			ELSE
				scale_factor := ('1' || repeat('0', abs(decimal_exp)))::numeric;
				IF decimal_exp < 0 THEN
					whole := div(coefficient, scale_factor);
					remainder := mod(coefficient, scale_factor) * 2;
					IF remainder > scale_factor OR (remainder = scale_factor AND mod(whole, 2) = 1) THEN
						whole := whole + 1;
					END IF;
				ELSE
					whole := coefficient * scale_factor;
				END IF;
			END IF;
		END IF;
		integer_value := CASE
			WHEN negative THEN greatest(-whole, -9223372036854775808)
			ELSE least(whole, 9223372036854775807)
		END;
		payload := %[2]s(integer_value, 8);
	WHEN 'string', 'symbol', 'javascript' THEN
		tag := CASE WHEN kind = 'javascript' THEN 60 ELSE 15 END;
		payload := CASE WHEN jsonb_typeof(value) = 'object' THEN decode(value ->> '$nul', 'hex') ELSE convert_to(value #>> '{}', 'UTF8') END || zero;
		payload := %[2]s(octet_length(payload), 4) || payload;
	WHEN 'object' THEN
		tag := 20;
		FOR member IN SELECT jsonb_array_elements_text(spec -> '$s' -> '$k') LOOP
			payload := payload || %[1]s(value -> member, spec -> '$s' -> 'p' -> member, member);
		END LOOP;
		payload := payload || %[2]s(0, 4);
	WHEN 'array' THEN
		tag := 25;
		FOR i IN 0 .. jsonb_array_length(value) - 1 LOOP
			payload := payload || %[1]s(value -> i, spec -> 'i' -> i, i::text);
		END LOOP;
		payload := payload || %[2]s(0, 4);
	WHEN 'binData' THEN
		tag := 30;
		subtype := (spec ->> 's')::integer;
		payload := decode(coalesce(value #>> '{}', ''), 'base64');
		-- SJSON retains the wire payload, including any legacy subtype 2 length.
		payload := %[2]s(octet_length(payload), 4) || set_byte(zero, 0, subtype) || payload;
	WHEN 'objectId' THEN
		tag := 35;
		payload := decode(value #>> '{}', 'hex');
	WHEN 'bool' THEN
		tag := 40;
		payload := set_byte(zero, 0, ((value #>> '{}')::boolean)::integer);
	WHEN 'date' THEN
		tag := 45;
		payload := %[2]s((value #>> '{}')::bigint, 8);
	WHEN 'timestamp' THEN
		tag := 47;
		payload := %[2]s(CASE WHEN (value #>> '{}')::numeric > 9223372036854775807
			THEN ((value #>> '{}')::numeric - 18446744073709551616)::bigint
			ELSE (value #>> '{}')::bigint END, 8);
	WHEN 'regex' THEN
		tag := 50;
		payload := convert_to(value #>> '{}', 'UTF8') || zero || convert_to(spec ->> 'o', 'UTF8') || zero;
	WHEN 'dbPointer' THEN
		tag := 55;
		payload := CASE WHEN jsonb_typeof(value -> 'namespace') = 'object' THEN decode(value -> 'namespace' ->> '$nul', 'hex') ELSE convert_to(value ->> 'namespace', 'UTF8') END || zero;
		payload := %[2]s(octet_length(payload), 4) || payload || decode(value ->> 'id', 'hex');
	WHEN 'javascriptWithScope' THEN
		tag := 65;
		payload := CASE WHEN jsonb_typeof(value -> 'code') = 'object' THEN decode(value -> 'code' ->> '$nul', 'hex') ELSE convert_to(value ->> 'code', 'UTF8') END || zero ||
			substring(%[1]s(value -> 'scope', jsonb_build_object('t', 'object', '$s', value -> 'scope' -> '$s'), NULL) FROM 5);
	ELSE
		RAISE EXCEPTION 'Unsupported BSON index key type: %%', kind;
	END CASE;
	RETURN %[2]s(tag, 4) || field_bytes || payload;
END;
$fn$`

const hashedKeySQL = `CREATE OR REPLACE FUNCTION %[1]s(document jsonb, paths text[][]) RETURNS bigint
LANGUAGE plpgsql IMMUTABLE STRICT SET search_path = pg_catalog AS $fn$
DECLARE
	path text[];
	part text;
	value jsonb;
	spec jsonb;
	hash_hex text;
	pos integer;
BEGIN
	FOREACH path SLICE 1 IN ARRAY paths LOOP
		pos := 0;
		value := document;
		spec := jsonb_build_object('t', 'object', '$s', document -> '$s');
		FOREACH part IN ARRAY path LOOP
			EXIT WHEN part IS NULL;
			pos := pos + 1;
			IF spec ->> 't' IS DISTINCT FROM 'object' THEN
				spec := NULL;
				value := NULL;
				EXIT;
			END IF;
			spec := spec -> '$s' -> 'p' -> part;
			value := value -> part;
			IF spec ->> 't' = 'array' THEN
				RAISE EXCEPTION 'hashed indexes do not currently support array values. Found array at path: %%', array_to_string(path[1:pos], '.')
					USING ERRCODE = 'check_violation';
			END IF;
		END LOOP;
		IF hash_hex IS NULL THEN
			hash_hex := md5(decode('00000000', 'hex') || %[2]s(value, spec, NULL));
		END IF;
	END LOOP;
	SELECT string_agg(substr(hash_hex, i, 2), '' ORDER BY i DESC)
		INTO hash_hex FROM generate_series(1, 15, 2) AS i;
	RETURN ('x' || hash_hex)::bit(64)::bigint;
END;
$fn$`
