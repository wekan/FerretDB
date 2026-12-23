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
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

type nativeVectorIndex struct {
	name, table, function, expression, legacyExpression, dataType, operator, opClass string
	iterativeScan                                                                    bool
}

func (c *collection) vectorIndex(ctx context.Context, spec backends.VectorIndexSpec) (*pgxpool.Pool, nativeVectorIndex, error) {
	var index nativeVectorIndex
	if spec.ID == "" || spec.Owner == "" || spec.Dimensions < 1 || spec.Dimensions > 2000 {
		return nil, index, fmt.Errorf("HNSW requires an index identity and 1 to 2000 dimensions")
	}
	path, err := types.NewPathFromString(spec.Path)
	if err != nil {
		return nil, index, err
	}
	p, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, index, err
	}
	if p == nil || c.r.YugabyteDB() {
		return nil, index, backends.ErrVectorIndexUnsupported
	}
	collection, err := c.r.CollectionGet(ctx, c.dbName, c.name)
	if err != nil {
		return nil, index, err
	}
	if collection == nil || collection.UUID != spec.Owner {
		return nil, index, fmt.Errorf("the vector index collection incarnation changed")
	}
	var extensionSchema string
	err = p.QueryRow(ctx, `SELECT n.nspname,
		COALESCE(string_to_array(substring(e.extversion from '^[0-9]+[.][0-9]+'), '.')::integer[] >= ARRAY[0,8], false)
		FROM pg_catalog.pg_extension e JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'vector'`).Scan(&extensionSchema, &index.iterativeScan)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, index, backends.ErrVectorIndexUnsupported
	}
	if err != nil {
		return nil, index, err
	}
	switch spec.Metric {
	case "euclidean":
		index.operator, index.opClass = "<->", "vector_l2_ops"
	case "cosine":
		index.operator, index.opClass = "<=>", "vector_cosine_ops"
	case "dotProduct":
		index.operator, index.opClass = "<#>", "vector_ip_ops"
	default:
		return nil, index, fmt.Errorf("invalid vector distance metric")
	}
	digest := sha256.Sum256([]byte(fmt.Sprintf("%q/%q/%q/%q/%d", spec.Owner, spec.ID, spec.Metric, spec.Path, spec.Dimensions)))
	index.name = fmt.Sprintf("%sann_%x", backends.ReservedPrefix, digest[:16])
	index.table = pgx.Identifier{c.dbName, collection.TableName}.Sanitize()
	legacy := pgx.Identifier{c.dbName, backends.ReservedPrefix + "vector_array"}.Sanitize()
	index.function = pgx.Identifier{c.dbName, backends.ReservedPrefix + "vector_value"}.Sanitize()
	index.dataType = pgx.Identifier{extensionSchema, "vector"}.Sanitize()
	index.opClass = pgx.Identifier{extensionSchema, index.opClass}.Sanitize()
	index.operator = "OPERATOR(" + pgx.Identifier{extensionSchema}.Sanitize() + "." + index.operator + ")"
	parts := path.Slice()
	for i := range parts {
		parts[i] = "E" + quoteLiteral(strings.ReplaceAll(parts[i], "\\", "\\\\"))
	}
	index.legacyExpression = fmt.Sprintf("(%s(%s#>ARRAY[%s], %d)::%s(%d))", legacy,
		metadata.DefaultColumn, strings.Join(parts, ","), spec.Dimensions, index.dataType, spec.Dimensions)
	index.expression = fmt.Sprintf("(%s(%s, ARRAY[%s], %d)::%s(%d))", index.function,
		metadata.DefaultColumn, strings.Join(parts, ","), spec.Dimensions, index.dataType, spec.Dimensions)
	return p, index, nil
}

