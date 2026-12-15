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

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgGetDefaultRWConcern reports the implicit concern levels of a local deployment.
func (h *Handler) MsgGetDefaultRWConcern(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	inMemory, err := common.GetOptionalParam(doc, "inMemory", false)
	if err != nil {
		return nil, err
	}
	db, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	if db != "admin" {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized,
			"getDefaultRWConcern may only be run against the admin database.")
	}

	// Reads use the local backend and writes are acknowledged by that backend.
	// An operationTime would imply a causal snapshot boundary that we cannot provide.
	res := must.NotFail(types.NewDocument(
		"defaultReadConcern", must.NotFail(types.NewDocument("level", "local")),
		"defaultWriteConcern", must.NotFail(types.NewDocument("w", int32(1), "wtimeout", int32(0))),
		"defaultReadConcernSource", "implicit",
		"defaultWriteConcernSource", "implicit",
		"ok", float64(1),
	))
	if inMemory {
		res.Set("inMemory", true)
	}
	return documentOpMsg(res)
}
