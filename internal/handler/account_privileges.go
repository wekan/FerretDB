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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/types"
)

// canManageAccount authorizes the whole request before the user catalog is
// opened for mutation. The setup identity has implicit access outside roles.
func (h *Handler) canManageAccount(ctx context.Context, doc *types.Document, authDB, caller string) bool {
	cmd := doc.Command()
	raw, _ := doc.Get("$db")
	db, _ := raw.(string)
	if db == "" || strings.Contains(db, ".") {
		return false
	}
	has := func(action string) bool { return common.HasCollectionAction(ctx, db, "", action) }
	if cmd == "dropAllUsersFromDatabase" {
		return db != h.SetupDatabase && has("dropUser")
	}
	raw, _ = doc.Get(cmd)
	user, _ := raw.(string)
	if user == "" || db == h.SetupDatabase && user == h.SetupUsername {
		return false
	}
	own := db == authDB && user == caller
	switch cmd {
	case "dropUser":
		return has("dropUser")
	case "updateUser":
		roles := doc.Has("roles")
		if roles && (!canReplaceGrants(ctx) || !canEditParents(ctx, doc, db, "grantRole", true)) {
			return false
		}
		password := doc.Has("pwd") || doc.Has("mechanisms")
		metadata := doc.Has("customData")
		restrictions := doc.Has("authenticationRestrictions")
		return (roles || password || metadata || restrictions) &&
			(!password || has("changePassword") || own && has("changeOwnPassword")) &&
			(!metadata || has("changeCustomData") || own && has("changeOwnCustomData")) &&
			(!restrictions || has("setAuthenticationRestriction"))
	case "createUser":
		if !has("createUser") || doc.Has("authenticationRestrictions") && !has("setAuthenticationRestriction") {
			return false
		}
	case "grantRolesToUser", "revokeRolesFromUser":
	default:
		return false
	}
	action := "grantRole"
	if cmd == "revokeRolesFromUser" {
		action = "revokeRole"
	}
	return canEditParents(ctx, doc, db, action, cmd == "createUser")
}

// A replacement can implicitly revoke grants in any database. Only the
// empty database and collection resource covers that operation.
func canReplaceGrants(ctx context.Context) bool {
	return common.HasCollectionAction(ctx, "", "", "revokeRole")
}

func canEditParents(ctx context.Context, doc *types.Document, db, action string, allowEmpty bool) bool {
	raw, _ := doc.Get("roles")
	roles, ok := raw.(*types.Array)
	if !ok || !allowEmpty && roles.Len() == 0 {
		return false
	}
	for i := range roles.Len() {
		role, _ := roles.Get(i)
		_, scope, err := common.ParseRoleReference(db, role)
		if err != nil || !common.HasCollectionAction(ctx, scope, "", action) {
			return false
		}
	}
	return true
}

// canManageRole checks the defining database for lifecycle operations,
// and the scope of each parent or privilege for incremental changes.
func canManageRole(ctx context.Context, doc *types.Document) bool {
	raw, _ := doc.Get("$db")
	db, _ := raw.(string)
	if !validRoleDatabase(db) {
		return false
	}
	has := func(action string) bool { return common.HasCollectionAction(ctx, db, "", action) }
	cmd := doc.Command()
	switch cmd {
	case "dropRole", "dropAllRolesFromDatabase":
		return has("dropRole")
	case "createRole":
		if !has("createRole") {
			return false
		}
	case "updateRole":
		if !canReplaceGrants(ctx) {
			return false
		}
	case "grantRolesToRole":
		return canEditParents(ctx, doc, db, "grantRole", false)
	case "revokeRolesFromRole":
		return canEditParents(ctx, doc, db, "revokeRole", false)
	case "grantPrivilegesToRole":
		return canEditPrivileges(ctx, doc, "grantRole", false)
	case "revokePrivilegesFromRole":
		return canEditPrivileges(ctx, doc, "revokeRole", false)
	default:
		return false
	}
	return (!doc.Has("authenticationRestrictions") || has("setAuthenticationRestriction")) &&
		(!doc.Has("roles") || canEditParents(ctx, doc, db, "grantRole", true)) &&
		(!doc.Has("privileges") || canEditPrivileges(ctx, doc, "grantRole", true))
}

func canEditPrivileges(ctx context.Context, doc *types.Document, action string, allowEmpty bool) bool {
	raw, _ := doc.Get("privileges")
	privileges, ok := raw.(*types.Array)
	if !ok || !allowEmpty && privileges.Len() == 0 {
		return false
	}
	for i := range privileges.Len() {
		item, _ := privileges.Get(i)
		privilege, _ := item.(*types.Document)
		value, _ := privilege.Get("resource")
		resource, _ := value.(*types.Document)
		target, _ := resource.Get("db")
		scope, _ := target.(string)
		// Cluster and cross-database resources require authority on admin.
		if scope == "" {
			scope = "admin"
		}
		if !common.HasCollectionAction(ctx, scope, "", action) {
			return false
		}
	}
	return true
}
