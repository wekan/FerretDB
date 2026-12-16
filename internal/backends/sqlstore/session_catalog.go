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

package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
)

const sessionCatalogTable = "ferret_session_catalog"

var errSessionRefreshRace = errors.New("session record changed during refresh")

func (d Dialect) sessionCatalogSchema() schemaStatement {
	stmt := schemaStatement{name: sessionCatalogTable, kind: "TABLE"}
	create, uid, id, stamp := "CREATE TABLE IF NOT EXISTS ", "BLOB", "BLOB", "BIGINT"
	switch d {
	case Oracle:
		uid, id, stamp = "RAW(32)", "RAW(16)", "NUMBER(19)"
	case Firebird:
		create = "CREATE TABLE "
		uid, id = "VARCHAR(32) CHARACTER SET OCTETS", "VARCHAR(16) CHARACTER SET OCTETS"
	case HANA:
		create = "CREATE ROW TABLE "
		uid, id = "VARBINARY(32)", "VARBINARY(16)"
	case SQLServer:
		create = "IF OBJECT_ID(N'" + stmt.name + "', N'U') IS NULL CREATE TABLE "
		uid, id = "BINARY(32)", "BINARY(16)"
	}
	stmt.sql = fmt.Sprintf("%s%s (user_digest %s NOT NULL, session_id %s NOT NULL, last_use %s NOT NULL, "+
		"ended SMALLINT NOT NULL, PRIMARY KEY (user_digest, session_id))", create, stmt.name, uid, id, stamp)
	return stmt
}

type sessionCatalog struct {
	db      *sql.DB
	dialect Dialect

	// The DocStore backend does not initialize the shared SQL schema.
	prepare func(ctx context.Context, create bool) (bool, error)
}

// SessionCatalog returns the catalog in the connected SQL schema.
func (b *backend) SessionCatalog() backends.SessionCatalog {
	return &sessionCatalog{db: b.db, dialect: b.dialect}
}

// NewHANASessionCatalog opens the session catalog independently of the
// shared SQL document tables for the legacy HANA DocStore backend.
func NewHANASessionCatalog(db *sql.DB) backends.SessionCatalog {
	stmt := HANA.sessionCatalogSchema()
	return &sessionCatalog{
		db: db, dialect: HANA,
		prepare: func(ctx context.Context, create bool) (bool, error) {
			found, err := hanaStorageObjectExists(ctx, db, stmt)
			if err != nil || found || !create {
				return found, err
			}
			if _, err := db.ExecContext(ctx, stmt.sql); err != nil {
				// Another instance may have created the table after the check.
				if found, checkErr := hanaStorageObjectExists(ctx, db, stmt); checkErr != nil || !found {
					return false, err
				}
			}
			return true, nil
		},
	}
}

// RefreshSessions retries if another server inserted an absent row while this
// refresh was in progress.
func (s *sessionCatalog) RefreshSessions(ctx context.Context, records []backends.SessionRecord, cutoff time.Time) error {
	if s.prepare != nil {
		if ready, err := s.prepare(ctx, len(records) != 0); err != nil || !ready {
			return err
		}
	}
	refresh := func(c catalog) error {
		for _, record := range records {
			if err := c.mergeSessionRecord(ctx, record); err != nil {
				return err
			}
		}
		_, err := c.db.ExecContext(ctx, "DELETE FROM "+sessionCatalogTable+" WHERE last_use < "+c.dialect.bind(1), cutoff.UnixNano())
		return err
	}
	err := updateCatalog(ctx, s.db, s.dialect, refresh)
	if isUniqueViolation(err) || errors.Is(err, errSessionRefreshRace) {
		err = updateCatalog(ctx, s.db, s.dialect, refresh)
	}
	return err
}

func (c catalog) mergeSessionRecord(ctx context.Context, record backends.SessionRecord) error {
	bind := c.dialect.bind
	stamp := record.LastUse.UnixNano()
	var ended int64
	if record.Ended {
		ended = 1
	}
	// Compare inside the update so an older refresh cannot overwrite newer
	// activity or a newer end marker, even with concurrent writers.
	query := "UPDATE " + sessionCatalogTable + " SET last_use = " + bind(1) + ", ended = " + bind(2) +
		" WHERE user_digest = " + bind(3) + " AND session_id = " + bind(4) +
		" AND (last_use < " + bind(5) + " OR (last_use = " + bind(6) + " AND ended < " + bind(7) + "))"
	result, err := c.db.ExecContext(ctx, query, stamp, ended, record.User[:], record.ID[:], stamp, stamp, ended)
	if err != nil {
		return err
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 0 {
		return err
	}

	// A zero-row update can mean the stored record is newer or the key is
	// absent. If another refresh inserts the absent key, retry the transaction.
	key := "user_digest = " + bind(1) + " AND session_id = " + bind(2)
	var lastUse, lastEnded int64
	err = c.db.QueryRowContext(ctx, "SELECT last_use, ended FROM "+sessionCatalogTable+" WHERE "+key,
		record.User[:], record.ID[:]).Scan(&lastUse, &lastEnded)
	switch {
	case err == nil:
		if lastUse < stamp || (lastUse == stamp && lastEnded < ended) {
			return errSessionRefreshRace
		}
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	query = "INSERT INTO " + sessionCatalogTable + " (user_digest, session_id, last_use, ended) VALUES (" +
		strings.Join([]string{bind(1), bind(2), bind(3), bind(4)}, ", ") + ")"
	_, err = c.db.ExecContext(ctx, query, record.User[:], record.ID[:], stamp, ended)
	return err
}

// ListSessions returns live refreshed records, optionally limited to user IDs.
func (s *sessionCatalog) ListSessions(ctx context.Context, users [][32]byte, cutoff time.Time) ([]backends.SessionRecord, error) {
	if s.prepare != nil {
		if ready, err := s.prepare(ctx, false); err != nil || !ready {
			return nil, err
		}
	}
	query := "SELECT user_digest, session_id, last_use FROM " + sessionCatalogTable + " WHERE ended = 0 AND last_use >= " + s.dialect.bind(1)
	args := []any{cutoff.UnixNano()}
	if len(users) != 0 {
		params := make([]string, len(users))
		for i := range users {
			params[i] = s.dialect.bind(len(args) + 1)
			args = append(args, users[i][:])
		}
		query += " AND user_digest IN (" + strings.Join(params, ", ") + ")"
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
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
