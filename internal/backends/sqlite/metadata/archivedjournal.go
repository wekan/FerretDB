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
	"database/sql"
	"errors"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const retiredCollectionJournals = backends.ReservedPrefix + "retired_collection_journals"

func ensureRetiredJournals(ctx context.Context, tx *fsql.Tx) error {
	_, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+retiredCollectionJournals+
		" (ordinal INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, name TEXT NOT NULL, successor TEXT NOT NULL, final_seq INTEGER NOT NULL) STRICT")
	return err
}

func retireCollectionJournal(ctx context.Context, tx *fsql.Tx, dbName string, c *Collection, change *lifecycleEvent) (bool, error) {
	id := c.Settings.changeJournalID()
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
		backends.ReservedPrefix+"changes_"+id).Scan(&exists); err != nil || !exists {
		return false, err
	}
	if err := ensureRetiredJournals(ctx, tx); err != nil {
		return false, err
	}
	if err := appendLifecycleEvent(ctx, tx, id, dbName, change, false); err != nil {
		return false, err
	}
	if err := appendLifecycleEvent(ctx, tx, id, dbName, &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "invalidate"}}, false); err != nil {
		return false, err
	}
	next, err := reserveCollectionJournal(ctx, tx, c.Name)
	if err != nil {
		return false, err
	}
	return true, archiveJournal(ctx, tx, c.Name, id, next)
}

func archiveJournal(ctx context.Context, tx *fsql.Tx, name, id, next string) error {
	q := fmt.Sprintf("INSERT INTO %s (id, name, successor, final_seq) SELECT ?, ?, ?, MAX(seq) FROM %s",
		retiredCollectionJournals, journalTable(id))
	if _, err := tx.ExecContext(ctx, q, id, name, next); err != nil {
		return err
	}
	return pruneRetiredJournals(ctx, tx)
}

func pruneRetiredJournals(ctx context.Context, tx *fsql.Tx) error {
	q := fmt.Sprintf("DELETE FROM %[1]s WHERE ordinal IN (SELECT ordinal FROM %[1]s ORDER BY ordinal DESC LIMIT -1 OFFSET ?) RETURNING id", retiredCollectionJournals)
	rows, err := tx.QueryContext(ctx, q, backends.RetiredChangeJournalLimit)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, "DROP TABLE "+journalTable(id)); err != nil {
			return err
		}
	}
	return nil
}

// OpenArchivedJournal finds the retained watch history for this namespace.
func (r *Registry) OpenArchivedJournal(ctx context.Context, dbName, name, id string) (*ChangeJournal, string, error) {
	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return nil, "", nil
	}
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
		retiredCollectionJournals).Scan(&exists); err != nil || !exists {
		return nil, "", err
	}
	journal := &ChangeJournal{db: db, collectionName: name, CollectionID: id, databaseWide: name == backends.DatabaseChangeJournalNamespace}
	var next string
	q := fmt.Sprintf("SELECT final_seq, successor FROM %s WHERE name = ? AND id = ?", retiredCollectionJournals)
	err := db.QueryRowContext(ctx, q, name, id).Scan(&journal.Position, &next)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	return journal, next, err
}
