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
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func (i IndexInfo) ordinaryBTree() bool {
	return i.Name != backends.DefaultIndexName && !slices.ContainsFunc(i.Key, func(k IndexKeyPair) bool { return k.Text || k.Hashed || k.Plane2D || k.Sphere2D })
}

type uniqueKeys struct {
	paths     [][]string
	sparse    bool
	filter    *types.Document
	transform func(any) any
}

func makeUniqueKeys(index IndexInfo) (uniqueKeys, error) {
	k := uniqueKeys{filter: index.PartialFilterExpression, sparse: index.Sparse}
	for _, part := range index.Key {
		k.paths = append(k.paths, strings.Split(part.Field, "."))
	}
	if k.filter != nil {
		if err := common.ValidatePartialFilter(nil, k.filter); err != nil {
			return k, err
		}
	}
	if index.Collation != nil {
		c, err := indexcollation.New(index.Collation)
		if err != nil {
			return k, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
		}
		k.transform = c.Transform()
	}
	return k, nil
}

func (k uniqueKeys) fingerprints(ctx context.Context, doc *types.Document) ([]indexbounds.SparseFingerprint, error) {
	if k.filter != nil {
		var ok bool
		var err error
		if k.transform != nil && common.FilterUsesStringComparison(k.filter) {
			ok, err = indexcollation.MatchFilter(doc, k.filter.DeepCopy(), k.transform)
		} else {
			ok, err = common.FilterDocumentContext(ctx, doc, k.filter)
		}
		if err != nil || !ok {
			return nil, err
		}
	}
	if k.transform != nil {
		doc = k.transform(doc.DeepCopy()).(*types.Document)
	}
	return indexbounds.UniqueFingerprints(doc, k.paths, k.sparse)
}

// The exclusive catalog lock serializes incoming claims. A locking read
// observes committed writes even in a transaction with an older snapshot.
func (k uniqueKeys) scan(ctx context.Context, tx *fsql.Tx, schema, table, order, predicate string, args []any, visit func(any, []indexbounds.SparseFingerprint) error) error {
	q := "SELECT " + DefaultColumn + " FROM " + QuoteIdent(schema) + "." + QuoteIdent(table)
	if predicate != "" {
		q += " WHERE TRUE" + predicate
	}
	if order != "" {
		q += " ORDER BY " + QuoteIdent(order)
	}
	rows, err := tx.QueryContext(ctx, q+" LOCK IN SHARE MODE", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return err
		}
		id, err := doc.Get("_id")
		if err != nil {
			return err
		}
		keys, err := k.fingerprints(ctx, doc)
		if err != nil {
			return err
		}
		if err = visit(id, keys); err != nil {
			return err
		}
	}
	return rows.Err()
}

