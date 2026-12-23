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
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgUpdate implements `update` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgUpdate(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := writeCommandDocument(connCtx, msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	connCtx = common.WithValidationBypass(connCtx, document)
	params, err := common.GetUpdateParams(document, h.L)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	// Transactional batches cannot continue after a statement fails.
	if inTransaction(connCtx) {
		params.Ordered = true
	}
	connCtx, err = h.writeStatements(connCtx, document, len(params.Updates))
	if err != nil {
		return nil, err
	}

	if err = h.validateMultiReplacement(connCtx, params); err != nil {
		return nil, err
	}
	prepared, err := h.prepareUpdates(connCtx, document, params)
	if err != nil {
		return nil, err
	}
	writeErrors := types.MakeArray(0)
	matched, modified, upserted, err := h.updateDocument(connCtx, params, prepared, writeErrors)
	if err != nil {
		return nil, handleUpdateError(params.DB, params.Collection, "update", err)
	}

	res := must.NotFail(types.NewDocument(
		"n", matched,
	))

	if upserted.Len() != 0 {
		res.Set("upserted", upserted)
	}

	if writeErrors.Len() != 0 {
		res.Set("writeErrors", writeErrors)
	}

	res.Set("nModified", modified)
	res.Set("ok", float64(1))

	return h.operationReply(connCtx, document,
		res,
	)
}

// Keep collation and filter errors per statement so unordered batches can continue.
type preparedUpdate struct {
	ctx            context.Context
	originalFilter *types.Document
	err            error
}

// prepareWriteScan normalizes the index selection for execution and explain.
// A locale scan uses index membership but leaves comparisons to the handler.
func prepareWriteScan(ctx context.Context, command string, collation, filter *types.Document, hint *any) (context.Context, error) {
	if err := validateTextIndexHint(filter, *hint); err != nil {
		return ctx, err
	}
	normalized, err := readIndexHint(*hint)
	if err != nil {
		return ctx, err
	}
	*hint = normalized
	spec, err := parseCollationValue(command, collation)
	if err != nil || spec == nil {
		return ctx, err
	}
	transform, err := readComparisonKey(spec)
	if err != nil {
		return ctx, err
	}
	return common.WithReadCollation(ctx, transform, filter)
}

// prepareUpdates binds query variables and compiles update pipelines.
func (h *Handler) prepareUpdates(connCtx context.Context, document *types.Document, params *common.UpdateParams) ([]preparedUpdate, error) {
	vars, err := h.writeCommandBindings(connCtx, document, params.Let)
	if err != nil {
		return nil, err
	}
	prepared := make([]preparedUpdate, len(params.Updates))
	for i := range params.Updates {
		if err := connCtx.Err(); err != nil {
			return nil, err
		}

		update := &params.Updates[i]
		ctx, collationErr := prepareWriteScan(connCtx, "update", update.Collation, update.Filter, &update.Hint)
		prepared[i] = preparedUpdate{ctx: ctx, originalFilter: update.Filter, err: collationErr}
		if collationErr != nil {
			continue
		}
		if err := common.ValidateMatchFilter(update.Filter); err != nil {
			return nil, err
		}

		spec, _ := update.UpdateValue.(*types.Array)
		bindings, err := updateBindings(spec, vars, update.C)
		if err != nil {
			return nil, err
		}
		query, err := prepareWriteFilter(ctx, update.Filter, bindings)
		if err != nil {
			prepared[i].err = err
			continue
		}
		update.Filter = query
		update.Pipeline, err = compileUpdatePipeline(ctx, "update", spec, bindings)
		if err != nil {
			return nil, err
		}
	}
	return prepared, nil
}

// validateMultiReplacement preserves preflight validation for ordinary collections.
// A time-series replacement produces a per-operation error in updateDocument.
func (h *Handler) validateMultiReplacement(ctx context.Context, params *common.UpdateParams) error {
	for _, u := range params.Updates {
		if !u.Multi || u.Update == nil || u.HasUpdateOperators {
			continue
		}

		db, err := h.b.Database(params.DB)
		if err == nil {
			list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: params.Collection})
			if err != nil {
				return err
			}
			if len(list.Collections) != 0 && list.Collections[0].TimeSeries != nil {
				return nil
			}
		}

		return common.NewUpdateError(handlererrors.ErrFailedToParse, "multi update is not supported for replacement-style update", "update")
	}
	return nil
}

