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

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

func indexValidationPaths(index IndexInfo) [][]string {
	if index.PartialFilterExpression != nil || len(index.Key) == 0 {
		return nil
	}
	paths := make([][]string, len(index.Key))
	check := len(paths) > 1
	for i, key := range index.Key {
		if key.Hashed || key.Plane2D || key.Sphere2D {
			return nil
		}
		paths[i] = strings.Split(key.Field, ".")
		if !check {
			for _, part := range paths[i][1:] {
				if _, ok := backends.NumericIndexPosition(part); ok {
					check = true
					break
				}
			}
		}
	}
	if !check {
		return nil
	}
	return paths
}

func validateIndexDocument(doc *types.Document, paths [][]string) error {
	err := indexbounds.ValidateCompoundPaths(doc, paths)
	switch {
	case errors.Is(err, backends.ErrParallelIndexArrays):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotIndexParallelArrays, err.Error())
	case errors.Is(err, backends.ErrIndexBoundsAmbiguousPath):
		return handlererrors.NewCommandErrorMsg(16746, err.Error())
	default:
		return err
	}
}

// ValidateWriteIndexKeys pins the table before reading the current indexes.
// CREATE INDEX validates with a conflicting table lock, so the two checks
// remain consistent across processes sharing the same PostgreSQL database.
func ValidateWriteIndexKeys(ctx context.Context, tx pgx.Tx, dbName string, collection *Collection, docs []*types.Document) error {
	table := pgx.Identifier{dbName, collection.TableName}.Sanitize()
	if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN ROW EXCLUSIVE MODE"); err != nil {
		return err
	}
	current := *collection
	if err := readCollectionInTransaction(ctx, tx, dbName, &current); err != nil {
		return err
	}
	for _, index := range current.Indexes {
		paths := indexValidationPaths(index)
		if len(paths) == 0 {
			continue
		}
		for _, doc := range docs {
			if err := validateIndexDocument(doc, paths); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateExistingIndexKeys(ctx context.Context, tx pgx.Tx, dbName string, c *Collection, indexes []IndexInfo) error {
	var checks [][][]string
	var roots []string
	for _, index := range indexes {
		if slices.ContainsFunc(c.Indexes, func(existing IndexInfo) bool { return index.Name == existing.Name }) {
			continue
		}
		paths := indexValidationPaths(index)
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
	table := pgx.Identifier{dbName, c.TableName}.Sanitize()
	if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN SHARE MODE"); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, fmt.Sprintf("SELECT %s FROM %s", DefaultColumn, table))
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
			if err := validateIndexDocument(doc, paths); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}
