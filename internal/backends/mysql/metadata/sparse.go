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
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

// A dotted key can traverse arrays. Test only its root in SQL and let
// BSON traversal decide exact membership, including explicit nulls.
func createSparseIndex(ctx context.Context, db *fsql.DB, schema, table string, index *IndexInfo) error {
	var paths []string
	for _, key := range index.Key {
		root, _, _ := strings.Cut(key.Field, ".")
		// Unusual JSON path escaping differs between MySQL and MariaDB.
		// Keep the BSON-only path for names outside the portable subset.
		if root == "" || strings.IndexFunc(root, func(r rune) bool { return r < 32 || r > 126 || r == '"' || r == '\\' || r == '\'' }) >= 0 {
			return nil
		}
		paths = append(paths, QuoteString(IndexJSONPath(root)))
	}
	digest := sha256.Sum256([]byte(index.Index))
	index.SparseColumn = fmt.Sprintf("_ferretdb_sparse_%x", digest[:16])
	col := QuoteIdent(index.SparseColumn)
	q := fmt.Sprintf("ALTER TABLE %s.%s ADD COLUMN %s TINYINT GENERATED ALWAYS AS (JSON_CONTAINS_PATH(%s, 'one', %s)) VIRTUAL, ADD INDEX %s (%s)", QuoteIdent(schema), QuoteIdent(table), col, DefaultColumn, strings.Join(paths, ", "), QuoteIdent(index.Index), col)
	_, err := db.ExecContext(ctx, q)
	return err
}

func dropSparseIndex(ctx context.Context, db *fsql.DB, schema, table string, index IndexInfo) error {
	if index.SparseColumn == "" {
		return nil
	}
	q := fmt.Sprintf("ALTER TABLE %s.%s DROP INDEX %s, DROP COLUMN %s", QuoteIdent(schema), QuoteIdent(table), QuoteIdent(index.Index), QuoteIdent(index.SparseColumn))
	_, err := db.ExecContext(ctx, q)
	return err
}
