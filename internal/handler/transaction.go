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
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type transactionCommandKey struct{}

func inTransaction(ctx context.Context) bool {
	active, _ := ctx.Value(transactionCommandKey{}).(bool)
	return active
}

// writeCommandDocument consumes the transaction read concern already
// validated by dispatchTransaction, including on a write-first transaction.
func writeCommandDocument(ctx context.Context, msg *wire.OpMsg) (*types.Document, error) {
	doc, err := opMsgDocument(msg)
	if err == nil && inTransaction(ctx) {
		doc.Remove("readConcern")
	}
	return doc, err
}

func unsupportedTransaction(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrOperationNotSupportedInTransaction, message)
}

func transactionError(err error) error {
	switch {
	case errors.Is(err, session.ErrTransactionRolledBack):
		return handlererrors.NewRolledBackTransactionError(err)
	case errors.Is(err, backends.ErrCommitResultUnknown):
		return handlererrors.NewUnknownCommitError(backends.ErrCommitResultUnknown)
	case errors.Is(err, backends.ErrTransactionConflict):
		return handlererrors.NewWriteConflictError(backends.ErrTransactionConflict)
	case errors.Is(err, session.ErrTransactionCommitted):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTransactionCommitted, err.Error())
	case errors.Is(err, session.ErrNoSuchTransaction):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrNoSuchTransaction, err.Error())
	case errors.Is(err, session.ErrTransactionTooOld):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTransactionTooOld, err.Error())
	case errors.Is(err, session.ErrTransactionSessionRequired), errors.Is(err, session.ErrTransactionAlreadyStarted):
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, err.Error())
	case errors.Is(err, backends.ErrDurableCommitUnsupported), errors.Is(err, session.ErrTransactionDatabaseMismatch), errors.Is(err, backends.ErrTransactionsUnsupported):
		return unsupportedTransaction(err.Error())
	default:
		return err
	}
}

func transactionTarget(doc *types.Document) (dbName, collection string, err error) {
	switch doc.Command() {
	case "aggregate", "create", "delete", "distinct", "find", "findAndModify", "findandmodify", "getMore", "insert", "killCursors", "update":
	default:
		return "", "", unsupportedTransaction("Command is unsupported in a transaction")
	}

	db, _ := doc.Get("$db")
	dbName, _ = db.(string)
	if dbName == "" {
		return "", "", handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid transaction database")
	}
	if dbName == "local" || dbName == "config" || dbName == "admin" {
		return "", "", unsupportedTransaction("Transactions require a user database")
	}
	switch doc.Command() {
	case "aggregate":
		var collectionless bool
		collection, collectionless, err = common.AggregateCollection(doc)
		if err != nil {
			return dbName, "", err
		}
		if collectionless {
			return dbName, "", nil
		}
	case "getMore":
		// The cursor handler validates its actual namespace and ownership.
		return dbName, "", nil
	case "killCursors":
		return dbName, "", nil
	default:
		value, _ := doc.Get(doc.Command())
		collection, _ = value.(string)
	}
	if collection == "" {
		return dbName, "", handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidNamespace, "Invalid transaction collection")
	}
	if strings.HasPrefix(collection, "system.") {
		return dbName, "", unsupportedTransaction("Transactions require an ordinary user collection")
	}
	return dbName, collection, nil
}

func checkTransactionCollection(ctx context.Context, db backends.Database, collection string, allowMissing, readOnly bool) error {
	if collection == "" {
		return nil
	}
	result, err := db.ListCollections(ctx, &backends.ListCollectionsParams{Name: collection})
	if err != nil {
		return err
	}
	if len(result.Collections) == 0 && allowMissing {
		return nil
	}
	if len(result.Collections) != 1 {
		return unsupportedTransaction("Transactions require an existing collection")
	}
	info := result.Collections[0]
	if info.Capped() && (!readOnly || session.TransactionSnapshot(ctx)) {
		return unsupportedTransaction("Capped collections require a read without snapshot read concern")
	}
	if (info.TimeSeries != nil && !readOnly) || info.TimeSeriesBucket {
		return unsupportedTransaction("Transactions require an ordinary collection")
	}
	return nil
}

