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
	"net/netip"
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

// resolveUserRoles shares catalog resolution between SCRAM and command dispatch.
// Built-in grants alone require no catalog lookup.
func (h *Handler) resolveUserRoles(ctx context.Context, db string, raw any) (context.Context, *types.Array, error) {
	roles, err := common.ParseUserRoles(ctx, db, raw)
	if err == nil || common.DiagnosticRoles(ctx) != nil {
		return ctx, roles, err
	}
	ctx, err = h.roleCatalog(ctx)
	if err != nil {
		return nil, nil, err
	}
	roles, err = common.ParseUserRoles(ctx, db, raw)
	return ctx, roles, err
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
	roles := map[string]common.DiagnosticRole{}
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
		parents, err := diagnosticParents(doc)
		if err != nil {
			return nil, err
		}
		rules, _, err := authenticationRestrictions(doc, netip.Addr{}, netip.Addr{})
		if err != nil {
			return nil, err
		}
		roles[name] = common.DiagnosticRole{Actions: actions, Parents: parents, Restrictions: rules}
	}
	ctx = common.WithDiagnosticRoles(ctx, roles)
	for _, role := range roles {
		for _, parent := range role.Parents {
			if _, ok := common.ResolveRole(ctx, parent.DB, parent.Name); !ok {
				return nil, roleError("Missing parent role")
			}
		}
	}
	return ctx, nil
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
	if _, dup := doc.DuplicateKey(); dup || doc.Has("authenticationRestrictions") && cmd != "createRole" && cmd != "updateRole" {
		return nil, roleError("Duplicate fields or invalid authenticationRestrictions option")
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
		if err = h.removeRoleGrants(ctx, "admin", name); err != nil {
			return nil, err
		}
		_, err = coll.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{id}})
	} else {
		updated, errUpdate := changeDiagnosticRole(ctx, doc, name, current)
		if errUpdate != nil {
			return nil, errUpdate
		}
		saved := diagnosticDocument(name, updated)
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

// MsgDropAllRolesFromDatabase removes grants by defining database, even
// for built-in roles. Only deleted custom definitions count toward n.
func (h *Handler) MsgDropAllRolesFromDatabase(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	if _, dup := doc.DuplicateKey(); dup {
		return nil, roleError("Duplicate command field")
	}
	scope, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	ctx, err = h.prepareWriteConcern(ctx, doc)
	if err != nil {
		return nil, err
	}
	ctx, err = h.roleCatalog(ctx)
	if err != nil {
		return nil, err
	}
	if err = h.removeRoleGrants(ctx, scope, ""); err != nil {
		return nil, err
	}
	var deleted int32
	// All supported custom definitions live on admin.
	if scope == "admin" && len(common.DiagnosticRoles(ctx)) > 0 {
		db, err := h.b.Database("admin")
		if err != nil {
			return nil, err
		}
		roles, err := db.Collection("system.roles")
		if err != nil {
			return nil, err
		}
		ids := make([]any, 0, len(common.DiagnosticRoles(ctx)))
		for name := range common.DiagnosticRoles(ctx) {
			ids = append(ids, "admin."+name)
		}
		result, err := roles.DeleteAll(ctx, &backends.DeleteAllParams{IDs: ids})
		if err != nil {
			return nil, err
		}
		deleted = result.Deleted
	}
	return h.operationReply(ctx, doc, must.NotFail(types.NewDocument("n", deleted, "ok", float64(1))))
}

// Remove assignments before deleting the definition so recreating a role cannot restore access.
func (h *Handler) removeRoleGrants(ctx context.Context, database, name string) error {
	db, err := h.b.Database("admin")
	if err != nil {
		return err
	}
	// Remove inherited grants as well as direct user grants. When dropping
	// all admin roles the definitions themselves will be deleted together.
	if database != "admin" || name != "" {
		var updates []*types.Document
		for child, role := range common.DiagnosticRoles(ctx) {
			parents := slices.DeleteFunc(slices.Clone(role.Parents), func(ref common.RoleReference) bool {
				return ref.DB == database && (name == "" || ref.Name == name)
			})
			if len(parents) != len(role.Parents) {
				role.Parents = parents
				updates = append(updates, diagnosticDocument(child, role))
			}
		}
		if len(updates) > 0 {
			coll, err := db.Collection("system.roles")
			if err != nil {
				return err
			}
			if _, err = coll.UpdateAll(ctx, &backends.UpdateAllParams{Docs: updates}); err != nil {
				return err
			}
		}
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
		remaining := types.MakeArray(current.Len())
		for i := range current.Len() {
			ref := must.NotFail(current.Get(i)).(*types.Document)
			if must.NotFail(ref.Get("db")) == database && (name == "" || must.NotFail(ref.Get("role")) == name) {
				continue
			}
			remaining.Append(ref)
		}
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

func diagnosticDocument(name string, role common.DiagnosticRole) *types.Document {
	privileges := types.MakeArray(1)
	if len(role.Actions) > 0 {
		appendDiagnosticPrivileges(privileges, role.Actions)
	}
	doc := must.NotFail(types.NewDocument("_id", "admin."+name, "role", name, "db", "admin", "roles", common.RoleReferences(role.Parents), "privileges", privileges))
	if role.Restrictions.Len() > 0 {
		doc.Set("authenticationRestrictions", role.Restrictions.DeepCopy())
	}
	return doc
}

func diagnosticParents(doc *types.Document) ([]common.RoleReference, error) {
	refs, err := common.GetRequiredParam[*types.Array](doc, "roles")
	if err != nil {
		return nil, err
	}
	parents := make([]common.RoleReference, 0, refs.Len())
	for i := range refs.Len() {
		name, scope, err := common.ParseRoleReference("admin", must.NotFail(refs.Get(i)))
		if err != nil {
			return nil, err
		}
		parents = append(parents, common.RoleReference{DB: scope, Name: name})
	}
	return uniqueParents(parents), nil
}

func uniqueParents(parents []common.RoleReference) []common.RoleReference {
	slices.SortFunc(parents, func(a, b common.RoleReference) int {
		if a.DB != b.DB {
			return strings.Compare(a.DB, b.DB)
		}
		return strings.Compare(a.Name, b.Name)
	})
	return slices.Compact(parents)
}

func changeDiagnosticRole(ctx context.Context, doc *types.Document, name string, role common.DiagnosticRole) (common.DiagnosticRole, error) {
	cmd := doc.Command()
	editParents := cmd == "grantRolesToRole" || cmd == "revokeRolesFromRole"
	editActions := cmd == "grantPrivilegesToRole" || cmd == "revokePrivilegesFromRole"
	if editParents && doc.Has("privileges") || editActions && doc.Has("roles") || cmd == "updateRole" && !doc.Has("roles") && !doc.Has("privileges") && !doc.Has("authenticationRestrictions") {
		return role, roleError("Invalid role update fields")
	}
	if doc.Has("authenticationRestrictions") {
		rules, _, err := authenticationRestrictions(doc, netip.Addr{}, netip.Addr{})
		if err != nil {
			return role, err
		}
		role.Restrictions = rules
	}
	if cmd == "createRole" || editParents || doc.Has("roles") {
		parents, err := diagnosticParents(doc)
		if err != nil {
			return role, err
		}
		switch cmd {
		case "grantRolesToRole":
			parents = uniqueParents(slices.Concat(role.Parents, parents))
		case "revokeRolesFromRole":
			parents = slices.DeleteFunc(slices.Clone(role.Parents), func(n common.RoleReference) bool { return slices.Contains(parents, n) })
		}
		inherited := common.ExpandDiagnosticRoles(ctx, common.RoleReferences(parents))
		for i := range inherited.Len() {
			ref := must.NotFail(inherited.Get(i)).(*types.Document)
			parent := must.NotFail(ref.Get("role")).(string)
			scope := must.NotFail(ref.Get("db")).(string)
			if scope == "admin" && parent == name {
				return role, handlererrors.NewCommandErrorMsg(49, "Role inheritance would introduce a cycle")
			}
			if _, ok := common.ResolveRole(ctx, scope, parent); !ok {
				return role, handlererrors.NewCommandErrorMsg(handlererrors.ErrRoleNotFound, "Unknown parent role: "+parent)
			}
		}
		role.Parents = parents
	}
	if cmd == "createRole" || editActions || doc.Has("privileges") {
		actions, err := diagnosticActions(doc)
		if err != nil {
			return role, err
		}
		switch cmd {
		case "grantPrivilegesToRole":
			actions = slices.Concat(role.Actions, actions)
			slices.Sort(actions)
			actions = slices.Compact(actions)
		case "revokePrivilegesFromRole":
			actions = slices.DeleteFunc(slices.Clone(role.Actions), func(action string) bool { return slices.Contains(actions, action) })
		}
		role.Actions = actions
	}
	return role, nil
}
