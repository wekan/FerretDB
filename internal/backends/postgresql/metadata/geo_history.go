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
	"context"
	"crypto/sha256"
	"fmt"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/jackc/pgx/v5"
)

func geoHistoryTable(schema string, index IndexInfo) string {
	if len(index.Key) < 2 || index.Key[0].Sphere2D || !slices.ContainsFunc(index.Key[1:], func(k IndexKeyPair) bool { return k.Sphere2D }) {
		return ""
	}
	digest := sha256.Sum256([]byte(index.PgIndex))
	return pgx.Identifier{schema, fmt.Sprintf("%sgeo_%x", backends.ReservedPrefix, digest[:16])}.Sanitize()
}

// The index DDL lock serializes creation and startup upgrades. A table with
// no rows denotes a scalar prefix. Only an index rebuild clears the marker.
func ensureGeoHistory(ctx context.Context, tx pgx.Tx, schema, table string, indexes Indexes) error {
	for _, index := range indexes {
		side := geoHistoryTable(schema, index)
		if side == "" {
			continue
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", side).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		source := pgx.Identifier{schema, table}.Sanitize()
		if _, err := tx.Exec(ctx, "LOCK TABLE "+source+" IN SHARE MODE"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE "+side+" (flag boolean PRIMARY KEY)"); err != nil {
			return err
		}
		check, err := common.NewGeoExpressionIndex(index.BackendInfo())
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+DefaultColumn+" FROM "+source)
		if err != nil {
			return err
		}
		found, err := scanGeoHistory(rows, check)
		if err != nil {
			return err
		}
		if found {
			if _, err := tx.Exec(ctx, "INSERT INTO "+side+" VALUES (true)"); err != nil {
				return err
			}
		}
	}
	return nil
}

func scanGeoHistory(rows pgx.Rows, check common.GeoExpressionIndex) (bool, error) {
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return false, err
		}
		if found, err := check.Multikey(doc); err != nil || found {
			return found, err
		}
	}
	return false, rows.Err()
}

func dropGeoHistory(ctx context.Context, exec indexExecutor, schema string, indexes Indexes) error {
	for _, index := range indexes {
		if side := geoHistoryTable(schema, index); side != "" {
			if _, err := exec.Exec(ctx, "DROP TABLE IF EXISTS "+side); err != nil {
				return err
			}
		}
	}
	return nil
}

// LoadGeoHistory attaches the flags to the planner's sorted index list.
func (c *Collection) LoadGeoHistory(ctx context.Context, source interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, schema string, indexes []backends.IndexInfo) error {
	for _, index := range c.Indexes {
		side := geoHistoryTable(schema, index)
		if side == "" {
			continue
		}
		for i := range indexes {
			if indexes[i].Name == index.Name {
				if err := source.QueryRow(ctx, "SELECT EXISTS (SELECT FROM "+side+")").Scan(&indexes[i].GeoPrefixMultikey); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}

type geoWrite struct {
	table string
	check common.GeoExpressionIndex
}

// WriteIndexes holds the index work for a single transaction.
type WriteIndexes struct {
	Validation backends.ValidationOptions
	sparse     Indexes
	previous   map[string][]string
	geo        []geoWrite
}

// Record runs after an insert or update actually wrote the document.
func (w *WriteIndexes) Record(ctx context.Context, tx pgx.Tx, schema string, doc *types.Document) error {
	if w == nil {
		return nil
	}
	if err := writeUniqueKeys(ctx, tx, schema, w.sparse, doc, w.previous, false); err != nil {
		return err
	}
	for i := len(w.geo) - 1; i >= 0; i-- {
		entry := w.geo[i]
		found, err := entry.check.Multikey(doc)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		if _, err := tx.Exec(ctx, "INSERT INTO "+entry.table+" VALUES (true) ON CONFLICT DO NOTHING"); err != nil {
			return err
		}
		w.geo = slices.Delete(w.geo, i, i+1)
	}
	return nil
}
