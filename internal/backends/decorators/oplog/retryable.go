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

package oplog

import (
	"context"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type retryKey struct{}

// retryWrite is shared only by the sequential storage calls of one command.
type retryWrite struct {
	lsid     *types.Document
	number   int64
	base     int32
	ids      []int32
	previous *types.Timestamp
}

type statementBatch struct {
	*retryWrite
	indexes []int
}

// WithRetryableWrite starts an oplog chain for an authenticated request.
func WithRetryableWrite(ctx context.Context, lsid *types.Document, number int64, base int32, ids []int32, previous *types.Timestamp) context.Context {
	return context.WithValue(ctx, retryKey{}, statementBatch{retryWrite: &retryWrite{lsid: lsid, number: number, base: base, ids: ids, previous: previous}})
}

// WithStatements maps the storage batch to original request positions.
func WithStatements(ctx context.Context, indexes ...int) context.Context {
	batch, ok := ctx.Value(retryKey{}).(statementBatch)
	if !ok {
		return ctx
	}
	batch.indexes = indexes
	return context.WithValue(ctx, retryKey{}, batch)
}

func (b statementBatch) id(i int) int32 {
	if len(b.indexes) > 0 {
		i = b.indexes[min(i, len(b.indexes)-1)]
	}
	if b.ids != nil {
		return b.ids[i]
	}
	return b.base + int32(i)
}

// annotate decorates each successfully written statement in oplog order.
func (b statementBatch) annotate(docs []*types.Document, ui types.Binary) types.Timestamp {
	prev := *b.previous
	offset := 0
	for _, doc := range docs {
		doc.Set("lsid", b.lsid)
		doc.Set("txnNumber", b.number)
		term := int64(-1)
		if prev != 0 {
			term = 1
		}
		doc.Set("prevOpTime", must.NotFail(types.NewDocument("ts", prev, "t", term)))
		prev = must.NotFail(doc.Get("ts")).(types.Timestamp)
		op := must.NotFail(doc.Get("op"))
		obj := must.NotFail(doc.Get("o")).(*types.Document)
		if op == "c" {
			ops := must.NotFail(obj.Get("applyOps")).(*types.Array)
			for i := range ops.Len() {
				inner := must.NotFail(ops.Get(i)).(*types.Document)
				inner.Set("stmtId", b.id(offset))
				offset++
			}
			doc.Set("multiOpType", int32(1))
			continue
		}
		if ui.B != nil {
			doc.Set("ui", ui)
		}
		if op == "i" {
			doc.Set("o2", must.NotFail(types.NewDocument("_id", must.NotFail(obj.Get("_id")))))
		}
		doc.Set("stmtId", b.id(offset))
		offset++
	}
	return prev
}

// IsRetryableWrite reports whether the command carries retryable statement metadata.
func IsRetryableWrite(ctx context.Context) bool { return ctx.Value(retryKey{}) != nil }
