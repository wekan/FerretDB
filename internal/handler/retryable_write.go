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
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
)

// writeStatements validates the whole batch before the first storage call.
// Statement numbering belongs to the wire request, including skipped rows.
func (h *Handler) writeStatements(ctx context.Context, doc *types.Document, count int) (context.Context, error) {
	ctx, err := h.prepareWriteConcern(ctx, doc)
	if err != nil {
		return nil, err
	}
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
	if ids == nil {
		ids = make([]int32, count)
		for i := range ids {
			ids[i] = base + int32(i)
		}
	} else {
		seen := make(map[int32]bool, len(ids))
		for _, stmt := range ids {
			if seen[stmt] {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Duplicate statement ID")
			}
			seen[stmt] = true
		}
	}
	history, err := h.sessions.RetryableWrite(ctx, doc, number)
	if err != nil {
		return nil, transactionError(err)
	}
	db, _ := doc.Get("$db")
	collection, _ := doc.Get(doc.Command())
	cmd := doc.Command()
	if cmd == "findandmodify" {
		cmd = "findAndModify"
	}
	dbName, _ := db.(string)
	collName, _ := collection.(string)
	ns := dbName + "." + collName
	for _, stmt := range ids {
		old, ok := history.Results[stmt]
		if ok && (old.Command != cmd || old.Namespace != ns) || !ok && (history.Bytes >= 2*types.MaxDocumentLen || len(history.Results) >= 100000) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(217), "Cannot reconstruct retryable write history")
		}
	}
	replay := &retryRequest{history: history, ids: ids, command: cmd, ns: ns}
	ctx = context.WithValue(ctx, retryRequestKey{}, replay)
	return oplog.WithRetryableWrite(ctx, sessionKeyDocument(id, user), number, base, ids, &history.Previous), nil
}

type retryRequestKey struct{}
type retryRequest struct {
	history     *session.RetryHistory
	ids         []int32
	command, ns string
	retried     types.Array
}

func retryFor(ctx context.Context) *retryRequest {
	r, _ := ctx.Value(retryRequestKey{}).(*retryRequest)
	return r
}

func (r *retryRequest) allKnown() bool {
	if r == nil || len(r.ids) == 0 {
		return false
	}
	for _, id := range r.ids {
		if _, ok := r.history.Results[id]; !ok {
			return false
		}
	}
	return true
}

func (r *retryRequest) lookup(i int) (session.RetryResult, bool) {
	if r == nil {
		return session.RetryResult{}, false
	}
	result, ok := r.history.Results[r.ids[i]]
	if ok {
		r.retried.Append(r.ids[i])
	}
	return result, ok
}

func (r *retryRequest) save(i int, modified int32, upsert, image *types.Document) {
	if r == nil {
		return
	}
	result := session.RetryResult{Command: r.command, Namespace: r.ns, Modified: modified}
	if upsert != nil {
		result.Upsert = upsert.DeepCopy()
		r.history.Bytes += bson.DocumentSize(upsert)
	}
	if image != nil {
		result.Image = image.DeepCopy()
		r.history.Bytes += bson.DocumentSize(image)
	}
	r.history.Results[r.ids[i]] = result
}