// updateDocument iterate through all documents in collection and update them.
func (h *Handler) updateDocument(ctx context.Context, params *common.UpdateParams,
	prepared []preparedUpdate, writeErrors *types.Array,
) (int32, int32, *types.Array, error) {
	var matched, modified int32
	var upserted types.Array

	db, err := h.b.Database(params.DB)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return 0, 0, nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "update")
		}

		return 0, 0, nil, lazyerrors.Error(err)
	}

	if inTransaction(ctx) {
		for _, u := range params.Updates {
			if u.Upsert {
				if err := checkTransactionCollection(ctx, db, params.Collection, backends.HasTransactionalDDL(ctx), false); err != nil {
					return 0, 0, nil, err
				}
				break
			}
		}
	} else if !retryFor(ctx).allKnown() {
		err = db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: params.Collection})

		switch {
		case err == nil:
			// nothing
		case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionAlreadyExists):
			// nothing
		case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid):
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return 0, 0, nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "insert")
		default:
			return 0, 0, nil, lazyerrors.Error(err)
		}

	}
	c, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return 0, 0, nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "insert")
		}

		return 0, 0, nil, lazyerrors.Error(err)
	}

	indexChecks, err := common.LoadIndexChecks(ctx, c)
	if err != nil {
		return 0, 0, nil, lazyerrors.Error(err)
	}

	retry := retryFor(ctx)
	budget := newValidationReplyBudget(h.MaxBsonObjectSizeBytes)
	for i, u := range params.Updates {
		if err := ctx.Err(); err != nil {
			return 0, 0, nil, err
		}

		if old, ok := retry.lookup(i); ok {
			matched++
			modified += old.Modified
			if old.Upsert != nil {
				item := old.Upsert.DeepCopy()
				item.Set("index", int32(i))
				upserted.Append(item)
			}
			continue
		}
		if u.Multi && oplog.IsRetryableWrite(ctx) {
			writeErrors.Append(WriteErrorDocument(&mongo.WriteError{Index: i, Code: int(handlererrors.ErrInvalidOptions), Message: "Cannot use retryable writes with multi=true"}))
			if params.Ordered {
				break
			}
			continue
		}
		var res *backends.QueryResult
		statementCtx := prepared[i].ctx
		filterCtx := statementCtx
		err := prepared[i].err
		if err == nil {
			qp := backends.QueryParams{IndexHint: u.Hint}
			if !h.DisablePushdown && !common.HasReadCollation(statementCtx) {
				qp.Filter = u.Filter
			}
			filterCtx, err = common.BindTextIndex(statementCtx, c, u.Filter)
			if err != nil {
				return 0, 0, nil, err
			}
			res, err = queryWriteTargets(statementCtx, c, &qp)
			if err != nil {
				err = indexHintError(err)
			}
		}
		if err != nil {
			var commandErr *handlererrors.CommandError
			if !errors.As(err, &commandErr) {
				return 0, 0, nil, err
			}
			writeErrors.Append(WriteErrorDocument(&mongo.WriteError{
				Index: i, Code: int(commandErr.Code()), Message: commandErr.Err().Error(),
			}))
			if params.Ordered {
				break
			}
			continue
		}
		if res.TimeSeries != nil {
			if message := timeSeriesUpdateRestriction(res.TimeSeries, &u, prepared[i].originalFilter); message != "" {
				res.Iter.Close()
				writeErrors.Append(WriteErrorDocument(&mongo.WriteError{
					Index: i, Code: int(handlererrors.ErrInvalidOptions), Message: message,
				}))
				if params.Ordered {
					break
				}
				continue
			}
		} else if u.Multi && u.Update != nil && !u.HasUpdateOperators {
			res.Iter.Close()
			return 0, 0, nil, common.NewUpdateError(
				handlererrors.ErrFailedToParse, "multi update is not supported for replacement-style update", "update",
			)
		}

		closer := iterator.NewMultiCloser()
		defer closer.Close()

		closer.Add(res.Iter)

		iter := common.FilterIterator(filterCtx, res.Iter, closer, u.Filter)

		if !u.Multi {
			iter = common.LimitIterator(iter, closer, 1)
		}

		if res.ExclusiveConnection {
			// Release the reader before the first write. Apply the filter
			// and single-update limit first to bound the buffered matches.
			docs, err := iterator.ConsumeValues(iter)
			closer.Close()
			if err != nil {
				return 0, 0, nil, lazyerrors.Error(err)
			}
			iter = iterator.Values(iterator.ForSlice(docs))
			defer iter.Close()
		}

		result, err := common.UpdateDocument(oplog.WithStatements(statementCtx, i), c, "update", iter, &u, indexChecks)
		if err != nil {
			// A duplicate upsert outside a transaction fails only this statement.
			var be *backends.Error
			if !inTransaction(ctx) && errors.As(err, &be) && be.Code() == backends.ErrorCodeInsertDuplicateID {
				err = handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert,
					fmt.Sprintf("E11000 duplicate key error collection: %s.%s", params.DB, params.Collection))
			}
			var commandErr *handlererrors.CommandError
			if !errors.As(err, &commandErr) {
				return 0, 0, nil, lazyerrors.Error(err)
			}
			switch commandErr.Code() {
			case handlererrors.ErrDocumentValidationFailure, 16746, handlererrors.ErrCannotIndexParallelArrays, handlererrors.ErrDuplicateKeyInsert:
			default:
				return 0, 0, nil, lazyerrors.Error(err)
			}
			entry := WriteErrorDocument(&mongo.WriteError{
				Index: i, Code: int(commandErr.Code()), Message: commandErr.Err().Error(),
			})
			if failure, ok := commandErr.Err().(*handlererrors.ValidationFailure); ok {
				if info := budget.take(failure.Info); info != nil {
					entry.Set("errInfo", info)
				}
			}
			writeErrors.Append(entry)
			if params.Ordered {
				break
			}
			continue
		}

		matched += result.Matched.Count
		modified += result.Modified.Count

		if result.Upserted.Doc != nil {
			doc := result.Upserted.Doc
			item := must.NotFail(types.NewDocument(
				"index", int32(i),
				"_id", must.NotFail(doc.Get("_id")),
			))
			upserted.Append(item)
			retry.save(i, 0, item, nil)

			// in case of upsert, MongoDB sets the matched count to 1
			matched++
		} else if result.Modified.Count > 0 {
			retry.save(i, result.Modified.Count, nil, nil)
		}
	}

	return matched, modified, &upserted, nil
}
