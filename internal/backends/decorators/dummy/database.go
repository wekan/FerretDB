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

package dummy

import (
	"context"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
)

// database implements backends.Database interface by delegating all methods to the wrapped database.
type database struct {
	db backends.Database
}

// newDatabase creates a new Database that wraps the given database.
func newDatabase(db backends.Database) backends.Database {
	return &database{db: db}
}

// Collection implements backends.Database interface.
func (db *database) Collection(name string) (backends.Collection, error) {
	c, err := db.db.Collection(name)
	if err != nil {
		return nil, err
	}

	return newCollection(c), nil
}

// SearchIndexCatalog delegates internal catalog access without recording it in the oplog.
func (db *database) SearchIndexCatalog() (backends.Collection, error) {
	return backends.SearchIndexCatalog(db.db)
}

// ListCollections implements backends.Database interface.
//
//nolint:lll // for readability
func (db *database) ListCollections(ctx context.Context, params *backends.ListCollectionsParams) (*backends.ListCollectionsResult, error) {
	return db.db.ListCollections(ctx, params)
}

// CreateCollection implements backends.Database interface.
func (db *database) CreateCollection(ctx context.Context, params *backends.CreateCollectionParams) error {
	return db.db.CreateCollection(ctx, params)
}

// DropCollection implements backends.Database interface.
func (db *database) DropCollection(ctx context.Context, params *backends.DropCollectionParams) error {
	return db.db.DropCollection(ctx, params)
}

// RenameCollection implements backends.Database interface.
func (db *database) RenameCollection(ctx context.Context, params *backends.RenameCollectionParams) error {
	return db.db.RenameCollection(ctx, params)
}

// Stats implements backends.Database interface.
func (db *database) Stats(ctx context.Context, params *backends.DatabaseStatsParams) (*backends.DatabaseStatsResult, error) {
	return db.db.Stats(ctx, params)
}

// check interfaces
var (
	_ backends.Database = (*database)(nil)
)

// SetChangeStreamImages delegates the collection image policy change.
func (db *database) SetChangeStreamImages(ctx context.Context, name string, enabled bool, validation backends.ValidationOptions) error {
	wrapped, ok := db.db.(backends.ChangeStreamImageDatabase)
	if !ok {
		return backends.ErrChangeJournalUnsupported
	}
	return wrapped.SetChangeStreamImages(ctx, name, enabled, validation)
}

// SetTimeSeriesRetention delegates the time-series collection option change.
func (db *database) SetTimeSeriesRetention(ctx context.Context, name string, seconds int64) error {
	wrapped, ok := db.db.(backends.TimeSeriesRetentionDatabase)
	if !ok {
		return backends.ErrTimeSeriesUnsupported
	}
	return wrapped.SetTimeSeriesRetention(ctx, name, seconds)
}

// SetTimeSeriesBucketing delegates changes to the bucket interval.
func (db *database) SetTimeSeriesBucketing(ctx context.Context, name string, opts backends.TimeSeriesOptions) error {
	wrapped, ok := db.db.(backends.TimeSeriesRetentionDatabase)
	if !ok {
		return backends.ErrTimeSeriesUnsupported
	}
	return wrapped.SetTimeSeriesBucketing(ctx, name, opts)
}

// ExpireTimeSeries delegates the atomic expiration of measurements.
func (db *database) ExpireTimeSeries(ctx context.Context, name string, now time.Time) (int32, error) {
	wrapped, ok := db.db.(backends.TimeSeriesRetentionDatabase)
	if !ok {
		return 0, backends.ErrTimeSeriesUnsupported
	}
	return wrapped.ExpireTimeSeries(ctx, name, now)
}

func (db *database) SetValidation(ctx context.Context, name string, options backends.ValidationOptions) error {
	wrapped, ok := db.db.(backends.ValidationDatabase)
	if !ok {
		return backends.ErrValidationUnsupported
	}
	return wrapped.SetValidation(ctx, name, options)
}
