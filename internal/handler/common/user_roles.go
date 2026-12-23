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

package common

import (
	"context"
	"slices"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type roleKey struct{}

// DatabaseRole describes a supported data grant. Global grants are defined
// only on admin, even when assigned to a user from another database.
type DatabaseRole struct {
	Global, Write, Admin bool
	ClusterActions       []string
}

// Keep the advertised privileges and command checks on the same action list.
var monitorActions = []string{
	"getCmdLineOpts", "getDefaultRWConcern", "getLog", "getParameter", "hostInfo", "inprog",
	"listDatabases", "listSessions", "replSetGetConfig", "replSetGetStatus", "serverStatus",
}

var clusterActions = map[string][]string{
	"clusterMonitor": monitorActions,
	"clusterManager": {"getDefaultRWConcern", "listSessions", "replSetGetConfig", "replSetGetStatus"},
	"hostManager":    {"killAnyCursor", "killAnySession", "killop"},
	"clusterAdmin":   slices.Concat(monitorActions, []string{"killAnyCursor", "killAnySession", "killop"}),
}

// LookupDatabaseRole validates the role's defining database.
func LookupDatabaseRole(db, name string) (DatabaseRole, bool) {
	if actions, ok := clusterActions[name]; ok {
		return DatabaseRole{ClusterActions: actions}, db == "admin"
	}
	switch name {
	case "dbAdmin", "dbAdminAnyDatabase":
		global := name == "dbAdminAnyDatabase"
		return DatabaseRole{Global: global, Admin: true}, !global || db == "admin"
	case "read", "readWrite":
		return DatabaseRole{Write: name == "readWrite"}, true
	case "readAnyDatabase", "readWriteAnyDatabase":
		return DatabaseRole{Global: true, Write: name == "readWriteAnyDatabase"}, db == "admin"
	}
	return DatabaseRole{}, false
}

// ParseUserRoles normalizes local role names and explicit database grants.
func ParseUserRoles(ctx context.Context, db string, raw any) (*types.Array, error) {
	input, ok := raw.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "roles must be an array")
	}
	result := types.MakeArray(input.Len())
	seen := map[[2]string]bool{}
	for i := range input.Len() {
		v, _ := input.Get(i)
		name, scope, err := ParseRoleReference(db, v)
		if err != nil {
			return nil, err
		}
		if _, ok := ResolveRole(ctx, scope, name); !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrRoleNotFound, "Could not find role: "+name+"@"+scope)
		}
		key := [2]string{scope, name}
		if seen[key] {
			continue
		}
		seen[key] = true
		result.Append(must.NotFail(types.NewDocument("role", name, "db", scope)))
	}
	return result, nil
}

// WithUserRoles sets the authenticated user's grants for one command.
func WithUserRoles(ctx context.Context, roles *types.Array) context.Context {
	return context.WithValue(ctx, roleKey{}, ExpandDiagnosticRoles(ctx, roles))
}

// AuthenticatedUserRoles returns role and db pairs for connectionStatus.
func AuthenticatedUserRoles(ctx context.Context) *types.Array {
	if roles, ok := ctx.Value(roleKey{}).(*types.Array); ok {
		return roles.DeepCopy()
	}
	return types.MakeArray(0)
}

// ExpressionRoles includes the qualified role IDs returned by $$USER_ROLES.
func ExpressionRoles(ctx context.Context) *types.Array {
	roles := AuthenticatedUserRoles(ctx)
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		role.Set("_id", must.NotFail(role.Get("db")).(string)+"."+must.NotFail(role.Get("role")).(string))
	}
	return roles
}

// HasLocalRoleRestrictions reports whether local grants limit this connection.
func HasLocalRoleRestrictions(ctx context.Context) bool {
	_, restricted := ctx.Value(roleKey{}).(*types.Array)
	return restricted
}

// HasDatabaseRole checks the grants attached by local SCRAM dispatch.
// Setup and backend-authenticated connections have no local role restriction.
func HasDatabaseRole(ctx context.Context, db string, write bool) bool {
	roles, restricted := ctx.Value(roleKey{}).(*types.Array)
	if !restricted {
		return true
	}
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		scope := must.NotFail(role.Get("db")).(string)
		grant, ok := LookupDatabaseRole(scope, must.NotFail(role.Get("role")).(string))
		if !ok || grant.Admin || len(grant.ClusterActions) > 0 || write && !grant.Write {
			continue
		}
		if grant.Global {
			if db != "local" && db != "config" {
				return true
			}
		} else if db == scope {
			return true
		}
	}
	return false
}

// HasDatabaseAdmin checks maintenance grants independently of document access.
func HasDatabaseAdmin(ctx context.Context, db string) bool {
	if db == "" || db == "local" || db == "admin" || db == "config" {
		return false
	}
	roles, ok := ctx.Value(roleKey{}).(*types.Array)
	if !ok {
		return false
	}
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		scope := must.NotFail(role.Get("db")).(string)
		grant, ok := LookupDatabaseRole(scope, must.NotFail(role.Get("role")).(string))
		if ok && grant.Admin && (grant.Global || scope == db) {
			return true
		}
	}
	return false
}

// ChangeUserRoles combines normalized grants by database and role. Repeating
// a grant or revocation has no further effect.
func ChangeUserRoles(current, requested *types.Array, grant bool) *types.Array {
	result := types.MakeArray(current.Len())
	seen := map[[2]string]bool{}
	add := func(roles *types.Array, include bool) {
		for i := range roles.Len() {
			role := must.NotFail(roles.Get(i)).(*types.Document)
			key := [2]string{must.NotFail(role.Get("db")).(string), must.NotFail(role.Get("role")).(string)}
			if seen[key] {
				continue
			}
			seen[key] = true
			if include {
				result.Append(role)
			}
		}
	}
	add(requested, grant)
	add(current, true)
	return result
}

