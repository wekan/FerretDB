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

package oplog

import (
	"context"
	"log/slog"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// database implements backends.Database interface by delegating all methods to the wrapped database.
type database struct {
	origDB backends.Database
	name   string
	origB  backends.Backend
	l      *slog.Logger
	notify func()
}

// newDatabase creates a new Database that wraps the given database.
func newDatabase(origDB backends.Database, name string, origB backends.Backend, notify func(), l *slog.Logger) backends.Database {
	return &database{
		origDB: origDB,
		name:   name,
		origB:  origB,
		l:      l,
		notify: notify,
	}
}

// Collection implements backends.Database interface.
// OpenDatabaseChangeJournal preserves the underlying backend's database-wide journal.
func (db *database) OpenDatabaseChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	source, ok := db.origDB.(backends.ChangeJournalDatabase)
	if !ok {
		return nil, backends.ErrChangeJournalUnsupported
	}
	return source.OpenDatabaseChangeJournal(ctx)
}

func (db *database) Collection(name string) (backends.Collection, error) {
	origC, err := db.origDB.Collection(name)
	if err != nil {
		return nil, err
	}

	return newCollection(origC, name, db.name, db.origB, db.notify, db.l), nil
}

// SearchIndexCatalog delegates internal catalog access without recording it in the oplog.
func (db *database) SearchIndexCatalog() (backends.Collection, error) {
	return backends.SearchIndexCatalog(db.origDB)
}

// ListCollections implements backends.Database interface.
//
//nolint:lll // for readability
func (db *database) ListCollections(ctx context.Context, params *backends.ListCollectionsParams) (*backends.ListCollectionsResult, error) {
	return db.origDB.ListCollections(ctx, params)
}

// CreateCollection implements backends.Database interface.
func (db *database) CreateCollection(ctx context.Context, params *backends.CreateCollectionParams) error {
	if err := db.origDB.CreateCollection(ctx, params); err != nil {
		return err
	}
	if ctx.Value(journalKey{}) == nil {
		return nil
	}
	return record(ctx, db.origB, db.l, db.notify, db.name+".$cmd", 1, func(int) *document {
		return &document{op: "c", o: must.NotFail(types.NewDocument("create", params.Name))}
	})
}

// DropCollection implements backends.Database interface.
func (db *database) DropCollection(ctx context.Context, params *backends.DropCollectionParams) error {
	if err := db.origDB.DropCollection(ctx, params); err != nil {
		return err
	}

	appendCommand(ctx, db.origB, db.l, db.notify, db.name, must.NotFail(types.NewDocument("drop", params.Name)))

	return nil
}

// RenameCollection implements backends.Database interface.
func (db *database) RenameCollection(ctx context.Context, params *backends.RenameCollectionParams) error {
	return db.origDB.RenameCollection(ctx, params)
}

// Stats implements backends.Database interface.
func (db *database) Stats(ctx context.Context, params *backends.DatabaseStatsParams) (*backends.DatabaseStatsResult, error) {
	return db.origDB.Stats(ctx, params)
}

// check interfaces
var (
	_ backends.Database = (*database)(nil)
)

// OpenArchivedChangeJournal delegates access to retained database journals.
func (db *database) OpenArchivedChangeJournal(ctx context.Context, id string) (backends.ChangeJournal, string, error) {
	source, ok := db.origDB.(backends.ChangeJournalArchive)
	if !ok {
		return nil, "", nil
	}
	return source.OpenArchivedChangeJournal(ctx, id)
}

// SetChangeStreamImages delegates the collection image policy change.
func (db *database) SetChangeStreamImages(ctx context.Context, name string, enabled bool, validation backends.ValidationOptions) error {
	wrapped, ok := db.origDB.(backends.ChangeStreamImageDatabase)
	if !ok {
		return backends.ErrChangeJournalUnsupported
	}
	return wrapped.SetChangeStreamImages(ctx, name, enabled, validation)
}

// SetTimeSeriesRetention delegates the time-series collection option change.
func (db *database) SetTimeSeriesRetention(ctx context.Context, name string, seconds int64) error {
	wrapped, ok := db.origDB.(backends.TimeSeriesRetentionDatabase)
	if !ok {
		return backends.ErrTimeSeriesUnsupported
	}
	return wrapped.SetTimeSeriesRetention(ctx, name, seconds)
}

// SetTimeSeriesBucketing delegates changes to the bucket interval.
func (db *database) SetTimeSeriesBucketing(ctx context.Context, name string, opts backends.TimeSeriesOptions) error {
	wrapped, ok := db.origDB.(backends.TimeSeriesRetentionDatabase)
	if !ok {
		return backends.ErrTimeSeriesUnsupported
	}
	return wrapped.SetTimeSeriesBucketing(ctx, name, opts)
}

// ExpireTimeSeries delegates the atomic expiration of measurements.
func (db *database) ExpireTimeSeries(ctx context.Context, name string, now time.Time) (int32, error) {
	wrapped, ok := db.origDB.(backends.TimeSeriesRetentionDatabase)
	if !ok {
		return 0, backends.ErrTimeSeriesUnsupported
	}
	return wrapped.ExpireTimeSeries(ctx, name, now)
}

// BeginSessionTransaction allows writes only when the same transaction
// can bind the oplog database. The handler enforces the returned read-only
// flag on every statement, including cursor and database continuations.
func (db *database) BeginSessionTransaction(ctx context.Context, lsid *types.Document, number int64) (backends.Transaction, bool, error) {
	source, ok := db.origDB.(backends.TransactionDatabase)
	if !ok || db.name == oplogDatabase {
		return nil, true, backends.ErrTransactionsUnsupported
	}
	tx, err := source.BeginTransaction(ctx)
	if err != nil {
		return nil, true, err
	}
	multi, ok := tx.(backends.MultiDatabaseTransaction)
	if !ok {
		return tx, true, nil
	}
	return &journalTransaction{Transaction: tx, multi: multi, notify: db.notify, lifetime: ctx, lsid: lsid, number: number}, false, nil
}

// BeginTransaction forwards transactions when legacy oplog writes are disabled.
func (db *database) BeginTransaction(ctx context.Context) (backends.Transaction, error) {
	source, ok := db.origDB.(backends.TransactionDatabase)
	if !ok || db.name == oplogDatabase {
		return nil, backends.ErrTransactionsUnsupported
	}
	local, err := db.origB.Database(oplogDatabase)
	if err != nil {
		return nil, err
	}
	collections, err := local.ListCollections(ctx, &backends.ListCollectionsParams{Name: oplogCollection})
	if err != nil {
		return nil, err
	}
	if len(collections.Collections) != 0 {
		return nil, backends.ErrTransactionsUnsupported
	}
	return source.BeginTransaction(ctx)
}

// OpenDeploymentChangeJournal preserves deployment watch support.
func (db *database) OpenDeploymentChangeJournal(ctx context.Context) (backends.ChangeJournal, error) {
	source, ok := db.origDB.(backends.DeploymentChangeJournal)
	if !ok {
		return nil, backends.ErrChangeJournalUnsupported
	}
	return source.OpenDeploymentChangeJournal(ctx)
}

func (db *database) SetValidation(ctx context.Context, name string, options backends.ValidationOptions) error {
	wrapped, ok := db.origDB.(backends.ValidationDatabase)
	if !ok {
		return backends.ErrValidationUnsupported
	}
	return wrapped.SetValidation(ctx, name, options)
}
