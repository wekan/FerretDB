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
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/vector"
)

type mariaVectorIndex struct {
	db                     *fsql.DB
	source, table, pending string
	path                   types.Path
	spec                   backends.VectorIndexSpec
}

func (c *collection) vectorIndex(ctx context.Context, spec backends.VectorIndexSpec) (*mariaVectorIndex, error) {
	if spec.Metric != "cosine" && spec.Metric != "euclidean" {
		return nil, backends.ErrVectorIndexUnsupported
	}
	if spec.Owner == "" || spec.ID == "" || spec.Dimensions < 1 || spec.Dimensions > 2000 {
		return nil, fmt.Errorf("invalid MariaDB vector index definition")
	}
	path, err := types.NewPathFromString(spec.Path)
	if err != nil {
		return nil, err
	}
	db, err := c.r.DatabaseGetExisting(ctx, c.dbName)
	if err != nil {
		return nil, err
	}
	// DatabaseGetExisting initializes server capabilities on first access.
	if db == nil || !c.r.TextJSON() {
		return nil, backends.ErrVectorIndexUnsupported
	}
	meta, err := c.r.ReadIndexCatalog(ctx, c.dbName, c.name)
	if err != nil {
		return nil, err
	}
	if meta == nil || meta.UUID != spec.Owner {
		return nil, fmt.Errorf("vector index collection changed")
	}
	if !meta.Capped() && meta.RecordOrderColumn != metadata.RecordIDColumn {
		return nil, backends.ErrVectorIndexUnsupported
	}
	name := metadata.VectorTableName(spec.Owner, spec.ID)
	prefix := metadata.QuoteIdent(c.dbName) + "."
	return &mariaVectorIndex{db: db, source: prefix + metadata.QuoteIdent(meta.TableName), table: prefix + name, pending: prefix + name + "_q", spec: spec, path: path}, nil
}

// CreateVectorIndex installs change capture before backfill. Each queue entry
// is the latest committed image of a record, or NULL for a deletion.
func (c *collection) CreateVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) (err error) {
	idx, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return err
	}
	var version string
	if err = idx.db.QueryRowContext(ctx, "SELECT VERSION()").Scan(&version); err != nil {
		return err
	}
	var major, minor int
	if _, e := fmt.Sscanf(version, "%d.%d", &major, &minor); e != nil || major < 11 || major == 11 && minor < 7 {
		return backends.ErrVectorIndexUnsupported
	}
	ddl := fmt.Sprintf("CREATE TABLE %s (rid BIGINT PRIMARY KEY,v VECTOR(%d) NOT NULL,VECTOR INDEX(v) DISTANCE=%s) ENGINE=InnoDB COMMENT='FerretDB vector'", idx.table, spec.Dimensions, spec.Metric)
	if _, err = idx.db.ExecContext(ctx, ddl); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = idx.drop(cleanup)
		}
	}()
	if _, err = idx.db.ExecContext(ctx, "CREATE TABLE "+idx.pending+" (rid BIGINT PRIMARY KEY,doc LONGBLOB) ENGINE=InnoDB COMMENT='FerretDB vector'"); err != nil {
		return err
	}
	for _, event := range []string{"DELETE", "UPDATE", "INSERT"} {
		row, value := "NEW", "NEW."+metadata.DefaultColumn
		if event == "DELETE" {
			row, value = "OLD", "NULL"
		}
		q := fmt.Sprintf("CREATE TRIGGER %s_%s AFTER %s ON %s FOR EACH ROW REPLACE INTO %s VALUES (%s.%s,%s)", idx.table, event[:1], event, idx.source, idx.pending, row, metadata.RecordIDColumn, value)
		if _, err = idx.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	q := fmt.Sprintf("INSERT IGNORE INTO %s SELECT %s,%s FROM %s", idx.pending, metadata.RecordIDColumn, metadata.DefaultColumn, idx.source)
	if _, err = idx.db.ExecContext(ctx, q); err != nil {
		return err
	}
	return idx.db.InTransaction(ctx, func(tx *fsql.Tx) error { return idx.sync(ctx, tx) })
}

func (idx *mariaVectorIndex) drop(ctx context.Context) error {
	for _, suffix := range []string{"_I", "_U", "_D"} {
		if _, err := idx.db.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+idx.table+suffix); err != nil {
			return err
		}
	}
	_, err := idx.db.ExecContext(ctx, "DROP TABLE IF EXISTS "+idx.table+","+idx.pending)
	return err
}

// DropVectorIndex removes only this physical generation.
func (c *collection) DropVectorIndex(ctx context.Context, spec backends.VectorIndexSpec) error {
	idx, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return err
	}
	return idx.drop(ctx)
}

func mariaVector(values []float64, spec backends.VectorIndexSpec) []byte {
	if len(values) != spec.Dimensions {
		return nil
	}
	if spec.Metric == "cosine" && !vector.Normalize(values) {
		return nil
	}
	b := make([]byte, len(values)*4)
	for i, n := range values {
		if math.IsNaN(n) || math.Abs(n) > math.MaxFloat32 {
			return nil
		}
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(float32(n)))
	}
	return b
}