// ParseRoleReference accepts either a local name or a qualified role.
func ParseRoleReference(db string, v any) (string, string, error) {
	name, scope := "", db
	switch role := v.(type) {
	case string:
		name = role
	case *types.Document:
		if role.Len() != 2 || !role.Has("role") || !role.Has("db") {
			return "", "", handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected role and db")
		}
		n, _ := role.Get("role")
		d, _ := role.Get("db")
		name, _ = n.(string)
		scope, _ = d.(string)
	}
	if name == "" || scope == "" {
		return "", "", handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Role name and database must be nonempty strings")
	}
	return name, scope, nil
}

// CanListAllDatabases checks the cluster-level listDatabases action.
// A global role can list local and config without reading their collections.
func CanListAllDatabases(ctx context.Context) bool {
	roles, restricted := ctx.Value(roleKey{}).(*types.Array)
	if !restricted {
		return true
	}
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		scope := must.NotFail(role.Get("db")).(string)
		name := must.NotFail(role.Get("role")).(string)
		if grant, ok := ResolveRole(ctx, scope, name); ok && (grant.Global || slices.Contains(grant.ClusterActions, "listDatabases")) {
			return true
		}
	}
	return false
}

// CanInspectRole requires an exact grant. Listing all roles requires setup access.
func CanInspectRole(ctx context.Context, db, name string) bool {
	roles, restricted := ctx.Value(roleKey{}).(*types.Array)
	if !restricted {
		return true
	}
	for i := range roles.Len() {
		r := must.NotFail(roles.Get(i)).(*types.Document)
		if must.NotFail(r.Get("db")) == db && must.NotFail(r.Get("role")) == name {
			return true
		}
	}
	return false
}

// HasClusterAction checks only explicit grants on local SCRAM accounts.
func HasClusterAction(ctx context.Context, action string) bool {
	roles, _ := ctx.Value(roleKey{}).(*types.Array)
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		scope := must.NotFail(role.Get("db")).(string)
		name := must.NotFail(role.Get("role")).(string)
		grant, ok := ResolveRole(ctx, scope, name)
		if ok && slices.Contains(grant.ClusterActions, action) {
			return true
		}
	}
	return false
}

type diagnosticRoleKey struct{}

// SupportedClusterAction limits local grants to actions enforced by built-in roles.
func SupportedClusterAction(action string) bool {
	return slices.Contains(clusterActions["clusterAdmin"], action)
}

// DiagnosticRole stores direct grants only. Resolve parent links from the
// current command's catalog so revocations reach existing connections.
type DiagnosticRole struct {
	Restrictions *types.Array
	Actions      []string
	Parents      []RoleReference
}

// RoleReference identifies a role by its defining database and name.
type RoleReference struct {
	DB, Name string
}

func (r RoleReference) document() *types.Document {
	return must.NotFail(types.NewDocument("role", r.Name, "db", r.DB))
}

// RoleReferences produces qualified grant documents for storage and wire replies.
func RoleReferences(refs []RoleReference) *types.Array {
	result := types.MakeArray(len(refs))
	for _, ref := range refs {
		result.Append(ref.document())
	}
	return result
}

// DiagnosticReferences qualifies local admin role names.
func DiagnosticReferences(names []string) *types.Array {
	result := types.MakeArray(len(names))
	for _, name := range names {
		result.Append(RoleReference{DB: "admin", Name: name}.document())
	}
	return result
}

// ExpandDiagnosticRoles follows each edge at most once, even with shared ancestors.
func ExpandDiagnosticRoles(ctx context.Context, roles *types.Array) *types.Array {
	catalog := DiagnosticRoles(ctx)
	if len(catalog) == 0 {
		return roles
	}
	result := roles.DeepCopy()
	seen := map[RoleReference]bool{}
	var queue []string
	add := func(ref RoleReference) bool {
		if seen[ref] {
			return false
		}
		seen[ref] = true
		if ref.DB == "admin" {
			queue = append(queue, ref.Name)
		}
		return true
	}
	for i := range roles.Len() {
		ref := must.NotFail(roles.Get(i)).(*types.Document)
		add(RoleReference{DB: must.NotFail(ref.Get("db")).(string), Name: must.NotFail(ref.Get("role")).(string)})
	}
	for i := 0; i < len(queue); i++ {
		for _, parent := range catalog[queue[i]].Parents {
			if add(parent) {
				result.Append(parent.document())
			}
		}
	}
	return result
}

// WithDiagnosticRoles attaches the current admin catalog to a command.
func WithDiagnosticRoles(ctx context.Context, roles map[string]DiagnosticRole) context.Context {
	return context.WithValue(ctx, diagnosticRoleKey{}, roles)
}

// DiagnosticRoles returns the read-only custom role catalog.
func DiagnosticRoles(ctx context.Context) map[string]DiagnosticRole {
	roles, _ := ctx.Value(diagnosticRoleKey{}).(map[string]DiagnosticRole)
	return roles
}

// ResolveRole looks up a built-in or custom diagnostic role.
func ResolveRole(ctx context.Context, db, name string) (DatabaseRole, bool) {
	if grant, ok := LookupDatabaseRole(db, name); ok || db != "admin" {
		return grant, ok
	}
	role, ok := DiagnosticRoles(ctx)[name]
	return DatabaseRole{ClusterActions: role.Actions}, ok
}
