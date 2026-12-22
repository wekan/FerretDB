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

	"github.com/FerretDB/wire"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/decorators/oplog"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgDelete implements `delete` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgDelete(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := writeCommandDocument(connCtx, msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	params, err := common.GetDeleteParams(document, h.L)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	connCtx, err = h.writeStatements(connCtx, document, len(params.Deletes))
	if err != nil {
		return nil, err
	}

	vars, err := h.writeCommandBindings(connCtx, document, params.Let)
	if err != nil {
		return nil, err
	}

	db, err := h.b.Database(params.DB)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "delete")
		}

		return nil, lazyerrors.Error(err)
	}

	c, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "delete")
		}

		return nil, lazyerrors.Error(err)
	}

	var deleted int32
	writeErrors := types.MakeArray(0)

	retry := retryFor(connCtx)
	for i, p := range params.Deletes {
		if err := connCtx.Err(); err != nil {
			return nil, err
		}

		if _, ok := retry.lookup(i); ok {
			deleted++
			continue
		}
		var d int32
		statementCtx, err := deleteCollation(connCtx, &p)
		if !p.Limited && oplog.IsRetryableWrite(connCtx) {
			err = handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Cannot use retryable writes with limit=0")
		}
		if err == nil && vars.Len() != 0 {
			p.Filter, err = stages.BindQueryExpressionsContext(statementCtx, p.Filter, vars)
		}
		if err == nil {
			d, err = h.execDelete(oplog.WithStatements(statementCtx, i), c, &p)
		}

		deleted += d
		if d > 0 && err == nil {
			retry.save(i, 0, nil, nil)
		}

		if err != nil {
			var ce *handlererrors.CommandError
			if errors.As(err, &ce) {
				we := &mongo.WriteError{
					Index:   i,
					Code:    int(ce.Code()),
					Message: ce.Err().Error(),
				}

				writeErrors.Append(WriteErrorDocument(we))

				if params.Ordered {
					break
				}

				continue
			}

			return nil, lazyerrors.Error(err)
		}
	}

	res := must.NotFail(types.NewDocument(
		"n", deleted,
	))

	if writeErrors.Len() > 0 {
		res.Set("writeErrors", writeErrors)
	}

	res.Set("ok", float64(1))

	return h.operationReply(connCtx, document,
		res,
	)
}

// execDelete performs a single delete operation.
//
// It returns a number of deleted documents or error.
// The error is either a (wrapped) *handlererrors.CommandError or something fatal.
func (h *Handler) execDelete(ctx context.Context, c backends.Collection, p *common.Delete) (int32, error) {
	var deletion backends.DeleteAllParams
	err := h.visitDeleteMatches(ctx, c, p, func(doc *types.Document, timeSeries bool) {
		if timeSeries {
			deletion.RecordIDs = append(deletion.RecordIDs, doc.RecordID())
		} else {
			deletion.IDs = append(deletion.IDs, must.NotFail(doc.Get("_id")))
		}
	})
	if err != nil {
		return 0, err
	}
	if len(deletion.IDs) == 0 && len(deletion.RecordIDs) == 0 {
		return 0, nil
	}

	// visitDeleteMatches closes the read transaction before starting this write.
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	d, err := c.DeleteAll(ctx, &deletion)
	if err != nil {
		return 0, lazyerrors.Error(err)
	}
	return d.Deleted, nil
}

// deleteCollation scopes the selector to one statement in a possibly mixed batch.
// The delete itself uses the exact IDs returned by the scan.
func deleteCollation(ctx context.Context, p *common.Delete) (context.Context, error) {
	spec, err := parseCollationValue("delete", p.Collation)
	if err != nil || spec == nil {
		return ctx, err
	}
	if p.Hint != nil {
		return ctx, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, "Locale-aware deletes require an unhinted scan", "hint")
	}
	transform, err := readComparisonKey(spec)
	if err != nil {
		return ctx, err
	}
	return common.WithReadCollation(ctx, transform, p.Filter)
}

// visitDeleteMatches selects the documents targeted by a single delete operation.
func (h *Handler) visitDeleteMatches(ctx context.Context, c backends.Collection, p *common.Delete, visit func(*types.Document, bool)) error {
	if err := common.ValidateMatchFilter(p.Filter); err != nil {
		return err
	}

	ctx, err := common.BindTextIndex(ctx, c, p.Filter)
	if err != nil {
		return err
	}

	var qp backends.QueryParams
	if !h.DisablePushdown && !common.HasReadCollation(ctx) {
		qp.Filter = p.Filter
	}
	q, err := queryWriteTargets(ctx, c, &qp)
	if err != nil {
		return lazyerrors.Error(err)
	}
	defer q.Iter.Close()
	iter := iterator.WithContext(ctx, q.Iter)

	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}
		if err != nil {
			return lazyerrors.Error(err)
		}
		matches, err := common.FilterDocumentContext(ctx, doc, p.Filter)
		if err != nil {
			return lazyerrors.Error(err)
		}
		if matches {
			visit(doc, q.TimeSeries != nil)
			if p.Limited {
				return nil
			}
		}
	}
}