// Drain changes in primary key order. The queue locks stay held until the
// candidate read commits, so a failed refresh can be retried without gaps.
func (idx *mariaVectorIndex) sync(ctx context.Context, tx *fsql.Tx) error {
	for {
		rows, err := tx.QueryContext(ctx, "SELECT rid,doc FROM "+idx.pending+" ORDER BY rid LIMIT 64 FOR UPDATE")
		if err != nil {
			return err
		}
		// Decode one document at a time. Only bounded float32 vectors and
		// record IDs need to survive until the result set is closed.
		var ids, remove, replace []any
		for rows.Next() {
			var id int64
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			var encoded []byte
			if raw != nil {
				doc, err := sjson.Unmarshal(raw)
				if err != nil {
					rows.Close()
					return err
				}
				v, _ := doc.GetByPath(idx.path)
				encoded = mariaVector(vector.Decode(v), idx.spec)
			}
			ids = append(ids, id)
			if encoded == nil {
				remove = append(remove, id)
			} else {
				// Binding raw float bytes as text can corrupt them during charset conversion.
				replace = append(replace, id, hex.EncodeToString(encoded))
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		deleteRows := func(table string, keys []any) error {
			if len(keys) == 0 {
				return nil
			}
			q := "DELETE FROM " + table + " WHERE rid IN (?" + strings.Repeat(",?", len(keys)-1) + ")"
			_, err := tx.ExecContext(ctx, q, keys...)
			return err
		}
		if err := deleteRows(idx.table, remove); err != nil {
			return err
		}
		if len(replace) > 0 {
			const tuple = "(?,UNHEX(?))"
			q := "REPLACE INTO " + idx.table + " VALUES " + tuple + strings.Repeat(","+tuple, len(replace)/2-1)
			if _, err := tx.ExecContext(ctx, q, replace...); err != nil {
				return err
			}
		}
		if err := deleteRows(idx.pending, ids); err != nil {
			return err
		}
	}
}

// VectorIndexReady checks the native key and all change capture objects.
func (c *collection) VectorIndexReady(ctx context.Context, spec backends.VectorIndexSpec) (bool, error) {
	idx, err := c.vectorIndex(ctx, spec)
	if errors.Is(err, backends.ErrVectorIndexUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var ready bool
	err = idx.db.InTransaction(ctx, func(tx *fsql.Tx) error {
		var e error
		ready, e = idx.ready(ctx, tx, c.dbName)
		return e
	})
	return ready, err
}

func (idx *mariaVectorIndex) ready(ctx context.Context, tx *fsql.Tx, db string) (bool, error) {
	name := metadata.VectorTableName(idx.spec.Owner, idx.spec.ID)
	const check = `SELECT
  (SELECT COUNT(*) FROM information_schema.TRIGGERS
   WHERE TRIGGER_SCHEMA=? AND TRIGGER_NAME IN (?,?,?))=3 AND
  (SELECT COUNT(*) FROM information_schema.TABLES
   WHERE TABLE_SCHEMA=? AND TABLE_NAME IN (?,?) AND TABLE_COMMENT='FerretDB vector')=2 AND
  EXISTS(SELECT 1 FROM information_schema.STATISTICS
   WHERE TABLE_SCHEMA=? AND TABLE_NAME=? AND COLUMN_NAME='v' AND INDEX_TYPE='VECTOR')`
	var ready bool
	err := tx.QueryRowContext(ctx, check, db, name+"_I", name+"_U", name+"_D", db, name, name+"_q", db, name).Scan(&ready)
	return ready, err
}

// VectorCandidates retrieves nearest neighbors with the metric of the
// native index. Filtered searches inspect up to 1000 neighbors before ranking.
func (c *collection) VectorCandidates(ctx context.Context, spec backends.VectorIndexSpec, query []float64, count int, filter backends.VectorCandidateFilter, visit func(*types.Document) error) error {
	idx, err := c.vectorIndex(ctx, spec)
	if err != nil {
		return err
	}
	encoded := mariaVector(append([]float64(nil), query...), spec)
	if encoded == nil || count < 1 || count > 1000 {
		return fmt.Errorf("invalid MariaDB vector query")
	}
	limit := count
	if filter != nil {
		limit = 1000
	}
	q := idx.candidateSQL()
	return idx.db.InTransaction(ctx, func(tx *fsql.Tx) error {
		// A missing trigger leaves a plausible but stale nearest-neighbor
		// result. Fail before consuming the queue until a rebuild captures
		// every source row again. Exact searches bypass the native index.
		ready, err := idx.ready(ctx, tx, c.dbName)
		if err != nil {
			return err
		}
		if !ready {
			return fmt.Errorf("incomplete MariaDB vector index, rebuild with updateSearchIndex or use exact: true")
		}
		if err := idx.sync(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, q, hex.EncodeToString(encoded), limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			doc, err := sjson.Unmarshal(raw)
			if err != nil {
				return err
			}
			if filter != nil {
				ok, err := filter(doc)
				if err != nil {
					return err
				}
				if !ok {
					continue
				}
			}
			if err := visit(doc); err != nil {
				return err
			}
			count--
			if count == 0 {
				break
			}
		}
		return rows.Err()
	})
}

func (idx *mariaVectorIndex) candidateSQL() string {
	return fmt.Sprintf("SELECT s.%s FROM (SELECT rid,VEC_DISTANCE_%s(v,UNHEX(?)) AS dist FROM %s ORDER BY dist LIMIT ?) AS n JOIN %s AS s ON s.%s=n.rid ORDER BY n.dist", metadata.DefaultColumn, idx.spec.Metric, idx.table, idx.source, metadata.RecordIDColumn)
}
