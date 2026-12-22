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
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

// The versioned column name distinguishes membership-only catalogs.
const sparseDigestPrefix = "_ferretdb_sparse_v2_"

const sparseMultiPrefix = "_ferretdb_sparse_v3_"

func (i IndexInfo) multiDigest() bool {
	return i.Unique && i.Sparse && strings.HasPrefix(i.SparseColumn, sparseMultiPrefix)
}

func (i IndexInfo) sparseDigest() bool {
	return i.multiDigest() || i.Unique && i.Sparse && strings.HasPrefix(i.SparseColumn, sparseDigestPrefix)
}

// A dotted key can traverse arrays. Test only its root in SQL and let
// BSON traversal decide exact membership, including explicit nulls.
func createSparseIndex(ctx context.Context, db *fsql.DB, schema, table string, index *IndexInfo) error {
	var paths, terms []string
	for _, key := range index.Key {
		root, _, _ := strings.Cut(key.Field, ".")
		if root == "" {
			return nil
		}
		// Encode JSON path syntax independently of the connection charset
		// and SQL modes such as NO_BACKSLASH_ESCAPES.
		quoted, err := json.Marshal(root)
		if err != nil {
			return err
		}
		// MariaDB interprets some escapes in JSON paths literally.
		if string(quoted[1:len(quoted)-1]) != root {
			terms = append(terms, fmt.Sprintf("JSON_CONTAINS(JSON_KEYS(%s), CONVERT(UNHEX('%x') USING utf8mb4))", DefaultColumn, quoted))
			continue
		}
		paths = append(paths, fmt.Sprintf("CONVERT(UNHEX('%x') USING utf8mb4)", "$."+string(quoted)))
	}
	if len(paths) > 0 {
		terms = append(terms, fmt.Sprintf("JSON_CONTAINS_PATH(%s, 'one', %s)", DefaultColumn, strings.Join(paths, ", ")))
	}
	digest := sha256.Sum256([]byte(index.Index))
	prefix := "_ferretdb_sparse_"
	if index.Unique && !index.ConvertedUnique {
		prefix = sparseMultiPrefix
	}
	index.SparseColumn = fmt.Sprintf("%s%x", prefix, digest[:16])
	col := QuoteIdent(index.SparseColumn)
	q := fmt.Sprintf("ALTER TABLE %s.%s ADD COLUMN %s TINYINT GENERATED ALWAYS AS (%s) VIRTUAL", QuoteIdent(schema), QuoteIdent(table), col, strings.Join(terms, " OR "))
	if index.sparseDigest() {
		hash := QuoteIdent(index.HashedColumn())
		// Keep the equality seek for scalar keys. A NULL scalar marks rows
		// whose packed list needs a separate membership test.
		scalar := QuoteIdent(index.HashedColumn() + "_one")
		q += ", ADD COLUMN " + hash + " LONGBLOB NULL, ADD COLUMN " + scalar + " BINARY(32) GENERATED ALWAYS AS (IF(OCTET_LENGTH(" + hash + ") = 32, " + hash + ", NULL)) VIRTUAL"
		col += ", " + scalar
	}
	q += ", ADD INDEX " + QuoteIdent(index.Index) + " (" + col + ")"
	_, err := db.ExecContext(ctx, q)
	return err
}

func dropSparseIndex(ctx context.Context, db *fsql.DB, schema, table string, index IndexInfo) error {
	if index.SparseColumn == "" {
		return nil
	}
	q := fmt.Sprintf("ALTER TABLE %s.%s DROP INDEX %s, DROP COLUMN %s", QuoteIdent(schema), QuoteIdent(table), QuoteIdent(index.Index), QuoteIdent(index.SparseColumn))
	if index.multiDigest() {
		q += ", DROP COLUMN " + QuoteIdent(index.HashedColumn()+"_one")
	}
	if index.sparseDigest() {
		q += ", DROP COLUMN " + QuoteIdent(index.HashedColumn())
	}
	_, err := db.ExecContext(ctx, q)
	return err
}

// ensureSparseIndexes upgrades logical sparse indexes on catalog load.
// DDL commits independently, so each builder owns a distinct physical name.
func (r *Registry) ensureSparseIndexes(ctx context.Context, db *fsql.DB, schema string, c *Collection) {
	for _, old := range c.Indexes {
		if !old.Sparse || old.SparseColumn != "" {
			continue
		}
		idx := old
		idx.Index = "_ferretdb_sparse_" + uuid.NewString()
		if err := createSparseIndex(ctx, db, schema, c.TableName, &idx); err != nil {
			r.l.WarnContext(ctx, "Using BSON scan for legacy sparse index", slog.String("index", old.Name), slog.Any("error", err))
			continue
		}
		if idx.SparseColumn == "" {
			continue
		}
		var current *Collection
		published := false
		err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
			var err error
			current, err = LockCollectionIndexes(ctx, tx, schema, c.TableName, true)
			if err != nil {
				return err
			}
			if current.UUID != c.UUID || current.Name != c.Name {
				return nil
			}
			for i, existing := range current.Indexes {
				if existing.Name == old.Name && existing.Index == old.Index && existing.Sparse && existing.SparseColumn == "" && slices.Equal(existing.Key, old.Key) {
					if idx.sparseDigest() {
						if err := backfillHashedIndexes(ctx, tx, schema, c.TableName, []IndexInfo{idx}); err != nil {
							return err
						}
					}
					current.Indexes[i].Index = idx.Index
					current.Indexes[i].SparseColumn = idx.SparseColumn
					published = true
					return storeCollectionIndexes(ctx, tx, schema, current)
				}
			}
			return nil
		})
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if err != nil {
			// A failed COMMIT can still have reached the server.
			r.l.WarnContext(ctx, "Checking sparse index publication", slog.Any("error", err))
			err = db.InTransaction(cleanup, func(tx *fsql.Tx) error {
				var err error
				current, err = LockCollectionIndexes(cleanup, tx, schema, c.TableName, true)
				return err
			})
			if err != nil {
				cancel()
				continue
			}
			published = slices.ContainsFunc(current.Indexes, func(x IndexInfo) bool { return x.Index == idx.Index })
		}
		if !published {
			if err := dropSparseIndex(cleanup, db, schema, c.TableName, idx); err != nil {
				r.l.WarnContext(ctx, "Could not remove unpublished sparse index", slog.Any("error", err))
			}
		}
		cancel()
		if current.UUID == c.UUID && current.Name == c.Name {
			c.Indexes = current.Indexes
		}
	}
}
