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

package sqlite

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const sessionCatalogTable = "_ferretdb_session_catalog"

// SessionCatalog returns the SQLite-backed session catalog.
func (b *backend) SessionCatalog() backends.SessionCatalog { return b }

// RefreshSessions replaces older versions of the reported records and reaps
// expired entries in the same write transaction.
func (b *backend) RefreshSessions(ctx context.Context, records []backends.SessionRecord, cutoff time.Time) error {
	db := b.r.DatabaseGetExisting(ctx, "config")
	if db == nil {
		if len(records) == 0 {
			return nil
		}
		var err error
		if db, err = b.r.DatabaseGetOrCreate(ctx, "config"); err != nil {
			return err
		}
	}
	return db.InTransaction(ctx, func(tx *fsql.Tx) error {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+sessionCatalogTable+` (
			uid BLOB NOT NULL, id BLOB NOT NULL, last_use INTEGER NOT NULL,
			ended INTEGER NOT NULL, PRIMARY KEY (uid, id)
		) STRICT`); err != nil {
			return err
		}
		for _, record := range records {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+sessionCatalogTable+` (uid, id, last_use, ended)
				VALUES (?, ?, ?, ?) ON CONFLICT(uid, id) DO UPDATE SET last_use = excluded.last_use, ended = excluded.ended
				WHERE excluded.last_use > last_use OR (excluded.last_use = last_use AND excluded.ended > ended)`,
				record.User[:], record.ID[:], record.LastUse.UnixNano(), record.Ended); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM "+sessionCatalogTable+" WHERE last_use < ?", cutoff.UnixNano())
		return err
	})
}

// ListSessions returns live refreshed records, optionally limited to user IDs.
func (b *backend) ListSessions(ctx context.Context, users [][32]byte, cutoff time.Time) ([]backends.SessionRecord, error) {
	db := b.r.DatabaseGetExisting(ctx, "config")
	if db == nil {
		return nil, nil
	}
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')",
		sessionCatalogTable).Scan(&exists); err != nil || !exists {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, "SELECT uid, id, last_use FROM "+sessionCatalogTable+" WHERE ended = 0 AND last_use >= ?",
		cutoff.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	selected := make(map[[32]byte]bool, len(users))
	for _, user := range users {
		selected[user] = true
	}
	var records []backends.SessionRecord
	for rows.Next() {
		var uid, id []byte
		var lastUse int64
		if err := rows.Scan(&uid, &id, &lastUse); err != nil {
			return nil, err
		}
		if len(uid) != 32 || len(id) != len(uuid.UUID{}) {
			continue
		}
		user := [32]byte(uid)
		if len(users) == 0 || selected[user] {
			records = append(records, backends.SessionRecord{ID: uuid.UUID(id), User: user, LastUse: time.Unix(0, lastUse)})
		}
	}
	return records, rows.Err()
}
