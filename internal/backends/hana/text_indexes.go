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
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/SAP/go-hdb/driver"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const textIndexCatalogName = backends.ReservedPrefix + "text_indexes"

type textIndexDefinition struct {
	Name    string
	Key     []backends.IndexKeyPair
	Options *backends.TextIndexOptions
	Hidden  bool
}

func (def textIndexDefinition) indexInfo() backends.IndexInfo {
	return backends.IndexInfo{Name: def.Name, Key: def.Key, TextOptions: def.Options, Hidden: def.Hidden}
}

func textIndexOwner(ctx context.Context, hdb *fsql.DB, schema, collection string) (string, error) {
	db := database{hdb: hdb, name: schema}
	result, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: collection})
	if err != nil {
		return "", err
	}
	if len(result.Collections) == 0 {
		return "", nil
	}
	return result.Collections[0].UUID, nil
}

func readTextIndex(ctx context.Context, hdb *fsql.DB, schema, owner string) (*backends.IndexInfo, error) {
	query := fmt.Sprintf(`SELECT "definition" FROM %q.%q WHERE "owner" = ?`, schema, textIndexCatalogName)
	var raw bytes.Buffer
	if err := hdb.QueryRowContext(ctx, query, owner).Scan(driver.NewLob(nil, &raw)); err != nil {
		if errors.Is(err, sql.ErrNoRows) || hanaErrorCollectionNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var def textIndexDefinition
	if err := json.Unmarshal(raw.Bytes(), &def); err != nil {
		return nil, err
	}
	info := def.indexInfo()
	return &info, nil
}

func storeTextIndex(ctx context.Context, hdb *fsql.DB, schema, owner string, index backends.IndexInfo) error {
	table := fmt.Sprintf("%q.%q", schema, textIndexCatalogName)
	ddl := fmt.Sprintf(`CREATE COLUMN TABLE %s ("owner" NVARCHAR(36) PRIMARY KEY, "definition" BLOB NOT NULL)`, table)
	if _, err := hdb.ExecContext(ctx, ddl); err != nil && !errors.Is(getHanaErrorIfExists(err), ErrCollectionAlreadyExist) {
		return err
	}
	def := textIndexDefinition{Name: index.Name, Key: index.Key, Options: index.TextOptions, Hidden: index.Hidden}
	raw, err := json.Marshal(def)
	if err != nil {
		return err
	}
	query := fmt.Sprintf(`INSERT INTO %s ("owner", "definition") VALUES (?, ?)`, table)
	return hdb.InTransaction(ctx, func(tx *fsql.Tx) error {
		_, err := tx.ExecContext(ctx, query, owner, driver.NewLob(bytes.NewReader(raw), nil))
		return err
	})
}

func removeTextIndex(ctx context.Context, hdb *fsql.DB, schema, owner string) error {
	query := fmt.Sprintf(`DELETE FROM %q.%q WHERE "owner" = ?`, schema, textIndexCatalogName)
	_, err := hdb.ExecContext(ctx, query, owner)
	if hanaErrorCollectionNotExist(err) {
		return nil
	}
	return err
}

// ModifyIndex changes the logical text index. Physical hash indexes are
// managed by DocStore and cannot be hidden by editing the text catalog.
func (c *collection) ModifyIndex(ctx context.Context, change backends.IndexModification) (*backends.PreviousIndexOptions, error) {
	if change.SetExpiration {
		return nil, backends.ErrIndexExpirationUnsupported
	}
	if change.Validation != (backends.ValidationOptions{}) {
		return nil, backends.ErrValidationUnsupported
	}
	if change.Images != nil {
		return nil, backends.ErrChangeJournalUnsupported
	}
	if change.Hidden == nil {
		return nil, backends.ErrIndexVisibilityUnsupported
	}
	owner, err := textIndexOwner(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, err
	}
	if owner == "" {
		return nil, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	table := fmt.Sprintf("%q.%q", c.database, textIndexCatalogName)
	var old *backends.PreviousIndexOptions
	err = c.hdb.InTransaction(ctx, func(tx *fsql.Tx) error {
		// Lock the owner row before checking the selector so a concurrent
		// drop and recreate cannot receive the earlier definition.
		var raw bytes.Buffer
		query := `SELECT "definition" FROM ` + table + ` WHERE "owner" = ? FOR UPDATE`
		if err := tx.QueryRowContext(ctx, query, owner).Scan(driver.NewLob(nil, &raw)); err != nil {
			if errors.Is(err, sql.ErrNoRows) || hanaErrorCollectionNotExist(err) {
				return backends.ErrIndexVisibilityUnsupported
			}
			return err
		}
		updated, previous, err := editTextVisibility(raw.Bytes(), change)
		if err != nil {
			return err
		}
		old = previous
		if updated == nil {
			return nil
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+table+` SET "definition" = ? WHERE "owner" = ?`, driver.NewLob(bytes.NewReader(updated), nil), owner)
		return err
	})
	if errors.Is(err, backends.ErrIndexVisibilityUnsupported) {
		// A selector absent from the text catalog may name a native index.
		listed, listErr := listExistingIndexes(ctx, c.hdb, c.database, c.name, false)
		if listErr != nil {
			return nil, listErr
		}
		return nil, visibilitySelectorError(listed.Indexes, change)
	}
	if err != nil {
		return nil, err
	}
	return old, nil
}

func editTextVisibility(raw []byte, change backends.IndexModification) ([]byte, *backends.PreviousIndexOptions, error) {
	var def textIndexDefinition
	if err := json.Unmarshal(raw, &def); err != nil {
		return nil, nil, err
	}
	if change.Name != "" && change.Name != def.Name || change.Name == "" && !slices.Equal(change.Key, def.Key) {
		return nil, nil, backends.ErrIndexVisibilityUnsupported
	}
	if def.Hidden == *change.Hidden {
		return nil, new(backends.PreviousIndexOptions), nil
	}
	previous := def.Hidden
	def.Hidden = *change.Hidden
	updated, err := json.Marshal(def)
	return updated, &backends.PreviousIndexOptions{Hidden: &previous}, err
}

func visibilitySelectorError(indexes []backends.IndexInfo, change backends.IndexModification) error {
	for _, index := range indexes {
		if change.Name != "" && index.Name == change.Name || change.Name == "" && slices.Equal(index.Key, change.Key) {
			if index.Name == backends.DefaultIndexName {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "cannot hide the _id index")
			}
			return backends.ErrIndexVisibilityUnsupported
		}
	}
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexNotFound, "cannot find index to modify")
}
