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
	"slices"
	"strings"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func roleError(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, message)
}

// diagnosticActions accepts only explicit cluster grants already enforced by the handler.
func diagnosticActions(doc *types.Document) ([]string, error) {
	privileges, err := common.GetRequiredParam[*types.Array](doc, "privileges")
	if err != nil {
		return nil, err
	}
	var actions []string
	for i := range privileges.Len() {
		privilege, ok := must.NotFail(privileges.Get(i)).(*types.Document)
		if !ok || privilege.Len() != 2 {
			return nil, roleError("Expected resource and actions")
		}
		resource, err := common.GetRequiredParam[*types.Document](privilege, "resource")
		if err != nil {
			return nil, err
		}
		cluster, _ := resource.Get("cluster")
		if resource.Len() != 1 || cluster != true {
			return nil, roleError("Only cluster resources are supported")
		}
		names, err := common.GetRequiredParam[*types.Array](privilege, "actions")
		if err != nil {
			return nil, err
		}
		for j := range names.Len() {
			action, ok := must.NotFail(names.Get(j)).(string)
			if !ok || !common.SupportedClusterAction(action) {
				return nil, roleError("Unsupported cluster action")
			}
			actions = append(actions, action)
		}
	}
	slices.Sort(actions)
	return slices.Compact(actions), nil
}

// Read a fresh snapshot for each command using custom grants, including getMore.
func (h *Handler) roleCatalog(ctx context.Context) (context.Context, error) {
	db, err := h.b.Database("admin")
	if err != nil {
		return nil, err
	}
	coll, err := db.Collection("system.roles")
	if err != nil {
		return nil, err
	}
	qr, err := coll.Query(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer qr.Iter.Close()
	roles := map[string][]string{}
	for {
		_, doc, err := qr.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		name, err := common.GetRequiredParam[string](doc, "role")
		if err != nil {
			return nil, err
		}
		scope, _ := doc.Get("db")
		id, _ := doc.Get("_id")
		if scope != "admin" || id != "admin."+name || name == "" {
			return nil, roleError("Invalid role record")
		}
		actions, err := diagnosticActions(doc)
		if err != nil {
			return nil, err
		}
		roles[name] = actions
	}
	return common.WithDiagnosticRoles(ctx, roles), nil
}

// MsgRole manages local admin roles under the same mutation gate as user grants.
func (h *Handler) MsgRole(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	ctx, err = h.prepareWriteConcern(ctx, doc)
	if err != nil {
		return nil, err
	}
	scope, _ := doc.Get("$db")
	if scope != "admin" {
		return nil, roleError("Cluster roles must be defined on admin")
	}
	cmd := doc.Command()
	name, err := common.GetRequiredParam[string](doc, cmd)
	if err != nil {
		return nil, err
	}
	switch name {
	case "root", "userAdmin", "userAdminAnyDatabase", "dbOwner", "backup", "restore", "enableSharding", "directShardOperations":
		return nil, roleError("Reserved role name")
	}
	if _, builtin := common.LookupDatabaseRole("admin", name); builtin || name == "" || strings.ContainsRune(name, 0) || strings.HasPrefix(name, "__") {
		return nil, roleError("Invalid or reserved role name")
	}
	if _, dup := doc.DuplicateKey(); dup || doc.Has("authenticationRestrictions") {
		return nil, roleError("Duplicate fields and role restrictions are unsupported")
	}
	ctx, err = h.roleCatalog(ctx)
	if err != nil {
		return nil, err
	}
	current, exists := common.DiagnosticRoles(ctx)[name]
	if cmd == "createRole" && exists {
		return nil, handlererrors.NewCommandErrorMsg(51002, "Role already exists")
	}
	if cmd != "createRole" && !exists {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrRoleNotFound, "Role not found")
	}
	db, err := h.b.Database("admin")
	if err != nil {
		return nil, err
	}
	coll, err := db.Collection("system.roles")
	if err != nil {
		return nil, err
	}
	id := "admin." + name
	if cmd == "dropRole" {
		if err = h.removeRoleGrants(ctx, name); err != nil {
			return nil, err
		}
		_, err = coll.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{id}})
	} else {
		if cmd == "createRole" || doc.Has("roles") {
			parents, e := common.GetRequiredParam[*types.Array](doc, "roles")
			if e != nil {
				return nil, e
			}
			if parents.Len() != 0 {
				return nil, roleError("Role inheritance is unsupported")
			}
		}
		actions, e := diagnosticActions(doc)
		if e != nil {
			return nil, e
		}
		switch cmd {
		case "grantPrivilegesToRole":
			actions = slices.Concat(current, actions)
			slices.Sort(actions)
			actions = slices.Compact(actions)
		case "revokePrivilegesFromRole":
			actions = slices.DeleteFunc(slices.Clone(current), func(action string) bool { return slices.Contains(actions, action) })
		}
		privileges := types.MakeArray(1)
		if len(actions) > 0 {
			appendDiagnosticPrivileges(privileges, actions)
		}
		saved := must.NotFail(types.NewDocument("_id", id, "role", name, "db", "admin", "roles", types.MakeArray(0), "privileges", privileges))
		if cmd == "createRole" {
			_, err = coll.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{saved}})
		} else {
			_, err = coll.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{saved}})
		}
	}
	if err != nil {
		return nil, err
	}
	return h.operationReply(ctx, doc, must.NotFail(types.NewDocument("ok", float64(1))))
}

// Remove assignments before deleting the definition so recreating a role cannot restore access.
func (h *Handler) removeRoleGrants(ctx context.Context, name string) error {
	db, err := h.b.Database("admin")
	if err != nil {
		return err
	}
	users, err := db.Collection("system.users")
	if err != nil {
		return err
	}
	qr, err := users.Query(ctx, nil)
	if err != nil {
		return err
	}
	defer qr.Iter.Close()
	remove := must.NotFail(types.NewArray(must.NotFail(types.NewDocument("role", name, "db", "admin"))))
	var changed []*types.Document
	for {
		_, doc, err := qr.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return err
		}
		raw, _ := doc.Get("roles")
		if raw == nil {
			continue
		}
		scope, err := common.GetRequiredParam[string](doc, "db")
		if err != nil {
			return err
		}
		current, err := common.ParseUserRoles(ctx, scope, raw)
		if err != nil {
			return err
		}
		remaining := common.ChangeUserRoles(current, remove, false)
		if remaining.Len() != current.Len() {
			saved := doc.DeepCopy()
			saved.Set("roles", remaining)
			changed = append(changed, saved)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	_, err = users.UpdateAll(ctx, &backends.UpdateAllParams{Docs: changed})
	return err
}