// transactionCursorExecution keeps a cursor's storage binding and transaction
// lifetime across requests. The caller stops forwarding request cancellation
// as it leaves the initial batch.
func transactionCursorExecution(request context.Context, closer *iterator.MultiCloser) (context.Context, context.CancelCauseFunc, func() bool) {
	lifetime := session.TransactionLifetime(request)
	if lifetime == nil {
		return request, nil, func() bool { return false }
	}
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(request))
	stopLifetime := context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
	closer.Add(iterator.CloserFunc(func() {
		stopLifetime()
		cancel(nil)
	}))
	interrupt := func() { cancel(context.Cause(request)) }
	stopRequest := context.AfterFunc(request, interrupt)
	if request.Err() != nil {
		interrupt()
	}
	return ctx, cancel, stopRequest
}

// gatedTransaction keeps other mutations from reading an older snapshot
// and overwriting a committed transaction with a stale replacement.
type gatedTransaction struct {
	backends.Transaction
	release  func()
	applied  *localOperationClock
	readOnly bool
}

type readOnlyTransactionKey struct{}

func (tx *gatedTransaction) Context(ctx context.Context) context.Context {
	if tx.readOnly {
		ctx = context.WithValue(ctx, readOnlyTransactionKey{}, true)
	}
	return tx.Transaction.Context(ctx)
}

func (tx *gatedTransaction) ContextForDatabase(ctx context.Context, db string) (context.Context, error) {
	multi, ok := tx.Transaction.(backends.MultiDatabaseTransaction)
	if !ok {
		return nil, session.ErrTransactionDatabaseMismatch
	}
	return multi.ContextForDatabase(ctx, db)
}

func (tx *gatedTransaction) RequireDurableCommit(ctx context.Context) error {
	d, ok := tx.Transaction.(backends.DurableTransaction)
	if !ok {
		return backends.ErrDurableCommitUnsupported
	}
	return d.RequireDurableCommit(ctx)
}

func (tx *gatedTransaction) Commit() error {
	defer tx.release()
	err := tx.Transaction.Commit()
	if err == nil {
		tx.applied.publish(time.Now())
	}
	return err
}

func (tx *gatedTransaction) Rollback() error {
	defer tx.release()
	return tx.Transaction.Rollback()
}

// validateTransactionReadConcern runs before session checkout so a malformed
// continuation cannot commit, abort, or replace a live transaction.
func validateTransactionReadConcern(doc *types.Document, start bool) error {
	if !doc.Has("readConcern") {
		return nil
	}
	raw, _ := doc.Get("readConcern")
	if raw == types.Null {
		return nil
	}
	rc, ok := raw.(*types.Document)
	if !ok {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "readConcern must be an object")
	}
	if rc.Len() == 0 {
		return nil
	}
	if !start {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Only the first command in a transaction may specify a readConcern")
	}
	return validateReadConcern(rc, true, doc.Command())
}

