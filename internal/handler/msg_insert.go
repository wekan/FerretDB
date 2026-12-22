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
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/FerretDB/wire"
	"go.mongodb.org/mongo-driver/mongo"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/decorators/oplog"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Bound optional error information across the entire command, including
// internal insert batches. Keep room for IDs even when large validator
// descriptions exhaust the detail allowance.
type validationReplyBudget struct {
	remaining, details int64
}

func newValidationReplyBudget(maxDocumentSize int) validationReplyBudget {
	limit := min(int64(maxDocumentSize)/4, 4<<20)
	return validationReplyBudget{remaining: limit, details: min(limit/4, 1<<20)}
}

// take consumes a fresh failure document before the handler retains it.
// Charge the BSON element type, terminated field name and encoded value.
func (b *validationReplyBudget) take(info *types.Document) *types.Document {
	if b.remaining <= 0 {
		return nil
	}
	const header = 1 + len("errInfo") + 1
	raw := info.Remove("details")
	base := int64(header) + bson.DocumentSize(info)
	if base > b.remaining {
		return nil
	}
	if detail, ok := raw.(*types.Document); ok {
		size := int64(1+len("details")+1) + bson.DocumentSize(detail)
		if size <= b.details && base+size <= b.remaining {
			info.Set("details", detail)
			b.details -= size
			b.remaining -= size
		}
	}
	if info.Len() == 0 {
		return nil
	}
	b.remaining -= base
	return info
}

// fitWriteReply measures the complete reply once. Trim later errors first
// within each tier, preserving statement indexes, codes and upsert IDs.
func fitWriteReply(reply *types.Document, limit int) error {
	if limit <= 0 {
		limit = types.MaxDocumentLen
	}
	excess := bson.DocumentSize(reply) - int64(limit)
	if excess <= 0 {
		return nil
	}
	raw, _ := reply.Get("writeErrors")
	entries, _ := raw.(*types.Array)
	if entries != nil {
		for _, field := range []string{"details", "errInfo", "errmsg"} {
			for i := entries.Len() - 1; i >= 0; i-- {
				entry := must.NotFail(entries.Get(i)).(*types.Document)
				before := bson.DocumentSize(entry)
				switch field {
				case "details":
					value, _ := entry.Get("errInfo")
					info, _ := value.(*types.Document)
					if info == nil || !info.Has(field) {
						continue
					}
					info.Remove(field)
					if info.Len() == 0 {
						entry.Remove("errInfo")
					}
				case "errInfo":
					entry.Remove(field)
				case "errmsg":
					entry.Set(field, "")
				}
				excess -= before - bson.DocumentSize(entry)
				if excess <= 0 {
					return nil
				}
			}
		}
	}
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBSONObjectTooLarge,
		"Write reply exceeds the maximum BSON size. Writes may already have succeeded.")
}

// WriteErrorDocument returns a document representation of the write error.
//
// Find a better place for this function.
// TODO https://github.com/FerretDB/FerretDB/issues/3263
func WriteErrorDocument(we *mongo.WriteError) *types.Document {
	return must.NotFail(types.NewDocument(
		"index", int32(we.Index),
		"code", int32(we.Code),
		"errmsg", we.Message,
	))
}

