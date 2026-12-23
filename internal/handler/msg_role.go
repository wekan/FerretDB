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

// Apply the same resource validation to stored grants and command input.
// Work on a copy so a later invalid privilege cannot partially change a role.
func applyRolePrivileges(doc *types.Document, db, cmd string, role common.CustomRole) (common.CustomRole, error) {
	privileges, err := common.GetRequiredParam[*types.Array](doc, "privileges")
	if err != nil {
		return role, err
	}
	scoped := make(map[common.CollectionResource][]string)
	if cmd == "grantPrivilegesToRole" || cmd == "revokePrivilegesFromRole" {
		for r, actions := range role.Collections {
			scoped[r] = actions
		}
	} else {
		role.Actions = nil
	}
	for i := range privileges.Len() {
		privilege, ok := must.NotFail(privileges.Get(i)).(*types.Document)
		if !ok || privilege.Len() != 2 {
			return role, roleError("Expected resource and actions")
		}
		resource, err := common.GetRequiredParam[*types.Document](privilege, "resource")
		if err != nil {
			return role, err
		}
		cluster, _ := resource.Get("cluster")
		var key common.CollectionResource
		if cluster == true && resource.Len() == 1 {
			if db != "admin" {
				return role, handlererrors.NewCommandErrorMsg(49, "Only admin roles may grant cluster actions")
			}
		} else {
			if resource.Len() != 2 {
				return role, roleError("Expected db and collection")
			}
			key.DB, err = common.GetRequiredParam[string](resource, "db")
			if err != nil {
				return role, err
			}
			key.Collection, err = common.GetRequiredParam[string](resource, "collection")
			if err != nil {
				return role, err
			}
			if db != "admin" && key.DB != db {
				return role, handlererrors.NewCommandErrorMsg(49, "Only admin roles may grant privileges across databases")
			}
		}
		names, err := common.GetRequiredParam[*types.Array](privilege, "actions")
		if err != nil {
			return role, err
		}
		actions := make([]string, 0, names.Len())
		for j := range names.Len() {
			action, _ := must.NotFail(names.Get(j)).(string)
			if cluster == true && !common.SupportedClusterAction(action) || cluster != true && action != "killAnyCursor" && action != "find" {
				return role, roleError("Unsupported action for resource")
			}
			actions = append(actions, action)
		}
		if cluster == true {
			role.Actions = changeActions(role.Actions, actions, cmd)
		} else {
			updated := changeActions(scoped[key], actions, cmd)
			if len(updated) == 0 {
				delete(scoped, key)
			} else {
				scoped[key] = updated
			}
		}
	}
	role.Collections = scoped
	return role, nil
}

func changeActions(current, actions []string, cmd string) []string {
	if cmd == "revokePrivilegesFromRole" {
		return slices.DeleteFunc(slices.Clone(current), func(action string) bool { return slices.Contains(actions, action) })
	}
	result := slices.Concat(current, actions)
	slices.Sort(result)
	return slices.Compact(result)
}

// resolveUserRoles shares catalog resolution between SCRAM and command dispatch.
// Built-in grants alone require no catalog lookup.
func (h *Handler) resolveUserRoles(ctx context.Context, db string, raw any) (context.Context, *types.Array, error) {
	roles, err := common.ParseUserRoles(ctx, db, raw)
	if err == nil || common.CustomRoles(ctx) != nil {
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
	roles := map[common.RoleReference]common.CustomRole{}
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
		scope, _ := common.GetRequiredParam[string](doc, "db")
		id, _ := doc.Get("_id")
		if !validRoleDatabase(scope) || id != scope+"."+name || name == "" {
			return nil, roleError("Invalid role record")
		}
		role, err := applyRolePrivileges(doc, scope, "createRole", common.CustomRole{})
		if err != nil {
			return nil, err
		}
		parents, err := customRoleParents(doc, scope)
		if err != nil {
			return nil, err
		}
		rules, _, err := authenticationRestrictions(doc, netip.Addr{}, netip.Addr{})
		if err != nil {
			return nil, err
		}
		role.Parents, role.Restrictions = parents, rules
		roles[common.RoleReference{DB: scope, Name: name}] = role
	}
	ctx = common.WithCustomRoles(ctx, roles)
	for _, role := range roles {
		for _, parent := range role.Parents {
			if _, ok := common.ResolveRole(ctx, parent.DB, parent.Name); !ok {
				return nil, roleError("Missing parent role")
			}
		}
	}
	return ctx, nil
}

func validRoleDatabase(db string) bool {
	return db != "" && db != "local" && db != "$external" && !strings.ContainsAny(db, ".\x00")
}

