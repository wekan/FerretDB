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

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgKillOp interrupts an authorized active operation.
func (h *Handler) MsgKillOp(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	db, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	if db != "admin" {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "killOp may only be run against the admin database")
	}

	value, _ := doc.Get("op")
	id, err := handlerparams.GetWholeNumberParam(value)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "killOp requires a numeric op field")
	}
	owner, err := h.diagnosticIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if err = h.interruptOperation(ctx, owner, id); err != nil {
		return nil, err
	}
	return documentOpMsg(must.NotFail(types.NewDocument("info", "attempting to kill op", "ok", float64(1))))
}

func (h *Handler) interruptOperation(ctx context.Context, owner conninfo.Principal, id int64) error {
	h.operationsMu.Lock()
	defer h.operationsMu.Unlock()
	op, ok := h.operations[id]
	if !ok {
		return nil
	}
	if op.owner != owner && !common.HasClusterAction(ctx, "killop") {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "killOp can only interrupt operations belonging to the current user")
	}
	op.cancel(errOperationKilled)
	return nil
}
