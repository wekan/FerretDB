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

package common

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // Temporary storage for large index unions.
)

const indexUnionMemoryLimit = 32 << 20

// indexUnionStore records the first matching branch for each BSON identifier.
// A single private transaction keeps the disk table available across getMore
// calls. It is never committed.
type indexUnionStore struct {
	limit, used    int
	ids            map[string]int
	dir            string
	db             *sql.DB
	tx             *sql.Tx
	insert, lookup *sql.Stmt
}

func (s *indexUnionStore) get(ctx context.Context, id string) (int, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if s.lookup == nil {
		branch, ok := s.ids[id]
		return branch, ok, nil
	}
	var branch int
	err := s.lookup.QueryRowContext(ctx, []byte(id)).Scan(&branch)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return branch, err == nil, err
}

// add is called only after get reports a miss.
func (s *indexUnionStore) add(ctx context.Context, id string, branch int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.insert == nil {
		// Include an allowance for the string header, value and map buckets.
		size := len(id) + 64
		if size <= s.limit-s.used {
			if s.ids == nil {
				s.ids = make(map[string]int)
			}
			s.ids[id] = branch
			s.used += size
			return nil
		}
		if err := s.spill(ctx); err != nil {
			s.close()
			return err
		}
	}
	_, err := s.insert.ExecContext(ctx, []byte(id), branch)
	return err
}

func (s *indexUnionStore) spill(ctx context.Context) error {
	var err error
	s.dir, err = os.MkdirTemp("", "ferretdb-index-union-")
	if err != nil {
		return err
	}
	uri := url.URL{Path: filepath.ToSlash(filepath.Join(s.dir, "keys.sqlite"))}
	s.db, err = sql.Open("sqlite", "file:"+uri.EscapedPath())
	if err != nil {
		return err
	}
	s.db.SetMaxOpenConns(1)
	s.tx, err = s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err = s.tx.ExecContext(ctx, "CREATE TABLE seen (id BLOB PRIMARY KEY, branch INTEGER NOT NULL) WITHOUT ROWID"); err != nil {
		return err
	}
	s.insert, err = s.tx.PrepareContext(ctx, "INSERT INTO seen VALUES (?, ?)")
	if err != nil {
		return err
	}
	s.lookup, err = s.tx.PrepareContext(ctx, "SELECT branch FROM seen WHERE id = ?")
	if err != nil {
		return err
	}
	for id, branch := range s.ids {
		if _, err = s.insert.ExecContext(ctx, []byte(id), branch); err != nil {
			return err
		}
	}
	s.ids = nil
	s.used = 0
	return nil
}

func (s *indexUnionStore) close() {
	if s.tx != nil {
		_ = s.tx.Rollback()
	}
	if s.db != nil {
		_ = s.db.Close()
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
	*s = indexUnionStore{}
}
