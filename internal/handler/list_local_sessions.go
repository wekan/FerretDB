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
	"fmt"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func (h *Handler) listLocalSessionDocuments(ctx context.Context, value any) ([]*types.Document, error) {
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, fmt.Sprintf(
			"$listLocalSessions options must be specified in an object, but found: %s", handlerparams.AliasFromType(value)))
	}
	for _, key := range spec.Keys() {
		if key != "allUsers" && key != "users" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40415),
				fmt.Sprintf("BSON field '$listLocalSessions.%s' is an unknown field.", key))
		}
	}

	allUsers, err := common.GetOptionalParam(spec, "allUsers", false)
	if err != nil {
		return nil, err
	}
	users, err := common.GetOptionalParam[*types.Array](spec, "users", nil)
	if err != nil {
		return nil, err
	}
	if allUsers && users.Len() != 0 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(12),
			"$listLocalSessions may not specify {allUsers:true} and {users:[...]} at the same time")
	}

	username, _, conversation, authDB := conninfo.Get(ctx).Auth()
	if conversation != nil && !conversation.Valid() {
		return nil, listLocalSessionsUnauthorized()
	}
	if username != "" && conversation == nil {
		if _, err := h.b.Status(ctx, new(backends.StatusParams)); err != nil {
			return nil, err
		}
	}
	if username == "" {
		authDB = ""
	}
	if allUsers && username != "" {
		return nil, listLocalSessionsUnauthorized()
	}
	for i := range users.Len() {
		user, ok := must.NotFail(users.Get(i)).(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "$listLocalSessions users must be objects")
		}
		name, err := common.GetRequiredParam[string](user, "user")
		if err != nil {
			return nil, err
		}
		db, err := common.GetRequiredParam[string](user, "db")
		if err != nil {
			return nil, err
		}
		if name != username || db != authDB {
			return nil, listLocalSessionsUnauthorized()
		}
	}

	sessions := h.sessions.LocalSessions(ctx)
	documents := make([]*types.Document, 0, len(sessions))
	for _, session := range sessions {
		id := must.NotFail(types.NewDocument(
			"id", types.Binary{Subtype: types.BinaryUUID, B: session.ID[:]},
			"uid", types.Binary{Subtype: types.BinaryGeneric, B: session.User[:]},
		))
		documents = append(documents, must.NotFail(types.NewDocument("_id", id, "lastUse", session.LastUse.UTC())))
	}
	return documents, nil
}

func listLocalSessionsUnauthorized() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized,
		"$listLocalSessions can only list sessions belonging to the current user")
}
