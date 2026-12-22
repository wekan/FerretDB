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
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func (index IndexInfo) hasUniqueKeys() bool {
	return index.PrepareUnique || index.ConvertedUnique || index.Unique && index.Sparse
}

// BeforeUpdate captures the keys the cleanup trigger will remove. Only
// unchanged tuples of this owner may retain a preexisting conflict.
func (w *WriteIndexes) BeforeUpdate(ctx context.Context, tx pgx.Tx, schema string, owner []byte) error {
	if w == nil {
		return nil
	}
	for _, idx := range w.sparse {
		if !idx.PrepareUnique {
			continue
		}
		if w.previous == nil {
			w.previous = make(map[string][]string)
		}
		side := pgx.Identifier{schema, uniqueSparseName(idx)}.Sanitize()
		rows, err := tx.Query(ctx, "SELECT key FROM "+side+" WHERE owner=$1", owner)
		if err != nil {
			return err
		}
		w.previous[idx.Name], err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
	}
	return nil
}

func (index IndexInfo) ordinaryBTree() bool {
	return !slices.ContainsFunc(index.Key, func(k IndexKeyPair) bool { return k.Text || k.Hashed || k.Plane2D || k.Sphere2D })
}

// Older catalogs may contain unchecked filters. Validate them before
// preparing the index even when the collection has no documents.
func (index IndexInfo) validatePartialIndex() error {
	if index.PartialFilterExpression == nil {
		return nil
	}
	return common.ValidatePartialFilter(nil, index.PartialFilterExpression)
}

func (index *IndexInfo) initializeCollation() error {
	if index.Collation == nil {
		return nil
	}
	if _, err := indexcollation.New(index.Collation); err != nil {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
	}
	index.CollationKeyVersion = indexcollation.CollationKeyVersion
	return nil
}

func (index IndexInfo) checkCollationVersion() error {
	if index.Collation != nil && index.CollationKeyVersion != indexcollation.CollationKeyVersion {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "rebuild index "+index.Name+" after collation key version change")
	}
	return nil
}

const recordIdentity = RecordIDColumn + " bigint GENERATED ALWAYS AS IDENTITY"

// Older tables lack stable record numbers. Install them once, in current
// heap order. Avoid the exclusive ALTER lock when the column already exists.
func ensureRecordIdentity(ctx context.Context, tx pgx.Tx, source string) error {
	var present bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_catalog.pg_attribute
 WHERE attrelid=$1::regclass AND attname=$2 AND NOT attisdropped)`, source, RecordIDColumn).Scan(&present); err != nil {
		return err
	}
	if present {
		return nil
	}
	_, err := tx.Exec(ctx, "ALTER TABLE "+source+" ADD COLUMN "+recordIdentity)
	return err
}

func modifyUnique(ctx context.Context, tx pgx.Tx, schema, table string, target *IndexInfo, change backends.IndexModification, old *backends.PreviousIndexOptions, modified *types.Document) error {
	if target.Unique {
		return nil
	}
	if target.Name == backends.DefaultIndexName || !target.ordinaryBTree() {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "unique conversion requires a B-tree")
	}
	if change.PrepareUnique != nil && *change.PrepareUnique {
		if err := target.validatePartialIndex(); err != nil {
			return err
		}
	}
	source := pgx.Identifier{schema, table}.Sanitize()
	if _, err := tx.Exec(ctx, "LOCK TABLE "+source+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	if change.Unique {
		if !target.PrepareUnique {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Run collMod with prepareUnique=true first.")
		}
		if err := target.checkCollationVersion(); err != nil {
			return err
		}
		if err := reportConflicts(ctx, tx, schema, source, *target, old); err != nil {
			return err
		}
		if change.DryRun || old.Violations.Len() > 0 {
			return nil
		}
		target.PrepareUnique = false
		target.Unique = true
		target.ConvertedUnique = true
		old.Unique = true
		modified.Set("unique", true)
		return nil
	}
	if target.PrepareUnique == *change.PrepareUnique {
		return nil
	}
	previous := target.PrepareUnique
	old.PrepareUnique = &previous
	if previous {
		if err := dropUniqueSparseKeys(ctx, tx, schema, Indexes{*target}); err != nil {
			return err
		}
		target.PrepareUnique = false
		target.CollationKeyVersion = ""
	} else {
		if err := ensureRecordIdentity(ctx, tx, source); err != nil {
			return err
		}
		if err := target.initializeCollation(); err != nil {
			return err
		}
		target.PrepareUnique = true
		if err := createUniqueSparseKeys(ctx, tx, schema, table, *target); err != nil {
			return err
		}
	}
	modified.Set("prepareUnique", target.PrepareUnique)
	return nil
}

func reportConflicts(ctx context.Context, tx pgx.Tx, schema, source string, index IndexInfo, old *backends.PreviousIndexOptions) error {
	side := pgx.Identifier{schema, uniqueSparseName(index)}.Sanitize()
	q := "SELECT k.key,d." + DefaultColumn + " FROM " + side + " k JOIN " + source + " d ON k.owner=(d." + IDColumn + ") WHERE k.fingerprint IN (SELECT fingerprint FROM " + side + " GROUP BY fingerprint HAVING COUNT(*)>1) ORDER BY d." + RecordIDColumn
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	directions := []byte(strings.Repeat("+", len(index.Key)))
	for i, k := range index.Key {
		if k.Descending {
			directions[i] = '-'
		}
	}
	var owners indexbounds.ConflictSorter
	defer owners.Close()
	for rows.Next() {
		var raw []byte
		var key string
		if err := rows.Scan(&key, &raw); err != nil {
			return err
		}
		doc, err := sjson.UnmarshalFields(raw, []string{"_id"})
		if err != nil {
			return err
		}
		if err := owners.Add(ctx, string(directions)+key[len(directions):], must.NotFail(doc.Get("_id"))); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return owners.Report(ctx, old)
}
