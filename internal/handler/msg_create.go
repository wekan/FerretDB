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
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgCreate implements `create` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgCreate(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := writeCommandDocument(connCtx, msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	connCtx, err = h.prepareWriteConcern(connCtx, document)
	if err != nil {
		return nil, err
	}

	if err := requireBinaryCollation(document); err != nil {
		return nil, err
	}

	var ts *backends.TimeSeriesOptions
	timeseries, _ := document.Get("timeseries")
	if _, isNull := timeseries.(types.NullType); timeseries != nil && !isNull {
		opts, err := parseTimeSeriesOptions("create", timeseries)
		if err != nil {
			return nil, err
		}
		expire, _ := document.Get("expireAfterSeconds")
		opts.ExpireAfterSeconds, err = parseTimeSeriesExpiration("create", expire, time.Now())
		if err != nil {
			return nil, err
		}
		ts = &opts
	}

	images, _ := document.Get("changeStreamPreAndPostImages")
	imageSetting, err := parseChangeStreamImages("create", images)
	if err != nil {
		return nil, err
	}

	unimplementedFields := []string{
		"viewOn",
		"pipeline",
	}
	if ts == nil {
		unimplementedFields = append(unimplementedFields, "expireAfterSeconds")
	} else {
		for _, option := range []string{"validator", "validationLevel", "validationAction", "viewOn", "clusteredIndex", "changeStreamPreAndPostImages"} {
			if document.Has(option) && (option != "changeStreamPreAndPostImages" || imageSetting != nil) {
				dbName, _ := document.Get("$db")
				name, _ := document.Get("create")
				msg := fmt.Sprintf("%s.%s: 'timeseries' is not allowed with '%s'", dbName, name, option)
				return nil, timeSeriesError("create", handlererrors.ErrInvalidOptions, msg)
			}
		}
	}
	if err = common.Unimplemented(document, unimplementedFields...); err != nil {
		return nil, err
	}

	ignoredFields := []string{
		"autoIndexId",
		"storageEngine",
		"indexOptionDefaults",
		"comment",
	}
	common.Ignored(document, h.L, ignoredFields...)

	command := document.Command()

	dbName, err := common.GetRequiredParam[string](document, "$db")
	if err != nil {
		return nil, err
	}

	collectionName, err := common.GetRequiredParam[string](document, command)
	if err != nil {
		return nil, err
	}

	validation, err := common.ParseValidation(document)
	if err != nil {
		return nil, err
	}
	params := backends.CreateCollectionParams{Validation: validation,
		Name: collectionName, TimeSeries: ts, ChangeStreamImages: imageSetting,
	}

	var capped bool
	if v, _ := document.Get("capped"); v != nil {
		capped, err = handlerparams.GetBoolOptionalParam("capped", v)
		if err != nil {
			return nil, err
		}
	}

	if capped {
		size, _ := document.Get("size")
		if _, ok := size.(types.NullType); size == nil || ok {
			msg := "the 'size' field is required when 'capped' is true"
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidOptions, msg, "create")
		}

		params.CappedSize, err = parseCappedSize(size)
		if err != nil {
			return nil, err
		}

		if max, _ := document.Get("max"); max != nil {
			params.CappedDocuments, err = handlerparams.GetValidatedNumberParamWithMinValue(document.Command(), "max", max, 0)
			if err != nil {
				return nil, err
			}
		}
	}

	if inTransaction(connCtx) && (ts != nil || capped) {
		return nil, unsupportedTransaction("Transactions require an ordinary collection")
	}
	if ts != nil && capped {
		msg := fmt.Sprintf("%s.%s: 'timeseries' is not allowed with 'capped'", dbName, collectionName)
		return nil, timeSeriesError("create", handlererrors.ErrInvalidOptions, msg)
	}

	db, err := h.b.Database(dbName)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", dbName, collectionName)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "create")
		}

		return nil, lazyerrors.Error(err)
	}

	err = db.CreateCollection(connCtx, &params)

	switch {
	case err == nil:
		return h.operationReply(connCtx, document,
			must.NotFail(types.NewDocument(
				"ok", float64(1),
			)),
		)

	case errors.Is(err, backends.ErrTimeSeriesUnsupported), errors.Is(err, backends.ErrValidationUnsupported):
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, err.Error(), "create")

	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid):
		msg := fmt.Sprintf("Invalid collection name: %s", collectionName)
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "create")

	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionAlreadyExists):
		msg := fmt.Sprintf("Collection %s.%s already exists.", dbName, collectionName)
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNamespaceExists, msg, "create")

	default:
		return nil, lazyerrors.Error(err)
	}
}

// parseCappedSize preserves the 64-bit byte limit of capped collections.
func parseCappedSize(value any) (int64, error) {
	const maxSize int64 = 1 << 50
	var size int64
	switch value := value.(type) {
	case int32:
		size = int64(value)
	case int64:
		size = value
	case float64:
		switch {
		case value >= float64(math.MaxInt64):
			size = math.MaxInt64
		case value <= float64(math.MinInt64):
			size = math.MinInt64
		case !math.IsNaN(value):
			size = int64(value)
		}
	default:
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			fmt.Sprintf("BSON field 'create.size' is the wrong type '%s', expected types '[double, int, long, decimal']",
				handlerparams.AliasFromType(value)), "create")
	}
	switch {
	case size < 1:
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			fmt.Sprintf("BSON field 'size' value must be >= 1, actual value '%d'", size), "create")
	case size > maxSize:
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			fmt.Sprintf("BSON field 'size' value must be <= %d, actual value '%d'", maxSize, size), "create")
	default:
		return size, nil
	}
}

// parseChangeStreamImages reads the optional collection image setting.
func parseChangeStreamImages(command string, value any) (*bool, error) {
	if _, isNull := value.(types.NullType); value == nil || isNull {
		return nil, nil
	}
	field := command + ".changeStreamPreAndPostImages"
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, field+" must be an object")
	}
	for _, key := range spec.Keys() {
		if key != "enabled" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParseInput, field+"."+key+" is an unknown field")
		}
	}
	enabled, _ := spec.Get("enabled")
	if _, isNull := enabled.(types.NullType); enabled == nil || isNull {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrMissingField, field+".enabled is required")
	}
	setting, ok := enabled.(bool)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, field+".enabled must be a boolean")
	}
	return &setting, nil
}
