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
	"crypto/sha256"
	"fmt"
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
)

func uniqueSparseName(index IndexInfo) string {
	digest := sha256.Sum256([]byte(index.PgIndex))
	return fmt.Sprintf("%ssparse_u_%x", backends.ReservedPrefix, digest[:16])
}

func createUniqueSparseKeys(ctx context.Context, tx pgx.Tx, schema, table string, index IndexInfo) error {
	name := uniqueSparseName(index)
	side := pgx.Identifier{schema, name}.Sanitize()
	source := pgx.Identifier{schema, table}.Sanitize()
	function := pgx.Identifier{schema, name + "_cleanup"}.Sanitize()
	statements := []string{
		"CREATE TABLE " + side + " (fingerprint bytea NOT NULL, owner jsonb NOT NULL, key text NOT NULL)",
		"CREATE INDEX " + pgx.Identifier{name + "_key"}.Sanitize() + " ON " + side + " (fingerprint)",
		ownerIndexSQL(schema, name),
		fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql SET search_path = pg_catalog AS $fn$
		BEGIN
			DELETE FROM %s WHERE owner = OLD.%s;
			RETURN OLD;
		END;
		$fn$`, function, side, IDColumn),
		fmt.Sprintf("CREATE TRIGGER %s AFTER UPDATE OF %s OR DELETE ON %s FOR EACH ROW EXECUTE FUNCTION %s()",
			pgx.Identifier{name}.Sanitize(), DefaultColumn, source, function),
	}
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return backfillUniqueKeys(ctx, tx, schema, source, index)
}

// Only versioned key tables can be upgraded automatically. Legacy binary
// constraints may have a different physical layout.
func needsCollationUpgrade(index IndexInfo) bool {
	return index.hasUniqueKeys() && index.Collation != nil && index.CollationKeyVersion != "" && index.CollationKeyVersion != indexcollation.CollationKeyVersion
}

func legacySecondaryUnique(index IndexInfo) bool {
	return index.Unique && !index.hasUniqueKeys() && index.Name != backends.DefaultIndexName &&
		index.Collation == nil && index.PartialFilterExpression == nil && index.ordinaryBTree()
}

func needsKeyUpgrade(index IndexInfo) bool {
	return legacySecondaryUnique(index) || needsCollationUpgrade(index)
}

func (r *Registry) upgradeIndexKeys(ctx context.Context, tx pgx.Tx, schema string, c *Collection) error {
	if !slices.ContainsFunc(c.Indexes, needsKeyUpgrade) {
		return nil
	}
	source := pgx.Identifier{schema, c.TableName}.Sanitize()
	if _, err := tx.Exec(ctx, "LOCK TABLE "+source+" IN SHARE ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	for i := range c.Indexes {
		index := &c.Indexes[i]
		if legacySecondaryUnique(*index) {
			// Validate and populate the new constraint before replacing the
			// SQL-only unique index with its ordinary read index.
			index.ConvertedUnique = true
			if err := createUniqueSparseKeys(ctx, tx, schema, c.TableName, *index); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "DROP INDEX "+pgx.Identifier{schema, index.PgIndex}.Sanitize()); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, r.indexCreateSQL(schema, c.TableName, *index)); err != nil {
				return err
			}
			continue
		}
		if !needsCollationUpgrade(*index) {
			continue
		}
		if err := index.initializeCollation(); err != nil {
			return err
		}
		side := pgx.Identifier{schema, uniqueSparseName(*index)}.Sanitize()
		if _, err := tx.Exec(ctx, "TRUNCATE TABLE "+side); err != nil {
			return err
		}
		if err := backfillUniqueKeys(ctx, tx, schema, source, *index); err != nil {
			return err
		}
	}
	return writeCollectionIndexMetadata(ctx, tx, schema, c)
}

// The caller holds a lock against writes. Fetch bounded batches so we can
// populate the side table on the same connection.
func backfillUniqueKeys(ctx context.Context, tx pgx.Tx, schema, source string, index IndexInfo) error {
	if _, err := tx.Exec(ctx, "DECLARE sparse_backfill NO SCROLL CURSOR FOR SELECT "+DefaultColumn+" FROM "+source); err != nil {
		return err
	}
	for {
		rows, err := tx.Query(ctx, "FETCH FORWARD 128 FROM sparse_backfill")
		if err != nil {
			return err
		}
		batch, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			return err
		}
		if len(batch) == 0 {
			break
		}
		for _, raw := range batch {
			doc, err := sjson.Unmarshal(raw)
			if err != nil {
				return err
			}
			if err = writeUniqueKeys(ctx, tx, schema, Indexes{index}, doc, nil, index.PrepareUnique); err != nil {
				if backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert,
						fmt.Sprintf("E11000 duplicate key error while building index %q", index.Name))
				}
				return err
			}
		}
	}
	_, err := tx.Exec(ctx, "CLOSE sparse_backfill")
	return err
}

// writeUniqueKeys records a document's keys while its collection's
// transaction lock prevents concurrent conflicting inserts or updates.
func writeUniqueKeys(ctx context.Context, tx pgx.Tx, schema string, indexes Indexes, doc *types.Document, previous map[string][]string, backfill bool) error {
	if len(indexes) == 0 {
		return nil
	}
	id, err := doc.Get("_id")
	if err != nil {
		return err
	}
	owner, err := sjson.MarshalSingleValue(id)
	if err != nil {
		return err
	}
	for _, index := range indexes {
		var transform func(any) any
		if index.Collation != nil {
			c, err := indexcollation.New(index.Collation)
			if err != nil {
				return err
			}
			transform = c.Transform()
		}
		if filter := index.PartialFilterExpression; filter != nil {
			var matched bool
			if transform != nil && common.FilterUsesStringComparison(filter) {
				matched, err = indexcollation.MatchFilter(doc, filter.DeepCopy(), transform)
			} else {
				matched, err = common.FilterDocumentContext(ctx, doc, filter)
			}
			if err != nil {
				return err
			}
			if !matched {
				continue
			}
		}
		paths := make([][]string, len(index.Key))
		for i, key := range index.Key {
			paths[i] = strings.Split(key.Field, ".")
		}
		keyDoc := doc
		if transform != nil {
			keyDoc = transform(doc.DeepCopy()).(*types.Document)
		}
		keys, err := indexbounds.UniqueFingerprints(keyDoc, paths, index.Sparse)
		if err != nil {
			return err
		}
		side := pgx.Identifier{schema, uniqueSparseName(index)}.Sanitize()
		for _, key := range keys {
			if !backfill && !slices.ContainsFunc(previous[index.Name], func(prior string) bool { return indexbounds.CompareEncodedKeys(key.Key, prior) == 0 }) {
				rows, err := tx.Query(ctx, "SELECT key FROM "+side+" WHERE fingerprint = $1", key.Hash[:])
				if err != nil {
					return err
				}
				matches, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					return err
				}
				for _, existing := range matches {
					if indexbounds.CompareEncodedKeys(key.Key, existing) == 0 {
						return backends.NewError(backends.ErrorCodeInsertDuplicateID, fmt.Errorf("duplicate key for index %q", index.Name))
					}
				}
			}
			if _, err := tx.Exec(ctx, "INSERT INTO "+side+" VALUES ($1, $2, $3)", key.Hash[:], string(owner), key.Key); err != nil {
				return err
			}
		}
	}
	return nil
}

func dropUniqueSparseKeys(ctx context.Context, exec indexExecutor, schema string, indexes Indexes) error {
	for _, index := range indexes {
		if !index.hasUniqueKeys() {
			continue
		}
		name := uniqueSparseName(index)
		function := pgx.Identifier{schema, name + "_cleanup"}.Sanitize()
		if _, err := exec.Exec(ctx, "DROP FUNCTION IF EXISTS "+function+"() CASCADE"); err != nil {
			return err
		}
		side := pgx.Identifier{schema, name}.Sanitize()
		if _, err := exec.Exec(ctx, "DROP TABLE IF EXISTS "+side); err != nil {
			return err
		}
	}
	return nil
}
