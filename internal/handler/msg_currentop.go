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
	"time"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/clientconn/cursor"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

var errOperationKilled = errors.New("operation was interrupted")

type operationContextKey struct{}

type operationLifetime struct {
	cancel             context.CancelCauseFunc
	retained           bool
	sessionInterrupted bool
	lsid               any
}

type diagnosticConnection struct {
	owner  conninfo.Principal
	client string
	idle   bool
}

type activeOperation struct {
	connectionID int32
	client       string
	cancel       context.CancelCauseFunc
	owner        conninfo.Principal
	database     string
	name         string
	namespace    string
	target       any
	start        time.Time
}

// RegisterDiagnosticConnection tracks a client until its socket closes.
func (h *Handler) RegisterDiagnosticConnection(ctx context.Context) func() {
	info := conninfo.Get(ctx)
	connection := diagnosticConnection{}
	if info.Peer.IsValid() {
		connection.client = info.Peer.String()
	}
	h.operationsMu.Lock()
	if h.connections == nil {
		h.connections = make(map[int32]diagnosticConnection)
	}
	h.connections[info.ID] = connection
	h.operationsMu.Unlock()
	return func() {
		h.operationsMu.Lock()
		delete(h.connections, info.ID)
		h.operationsMu.Unlock()
	}
}

// BeginDiagnosticRequest marks the socket busy, including during handshakes
// and authentication messages that are omitted from active operation results.
func (h *Handler) BeginDiagnosticRequest(ctx context.Context) func() {
	info := conninfo.Get(ctx)
	h.operationsMu.Lock()
	connection := h.connections[info.ID]
	connection.idle = false
	h.connections[info.ID] = connection
	h.operationsMu.Unlock()
	return func() {
		owner, conversation := info.Principal()

		h.operationsMu.Lock()
		connection := h.connections[info.ID]
		connection.owner = owner
		connection.idle = conversation == nil || conversation.Valid()
		h.connections[info.ID] = connection
		h.operationsMu.Unlock()
	}
}

// BeginOperation tracks the lifetime of a wire command for diagnostics.
// The snapshot retains command names and namespaces, never request bodies.
func (h *Handler) BeginOperation(ctx context.Context, request *types.Document) (context.Context, func()) {
	name := request.Command()
	if h.commands[name] == nil {
		return ctx, func() {}
	}
	switch name {
	case "hello", "ismaster", "isMaster", "saslStart", "saslContinue":
		return ctx, func() {}
	}

	info := conninfo.Get(ctx)
	owner, conversation := info.Principal()
	if conversation != nil && !conversation.Valid() {
		return ctx, func() {}
	}

	if h.sessions != nil && request.Has("lsid") {
		switch name {
		case "find", "aggregate", "getMore":
			// Cursor commands validate and refresh their session explicitly.
		default:
			h.sessions.NoteActivity(ctx, request)
		}
	}
	db, _ := common.GetOptionalParam(request, "$db", "")
	op := activeOperation{connectionID: info.ID, owner: owner, database: db, name: name,
		namespace: db + ".$cmd", target: int32(1), start: time.Now(),
	}
	if info.Peer.IsValid() {
		op.client = info.Peer.String()
	}
	switch name {
	case "aggregate", "count", "delete", "distinct", "find", "findAndModify", "insert", "update":
		if collection, _ := common.GetOptionalParam(request, name, ""); collection != "" {
			op.target = collection
			op.namespace = db + "." + collection
		}
	case "getMore":
		op.target, _ = common.GetOptionalParam(request, name, int64(0))
		if collection, _ := common.GetOptionalParam(request, "collection", ""); collection != "" {
			op.namespace = db + "." + collection
		}
	}

	ctx, cancel := context.WithCancelCause(ctx)
	lifetime := &operationLifetime{cancel: cancel}
	// Keep only the session field so queued mutations do not need to
	// decode the entire write batch again before acquiring the gate.
	lifetime.lsid, _ = request.Get("lsid")
	ctx = context.WithValue(ctx, operationContextKey{}, lifetime)
	op.cancel = cancel

	h.operationsMu.Lock()
	if h.operations == nil {
		h.operations = make(map[int64]activeOperation)
	}
	h.nextOperationID++
	id := h.nextOperationID
	h.operations[id] = op
	h.operationsMu.Unlock()
	return ctx, func() {
		h.operationsMu.Lock()
		delete(h.operations, id)
		h.operationsMu.Unlock()
		if !lifetime.retained {
			cancel(nil)
		}
	}
}

