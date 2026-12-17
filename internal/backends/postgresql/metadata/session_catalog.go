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
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata/pool"
)

// Dots are forbidden in MongoDB database names, so these tables cannot be
// opened or dropped as ordinary MongoDB collections.
const sessionCatalogSchema = `"ferretdb.sessions"`
const sessionCatalogTable = sessionCatalogSchema + ".records"

// RefreshSessions updates the private catalog under the configured backend
// role. The transaction lock serializes refreshes across server processes.
func (r *Registry) RefreshSessions(ctx context.Context, records []backends.SessionRecord, cutoff time.Time) error {
	p, err := r.p.Get("", "")
	if err != nil {
		return err
	}
	if len(records) == 0 {
		var exists bool
		if err := p.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL OR to_regclass($2) IS NOT NULL", sessionCatalogTable, commitTable).Scan(&exists); err != nil || !exists {
			return err
		}
	}
	return pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", sessionCatalogTable); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+sessionCatalogSchema); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+sessionCatalogTable+` (
			uid bytea NOT NULL, id uuid NOT NULL, last_use bigint NOT NULL, ended boolean NOT NULL,
			PRIMARY KEY (uid, id)
		)`); err != nil {
			return err
		}
		for _, record := range records {
			if _, err := tx.Exec(ctx, `INSERT INTO `+sessionCatalogTable+` AS existing (uid, id, last_use, ended)
				VALUES ($1, $2, $3, $4) ON CONFLICT(uid, id) DO UPDATE SET last_use = EXCLUDED.last_use, ended = EXCLUDED.ended
				WHERE (EXCLUDED.last_use, EXCLUDED.ended) > (existing.last_use, existing.ended)`,
				record.User[:], record.ID, record.LastUse.UnixNano(), record.Ended); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM "+sessionCatalogTable+" WHERE last_use < $1", cutoff.UnixNano()); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", commitTable).Scan(&exists); err != nil || !exists {
			return err
		}
		// Retain the latest marker for active sessions. Skip rows held by
		// transactions so catalog housekeeping cannot stall a commit.
		_, err := tx.Exec(ctx, `DELETE FROM `+commitTable+` WHERE (uid,id) IN (
 SELECT c.uid,c.id FROM `+commitTable+` c WHERE c.recorded < $1
 AND NOT EXISTS (SELECT 1 FROM `+sessionCatalogTable+` s WHERE s.id=c.id AND s.uid=c.uid AND NOT s.ended)
 FOR UPDATE SKIP LOCKED)`, cutoff)
		return err
	})
}

// ListSessions returns live refreshed records, optionally limited to user IDs.
func (r *Registry) ListSessions(ctx context.Context, users [][32]byte, cutoff time.Time) ([]backends.SessionRecord, error) {
	p, err := r.p.Get("", "")
	if err != nil {
		return nil, err
	}
	var exists bool
	if err := p.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", sessionCatalogTable).Scan(&exists); err != nil || !exists {
		return nil, err
	}
	query := "SELECT uid, id, last_use FROM " + sessionCatalogTable + " WHERE NOT ended AND last_use >= $1"
	args := []any{cutoff.UnixNano()}
	if len(users) != 0 {
		selected := make([][]byte, len(users))
		for i := range users {
			selected[i] = users[i][:]
		}
		query += " AND uid = ANY($2)"
		args = append(args, selected)
	}
	rows, err := p.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []backends.SessionRecord
	for rows.Next() {
		var uid []byte
		var id uuid.UUID
		var lastUse int64
		if err := rows.Scan(&uid, &id, &lastUse); err != nil {
			return nil, err
		}
		if len(uid) == 32 {
			records = append(records, backends.SessionRecord{ID: id, User: [32]byte(uid), LastUse: time.Unix(0, lastUse)})
		}
	}
	return records, rows.Err()
}

const commitTable = sessionCatalogSchema + ".commits"

// EnsureCommitTable runs before the repeatable-read snapshot. Share the
// session catalog initialization lock to serialize concurrent schema creation.
func EnsureCommitTable(ctx context.Context, p *pgxpool.Pool) error {
	var exists bool
	if err := p.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", commitTable).Scan(&exists); err != nil || exists {
		return err
	}
	return pool.InTransaction(ctx, p, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtext($1))", sessionCatalogTable); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+sessionCatalogSchema); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS `+commitTable+` (
 uid bytea NOT NULL, id uuid NOT NULL, number bigint NOT NULL, durable boolean NOT NULL,
 recorded timestamptz NOT NULL DEFAULT clock_timestamp(), PRIMARY KEY(uid,id))`)
		return err
	})
}

// ReserveCommit writes the marker inside the transaction. Only COMMIT
// makes it visible. The unique key also serializes competing processes.
func ReserveCommit(ctx context.Context, tx pgx.Tx, key backends.CommitIdentity) error {
	tag, err := tx.Exec(ctx, `INSERT INTO `+commitTable+` AS old (uid,id,number,durable)
 VALUES ($1,$2,$3,false) ON CONFLICT(uid,id) DO UPDATE SET
 number=EXCLUDED.number,durable=false,recorded=clock_timestamp()
 WHERE old.number < EXCLUDED.number`, key.User[:], key.ID, key.Number)
	if err != nil || tag.RowsAffected() != 0 {
		return err
	}
	var number int64
	if err = tx.QueryRow(ctx, "SELECT number FROM "+commitTable+" WHERE uid=$1 AND id=$2", key.User[:], key.ID).Scan(&number); err != nil {
		return err
	}
	if number == key.Number {
		return backends.ErrAlreadyCommitted
	}
	return backends.ErrOlderTransaction
}

// MarkDurable records the successful durability upgrade before committing.
func MarkDurable(ctx context.Context, tx pgx.Tx, key backends.CommitIdentity) error {
	_, err := tx.Exec(ctx, "UPDATE "+commitTable+" SET durable=true WHERE uid=$1 AND id=$2 AND number=$3", key.User[:], key.ID, key.Number)
	return err
}

// LastCommit checks committed rows only, including after server restart.
func (r *Registry) LastCommit(ctx context.Context, key backends.CommitIdentity) (int64, bool, bool, error) {
	p, err := r.getPool(ctx)
	if err != nil || !r.NativePostgreSQL() {
		return 0, false, false, err
	}
	var exists bool
	if err = p.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", commitTable).Scan(&exists); err != nil || !exists {
		return 0, false, false, err
	}
	var number int64
	var durable bool
	err = p.QueryRow(ctx, "SELECT number,durable FROM "+commitTable+" WHERE uid=$1 AND id=$2", key.User[:], key.ID).Scan(&number, &durable)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, false, nil
	}
	return number, durable, err == nil, err
}
