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
	"fmt"
	"strings"

	"github.com/SAP/go-hdb/driver"
	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// collection implements backends.Collection interface by delegating all methods to the wrapped database.
// A collection in HANA is either stored in a table or as a column of a table. The column representation
// not supported yet.
type collection struct {
	usage    *indexUsage
	hdb      *fsql.DB
	database string
	name     string
}

// newCollection creates a new Collection.
func newCollection(hdb *fsql.DB, database, name string, usage *indexUsage) backends.Collection {
	return backends.CollectionContract(&collection{
		usage:    usage,
		hdb:      hdb,
		database: database,
		name:     name,
	})
}

// generateQuery generates the HANA SQL query for the given filter and sort.
func (c *collection) generateQuery(filter, sort *types.Document, fields probeFields) (string, error) {
	selectClause := prepareSelectClause(c.database, c.name)

	whereClause, err := whereWithProbes(c.name, filter, fields)
	if err != nil {
		return "", lazyerrors.Error(err)
	}

	sql := selectClause + whereClause

	orderByClause, err := prepareOrderByClause(sort)
	if err != nil {
		return "", lazyerrors.Error(err)
	}

	sql += orderByClause

	return sql, nil
}

// Query implements backends.Collection interface.
func (c *collection) Query(ctx context.Context, params *backends.QueryParams) (*backends.QueryResult, error) {
	db, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !db {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil),
		}, nil
	}

	col, err := collectionExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !col {
		return &backends.QueryResult{
			Iter: newQueryIterator(ctx, nil),
		}, nil
	}

	var fields probeFields
	if c.usage != nil && backends.IndexAccessTracking(ctx) && params.Filter.Len() > 0 {
		fields = make(probeFields)
	}
	sql, args, err := c.readWithProbes(params, fields)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	counter := c.planUsage(ctx, fields)
	rows, err := c.hdb.QueryContext(ctx, sql, args...)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if counter != nil {
		counter.ops.Add(1)
	}
	return &backends.QueryResult{
		Iter:              newQueryIterator(ctx, rows),
		CollectionScanned: params.MeasureCollectionScan,
	}, nil
}

