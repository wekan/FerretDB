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

package postgresql

import (
	"cmp"
	"context"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// database implements backends.Database interface.
type database struct {
	r    *metadata.Registry
	name string
}

// newDatabase creates a new Database.
func newDatabase(r *metadata.Registry, name string) backends.Database {
	return backends.DatabaseContract(&database{
		r:    r,
		name: name,
	})
}

// OpenDatabaseChangeJournal implements backends.ChangeJournalDatabase.
func (db *database) OpenDatabaseChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	return db.r.OpenDatabaseJournal(ctx, db.name)
}

// OpenArchivedChangeJournal implements backends.ChangeJournalArchive.
func (db *database) OpenArchivedChangeJournal(ctx context.Context, id string) (backends.ChangeJournal, string, error) {
	return db.r.OpenArchivedJournal(ctx, db.name, backends.DatabaseChangeJournalNamespace, id)
}

// Collection implements backends.Database interface.
func (db *database) Collection(name string) (backends.Collection, error) {
	return newCollection(db.r, db.name, name), nil
}

// ListCollections implements backends.Database interface.
//
//nolint:lll // for readability
func (db *database) ListCollections(ctx context.Context, params *backends.ListCollectionsParams) (*backends.ListCollectionsResult, error) {
	list, err := db.r.CollectionList(ctx, db.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	var res []backends.CollectionInfo

	if params != nil && len(params.Name) > 0 {
		nameList := make([]string, len(list))
		for i, c := range list {
			nameList[i] = c.Name
		}

		i, found := slices.BinarySearchFunc(nameList, params.Name, func(collectionName, t string) int {
			return cmp.Compare(collectionName, t)
		})
		var filteredList []*metadata.Collection

		if found {
			filteredList = append(filteredList, list[i])
		}
		list = filteredList
	}

	res = make([]backends.CollectionInfo, len(list))
	heapOrder := db.r.NativePostgreSQL()

	for i, c := range list {
		res[i] = backends.CollectionInfo{
			Name:               c.Name,
			UUID:               c.UUID,
			CappedSize:         c.CappedSize,
			CappedDocuments:    c.CappedDocuments,
			Validation:         c.Validation,
			ChangeStreamImages: c.ChangeStreamImages,
			NaturalOrder:       heapOrder,
			IndexBounds:        heapOrder,
		}
	}

	return &backends.ListCollectionsResult{
		Collections: res,
	}, nil
}

// SetChangeStreamImages persists the collection image policy.
func (db *database) SetChangeStreamImages(ctx context.Context, name string, enabled bool, validation backends.ValidationOptions) error {
	return db.r.SetChangeStreamImages(ctx, db.name, name, enabled, validation)
}

// CreateCollection implements backends.Database interface.
func (db *database) CreateCollection(ctx context.Context, params *backends.CreateCollectionParams) error {
	created, err := db.r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
		DBName:             db.name,
		Name:               params.Name,
		CappedSize:         params.CappedSize,
		CappedDocuments:    params.CappedDocuments,
		Validation:         params.Validation,
		ChangeStreamImages: params.ChangeStreamImages,
	})
	if err != nil {
		if boundTransaction(ctx) != nil {
			err = transactionConflict(err)
		}
		return lazyerrors.Error(err)
	}

	if !created {
		return backends.NewError(backends.ErrorCodeCollectionAlreadyExists, err)
	}

	return nil
}

// DropCollection implements backends.Database interface.
func (db *database) DropCollection(ctx context.Context, params *backends.DropCollectionParams) error {
	dropped, err := db.r.CollectionDrop(ctx, db.name, params.Name)
	if err != nil {
		return lazyerrors.Error(err)
	}

	if !dropped {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, err)
	}

	return nil
}

// SupportsRenameDropTarget requires transactional DDL.
func (db *database) SupportsRenameDropTarget() bool { return !db.r.YugabyteDB() }

// SupportsCheckedRename reports whether the target can be checked in the rename transaction.
func (db *database) SupportsCheckedRename() bool { return db.SupportsRenameDropTarget() }

// RenameCollection implements backends.Database interface.
func (db *database) RenameCollection(ctx context.Context, params *backends.RenameCollectionParams) error {
	renamed, err := db.r.CollectionRename(ctx, db.name, params)
	if err != nil {
		return err
	}

	if !renamed {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, err)
	}

	return nil
}

// Stats implements backends.Database interface.
func (db *database) Stats(ctx context.Context, params *backends.DatabaseStatsParams) (*backends.DatabaseStatsResult, error) {
	if params == nil {
		params = new(backends.DatabaseStatsParams)
	}

	p, err := db.r.DatabaseGetExisting(ctx, db.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	if p == nil {
		return nil, backends.NewError(backends.ErrorCodeDatabaseDoesNotExist, lazyerrors.Errorf("no database %s", db.name))
	}

	list, err := db.r.CollectionList(ctx, db.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	stats, err := collectionsStats(ctx, p, db.name, list, params.Refresh)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	// Total size is the disk space used by all the relations in the given schema,
	// including tables, indexes, TOAST data also includes FerretDB metadata relations.
	// See https://www.postgresql.org/docs/15/functions-admin.html#FUNCTIONS-ADMIN-DBOBJECT.
	q := `
		SELECT
			COALESCE(SUM(pg_total_relation_size(quote_ident(schemaname) || '.' || quote_ident(tablename))), 0)
		FROM pg_tables
		WHERE schemaname = $1`
	args := []any{db.name}
	row := p.QueryRow(ctx, q, args...)

	var sizeTotal int64
	if err := row.Scan(&sizeTotal); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &backends.DatabaseStatsResult{
		CountDocuments:  stats.countDocuments,
		SizeTotal:       sizeTotal,
		SizeIndexes:     stats.sizeIndexes,
		SizeCollections: stats.sizeTables,
		SizeFreeStorage: stats.sizeFreeStorage,
	}, nil
}

// check interfaces
var (
	_ backends.Database = (*database)(nil)
)

// OpenDeploymentChangeJournal opens a deployment watch through admin.
func (db *database) OpenDeploymentChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	if db.name != "admin" {
		return nil, backends.ErrChangeJournalUnsupported
	}
	return db.r.OpenDeploymentJournal(ctx)
}

func (db *database) SetValidation(ctx context.Context, name string, options backends.ValidationOptions) error {
	return db.r.SetValidation(ctx, db.name, name, options)
}
