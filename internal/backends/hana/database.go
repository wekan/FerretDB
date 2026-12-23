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
	"fmt"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// database implements backends.Database.
type database struct {
	usage *indexUsage
	hdb   *fsql.DB
	name  string
	l     *slog.Logger
}

// newDatabase creates a new Database.
func newDatabase(hdb *fsql.DB, name string, l *slog.Logger, usage *indexUsage) backends.Database {
	return backends.DatabaseContract(&database{
		usage: usage,
		hdb:   hdb,
		name:  name,
		l:     l,
	})
}

// Collection implements backends.Database interface.
func (db *database) Collection(name string) (backends.Collection, error) {
	return newCollection(db.hdb, db.name, name, db.usage), nil
}

// ListCollections implements backends.Database interface.
func (db *database) ListCollections(
	ctx context.Context,
	params *backends.ListCollectionsParams,
) (*backends.ListCollectionsResult, error) {
	d, err := databaseExists(ctx, db.hdb, db.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var res []backends.CollectionInfo
	if !d {
		return &backends.ListCollectionsResult{
			Collections: res,
		}, nil
	}

	sqlStmt := "SELECT TABLE_NAME, TABLE_OID, COLLECTION_ID, CREATE_TIME FROM M_COLLECTION_TABLES WHERE SCHEMA_NAME = ?"
	args := []any{db.name}
	if params != nil && params.Name != "" {
		sqlStmt += " AND TABLE_NAME = ?"
		args = append(args, params.Name)
	}

	rows, err := db.hdb.QueryContext(ctx, sqlStmt, args...)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	defer rows.Close()

	// HANATODO add proper limits for collection sizes.

	for rows.Next() {
		var name string
		var tableID, collectionID int64
		var created time.Time
		if err = rows.Scan(&name, &tableID, &collectionID, &created); err != nil {
			return nil, lazyerrors.Error(err)
		}
		ci := backends.CollectionInfo{
			Name:            name,
			UUID:            collectionUUID(db.name, tableID, collectionID, created),
			CappedSize:      math.MaxInt64,
			CappedDocuments: math.MaxInt64,
		}

		res = append(res, ci)
	}

	if err = rows.Err(); err != nil {
		return nil, lazyerrors.Error(err)
	}

	sort.Slice(res, func(i, j int) bool { return res[i].Name < res[j].Name })

	return &backends.ListCollectionsResult{
		Collections: res,
	}, nil
}

// collectionUUID identifies a catalog incarnation without depending on its name.
func collectionUUID(schema string, tableID, collectionID int64, created time.Time) string {
	key := fmt.Sprintf("hana-collection/%q/%d/%d/%s", schema, tableID, collectionID, created.UTC().Format(time.RFC3339Nano))
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(key)).String()
}

// CreateCollection implements backends.Database interface.
func (db *database) CreateCollection(ctx context.Context, params *backends.CreateCollectionParams) error {
	exists, err := collectionExists(ctx, db.hdb, db.name, params.Name)
	if err != nil {
		return lazyerrors.Error(err)
	}

	if exists {
		return backends.NewError(backends.ErrorCodeCollectionAlreadyExists, err)
	}

	err = createCollection(ctx, db.hdb, db.name, params.Name)
	if err != nil {
		return getHanaErrorIfExists(err)
	}

	// The capped oplog (local.oplog.rs) is tailed with a {ts: {$gt: <last>}} cursor. Add a
	// best-effort index on the ts field so an idle OpLog tail need not re-scan the whole
	// capped collection on every awaitData poll. SAP HANA JSON DocStore supports HASH
	// indexes (the searched HANA syntax; see createIndexes), which serve equality — so this
	// may not accelerate the RANGE tail and the maintainer must confirm with EXPLAIN on a
	// live HANA whether the range predicate uses it; if HANA declines a range on a HASH
	// index the tail simply falls back to a scan. BEST-EFFORT: a failure here is logged with
	// the error and never fails collection creation.
	if db.name == "local" && params.Name == "oplog.rs" {
		_, idxErr := createIndexes(ctx, db.hdb, db.name, params.Name, &backends.CreateIndexesParams{
			Indexes: []backends.IndexInfo{{
				Name: "ts_",
				Key:  []backends.IndexKeyPair{{Field: "ts"}},
			}},
		})
		if idxErr != nil {
			db.l.WarnContext(
				ctx,
				"Failed to create the oplog ts index on the hana backend; "+
					"the OpLog tail will fall back to a sequential scan",
				slog.Any("error", idxErr),
			)
		}
	}

	return nil
}

// DropCollection implements backends.Database interface.
func (db *database) DropCollection(ctx context.Context, params *backends.DropCollectionParams) error {
	// Capture the identity before the DDL removes it from the system catalog.
	var owner string
	if params.Name != backends.SearchIndexCatalogName {
		collections, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: params.Name})
		if err != nil {
			return err
		}
		if len(collections.Collections) != 0 {
			owner = collections.Collections[0].UUID
		}
	}
	dropped, err := dropCollection(ctx, db.hdb, db.name, params.Name)
	if err != nil {
		return getHanaErrorIfExists(err)
	}

	if !dropped {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, err)
	}

	if owner != "" {
		db.usage.drop(db.name, owner)
		if err := removeHashVisibility(ctx, db.hdb, db.name, owner, nil); err != nil {
			db.l.WarnContext(ctx, "Failed to clean up dropped collection hash visibility", slog.Any("error", err))
		}
		if err := removeTextIndex(ctx, db.hdb, db.name, owner); err != nil {
			db.l.WarnContext(ctx, "Failed to clean up dropped collection text index", slog.Any("error", err))
		}
		// Collection DDL and catalog cleanup are separate operations.
		if err := db.removeSearchIndexOwner(ctx, owner); err != nil {
			db.l.WarnContext(ctx, "Failed to clean up dropped collection search indexes", slog.Any("error", err))
		}
	}

	return nil
}

