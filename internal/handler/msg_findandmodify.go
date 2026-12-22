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
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// findAndModifyResult represents information about modification made.
type findAndModifyResult struct {
	changed        bool
	updateExisting any
	upserted       any
	value          any
	modified       int32
}

// MsgFindAndModify implements `findAndModify` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgFindAndModify(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := writeCommandDocument(connCtx, msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	connCtx = common.WithValidationBypass(connCtx, document)
	params, err := common.GetFindAndModifyParams(document, h.L)
	if err != nil {
		return nil, err
	}
	connCtx, err = h.writeStatements(connCtx, document, 1)
	if err != nil {
		return nil, err
	}

	retry := retryFor(connCtx)
	if old, ok := retry.lookup(0); ok {
		return h.operationReply(connCtx, document, old.Image.DeepCopy())
	}
	connCtx, err = findAndModifyCollation(connCtx, document, params)
	if err != nil {
		return nil, err
	}
	pipeline, err := h.prepareFindAndModify(connCtx, document, params)
	if err != nil {
		return nil, err
	}

	var resDoc *types.Document

	res, err := h.findAndModifyDocument(connCtx, params, pipeline, false)
	if err != nil {
		return nil, handleUpdateError(params.DB, params.Collection, "findAndModify", err)
	}

	if m, ok := connCtx.Value(profileModifyKey{}).(*profileModify); ok {
		m.executed = true
		m.remove = params.Remove
		switch {
		case params.Remove:
			m.deleted = res.modified
		case res.upserted != nil:
			m.upserted = 1
		default:
			m.matched = res.modified
			if res.changed {
				m.modified = 1
			}
		}
	}

	lastError := must.NotFail(types.NewDocument(
		"n", res.modified,
	))

	if res.updateExisting != nil {
		lastError.Set("updatedExisting", res.updateExisting)
	}

	if res.upserted != nil {
		lastError.Set("upserted", res.upserted)
	}

	resDoc = must.NotFail(types.NewDocument(
		"lastErrorObject", lastError,
		"value", res.value,
	))

	resDoc.Set("ok", float64(1))
	if res.changed {
		retry.save(0, 0, nil, resDoc)
	}

	return h.operationReply(connCtx, document,
		resDoc,
	)
}

// prepareFindAndModify validates and binds expressions for the command and its explain.
func (h *Handler) prepareFindAndModify(connCtx context.Context, document *types.Document, params *common.FindAndModifyParams) ([]aggregations.Stage, error) {
	if err := common.ValidateMatchFilter(params.Query); err != nil {
		return nil, err
	}

	if params.Update != nil {
		if err := common.ValidateUpdateOperators(document.Command(), params.Update); err != nil {
			return nil, err
		}
	}

	vars, err := h.writeCommandBindings(connCtx, document, params.Let)
	if err != nil {
		return nil, err
	}
	_, params.Query, err = bindUpdateVariables(connCtx, "findAndModify", params.Aggregation, vars, nil, params.Query)
	if err != nil {
		return nil, err
	}
	pipeline, err := compileUpdatePipeline(connCtx, "findAndModify", params.Aggregation, vars)
	if err != nil {
		return nil, err
	}

	return pipeline, nil
}