// MsgInsert implements `insert` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgInsert(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := writeCommandDocument(connCtx, msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	connCtx = common.WithValidationBypass(connCtx, document)
	params, err := common.GetInsertParams(document, h.L)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	connCtx, err = h.writeStatements(connCtx, document, params.Docs.Len())
	if err != nil {
		return nil, err
	}

	db, err := h.b.Database(params.DB)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "insert")
		}

		return nil, lazyerrors.Error(err)
	}

	c, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "insert")
		}

		return nil, lazyerrors.Error(err)
	}

	indexChecks, err := common.LoadIndexChecks(connCtx, c)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	docsIter := params.Docs.Iterator()
	defer docsIter.Close()

	retry := retryFor(connCtx)
	var inserted, replayed int32
	var writeErrors []*mongo.WriteError
	validationInfo := make(map[int]*types.Document)
	budget := newValidationReplyBudget(h.MaxBsonObjectSizeBytes)

	// A transaction aborts at the first write error even for unordered
	// commands. Validate and write one document at a time so an earlier
	// duplicate key takes precedence over a later validation failure.
	transactional := inTransaction(connCtx)
	batchSize := h.BatchSize
	if transactional {
		params.Ordered = true
		batchSize = 1
	}
	var done bool
	for !done {
		docs := make([]*types.Document, 0, batchSize)
		docsIndexes := make([]int, 0, batchSize)

		for j := 0; j < batchSize; j++ {
			if err := connCtx.Err(); err != nil {
				return nil, err
			}

			var i int
			var d any

			i, d, err = docsIter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				done = true
				break
			}

			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			if _, ok := retry.lookup(i); ok {
				replayed++
				continue
			}
			doc := d.(*types.Document)

			if !doc.Has("_id") {
				doc.Set("_id", types.NewObjectID())
			}

			// TODO https://github.com/FerretDB/FerretDB/issues/3454
			if err = doc.ValidateData(); err == nil {
				if code, err := indexChecks.ValidateWrite(connCtx, doc, nil); err != nil {
					if failure, ok := err.(*handlererrors.ValidationFailure); ok {
						if info := budget.take(failure.Info); info != nil {
							validationInfo[i] = info
						}
					}
					writeErrors = append(writeErrors, &mongo.WriteError{
						Index: i, Code: int(code), Message: err.Error(),
					})
					if params.Ordered {
						break
					}
					continue
				}
				docs = append(docs, doc)
				docsIndexes = append(docsIndexes, i)

				continue
			}

			var ve *types.ValidationError
			if !errors.As(err, &ve) {
				return nil, lazyerrors.Error(err)
			}

			var code handlererrors.ErrorCode
			switch ve.Code() {
			case types.ErrValidation, types.ErrIDNotFound:
				code = handlererrors.ErrBadValue
			case types.ErrWrongIDType:
				code = handlererrors.ErrInvalidID
			default:
				panic(fmt.Sprintf("Unknown error code: %v", ve.Code()))
			}

			writeErrors = append(writeErrors, &mongo.WriteError{
				Index:   i,
				Code:    int(code),
				Message: ve.Error(),
			})

			if params.Ordered {
				break
			}
		}

		if len(docs) == 0 {
			if params.Ordered && len(writeErrors) > 0 {
				break
			}
			continue
		}
		if err := connCtx.Err(); err != nil {
			return nil, err
		}
		if _, err = c.InsertAll(oplog.WithStatements(connCtx, docsIndexes...), &backends.InsertAllParams{Recheck: indexChecks.RecheckValidation(nil), Docs: docs}); err == nil {
			inserted += int32(len(docs))
			for _, idx := range docsIndexes {
				retry.save(idx, 0, nil, nil)
			}

			if params.Ordered && len(writeErrors) > 0 {
				break
			}

			continue
		}

		// A conflict requires a new transaction. Replaying a failed batch in
		// the aborted transaction would mask the original retryable error.
		if errors.Is(err, backends.ErrTransactionConflict) {
			return nil, err
		}

		// A failed transactional statement must not be replayed.
		for j, doc := range docs {
			if err := connCtx.Err(); err != nil {
				return nil, err
			}

			if !transactional {
				_, err = c.InsertAll(oplog.WithStatements(connCtx, docsIndexes[j]), &backends.InsertAllParams{
					Recheck: indexChecks.RecheckValidation(nil),
					Docs:    []*types.Document{doc},
				})
			}
			if err == nil {
				inserted++
				retry.save(docsIndexes[j], 0, nil, nil)

				continue
			}

			var writeError mongo.WriteError
			var commandErr *handlererrors.CommandError
			var measurementErr *backends.InvalidTimeSeriesMeasurementError
			switch {
			case backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID):
				writeError.Code = int(handlererrors.ErrDuplicateKeyInsert)
				writeError.Message = fmt.Sprintf(`E11000 duplicate key error collection: %s.%s`, params.DB, params.Collection)
			case errors.As(err, &commandErr) && commandErr.Code() == handlererrors.ErrDocumentValidationFailure:
				writeError.Code = int(commandErr.Code())
				writeError.Message = commandErr.Err().Error()
				if failure, ok := commandErr.Err().(*handlererrors.ValidationFailure); ok {
					if info := budget.take(failure.Info); info != nil {
						validationInfo[docsIndexes[j]] = info
					}
				}
			case errors.As(err, &measurementErr):
				writeError.Code = int(handlererrors.ErrBadValue)
				writeError.Message = measurementErr.Error()
			case errors.As(err, &commandErr) && (commandErr.Code() == handlererrors.ErrHashedIndexArray || commandErr.Code() == 16746 || commandErr.Code() == handlererrors.ErrCannotIndexParallelArrays):
				writeError.Code = int(commandErr.Code())
				writeError.Message = commandErr.Err().Error()
			default:
				return nil, lazyerrors.Error(err)
			}
			writeError.Index = docsIndexes[j]
			writeErrors = append(writeErrors, &writeError)

			if params.Ordered {
				done = true
				break
			}
		}
	}

	if inserted > 0 {
		h.trimCappedByCount(connCtx, db, params.Collection)
	}

	res := must.NotFail(types.NewDocument(
		"n", inserted+replayed,
	))

	if len(writeErrors) > 0 {
		slices.SortFunc(writeErrors, func(a, b *mongo.WriteError) int {
			return cmp.Compare(a.Index, b.Index)
		})

		array := types.MakeArray(len(writeErrors))
		for _, we := range writeErrors {
			entry := WriteErrorDocument(we)
			if info := validationInfo[we.Index]; info != nil {
				entry.Set("errInfo", info)
			}
			array.Append(entry)
		}

		res.Set("writeErrors", array)
	}

	res.Set("ok", float64(1))

	return h.operationReply(connCtx, document,
		res,
	)
}
