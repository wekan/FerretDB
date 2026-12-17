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

package indexbounds

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"modernc.org/sqlite"

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

const boundsSortMemoryLimit = 32 * 1024 * 1024

// KeyCollation compares encoded compound index keys using BSON value ordering.
const KeyCollation = "ferretdb_bound_key"

func init() {
	sqlite.MustRegisterCollationUtf8(KeyCollation, CompareEncodedKeys)
}

// CompareEncodedKeys compares keys encoded with a direction prefix and BSON payload.
// A fixed-width direction prefix precedes a newline and the encoded BSON
// fields. Missing fields represent the internal empty-array index key.
func CompareEncodedKeys(left, right string) int {
	directions, l, _ := strings.Cut(left, "\n")
	rightDirections, r, _ := strings.Cut(right, "\n")
	if c := strings.Compare(directions, rightDirections); c != 0 {
		return c
	}
	lv, le := sjson.Unmarshal([]byte(l))
	rv, re := sjson.Unmarshal([]byte(r))
	if le != nil || re != nil {
		// Keep malformed input in a separate equivalence class.
		switch {
		case le == nil:
			return 1
		case re == nil:
			return -1
		default:
			return strings.Compare(l, r)
		}
	}
	for i, direction := range directions {
		field := strconv.Itoa(i)
		a, ae := lv.Get(field)
		b, be := rv.Get(field)
		if ae != nil {
			a = emptyArrayIndexKey{}
		}
		if be != nil {
			b = emptyArrayIndexKey{}
		}
		c := compareBoundsValues(a, b)
		if c == types.Equal {
			continue
		}
		if direction == '-' {
			return -int(c)
		}
		return int(c)
	}
	return 0
}

type boundsSortSpill struct {
	dir        string
	db         *sql.DB
	tx         *sql.Tx
	insert     *sql.Stmt
	rows       *sql.Rows
	directions string
}

func newBoundsSortSpill(ctx context.Context, bounds *Bounds) (*boundsSortSpill, error) {
	dir, err := os.MkdirTemp("", "ferretdb-bounds-")
	if err != nil {
		return nil, err
	}
	spill := &boundsSortSpill{dir: dir}
	if err = spill.open(ctx, bounds); err != nil {
		spill.close()
		return nil, err
	}
	return spill, nil
}

func (s *boundsSortSpill) open(ctx context.Context, bounds *Bounds) error {
	uri := url.URL{Path: filepath.ToSlash(filepath.Join(s.dir, "sort.sqlite"))}
	db, err := sql.Open("sqlite", "file:"+uri.EscapedPath())
	if err != nil {
		return err
	}
	s.db = db
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA temp_store = FILE"); err != nil {
		return err
	}
	if _, err = db.ExecContext(ctx, "CREATE TABLE rows (key TEXT, doc BLOB, record_id INTEGER)"); err != nil {
		return err
	}
	s.tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	s.insert, err = s.tx.PrepareContext(ctx, "INSERT INTO rows VALUES (?, ?, ?)")
	if err != nil {
		return err
	}
	var directions strings.Builder
	for _, key := range bounds.keys {
		if key.Descending {
			directions.WriteByte('-')
		} else {
			directions.WriteByte('+')
		}
	}
	s.directions = directions.String() + "\n"
	return nil
}

// UniqueKeys encodes every compound key for equality checks. Sparse indexes
// omit documents in which none of the indexed fields are present.
func UniqueKeys(doc *types.Document, paths [][]string, sparse bool) ([]string, error) {
	keys := []string{}
	directions := strings.Repeat("+", len(paths)) + "\n"
	b := Bounds{sparse: sparse}
	_, err := b.walkKeys(indexPaths(doc, paths), false, false, func(values []any) error {
		key, err := encodeBoundKey(directions, values)
		if err == nil {
			keys = append(keys, key)
		}
		return err
	})
	return keys, err
}

func encodeBoundKey(directions string, values []any) (string, error) {
	key := types.MakeDocument(len(values))
	for i, v := range values {
		if _, empty := v.(emptyArrayIndexKey); !empty {
			key.Set(strconv.Itoa(i), v)
		}
	}
	encoded, err := sjson.Marshal(key)
	if err != nil {
		return "", err
	}
	return directions + string(encoded), nil
}

// Trial rows need only a key. The transaction is discarded after counting.
func (s *boundsSortSpill) addTrialKey(ctx context.Context, values []any) error {
	key, err := encodeBoundKey(s.directions, values)
	if err != nil {
		return err
	}
	_, err = s.insert.ExecContext(ctx, key, nil, nil)
	return err
}

// Use the same BSON comparisons across batches as within each batch.
func (s *boundsSortSpill) distinctTrialKeys(ctx context.Context) (int, error) {
	var count int
	err := s.tx.QueryRowContext(ctx, "SELECT COUNT(DISTINCT key COLLATE "+KeyCollation+") FROM rows").Scan(&count)
	return count, err
}

func (s *boundsSortSpill) add(ctx context.Context, row boundedIndexRow) error {
	key, err := encodeBoundKey(s.directions, row.key)
	if err != nil {
		return err
	}
	doc, err := sjson.Marshal(row.doc)
	if err != nil {
		return err
	}
	_, err = s.insert.ExecContext(ctx, key, doc, row.doc.RecordID())
	return err
}

func (s *boundsSortSpill) finish(ctx context.Context) error {
	if err := s.tx.Commit(); err != nil {
		return err
	}
	s.tx = nil
	var err error
	s.rows, err = s.db.QueryContext(ctx, "SELECT doc, record_id FROM rows ORDER BY key COLLATE "+KeyCollation+", rowid")
	return err
}

func (s *boundsSortSpill) next() (*types.Document, error) {
	if !s.rows.Next() {
		if err := s.rows.Err(); err != nil {
			return nil, err
		}
		return nil, iterator.ErrIteratorDone
	}
	var raw []byte
	var recordID int64
	if err := s.rows.Scan(&raw, &recordID); err != nil {
		return nil, err
	}
	doc, err := sjson.Unmarshal(raw)
	if err != nil {
		return nil, err
	}
	doc.SetRecordID(recordID)
	return doc, nil
}

func (s *boundsSortSpill) close() {
	if s.rows != nil {
		_ = s.rows.Close()
	}
	if s.tx != nil {
		_ = s.tx.Rollback()
	}
	if s.db != nil {
		_ = s.db.Close()
	}
	_ = os.RemoveAll(s.dir)
}