// watchOperationSession interrupts a running wire command or a queued write.
// A cursor manages its own lifetime after handoff.
func watchOperationSession(ctx, sessionCtx context.Context) func() {
	lifetime, ok := ctx.Value(operationContextKey{}).(*operationLifetime)
	if !ok || sessionCtx.Done() == nil {
		return func() {}
	}
	interrupt := func() { lifetime.cancel(errOperationKilled) }
	stop := context.AfterFunc(sessionCtx, interrupt)
	return func() {
		// Cursor cancellation may wake the reader before the callback runs.
		if !stop() || sessionCtx.Err() != nil {
			// A retained cursor can already have canceled this context
			// with its own cause. Preserve the session error for the reply.
			lifetime.sessionInterrupted = true
			interrupt()
		}
	}
}

// InterruptedOperation reports an interruption after command execution.
func InterruptedOperation(ctx context.Context) error {
	lifetime, _ := ctx.Value(operationContextKey{}).(*operationLifetime)
	if errors.Is(context.Cause(ctx), errOperationKilled) || (lifetime != nil && lifetime.sessionInterrupted) {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(11601), "operation was interrupted")
	}
	return nil
}

// retainOperation transfers cleanup of a command context to a cursor that
// may continue using its backend iterator after the first command returns.
func retainOperation(ctx context.Context) context.CancelCauseFunc {
	if lifetime, ok := ctx.Value(operationContextKey{}).(*operationLifetime); ok {
		lifetime.retained = true
		return lifetime.cancel
	}
	return nil
}

// diagnosticIdentity verifies the caller before exposing identity-scoped data.
func (h *Handler) diagnosticIdentity(ctx context.Context) (conninfo.Principal, error) {
	owner, conversation := conninfo.Get(ctx).Principal()
	if conversation != nil && !conversation.Valid() {
		return conninfo.Principal{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "authentication is required for diagnostics")
	}
	if owner.Username != "" && conversation == nil {
		if _, err := h.b.Status(ctx, new(backends.StatusParams)); err != nil {
			return conninfo.Principal{}, err
		}
	}
	return owner, nil
}

func cursorOwner(ctx context.Context) conninfo.Principal {
	owner, _ := conninfo.Get(ctx).Principal()
	return owner
}

type currentOpOptions struct {
	allUsers        bool
	idleConnections bool
	idleCursors     bool
}

func currentOpCursor(c *cursor.Cursor) *types.Document {
	details := c.Diagnostics()
	if details == nil {
		return nil
	}
	if c.Origin != "" {
		var target any = c.Collection
		if c.Origin == "aggregate" && c.Collection == backends.DatabaseChangeJournalNamespace {
			target = int32(1)
		}
		details.Set("originatingCommand", must.NotFail(types.NewDocument(c.Origin, target, "$db", c.DB)))
	}
	return details
}

