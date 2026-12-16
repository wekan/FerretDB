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
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func numericIndexTriggerNames(table, index string) (string, string) {
	base := table + "_" + index + "__numeric_path"
	return journalIdentifier(base + "_insert"), journalIdentifier(base + "_update")
}

func ensureNumericIndexChecks(ctx context.Context, tx *fsql.Tx, table string, index IndexInfo, validateExisting bool) error {
	if len(index.PartialFilterExpression) != 0 || index.TimeSeriesTTL {
		return nil
	}
	var paths []string
	for _, key := range index.Key {
		if key.Hashed || key.Text || key.Plane2D || key.Sphere2D {
			return nil
		}
		_, suffix, _ := strings.Cut(key.Field, ".")
		for _, part := range strings.Split(suffix, ".") {
			if _, ok := backends.NumericIndexPosition(part); ok {
				paths = append(paths, "'"+strings.ReplaceAll(key.Field, "'", "''")+"'")
				break
			}
		}
	}
	if len(paths) == 0 {
		return nil
	}
	tableSQL := journalIdentifier(table)
	col := journalIdentifier(DefaultColumn)
	var body strings.Builder
	for _, path := range paths {
		if validateExisting {
			q := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s(json(%s), %s)", tableSQL, pool.ValidateNumericPathFunction, col, path)
			var n int64
			if err := tx.QueryRowContext(ctx, q).Scan(&n); err != nil {
				return pool.MapIndexKeyError(err)
			}
		}
		fmt.Fprintf(&body, "SELECT %s(json(NEW.%s), %s); ", pool.ValidateNumericPathFunction, col, path)
	}
	insert, update := numericIndexTriggerNames(table, index.Name)
	for _, trigger := range []struct{ name, event string }{{insert, "INSERT"}, {update, "UPDATE OF " + col}} {
		q := fmt.Sprintf("CREATE TRIGGER IF NOT EXISTS %s BEFORE %s ON %s BEGIN %sEND", trigger.name, trigger.event, tableSQL, body.String())
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
