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

package backends

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"

	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"

	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Database is a generic interface for all backends for accessing databases.
//
// Database object should be stateless and temporary;
// all state should be in the Backend that created this Database instance.
// Handler can create and destroy Database objects on the fly.
// Creating a Database object does not imply the creation of the database.
//
// Database methods should be thread-safe.
//
// See databaseContract and its methods for additional details.
type Database interface {
	Collection(string) (Collection, error)
	ListCollections(context.Context, *ListCollectionsParams) (*ListCollectionsResult, error)
	CreateCollection(context.Context, *CreateCollectionParams) error
	DropCollection(context.Context, *DropCollectionParams) error
	RenameCollection(context.Context, *RenameCollectionParams) error

	Stats(context.Context, *DatabaseStatsParams) (*DatabaseStatsResult, error)
}

// databaseContract implements Database interface.
type databaseContract struct {
	db Database
}

// DatabaseContract wraps Database and enforces its contract.
//
// All backend implementations should use that function when they create new Database instances.
// The handler should not use that function.
//
// See databaseContract and its methods for additional details.
func DatabaseContract(db Database) Database {
	return &databaseContract{
		db: db,
	}
}

// Collection returns a Collection instance for the given valid name.
//
// The collection (or database) does not need to exist.
func (dbc *databaseContract) Collection(name string) (Collection, error) {
	var res Collection

	err := validateCollectionName(name)
	if err == nil {
		res, err = dbc.db.Collection(name)
	}

	checkError(err, ErrorCodeCollectionNameIsInvalid)

	return res, err
}

// ListCollectionsParams represents the parameters of Database.ListCollections method.
type ListCollectionsParams struct {
	Name                     string
	IncludeTimeSeriesBuckets bool
}

// ListCollectionsResult represents the results of Database.ListCollections method.
type ListCollectionsResult struct {
	Collections []CollectionInfo
}

// TimeSeriesOptions contains the persisted options for a time-series collection.
type TimeSeriesOptions struct {
	TimeField             string `json:"timeField"`
	MetaField             string `json:"metaField,omitempty"`
	HasMetaField          bool   `json:"hasMetaField,omitempty"`
	Granularity           string `json:"granularity,omitempty"`
	BucketMaxSpanSeconds  int64  `json:"bucketMaxSpanSeconds"`
	BucketRoundingSeconds int64  `json:"bucketRoundingSeconds,omitempty"`
	// ExpireAfterSeconds is -1 when retention is disabled.
	ExpireAfterSeconds int64 `json:"expireAfterSeconds"`
}

// EffectiveRoundingSeconds returns the start-time alignment for new buckets.
func (opts TimeSeriesOptions) EffectiveRoundingSeconds() int64 {
	switch opts.Granularity {
	case "seconds":
		return 60
	case "minutes":
		return 3600
	case "hours":
		return 86400
	default:
		return opts.BucketRoundingSeconds
	}
}

// CollectionInfo represents information about a single collection.
type CollectionInfo struct {
	Validation           ValidationOptions
	Name                 string
	UUID                 string
	CappedSize           int64
	CappedDocuments      int64
	ChangeStreamImages   *bool
	TimeSeries           *TimeSeriesOptions
	TimeSeriesTTLIndexes bool
	TimeSeriesBucket     bool
	IndexBounds          bool     // explicit B-tree bounds are available
	NaturalOrder         bool     // storage order is available on regular collections
	_                    struct{} // prevent unkeyed literals
}

// Capped returns true if collection is capped.
func (ci *CollectionInfo) Capped() bool {
	return ci.CappedSize > 0 // TODO https://github.com/FerretDB/FerretDB/issues/3631
}

