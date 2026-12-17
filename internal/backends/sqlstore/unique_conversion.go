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
	"github.com/FerretDB/FerretDB/internal/bson"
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
	if target.Unique {
		return nil
	}
	if target.Collation != nil || target.PartialFilterExpression != nil || slices.ContainsFunc(target.Key, func(k backends.IndexKeyPair) bool { return k.Text || k.Hashed || k.Plane2D || k.Sphere2D }) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "unique conversion requires a simple B-tree index without a partial filter")
	}
	key := sha256.Sum256([]byte(target.Name))
	if change.Unique {
		if !target.PrepareUnique {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Run collMod with prepareUnique=true first.")
		}
		if err := c.uniqueViolations(ctx, tx, id, makeSparseIndex(key[:], *target), target.Key, old); err != nil {
			return err
		}
		if !change.DryRun && old.Violations.Len() == 0 {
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
	// Sparse indexes already have complete tuple buckets. Replace scalar
	// candidates on preparation and restore them when preparation is canceled.
	if target.Sparse {
		return nil
	}
	p := c.dialect.bind
	if _, err := tx.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id="+p(1)+" AND index_key="+p(2), id, key[:]); err != nil {
		return err
	}
	var indexes documentIndexes
	if target.PrepareUnique {
		idx := makeSparseIndex(key[:], *target)
		idx.prepared = false
		indexes.sparse = []sparseIndex{idx}
	} else if field := equalityField(*target); field != "" {
		indexes.equality = []equalityIndex{{key: key[:], field: field}}
	} else {
		return nil
	}
	return c.backfillIndex(ctx, tx, id, indexes)
}

// Read only potential conflicts. Compare full tuples to resolve digest
// collisions and preserve record order within each group.
func (c *collection) uniqueViolations(ctx context.Context, tx *sql.Tx, id int64, index sparseIndex, parts []backends.IndexKeyPair, old *backends.PreviousIndexOptions) error {
	p := c.dialect.bind
	q := "SELECT d.document,k.value_key FROM ferret_equality_keys k JOIN ferret_documents d ON d.collection_id=k.collection_id AND d.document_key=k.document_key " +
		"WHERE k.collection_id=" + p(1) + " AND k.index_key=" + p(2) + " AND EXISTS (SELECT 1 FROM ferret_equality_keys x WHERE x.collection_id=k.collection_id AND x.index_key=k.index_key AND x.value_key=k.value_key AND x.document_key<>k.document_key) ORDER BY d.record_id"
	rows, err := tx.QueryContext(ctx, q, id, index.key)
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
	type owner struct {
		key string
		id  any
	}
	var owners []owner
	for rows.Next() {
		var raw, hash []byte
		if err := rows.Scan(&raw, &hash); err != nil {
			return err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return err
		}
		keys, err := indexbounds.UniqueFingerprints(doc, index.paths, index.sparse)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if slices.Equal(k.Hash[:], hash) {
				owners = append(owners, owner{string(directions) + k.Key[len(parts):], must.NotFail(doc.Get("_id"))})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	slices.SortStableFunc(owners, func(a, b owner) int { return indexbounds.CompareEncodedKeys(a.key, b.key) })
	old.Violations = types.MakeArray(0)
	var size int64
	for len(owners) > 0 {
		n := 1
		for n < len(owners) && indexbounds.CompareEncodedKeys(owners[0].key, owners[n].key) == 0 {
			n++
		}
		group := owners[:n]
		owners = owners[n:]
		if n < 2 {
			continue
		}
		ids := types.MakeArray(2)
		for i, o := range group {
			size += bson.DocumentSize(must.NotFail(types.NewDocument("_id", o.id))) - 5
			old.ViolationsTruncated = size > types.MaxDocumentLen/2
			if old.ViolationsTruncated && old.Violations.Len() > 0 {
				return nil
			}
			if i == 0 {
				old.Violations.Append(must.NotFail(types.NewDocument("ids", ids)))
			}
			ids.Append(o.id)
			if old.ViolationsTruncated {
				return nil
			}
		}
	}
	return nil
}
