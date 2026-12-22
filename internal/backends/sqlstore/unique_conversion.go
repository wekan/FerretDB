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
	"crypto/sha256"
	"database/sql"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ModifyUniqueIndex uses the same transaction as other catalog edits.
func (c *collection) ModifyUniqueIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	return c.ModifyIndex(ctx, change)
}

func (c *collection) modifyUniqueness(ctx context.Context, tx *sql.Tx, id int64, target *backends.IndexInfo, change backends.IndexModification, old *backends.PreviousIndexOptions) error {
	if target.Unique && (!change.Unique || target.ConvertedUnique || target.Sparse) {
		return nil
	}
	if slices.ContainsFunc(target.Key, func(k backends.IndexKeyPair) bool { return k.Text || k.Hashed || k.Plane2D || k.Sphere2D }) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "unique conversion requires a B-tree index")
	}
	if target.PartialFilterExpression != nil && (target.Unique || change.PrepareUnique != nil && *change.PrepareUnique) {
		if err := common.ValidatePartialFilter(nil, target.PartialFilterExpression); err != nil {
			return err
		}
	}
	key := sha256.Sum256([]byte(target.Name))
	if change.Unique {
		if !target.Unique && !target.PrepareUnique {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Run collMod with prepareUnique=true first.")
		}
		idx, err := makeSparseIndex(key[:], *target)
		if err != nil {
			return err
		}
		if err := c.uniqueViolations(ctx, tx, id, idx, target.Key, old); err != nil {
			return err
		}
		if !change.DryRun && old.Violations.Len() == 0 {
			if target.Unique {
				return c.upgradeScalarUnique(ctx, tx, id, key[:], target)
			}
			target.PrepareUnique = false
			target.Unique = true
			target.ConvertedUnique = true
			old.Unique = true
		}
		return nil
	}
	if target.PrepareUnique == *change.PrepareUnique {
		return nil
	}
	previous := target.PrepareUnique
	old.PrepareUnique = &previous
	target.PrepareUnique = *change.PrepareUnique
	// Sparse and materialized partial indexes already have tuple buckets. Replace scalar
	// candidates on preparation and restore them when preparation is canceled.
	if target.Sparse || target.PartialKeys {
		return nil
	}
	p := c.dialect.bind
	if _, err := tx.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key[:]); err != nil {
		return err
	}
	target.CollationKeyVersion = ""
	var indexes documentIndexes
	if target.PrepareUnique {
		idx, err := makeSparseIndex(key[:], *target)
		if err != nil {
			return err
		}
		if target.Collation != nil {
			target.CollationKeyVersion = indexcollation.CollationKeyVersion
		}
		idx.prepared = false
		indexes.sparse = []sparseIndex{idx}
	} else if field := equalityField(*target); field != "" {
		indexes.equality = []equalityIndex{{key: key[:], field: field}}
	} else {
		return nil
	}
	return c.backfillIndex(ctx, tx, id, indexes)
}

// Replace the legacy constraint only after the conflict scan succeeds.
// The caller publishes the new definition in the same writer transaction.
func (c *collection) upgradeScalarUnique(ctx context.Context, tx *sql.Tx, id int64, key []byte, target *backends.IndexInfo) error {
	target.ConvertedUnique = true
	if target.Collation != nil {
		target.CollationKeyVersion = indexcollation.CollationKeyVersion
	} else if target.PartialFilterExpression != nil {
		target.PartialKeys = true
	}
	var indexes documentIndexes
	if err := indexes.addIndexKeys(key, *target); err != nil {
		return err
	}
	p := c.dialect.bind
	for _, table := range []string{"ferret_unique_keys", "ferret_equality_keys"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key); err != nil {
			return err
		}
	}
	return c.backfillIndex(ctx, tx, id, indexes)
}

// Prepared indexes can narrow the scan to shared fingerprint buckets.
// Legacy unique indexes need every document, including missing keys.
// Compare full tuples and preserve record order within each group.
func (c *collection) uniqueViolations(ctx context.Context, tx *sql.Tx, id int64, index sparseIndex, parts []backends.IndexKeyPair, old *backends.PreviousIndexOptions) error {
	p := c.dialect.bind
	q := "SELECT d.document,k.value_key FROM ferret_equality_keys k JOIN ferret_documents d ON d.collection_id=k.collection_id AND d.document_key=k.document_key " +
		"WHERE k.collection_id=" + p(1) + " AND k.index_key=" + p(2) + " AND EXISTS (SELECT 1 FROM ferret_equality_keys x WHERE x.collection_id=k.collection_id AND x.index_key=k.index_key AND x.value_key=k.value_key AND x.document_key<>k.document_key) ORDER BY d.record_id"
	args := []any{id, index.key}
	if index.unique {
		q = "SELECT d.document FROM ferret_documents d WHERE d.collection_id=" + p(1) + " ORDER BY d.record_id"
		args = args[:1]
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	directions := []byte(strings.Repeat("+", len(parts)))
	for i, k := range parts {
		if k.Descending {
			directions[i] = '-'
		}
	}
	var owners indexbounds.ConflictSorter
	defer owners.Close()
	for rows.Next() {
		var raw, hash []byte
		dest := []any{&raw}
		if !index.unique {
			dest = append(dest, &hash)
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return err
		}
		keys, err := index.fingerprints(doc)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if index.unique || slices.Equal(k.Hash[:], hash) {
				if err := owners.Add(ctx, string(directions)+k.Key[len(parts):], must.NotFail(doc.Get("_id"))); err != nil {
					return err
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	old.Violations = types.MakeArray(0)
	var size int64
	var ids *types.Array
	return owners.VisitDuplicates(ctx, func(first bool, doc *types.Document) bool {
		size += bson.DocumentSize(doc) - 5
		old.ViolationsTruncated = size > types.MaxDocumentLen/2
		if old.ViolationsTruncated && old.Violations.Len() > 0 {
			return false
		}
		if first {
			ids = types.MakeArray(2)
			old.Violations.Append(must.NotFail(types.NewDocument("ids", ids)))
		}
		ids.Append(must.NotFail(doc.Get("_id")))
		return !old.ViolationsTruncated
	})
}

// Scalar indexes are upgraded explicitly with collMod.
func needsCollationRebuild(index backends.IndexInfo) bool {
	return index.Collation != nil && (index.ConvertedUnique || index.PrepareUnique || ordinarySparse(index)) && index.CollationKeyVersion != indexcollation.CollationKeyVersion
}

// Rebuild and publish the version under the collection lock. A new
// equivalence may invalidate a unique index. Roll back the entire change
// in that case, but retain existing conflicts on a prepared index.
func (c *collection) rebuildCollation(ctx context.Context, tx *sql.Tx, id int64, key []byte, index backends.IndexInfo) error {
	idx, err := makeSparseIndex(key, index)
	if err != nil {
		return err
	}
	idx.prepared = false
	p := c.dialect.bind
	if _, err := tx.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key); err != nil {
		return err
	}
	if err := c.backfillIndex(ctx, tx, id, documentIndexes{sparse: []sparseIndex{idx}}); err != nil {
		return err
	}
	index.CollationKeyVersion = indexcollation.CollationKeyVersion
	raw, err := marshalIndex(index)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE ferret_indexes SET definition="+p(1)+" WHERE collection_id="+p(2)+" AND index_key="+p(3), c.dialect.binaryValue(raw), id, key)
	return err
}
