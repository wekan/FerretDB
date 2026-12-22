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

package handler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type aggregateOutput struct {
	db         backends.Database
	name       string
	expected   *backends.RenameTargetSnapshot
	timeSeries *backends.TimeSeriesOptions
}

// prepareAggregateOutput resolves a validated $out destination.
func (h *Handler) prepareAggregateOutput(ctx context.Context, dbName string, spec any) (*aggregateOutput, error) {
	dbName, name := aggregateWriteNamespace(dbName, spec)
	var timeSeries *backends.TimeSeriesOptions
	if spec, ok := spec.(*types.Document); ok {
		if options, _ := spec.Get("timeseries"); options != nil && options != types.Null {
			opts, err := parseTimeSeriesOptions("$out", options)
			if err != nil {
				return nil, err
			}
			timeSeries = &opts
		}
	}
	db, err := h.b.Database(dbName)
	if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid $out target database")
	}
	if err != nil {
		return nil, err
	}
	coll, err := db.Collection(name)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid $out target collection")
	}
	if err != nil {
		return nil, err
	}
	list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name})
	if err != nil {
		return nil, err
	}
	output := &aggregateOutput{db: db, name: name, timeSeries: timeSeries}
	if len(list.Collections) == 0 {
		return output, nil
	}
	info := list.Collections[0]
	if timeSeries != nil && info.TimeSeries == nil {
		return nil, handlererrors.NewCommandErrorMsg(7268700, "$out cannot convert an existing regular collection to time-series")
	}
	if info.Capped() {
		return nil, handlererrors.NewCommandErrorMsg(17152, "$out cannot write to a capped collection")
	}
	if stored := info.TimeSeries; stored != nil {
		if timeSeries != nil {
			timeSeries.ExpireAfterSeconds = stored.ExpireAfterSeconds
			if *timeSeries != *stored {
				return nil, handlererrors.NewCommandErrorMsg(7406103, "$out time-series options must match the existing collection")
			}
		}
		output.timeSeries = stored
	}
	indexes, err := coll.ListIndexes(ctx, nil)
	if err != nil {
		return nil, err
	}
	output.expected = &backends.RenameTargetSnapshot{Collection: info, Indexes: indexes.Indexes}
	return output, nil
}

// writeAggregateOutput stages the documents before making the destination visible.
func (h *Handler) writeAggregateOutput(ctx context.Context, output *aggregateOutput, iter types.DocumentsIterator) error {
	id := types.NewObjectID()
	temp := fmt.Sprintf("tmp.agg_out.%x", id[:])
	coll, err := output.db.Collection(temp)
	if err != nil {
		return err
	}
	create := &backends.CreateCollectionParams{Name: temp, TimeSeries: output.timeSeries}
	if output.timeSeries != nil {
		// Retention belongs to the published collection, not the staging collection.
		staging := *output.timeSeries
		staging.ExpireAfterSeconds = -1
		create.TimeSeries = &staging
	}
	if output.expected != nil {
		create.Validation = output.expected.Collection.Validation
		create.ChangeStreamImages = output.expected.Collection.ChangeStreamImages
	}
	if err := output.db.CreateCollection(ctx, create); err != nil {
		if errors.Is(err, backends.ErrTimeSeriesUnsupported) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "$out time-series output is not supported by this backend")
		}
		return err
	}
	published := false
	defer func() {
		if published {
			return
		}
		iter.Close()
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := output.db.DropCollection(cleanup, &backends.DropCollectionParams{Name: temp}); err != nil {
			h.L.WarnContext(cleanup, "Failed to drop aggregation output collection", "collection", temp, "error", err)
		}
	}()

	var checks common.IndexChecks
	if create.Validation.Validator != "" {
		checks, err = common.LoadIndexChecks(ctx, coll)
		if err != nil {
			return err
		}
	}
	batch := make([]*types.Document, 0, max(1, h.BatchSize))
	for {
		_, doc, err := iter.Next()
		done := errors.Is(err, iterator.ErrIteratorDone)
		if err != nil && !done {
			return err
		}
		if !done {
			doc = doc.DeepCopy()
			if !doc.Has("_id") {
				doc.Set("_id", types.NewObjectID())
			}
			if err := doc.ValidateData(); err != nil {
				code := handlererrors.ErrBadValue
				var validation *types.ValidationError
				if errors.As(err, &validation) && validation.Code() == types.ErrWrongIDType {
					code = handlererrors.ErrInvalidID
				}
				return handlererrors.NewCommandErrorMsg(code, err.Error())
			}
			if bson.DocumentSize(doc) > int64(h.MaxBsonObjectSizeBytes) {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBSONObjectTooLarge, "$out document exceeds maximum BSON size")
			}
			if code, err := checks.ValidateWrite(ctx, doc, nil); err != nil {
				return handlererrors.NewCommandError(code, err)
			}
			batch = append(batch, doc)
		}
		if len(batch) == cap(batch) || done && len(batch) != 0 {
			if _, err := coll.InsertAll(ctx, &backends.InsertAllParams{Recheck: checks.RecheckValidation(nil), Docs: batch}); err != nil {
				if backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert, "E11000 duplicate key error in $out")
				}
				var measurement *backends.InvalidTimeSeriesMeasurementError
				if errors.As(err, &measurement) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, measurement.Error())
				}
				return err
			}
			clear(batch)
			batch = batch[:0]
		}
		if done {
			break
		}
	}
	iter.Close()

	if output.expected != nil {
		indexes := output.expected.Indexes
		if output.timeSeries == nil {
			indexes = slices.DeleteFunc(slices.Clone(indexes), func(index backends.IndexInfo) bool {
				return index.Name == "_id_"
			})
		}
		if len(indexes) != 0 {
			if err := common.ValidateIndexDocuments(ctx, coll, indexes); err != nil {
				return err
			}
			if _, err := coll.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: indexes}); err != nil {
				return err
			}
		}
	}
	// Only serialize publication after closing the source iterator.
	release, err := h.lockMutation(ctx)
	if err != nil {
		return err
	}
	defer release()
	rename := &backends.RenameCollectionParams{
		OldName: temp, NewName: output.name, DropTarget: output.expected != nil, ExpectedTarget: output.expected,
		PublishTimeSeries: output.timeSeries != nil,
	}
	if err := output.db.RenameCollection(ctx, rename); err != nil {
		switch {
		case errors.Is(err, backends.ErrRenameDropTargetUnsupported):
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "$out replacement is not supported by this backend")
		case errors.Is(err, backends.ErrRenameTargetChanged), backends.ErrorCodeIs(err, backends.ErrorCodeCollectionAlreadyExists):
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceExists, "$out target changed while the pipeline ran")
		}
		return err
	}
	published = true
	h.applied.publish(time.Now())
	return nil
}