// VectorIndexReady checks the physical generation on the current source table.
func (c *collection) VectorIndexReady(ctx context.Context, spec backends.VectorIndexSpec) (bool, error) {
	p, index, err := c.vectorIndex(ctx, spec)
	if errors.Is(err, backends.ErrVectorIndexUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	name := pgx.Identifier{c.dbName, index.name}.Sanitize()
	var ready bool
	err = c.withVectorRead(ctx, p, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_index
 WHERE indexrelid=to_regclass($1) AND indrelid=to_regclass($2) AND indisvalid AND indisready)`, name, index.table).Scan(&ready)
	})
	return ready, err
}

// CreateVectorIndex creates an expression index maintained by PostgreSQL writes.
func (c *collection) CreateVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) error {
	p, index, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return err
	}
	return pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext('ferretdb vector index'), hashtext($1))", c.dbName); err != nil {
			return err
		}
		// Treat malformed or unrepresentable embeddings like missing values.
		body := fmt.Sprintf(vectorValueBody, index.dataType, types.BinaryVector)
		ddl := fmt.Sprintf("CREATE OR REPLACE FUNCTION %s(value jsonb, path text[], dimensions integer) RETURNS %s "+
			"LANGUAGE plpgsql IMMUTABLE STRICT SET search_path = pg_catalog AS %s", index.function, index.dataType, "E"+quoteLiteral(strings.ReplaceAll(body, "\\", "\\\\")))
		if _, err := tx.Exec(ctx, ddl); err != nil {
			return err
		}
		q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s USING hnsw (%s %s) WHERE %s IS NOT NULL",
			pgx.Identifier{index.name}.Sanitize(), index.table, index.expression, index.opClass, index.expression)
		_, err := tx.Exec(ctx, q)
		return err
	})
}

// DropVectorIndex removes the named physical index.
func (c *collection) DropVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) error {
	p, index, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return err
	}
	_, err = p.Exec(ctx, "DROP INDEX IF EXISTS "+pgx.Identifier{c.dbName, index.name}.Sanitize())
	return err
}

func (index nativeVectorIndex) orderedCandidatesSQL() string {
	return fmt.Sprintf("SELECT %s FROM %s WHERE %s IS NOT NULL ORDER BY %s %s $1::text::%s",
		metadata.DefaultColumn, index.table, index.expression, index.expression, index.operator, index.dataType)
}

// VectorCandidates uses HNSW to retrieve a bounded set for full-precision reranking.
func (c *collection) VectorCandidates(ctx context.Context, spec backends.VectorIndexSpec, query []float64, count int, filter backends.VectorCandidateFilter, visit func(*types.Document) error) error {
	if count < 1 || count > 1000 || len(query) != spec.Dimensions {
		return fmt.Errorf("invalid HNSW candidate count or query dimensions")
	}
	parts := make([]string, len(query))
	nonzero := false
	for i, value := range query {
		if math.IsNaN(value) || math.Abs(value) > math.MaxFloat32 {
			return fmt.Errorf("HNSW query values must be finite float32 values")
		}
		nonzero = nonzero || float32(value) != 0
		parts[i] = strconv.FormatFloat(value, 'g', -1, 32)
	}
	if spec.Metric == "cosine" && !nonzero {
		return fmt.Errorf("HNSW cosine queries require a nonzero vector")
	}

	p, index, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return err
	}
	return c.withVectorRead(ctx, p, func(tx pgx.Tx) error {
		var native, legacy bool
		name := pgx.Identifier{c.dbName, index.name}.Sanitize()
		if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL, EXISTS (
			SELECT 1 FROM pg_depend d JOIN pg_proc p ON p.oid = d.refobjid
			WHERE d.classid = 'pg_class'::regclass AND d.objid = to_regclass($1)
			AND d.refclassid = 'pg_proc'::regclass AND p.proname = $2
		)`, name, backends.ReservedPrefix+"vector_array").Scan(&native, &legacy); err != nil {
			return err
		}
		if !native {
			return fmt.Errorf("native vector index does not exist")
		}
		if legacy {
			index.expression = index.legacyExpression
		}
		query := "[" + strings.Join(parts, ",") + "]"
		budget := count
		if index.iterativeScan {
			// Invisible heap tuples can exhaust a small HNSW candidate
			// window, including after a transaction rolls back its writes.
			budget = max(count, 40)
			if _, err := tx.Exec(ctx, "SET LOCAL hnsw.iterative_scan = strict_order"); err != nil {
				return err
			}
		} else if filter != nil {
			// Before pgvector 0.8 the initial window is the full scan budget.
			budget = 1000
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('hnsw.ef_search', $1, true), set_config('enable_seqscan', 'off', true)",
			strconv.Itoa(budget)); err != nil {
			return err
		}
		if filter != nil {
			return filteredVectorCandidates(ctx, tx, index.orderedCandidatesSQL(), query, count, filter, visit)
		}
		rows, err := tx.Query(ctx, index.orderedCandidatesSQL()+" LIMIT $2", query, count)
		if err != nil {
			return err
		}
		_, err = visitVectorRows(ctx, rows, &count, nil, visit)
		return err
	})
}

// withVectorRead uses the caller's snapshot. Rolling back its read-only
// savepoint discards the HNSW session settings and the candidate cursor
// without changing the enclosing transaction.
func (c *collection) withVectorRead(ctx context.Context, p *pgxpool.Pool, read func(pgx.Tx) error) error {
	if boundTransaction(ctx) == nil {
		return pool.InTransaction(ctx, p, read)
	}
	return c.withTransaction(ctx, p, pgx.TxOptions{}, func(tx pgx.Tx) error {
		scope, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		readErr := read(scope)
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return errors.Join(readErr, scope.Rollback(cleanupCtx))
	})
}

// filteredVectorCandidates stops the server-side scan once enough matching
// documents have been collected. Rejected documents never consume the limit.
func filteredVectorCandidates(ctx context.Context, tx pgx.Tx, sql, query string, count int, filter backends.VectorCandidateFilter, visit func(*types.Document) error) error {
	if _, err := tx.Exec(ctx, "DECLARE ferretdb_vector_candidates NO SCROLL CURSOR FOR "+sql, query); err != nil {
		return err
	}
	const batch = 64
	for count > 0 {
		rows, err := tx.Query(ctx, "FETCH FORWARD "+strconv.Itoa(batch)+" FROM ferretdb_vector_candidates")
		if err != nil {
			return err
		}
		scanned, err := visitVectorRows(ctx, rows, &count, filter, visit)
		if err != nil {
			return err
		}
		if scanned < batch {
			break
		}
	}
	return nil
}

