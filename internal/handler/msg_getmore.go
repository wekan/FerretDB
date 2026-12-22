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
	"log/slog"
	"math"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/ctxutil"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgGetMore implements `getMore` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgGetMore(connCtx context.Context, msg *wire.OpMsg) (response *wire.OpMsg, resultErr error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	db, err := common.GetRequiredParam[string](document, "$db")
	if err != nil {
		return nil, err
	}

	// Use ExtractParam.
	// TODO https://github.com/FerretDB/FerretDB/issues/2859
	v, _ := document.Get("collection")
	if v == nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrMissingField,
			"BSON field 'getMore.collection' is missing but a required field",
			document.Command(),
		)
	}

	collection, ok := v.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf(
				"BSON field 'getMore.collection' is the wrong type '%s', expected type 'string'",
				handlerparams.AliasFromType(v),
			),
			document.Command(),
		)
	}

	if collection == "" {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrInvalidNamespace,
			"Collection names cannot be empty",
			document.Command(),
		)
	}

	cursorID, err := common.GetRequiredParam[int64](document, document.Command())
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			"BSON field 'getMore.getMore' is the wrong type, expected type 'long'",
			document.Command(),
		)
	}

	v, _ = document.Get("maxTimeMS")

	maxTimeMSPresent := v != nil

	// GetOptionalParam cannot be used to set default value, as we need to return error if
	// maxTimeMS was provided for non-awaitData cursors.
	if v == nil {
		v = int64(1000)
	}

	// cannot use other existing handlerparams function, they return different error codes
	maxTimeMS, err := handlerparams.GetWholeNumberParam(v)
	if err != nil {
		switch {
		case errors.Is(err, handlerparams.ErrUnexpectedType):
			if _, ok = v.(types.NullType); ok {
				return nil, handlererrors.NewCommandErrorMsgWithArgument(
					handlererrors.ErrBadValue,
					"maxTimeMS must be a number",
					document.Command(),
				)
			}

			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrTypeMismatch,
				fmt.Sprintf(
					`BSON field 'getMore.maxTimeMS' is the wrong type '%s', expected types '[long, int, decimal, double]'`,
					handlerparams.AliasFromType(v),
				),
				document.Command(),
			)
		case errors.Is(err, handlerparams.ErrNotWholeNumber):
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				"maxTimeMS has non-integral value",
				document.Command(),
			)
		case errors.Is(err, handlerparams.ErrLongExceededPositive) || errors.Is(err, handlerparams.ErrLongExceededNegative):
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf("%s value for maxTimeMS is out of range", types.FormatAnyValue(v)),
				document.Command(),
			)
		default:
			return nil, lazyerrors.Error(err)
		}
	}

	if maxTimeMS < int64(0) || maxTimeMS > math.MaxInt32 {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf("%v value for maxTimeMS is out of range", v),
			document.Command(),
		)
	}

	// Handle comment.
	// TODO https://github.com/FerretDB/FerretDB/issues/2986

	owner := cursorOwner(connCtx)

	// Use ExtractParam.
	// TODO https://github.com/FerretDB/FerretDB/issues/2859
	c := h.cursors.Get(cursorID)
	if c == nil || c.Owner != owner {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrCursorNotFound,
			fmt.Sprintf("cursor id %d not found", cursorID),
			document.Command(),
		)
	}

	stream, isChangeStream := c.Data.(*changeStreamCursor)
	if maxTimeMSPresent && c.Type != cursor.TailableAwait && !isChangeStream {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"cannot set maxTimeMS on getMore command for a non-awaitData cursor",
			document.Command(),
		)
	}

	v, _ = document.Get("batchSize")
	if v == nil {
		v = int32(0)
	}

	batchSize, err := handlerparams.GetValidatedNumberParamWithMinValue(document.Command(), "batchSize", v, 0)
	if err != nil {
		return nil, err
	}

	if c.DB != db || c.Collection != collection {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrUnauthorized,
			fmt.Sprintf(
				"Requested getMore on namespace '%s.%s', but cursor belongs to a different namespace %s.%s",
				db,
				collection,
				c.DB,
				c.Collection,
			),
			document.Command(),
		)
	}

	if err := h.sessions.TouchCursorSession(connCtx, document, c.Session); err != nil {
		return nil, err
	}
	lifetime := session.TransactionLifetime(connCtx)
	switch {
	case c.Transaction == lifetime:
	case c.Transaction == nil:
		return nil, handlererrors.NewCommandErrorMsg(50739, "Cannot continue a non-transactional cursor in a transaction")
	case lifetime == nil:
		return nil, handlererrors.NewCommandErrorMsg(50740, "Cannot continue a transaction cursor outside its transaction")
	default:
		return nil, handlererrors.NewCommandErrorMsg(50741, "Cannot continue a cursor in a different transaction")
	}
	if c.Session != nil {
		var cancel context.CancelFunc
		connCtx, cancel = context.WithCancel(connCtx)
		stop := context.AfterFunc(c.Session.Context(), cancel)
		defer cancel()
		defer stop()
		defer func() {
			if resultErr != nil && c.Session.Context().Err() != nil {
				resultErr = handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrCursorNotFound,
					fmt.Sprintf("cursor id %d belongs to an ended session", cursorID), document.Command())
			}
		}()
	}

	if !c.BeginBatch() {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrCursorNotFound, fmt.Sprintf("cursor id %d not found", cursorID), document.Command(),
		)
	}
	defer c.EndBatch()

	// A tail poll installs a request-scoped iterator and notification.
	// Keep concurrent getMore requests from consuming another poll's reads
	// between Reset and Close.
	if c.Type == cursor.Tailable || c.Type == cursor.TailableAwait {
		data := c.Data.(*findCursorData)
		data.tailMu.Lock()
		defer data.tailMu.Unlock()
		if err := connCtx.Err(); err != nil {
			return nil, err
		}
	}

	if c.Cancel != nil {
		interrupt := func() {
			cause := context.Cause(connCtx)
			if cause != nil && (lifetime != nil || errors.Is(cause, errOperationKilled)) {
				c.Cancel(cause)
			}
		}
		stop := context.AfterFunc(connCtx, interrupt)
		defer func() {
			stop()
			interrupt()
		}()
	}

	if isChangeStream {
		if batchSize == 0 {
			// Change-stream batches are already bounded by their BSON size.
			batchSize = math.MaxInt64
		}
		batch, err := stream.readBatch(connCtx, batchSize, time.Duration(maxTimeMS)*time.Millisecond)
		if err != nil {
			c.Close()
			return nil, err
		}
		profileJournalRead(connCtx, batch.recordsExamined)
		if batch.exhausted {
			c.Close()
			return h.changeStreamReply(0, db+"."+collection, "nextBatch", batch)
		}
		c.RecordBatch(batch.documents.Len())
		return h.changeStreamReply(c.ID, db+"."+collection, "nextBatch", batch)
	}

	if batchSize == 0 {
		batchSize = math.MaxInt64
	}
	defer c.Budget.Start()()
	nextBatch, exhausted, err := h.makeNextBatch(connCtx, c, batchSize)
	if c.Budget.Expired() {
		c.Close()
		return nil, maxTimeMSExpiredError("getMore")
	}
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	switch c.Type {
	case cursor.Normal:
		if exhausted {
			finishAggregateProfile(connCtx, c.Aggregate)
			// The cursor is already closed and removed;
			// let the client know that there are no more results.
			cursorID = 0
		}

	case cursor.Tailable:
		if nextBatch.Len() == 0 {
			// The previous iterator is already closed there.

			data := c.Data.(*findCursorData)

			var queryRes *backends.QueryResult

			qp := *data.qp
			qp.StartRecordID = c.LastRecordID()
			queryRes, err = data.coll.Query(connCtx, &qp)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			closer := iterator.NewMultiCloser()
			defer closer.Close()

			iter, err := h.makeFindIter(common.WithTextIndex(connCtx, data.textIndex), profileTailSource(connCtx, c, queryRes.Iter), closer, data.findParams, queryRes.Ordered)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			if err = c.Reset(iter); err != nil {
				return nil, lazyerrors.Error(err)
			}

			// This iterator uses the request context. Resume from the last
			// delivered record when another getMore starts a fresh query.
			defer c.Close()
			nextBatch, _, err = h.makeNextBatch(connCtx, c, batchSize)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}
		}

	case cursor.TailableAwait:
		if nextBatch.Len() == 0 {
			nextBatch, err = h.awaitData(connCtx, &awaitDataParams{
				cursor:    c,
				batchSize: batchSize,
				maxTimeMS: maxTimeMS,
			})
			if err != nil {
				return nil, lazyerrors.Error(err)
			}
		}

	default:
		panic(fmt.Sprintf("unknown cursor type %s", c.Type))
	}

	c.RecordBatch(nextBatch.Len())
	return h.operationReply(connCtx, document,
		must.NotFail(types.NewDocument(
			"cursor", must.NotFail(types.NewDocument(
				"nextBatch", nextBatch,
				"id", cursorID,
				"ns", db+"."+collection,
			)),
			"ok", float64(1),
		)),
	)
}

