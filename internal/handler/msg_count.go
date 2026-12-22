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

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgCount implements `count` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgCount(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	cursorSession, err := h.sessions.OpenCursorSession(connCtx, document)
	if err != nil {
		return nil, err
	}
	defer watchOperationSession(connCtx, cursorSession.Context())()

	params, err := common.GetCountParams(document, h.L)
	if err != nil {
		return nil, err
	}

	connCtx, err = legacyReadCollation(connCtx, document, params.Filter)
	if err != nil {
		return nil, err
	}
	if err := validateLegacySystemVariables(connCtx, params.Filter); err != nil {
		return nil, err
	}

	db, err := h.b.Database(params.DB)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s.%s'", params.DB, params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "count")
		}

		return nil, lazyerrors.Error(err)
	}

	c, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, "count")
		}

		return nil, lazyerrors.Error(err)
	}

	count, err := h.executeCount(connCtx, c, params, measureProfileRead(connCtx))
	if err != nil {
		return nil, err
	}
	var n any = count.counted
	if count.counted <= math.MaxInt32 {
		n = int32(count.counted)
	}
	return h.operationReply(connCtx, document, must.NotFail(types.NewDocument("n", n, "ok", float64(1))))
}

// countExecution holds the work completed by the count stage.
type countExecution struct {
	counted int64
	skipped int64
	fast    bool
}

// executeCount applies the same filter, skip, and limit for count and explain.
func (h *Handler) executeCount(ctx context.Context, c backends.Collection, params *common.CountParams, reads *explainReadStats) (countExecution, error) {
	var stats countExecution
	if err := validateTextIndexHint(params.Filter, params.Hint); err != nil {
		return stats, err
	}
	hint, err := readIndexHint(params.Hint)
	if err != nil {
		return stats, err
	}
	if hint == nil && !h.DisablePushdown && matchesAll(params.Filter) {
		res, err := c.CountAll(ctx, new(backends.CountAllParams))
		if err != nil {
			return stats, lazyerrors.Error(err)
		}
		stats.fast = true
		if reads != nil {
			reads.plan.Summary = "RECORD_STORE_FAST_COUNT"
		}
		stats.skipped = params.Skip
		stats.counted = max(res.Count-params.Skip, 0)
		if params.Limit > 0 {
			stats.counted = min(stats.counted, params.Limit)
		}
		return stats, nil
	}

	qp := &backends.QueryParams{
		Operation:    "count",
		IndexHint:    hint,
		DecodeFields: filterDecodeFields(params.Filter),
	}
	if !h.DisablePushdown && !common.HasReadCollation(ctx) {
		qp.Filter = params.Filter
	}
	var candidates *int64
	if reads != nil {
		qp.PlanStats = &reads.plan
		candidates = &reads.candidates
	}
	ctx, err = common.BindTextIndex(ctx, c, params.Filter)
	if err != nil {
		return stats, err
	}

	res, err := c.Query(ctx, qp)
	if err != nil {
		return stats, lazyerrors.Error(indexHintError(err))
	}
	closer := iterator.NewMultiCloser(res.Iter)
	defer closer.Close()
	iter := common.FilterIterator(ctx, iterator.WithCount(res.Iter, candidates), closer, params.Filter)
	for params.Limit == 0 || stats.counted < params.Limit {
		_, _, err := iter.Next()
		switch {
		case errors.Is(err, iterator.ErrIteratorDone):
			return stats, nil
		case err != nil:
			return stats, lazyerrors.Error(err)
		case stats.skipped < params.Skip:
			stats.skipped++
		default:
			stats.counted++
		}
	}
	return stats, nil
}
