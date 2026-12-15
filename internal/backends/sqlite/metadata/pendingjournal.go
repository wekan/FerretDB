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

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const pendingCollectionJournals = backends.ReservedPrefix + "pending_collection_journals"

func reserveCollectionJournal(ctx context.Context, tx *fsql.Tx, name string) (string, error) {
	q := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (name TEXT PRIMARY KEY, id TEXT NOT NULL UNIQUE) STRICT", pendingCollectionJournals)
	if _, err := tx.ExecContext(ctx, q); err != nil {
		return "", err
	}
	var id string
	q = fmt.Sprintf("SELECT id FROM %s WHERE name = ?", pendingCollectionJournals)
	if err := tx.QueryRowContext(ctx, q, name).Scan(&id); !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	id = uuid.NewString()
	q = fmt.Sprintf("INSERT INTO %s (name, id) VALUES (?, ?)", pendingCollectionJournals)
	if _, err := tx.ExecContext(ctx, q, name, id); err != nil {
		return "", err
	}
	return id, createChangeJournal(ctx, tx, id, false)
}

func takeCollectionJournal(ctx context.Context, tx *fsql.Tx, name string) (string, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
		pendingCollectionJournals).Scan(&exists); err != nil || !exists {
		return "", err
	}

	var id string
	q := fmt.Sprintf("DELETE FROM %s WHERE name = ? RETURNING id", pendingCollectionJournals)
	err := tx.QueryRowContext(ctx, q, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
