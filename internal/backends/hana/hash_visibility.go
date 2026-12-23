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

package hana

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const hiddenHashCatalog = backends.ReservedPrefix + "hidden_hash_indexes"

type hashIndex struct {
	info backends.IndexInfo
	oid  int64
}

type hashReader interface {
	QueryContext(context.Context, string, ...any) (*fsql.Rows, error)
}

// Bind visibility to the physical index, never just its reusable name.
func hashIndexes(ctx context.Context, db hashReader, schema, collection, owner string) ([]hashIndex, error) {
	hidden := map[int64]bool{}
	rows, err := db.QueryContext(ctx, fmt.Sprintf(`SELECT "oid" FROM %q.%q WHERE "owner" = ?`, schema, hiddenHashCatalog), owner)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var oid int64
			if err := rows.Scan(&oid); err != nil {
				return nil, err
			}
			hidden[oid] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	} else if !hanaErrorCollectionNotExist(err) {
		return nil, err
	}
	rows, err = db.QueryContext(ctx, `SELECT idx.INDEX_NAME, idx.COLUMN_NAME, idx.ASCENDING_ORDER, idx.INDEX_OID
 FROM INDEX_COLUMNS idx JOIN M_TABLES tbl ON idx.SCHEMA_NAME = tbl.SCHEMA_NAME AND idx.TABLE_NAME = tbl.TABLE_NAME
 WHERE idx.SCHEMA_NAME = ? AND idx.TABLE_NAME = ? AND tbl.TABLE_TYPE = 'COLLECTION'`, schema, collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []hashIndex
	for rows.Next() {
		var name, field string
		var ascending bool
		var oid int64
		if err := rows.Scan(&name, &field, &ascending, &oid); err != nil {
			return nil, err
		}
		info := backends.IndexInfo{Name: removeIndexNamePrefix(name, collection), Unique: true, Key: []backends.IndexKeyPair{{Field: field, Descending: !ascending}}, Hidden: hidden[oid]}
		result = append(result, hashIndex{info, oid})
	}
	return result, rows.Err()
}

func selectHashIndex(indexes []hashIndex, change backends.IndexModification) (hashIndex, error) {
	var found *hashIndex
	for i := range indexes {
		idx := &indexes[i]
		if change.Name != "" && idx.info.Name != change.Name || change.Name == "" && !slices.Equal(idx.info.Key, change.Key) {
			continue
		}
		if idx.info.Name == backends.DefaultIndexName || len(idx.info.Key) == 1 && idx.info.Key[0].Field == "_id" {
			return hashIndex{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "cannot hide the _id index")
		}
		if found != nil {
			return hashIndex{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "ambiguous index key pattern")
		}
		found = idx
	}
	if found == nil {
		return hashIndex{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "cannot find index to modify")
	}
	return *found, nil
}

func ensureHashCatalog(ctx context.Context, db *fsql.DB, schema string) error {
	_, err := db.ExecContext(ctx, fmt.Sprintf(`CREATE COLUMN TABLE %q.%q ("owner" NVARCHAR(36), "oid" BIGINT, PRIMARY KEY ("owner","oid"))`, schema, hiddenHashCatalog))
	if err != nil && !errors.Is(getHanaErrorIfExists(err), ErrCollectionAlreadyExist) {
		return err
	}
	return nil
}

func modifyHashVisibility(ctx context.Context, hdb *fsql.DB, schema, name, owner string, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	table := fmt.Sprintf("%q.%q", schema, hiddenHashCatalog)
	old := new(backends.PreviousIndexOptions)
	err := hdb.InTransaction(ctx, func(tx *fsql.Tx) error {
		// Serialize the absent-row case as well as updates to existing flags.
		if _, err := tx.ExecContext(ctx, "LOCK TABLE "+table+" IN EXCLUSIVE MODE"); err != nil {
			return err
		}
		return editHashVisibility(ctx, tx, schema, name, owner, change, old)
	})
	if err != nil {
		return nil, err
	}
	return old, nil
}

func removeHashVisibility(ctx context.Context, db *fsql.DB, schema, owner string, oid *int64) error {
	query := fmt.Sprintf(`DELETE FROM %q.%q WHERE "owner" = ?`, schema, hiddenHashCatalog)
	args := []any{owner}
	if oid != nil {
		query += ` AND "oid" = ?`
		args = append(args, *oid)
	}
	_, err := db.ExecContext(ctx, query, args...)
	if hanaErrorCollectionNotExist(err) {
		return nil
	}
	return err
}

func editHashVisibility(ctx context.Context, tx *fsql.Tx, schema, name, owner string, change backends.IndexModification, old *backends.PreviousIndexOptions) error {
	table := fmt.Sprintf("%q.%q", schema, hiddenHashCatalog)
	indexes, err := hashIndexes(ctx, tx, schema, name, owner)
	if err != nil {
		return err
	}
	idx, err := selectHashIndex(indexes, change)
	if err != nil {
		return err
	}
	if idx.info.Hidden == *change.Hidden {
		return nil
	}
	old.Hidden = &idx.info.Hidden
	query := `DELETE FROM ` + table + ` WHERE "owner" = ? AND "oid" = ?`
	if *change.Hidden {
		query = `INSERT INTO ` + table + ` ("owner","oid") VALUES (?,?)`
	}
	_, err = tx.ExecContext(ctx, query, owner, idx.oid)
	return err
}