// A refreshed iterator lives for one getMore only. Charge checkpoint
// reads in Reset and all subsequent polls directly to that request.
func profileTailSource(ctx context.Context, c *cursor.Cursor, source types.DocumentsIterator) types.DocumentsIterator {
	if c.Candidates == nil {
		return source
	}
	if reads := measureProfileRead(ctx); reads != nil {
		return iterator.WithCount(source, &reads.candidates)
	}
	return source
}

// makeNextBatch returns the next batch of documents from the cursor.
func (h *Handler) makeNextBatch(ctx context.Context, c *cursor.Cursor, batchSize int64) (*types.Array, bool, error) {
	// One getMore can drain an existing iterator and poll several more.
	var examined int64
	var keys cursor.KeyCount
	docs, exhausted, err := c.ReadBatchMeasured(batchSize, &examined, &keys)
	if r, ok := ctx.Value(profileReadKey{}).(*profileRead); ok && c.Candidates != nil {
		if r.stats == nil {
			r.stats = new(explainReadStats)
		}
		r.aggregateKeys = keys
		r.stats.candidates += examined
		r.stats.plan.Summary = c.PlanSummary
		r.stats.plan.IndexesUsed = c.PlanIndexes
		r.findBatch = c.Origin == "find" && c.Type == cursor.Normal
		if data, ok := c.Data.(*findCursorData); ok && r.findBatch {
			r.stats.plan.KeyPerCandidate = data.keyPerCandidate
		}
	}
	if err != nil {
		return nil, false, indexHintError(err)
	}

	h.L.Debug(
		"Got next batch",
		slog.Int64("cursor_id", c.ID),
		slog.String("type", c.Type.String()),
		slog.Int("count", len(docs)),
		slog.Int64("batch_size", batchSize),
	)

	nextBatch := types.MakeArray(len(docs))
	for _, doc := range docs {
		nextBatch.Append(doc)
	}

	return nextBatch, exhausted, nil
}

