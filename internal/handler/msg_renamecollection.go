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
	"strings"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MsgRenameCollection implements `renameCollection` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgRenameCollection(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	var err error

	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}
	connCtx, err = h.prepareWriteConcern(connCtx, document)
	if err != nil {
		return nil, err
	}

	dropTarget, err := common.GetOptionalParam(document, "dropTarget", false)
	if err != nil {
		return nil, err
	}

	ignoredFields := []string{
		"comment",
	}
	common.Ignored(document, h.L, ignoredFields...)

	command := document.Command()

	oldName, err := common.GetRequiredParam[string](document, command)
	if err != nil {
		from, fe := document.Get(command)
		if fe != nil || from == types.Null {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrMissingField,
				"BSON field 'renameCollection.from' is missing but a required field",
				command,
			)
		}

		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf("collection name has invalid type %s", handlerparams.AliasFromType(from)),
			command,
		)
	}

	newName, err := common.GetRequiredParam[string](document, "to")
	if err != nil {
		if to, te := document.Get("to"); te != nil || to == types.Null {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrMissingField,
				"BSON field 'renameCollection.to' is missing but a required field",
				command,
			)
		}

		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			"'to' must be of type String",
			command,
		)
	}

	oldDBName, oldCName, err := handlerparams.SplitNamespace(oldName, command)
	if err != nil {
		return nil, err
	}

	newDBName, newCName, err := handlerparams.SplitNamespace(newName, command)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrInvalidNamespace,
			fmt.Sprintf("Invalid target namespace: %s", newName),
			command,
		)
	}

	// The command runs on admin, but the grant covers the parsed namespaces.
	if common.HasLocalRoleRestrictions(connCtx) {
		commandDB, _ := document.Get("$db")
		if commandDB != "admin" || oldDBName != newDBName ||
			oldDBName == "admin" || oldDBName == "local" || oldDBName == "config" ||
			strings.HasPrefix(oldCName, "system.") || strings.HasPrefix(newCName, "system.") ||
			!canRenameCollection(connCtx, oldDBName, oldCName, newCName, dropTarget) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to execute renameCollection")
		}
	}

	// support cross-database rename
	// TODO https://github.com/FerretDB/FerretDB/issues/2563
	if oldDBName != newDBName {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrNotImplemented,
			"Command renameCollection does not support cross-database rename",
			command,
		)
	}

	if oldCName == newCName {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrIllegalOperation,
			"Can't rename a collection to itself",
			command,
		)
	}

	db, err := h.b.Database(oldDBName)
	if err != nil {
		if backends.ErrorCodeIs(err, backends.ErrorCodeDatabaseNameIsInvalid) {
			msg := fmt.Sprintf("Invalid namespace specified '%s'", oldName)
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrInvalidNamespace, msg, command)
		}

		return nil, lazyerrors.Error(err)
	}

	err = db.RenameCollection(connCtx, &backends.RenameCollectionParams{
		OldName:    oldCName,
		NewName:    newCName,
		DropTarget: dropTarget,
	})

	switch {
	case err == nil:
	// do nothing
	case errors.Is(err, backends.ErrRenameDropTargetUnsupported):
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, err.Error(), command)
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionAlreadyExists):
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrNamespaceExists,
			"target namespace exists",
			command,
		)
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist):
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrNamespaceNotFound,
			fmt.Sprintf("Source collection %s does not exist", oldName),
			command,
		)
	case backends.ErrorCodeIs(err, backends.ErrorCodeCollectionNameIsInvalid):
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrIllegalOperation,
			fmt.Sprintf("error with target namespace: Invalid collection name: %s", newCName),
			command,
		)
	default:
		return nil, lazyerrors.Error(err)
	}

	return h.operationReply(connCtx, document,
		must.NotFail(types.NewDocument(
			"ok", float64(1),
		)),
	)
}

// canRenameCollection checks same-database privileges before either
// namespace is opened. A rename must not make unreadable data readable.
func canRenameCollection(ctx context.Context, db, from, to string, dropTarget bool) bool {
	if common.HasDatabaseRole(ctx, db, true) {
		return true
	}
	admin := common.HasDatabaseAdmin(ctx, db)
	has := func(coll, action string) bool { return common.HasCollectionAction(ctx, db, coll, action) }
	if dropTarget && !admin && !has(to, "dropCollection") {
		return false
	}
	readAll := common.HasDatabaseRole(ctx, db, false)
	readSource := readAll || has(from, "find")
	if admin || has("", "renameCollectionSameDB") {
		return readSource || !has(to, "find")
	}
	return readSource && has(from, "dropCollection") && has(to, "insert") && has(to, "createIndex")
}