// validateReadConcern checks options before waiting or opening a cursor.
func validateReadConcern(rc *types.Document, transaction bool, command string) error {
	if key, dup := rc.FindDuplicateKey(); dup {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40413), "Duplicate readConcern field: "+key)
	}
	for _, key := range rc.Keys() {
		switch key {
		case "level", "afterClusterTime", "atClusterTime", "afterOpTime":
		case "provenance":
			value, _ := rc.Get(key)
			if value == types.Null {
				continue
			}
			source, ok := value.(string)
			if !ok {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "readConcern.provenance must be a string")
			}
			switch source {
			case "clientSupplied", "implicitDefault", "customDefault", "getLastErrorDefaults":
			default:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown readConcern provenance: "+source)
			}
		default:
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParseInput, "Unknown readConcern field: "+key)
		}
	}
	var ok bool
	level := "local"
	if value, _ := rc.Get("level"); rc.Has("level") && value != types.Null {
		level, ok = value.(string)
		if !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "readConcern.level must be a string")
		}
		switch level {
		case "local", "majority", "snapshot":
		case "available", "linearizable":
			if rc.Has("afterClusterTime") {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "afterClusterTime requires local, majority or snapshot")
			}
			if !transaction {
				break
			}
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Transaction readConcern level must be local, majority or snapshot")
		default:
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Unknown readConcern level: "+level)
		}
	}
	if !transaction {
		switch command {
		case "count":
			if level == "snapshot" {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "count does not support snapshot read concern")
			}
		case "listCollections", "listDatabases", "listIndexes", "collStats", "dbStats":
			if level != "local" {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, command+" supports only local read concern")
			}
		}
	}
	for _, key := range []string{"atClusterTime", "afterClusterTime"} {
		if !rc.Has(key) {
			continue
		}
		value, _ := rc.Get(key)
		ts, ok := value.(types.Timestamp)
		if !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "readConcern."+key+" must be a timestamp")
		}
		if ts == 0 || (key == "atClusterTime" && ts.Time().Unix() == 0) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "readConcern."+key+" cannot be zero")
		}
	}
	if rc.Has("afterOpTime") {
		raw, _ := rc.Get("afterOpTime")
		op, ok := raw.(*types.Document)
		if !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexesWrongType, "afterOpTime must be an object")
		}
		if key, dup := op.FindDuplicateKey(); dup {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40413), "Duplicate afterOpTime field: "+key)
		}
		if !op.Has("ts") {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrMissingField, "afterOpTime.ts is required")
		}
		stamp, _ := op.Get("ts")
		if _, ok := stamp.(types.Timestamp); !ok {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "afterOpTime.ts must be a timestamp")
		}
		if term, _ := op.Get("t"); op.Has("t") {
			switch term.(type) {
			case int32, int64, float64:
			default:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "afterOpTime.t must be numeric")
			}
		}
		if transaction || level == "snapshot" || rc.Has("afterClusterTime") || rc.Has("atClusterTime") {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Incompatible readConcern options for afterOpTime")
		}
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Replication operation times are unavailable")
	}
	if rc.Has("atClusterTime") {
		if level != "snapshot" || rc.Has("afterClusterTime") {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "atClusterTime requires snapshot readConcern without afterClusterTime")
		}
		if !transaction {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Historical snapshots are unavailable")
		}
		return unsupportedTransaction("Historical transaction snapshots are unavailable")
	}
	return nil
}