func (h *Handler) currentOperations(owner conninfo.Principal, options currentOpOptions) []*types.Document {
	h.operationsMu.Lock()
	defer h.operationsMu.Unlock()

	now := time.Now()
	docs := make([]*types.Document, 0)
	busyCursors := make(map[int64]bool)
	for id, op := range h.operations {
		if !options.allUsers && op.owner != owner {
			continue
		}
		elapsed := now.Sub(op.start)
		command := must.NotFail(types.NewDocument(op.name, op.target, "$db", op.database))
		doc := must.NotFail(types.NewDocument(
			"type", "op", "active", true, "opid", id, "op", "command", "ns", op.namespace, "command", command,
			"connectionId", op.connectionID, "secs_running", int64(elapsed/time.Second), "microsecs_running", elapsed.Microseconds(),
		))
		if op.client != "" {
			doc.Set("client", op.client)
		}
		if op.name == "getMore" {
			doc.Set("op", "getmore")
			cursorID := op.target.(int64)
			busyCursors[cursorID] = true
			if h.cursors != nil {
				if c := h.cursors.Get(cursorID); c != nil && c.Owner == op.owner {
					if detail := currentOpCursor(c); detail != nil {
						doc.Set("cursor", detail)
					}
				}
			}
		}
		docs = append(docs, doc)
	}
	if options.idleCursors && h.cursors != nil {
		for _, c := range h.cursors.All() {
			if (!options.allUsers && c.Owner != owner) || busyCursors[c.ID] {
				continue
			}
			if detail := currentOpCursor(c); detail != nil {
				docs = append(docs, must.NotFail(types.NewDocument(
					"type", "idleCursor", "active", false, "ns", c.DB+"."+c.Collection, "cursor", detail,
				)))
			}
		}
	}
	if options.idleConnections {
		for id, connection := range h.connections {
			if !connection.idle || (!options.allUsers && connection.owner != owner) {
				continue
			}
			doc := must.NotFail(types.NewDocument("type", "idleConnection", "active", false, "connectionId", id))
			if connection.client != "" {
				doc.Set("client", connection.client)
			}
			docs = append(docs, doc)
		}
	}
	return docs
}

func (h *Handler) currentOpDocuments(ctx context.Context, value any) ([]*types.Document, error) {
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$currentOp options must be an object")
	}
	owner, err := h.diagnosticIdentity(ctx)
	if err != nil {
		return nil, err
	}
	var options currentOpOptions
	idleSessions := true
	for _, key := range spec.Keys() {
		val := must.NotFail(spec.Get(key))
		switch key {
		case "allUsers", "idleConnections", "idleCursors", "idleSessions", "localOps":
			enabled, ok := val.(bool)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch,
					fmt.Sprintf("BSON field '$currentOp.%s' is the wrong type '%s', expected type 'bool'", key, handlerparams.AliasFromType(val)))
			}
			if key == "allUsers" {
				options.allUsers = enabled && common.HasClusterAction(ctx, "inprog")
				if enabled && !options.allUsers && owner.Username != "" {
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "$currentOp can only list operations belonging to the current user")
				}
			}
			if key == "idleConnections" {
				options.idleConnections = enabled
			}
			if key == "idleCursors" {
				options.idleCursors = enabled
			}
			if key == "idleSessions" {
				idleSessions = enabled
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40415),
				fmt.Sprintf("BSON field '$currentOp.%s' is an unknown field.", key))
		}
	}
	docs := h.currentOperations(owner, options)
	if idleSessions && h.sessions != nil {
		for _, tx := range h.sessions.VisibleIdleTransactions(ctx, options.allUsers) {
			open, active := tx.Open.Microseconds(), tx.Active.Microseconds()
			params := must.NotFail(types.NewDocument("txnNumber", tx.Number, "autocommit", false))
			transaction := must.NotFail(types.NewDocument("parameters", params,
				"startWallClockTime", tx.Started.UTC(), "expiryTime", tx.Expires.UTC(),
				"timeOpenMicros", open, "timeActiveMicros", active, "timeInactiveMicros", open-active))
			docs = append(docs, must.NotFail(types.NewDocument("type", "idleSession", "active", false,
				"lsid", sessionKeyDocument(tx.ID, tx.User), "transaction", transaction)))
		}
	}
	return docs, nil
}

// MsgCurrentOp implements the legacy currentOp command.
func (h *Handler) MsgCurrentOp(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	owner, err := h.diagnosticIdentity(connCtx)
	if err != nil {
		return nil, err
	}
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	var own bool
	if value, err := doc.Get("$ownOps"); err == nil {
		own, err = handlerparams.GetBoolOptionalParam("$ownOps", value)
		if err != nil {
			return nil, err
		}
	}
	all := !own && common.HasClusterAction(connCtx, "inprog")
	if !own && !all && common.HasLocalRoleRestrictions(connCtx) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "currentOp requires inprog or $ownOps: true")
	}
	docs := h.currentOperations(owner, currentOpOptions{allUsers: all})
	operations := types.MakeArray(len(docs))
	for _, doc := range docs {
		operations.Append(doc)
	}
	return documentOpMsg(must.NotFail(types.NewDocument("inprog", operations, "ok", float64(1))))
}