// ListCollections returns a list collections in the database sorted by name.
//
// If ListCollectionsParams' Name is not empty, then only the collection with that name should be returned (or an empty list).
//
// Database may not exist; that's not an error.
func (dbc *databaseContract) ListCollections(ctx context.Context, params *ListCollectionsParams) (*ListCollectionsResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "ListCollections")
	defer span.End()

	res, err := dbc.db.ListCollections(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	if res != nil {
		res.Collections = slices.DeleteFunc(res.Collections, func(info CollectionInfo) bool {
			return info.Name == SearchIndexCatalogName
		})
	}

	checkError(err)

	if res != nil && len(res.Collections) > 0 {
		must.BeTrue(slices.IsSortedFunc(res.Collections, func(a, b CollectionInfo) int {
			return cmp.Compare(a.Name, b.Name)
		}))

		if params != nil && params.Name != "" {
			must.BeTrue(len(res.Collections) == 1)
			must.BeTrue(res.Collections[0].Name == params.Name)
		}
	}

	return res, err
}

// CreateCollectionParams represents the parameters of Database.CreateCollection method.
type CreateCollectionParams struct {
	Validation         ValidationOptions
	ChangeStreamImages *bool
	Name               string
	CappedSize         int64
	CappedDocuments    int64
	TimeSeries         *TimeSeriesOptions
	_                  struct{} // prevent unkeyed literals
}

// Capped returns true if capped collection creation is requested.
func (ccp *CreateCollectionParams) Capped() bool {
	return ccp.CappedSize > 0 // TODO https://github.com/FerretDB/FerretDB/issues/3631
}

// CreateCollection creates a new collection with valid name in the database; it should not already exist.
//
// Database may or may not exist; it should be created automatically if needed.
func (dbc *databaseContract) CreateCollection(ctx context.Context, params *CreateCollectionParams) error {
	ctx, span := otel.Tracer("").Start(ctx, "CreateCollection")
	defer span.End()

	must.BeTrue(params.CappedSize >= 0)
	must.BeTrue(params.CappedDocuments >= 0)

	err := validateCollectionName(params.Name)
	if err == nil && params.Validation != (ValidationOptions{}) {
		if _, ok := dbc.db.(ValidationDatabase); !ok {
			return ErrValidationUnsupported
		}
	}
	if err == nil && params.TimeSeries != nil {
		if capable, ok := dbc.db.(interface{ SupportsTimeSeries() bool }); !ok || !capable.SupportsTimeSeries() {
			err = ErrTimeSeriesUnsupported
		}
	}
	if err == nil {
		err = dbc.db.CreateCollection(ctx, params)
	}

	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeCollectionNameIsInvalid, ErrorCodeCollectionAlreadyExists)

	return err
}

// DropCollectionParams represents the parameters of Database.DropCollection method.
type DropCollectionParams struct {
	Name string
}

// DropCollection drops existing collection with valid name in the database.
//
// The errors for non-existing database and non-existing collection are the same.
func (dbc *databaseContract) DropCollection(ctx context.Context, params *DropCollectionParams) error {
	ctx, span := otel.Tracer("").Start(ctx, "DropCollection")
	defer span.End()

	err := validateCollectionName(params.Name)
	if err == nil {
		err = dbc.db.DropCollection(ctx, params)
	}

	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeCollectionNameIsInvalid, ErrorCodeCollectionDoesNotExist)

	return err
}

// ErrRenameDropTargetUnsupported signals that the backend cannot atomically replace a rename target.
var ErrRenameDropTargetUnsupported = errors.New("renameCollection with dropTarget is not supported by this backend")

// ErrRenameTargetChanged indicates a conditional replacement lost its catalog snapshot.
var ErrRenameTargetChanged = errors.New("rename target collection options or indexes changed")

// RenameTargetSnapshot describes the catalog state a replacement must preserve.
type RenameTargetSnapshot struct {
	Collection CollectionInfo
	Indexes    []IndexInfo
}

// Matches reports whether the target identity, options and sorted indexes still match.
func (snapshot *RenameTargetSnapshot) Matches(info CollectionInfo, indexes []IndexInfo) bool {
	return info.UUID == snapshot.Collection.UUID &&
		info.CappedSize == snapshot.Collection.CappedSize &&
		info.CappedDocuments == snapshot.Collection.CappedDocuments &&
		info.Validation == snapshot.Collection.Validation && reflect.DeepEqual(info.ChangeStreamImages, snapshot.Collection.ChangeStreamImages) &&
		reflect.DeepEqual(info.TimeSeries, snapshot.Collection.TimeSeries) &&
		reflect.DeepEqual(indexes, snapshot.Indexes)
}

