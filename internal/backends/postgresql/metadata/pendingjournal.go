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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
)

const pendingCollectionJournals = backends.ReservedPrefix + "pending_collection_journals"

// reserve creates or reopens a collection journal while holding the database DDL lock.
func (j *changeJournal) reserve(ctx context.Context, tx pgx.Tx) error {
	pending := pgx.Identifier{j.dbName, pendingCollectionJournals}.Sanitize()
	if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+pending+" (name text PRIMARY KEY, id text NOT NULL UNIQUE)"); err != nil {
		return err
	}
	err := tx.QueryRow(ctx, "SELECT id FROM "+pending+" WHERE name = $1", j.name).Scan(&j.id)
	if err == nil {
		j.table = changeJournalName(j.dbName, j.id)
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	j.id = uuid.NewString()
	j.table = changeJournalName(j.dbName, j.id)
	if _, err := tx.Exec(ctx, "INSERT INTO "+pending+" (name, id) VALUES ($1, $2)", j.name, j.id); err != nil {
		return err
	}
	return j.create(ctx, tx)
}

func takeCollectionJournal(ctx context.Context, tx pgx.Tx, dbName, collection string) (string, error) {
	pending := pgx.Identifier{dbName, pendingCollectionJournals}.Sanitize()
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", pending).Scan(&exists); err != nil || !exists {
		return "", err
	}
	var id string
	err := tx.QueryRow(ctx, "DELETE FROM "+pending+" WHERE name = $1 RETURNING id", collection).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}
