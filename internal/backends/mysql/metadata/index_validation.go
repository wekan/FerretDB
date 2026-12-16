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