// awaitDataParams contains parameters that can be passed to awaitData function.
type awaitDataParams struct {
	cursor    *cursor.Cursor
	maxTimeMS int64
	batchSize int64
}

type oplogNotifier interface {
	Notifications() <-chan struct{}
}

// awaitData stops the goroutine, and waits for a new data for the cursor.
// If there's a new document, or the maxTimeMS have passed it returns the nextBatch.
func (h *Handler) awaitData(ctx context.Context, params *awaitDataParams) (resBatch *types.Array, err error) {
	resBatch = types.MakeArray(0)

	closer := iterator.NewMultiCloser()
	defer closer.Close()

	c := params.cursor
	data := c.Data.(*findCursorData)

	sleepDur := time.Duration(params.maxTimeMS) * time.Millisecond
	ctx, cancel := context.WithTimeout(ctx, sleepDur)

	defer func() {
		cancel()

		if err == nil {
			return
		}

		// Return empty batch and no error if context timeout exceeded
		if errors.Is(err, context.DeadlineExceeded) {
			resBatch = types.MakeArray(0)
			err = nil

			return
		}

		err = lazyerrors.Error(err)
	}()

	for {
		// Query the backlog before waiting. A full batch can leave documents
		// behind even when no further write will generate a notification.
		if data.notifier != nil {
			data.notification = data.notifier.Notifications()
		}

		var queryRes *backends.QueryResult

		qp := *data.qp
		qp.StartRecordID = c.LastRecordID()
		queryRes, err = data.coll.Query(ctx, &qp)
		if err != nil {
			return
		}

		var iter types.DocumentsIterator

		iter, err = h.makeFindIter(common.WithTextIndex(ctx, data.textIndex), profileTailSource(ctx, c, queryRes.Iter), closer, data.findParams, queryRes.Ordered)
		if err != nil {
			return
		}

		if err = c.Reset(iter); err != nil {
			return
		}

		resBatch, _, err = h.makeNextBatch(ctx, c, params.batchSize)
		if err != nil {
			return
		}
		if resBatch.Len() != 0 {
			// Return the documents found by this notification immediately. Waiting at
			// the top of the next iteration first makes every tailable cursor one
			// notification behind: a lone write remains invisible until a second
			// write or the getMore timeout wakes the cursor.
			// Release this request-scoped iterator. The next getMore resumes
			// at the last delivered record, including any deferred document.
			c.Close()
			return
		}

		// No new data yet: wait before re-running the query. This backend has no
		// server-side "new data" signal for a capped tailable cursor (unlike a real
		// capped collection), so awaitData polls by re-running the query. A very short
		// interval means a client that keeps a tailable+awaitData cursor open with no
		// other activity — e.g. a driver tailing a capped operations log (oplog) — re-runs
		// that query continuously and pins CPU even when completely idle. Poll at a calmer
		// interval, bounded by the remaining maxTimeMS budget (ctxutil.Sleep returns as
		// soon as ctx's deadline passes), so new-data latency stays within that budget.
		if data.notifier == nil {
			ctxutil.Sleep(ctx, tailableAwaitPollInterval())
		} else {
			select {
			case <-ctx.Done():
				err = ctx.Err()
				return
			case <-data.notification:
			}
		}
	}
}

// tailableAwaitPollInterval is how long awaitData waits between re-checking a
// tailable+awaitData cursor for new data. The historical 10ms made a continuously
// tailed, otherwise-idle cursor re-run its query ~100 times/second forever, pinning
// CPU. Default to a calmer 500ms — still well within a typical 1s awaitData budget, so
// new-data latency stays low — and allow tuning via FERRETDB_TAILABLE_AWAIT_POLL_MS
// (a value of 0 or less falls back to the default rather than busy-looping).
func tailableAwaitPollInterval() time.Duration {
	ms := envInt("FERRETDB_TAILABLE_AWAIT_POLL_MS", 500)
	if ms <= 0 {
		ms = 500
	}

	return time.Duration(ms) * time.Millisecond
}
