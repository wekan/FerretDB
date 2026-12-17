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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type roleKey struct{}

// ParseUserRoles normalizes local role names and explicit database grants.
func ParseUserRoles(db string, raw any) (*types.Array, error) {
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
		if name != "read" && name != "readWrite" {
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
	return context.WithValue(ctx, roleKey{}, roles)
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

// CanListAllDatabases reports whether the connection has unrestricted catalog access.
func CanListAllDatabases(ctx context.Context) bool {
	_, restricted := ctx.Value(roleKey{}).(*types.Array)
	return !restricted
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
		if must.NotFail(role.Get("db")) != db {
			continue
		}
		name, _ := role.Get("role")
		if name == "readWrite" || !write && name == "read" {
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
