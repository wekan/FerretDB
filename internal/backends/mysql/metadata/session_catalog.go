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
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const sessionCatalogTable = backends.ReservedPrefix + "session_catalog"

// The dollar sign is valid in a quoted SQL schema name and forbidden in
// MongoDB database names.
const defaultSessionCatalogSchema = "_ferretdb$sessions"

func (r *Registry) sessionCatalogLocation(ctx context.Context) (*fsql.DB, string, string, error) {
	p, err := r.p.Get("", "")
	if err != nil {
		return nil, "", "", err
	}
	var configured sql.NullString
	if err := p.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&configured); err != nil {
		return nil, "", "", err
	}
	schema := configured.String
	if schema == "" {
		schema = defaultSessionCatalogSchema
	}
	qualified := "`" + strings.ReplaceAll(schema, "`", "``") + "`." + sessionCatalogTable
	return p, schema, qualified, nil
}

func sessionCatalogExists(ctx context.Context, p *fsql.DB, schema string) (bool, error) {
	var exists bool
	err := p.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM information_schema.tables WHERE table_schema = ? AND table_name = ?
	)`, schema, sessionCatalogTable).Scan(&exists)
	return exists, err
}

// RefreshSessions updates the private catalog under the configured backend
// role. Its upsert keeps a later end marker when an older refresh arrives.
func (r *Registry) RefreshSessions(ctx context.Context, records []backends.SessionRecord, cutoff time.Time) error {
	p, schema, table, err := r.sessionCatalogLocation(ctx)
	if err != nil {
		return err
	}
	exists, err := sessionCatalogExists(ctx, p, schema)
	if err != nil {
		return err
	}
	if !exists {
		if len(records) == 0 {
			return nil
		}
		if schema == defaultSessionCatalogSchema {
			if _, err := p.ExecContext(ctx, "CREATE DATABASE IF NOT EXISTS `"+defaultSessionCatalogSchema+"`"); err != nil {
				return err
			}
		}
		if _, err := p.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+table+` (
			uid BINARY(32) NOT NULL, id BINARY(16) NOT NULL, last_use BIGINT NOT NULL,
			ended BOOLEAN NOT NULL, PRIMARY KEY (uid, id), INDEX session_expiry (last_use)
		) ENGINE=InnoDB`); err != nil {
			return err
		}
	}
	return p.InTransaction(ctx, func(tx *fsql.Tx) error {
		// MySQL evaluates the assignments in order. Decide ended using the
		// previous timestamp before advancing last_use.
		for _, record := range records {
			if _, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (uid, id, last_use, ended)
				VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE
				ended = CASE WHEN VALUES(last_use) > last_use THEN VALUES(ended)
					WHEN VALUES(last_use) = last_use THEN GREATEST(ended, VALUES(ended)) ELSE ended END,
				last_use = GREATEST(last_use, VALUES(last_use))`,
				record.User[:], record.ID[:], record.LastUse.UnixNano(), record.Ended); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE last_use < ?", cutoff.UnixNano())
		return err
	})
}

// ListSessions returns live refreshed records, optionally limited to user IDs.
func (r *Registry) ListSessions(ctx context.Context, users [][32]byte, cutoff time.Time) ([]backends.SessionRecord, error) {
	p, schema, table, err := r.sessionCatalogLocation(ctx)
	if err != nil {
		return nil, err
	}
	exists, err := sessionCatalogExists(ctx, p, schema)
	if err != nil || !exists {
		return nil, err
	}
	query := "SELECT uid, id, last_use FROM " + table + " WHERE ended = 0 AND last_use >= ?"
	args := []any{cutoff.UnixNano()}
	if len(users) != 0 {
		query += " AND uid IN (?" + strings.Repeat(", ?", len(users)-1) + ")"
		for i := range users {
			args = append(args, users[i][:])
		}
	}
	rows, err := p.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []backends.SessionRecord
	for rows.Next() {
		var uid, id []byte
		var lastUse int64
		if err := rows.Scan(&uid, &id, &lastUse); err != nil {
			return nil, err
		}
		if len(uid) == 32 && len(id) == len(uuid.UUID{}) {
			records = append(records, backends.SessionRecord{ID: uuid.UUID(id), User: [32]byte(uid), LastUse: time.Unix(0, lastUse)})
		}
	}
	return records, rows.Err()
}