// writeBatch keeps document DML in one transaction. A failed insert batch
// may be retried one document at a time by the command handler.
func (c *collection) writeBatch(ctx context.Context, n int, write func(*fsql.Tx, int) error) error {
	if n == 0 {
		return nil
	}
	return c.hdb.InTransaction(ctx, func(tx *fsql.Tx) error {
		for i := range n {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := write(tx, i); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
}

// InsertAll implements backends.Collection interface.
func (c *collection) InsertAll(ctx context.Context, params *backends.InsertAllParams) (*backends.InsertAllResult, error) {
	var owners map[string]struct{}
	if c.name == backends.SearchIndexCatalogName && len(params.Docs) != 0 {
		owners = make(map[string]struct{})
		for _, doc := range params.Docs {
			value, _ := doc.Get("owner")
			owner, ok := value.(string)
			if !ok || owner == "" {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Search index record requires a collection owner")
			}
			owners[owner] = struct{}{}
		}
		db := database{hdb: c.hdb, name: c.database}
		if err := db.checkSearchIndexOwners(ctx, owners, false); err != nil {
			return nil, err
		}
	}

	err := createDatabaseIfNotExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	err = createCollectionIfNotExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	insertSQL := "INSERT INTO %q.%q VALUES('%s')"

	err = c.writeBatch(ctx, len(params.Docs), func(tx *fsql.Tx, i int) error {
		doc := params.Docs[i]
		jsonBytes, err := marshalHana(doc)
		if err != nil {
			return lazyerrors.Error(err)
		}

		line := fmt.Sprintf(insertSQL, c.database, c.name, strings.ReplaceAll(string(jsonBytes), "'", "''"))

		_, err = tx.ExecContext(ctx, line)
		if err != nil {
			return lazyerrors.Error(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(owners) != 0 {
		db := database{hdb: c.hdb, name: c.database}
		if err := db.checkSearchIndexOwners(ctx, owners, true); err != nil {
			return nil, err
		}
	}

	return new(backends.InsertAllResult), nil
}

// catalogWhere compares the revision in the mutation itself. Catalog IDs
// are strings and use the same schema marker escaping as marshalHana.
func catalogWhere(value any, expected string) (string, []any, error) {
	id, ok := value.(string)
	if !ok || id == "" {
		return "", nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected a nonempty search index catalog ID")
	}
	where := ` WHERE "_id" = ?`
	args := []any{string(strToHanaJSON([]byte(id)))}
	if expected != "" {
		where += ` AND ("revision" = ? OR ("revision" IS UNSET AND "id" = ?))`
		args = append(args, expected, expected)
	}
	return where, args, nil
}

// UpdateAll implements backends.Collection interface.
func (c *collection) UpdateAll(ctx context.Context, params *backends.UpdateAllParams) (*backends.UpdateAllResult, error) {
	db, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var res backends.UpdateAllResult
	if !db {
		return &res, nil
	}

	col, err := collectionExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !col {
		return &res, nil
	}

	updateSQL := "UPDATE %q.%q SET %q = parse_json('%s')"

	err = c.writeBatch(ctx, len(params.Docs), func(tx *fsql.Tx, i int) error {
		doc := params.Docs[i]
		jsonBytes, err := marshalHana(doc)
		if err != nil {
			return lazyerrors.Error(err)
		}

		id := params.LookupID(i)

		line := fmt.Sprintf(updateSQL, c.database, c.name, c.name, strings.ReplaceAll(string(jsonBytes), "'", "''"))
		var args []any
		if c.name == backends.SearchIndexCatalogName {
			where, bindings, err := catalogWhere(id, params.SearchIndexRevision)
			if err != nil {
				return err
			}
			line += where
			args = bindings
		} else {
			must.NotBeZero(id)
			line += fmt.Sprintf(` WHERE "_id" = '%s'`, id)
		}

		execResult, err := tx.ExecContext(ctx, line, args...)
		if err != nil {
			return lazyerrors.Error(err)
		}

		numRows, err := execResult.RowsAffected()
		if err != nil {
			return lazyerrors.Error(err)
		}

		res.Updated += int32(numRows)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &res, nil
}

// DeleteAll implements backends.Collection interface.
func (c *collection) DeleteAll(ctx context.Context, params *backends.DeleteAllParams) (*backends.DeleteAllResult, error) {
	db, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !db {
		return &backends.DeleteAllResult{Deleted: 0}, nil
	}

	col, err := collectionExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !col {
		return &backends.DeleteAllResult{Deleted: 0}, nil
	}

	var res backends.DeleteAllResult
	deleteSQL := fmt.Sprintf("DELETE FROM %q.%q", c.database, c.name)

	err = c.writeBatch(ctx, len(params.IDs), func(tx *fsql.Tx, i int) error {
		id := params.IDs[i]
		var where string
		var args []any
		if c.name == backends.SearchIndexCatalogName {
			var err error
			where, args, err = catalogWhere(id, params.SearchIndexRevision)
			if err != nil {
				return err
			}
		} else {
			where = ` WHERE "_id" = ` + jsonToHanaQueryString(string(must.NotFail(sjson.MarshalSingleValue(id))))
		}

		execResult, err := tx.ExecContext(ctx, deleteSQL+where, args...)
		if err != nil {
			return lazyerrors.Error(err)
		}

		numRows, err := execResult.RowsAffected()
		if err != nil {
			return lazyerrors.Error(err)
		}

		res.Deleted += int32(numRows)
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &res, nil
}

// Explain implements backends.Collection interface.
func (c *collection) Explain(ctx context.Context, params *backends.ExplainParams) (*backends.ExplainResult, error) {
	// HANATODO HANA does not provide explain plan in json format. We need a conversion here.

	db, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !db {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	col, err := collectionExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !col {
		return &backends.ExplainResult{
			QueryPlanner: must.NotFail(types.NewDocument()),
		}, nil
	}

	// Generate uuid for explain plan statement name.
	explainUUID := c.database + "_" + c.name + "_" + uuid.New().String()

	querySQL, err := c.generateQuery(params.Filter, params.Sort, nil)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	explainSQL := fmt.Sprintf("EXPLAIN PLAN SET STATEMENT_NAME = '%s' FOR %s", explainUUID, querySQL)

	_, err = c.hdb.ExecContext(ctx, explainSQL)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	selectExplainSQL := fmt.Sprintf(
		"SELECT OPERATOR_NAME, OPERATOR_DETAILS, OPERATOR_ID, COALESCE(PARENT_OPERATOR_ID,0) "+
			"FROM EXPLAIN_PLAN_TABLE WHERE STATEMENT_NAME = '%s'", explainUUID,
	)

	rows, err := c.hdb.QueryContext(ctx, selectExplainSQL)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	defer rows.Close()

	// Build a document from the explain plan.
	var explainDoc types.Document

	for rows.Next() {
		var operatorName string
		var lobDetail driver.Lob
		storageDetails := new(bytes.Buffer)

		lobDetail.SetWriter(storageDetails)

		var operatorID, operatorParentID int32

		err = rows.Scan(&operatorName, &lobDetail, &operatorID, &operatorParentID)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		operatorDetails := storageDetails.String()

		explainDoc.Set(operatorName, must.NotFail(types.NewDocument(
			"operator_id", operatorID,
			"parent_operator_id", operatorParentID,
			"operator_details", operatorDetails,
		)))
	}

	cleanupSQL := fmt.Sprintf("DELETE FROM EXPLAIN_PLAN_TABLE WHERE STATEMENT_NAME = '%s'", explainUUID)

	_, err = c.hdb.ExecContext(ctx, cleanupSQL)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &backends.ExplainResult{
		QueryPlanner: &explainDoc,
	}, nil
}

// Stats implements backends.Collection interface.
func (c *collection) Stats(ctx context.Context, params *backends.CollectionStatsParams) (*backends.CollectionStatsResult, error) {
	var res backends.CollectionStatsResult

	db, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !db {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.database, c.name),
		)
	}

	col, err := collectionExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !col {
		return nil, backends.NewError(
			backends.ErrorCodeCollectionDoesNotExist,
			lazyerrors.Errorf("no ns %s.%s", c.database, c.name),
		)
	}

	queryCountDocuments := "SELECT count(*) FROM %q.%q"
	queryCountDocuments = fmt.Sprintf(queryCountDocuments, c.database, c.name)

	countDocuments, err := querySingleInt(queryCountDocuments, ctx, c.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	querySizeTotal := "SELECT COALESCE(SUM(TABLE_SIZE),0) FROM M_TABLES " +
		"WHERE SCHEMA_NAME = '%s' AND TABLE_NAME = '%s'"
	querySizeTotal = fmt.Sprintf(querySizeTotal, c.database, c.name)

	sizeTotal, err := querySingleInt(querySizeTotal, ctx, c.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	queryFreeMemory := "SELECT FREE_PHYSICAL_MEMORY  FROM M_HOST_RESOURCE_UTILIZATION"

	freeMemory, err := querySingleInt(queryFreeMemory, ctx, c.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	res.CountDocuments = countDocuments
	res.SizeCollection = sizeTotal
	res.SizeIndexes = 1 // see database.Stats
	res.SizeTotal = res.SizeCollection + res.SizeIndexes
	// Note: this does currently not take capped collections into account.
	res.SizeFreeStorage = freeMemory

	return &res, nil
}

// CountAll implements backends.Collection interface.
func (c *collection) CountAll(ctx context.Context, params *backends.CountAllParams) (*backends.CountAllResult, error) {
	db, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !db {
		return new(backends.CountAllResult), nil
	}

	col, err := collectionExists(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !col {
		return new(backends.CountAllResult), nil
	}

	n, err := querySingleInt(fmt.Sprintf("SELECT count(*) FROM %q.%q", c.database, c.name), ctx, c.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &backends.CountAllResult{Count: n}, nil
}

// Compact implements backends.Collection interface.
func (c *collection) Compact(ctx context.Context, params *backends.CompactParams) (*backends.CompactResult, error) {
	// HANA does not provide compact functionality.
	return new(backends.CompactResult), nil
}

// ListIndexes implements backends.Collection interface.
func (c *collection) ListIndexes(ctx context.Context, params *backends.ListIndexesParams) (*backends.ListIndexesResult, error) {
	return listIndexes(ctx, c.hdb, c.database, c.name)
}

// CreateIndexes implements backends.Collection interface.
func (c *collection) CreateIndexes(ctx context.Context, params *backends.CreateIndexesParams) (*backends.CreateIndexesResult, error) { //nolint:lll // for readability
	return createIndexes(ctx, c.hdb, c.database, c.name, params)
}

// DropIndexes implements backends.Collection interface.
func (c *collection) DropIndexes(ctx context.Context, params *backends.DropIndexesParams) (*backends.DropIndexesResult, error) {
	_, err := databaseExists(ctx, c.hdb, c.database)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	// HANATODO Check if index is on this collection.

	owner, err := textIndexOwner(ctx, c.hdb, c.database, c.name)
	if err != nil {
		return nil, err
	}
	var textIndex *backends.IndexInfo
	if owner != "" {
		textIndex, err = readTextIndex(ctx, c.hdb, c.database, owner)
		if err != nil {
			return nil, err
		}
	}

	sql := "DROP INDEX %q.%q"

	native, err := hashIndexes(ctx, c.hdb, c.database, c.name, owner)
	if err != nil {
		return nil, err
	}
	var droptStmt string

	for _, index := range params.Indexes {
		if textIndex != nil && textIndex.Name == index {
			if err := removeTextIndex(ctx, c.hdb, c.database, owner); err != nil {
				return nil, err
			}
			continue
		}
		droptStmt = fmt.Sprintf(sql, c.database, prefixIndexName(c.name, index))

		_, err := c.hdb.ExecContext(ctx, droptStmt)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
		for _, idx := range native {
			if idx.info.Name == index && idx.info.Hidden {
				if err := removeHashVisibility(ctx, c.hdb, c.database, owner, &idx.oid); err != nil {
					return nil, err
				}
			}
		}
	}

	return new(backends.DropIndexesResult), nil
}

// check interfaces
var (
	_ backends.Collection = (*collection)(nil)
)
