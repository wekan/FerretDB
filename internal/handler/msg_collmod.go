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
	"math"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgCollMod implements `collMod` command.
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgCollMod(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	connCtx, err = h.prepareWriteConcern(connCtx, doc)
	if err != nil {
		return nil, err
	}

	if doc.Has("index") && !doc.Has("timeseries") {
		return h.modifyIndex(connCtx, doc)
	}

	images, _ := doc.Get("changeStreamPreAndPostImages")
	imageSetting, err := parseChangeStreamImages("collMod", images)
	if err != nil {
		return nil, err
	}
	expire, _ := doc.Get("expireAfterSeconds")
	var bucketing *backends.TimeSeriesOptions
	if value, err := doc.Get("timeseries"); err == nil {
		options, err := parseTimeSeriesBucketingChange(value)
		if err != nil {
			return nil, err
		}
		if expire != nil || imageSetting != nil || doc.Has("index") || doc.Has("validator") ||
			doc.Has("validationLevel") || doc.Has("validationAction") {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
				"Cannot combine timeseries option with other modification options in a single collMod command")
		}
		bucketing = &options
	}
	validation, err := common.ParseValidation(doc)
	if err != nil {
		return nil, err
	}
	modifyValidation := validation != (backends.ValidationOptions{})
	if expire == nil && imageSetting == nil && bucketing == nil && !modifyValidation {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "this collMod operation is not implemented yet")
	}

	dbName, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	name, err := common.GetRequiredParam[string](doc, "collMod")
	if err != nil {
		return nil, err
	}
	var seconds int64
	if imageSetting == nil && bucketing == nil && !modifyValidation {
		seconds, err = parseTimeSeriesExpiration("collMod", expire, time.Now())
		if err != nil {
			return nil, err
		}
	}

	for _, key := range doc.Keys() {
		switch key {
		case "collMod", "expireAfterSeconds", "$db", "$clusterTime", "$readPreference", "lsid", "writeConcern", "comment",
			"apiVersion", "apiStrict", "apiDeprecationErrors":
			if key == "expireAfterSeconds" && imageSetting != nil {
				return nil, common.Unimplemented(doc, key)
			}
		case "changeStreamPreAndPostImages", "timeseries":
		case "validator", "validationLevel", "validationAction":
			if expire != nil {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, fmt.Sprintf("option not supported on a time-series collection: %s", key))
			}
		default:
			return nil, common.Unimplemented(doc, key)
		}
	}

	db, err := h.b.Database(dbName)
	if err == nil {
		if modifyValidation && imageSetting == nil {
			if source, ok := db.(backends.ValidationDatabase); ok {
				err = source.SetValidation(connCtx, name, validation)
			} else {
				err = backends.ErrValidationUnsupported
			}
		} else if imageSetting != nil {
			if source, ok := db.(backends.ChangeStreamImageDatabase); ok {
				err = source.SetChangeStreamImages(connCtx, name, *imageSetting, validation)
			} else {
				err = backends.ErrChangeJournalUnsupported
			}
		} else if retention, ok := db.(backends.TimeSeriesRetentionDatabase); ok {
			if bucketing != nil {
				err = retention.SetTimeSeriesBucketing(connCtx, name, *bucketing)
			} else {
				err = retention.SetTimeSeriesRetention(connCtx, name, seconds)
			}
		} else {
			err = backends.ErrTimeSeriesUnsupported
		}
	}
	switch {
	case err == nil:
		return h.operationReply(connCtx, doc, must.NotFail(types.NewDocument("ok", float64(1))))
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "ns does not exist")
	case backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid, backends.ErrorCodeCollectionNameIsInvalid):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, fmt.Sprintf("Invalid namespace specified '%s.%s'", dbName, name))
	case bucketing != nil && errors.Is(err, backends.ErrTimeSeriesRequired):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "timeseries options require a time-series collection")
	case errors.Is(err, backends.ErrTimeSeriesRequired):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "'expireAfterSeconds' option is only supported on collections clustered by _id")
	case imageSetting != nil && errors.Is(err, backends.ErrTimeSeriesUnsupported):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "changeStreamPreAndPostImages is unavailable for time-series collections")
	case modifyValidation && errors.Is(err, backends.ErrTimeSeriesUnsupported):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Validation is unavailable for time-series collections")
	case errors.Is(err, backends.ErrValidationUnsupported), errors.Is(err, backends.ErrChangeJournalUnsupported), errors.Is(err, backends.ErrTimeSeriesUnsupported):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, err.Error())
	default:
		return nil, err
	}
}

