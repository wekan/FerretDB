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

	"github.com/FerretDB/FerretDB/internal/backends/decorators/oplog"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
)

// writeStatements validates the whole batch before the first storage call.
// Statement numbering belongs to the wire request, including skipped rows.
func (h *Handler) writeStatements(ctx context.Context, doc *types.Document, count int) (context.Context, error) {
	var base int32
	var ids []int32
	if value, _ := doc.Get("stmtId"); value != nil && value != types.Null {
		var ok bool
		base, ok = value.(int32)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "stmtId must be an int32")
		}
	}
	if value, _ := doc.Get("stmtIds"); value != nil && value != types.Null {
		a, ok := value.(*types.Array)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "stmtIds must be an array")
		}
		if doc.Has("stmtId") {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Cannot specify both stmtId and stmtIds")
		}
		if a.Len() != count {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidLength, "Number of statement ids must match the number of batch entries")
		}
		ids = make([]int32, count)
		for i := range ids {
			item, _ := a.Get(i)
			ids[i], ok = item.(int32)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "stmtIds elements must be int32")
			}
		}
	}
	if h.ReplSetName == "" || inTransaction(ctx) || !doc.Has("txnNumber") || !doc.Has("lsid") {
		return ctx, nil
	}
	raw, _ := doc.Get("txnNumber")
	number, ok := raw.(int64)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "txnNumber must be an int64")
	}
	if number < 0 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "txnNumber must be non-negative")
	}
	id, user, err := session.TransactionIdentity(ctx, doc)
	if err != nil {
		return nil, err
	}
	return oplog.WithRetryableWrite(ctx, sessionKeyDocument(id, user), number, base, ids), nil
}
