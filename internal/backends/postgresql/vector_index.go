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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

type nativeVectorIndex struct {
	name, table, function, expression, dataType, operator, opClass string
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
	err = p.QueryRow(ctx, `SELECT n.nspname FROM pg_catalog.pg_extension e
		JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'vector'`).Scan(&extensionSchema)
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
	index.function = pgx.Identifier{c.dbName, backends.ReservedPrefix + "vector_array"}.Sanitize()
	index.dataType = pgx.Identifier{extensionSchema, "vector"}.Sanitize()
	index.opClass = pgx.Identifier{extensionSchema, index.opClass}.Sanitize()
	index.operator = "OPERATOR(" + pgx.Identifier{extensionSchema}.Sanitize() + "." + index.operator + ")"
	parts := path.Slice()
	for i := range parts {
		parts[i] = "E" + quoteLiteral(strings.ReplaceAll(parts[i], "\\", "\\\\"))
	}
	index.expression = fmt.Sprintf("(%s(%s#>ARRAY[%s], %d)::%s(%d))", index.function,
		metadata.DefaultColumn, strings.Join(parts, ","), spec.Dimensions, index.dataType, spec.Dimensions)
	return p, index, nil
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
		body := fmt.Sprintf(`BEGIN
			IF jsonb_typeof(value) <> 'array' THEN RETURN NULL; END IF;
			IF jsonb_array_length(value) <> dimensions OR EXISTS(
				SELECT 1 FROM jsonb_array_elements(value) AS element WHERE jsonb_typeof(element) <> 'number'
			) THEN RETURN NULL; END IF;
			RETURN value::text::%s;
		EXCEPTION WHEN data_exception THEN RETURN NULL;
		END`, index.dataType)
		ddl := fmt.Sprintf("CREATE OR REPLACE FUNCTION %s(value jsonb, dimensions integer) RETURNS %s "+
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

func (index nativeVectorIndex) candidatesSQL() string {
	return fmt.Sprintf("SELECT %s FROM %s WHERE %s IS NOT NULL ORDER BY %s %s $1::text::%s LIMIT $2",
		metadata.DefaultColumn, index.table, index.expression, index.expression, index.operator, index.dataType)
}

// VectorCandidates uses HNSW to retrieve a bounded set for full-precision reranking.
func (c *collection) VectorCandidates(ctx context.Context, spec backends.VectorIndexSpec, query []float64, count int) ([]*types.Document, error) {
	if count < 1 || count > 1000 || len(query) != spec.Dimensions {
		return nil, fmt.Errorf("invalid HNSW candidate count or query dimensions")
	}
	parts := make([]string, len(query))
	nonzero := false
	for i, value := range query {
		if math.IsNaN(value) || math.Abs(value) > math.MaxFloat32 {
			return nil, fmt.Errorf("HNSW query values must be finite float32 values")
		}
		nonzero = nonzero || float32(value) != 0
		parts[i] = strconv.FormatFloat(value, 'g', -1, 32)
	}
	if spec.Metric == "cosine" && !nonzero {
		return nil, fmt.Errorf("HNSW cosine queries require a nonzero vector")
	}

	p, index, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return nil, err
	}
	var docs []*types.Document
	err = pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		var exists bool
		name := pgx.Identifier{c.dbName, index.name}.Sanitize()
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", name).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("native vector index does not exist")
		}
		if _, err := tx.Exec(ctx, "SELECT set_config('hnsw.ef_search', $1, true), set_config('enable_seqscan', 'off', true)",
			strconv.Itoa(count)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, index.candidatesSQL(), "["+strings.Join(parts, ",")+"]", count)
		if err != nil {
			return err
		}
		docs, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (*types.Document, error) {
			var raw []byte
			if err := row.Scan(&raw); err != nil {
				return nil, err
			}
			return sjson.Unmarshal(raw)
		})
		return err
	})
	return docs, err
}