// RenameCollectionParams represents the parameters of Database.RenameCollection method.
type RenameCollectionParams struct {
	OldName        string
	NewName        string
	DropTarget     bool
	ExpectedTarget *RenameTargetSnapshot
	// PublishTimeSeries permits internal publication of a staged time-series collection.
	PublishTimeSeries bool
}

// RenameCollection renames existing collection in the database.
// Both old and new names should be valid.
//
// The errors for non-existing database and non-existing collection are the same.
func (dbc *databaseContract) RenameCollection(ctx context.Context, params *RenameCollectionParams) error {
	ctx, span := otel.Tracer("").Start(ctx, "RenameCollection")
	defer span.End()

	err := validateCollectionName(params.OldName)

	if err == nil {
		err = validateCollectionName(params.NewName)
	}

	if err == nil && params.PublishTimeSeries {
		if backend, ok := dbc.db.(interface{ SupportsTimeSeries() bool }); !ok || !backend.SupportsTimeSeries() {
			return ErrTimeSeriesUnsupported
		}
	}

	if err == nil && params.ExpectedTarget != nil {
		if backend, ok := dbc.db.(interface{ SupportsCheckedRename() bool }); !ok || !backend.SupportsCheckedRename() {
			return ErrRenameDropTargetUnsupported
		}
	}

	if err == nil && params.DropTarget {
		if backend, ok := dbc.db.(interface{ SupportsRenameDropTarget() bool }); !ok || !backend.SupportsRenameDropTarget() {
			return ErrRenameDropTargetUnsupported
		}
	}

	if err == nil {
		err = dbc.db.RenameCollection(ctx, params)
	}

	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeCollectionNameIsInvalid, ErrorCodeCollectionDoesNotExist, ErrorCodeCollectionAlreadyExists)
	return err
}

// DatabaseStatsParams represents the parameters of Database.Stats method.
type DatabaseStatsParams struct {
	Refresh bool
}

// DatabaseStatsResult represents the results of Database.Stats method.
type DatabaseStatsResult struct {
	CountDocuments  int64
	SizeTotal       int64
	SizeIndexes     int64
	SizeCollections int64
	SizeFreeStorage int64
}

// Stats returns statistic estimations about the database.
// All returned values are not exact, but might be more accurate when Stats is called with `Refresh: true`.
func (dbc *databaseContract) Stats(ctx context.Context, params *DatabaseStatsParams) (*DatabaseStatsResult, error) {
	ctx, span := otel.Tracer("").Start(ctx, "Stats")
	defer span.End()

	res, err := dbc.db.Stats(ctx, params)
	if err != nil {
		span.SetStatus(otelcodes.Error, "")
	}

	checkError(err, ErrorCodeDatabaseDoesNotExist)

	return res, err
}

// check interfaces
var (
	_ Database = (*databaseContract)(nil)
)

// ValidationOptions preserves explicitly supplied settings. Validator is an
// ordered SJSON document, with an empty string indicating an omitted option.
type ValidationOptions struct {
	Validator string
	Level     string
	Action    string
}

// Apply merges only fields supplied to collMod.
func (v *ValidationOptions) Apply(patch ValidationOptions) {
	if patch.Validator != "" {
		v.Validator = patch.Validator
	}
	if patch.Level != "" {
		v.Level = patch.Level
	}
	if patch.Action != "" {
		v.Action = patch.Action
	}
}

var ErrValidationUnsupported = errors.New("collection validation is not supported on this backend")

type ValidationDatabase interface {
	SetValidation(context.Context, string, ValidationOptions) error
}

func (dc *databaseContract) SetValidation(ctx context.Context, name string, options ValidationOptions) error {
	if err := validateCollectionName(name); err != nil {
		return err
	}
	db, ok := dc.db.(ValidationDatabase)
	if !ok {
		return ErrValidationUnsupported
	}
	return db.SetValidation(ctx, name, options)
}
