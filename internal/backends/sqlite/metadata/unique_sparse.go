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

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func uniqueSparseName(table, index string) string {
	return fmt.Sprintf("_ferret_sparse_%x", sha256.Sum256([]byte(table+"\x00"+index)))
}

// createUniqueSparseKeys enforces uniqueness across documents. The partial
// expression index handles scans, while this table stores individual BSON keys.
func createUniqueSparseKeys(ctx context.Context, tx *fsql.Tx, table string, index IndexInfo) error {
	name := uniqueSparseName(table, index.Name)
	side := journalIdentifier(name)
	tableSQL := journalIdentifier(table)
	col := journalIdentifier(DefaultColumn)
	id := func(row string) string { return row + "." + col + "->" + LabelLiteral("_id") }
	insert := "INSERT INTO " + side + " (key, id) SELECT DISTINCT value COLLATE " + indexbounds.KeyCollation
	keys := func(row string) string {
		return "json_each(" + indexKeyExpression(pool.SparseKeysFunction, row+"."+col, index.Key, nil) + ")"
	}
	put := insert + ", " + id("NEW") + " FROM " + keys("NEW")
	remove := "DELETE FROM " + side + " WHERE id = " + id("OLD")
	// Delete old entries before adding updated keys. A constraint failure
	// rolls back both the document change and the trigger side effects.
	triggers := []struct{ suffix, event, body string }{
		{"_insert", "AFTER INSERT", put},
		{"_update_old", "BEFORE UPDATE OF " + col, remove},
		{"_update_new", "AFTER UPDATE OF " + col, put},
		{"_delete", "AFTER DELETE", remove},
	}
	statements := []string{
		"CREATE TABLE " + side + " (key TEXT COLLATE " + indexbounds.KeyCollation + " NOT NULL UNIQUE, id TEXT NOT NULL, PRIMARY KEY (id, key)) WITHOUT ROWID",
		insert + ", " + id("doc") + " FROM " + tableSQL + " AS doc, " + keys("doc"),
	}
	for _, trigger := range triggers {
		statements = append(statements, "CREATE TRIGGER "+journalIdentifier(name+trigger.suffix)+" "+
			trigger.event+" ON "+tableSQL+" BEGIN "+trigger.body+"; END")
	}
	for _, q := range statements {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			if pool.IsUniqueConstraint(err) {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert,
					fmt.Sprintf("E11000 duplicate key error while building index %q", index.Name))
			}
			return pool.MapIndexKeyError(err)
		}
	}
	return nil
}

func dropUniqueSparseKeys(ctx context.Context, tx *fsql.Tx, table string, indexes []IndexInfo) error {
	for _, index := range indexes {
		if !index.PrepareUnique && !index.ConvertedUnique && !(index.Sparse && index.Unique) {
			continue
		}
		name := uniqueSparseName(table, index.Name)
		for _, suffix := range []string{"_insert", "_update_old", "_update_new", "_delete"} {
			if _, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+journalIdentifier(name+suffix)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+journalIdentifier(name)); err != nil {
			return err
		}
	}
	return nil
}
