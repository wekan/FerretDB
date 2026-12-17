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
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
)

const retiredCollectionJournals = backends.ReservedPrefix + "retired_collection_journals"

func ensureRetiredJournals(ctx context.Context, tx pgx.Tx, dbName string) error {
	retired := pgx.Identifier{dbName, retiredCollectionJournals}.Sanitize()
	_, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+retired+
		" (ordinal bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, id text NOT NULL UNIQUE, name text NOT NULL, successor text NOT NULL, final_seq bigint NOT NULL)")
	return err
}

func retireCollectionJournal(ctx context.Context, tx pgx.Tx, dbName string, c *Collection, change *lifecycleEvent) (bool, error) {
	id := c.changeJournalID()
	table := changeJournalName(dbName, id)
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil || !exists {
		return false, err
	}
	if err := ensureRetiredJournals(ctx, tx, dbName); err != nil {
		return false, err
	}
	if err := appendLifecycleEvent(ctx, tx, id, dbName, change, false); err != nil {
		return false, err
	}
	if err := appendLifecycleEvent(ctx, tx, id, dbName, &lifecycleEvent{CollectionChange: backends.CollectionChange{Operation: "invalidate"}}, false); err != nil {
		return false, err
	}
	next := &changeJournal{dbName: dbName, name: c.Name}
	if err := next.reserve(ctx, tx); err != nil {
		return false, err
	}
	return true, archiveJournal(ctx, tx, dbName, c.Name, id, next.id)
}

func archiveJournal(ctx context.Context, tx pgx.Tx, dbName, name, id, next string) error {
	retired := pgx.Identifier{dbName, retiredCollectionJournals}.Sanitize()
	table := changeJournalName(dbName, id)
	q := "INSERT INTO " + retired + " (id, name, successor, final_seq) SELECT $1, $2, $3, total FROM " + table + " WHERE seq = 0"
	if _, err := tx.Exec(ctx, q, id, name, next); err != nil {
		return err
	}
	return pruneRetiredJournals(ctx, tx, dbName, retired)
}

func pruneRetiredJournals(ctx context.Context, tx pgx.Tx, dbName, retired string) error {
	q := "DELETE FROM " + retired + " WHERE ordinal IN (SELECT ordinal FROM " + retired + " ORDER BY ordinal DESC OFFSET $1) RETURNING id"
	rows, err := tx.Query(ctx, q, backends.RetiredChangeJournalLimit)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := tx.Exec(ctx, "DROP TABLE "+changeJournalName(dbName, id)); err != nil {
			return err
		}
	}
	return nil
}

// OpenArchivedJournal finds the retained watch history for this namespace.
func (r *Registry) OpenArchivedJournal(ctx context.Context, dbName, name, id string) (backends.ChangeJournal, string, error) {
	p, err := r.getPool(ctx)
	if err != nil {
		return nil, "", err
	}
	retired := pgx.Identifier{dbName, retiredCollectionJournals}.Sanitize()
	var exists bool
	if err := p.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", retired).Scan(&exists); err != nil || !exists {
		return nil, "", err
	}

	journal := &changeJournal{pool: p, dbName: dbName, name: name, id: id, table: changeJournalName(dbName, id), databaseWide: name == backends.DatabaseChangeJournalNamespace}
	var next string
	err = p.QueryRow(ctx, "SELECT final_seq, successor FROM "+retired+" WHERE name = $1 AND id = $2", name, id).
		Scan(&journal.position, &next)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", nil
	}
	return journal, next, err
}
