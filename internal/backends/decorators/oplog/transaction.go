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
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type journalKey struct{}

// Session checkout serializes statements, commit and rollback. Each statement
// retains its own database binding while appends use the local schema.
type journalTransaction struct {
	backends.Transaction
	multi    backends.MultiDatabaseTransaction
	notify   func()
	lifetime context.Context
	lsid     *types.Document
	number   int64
	dest     backends.Collection
	pending  *types.Array
	size     int64
	count    int64
	previous types.Timestamp
	failed   error
}

func (tx *journalTransaction) Context(ctx context.Context) context.Context {
	return context.WithValue(tx.Transaction.Context(ctx), journalKey{}, tx)
}

func (tx *journalTransaction) ContextForDatabase(ctx context.Context, name string) (context.Context, error) {
	bound, err := tx.multi.ContextForDatabase(ctx, name)
	if err != nil {
		return nil, err
	}
	return context.WithValue(bound, journalKey{}, tx), nil
}

func (tx *journalTransaction) RequireDurableCommit(ctx context.Context) error {
	d, ok := tx.Transaction.(backends.DurableTransaction)
	if !ok {
		return backends.ErrDurableCommitUnsupported
	}
	return d.RequireDurableCommit(ctx)
}

func (tx *journalTransaction) PrepareWrite(ctx context.Context) error {
	if lazy, ok := tx.Transaction.(backends.WriteTransaction); ok {
		return lazy.PrepareWrite(ctx)
	}
	return nil
}

func (tx *journalTransaction) Commit() error {
	// Even a handler that recovered an individual write error must not
	// publish a transaction with an incomplete oplog.
	if tx.failed != nil {
		_ = tx.Rollback()
		return tx.failed
	}
	if tx.count > 0 {
		if err := tx.flush(tx.lifetime, false); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	err := tx.Transaction.Commit()
	if err == nil && tx.count > 0 {
		tx.notify()
	}
	return err
}

// queue keeps only the last envelope in memory. Earlier chunks are staged
// on the same connection, so abort discards them with the data changes.
func (tx *journalTransaction) queue(ctx context.Context, b backends.Backend, ns string, n int, entry func(int) *document) error {
	dbName, name, _ := strings.Cut(ns, ".")
	first := entry(0)
	if first.op == "c" {
		name = must.NotFail(first.o.Get("create")).(string)
		first.o.Set("idIndex", must.NotFail(types.NewDocument("v", int32(2), "key", must.NotFail(types.NewDocument("_id", int32(1))), "name", "_id_")))
	}
	db, err := b.Database(dbName)
	if err != nil {
		return err
	}
	list, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name})
	if err != nil {
		return err
	}
	if len(list.Collections) != 1 {
		return backends.ErrTransactionsUnsupported
	}
	id, err := uuid.Parse(list.Collections[0].UUID)
	if err != nil {
		return err
	}
	ui := types.Binary{Subtype: types.BinaryUUID, B: id[:]}
	if tx.dest == nil {
		local, err := b.Database(oplogDatabase)
		if err != nil {
			return err
		}
		bound, err := tx.multi.ContextForDatabase(ctx, oplogDatabase)
		if err != nil {
			return err
		}
		info, err := local.ListCollections(bound, &backends.ListCollectionsParams{Name: oplogCollection})
		if err != nil {
			return err
		}
		if len(info.Collections) == 0 {
			return backends.ErrTransactionsUnsupported
		}
		tx.dest, err = local.Collection(oplogCollection)
		if err != nil {
			return err
		}
	}
	d := first
	for i := 0; i < n; i++ {
		if i > 0 {
			d = entry(i)
		}
		op := must.NotFail(types.NewDocument("op", d.op, "ns", ns, "ui", ui, "o", d.o))
		if d.op == "i" {
			d.o2 = must.NotFail(types.NewDocument("_id", must.NotFail(d.o.Get("_id"))))
		}
		if d.o2 != nil {
			op.Set("o2", d.o2)
		}
		// Reserve space for session fields, prevOpTime and the command header.
		size := bson.DocumentSize(op) + int64(2+len(strconv.Itoa(tx.pending.Len())))
		if tx.pending.Len() > 0 && tx.size+size+512 > types.MaxDocumentLen {
			if err := tx.flush(ctx, true); err != nil {
				return err
			}
		}
		if tx.pending == nil {
			tx.pending = types.MakeArray(1)
		}
		tx.pending.Append(op.DeepCopy())
		tx.size += size
		tx.count++
	}
	return nil
}

func (tx *journalTransaction) flush(ctx context.Context, partial bool) error {
	bound, err := tx.multi.ContextForDatabase(ctx, oplogDatabase)
	if err != nil {
		return err
	}
	body := must.NotFail(types.NewDocument("applyOps", tx.pending))
	term := int64(-1)
	if tx.previous != 0 {
		term = 1
	}
	if partial {
		body.Set("partialTxn", true)
	} else if tx.previous != 0 {
		body.Set("count", tx.count)
	}
	d := document{op: "c", ns: "admin.$cmd", o: body}
	doc, err := d.marshal(time.Now())
	if err != nil {
		return err
	}
	doc.Set("lsid", tx.lsid)
	doc.Set("txnNumber", tx.number)
	doc.Set("prevOpTime", must.NotFail(types.NewDocument("ts", tx.previous, "t", term)))
	if bson.DocumentSize(doc) > types.MaxDocumentLen {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBSONObjectTooLarge, "Transaction operation exceeds the oplog BSON size limit")
	}
	if _, err = tx.dest.InsertAll(bound, &backends.InsertAllParams{Docs: []*types.Document{doc}}); err != nil {
		return err
	}
	tx.previous = must.NotFail(doc.Get("ts")).(types.Timestamp)
	tx.pending = nil
	tx.size = 0
	return nil
}
