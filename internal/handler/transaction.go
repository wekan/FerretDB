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
	"strings"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
)

type transactionCommandKey struct{}

func inTransaction(ctx context.Context) bool {
	active, _ := ctx.Value(transactionCommandKey{}).(bool)
	return active
}

func unsupportedTransaction(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrOperationNotSupportedInTransaction, message)
}

func transactionError(err error) error {
	switch {
	case errors.Is(err, session.ErrNoSuchTransaction):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrNoSuchTransaction, err.Error())
	case errors.Is(err, session.ErrTransactionTooOld):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTransactionTooOld, err.Error())
	case errors.Is(err, session.ErrTransactionSessionRequired), errors.Is(err, session.ErrTransactionAlreadyStarted):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
	case errors.Is(err, session.ErrTransactionDatabaseMismatch), errors.Is(err, backends.ErrTransactionsUnsupported):
		return unsupportedTransaction(err.Error())
	default:
		return err
	}
}

func transactionTarget(doc *types.Document) (dbName, collection string, err error) {
	switch doc.Command() {
	case "count", "delete", "distinct", "find", "findAndModify", "findandmodify", "getMore", "insert", "killCursors", "update":
	default:
		return "", "", unsupportedTransaction("Command is unsupported in a transaction")
	}

	db, _ := doc.Get("$db")
	dbName, _ = db.(string)
	field := doc.Command()
	if field == "getMore" {
		field = "collection"
	}
	value, _ := doc.Get(field)
	collection, _ = value.(string)
	if dbName == "" || collection == "" {
		return "", "", handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid transaction collection")
	}
	if strings.HasPrefix(collection, "system.") || dbName == "local" || dbName == "config" || dbName == "admin" {
		return "", "", unsupportedTransaction("Transactions require an ordinary user collection")
	}
	return dbName, collection, nil
}

func checkTransactionCollection(ctx context.Context, db backends.Database, collection string) error {
	result, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: collection})
	if err != nil {
		return err
	}
	if len(result.Collections) != 1 {
		return unsupportedTransaction("Transactions require an existing collection")
	}
	info := result.Collections[0]
	if info.Capped() || info.TimeSeries != nil || info.TimeSeriesBucket {
		return unsupportedTransaction("Transactions require an ordinary collection")
	}
	return nil
}

// gatedTransaction keeps other mutations from reading an older snapshot
// and overwriting a committed transaction with a stale replacement.
type gatedTransaction struct {
	backends.Transaction
	release func()
}

func (tx *gatedTransaction) Commit() error {
	defer tx.release()
	return tx.Transaction.Commit()
}

func (tx *gatedTransaction) Rollback() error {
	defer tx.release()
	return tx.Transaction.Rollback()
}

func (h *Handler) dispatchTransaction(ctx context.Context, msg *wire.OpMsg, name string,
	next func(context.Context, *wire.OpMsg) (*wire.OpMsg, error),
) (*wire.OpMsg, error) {
	header, err := msg.Section0()
	if err != nil {
		return nil, err
	}
	finish := name == "commitTransaction" || name == "abortTransaction"
	if !finish && header.Get("autocommit") == nil && header.Get("startTransaction") == nil {
		return next(ctx, msg)
	}

	doc, err := bson.ToDocument(header)
	if err != nil {
		return nil, err
	}

	autocommit, _ := doc.Get("autocommit")
	if autocommit != false {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Transactions require autocommit: false")
	}
	value, _ := doc.Get("txnNumber")
	number, ok := value.(int64)
	if !ok || number < 0 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Transactions require a non-negative int64 txnNumber")
	}
	start, _ := doc.Get("startTransaction")
	if doc.Has("startTransaction") && (start != true || finish) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Invalid startTransaction option")
	}
	if finish {
		if err = h.sessions.FinishTransaction(ctx, doc, number, name == "commitTransaction"); err != nil {
			return nil, transactionError(err)
		}
		return sessionOKResponse()
	}

	dbName, collection, targetErr := transactionTarget(doc)
	var db backends.Database
	var begin func(context.Context) (backends.Transaction, error)
	if start == true {
		if name == "getMore" || name == "killCursors" {
			return nil, unsupportedTransaction("A cursor continuation cannot start a transaction")
		}
		if targetErr != nil {
			return nil, targetErr
		}
		begin = func(lifetime context.Context) (backends.Transaction, error) {
			db, err = h.b.Database(dbName)
			if err != nil {
				return nil, err
			}
			source, ok := db.(backends.TransactionDatabase)
			if !ok {
				return nil, backends.ErrTransactionsUnsupported
			}

			waitCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(lifetime, cancel)
			defer stop()
			release, err := h.lockMutation(waitCtx)
			if err != nil {
				return nil, err
			}

			if err = checkTransactionCollection(waitCtx, db, collection); err != nil {
				release()
				return nil, err
			}
			tx, err := source.BeginTransaction(lifetime)
			if err != nil {
				release()
				return nil, err
			}
			return &gatedTransaction{Transaction: tx, release: release}, nil
		}
	}

	var response *wire.OpMsg
	// A write-error reply must reach the driver even though it aborts the transaction.
	writeFailed := errors.New("transaction command returned write errors")
	err = h.sessions.RunTransaction(ctx, doc, number, dbName, begin, func(txCtx context.Context) error {
		if targetErr != nil {
			return targetErr
		}
		if db == nil {
			var err error
			db, err = h.b.Database(dbName)
			if err != nil {
				return err
			}
		}
		if err := checkTransactionCollection(txCtx, db, collection); err != nil {
			return err
		}
		txCtx = context.WithValue(txCtx, transactionCommandKey{}, true)
		var err error
		response, err = next(txCtx, msg)
		if err != nil {
			return err
		}
		if name == "insert" || name == "update" || name == "delete" {
			reply, err := opMsgDocument(response)
			if err != nil {
				return err
			}
			if reply.Has("writeErrors") {
				return writeFailed
			}
		}
		return nil
	})
	if err == writeFailed {
		return response, nil
	}
	return response, transactionError(err)
}
