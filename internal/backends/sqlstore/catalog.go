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

package sqlstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/SAP/go-hdb/driver"
	"github.com/google/uuid"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/nakagami/firebirdsql"
	"github.com/sijms/go-ora/v2/network"
)

// catalog manages logical database and collection names in a SQL schema.
type catalog struct {
	db      catalogExecutor
	dialect Dialect
}

type catalogExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type collectionOptions struct {
	Validation      backends.ValidationOptions `json:",omitzero"`
	UUID            string
	CappedSize      int64
	CappedDocuments int64
}

func (c catalog) databases(ctx context.Context, name string) ([]backends.DatabaseInfo, error) {
	query := "SELECT database_name FROM ferret_databases"
	var args []any
	if name != "" {
		query += " WHERE database_name = " + c.dialect.bind(1)
		args = append(args, []byte(name))
	}
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []backends.DatabaseInfo
	for rows.Next() {
		var name []byte
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		result = append(result, backends.DatabaseInfo{Name: string(name)})
	}
	slices.SortFunc(result, func(a, b backends.DatabaseInfo) int { return strings.Compare(a.Name, b.Name) })
	return result, rows.Err()
}

func (c catalog) collections(ctx context.Context, database, name string) ([]backends.CollectionInfo, error) {
	query := "SELECT collection_name, options FROM ferret_collections WHERE database_name = " + c.dialect.bind(1)
	args := []any{[]byte(database)}
	if name != "" {
		query += " AND collection_name = " + c.dialect.bind(2)
		args = append(args, []byte(name))
	}
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []backends.CollectionInfo
	for rows.Next() {
		var name, raw []byte
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		var options collectionOptions
		if err := json.Unmarshal(raw, &options); err != nil {
			return nil, err
		}
		result = append(result, backends.CollectionInfo{
			Name:       string(name),
			UUID:       options.UUID,
			CappedSize: options.CappedSize,
			Validation: options.Validation, CappedDocuments: options.CappedDocuments,
			NaturalOrder: true,
			IndexBounds:  true,
		})
	}
	slices.SortFunc(result, func(a, b backends.CollectionInfo) int { return strings.Compare(a.Name, b.Name) })
	return result, rows.Err()
}

func (c catalog) ensureDatabase(ctx context.Context, database string) error {
	p := c.dialect.bind(1)
	name := []byte(database)
	var existing []byte
	err := c.db.QueryRowContext(ctx, "SELECT database_name FROM ferret_databases WHERE database_name = "+p, name).Scan(&existing)
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	_, err = c.db.ExecContext(ctx, "INSERT INTO ferret_databases (database_name) VALUES ("+p+")", name)
	if isUniqueViolation(err) {
		// A concurrent creator committed the same logical database.
		return nil
	}
	return err
}

func (c catalog) createCollection(ctx context.Context, database string, params *backends.CreateCollectionParams) error {
	if err := c.ensureDatabase(ctx, database); err != nil {
		return err
	}
	options, err := json.Marshal(collectionOptions{
		UUID:       uuid.NewString(),
		CappedSize: params.CappedSize,
		Validation: params.Validation, CappedDocuments: params.CappedDocuments,
	})
	if err != nil {
		return err
	}
	p := c.dialect.bind
	_, err = c.db.ExecContext(ctx,
		"INSERT INTO ferret_collections (database_name, collection_name, options) VALUES ("+p(1)+", "+p(2)+", "+p(3)+")",
		[]byte(database), []byte(params.Name), options,
	)
	return collectionConflict(err)
}

func (c catalog) renameCollection(ctx context.Context, database string, params *backends.RenameCollectionParams) error {
	if params.DropTarget {
		// Check and lock the source before removing anything at the target.
		_, err := c.lockCollection(ctx, database, params.OldName)
		if errors.Is(err, sql.ErrNoRows) {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		if err != nil {
			return err
		}
		if err := c.dropCollectionWithSnapshot(ctx, database, params.NewName, params.ExpectedTarget); err != nil &&
			!backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
			return err
		}
	}

	p := c.dialect.bind
	result, err := c.db.ExecContext(ctx,
		"UPDATE ferret_collections SET collection_name = "+p(1)+" WHERE database_name = "+p(2)+" AND collection_name = "+p(3),
		[]byte(params.NewName), []byte(database), []byte(params.OldName),
	)
	return requireAffected(result, collectionConflict(err), backends.ErrorCodeCollectionDoesNotExist)
}