func reportUnique(ctx context.Context, tx *fsql.Tx, schema, table, order string, index IndexInfo, old *backends.PreviousIndexOptions) error {
	k, err := makeUniqueKeys(index)
	if err != nil {
		return err
	}
	directions := []byte(strings.Repeat("+", len(index.Key)))
	for i, key := range index.Key {
		if key.Descending {
			directions[i] = '-'
		}
	}
	var sorter indexbounds.ConflictSorter
	defer sorter.Close()
	err = k.scan(ctx, tx, schema, table, order, "", nil, func(id any, keys []indexbounds.SparseFingerprint) error {
		for _, key := range keys {
			if err := sorter.Add(ctx, string(directions)+key.Key[len(directions):], id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return sorter.Report(ctx, old)
}

func modifyUnique(ctx context.Context, tx *fsql.Tx, schema string, c *Collection, index *IndexInfo, change backends.IndexModification, old *backends.PreviousIndexOptions) error {
	if index.Unique {
		return nil
	}
	if !index.ordinaryBTree() {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "unique conversion requires a B-tree")
	}
	if change.Unique {
		if !index.PrepareUnique {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Run collMod with prepareUnique=true first.")
		}
		if err := reportUnique(ctx, tx, schema, c.TableName, c.RecordOrderColumn, *index, old); err != nil {
			return err
		}
		if change.DryRun || old.Violations.Len() > 0 {
			return nil
		}
		index.PrepareUnique = false
		index.Unique = true
		index.ConvertedUnique = true
		old.Unique = true
		return nil
	}
	if index.PrepareUnique == *change.PrepareUnique {
		return nil
	}
	if *change.PrepareUnique {
		if _, err := makeUniqueKeys(*index); err != nil {
			return err
		}
	}
	previous := index.PrepareUnique
	old.PrepareUnique = &previous
	index.PrepareUnique = *change.PrepareUnique
	return nil
}

// Track only incoming claims. A prepared duplicate is legal only for
// owners that retained that exact key, including partial filter membership.
func validateManagedUnique(ctx context.Context, tx *fsql.Tx, schema, table string, index IndexInfo, incoming []*types.Document, ids []any, replaced map[string]bool) error {
	duplicate := func() error {
		return backends.NewError(backends.ErrorCodeInsertDuplicateID, fmt.Errorf("E11000 duplicate key error for index %q", index.Name))
	}
	if incoming == nil {
		var report backends.PreviousIndexOptions
		if err := reportUnique(ctx, tx, schema, table, "", index, &report); err != nil {
			return err
		}
		if report.Violations.Len() > 0 {
			return duplicate()
		}
		return nil
	}
	k, err := makeUniqueKeys(index)
	if err != nil {
		return err
	}
	type claim struct {
		key, owner         string
		retained, conflict bool
	}
	claims := map[[32]byte][]*claim{}
	for i, doc := range incoming {
		var owner string
		if len(ids) > 0 {
			raw, err := sjson.MarshalSingleValue(ids[i])
			if err != nil {
				return err
			}
			owner = string(raw)
		}
		keys, err := k.fingerprints(ctx, doc)
		if err != nil {
			return err
		}
		for _, key := range keys {
			item := &claim{key: key.Key, owner: owner}
			for _, prior := range claims[key.Hash] {
				if indexbounds.CompareEncodedKeys(key.Key, prior.key) == 0 {
					item.conflict = true
					prior.conflict = true
				}
			}
			claims[key.Hash] = append(claims[key.Hash], item)
		}
	}
	if len(claims) == 0 {
		return nil
	}
	visit := func(id any, keys []indexbounds.SparseFingerprint) error {
		var owner string
		if len(replaced) > 0 {
			raw, err := sjson.MarshalSingleValue(id)
			if err != nil {
				return err
			}
			owner = string(raw)
		}
		for _, key := range keys {
			for _, item := range claims[key.Hash] {
				if indexbounds.CompareEncodedKeys(key.Key, item.key) != 0 {
					continue
				}
				if !replaced[owner] {
					item.conflict = true
				} else if owner == item.owner {
					item.retained = true
				}
			}
		}
		return nil
	}
	if index.UniqueDigest == "" {
		err = k.scan(ctx, tx, schema, table, "", "", nil, visit)
	} else {
		col := index.UniqueDigest
		err = scanMultiDigests(QuoteIdent(col+"_one"), QuoteIdent(col), claims, func(predicate string, args []any) error {
			return k.scan(ctx, tx, schema, table, "", predicate, args, visit)
		})
	}
	if err != nil {
		return err
	}
	for _, bucket := range claims {
		for _, item := range bucket {
			if item.conflict && !(index.PrepareUnique && item.retained) {
				return duplicate()
			}
		}
	}
	return nil
}

// Install the optional lookup after publishing the logical index. DDL commits
// implicitly. Until the backfill and catalog update commit together, writers
// continue to check all rows. Separate names isolate concurrent builders.
func (r *Registry) ensureUniqueDigest(ctx context.Context, db *fsql.DB, schema string, c *Collection, physical string) {
	if fsql.HasTransaction(ctx) {
		return
	}
	col := "_ferretdb_u_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	packed, scalar := QuoteIdent(col), QuoteIdent(col+"_one")
	q := "ALTER TABLE " + QuoteIdent(schema) + "." + QuoteIdent(c.TableName) + " ADD COLUMN " + packed + " LONGBLOB NULL, ADD COLUMN " + scalar +
		" BINARY(32) GENERATED ALWAYS AS (IF(OCTET_LENGTH(" + packed + ")=32," + packed + ",NULL)) VIRTUAL, ADD INDEX " + scalar + " (" + scalar + ")"
	if _, err := db.ExecContext(ctx, q); err != nil {
		r.l.WarnContext(ctx, "Using full unique checks", "error", err)
		return
	}
	var updated *Collection
	var publishing bool
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		current, err := LockCollectionIndexes(ctx, tx, schema, c.TableName, true)
		if err != nil {
			return err
		}
		if current.UUID != c.UUID {
			return nil
		}
		for i := range current.Indexes {
			idx := &current.Indexes[i]
			if idx.Index != physical || idx.UniqueDigest != "" || !(idx.PrepareUnique || idx.ConvertedUnique) {
				continue
			}
			idx.UniqueDigest = col
			if err := backfillHashedIndexes(ctx, tx, schema, c.TableName, Indexes{*idx}); err != nil {
				return err
			}
			if err := storeCollectionIndexes(ctx, tx, schema, current); err != nil {
				return err
			}
			updated = current
			publishing = true
			break
		}
		return nil
	})
	if err != nil {
		r.l.WarnContext(ctx, "Unique lookup backfill failed", "error", err)
	}
	if !publishing {
		if err := dropUniqueDigest(ctx, db, schema, c.TableName, col); err != nil {
			r.l.WarnContext(ctx, "Failed to remove unused unique lookup", "error", err)
		}
	} else if err == nil {
		updated.RecordOrderColumn = c.RecordOrderColumn
		r.colls[schema][c.Name] = updated
	}
}

func dropUniqueDigest(ctx context.Context, db *fsql.DB, schema, table, col string) error {
	scalar := QuoteIdent(col + "_one")
	_, err := db.ExecContext(ctx, "ALTER TABLE "+QuoteIdent(schema)+"."+QuoteIdent(table)+" DROP INDEX "+scalar+", DROP COLUMN "+scalar+", DROP COLUMN "+QuoteIdent(col))
	return err
}