// MsgRole manages local roles under the same mutation gate as user grants.
func (h *Handler) MsgRole(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	ctx, err = h.prepareWriteConcern(ctx, doc)
	if err != nil {
		return nil, err
	}
	scope, _ := common.GetRequiredParam[string](doc, "$db")
	if !validRoleDatabase(scope) {
		return nil, roleError("Invalid role database")
	}
	cmd := doc.Command()
	name, err := common.GetRequiredParam[string](doc, cmd)
	if err != nil {
		return nil, err
	}
	switch name {
	case "root", "userAdminAnyDatabase", "backup", "restore", "enableSharding", "directShardOperations":
		if scope == "admin" {
			return nil, roleError("Reserved role name")
		}
	case "dbOwner", "userAdmin":
		return nil, roleError("Reserved role name")
	}
	if _, builtin := common.LookupDatabaseRole(scope, name); builtin || name == "" || strings.ContainsRune(name, 0) || strings.HasPrefix(name, "__") {
		return nil, roleError("Invalid or reserved role name")
	}
	if _, dup := doc.DuplicateKey(); dup || doc.Has("authenticationRestrictions") && cmd != "createRole" && cmd != "updateRole" {
		return nil, roleError("Duplicate fields or invalid authenticationRestrictions option")
	}
	ctx, err = h.roleCatalog(ctx)
	if err != nil {
		return nil, err
	}
	key := common.RoleReference{DB: scope, Name: name}
	current, exists := common.CustomRoles(ctx)[key]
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
	id := scope + "." + name
	if cmd == "dropRole" {
		if err = h.removeRoleGrants(ctx, scope, name); err != nil {
			return nil, err
		}
		_, err = coll.DeleteAll(ctx, &backends.DeleteAllParams{IDs: []any{id}})
	} else {
		updated, errUpdate := changeCustomRole(ctx, doc, key, current)
		if errUpdate != nil {
			return nil, errUpdate
		}
		saved := customRoleDocument(key, updated)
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
	var ids []any
	for ref := range common.CustomRoles(ctx) {
		if ref.DB == scope {
			ids = append(ids, scope+"."+ref.Name)
		}
	}
	if len(ids) > 0 {
		db, err := h.b.Database("admin")
		if err != nil {
			return nil, err
		}
		roles, err := db.Collection("system.roles")
		if err != nil {
			return nil, err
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
	// all admin roles, no surviving role may reference that database.
	if database != "admin" || name != "" {
		var updates []*types.Document
		for child, role := range common.CustomRoles(ctx) {
			parents := slices.DeleteFunc(slices.Clone(role.Parents), func(ref common.RoleReference) bool {
				return ref.DB == database && (name == "" || ref.Name == name)
			})
			if len(parents) != len(role.Parents) {
				role.Parents = parents
				updates = append(updates, customRoleDocument(child, role))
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

func customRoleDocument(key common.RoleReference, role common.CustomRole) *types.Document {
	privileges := types.MakeArray(1)
	if len(role.Actions) > 0 {
		appendDiagnosticPrivileges(privileges, role.Actions)
	}
	appendCollectionPrivileges(privileges, role.Collections)
	doc := must.NotFail(types.NewDocument("_id", key.DB+"."+key.Name, "role", key.Name, "db", key.DB, "roles", common.RoleReferences(role.Parents), "privileges", privileges))
	if role.Restrictions.Len() > 0 {
		doc.Set("authenticationRestrictions", role.Restrictions.DeepCopy())
	}
	return doc
}

func customRoleParents(doc *types.Document, db string) ([]common.RoleReference, error) {
	refs, err := common.GetRequiredParam[*types.Array](doc, "roles")
	if err != nil {
		return nil, err
	}
	parents := make([]common.RoleReference, 0, refs.Len())
	for i := range refs.Len() {
		name, scope, err := common.ParseRoleReference(db, must.NotFail(refs.Get(i)))
		if err != nil {
			return nil, err
		}
		if db != "admin" && scope != db {
			return nil, handlererrors.NewCommandErrorMsg(49, "Only admin roles may inherit across databases")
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

func changeCustomRole(ctx context.Context, doc *types.Document, key common.RoleReference, role common.CustomRole) (common.CustomRole, error) {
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
		parents, err := customRoleParents(doc, key.DB)
		if err != nil {
			return role, err
		}
		switch cmd {
		case "grantRolesToRole":
			parents = uniqueParents(slices.Concat(role.Parents, parents))
		case "revokeRolesFromRole":
			parents = slices.DeleteFunc(slices.Clone(role.Parents), func(n common.RoleReference) bool { return slices.Contains(parents, n) })
		}
		inherited := common.ExpandCustomRoles(ctx, common.RoleReferences(parents))
		for i := range inherited.Len() {
			ref := must.NotFail(inherited.Get(i)).(*types.Document)
			parent := must.NotFail(ref.Get("role")).(string)
			scope := must.NotFail(ref.Get("db")).(string)
			if scope == key.DB && parent == key.Name {
				return role, handlererrors.NewCommandErrorMsg(49, "Role inheritance would introduce a cycle")
			}
			if _, ok := common.ResolveRole(ctx, scope, parent); !ok {
				return role, handlererrors.NewCommandErrorMsg(handlererrors.ErrRoleNotFound, "Unknown parent role: "+parent)
			}
		}
		role.Parents = parents
	}
	if cmd == "createRole" || editActions || doc.Has("privileges") {
		return applyRolePrivileges(doc, key.DB, cmd, role)
	}
	return role, nil
}
