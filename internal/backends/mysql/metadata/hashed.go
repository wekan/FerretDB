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

// Package metadata provides access to databases and collections information.
package metadata

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func (i IndexInfo) hashed() bool {
	for _, key := range i.Key {
		if key.Hashed {
			return true
		}
	}
	return false
}

// HashedColumn returns the physical hash column for an index.
func (i IndexInfo) HashedColumn() string {
	if i.UniqueDigest != "" {
		return i.UniqueDigest
	}
	digest := sha256.Sum256([]byte(i.Index))
	return fmt.Sprintf("_ferretdb_hash_%x", digest[:16])
}

// HashedIndexes returns the indexes that require BSON hashes on writes.
func (c *Collection) HashedIndexes() []IndexInfo {
	var indexes []IndexInfo
	for _, index := range c.Indexes {
		if index.hashed() {
			indexes = append(indexes, index)
		}
	}
	return indexes
}

// WriteHashIndexes includes sparse fingerprints without exposing them
// to the query planner as MongoDB hashed indexes.
func (c *Collection) WriteHashIndexes() []IndexInfo {
	indexes := c.HashedIndexes()
	for _, idx := range c.Indexes {
		if idx.sparseDigest() || idx.UniqueDigest != "" {
			indexes = append(indexes, idx)
		}
	}
	return indexes
}

// HashIndexKeys validates each indexed path and computes the stored keys.
func HashIndexKeys(ctx context.Context, doc *types.Document, indexes []IndexInfo) ([]any, error) {
	values := make([]any, 0, len(indexes))
	for _, index := range indexes {
		if index.UniqueDigest != "" {
			k, err := makeUniqueKeys(index)
			if err != nil {
				return nil, err
			}
			keys, err := k.fingerprints(ctx, doc)
			if err != nil {
				return nil, err
			}
			packed := make([]byte, 0, len(keys)*sha256.Size)
			for _, key := range keys {
				packed = append(packed, key.Hash[:]...)
			}
			values = append(values, packed)
			continue
		}
		if index.sparseDigest() {
			paths := make([][]string, len(index.Key))
			for i, k := range index.Key {
				paths[i] = strings.Split(k.Field, ".")
			}
			keys, err := indexbounds.SparseFingerprints(doc, paths)
			if err != nil {
				return nil, err
			}
			// Older columns hold one digest and use NULL for multikey rows.
			var digest any
			if len(keys) == 1 {
				digest = keys[0].Hash[:]
			} else if index.multiDigest() && len(keys) > 1 {
				packed := make([]byte, 0, len(keys)*sha256.Size)
				for _, key := range keys {
					packed = append(packed, key.Hash[:]...)
				}
				digest = packed
			}
			values = append(values, digest)
			continue
		}
		var hashed any
		for _, key := range index.Key {
			value, err := backends.HashedIndexPathValue(doc, strings.Split(key.Field, "."))
			if err != nil {
				return nil, err
			}
			if key.Hashed {
				hashed = value
			}
		}

		hash, err := bson.HashedIndexKey(hashed)
		if err != nil {
			return nil, err
		}
		values = append(values, hash)
	}
	return values, nil
}

// LockCollectionIndexes synchronizes writes with publishing or removing
// index definitions. Shared locks allow concurrent document writes.
func LockCollectionIndexes(ctx context.Context, tx *fsql.Tx, db, table string, exclusive bool) (*Collection, error) {
	lock := " LOCK IN SHARE MODE"
	if exclusive {
		lock = " FOR UPDATE"
	}
	return readCollectionIndexes(ctx, tx, db, table, lock)
}

func readCollectionIndexes(ctx context.Context, dbSource interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, db, table, lock string) (*Collection, error) {
	arg, err := sjson.MarshalSingleValue(table)
	if err != nil {
		return nil, err
	}
	q := fmt.Sprintf("SELECT %s FROM %s.%s WHERE %s = ?%s",
		DefaultColumn, QuoteIdent(db), QuoteIdent(metadataTableName), TableIndexColumn, lock)
	var c Collection
	if err := dbSource.QueryRowContext(ctx, q, string(arg)).Scan(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

func backfillHashedIndexes(ctx context.Context, tx *fsql.Tx, db, table string, indexes []IndexInfo) error {
	qualified := QuoteIdent(db) + "." + QuoteIdent(table)
	rows, err := tx.QueryContext(ctx, "SELECT "+DefaultColumn+" FROM "+qualified)
	if err != nil {
		return err
	}
	defer rows.Close()

	// MySQL connections cannot perform another statement while streaming rows.
	// Keep only the keys and identifiers until the cursor has closed.
	var batch [][]any
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return err
		}
		keys, err := HashIndexKeys(ctx, doc, indexes)
		if err != nil {
			return err
		}
		id, err := doc.Get("_id")
		if err != nil {
			return err
		}
		encoded, err := sjson.MarshalSingleValue(id)
		if err != nil {
			return err
		}
		batch = append(batch, append(keys, string(encoded)))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	assignments := make([]string, len(indexes))
	for i, index := range indexes {
		assignments[i] = QuoteIdent(index.HashedColumn()) + " = ?"
	}
	base := "UPDATE " + qualified + " SET " + strings.Join(assignments, ", ")
	id := QuoteIdent(SafeColumnName("_id"))
	indexed := fmt.Sprintf(" WHERE %[1]s = CAST(JSON_EXTRACT(?, '$') AS CHAR) AND CAST(%[1]s AS BINARY) = CAST(JSON_EXTRACT(?, '$') AS BINARY)", id)
	legacy := " WHERE CAST(" + IDColumn + " AS BINARY) = CAST(JSON_EXTRACT(?, '$') AS BINARY)"
	useIndex := true
	for _, args := range batch {
		if useIndex {
			_, err := tx.ExecContext(ctx, base+indexed, append(args, args[len(args)-1])...)
			if err == nil {
				continue
			}
			var serverErr *mysql.MySQLError
			if !errors.As(err, &serverErr) || serverErr.Number != 1054 {
				return err
			}
			useIndex = false
		}
		if _, err := tx.ExecContext(ctx, base+legacy, args...); err != nil {
			return err
		}
	}
	return nil
}

func storeCollectionIndexes(ctx context.Context, tx *fsql.Tx, db string, c *Collection) error {
	arg, err := sjson.MarshalSingleValue(c.TableName)
	if err != nil {
		return err
	}
	q := fmt.Sprintf("UPDATE %s.%s SET %s = ? WHERE %s = ?",
		QuoteIdent(db), QuoteIdent(metadataTableName), DefaultColumn, TableIndexColumn)
	_, err = tx.ExecContext(ctx, q, c, string(arg))
	return err
}

func dropHashedIndex(ctx context.Context, db *fsql.DB, schema, table string, index IndexInfo) error {
	q := fmt.Sprintf("ALTER TABLE %s.%s DROP INDEX %s, DROP COLUMN %s",
		QuoteIdent(schema), QuoteIdent(table), QuoteIdent(index.Index), QuoteIdent(index.HashedColumn()))
	_, err := db.ExecContext(ctx, q)
	return err
}
