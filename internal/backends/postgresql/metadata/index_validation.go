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

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// PrepareWriteIndexKeys pins the table before reading the current indexes.
// CREATE INDEX validates with a conflicting table lock, so the two checks
// remain consistent across processes sharing the same PostgreSQL database.
func PrepareWriteIndexKeys(ctx context.Context, tx pgx.Tx, dbName string, collection *Collection, docs []*types.Document) (*WriteIndexes, error) {
	if err := checkLargeIDs(ctx, tx, dbName, collection, docs); err != nil {
		return nil, err
	}
	table := pgx.Identifier{dbName, collection.TableName}.Sanitize()
	if _, err := tx.Exec(ctx, "LOCK TABLE "+table+" IN ROW EXCLUSIVE MODE"); err != nil {
		return nil, err
	}
	current := *collection
	_, explicit := ctx.Value(catalogKey{}).(*TransactionCatalog)
	if err := readCatalogRow(ctx, tx, dbName, &current, explicit); err != nil {
		return nil, err
	}
	work := &WriteIndexes{Validation: current.Validation}
	for _, index := range current.Indexes {
		if index.hasUniqueKeys() {
			if err := index.checkCollationVersion(); err != nil {
				return nil, err
			}
			work.sparse = append(work.sparse, index)
		}
		if side := geoHistoryTable(dbName, index); side != "" {
			check, err := common.NewGeoExpressionIndex(index.BackendInfo())
			if err != nil {
				return nil, err
			}
			work.geo = append(work.geo, geoWrite{side, check})
		}
		paths := indexbounds.ValidationPaths(index.BackendInfo())
		if len(paths) == 0 {
			continue
		}
		for _, doc := range docs {
			if err := indexbounds.ValidateDocument(doc, paths); err != nil {
				return nil, err
			}
		}
	}
	if len(work.sparse) != 0 {
		// Serialize key checks across all writers for this collection. The
		// write transaction uses READ COMMITTED so checks see earlier commits.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", table); err != nil {
			return nil, err
		}
	}
	return work, nil
}

func validateExistingIndexKeys(ctx context.Context, tx pgx.Tx, dbName string, c *Collection, indexes []IndexInfo) error {
	var checks [][][]string
	var roots []string
	for _, index := range indexes {
		if slices.ContainsFunc(c.Indexes, func(existing IndexInfo) bool { return index.Name == existing.Name }) {
			continue
		}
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
			if err := indexbounds.ValidateDocument(doc, paths); err != nil {
				return err
			}
		}
	}
	return rows.Err()
}