// findAndModifyDocument finds and modifies a single document.
// Upon finding a document, if `remove` flag is set that document is removed,
// otherwise it updates the document applying operators if any.
// When no document is found, an upsert can insert one. Explain evaluates the same
// operation without calling the write methods.
func (h *Handler) findAndModifyDocument(ctx context.Context, params *common.FindAndModifyParams, pipeline []aggregations.Stage, explain bool) (*findAndModifyResult, error) {
	db, err := h.b.Database(params.DB)
	if err != nil {
		// TODO https://github.com/FerretDB/FerretDB/issues/2168
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "findAndModify")
		}

		return nil, lazyerrors.Error(err)
	}

	if inTransaction(ctx) && params.Upsert {
		if err := checkTransactionCollection(ctx, db, params.Collection, backends.HasTransactionalDDL(ctx), false); err != nil {
			return nil, err
		}
	}
	c, err := db.Collection(params.Collection)
	if err != nil {
		// TODO https://github.com/FerretDB/FerretDB/issues/2168
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "findAndModify")
		}

		return nil, lazyerrors.Error(err)
	}

	cancel := func() {}
	if params.MaxTimeMS != 0 {
		// TODO https://github.com/FerretDB/FerretDB/issues/2168
		ctx, cancel = context.WithTimeout(ctx, time.Duration(params.MaxTimeMS)*time.Millisecond)
	}

	// closer accumulates all things that should be closed / canceled.
	closer := iterator.NewMultiCloser(iterator.CloserFunc(cancel))
	defer closer.Close()

	var indexChecks common.IndexChecks
	if !params.Remove {
		indexChecks, err = common.LoadIndexChecks(ctx, c)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}
	}

	qp := backends.QueryParams{IndexHint: params.Hint}
	if !h.DisablePushdown && !common.HasReadCollation(ctx) {
		qp.Filter = params.Query
	}

	ctx, err = common.BindTextIndex(ctx, c, params.Query)
	if err != nil {
		return nil, err
	}

	queryRes, err := queryWriteTargets(ctx, c, &qp)
	if err != nil {
		return nil, lazyerrors.Error(indexHintError(err))
	}

	closer.Add(queryRes.Iter)

	if queryRes.TimeSeries != nil && !params.Remove {
		message := timeSeriesUpdateRestriction(queryRes.TimeSeries, &common.Update{Upsert: params.Upsert}, params.Query)
		return nil, common.NewUpdateError(handlererrors.ErrInvalidOptions, message, "findAndModify")
	}

	iter := common.FilterIterator(ctx, queryRes.Iter, closer, params.Query)

	iter, err = common.SortIterator(ctx, iter, closer, params.Sort)
	if err != nil {
		var pathErr *types.PathError
		if errors.As(err, &pathErr) && pathErr.Code() == types.ErrPathElementEmpty {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrPathContainsEmptyElement,
				"FieldPath field names may not be empty strings.",
				"findAndModify",
			)
		}

		return nil, lazyerrors.Error(err)
	}

	// findAndModify modifies a single document
	iter = common.LimitIterator(iter, closer, 1)

	result := &findAndModifyResult{
		value: types.Null,
	}

	if params.Remove {
		var doc *types.Document

		_, doc, err = iter.Next()
		if err != nil && !errors.Is(err, iterator.ErrIteratorDone) {
			return nil, lazyerrors.Error(err)
		}

		if doc != nil {
			result.changed = true
			if !explain {
				queryRes.Iter.Close()

				var deletion backends.DeleteAllParams
				if queryRes.TimeSeries != nil {
					deletion.RecordIDs = []int64{doc.RecordID()}
				} else {
					deletion.IDs = []any{must.NotFail(doc.Get("_id"))}
				}

				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if _, err = c.DeleteAll(ctx, &deletion); err != nil {
					return nil, lazyerrors.Error(err)
				}
			}
			result.modified = 1
			result.value = doc
		}

		return result, nil
	}

	// Single-connection stores must release the reader before starting
	// the write. Buffer at most one match and keep the command deadline.
	if queryRes.ExclusiveConnection && !explain {
		docs, readErr := iterator.ConsumeValues(iter)
		queryRes.Iter.Close()
		if readErr != nil {
			return nil, lazyerrors.Error(readErr)
		}
		iter = iterator.Values(iterator.ForSlice(docs))
		defer iter.Close()
	}

	// handle update and upsert

	update := &common.Update{
		Filter:             params.Query,
		Update:             params.Update,
		Pipeline:           pipeline,
		Upsert:             params.Upsert,
		HasUpdateOperators: params.HasUpdateOperators,
		ArrayFilters:       params.ArrayFilters,
	}

	// TODO https://github.com/FerretDB/FerretDB/issues/2168
	var updateRes *common.UpdateResult
	if explain {
		updateRes, err = common.ExplainUpdateDocument(ctx, "findAndModify", iter, update, indexChecks)
	} else {
		updateRes, err = common.UpdateDocument(ctx, c, "findAndModify", iter, update, indexChecks)
	}
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	result.updateExisting = false

	result.changed = updateRes.Upserted.Doc != nil || updateRes.Modified.Count > 0
	if updateRes.Upserted.Doc != nil {
		doc := updateRes.Upserted.Doc
		result.modified = 1
		result.upserted = must.NotFail(doc.Get("_id"))

		if params.ReturnNewDocument {
			result.value = doc
		}
	} else if updateRes.Matched.Count > 0 {
		result.modified = 1
		result.updateExisting = true

		result.value = updateRes.Matched.Doc
		if params.ReturnNewDocument && updateRes.Modified.Doc != nil {
			result.value = updateRes.Modified.Doc
		}
	}

	return result, nil
}

// handleUpdateError coverts backend/validation error returned from update operation
// into CommandError or WriteError based on the command.
func handleUpdateError(db, coll, command string, err error) error {
	var be *backends.Error
	var ve *types.ValidationError
	var ce *handlererrors.CommandError

	if errors.As(err, &ce) && (ce.Code() == 16746 || ce.Code() == handlererrors.ErrCannotIndexParallelArrays) {
		return common.NewUpdateError(ce.Code(), ce.Err().Error(), command)
	}

	if errors.As(err, &be) && be.Code() == backends.ErrorCodeInsertDuplicateID {
		err = common.NewUpdateError(
			handlererrors.ErrDuplicateKeyInsert,
			fmt.Sprintf(`E11000 duplicate key error collection: %s.%s`, db, coll),
			command,
		)
	} else if errors.As(err, &ve) {
		err = validationErrToUpdateErr(command, ve)
	}

	return err
}

// validationErrToUpdateErr converts validation error into CommandError or WriteError based on the command.
func validationErrToUpdateErr(command string, ve *types.ValidationError) error {
	var code handlererrors.ErrorCode

	switch ve.Code() {
	case types.ErrValidation, types.ErrIDNotFound:
		code = handlererrors.ErrBadValue
	case types.ErrWrongIDType:
		code = handlererrors.ErrInvalidID
	default:
		panic(fmt.Sprintf("unknown error code: %v", ve.Code()))
	}

	return common.NewUpdateError(code, ve.Error(), command)
}

func findAndModifyCollation(ctx context.Context, cmd *types.Document, p *common.FindAndModifyParams) (context.Context, error) {
	return prepareWriteScan(ctx, cmd.Command(), p.Collation, p.Query, &p.Hint)
}
