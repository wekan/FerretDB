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
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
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
			return b.expireCommits(ctx, cutoff)
		}
		var err error
		if db, err = b.r.DatabaseGetOrCreate(ctx, "config"); err != nil {
			return err
		}
	}
	if err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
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
	}); err != nil {
		return err
	}
	return b.expireCommits(ctx, cutoff)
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

const commitTable = metadata.CommitTable

// LastCommit searches active and retired database files because commitTransaction
// is sent to admin and carries no application database name.
func (b *backend) LastCommit(ctx context.Context, key backends.CommitIdentity) (int64, bool, bool, error) {
	return lastCommit(ctx, b.r, key)
}

func lastCommit(ctx context.Context, r *metadata.Registry, key backends.CommitIdentity) (int64, bool, bool, error) {
	if r.InMemory() {
		return 0, false, false, nil
	}
	var last int64
	var found, durable bool
	err := visitCommitTables(ctx, r, func(db *fsql.DB) error {
		var n int64
		var d bool
		err := db.QueryRowContext(ctx, "SELECT number,durable FROM "+commitTable+" WHERE uid=? AND id=?", key.User[:], key.ID[:]).Scan(&n, &d)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !found || n > last {
			last, durable, found = n, d, true
		}
		return nil
	})
	return last, durable, found, err
}

func visitCommitTables(ctx context.Context, r *metadata.Registry, visit func(*fsql.DB) error) error {
	dbs, err := r.CommitDatabases(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Avoid publishing a commit against a partial view of history.
		// Keep database names and filesystem errors out of client replies.
		return errors.Join(backends.ErrCommitRejected, err)
	}
	for _, db := range dbs {
		var exists bool
		if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name=? AND type='table')", commitTable).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := visit(db); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Refreshing the config catalog and reaping application files are separate
// transactions. Recheck the timestamp when deleting a candidate so a newer
// commit cannot be removed by a concurrent refresh.
func (b *backend) expireCommits(ctx context.Context, cutoff time.Time) error {
	if b.r.InMemory() {
		return nil
	}
	records, err := b.ListSessions(ctx, nil, cutoff)
	if err != nil {
		return err
	}
	type identity struct {
		user [32]byte
		id   uuid.UUID
	}
	live := make(map[identity]bool, len(records))
	for _, r := range records {
		live[identity{r.User, r.ID}] = true
	}
	return visitCommitTables(ctx, b.r, func(db *fsql.DB) error {
		rows, err := db.QueryContext(ctx, "SELECT uid,id FROM "+commitTable+" WHERE recorded < ?", cutoff.UnixNano())
		if err != nil {
			return err
		}
		defer rows.Close()
		var expired []identity
		for rows.Next() {
			var uid, id []byte
			if err := rows.Scan(&uid, &id); err != nil {
				return err
			}
			if len(uid) != 32 || len(id) != 16 {
				continue
			}
			key := identity{[32]byte(uid), uuid.UUID(id)}
			if !live[key] {
				expired = append(expired, key)
			}
		}
		if err := rows.Err(); err != nil || len(expired) == 0 {
			return err
		}
		return db.InTransaction(ctx, func(tx *fsql.Tx) error {
			for _, key := range expired {
				if _, err := tx.ExecContext(ctx, "DELETE FROM "+commitTable+" WHERE uid=? AND id=? AND recorded < ?", key.user[:], key.id[:], cutoff.UnixNano()); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func checkCommitNumber(ctx context.Context, r *metadata.Registry, key backends.CommitIdentity) error {
	last, _, found, err := lastCommit(ctx, r, key)
	if err != nil {
		return err
	}
	if found && key.Number == last {
		return backends.ErrAlreadyCommitted
	}
	if found && key.Number < last {
		return backends.ErrOlderTransaction
	}
	return nil
}

// recordCommit runs before COMMIT on the same connection as the writes.
// A read-only transaction must never upgrade its snapshot to a writer.
func (tx *sqliteTransaction) recordCommit() error {
	ctx := tx.lifetime
	var changes int64
	if err := tx.QueryRowContext(ctx, "SELECT total_changes()").Scan(&changes); err != nil {
		return err
	}
	if changes == tx.initialChanges {
		return nil
	}
	// A second server may have committed in another database file
	// since BeginTransaction. Keep the lock until the driver finishes.
	unlock, err := tx.registry.LockCommit(ctx)
	if err != nil {
		return err
	}
	tx.unlock = unlock
	// Reuse the writer for its own file, including EXCLUSIVE transactions.
	// Other files still use independent connections and see fresh commits.
	if err := checkCommitNumber(tx.Tx.Context(ctx), tx.registry, tx.key); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+commitTable+` (
 uid BLOB NOT NULL,id BLOB NOT NULL,number INTEGER NOT NULL,durable INTEGER NOT NULL,
 recorded INTEGER NOT NULL,PRIMARY KEY(uid,id)) STRICT`); err != nil {
		return err
	}
	key := tx.key
	res, err := tx.ExecContext(ctx, `INSERT INTO `+commitTable+` (uid,id,number,durable,recorded)
 VALUES(?,?,?,?,?) ON CONFLICT(uid,id) DO UPDATE SET number=excluded.number,
 durable=excluded.durable,recorded=excluded.recorded WHERE excluded.number>number`,
		key.User[:], key.ID[:], key.Number, tx.durable, time.Now().UnixNano())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return backends.ErrOlderTransaction
	}
	return nil
}