// validateTransactionWriteConcern checks options before a write or finish
// command can modify storage. Local backends have one acknowledgement source.
func validateTransactionWriteConcern(doc *types.Document, finish bool) error {
	if !doc.Has("writeConcern") {
		return nil
	}
	raw, _ := doc.Get("writeConcern")
	wc, ok := raw.(*types.Document)
	if !ok {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "writeConcern must be an object")
	}
	var journal, syncDisk bool
	var timeout int64
	for _, key := range wc.Keys() {
		v, _ := wc.Get(key)
		switch key {
		case "w":
		case "j", "fsync":
			enabled, ok := v.(bool)
			if !ok {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "writeConcern."+key+" must be a boolean")
			}
			if key == "j" {
				journal = enabled
			} else {
				syncDisk = enabled
			}
		case "wtimeout":
			n, err := handlerparams.GetWholeNumberParam(v)
			if err != nil || n < 0 {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "wtimeout must be a non-negative integer")
			}
			timeout = n
		default:
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParseInput, "Unknown writeConcern option: "+key)
		}
	}
	if journal && syncDisk {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "fsync and j options cannot be used together")
	}
	if !wc.Has("w") && !wc.Has("j") && !wc.Has("fsync") && timeout == 0 {
		return nil
	}
	if !finish {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "writeConcern is not allowed within a multi-statement transaction")
	}
	if wc.Has("w") {
		w, _ := wc.Get("w")
		if mode, ok := w.(string); ok {
			if mode != "majority" {
				return unsupportedTransaction("Custom write concern modes require a replica set")
			}
		} else {
			n, err := handlerparams.GetWholeNumberParam(w)
			if err != nil || n < 0 {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "w must be a non-negative integer or a write concern mode")
			}
			if n == 0 {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Transactions require acknowledged writes")
			}
			if n > 1 {
				return unsupportedTransaction("Multiple write acknowledgements require a replica set")
			}
		}
	}
	if (journal || syncDisk) && doc.Command() != "commitTransaction" {
		return unsupportedTransaction("Per-transaction journal and fsync overrides are unavailable")
	}
	return nil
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
		switch name {
		case "find", "aggregate", "distinct", "count", "explain", "listCollections", "listDatabases", "listIndexes", "collStats", "dbStats":
			if header.Get("readConcern") != nil {
				return h.causalRead(ctx, msg, header, name, next)
			}
		}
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
	if err := validateTransactionReadConcern(doc, start == true); err != nil {
		return nil, err
	}
	if err := validateTransactionWriteConcern(doc, finish); err != nil {
		return nil, err
	}
	if finish {
		if err = h.sessions.FinishTransaction(ctx, doc, number, name == "commitTransaction"); err != nil {
			return nil, transactionError(err)
		}
		if name == "commitTransaction" {
			reply, err := types.NewDocument("ok", float64(1), "operationTime", h.applied.current())
			if err != nil {
				return nil, err
			}
			return documentOpMsg(reply)
		}
		return sessionOKResponse()
	}

	dbName, collection, targetErr := transactionTarget(doc)
	readOnly := name == "find" || name == "aggregate" || name == "distinct"
	// Update handlers check upserts after decoding all command sections.
	allowMissing := false
	switch name {
	case "find", "aggregate", "distinct", "delete", "update", "findAndModify", "findandmodify":
		allowMissing = true
	}
	var db backends.Database
	var begin func(context.Context) (backends.Transaction, error)
	var limit int64
	if start == true {
		if name == "getMore" || name == "killCursors" {
			return nil, unsupportedTransaction("A cursor continuation cannot start a transaction")
		}
		if targetErr != nil {
			return nil, targetErr
		}
		raw, _ := doc.Get("readConcern")
		rc, _ := raw.(*types.Document)
		after, _ := rc.Get("afterClusterTime")
		target, _ := after.(types.Timestamp)
		if target != 0 && doc.Has("maxTimeMS") {
			value, _ := doc.Get("maxTimeMS")
			limit, err = handlerparams.GetValidatedNumberParamWithMinValue(name, "maxTimeMS", value, 0)
			if err != nil {
				return nil, err
			}
			if limit > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, time.Duration(limit)*time.Millisecond)
				defer cancel()
				deadline, _ := ctx.Deadline()
				ctx = context.WithValue(ctx, causalDeadlineKey{}, deadline)
			}
		}
		if target != 0 {
			if err := h.checkClusterTime(target); err != nil {
				return nil, err
			}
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
			if target != 0 && h.ReplSetName == "" {
				if err := h.applied.wait(waitCtx, target); err != nil {
					return nil, err
				}
			}
			release, err := h.lockMutation(waitCtx)
			if err != nil {
				return nil, err
			}

			if h.ReplSetName != "" && h.applied.current() < target {
				h.applied.publishAt(target)
			}
			if err = checkTransactionCollection(waitCtx, db, collection, allowMissing || name == "create" || name == "insert", readOnly); err != nil {
				release()
				return nil, err
			}
			storageCtx := conninfo.Ctx(lifetime, conninfo.Get(ctx))
			var tx backends.Transaction
			var restricted bool
			if h.ReplSetName != "" {
				decorator, ok := db.(interface {
					BeginSessionTransaction(context.Context, *types.Document, int64) (backends.Transaction, bool, error)
				})
				if !ok {
					release()
					return nil, backends.ErrTransactionsUnsupported
				}
				id, user, identityErr := session.TransactionIdentity(ctx, doc)
				if identityErr != nil {
					release()
					return nil, identityErr
				}
				tx, restricted, err = decorator.BeginSessionTransaction(storageCtx, sessionKeyDocument(id, user), number)
			} else {
				tx, err = source.BeginTransaction(storageCtx)
			}
			if err != nil {
				release()
				if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseDoesNotExist) {
					return nil, unsupportedTransaction("Transactions require an existing database")
				}
				return nil, err
			}
			return &gatedTransaction{Transaction: tx, release: release, applied: &h.applied, readOnly: restricted}, nil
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
		// Delete does not need PrepareWrite, so check the binding as well.
		if txCtx.Value(readOnlyTransactionKey{}) == true && !readOnly && name != "getMore" && name != "killCursors" {
			return unsupportedTransaction("This backend cannot write the legacy oplog in a transaction")
		}
		if name == "create" && !backends.HasTransactionalDDL(txCtx) {
			return unsupportedTransaction("Transactional collection creation is unavailable")
		}
		if err := checkTransactionCollection(txCtx, db, collection, allowMissing || backends.HasTransactionalDDL(txCtx), readOnly); err != nil {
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
	if limit > 0 && errors.Is(err, context.DeadlineExceeded) {
		return nil, maxTimeMSExpiredError(name)
	}
	if err == writeFailed {
		return response, nil
	}
	if err != nil {
		return nil, transactionError(err)
	}
	return response, nil
}