// modifyIndex handles the index form of collMod.
func (h *Handler) modifyIndex(ctx context.Context, doc *types.Document) (*wire.OpMsg, error) {
	for _, key := range doc.Keys() {
		switch key {
		case "collMod", "index", "dryRun", "validator", "validationLevel", "validationAction", "changeStreamPreAndPostImages", "$db", "$clusterTime", "$readPreference", "lsid", "writeConcern", "comment",
			"apiVersion", "apiStrict", "apiDeprecationErrors":
		default:
			return nil, common.Unimplemented(doc, key)
		}
	}
	index, err := common.GetRequiredParam[*types.Document](doc, "index")
	if err != nil {
		return nil, err
	}
	for _, key := range index.Keys() {
		switch key {
		case "name", "keyPattern", "expireAfterSeconds", "hidden", "prepareUnique", "unique":
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "unsupported collMod index option: "+key)
		}
	}
	if index.Has("name") == index.Has("keyPattern") {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "specify either an index name or keyPattern")
	}

	var expiration backends.IndexExpiration
	if index.Has("name") {
		expiration.Name, err = common.GetRequiredParam[string](index, "name")
		if err != nil {
			return nil, err
		}
		if expiration.Name == "" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "index name cannot be empty")
		}
	} else {
		key, err := common.GetRequiredParam[*types.Document](index, "keyPattern")
		if err != nil {
			return nil, err
		}
		expiration.Key, err = processIndexKey("collMod", key)
		if err != nil {
			return nil, err
		}
	}

	var change backends.IndexModification
	if index.Has("prepareUnique") {
		v, err := common.GetRequiredParam[bool](index, "prepareUnique")
		if err != nil {
			return nil, err
		}
		change.PrepareUnique = &v
	}
	if index.Has("unique") {
		change.Unique, err = common.GetRequiredParam[bool](index, "unique")
		if err != nil {
			return nil, err
		}
		if !change.Unique {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Cannot make index non-unique")
		}
		if change.PrepareUnique != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "prepareUnique and unique require separate commands")
		}
	}
	otherEdits := index.Len() != 2 || doc.Has("validator") || doc.Has("validationLevel") || doc.Has("validationAction") || doc.Has("changeStreamPreAndPostImages")
	if change.PrepareUnique != nil && otherEdits {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "prepareUnique cannot be combined with any other modification.")
	}
	if doc.Has("dryRun") {
		change.DryRun, err = common.GetRequiredParam[bool](doc, "dryRun")
		if err != nil {
			return nil, err
		}
		if change.DryRun && (!change.Unique || otherEdits) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "dry run mode requires only an index modification with unique: true")
		}
	}
	value, _ := index.Get("expireAfterSeconds")
	var hidden *bool
	if index.Has("hidden") {
		v, err := common.GetRequiredParam[bool](index, "hidden")
		if err != nil {
			return nil, err
		}
		hidden = &v
	}
	if index.Has("expireAfterSeconds") {
		seconds, err := handlerparams.GetWholeNumberParam(value)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "expireAfterSeconds must be an integer")
		}
		if seconds < 0 || seconds > math.MaxInt32 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "expireAfterSeconds must be between 0 and 2147483647")
		}
		expiration.Seconds = int32(seconds)
	} else if hidden == nil && change.PrepareUnique == nil && !change.Unique {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "collMod requires an index expiration or visibility change")
	}
	expiration.Validation, err = common.ParseValidation(doc)
	if err != nil {
		return nil, err
	}
	images, _ := doc.Get("changeStreamPreAndPostImages")
	expiration.Images, err = parseChangeStreamImages("collMod", images)
	if err != nil {
		return nil, err
	}

	dbName, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	name, err := common.GetRequiredParam[string](doc, "collMod")
	if err != nil {
		return nil, err
	}
	db, err := h.b.Database(dbName)
	if err != nil {
		return nil, err
	}
	c, err := db.Collection(name)
	if err != nil {
		return nil, err
	}
	change.IndexExpiration = expiration
	change.Hidden = hidden
	change.SetExpiration = index.Has("expireAfterSeconds")
	old, err := backends.ModifyIndex(ctx, c, change)
	switch {
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "ns does not exist")
	case errors.Is(err, backends.ErrUniqueConversionUnsupported), errors.Is(err, backends.ErrIndexVisibilityUnsupported), errors.Is(err, backends.ErrIndexExpirationUnsupported), errors.Is(err, backends.ErrValidationUnsupported), errors.Is(err, backends.ErrChangeJournalUnsupported):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, err.Error())
	case err != nil:
		return nil, err
	}

	reply := must.NotFail(types.NewDocument("ok", float64(1)))
	if old.Violations.Len() > 0 {
		message := "Cannot convert the index to unique. Please resolve conflicting documents before running collMod again."
		if old.ViolationsTruncated {
			message = "Cannot convert the index to unique. Too many conflicting documents were detected. Please resolve them and rerun collMod."
		}
		return documentOpMsg(must.NotFail(types.NewDocument(
			"ok", float64(0), "code", int32(359), "codeName", "CannotConvertIndexToUnique",
			"errmsg", message, "violations", old.Violations,
		)))
	}
	if change.DryRun {
		return documentOpMsg(reply)
	}
	if old.PrepareUnique != nil {
		reply.Set("prepareUnique_old", *old.PrepareUnique)
		reply.Set("prepareUnique_new", *change.PrepareUnique)
	}
	if old.Unique {
		reply.Set("unique_new", true)
	}
	if old.Hidden != nil {
		reply.Set("hidden_old", *old.Hidden)
		reply.Set("hidden_new", *hidden)
	}
	if index.Has("expireAfterSeconds") {
		reply.Set("expireAfterSeconds_new", expiration.Seconds)
		if old.Expiration != nil {
			reply.Set("expireAfterSeconds_old", *old.Expiration)
		}
	}
	return h.operationReply(ctx, doc, reply)
}