func (db *database) removeSearchIndexOwner(ctx context.Context, owner string) error {
	query := fmt.Sprintf(`DELETE FROM %q.%q WHERE "owner" = CAST(? AS NVARCHAR)`, db.name, backends.SearchIndexCatalogName)
	_, err := db.hdb.ExecContext(ctx, query, owner)
	if err != nil && !hanaErrorCollectionNotExist(err) {
		return lazyerrors.Error(err)
	}
	return nil
}

// checkSearchIndexOwners validates reserved catalog writes against the current
// collection incarnations. After writing it also removes any records that
// raced with a collection drop.
func (db *database) checkSearchIndexOwners(ctx context.Context, owners map[string]struct{}, written bool) error {
	result, err := db.ListCollections(ctx, nil)
	if err != nil {
		return err
	}
	live := make(map[string]struct{}, len(result.Collections))
	for _, collection := range result.Collections {
		live[collection.UUID] = struct{}{}
	}
	var missing bool
	for owner := range owners {
		if _, ok := live[owner]; ok {
			continue
		}
		missing = true
		if written {
			if err := db.removeSearchIndexOwner(ctx, owner); err != nil {
				return err
			}
		}
	}
	if missing {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "Search index collection no longer exists")
	}
	return nil
}

// RenameCollection implements backends.Database interface.
func (db *database) RenameCollection(ctx context.Context, params *backends.RenameCollectionParams) error {
	exists, err := collectionExists(ctx, db.hdb, db.name, params.OldName)
	if err != nil {
		return getHanaErrorIfExists(err)
	}

	if !exists {
		return lazyerrors.Errorf("old database %q or collection %q does not exist", db.name, params.OldName)
	}

	col, err := collectionExists(ctx, db.hdb, db.name, params.NewName)
	if err != nil {
		return getHanaErrorIfExists(err)
	}

	if col {
		return backends.NewError(backends.ErrorCodeCollectionAlreadyExists,
			lazyerrors.Errorf("new database %q or collection %q already exists", db.name, params.NewName),
		)
	}

	sqlStmt := fmt.Sprintf("RENAME COLLECTION %q.%q to %q", db.name, params.OldName, params.NewName)

	_, err = db.hdb.ExecContext(ctx, sqlStmt)
	if err != nil {
		return lazyerrors.Error(err)
	}

	return nil
}

// Stats implements backends.Database interface.
func (db *database) Stats(ctx context.Context, params *backends.DatabaseStatsParams) (*backends.DatabaseStatsResult, error) {
	d, err := databaseExists(ctx, db.hdb, db.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if !d {
		return nil, backends.NewError(backends.ErrorCodeDatabaseDoesNotExist,
			lazyerrors.Errorf("no database %s", db.name),
		)
	}

	// Todo: should we load unloaded schemas?

	queryCountDocuments := "SELECT COALESCE(SUM(RECORD_COUNT),0) FROM M_TABLES " +
		"WHERE TABLE_TYPE = 'COLLECTION' AND SCHEMA_NAME = '%s'"

	queryCountDocuments = fmt.Sprintf(queryCountDocuments, db.name)

	countDocuments, err := querySingleInt(queryCountDocuments, ctx, db.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	querySizeTotal := "SELECT COALESCE(SUM(TABLE_SIZE),0) FROM M_TABLES " +
		"WHERE SCHEMA_NAME = '%s'"
	querySizeTotal = fmt.Sprintf(querySizeTotal, db.name)

	sizeTotal, err := querySingleInt(querySizeTotal, ctx, db.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	querySizeCollections := querySizeTotal + " AND TABLE_TYPE = 'COLLECTION'"

	sizeCollections, err := querySingleInt(querySizeCollections, ctx, db.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	// HANATODO: The size of an index is stored in DocStore only. To receive it
	// we need to match index ids to the ones from the stats json that can be
	// queried by:
	// select info_json from sys.m_collection_tables_ where schema_name = <db-name>;
	// Since every collection has an index for the _id field this is just set to 1
	// for now.
	sizeIndexes := int64(1)

	queryFreeMemory := "SELECT FREE_PHYSICAL_MEMORY  FROM M_HOST_RESOURCE_UTILIZATION"

	freeMemory, err := querySingleInt(queryFreeMemory, ctx, db.hdb)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &backends.DatabaseStatsResult{
		CountDocuments:  countDocuments,
		SizeTotal:       sizeTotal,
		SizeIndexes:     sizeIndexes,
		SizeCollections: sizeCollections,
		SizeFreeStorage: freeMemory,
	}, nil
}

// check interfaces
var (
	_ backends.Database = (*database)(nil)
)