// validateTransactionPipeline checks stage names in pipeline positions only.
// Expression documents and values may contain the same keys as stage names.
func validateTransactionPipeline(ctx context.Context, db backends.Database, pipeline *types.Array) error {
	iter := pipeline.Iterator()
	defer iter.Close()
	for {
		_, value, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}
		if err != nil {
			return err
		}
		stage, ok := value.(*types.Document)
		if !ok || stage.Len() != 1 {
			continue // the aggregation parser reports malformed stages
		}
		name := stage.Command()
		var branches *types.Document
		value, _ = stage.Get(name)
		fields, _ := value.(*types.Document)

		switch name {
		case "$changeStream", "$collStats", "$currentOp", "$indexStats", "$listLocalSessions",
			"$listSessions", "$listSearchIndexes", "$merge", "$out", "$planCacheStats", "$unionWith":
			return unsupportedTransaction(name + " cannot be used in a transaction")
		case "$lookup", "$graphLookup":
			from, _ := fields.Get("from")
			if collection, ok := from.(string); ok {
				if strings.HasPrefix(collection, "system.") {
					return unsupportedTransaction("Transactions require an ordinary user collection")
				}
				if err := checkTransactionCollection(ctx, db, collection, true, true); err != nil {
					return err
				}
			}
			if name == "$graphLookup" {
				continue
			}
			value, _ = fields.Get("pipeline")
			if nested, ok := value.(*types.Array); ok {
				if err = validateTransactionPipeline(ctx, db, nested); err != nil {
					return err
				}
			}
		case "$facet":
			branches = fields
		case "$rankFusion", "$scoreFusion":
			value, _ = fields.Get("input")
			input, _ := value.(*types.Document)
			value, _ = input.Get("pipelines")
			branches, _ = value.(*types.Document)
		}
		for _, key := range branches.Keys() {
			value, _ = branches.Get(key)
			if nested, ok := value.(*types.Array); ok {
				if err = validateTransactionPipeline(ctx, db, nested); err != nil {
					return err
				}
			}
		}
	}
}

func (tx *gatedTransaction) PrepareWrite(ctx context.Context) error {
	if tx.readOnly {
		return backends.ErrTransactionsUnsupported
	}
	if lazy, ok := tx.Transaction.(backends.WriteTransaction); ok {
		return lazy.PrepareWrite(ctx)
	}
	return nil
}
