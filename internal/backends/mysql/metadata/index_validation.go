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
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/must"

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

// ValidateWriteIndexKeys checks documents against the indexes read under the
// shared catalog lock that the writer holds until the transaction ends.
func ValidateWriteIndexKeys(indexes Indexes, docs []*types.Document) error {
	for _, index := range indexes {
		paths := indexbounds.ValidationPaths(index.BackendInfo())
		if len(paths) == 0 {
			continue
		}
		for _, doc := range docs {
			if err := indexbounds.ValidateDocument(doc, paths); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateExistingIndexKeys checks pending indexes while their collection's
// catalog row is locked exclusively. Concurrent writers must wait until the
// validation and catalog publication finish.
func validateExistingIndexKeys(ctx context.Context, tx *fsql.Tx, db, table string, indexes Indexes) error {
	var checks [][][]string
	var roots []string
	for _, index := range indexes {
		paths := indexbounds.ValidationPaths(index.BackendInfo())
		if len(paths) == 0 {
			continue
		}
		checks = append(checks, paths)
		for _, path := range paths {
			roots = append(roots, path[0])
		}
	}
	if len(checks) == 0 {
		return nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+DefaultColumn+" FROM "+QuoteIdent(db)+"."+QuoteIdent(table))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		doc, err := sjson.UnmarshalFields(raw, roots)
		if err != nil {
			return err
		}
		for _, paths := range checks {
			if err := indexbounds.ValidateDocument(doc, paths); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}

// HasManagedUniqueIndex reports whether writes need the exclusive catalog lock
// used to serialize BSON uniqueness checks.
func HasManagedUniqueIndex(indexes Indexes) bool {
	return slices.ContainsFunc(indexes, func(index IndexInfo) bool {
		return index.PrepareUnique || index.ConvertedUnique || index.Unique && index.Sparse
	})
}

// InIndexWriteTransaction keeps the catalog stable while a document is written.
// Regular writes keep their shared lock. Restart with an exclusive lock before
// checking sparse uniqueness or recording a potentially multikey prefix.
func InIndexWriteTransaction(ctx context.Context, db *fsql.DB, schema, table string, docs []*types.Document, exclusiveIDs bool, write func(*fsql.Tx, *Collection) error) error {
	retry := errors.New("index maintenance requires exclusive write lock")
	run := func(exclusive bool) error {
		return db.InTransaction(ctx, func(tx *fsql.Tx) error {
			current, err := LockCollectionIndexes(ctx, tx, schema, table, exclusive)
			if err != nil {
				return err
			}
			if !exclusive && (HasManagedUniqueIndex(current.Indexes) || maySetGeoHistory(current.Indexes, docs)) {
				return retry
			}
			return write(tx, current)
		})
	}
	err := run(exclusiveIDs || fsql.HasTransaction(ctx))
	if err == retry {
		return run(true)
	}
	return err
}

// ValidateManagedUniqueKeys checks BSON keys against the current collection
// before publication or a write. The caller holds its exclusive catalog lock.
// Writes retain only the incoming keys; index builds retain all distinct keys.
func ValidateManagedUniqueKeys(ctx context.Context, tx *fsql.Tx, schema, table string, indexes Indexes, incoming []*types.Document, replacedIDs []any) error {
	if !HasManagedUniqueIndex(indexes) {
		return nil
	}
	replaced := make(map[string]bool, len(replacedIDs))
	for _, id := range replacedIDs {
		raw, err := sjson.MarshalSingleValue(id)
		if err != nil {
			return err
		}
		replaced[string(raw)] = true
	}
	for _, index := range indexes {
		if index.PrepareUnique || index.ConvertedUnique {
			if err := validateManagedUnique(ctx, tx, schema, table, index, incoming, replacedIDs, replaced); err != nil {
				return err
			}
		} else if index.Unique && index.Sparse {
			if err := checkUniqueSparseIndex(ctx, tx, schema, table, index, incoming, replaced); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkUniqueSparseIndex(ctx context.Context, tx *fsql.Tx, schema, table string, index IndexInfo, incoming []*types.Document, replaced map[string]bool) error {
	paths := make([][]string, len(index.Key))
	roots := []string{"_id"}
	for i, key := range index.Key {
		paths[i] = strings.Split(key.Field, ".")
		roots = append(roots, paths[i][0])
	}
	known := map[[32]byte][]string{}
	check := func(doc *types.Document, remember bool) error {
		keys, err := indexbounds.SparseFingerprints(doc, paths)
		if err != nil {
			return err
		}
		for _, key := range keys {
			for _, prior := range known[key.Hash] {
				if indexbounds.CompareEncodedKeys(key.Key, prior) == 0 {
					return backends.NewError(backends.ErrorCodeInsertDuplicateID, fmt.Errorf("E11000 duplicate key error for index %q", index.Name))
				}
			}
			if remember {
				known[key.Hash] = append(known[key.Hash], key.Key)
			}
		}
		return nil
	}
	for _, doc := range incoming {
		if err := check(doc, true); err != nil {
			return err
		}
	}
	if incoming != nil && len(known) == 0 {
		return nil
	}
	// A locking read sees the newest committed data even inside an existing
	// transaction with an older consistent-read snapshot.
	query := "SELECT " + DefaultColumn + " FROM " + QuoteIdent(schema) + "." + QuoteIdent(table)
	if index.SparseColumn != "" {
		query += " FORCE INDEX (" + QuoteIdent(index.Index) + ") WHERE " + QuoteIdent(index.SparseColumn) + " = 1"
	}
	scan := func(predicate string, args []any) error {
		rows, err := tx.QueryContext(ctx, query+predicate+" LOCK IN SHARE MODE", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			doc, err := sjson.UnmarshalFields(raw, roots)
			if err != nil {
				return err
			}
			if len(replaced) != 0 {
				id, err := sjson.MarshalSingleValue(must.NotFail(doc.Get("_id")))
				if err != nil {
					return err
				}
				if replaced[string(id)] {
					continue
				}
			}
			if err := check(doc, incoming == nil); err != nil {
				return err
			}
		}
		return rows.Err()
	}

	if !index.sparseDigest() || incoming == nil {
		return scan("", nil)
	}
	if index.multiDigest() {
		return scanMultiDigests(QuoteIdent(index.HashedColumn()+"_one"), QuoteIdent(index.HashedColumn()), known, scan)
	}
	return scanSparseDigests(QuoteIdent(index.HashedColumn()), known, scan)
}

// scanSparseDigests bounds SQL parameter counts without splitting the BSON
// comparison set. The first query also reads all members without a digest,
// so multikey rows are compared against every incoming key exactly once.
func scanSparseDigests(col string, known map[[32]byte][]string, scan func(string, []any) error) error {
	extra := col + " IS NULL OR "
	return digestBatches(known, func(args []any) error {
		predicate := " AND (" + extra + col + " IN (" + strings.Repeat("?,", len(args)-1) + "?))"
		extra = ""
		return scan(predicate, args)
	})
}

func digestBatches[T any](known map[[32]byte]T, flush func([]any) error) error {
	const limit = 1024
	args := make([]any, 0, min(limit, len(known)))
	for hash := range known {
		args = append(args, hash[:])
		if len(args) == limit {
			if err := flush(args); err != nil {
				return err
			}
			args = args[:0]
		}
	}
	if len(args) == 0 {
		return nil
	}
	return flush(args)
}

// scanMultiDigests keeps scalar lookups indexed and searches the packed
// fingerprints of multikey rows in SQL. An unaligned match or collision
// only adds a candidate. The full BSON comparison decides uniqueness.
func scanMultiDigests[T any](scalar, packed string, known map[[32]byte]T, scan func(string, []any) error) error {
	return digestBatches(known, func(args []any) error {
		n := len(args)
		member := "LOCATE(CAST(? AS BINARY), " + packed + ") > 0"
		predicate := " AND (" + scalar + " IN (" + strings.Repeat("?,", n-1) + "?) OR (" + scalar + " IS NULL AND (" + packed + " IS NULL OR " + strings.Repeat(member+" OR ", n-1) + member + ")))"
		return scan(predicate, append(args, args...))
	})
}
