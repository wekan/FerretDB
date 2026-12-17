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

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func modifyUniqueness(ctx context.Context, tx *fsql.Tx, table string, target *IndexInfo, change backends.IndexModification, old *backends.PreviousIndexOptions, modified *types.Document) error {
	if target.Unique {
		return nil
	}
	if target.Name == backends.DefaultIndexName || slices.ContainsFunc(target.Key, func(key IndexKeyPair) bool { return key.Hashed || key.Text || key.Plane2D || key.Sphere2D }) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "unique conversion requires a B-tree index")
	}
	if change.Unique {
		if !target.PrepareUnique {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Cannot make index unique with 'prepareUnique=false'. Run collMod to set it first.")
		}
		violations, truncated, err := uniqueViolations(ctx, tx, table, target)
		if err != nil {
			return err
		}
		old.Violations = violations
		old.ViolationsTruncated = truncated
		if change.DryRun || violations.Len() > 0 {
			return nil
		}
		target.PrepareUnique = false
		target.Unique = true
		target.ConvertedUnique = true
		old.Unique = true
		return nil
	}
	if target.PrepareUnique == *change.PrepareUnique {
		return nil
	}
	if *change.PrepareUnique {
		if err := prepareUniqueKeys(ctx, tx, table, *target); err != nil {
			return err
		}
	} else if err := dropUniqueSparseKeys(ctx, tx, table, []IndexInfo{*target}); err != nil {
		return err
	}
	previous := target.PrepareUnique
	old.PrepareUnique = &previous
	target.PrepareUnique = *change.PrepareUnique
	modified.Set("prepareUnique", target.PrepareUnique)
	return nil
}

// Existing owners get separate slots for each BSON key. New owners must
// reuse an occupied slot when one exists, so SQLite's UNIQUE constraint
// rejects the write. Updates retain unchanged keys, including old conflicts.
func prepareUniqueKeys(ctx context.Context, tx *fsql.Tx, table string, index IndexInfo) error {
	if err := validatePartialBTree(index); err != nil {
		return err
	}
	name := uniqueSparseName(table, index.Name)
	side := journalIdentifier(name)
	source := journalIdentifier(table)
	col := journalIdentifier(DefaultColumn)
	id := func(row string) string { return row + "." + col + "->" + LabelLiteral("_id") }
	fn := pool.UniqueKeysFunction
	if len(index.Collation) != 0 {
		if len(index.PartialFilterExpression) != 0 || slices.ContainsFunc(index.Key, func(k IndexKeyPair) bool { return k.Text || k.Plane2D || k.Sphere2D || k.Hashed }) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "collated uniqueness requires a regular B-tree index")
		}
		if _, err := pool.IndexCollator(string(index.Collation)); err != nil {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
		}
		fn = pool.CollatedKeysFunction
		if index.Sparse {
			fn = pool.CollatedSparseKeysFunction
		}
	} else if index.Sparse {
		fn = pool.SparseKeysFunction
	}
	keys := func(row string) string {
		value := row + "." + col
		expr := indexKeyExpression(fn, value, index.Key, index.Collation)
		if len(index.PartialFilterExpression) != 0 {
			filter := pool.PartialIndexFilter + "(json(" + value + "), " + LabelLiteral(string(index.PartialFilterExpression)) + ")"
			expr = "CASE WHEN " + filter + " THEN " + expr + " ELSE '[]' END"
		}
		return "json_each(" + expr + ") AS k"
	}
	insert := "INSERT INTO " + side + " (key,id,slot) SELECT DISTINCT k.value COLLATE " + indexbounds.KeyCollation + ", "
	put := insert + id("NEW") + ", COALESCE((SELECT slot FROM " + side + " WHERE key=k.value LIMIT 1)," + id("NEW") + ") FROM " + keys("NEW") + " WHERE NOT EXISTS (SELECT 1 FROM " + side + " WHERE id=" + id("NEW") + " AND key=k.value)"
	remove := "DELETE FROM " + side + " WHERE id=" + id("OLD")
	trigger := func(suffix, event, body string) string {
		return "CREATE TRIGGER " + journalIdentifier(name+suffix) + " " + event + " ON " + source + " BEGIN " + body + "; END"
	}
	slot := id("doc")
	if index.Unique {
		// Direct builds must reject conflicts even among existing documents.
		slot = "''"
	}
	for _, q := range []string{
		"CREATE TABLE " + side + " (key TEXT COLLATE " + indexbounds.KeyCollation + " NOT NULL, id TEXT NOT NULL, slot TEXT NOT NULL, PRIMARY KEY(id,key), UNIQUE(key,slot)) WITHOUT ROWID",
		insert + id("doc") + ", " + slot + " FROM " + source + " AS doc, " + keys("doc"),
		trigger("_insert", "AFTER INSERT", put),
		trigger("_update_new", "AFTER UPDATE OF "+col, remove+" AND key NOT IN (SELECT k.value FROM "+keys("NEW")+"); "+put),
		trigger("_delete", "AFTER DELETE", remove),
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			if pool.IsUniqueConstraint(err) {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert, "E11000 duplicate key error while building index "+index.Name)
			}
			return pool.MapIndexKeyError(err)
		}
	}
	return nil
}

// Fetch the original typed identifiers only for keys with multiple owners.
func uniqueViolations(ctx context.Context, tx *fsql.Tx, table string, index *IndexInfo) (*types.Array, bool, error) {
	side := journalIdentifier(uniqueSparseName(table, index.Name))
	col := "doc." + journalIdentifier(DefaultColumn)
	// The stored equality keys use an all-ascending prefix. Restore the
	// declared directions for the report without rewriting persisted keys.
	directions := make([]byte, len(index.Key))
	for i, part := range index.Key {
		directions[i] = '+'
		if part.Descending {
			directions[i] = '-'
		}
	}
	q := "SELECT dense_rank() OVER (ORDER BY (?1 || substr(s.key, ?2)) COLLATE " + indexbounds.KeyCollation +
		"), json(" + col + ") FROM " + side +
		" s LEFT JOIN " + journalIdentifier(table) + " doc ON s.id=(" + col + "->" + LabelLiteral("_id") +
		") WHERE s.key IN (SELECT key FROM " + side + " GROUP BY key HAVING COUNT(*)>1) ORDER BY 1,doc.rowid"
	rows, err := tx.QueryContext(ctx, q, string(directions), len(directions)+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	res := types.MakeArray(0)
	var ids *types.Array
	var last int64
	var size int64
	for rows.Next() {
		var group int64
		var raw []byte
		if err := rows.Scan(&group, &raw); err != nil {
			return nil, false, err
		}
		doc, err := sjson.UnmarshalFields(raw, []string{"_id"})
		if err != nil {
			return nil, false, err
		}
		id, err := doc.Get("_id")
		if err != nil {
			return nil, false, err
		}
		// Count the BSON element including its type and "_id" name, but
		// exclude the surrounding document's length and terminator.
		size += bson.DocumentSize(doc) - 5
		truncated := size > types.MaxDocumentLen/2
		if truncated && res.Len() > 0 {
			return res, true, nil
		}
		if group != last {
			ids = types.MakeArray(2)
			res.Append(must.NotFail(types.NewDocument("ids", ids)))
			last = group
		}
		ids.Append(id)
		// Even an oversized first ID must identify a conflict and prevent
		// conversion. Do not fetch any more records once over budget.
		if truncated {
			return res, true, nil
		}
	}
	return res, false, rows.Err()
}
