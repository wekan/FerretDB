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
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const shortIDColumn = backends.ReservedPrefix + "short_id"

// Keep full IDs available for equality, update, delete and range predicates.
// Only the physical access path uses a prefix. A separate unique index
// enforces ordinary IDs without serializing their inserts.
func installIDIndex(ctx context.Context, db *fsql.DB, schema string, c *Collection, name string, upgrade bool) error {
	col := QuoteIdent(SafeColumnName("_id"))
	key := QuoteIdent(name)
	alter := "ADD COLUMN "
	if upgrade {
		rebuild, err := legacyIDIndexes(ctx, db, schema, c, name)
		if err != nil {
			return err
		}
		alter = rebuild + "DROP INDEX " + key + ", MODIFY COLUMN "
	}
	q := "ALTER TABLE " + QuoteIdent(schema) + "." + QuoteIdent(c.TableName) + " " + alter +
		col + " LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin GENERATED ALWAYS AS (" + IDColumn + ") VIRTUAL, " +
		"ADD COLUMN " + shortIDColumn + " VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin GENERATED ALWAYS AS (IF(CHAR_LENGTH(" + IDColumn + ")<=255," + IDColumn + ",NULL)) VIRTUAL, " +
		"ADD UNIQUE INDEX " + shortIDColumn + " (" + shortIDColumn + "), ADD INDEX " + key + " (" + col + "(255))"
	_, err := db.ExecContext(ctx, q)
	return err
}

// legacyIDIndexes rebuilds unprefixed secondary B-trees in the same ALTER
// that widens _id. Preserve physical names, directions and other prefixes.
// Even a unique compound key containing _id is already unique by full ID.
// Enforcing uniqueness on its prefix would reject distinct long IDs.
func legacyIDIndexes(ctx context.Context, db *fsql.DB, schema string, c *Collection, primary string) (string, error) {
	id := SafeColumnName("_id")
	rows, err := db.QueryContext(ctx, `SELECT s.index_name, s.column_name, COALESCE(s.sub_part,0), s.collation
		FROM information_schema.statistics s
		WHERE s.table_schema=? AND s.table_name=? AND s.index_name<>? AND s.index_type='BTREE'
		AND EXISTS (SELECT 1 FROM information_schema.statistics i
			WHERE i.table_schema=s.table_schema AND i.table_name=s.table_name AND i.index_name=s.index_name
			AND i.column_name=? AND i.sub_part IS NULL)
		ORDER BY s.index_name, s.seq_in_index`, schema, c.TableName, primary, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	known := make(map[string]bool, len(c.Indexes))
	for _, idx := range c.Indexes {
		known[idx.Index] = true
	}
	var ddl strings.Builder
	var current string
	var parts []string
	flush := func() {
		if len(parts) == 0 {
			return
		}
		key := QuoteIdent(current)
		fmt.Fprintf(&ddl, "DROP INDEX %s, ADD INDEX %s (%s), ", key, key, strings.Join(parts, ", "))
		parts = parts[:0]
	}
	for rows.Next() {
		var name, col, order string
		var prefix int
		if err := rows.Scan(&name, &col, &prefix, &order); err != nil {
			return "", err
		}
		if !known[name] {
			return "", fmt.Errorf("cannot upgrade _id with unmanaged index %q", name)
		}
		if name != current {
			flush()
			current = name
		}
		if col == id {
			prefix = 255
		}
		part := QuoteIdent(col)
		if prefix > 0 {
			part += fmt.Sprintf("(%d)", prefix)
		}
		if order == "D" {
			part += " DESC"
		}
		parts = append(parts, part)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	flush()
	return ddl.String(), nil
}

// LargeIDs returns the serialized IDs that may not fit the short index.
// JSON escaping and server-specific whitespace can expand structured IDs.
func LargeIDs(docs []*types.Document) ([]string, error) {
	var ids []string
	for _, doc := range docs {
		id, err := doc.Get("_id")
		if err != nil {
			return nil, err
		}
		switch v := id.(type) {
		case types.ObjectID, int32, int64, float64:
			continue
		case string:
			// A JSON escape takes at most six bytes plus the two enclosing quotes.
			if len(v) <= (255-2)/6 {
				continue
			}
		}
		raw, err := sjson.MarshalSingleValue(id)
		if err != nil {
			return nil, err
		}
		// Both engines may add whitespace when formatting an object.
		// Each additional separator can add at most one byte.
		if _, structured := id.(*types.Document); len(raw) > 255 || structured && len(raw) > 127 {
			ids = append(ids, string(raw))
		}
	}
	return ids, nil
}

// EnsureLargeIDs upgrades legacy VARCHAR tables before taking transaction
// locks. ALTER TABLE commits implicitly and must never run in a client transaction.
func EnsureLargeIDs(ctx context.Context, db *fsql.DB, schema string, c *Collection) error {
	ready := func() (bool, error) {
		var exists bool
		err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=? AND table_name=? AND column_name=?)", schema, c.TableName, shortIDColumn).Scan(&exists)
		return exists, err
	}
	if ok, err := ready(); err != nil || ok {
		return err
	}
	if fsql.HasTransaction(ctx) {
		return fmt.Errorf("upgrade legacy _id index outside a transaction before inserting large IDs")
	}
	for _, idx := range c.Indexes {
		if idx.Name == backends.DefaultIndexName {
			err := installIDIndex(ctx, db, schema, c, idx.Index, true)
			if err != nil {
				if ok, _ := ready(); ok {
					return nil
				}
			}
			return err
		}
	}
	return fmt.Errorf("missing _id index for %s", c.Name)
}

// CheckLargeIDs runs under the exclusive catalog lock. Prefix matches
// are candidates only. Compare the entire original ID, including its type.
func CheckLargeIDs(ctx context.Context, tx *fsql.Tx, schema, table string, ids []string) error {
	seen := make(map[string]bool, len(ids))
	duplicate := func() error {
		return backends.NewError(backends.ErrorCodeInsertDuplicateID, fmt.Errorf("E11000 duplicate key error for index _id_"))
	}
	for _, id := range ids {
		if seen[id] {
			return duplicate()
		}
		seen[id] = true
		var exists bool
		col := QuoteIdent(SafeColumnName("_id"))
		q := "SELECT EXISTS(SELECT 1 FROM " + QuoteIdent(schema) + "." + QuoteIdent(table) + " WHERE " + col + " = CAST(JSON_EXTRACT(?, '$') AS CHAR CHARACTER SET utf8mb4) LOCK IN SHARE MODE)"
		if err := tx.QueryRowContext(ctx, q, id).Scan(&exists); err != nil {
			return err
		}
		if exists {
			return duplicate()
		}
	}
	return nil
}
