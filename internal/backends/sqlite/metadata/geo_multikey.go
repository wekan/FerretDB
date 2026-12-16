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
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func geoHistoryName(table string, index IndexInfo) string {
	if len(index.Key) < 2 || index.Key[0].Sphere2D {
		return ""
	}
	for _, key := range index.Key[1:] {
		if key.Sphere2D {
			return fmt.Sprintf("_ferret_geo_%x", sha256.Sum256([]byte(table+"\x00"+index.Name)))
		}
	}
	return ""
}

// A single row records that the leading key has expanded an array. The
// triggers stop decoding documents once this happens, until index rebuild.
func createGeoHistory(ctx context.Context, tx *fsql.Tx, table string, index IndexInfo) error {
	name := geoHistoryName(table, index)
	if name == "" {
		return nil
	}
	fields := []string{LabelLiteral(index.Key[0].Field)}
	if index.Sphere2DIndexVersion != 1 {
		for _, key := range index.Key[1:] {
			if key.Sphere2D {
				fields = append(fields, LabelLiteral(key.Field))
			}
		}
	}
	col := journalIdentifier(DefaultColumn)
	source := journalIdentifier(table)
	check := func(value string) string {
		array := pool.GeoMultikeyFunction + "(json(" + value + "), " + strings.Join(fields, ", ") + ")"
		if len(index.PartialFilterExpression) == 0 {
			return array
		}
		// Only decode the full document for arrays with an indexed location.
		filter := pool.PartialIndexFilter + "(json(" + value + "), " + LabelLiteral(string(index.PartialFilterExpression)) + ")"
		return "CASE WHEN " + array + " THEN " + filter + " ELSE 0 END"
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE "+name+" (flag INTEGER PRIMARY KEY)"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO "+name+" SELECT 1 FROM "+source+" WHERE "+check(col)+" LIMIT 1"); err != nil {
		return err
	}
	for _, op := range []struct{ suffix, event string }{{"_insert", "INSERT"}, {"_update", "UPDATE OF " + col}} {
		q := fmt.Sprintf("CREATE TRIGGER %s AFTER %s ON %s WHEN NOT EXISTS (SELECT 1 FROM %s) BEGIN INSERT INTO %s SELECT 1 WHERE %s; END", name+op.suffix, op.event, source, name, name, check("NEW."+col))
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func dropGeoHistory(ctx context.Context, tx *fsql.Tx, table string, index IndexInfo) error {
	name := geoHistoryName(table, index)
	if name == "" {
		return nil
	}
	for _, q := range []string{"DROP TRIGGER IF EXISTS " + name + "_insert", "DROP TRIGGER IF EXISTS " + name + "_update", "DROP TABLE IF EXISTS " + name} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// LoadGeoHistory attaches durable planning state without changing the public index definition.
func (c *Collection) LoadGeoHistory(ctx context.Context, db *fsql.DB, indexes []backends.IndexInfo) error {
	for _, index := range c.Settings.Indexes {
		name := geoHistoryName(c.TableName, index)
		if name == "" {
			continue
		}
		for i := range indexes {
			if indexes[i].Name == index.Name {
				if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+name+")").Scan(&indexes[i].GeoPrefixMultikey); err != nil {
					return err
				}
				break
			}
		}
	}
	return nil
}
