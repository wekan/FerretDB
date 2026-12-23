// Copyright 2026 FerretDB contributors.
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
	"time"

	"github.com/FerretDB/wire"
)

// lockMutation protects the whole read/modify/write operation, not just its
// final SQL UPDATE. Backends receive replacement documents, so two operations
// that both read the same snapshot would otherwise discard one another's
// $inc/$addToSet changes even when the database serializes the SQL writes.
//
// The gate belongs to the shared server Handler, not an individual connection
// or transient Collection handle. Waiting honors client cancellation. This is
// single-server serialization, not a claim of cross-process transactions.
func (h *Handler) lockMutation(ctx context.Context) (func(), error) {
	h.mutationOnce.Do(func() { h.mutationGate = make(chan struct{}, 1) })
	select {
	case h.mutationGate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-h.mutationGate
			return nil, err
		}
		return func() { <-h.mutationGate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// serializeMutationCommands leaves reads (especially awaitable getMore,
// change streams and handshakes) outside the gate. $out/$merge aggregation
// stages acquire the gate separately after reading their source.
// The wrapper runs before the existing command's first document query and is
// released only after its updates, deletes, or catalog changes complete.
func (h *Handler) serializeMutationCommands() {
	for _, name := range []string{
		"update", "findAndModify", "findandmodify", "insert", "delete",
		"profile", "create", "drop", "dropDatabase", "renameCollection", "collMod",
		"createIndexes", "dropIndexes", "compact", "replSetInitiate",
		"createRole", "updateRole", "dropRole", "grantPrivilegesToRole", "revokePrivilegesFromRole", "grantRolesToRole", "revokeRolesFromRole", "grantRolesToUser", "revokeRolesFromUser", "createUser", "updateUser", "dropUser", "dropAllUsersFromDatabase", "dropAllRolesFromDatabase",
	} {
		cmd := h.commands[name]
		if cmd == nil {
			continue
		}
		inner := cmd.Handler
		cmd.Handler = func(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
			// An active storage transaction already owns the mutation gate.
			if inTransaction(ctx) {
				return inner(ctx, msg)
			}
			// Bind before waiting. A replacement session with the same ID
			// must never revive a write queued by the previous generation.
			var sessionCtx context.Context
			if op, _ := ctx.Value(operationContextKey{}).(*operationLifetime); op != nil && op.lsid != nil {
				var done func()
				var err error
				sessionCtx, done, err = h.sessions.BeginWrite(ctx, op.lsid)
				if err != nil {
					return nil, err
				}
				defer done()
				defer watchOperationSession(ctx, sessionCtx)()
				if h.ReplSetName != "" {
					switch name {
					case "insert", "update", "delete", "findAndModify", "findandmodify":
						doc, _, _, err := msg.Sections()
						if err != nil {
							return nil, err
						}
						if number, ok := doc.Get("txnNumber").(int64); ok && number >= 0 {
							if err := h.sessions.PrepareRetryableWrite(ctx, sessionCtx, op.lsid, number); err != nil {
								return nil, transactionError(err)
							}
						}
					}
				}
			}
			release, err := h.lockMutation(ctx)
			if err != nil {
				return nil, err
			}
			defer release()
			// The gate can become available before AfterFunc runs.
			if sessionCtx != nil && sessionCtx.Err() != nil {
				return nil, sessionCtx.Err()
			}
			response, err := inner(ctx, msg)
			// CRUD and catalog writes publish when constructing their session reply.
			if err == nil && !publishesWriteTime(name) {
				h.applied.publish(time.Now())
			}
			return response, err
		}
	}
}
