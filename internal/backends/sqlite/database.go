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

package sqlite

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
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

	if params != nil && params.Name != "" && !params.IncludeTimeSeriesBuckets {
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
	for i, c := range list {
		res[i] = backends.CollectionInfo{
			Name:               c.Name,
			UUID:               c.Settings.UUID,
			CappedSize:         c.Settings.CappedSize,
			CappedDocuments:    c.Settings.CappedDocuments,
			Validation:         c.Settings.Validation,
			ChangeStreamImages: c.Settings.ChangeStreamImages,
			NaturalOrder:       true,
			IndexBounds:        true,
		}
		if c.TimeSeries() {
			res[i].TimeSeries = &c.Settings.TimeSeries
			res[i].TimeSeriesTTLIndexes = slices.ContainsFunc(c.Settings.Indexes, func(i metadata.IndexInfo) bool {
				return i.TimeSeriesTTL
			})
		}
	}

	if params != nil && params.IncludeTimeSeriesBuckets {
		for _, collection := range res {
			name := "system.buckets." + collection.Name
			_, exists := slices.BinarySearchFunc(list, name, func(c *metadata.Collection, name string) int {
				return cmp.Compare(c.Name, name)
			})
			if collection.TimeSeries == nil || exists {
				continue
			}
			res = append(res, backends.CollectionInfo{
				Name: name, UUID: collection.UUID,
				TimeSeries: collection.TimeSeries, TimeSeriesBucket: true,
			})
		}
		slices.SortFunc(res, func(a, b backends.CollectionInfo) int { return cmp.Compare(a.Name, b.Name) })
		if params.Name != "" {
			res = slices.DeleteFunc(res, func(c backends.CollectionInfo) bool { return c.Name != params.Name })
		}
	}

	return &backends.ListCollectionsResult{
		Collections: res,
	}, nil
}

// SupportsTimeSeries reports whether the database can create time-series collections.
func (db *database) SupportsTimeSeries() bool { return true }

// SetChangeStreamImages persists the collection image policy.
func (db *database) SetChangeStreamImages(ctx context.Context, name string, enabled bool, validation backends.ValidationOptions) error {
	return db.r.SetChangeStreamImages(ctx, db.name, name, enabled, validation)
}

// CreateCollection implements backends.Database interface.
func (db *database) CreateCollection(ctx context.Context, params *backends.CreateCollectionParams) (writeErr error) {
	defer classifyWriteError(ctx, &writeErr)
	create := &metadata.CollectionCreateParams{
		DBName:             db.name,
		Name:               params.Name,
		CappedSize:         params.CappedSize,
		CappedDocuments:    params.CappedDocuments,
		Validation:         params.Validation,
		ChangeStreamImages: params.ChangeStreamImages,
	}
	if params.TimeSeries != nil {
		create.TimeSeries = *params.TimeSeries
	}
	created, err := db.r.CollectionCreate(ctx, create)
	if err != nil {
		return lazyerrors.Error(err)
	}
	if created {
		return nil
	}

	if params.TimeSeries != nil {
		existing, err := db.r.CollectionGet(ctx, db.name, params.Name)
		if err != nil {
			return err
		}
		if existing != nil && existing.TimeSeries() && existing.Settings.TimeSeries == *params.TimeSeries {
			return nil
		}
	}

	return backends.NewError(backends.ErrorCodeCollectionAlreadyExists, nil)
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

// SupportsRenameDropTarget marks SQLite rename as capable of replacing its target atomically.
func (db *database) SupportsRenameDropTarget() bool { return true }

// SupportsCheckedRename reports that SQLite validates the target inside the rename transaction.
func (db *database) SupportsCheckedRename() bool { return true }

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

	d := db.r.DatabaseGetExisting(ctx, db.name)
	if d == nil {
		return nil, backends.NewError(backends.ErrorCodeDatabaseDoesNotExist, lazyerrors.Errorf("no database %s", db.name))
	}

	list, err := db.r.CollectionList(ctx, db.name)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	stats, err := collectionsStats(ctx, d, list, params.Refresh)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	// Total size is the disk space used by the database,
	// see https://www.sqlite.org/dbstat.html.
	q := `
		SELECT SUM(pgsize)
		FROM dbstat
		WHERE aggregate = TRUE`

	var totalSize int64
	if err = d.QueryRowContext(ctx, q).Scan(&totalSize); err != nil {
		return nil, lazyerrors.Error(err)
	}

	return &backends.DatabaseStatsResult{
		CountDocuments:  stats.countDocuments,
		SizeTotal:       totalSize,
		SizeIndexes:     stats.sizeIndexes,
		SizeCollections: stats.sizeTables,
		SizeFreeStorage: stats.sizeFreeStorage,
	}, nil
}

// check interfaces
var (
	_ backends.Database = (*database)(nil)
)

// SetTimeSeriesRetention persists a new retention interval for a time-series collection.
func (db *database) SetTimeSeriesRetention(ctx context.Context, name string, seconds int64) error {
	return db.r.SetTimeSeriesRetention(ctx, db.name, name, seconds)
}

// SetTimeSeriesBucketing persists wider bucket intervals.
func (db *database) SetTimeSeriesBucketing(ctx context.Context, name string, opts backends.TimeSeriesOptions) error {
	return db.r.SetTimeSeriesBucketing(ctx, db.name, name, opts)
}

// ExpireTimeSeries deletes measurements using the committed retention interval.
func (db *database) ExpireTimeSeries(ctx context.Context, name string, now time.Time) (int32, error) {
	return db.r.ExpireTimeSeries(ctx, db.name, name, now)
}

// BeginTransaction binds an existing SQLite database or an empty read snapshot.
func (db *database) BeginTransaction(ctx context.Context) (backends.Transaction, error) {
	if key, ok := backends.TransactionIdentity(ctx); ok {
		last, _, found, err := lastCommit(ctx, db.r, key)
		if err != nil {
			return nil, transactionConflict(err)
		}
		if found && key.Number == last {
			return nil, backends.ErrAlreadyCommitted
		}
		if found && key.Number < last {
			return nil, backends.ErrOlderTransaction
		}
	}

	storage := db.r.DatabaseGetExisting(ctx, db.name)
	if storage == nil {
		return &pendingTransaction{Transaction: metadata.EmptyTransaction{}, db: db, lifetime: ctx}, nil
	}
	return beginSQLiteTransaction(ctx, storage)
}

var _ backends.TransactionDatabase = (*database)(nil)

func (db *database) SetValidation(ctx context.Context, name string, options backends.ValidationOptions) error {
	return db.r.SetValidation(ctx, db.name, name, options)
}