// visitVectorRows hands each accepted row to the ranker before decoding
// another. Rejected rows count towards the fetch size only.
func visitVectorRows(ctx context.Context, rows pgx.Rows, remaining *int, filter backends.VectorCandidateFilter, visit func(*types.Document) error) (int, error) {
	defer rows.Close()
	scanned := 0
	for *remaining > 0 {
		if err := ctx.Err(); err != nil {
			return scanned, err
		}
		if !rows.Next() {
			break
		}
		scanned++
		doc, err := scanVectorCandidate(rows)
		if err != nil {
			return scanned, err
		}
		if filter != nil {
			match, err := filter(doc)
			if err != nil {
				return scanned, err
			}
			if !match {
				continue
			}
		}
		if err := visit(doc); err != nil {
			return scanned, err
		}
		(*remaining)--
	}
	rows.Close()
	return scanned, rows.Err()
}

func scanVectorCandidate(row pgx.CollectableRow) (*types.Document, error) {
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		return nil, err
	}
	return sjson.Unmarshal(raw)
}

// vectorValueBody walks the SJSON value and its matching schema together.
// BSON binary float32 is little-endian IEEE 754. Build each value in double
// precision so subnormal single-precision components survive conversion.
const vectorValueBody = `DECLARE
	field text;
	array_index integer;
	element jsonb := jsonb_build_object('$s', value->'$s');
	payload bytea;
	dtype integer;
	padding integer;
	byte_offset integer;
	bits bigint;
	exponent integer;
	fraction bigint;
	components double precision[] := '{}';
	component double precision;
BEGIN
	FOREACH field IN ARRAY path LOOP
		IF element->>'t' = 'array' THEN
			IF field !~ '^[+-]?[0-9]+$' THEN RETURN NULL; END IF;
			array_index := field::integer;
			IF array_index < 0 THEN RETURN NULL; END IF;
			element := element->'i'->array_index;
			value := value->array_index;
		ELSE
			element := element->'$s'->'p'->field;
			value := value->field;
		END IF;
	END LOOP;
	IF jsonb_typeof(value) = 'array' THEN
		IF jsonb_array_length(value) <> dimensions OR EXISTS(
			SELECT 1 FROM jsonb_array_elements(value) AS item WHERE jsonb_typeof(item) <> 'number'
		) THEN RETURN NULL; END IF;
		RETURN value::text::%[1]s;
	END IF;
	IF element->>'t' IS DISTINCT FROM 'binData' OR element->>'s' IS DISTINCT FROM '%[2]d'
		OR jsonb_typeof(value) IS DISTINCT FROM 'string' THEN RETURN NULL; END IF;
	payload := decode(value #>> '{}', 'base64');
	IF length(payload) < 2 THEN RETURN NULL; END IF;
	dtype := get_byte(payload, 0);
	padding := get_byte(payload, 1);
	CASE dtype
		WHEN 3 THEN
			IF padding <> 0 OR length(payload) <> 2 + dimensions THEN RETURN NULL; END IF;
			FOR i IN 2..length(payload)-1 LOOP
				bits := get_byte(payload, i);
				components := array_append(components, ((bits # 128) - 128)::double precision);
			END LOOP;
		WHEN 39 THEN
			IF padding <> 0 OR length(payload) <> 2 + 4 * dimensions THEN RETURN NULL; END IF;
			FOR i IN 0..dimensions-1 LOOP
				byte_offset := 2 + 4 * i;
				bits := get_byte(payload, byte_offset)::bigint
					| (get_byte(payload, byte_offset + 1)::bigint << 8)
					| (get_byte(payload, byte_offset + 2)::bigint << 16)
					| (get_byte(payload, byte_offset + 3)::bigint << 24);
				exponent := (bits >> 23) & 255;
				IF exponent = 255 THEN RETURN NULL; END IF;
				fraction := bits & 8388607;
				IF exponent <> 0 THEN fraction := fraction | 8388608; END IF;
				component := fraction * power(2::double precision, greatest(exponent, 1) - 150);
				IF (bits >> 31) <> 0 THEN component := -component; END IF;
				components := array_append(components, component);
			END LOOP;
		WHEN 16 THEN
			IF padding > 7 OR 8 * (length(payload) - 2) - padding <> dimensions THEN RETURN NULL; END IF;
			FOR i IN 0..dimensions-1 LOOP
				components := array_append(components,
					((get_byte(payload, 2 + i / 8) >> (7 - i %% 8)) & 1)::double precision);
			END LOOP;
		ELSE RETURN NULL;
	END CASE;
	RETURN components::%[1]s;
EXCEPTION WHEN data_exception THEN RETURN NULL;
END`