func (c catalog) dropCollection(ctx context.Context, database, name string) error {
	return c.dropCollectionWithSnapshot(ctx, database, name, nil)
}

func (c catalog) dropCollectionWithSnapshot(ctx context.Context, database, name string, expected *backends.RenameTargetSnapshot) error {
	id, err := c.lockCollection(ctx, database, name)
	if errors.Is(err, sql.ErrNoRows) {
		if expected != nil {
			return backends.ErrRenameTargetChanged
		}
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return err
	}
	if name != backends.SearchIndexCatalogName {
		options, err := c.optionsByCollectionID(ctx, id)
		if err != nil {
			return err
		}
		if expected != nil {
			indexes, err := c.indexDefinitions(ctx, id)
			if err != nil {
				return err
			}
			indexes = visibleIndexInfo(indexes, nil)
			info := backends.CollectionInfo{UUID: options.UUID, CappedSize: options.CappedSize, Validation: options.Validation, CappedDocuments: options.CappedDocuments}
			if !expected.Matches(info, indexes) {
				return backends.ErrRenameTargetChanged
			}
		}
		if options.UUID != "" {
			if err := c.deleteSearchIndexRecords(ctx, database, options.UUID); err != nil {
				return err
			}
		}
	}
	p := c.dialect.bind
	if c.dialect.explicitCascades() {
		if err := c.deleteCollectionData(ctx, "database_name = "+p(1)+" AND collection_name = "+p(2), []byte(database), []byte(name)); err != nil {
			return err
		}
	}
	result, err := c.db.ExecContext(ctx,
		"DELETE FROM ferret_collections WHERE database_name = "+p(1)+" AND collection_name = "+p(2),
		[]byte(database), []byte(name),
	)
	return requireAffected(result, err, backends.ErrorCodeCollectionDoesNotExist)
}

func (c catalog) optionsByCollectionID(ctx context.Context, id int64) (collectionOptions, error) {
	var raw []byte
	err := c.db.QueryRowContext(ctx,
		"SELECT options FROM ferret_collections WHERE collection_id = "+c.dialect.bind(1), id,
	).Scan(&raw)
	var options collectionOptions
	if err != nil {
		return options, err
	}
	err = json.Unmarshal(raw, &options)
	return options, err
}

func (c catalog) lockSearchIndexOwner(ctx context.Context, database, owner string) (bool, error) {
	collections, err := c.collections(ctx, database, "")
	if err != nil {
		return false, err
	}
	for _, collection := range collections {
		if collection.UUID != owner {
			continue
		}
		id, err := c.lockCollection(ctx, database, collection.Name)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		options, err := c.optionsByCollectionID(ctx, id)
		return options.UUID == owner, err
	}
	return false, nil
}

