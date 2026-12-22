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
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgDistinct implements `distinct` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgDistinct(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	cursorSession, err := h.sessions.OpenCursorSession(connCtx, document)
	if err != nil {
		return nil, err
	}
	defer watchOperationSession(connCtx, cursorSession.Context())()

	params, err := common.GetDistinctParams(document, h.L)
	if err != nil {
		return nil, err
	}

	if params.MaxTimeMS > 0 {
		var cancel context.CancelFunc
		connCtx, cancel = context.WithTimeout(connCtx, time.Duration(params.MaxTimeMS)*time.Millisecond)
		defer cancel()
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
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, document.Command())
		}

		return nil, lazyerrors.Error(err)
	}

	c, err := db.Collection(params.Collection)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid) {
			msg := fmt.Sprintf("Invalid collection name: %s", params.Collection)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, document.Command())
		}

		return nil, lazyerrors.Error(err)
	}

	hint, err := distinctHint(params.Hint, params.Filter)
	if err != nil {
		return nil, err
	}
	distinct, _, err := h.executeDistinct(connCtx, c, params.Key, params.Filter, hint, measureProfileRead(connCtx))
	if err != nil {
		return nil, handleMaxTimeMSError(err, params.MaxTimeMS, "distinct")
	}
	return h.operationReply(connCtx, document, must.NotFail(types.NewDocument("values", distinct, "ok", float64(1))))
}

func distinctHint(hint any, filter *types.Document) (any, error) {
	if err := validateTextIndexHint(filter, hint); err != nil {
		return nil, err
	}
	return readIndexHint(hint)
}

// executeDistinct consumes the same filtered values for distinct and explain.
func (h *Handler) executeDistinct(ctx context.Context, c backends.Collection, key string, filter *types.Document, hint any, reads *explainReadStats) (*types.Array, int64, error) {
	closer := iterator.NewMultiCloser()
	defer closer.Close()

	var qp backends.QueryParams
	qp.Operation = "distinct"
	qp.IndexHint = hint
	if !h.DisablePushdown && !common.HasReadCollation(ctx) {
		qp.Filter = filter
	}

	// Distinct consumes only its key and the fields observed by its filter. The
	// SQLite backend stores whole SJSON documents, so telling it that bounded
	// field set avoids recursively decoding unrelated large arrays/objects from
	// every candidate. Keep _id as the document invariant expected by handler
	// iterators even though distinct does not return it.
	qp.DecodeFields = distinctDecodeFields(key, filter)
	if !common.HasReadCollation(ctx) && !strings.ContainsRune(key, '.') {
		qp.DistinctField = key
	}

	var candidates *int64
	if reads != nil {
		// A distinct pushdown can discard a hit when the requested field
		// is missing. A single ID has no duplicate rows to collapse.
		if qp.SingleIDEquality() {
			qp.DistinctField = ""
		}
		qp.PlanStats = &reads.plan
		candidates = &reads.candidates
	}

	ctx, err := common.BindTextIndex(ctx, c, filter)
	if err != nil {
		return nil, 0, err
	}

	// TODO https://github.com/FerretDB/FerretDB/issues/3235
	queryRes, err := c.Query(ctx, &qp)
	if err != nil {
		return nil, 0, lazyerrors.Error(indexHintError(err))
	}

	closer.Add(queryRes.Iter)

	iter := common.FilterIterator(ctx, iterator.WithCount(queryRes.Iter, candidates), closer, filter)

	return common.FilterDistinctValues(ctx, iter, key)
}

func distinctDecodeFields(key string, filter *types.Document) []string {
	if filterNeedsWholeDocument(filter) {
		return nil
	}
	fields := make(map[string]struct{})
	collectDecodeFields(filter, fields)
	root, _, _ := strings.Cut(key, ".")
	if root != "" {
		fields[root] = struct{}{}
	}
	res := make([]string, 0, len(fields))
	for field := range fields {
		res = append(res, field)
	}
	slices.Sort(res)
	return res
}
