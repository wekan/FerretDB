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
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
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

	images, _ := doc.Get("changeStreamPreAndPostImages")
	imageSetting, err := parseChangeStreamImages("collMod", images)
	if err != nil {
		return nil, err
	}
	expire, _ := doc.Get("expireAfterSeconds")
	if expire == nil && imageSetting == nil {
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
	if imageSetting == nil {
		seconds, err = parseTimeSeriesExpiration("collMod", expire, time.Now())
		if err != nil {
			return nil, err
		}
	}

	for _, key := range doc.Keys() {
		switch key {
		case "collMod", "expireAfterSeconds", "$db", "$clusterTime", "lsid", "writeConcern", "comment",
			"apiVersion", "apiStrict", "apiDeprecationErrors":
			if key == "expireAfterSeconds" && imageSetting != nil {
				return nil, common.Unimplemented(doc, key)
			}
		case "changeStreamPreAndPostImages":
		case "validator", "validationLevel", "validationAction":
			if imageSetting != nil {
				return nil, common.Unimplemented(doc, key)
			}
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
				fmt.Sprintf("option not supported on a time-series collection: %s", key))
		default:
			return nil, common.Unimplemented(doc, key)
		}
	}

	db, err := h.b.Database(dbName)
	if err == nil {
		if imageSetting != nil {
			if source, ok := db.(backends.ChangeStreamImageDatabase); ok {
				err = source.SetChangeStreamImages(connCtx, name, *imageSetting)
			} else {
				err = backends.ErrChangeJournalUnsupported
			}
		} else if retention, ok := db.(backends.TimeSeriesRetentionDatabase); ok {
			err = retention.SetTimeSeriesRetention(connCtx, name, seconds)
		} else {
			err = backends.ErrTimeSeriesUnsupported
		}
	}
	switch {
	case err == nil:
		return documentOpMsg(must.NotFail(types.NewDocument("ok", float64(1))))
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNamespaceNotFound, "ns does not exist")
	case backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid, backends.ErrorCodeCollectionNameIsInvalid):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, fmt.Sprintf("Invalid namespace specified '%s.%s'", dbName, name))
	case errors.Is(err, backends.ErrTimeSeriesRequired):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "'expireAfterSeconds' option is only supported on collections clustered by _id")
	case imageSetting != nil && errors.Is(err, backends.ErrTimeSeriesUnsupported):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "changeStreamPreAndPostImages is unavailable for time-series collections")
	case errors.Is(err, backends.ErrChangeJournalUnsupported), errors.Is(err, backends.ErrTimeSeriesUnsupported):
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, err.Error())
	default:
		return nil, err
	}
}