func (c catalog) deleteSearchIndexRecords(ctx context.Context, database, owner string) error {
	id, err := c.collectionID(ctx, database, backends.SearchIndexCatalogName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	p := c.dialect.bind
	rows, err := c.db.QueryContext(ctx,
		"SELECT record_id, document FROM ferret_documents WHERE collection_id = "+p(1), id,
	)
	if err != nil {
		return err
	}
	defer rows.Close()

	var records []int64
	for rows.Next() {
		var recordID int64
		var data []byte
		if err := rows.Scan(&recordID, &data); err != nil {
			return err
		}
		doc, err := sjson.Unmarshal(data)
		if err != nil {
			return err
		}
		if value, _ := doc.Get("owner"); value == owner {
			records = append(records, recordID)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, record := range records {
		if _, err := c.db.ExecContext(ctx,
			"DELETE FROM ferret_documents WHERE collection_id = "+p(1)+" AND record_id = "+p(2), id, record,
		); err != nil {
			return err
		}
	}
	return nil
}

func (c catalog) dropDatabase(ctx context.Context, database string) error {
	if c.dialect.explicitCascades() {
		predicate := "database_name = " + c.dialect.bind(1)
		if err := c.deleteCollectionData(ctx, predicate, []byte(database)); err != nil {
			return err
		}
		if _, err := c.db.ExecContext(ctx, "DELETE FROM ferret_collections WHERE "+predicate, []byte(database)); err != nil {
			return err
		}
	}
	result, err := c.db.ExecContext(ctx,
		"DELETE FROM ferret_databases WHERE database_name = "+c.dialect.bind(1), []byte(database),
	)
	return requireAffected(result, err, backends.ErrorCodeDatabaseDoesNotExist)
}

func (c catalog) deleteCollectionData(ctx context.Context, predicate string, args ...any) error {
	for _, table := range []string{"ferret_hash_ranges", "ferret_unique_keys", "ferret_equality_keys", "ferret_indexes", "ferret_documents"} {
		if _, err := c.db.ExecContext(ctx, "DELETE FROM "+table+" WHERE collection_id IN (SELECT collection_id FROM ferret_collections WHERE "+predicate+")", args...); err != nil {
			return err
		}
	}
	return nil
}

func requireAffected(result sql.Result, err error, code backends.ErrorCode) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return backends.NewError(code, nil)
	}
	return err
}

func isUniqueViolation(err error) bool {
	if errors.Is(err, errSparseDuplicate) {
		return true
	}
	if err != nil {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "unique constraint failed:") ||
			strings.Contains(message, "duplicate key") && strings.Contains(message, "constraint") ||
			strings.Contains(message, "primary key or unique constraint violation") {
			return true
		}
	}
	var oracleErr *network.OracleError
	var sqlServerErr mssql.Error
	var firebirdErr *firebirdsql.FbError
	var hanaErr driver.Error
	return (errors.As(err, &oracleErr) && oracleErr.ErrCode == 1) ||
		(errors.As(err, &sqlServerErr) && (sqlServerErr.Number == 2601 || sqlServerErr.Number == 2627)) ||
		(errors.As(err, &firebirdErr) && firebirdErr.SQLCode == -803) ||
		(errors.As(err, &hanaErr) && hanaErr.Code() == 301)
}

func collectionConflict(err error) error {
	if isUniqueViolation(err) {
		return backends.NewError(backends.ErrorCodeCollectionAlreadyExists, err)
	}
	return err
}

func (c catalog) collectionID(ctx context.Context, database, name string) (int64, error) {
	p := c.dialect.bind
	var id int64
	err := c.db.QueryRowContext(ctx,
		"SELECT collection_id FROM ferret_collections WHERE database_name = "+p(1)+" AND collection_name = "+p(2),
		[]byte(database), []byte(name),
	).Scan(&id)
	return id, err
}

// lockCollection serializes changes to documents and indexes of the same
// collection across connections and processes.
func (c catalog) lockCollection(ctx context.Context, database, name string) (int64, error) {
	p := c.dialect.bind
	query := "SELECT collection_id FROM ferret_collections"
	if c.dialect == SQLServer {
		query += " WITH (UPDLOCK)"
	}
	query += " WHERE database_name = " + p(1) + " AND collection_name = " + p(2)
	switch c.dialect {
	case Oracle, HANA:
		query += " FOR UPDATE"
	case Firebird:
		query += " WITH LOCK"
	}

	var id int64
	err := c.db.QueryRowContext(ctx, query, []byte(database), []byte(name)).Scan(&id)
	if err == nil && c.dialect.explicitCascades() {
		// Make concurrent document mutations and collection drops contend on the catalog row.
		_, err = c.db.ExecContext(ctx, "UPDATE ferret_collections SET options = options WHERE collection_id = "+p(1), id)
	}
	return id, err
}

// SetValidation merges only supplied settings under the collection catalog lock.
func (d *database) SetValidation(ctx context.Context, name string, patch backends.ValidationOptions) error {
	return d.b.updateCatalog(ctx, func(c catalog) error {
		id, err := c.lockCollection(ctx, d.name, name)
		if errors.Is(err, sql.ErrNoRows) {
			return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
		}
		if err != nil {
			return err
		}
		options, err := c.optionsByCollectionID(ctx, id)
		if err != nil {
			return err
		}
		options.Validation.Apply(patch)
		raw, err := json.Marshal(options)
		if err != nil {
			return err
		}
		_, err = c.db.ExecContext(ctx, "UPDATE ferret_collections SET options = "+c.dialect.bind(1)+" WHERE collection_id = "+c.dialect.bind(2), raw, id)
		return err
	})
}
