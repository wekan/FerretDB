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
	"slices"
	"strings"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type selfUserInfoKey struct{}

// MsgUsersInfo implements `usersInfo` command.
//
// The passed context is canceled when the client connection is closed.
func (h *Handler) MsgUsersInfo(connCtx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	document, err := opMsgDocument(msg)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	dbName, err := common.GetRequiredParam[string](document, "$db")
	if err != nil {
		return nil, err
	}

	usersInfo, err := document.Get(document.Command())
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	query, err := common.GetOptionalNullParam[*types.Document](document, "filter", nil)
	if err != nil {
		return nil, err
	}
	showCustomData, err := common.GetOptionalParam(document, "showCustomData", true)
	if err != nil {
		return nil, err
	}
	common.Ignored(document, h.L, "comment")

	var (
		users    []usersInfoPair
		allDBs   bool // allDBs set to true means we want users from all databases
		singleDB bool // singleDB set to true means we want users from a single database (when usersInfo: 1)
	)

	showCredentials, err := common.GetOptionalParam(document, "showCredentials", false)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	switch user := usersInfo.(type) {
	case *types.Document:
		if all, _ := user.Get("forAllDBs"); all == true {
			allDBs = true
			break
		}

		var u usersInfoPair
		if err = u.extract(user, dbName); err != nil {
			return nil, lazyerrors.Error(err)
		}

		users = append(users, u)
	case *types.Array:
		if user.Len() == 0 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$or argument must be a non-empty array")
		}
		for i := 0; i < user.Len(); i++ {
			var ui any
			ui, err = user.Get(i)
			if err != nil {
				return nil, lazyerrors.Error(err)
			}

			if ui != nil {
				var u usersInfoPair

				if err = u.extract(ui, dbName); err != nil {
					return nil, lazyerrors.Error(err)
				}

				users = append(users, u)
			}
		}
	case string:
		var u usersInfoPair
		if err = u.extract(user, dbName); err != nil {
			return nil, lazyerrors.Error(err)
		}

		users = append(users, u)
	default:
		if n, exact, ok := types.NumericInt64Ceiling(user); ok && exact && n == 1 {
			singleDB = true
			break
		}
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			"UserName must be either a string or an object",
			document.Command(),
		)
	}

	privileges, err := common.GetOptionalParam(document, "showPrivileges", false)
	if err != nil {
		return nil, err
	}
	restrictions, err := common.GetOptionalParam(document, "showAuthenticationRestrictions", false)
	if err != nil {
		return nil, err
	}
	if (privileges || restrictions) && (singleDB || allDBs || query != nil) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation, "Privilege or restriction details require exact-match usersInfo queries")
	}

	if query != nil {
		if err := common.ValidateMatchFilter(query); err != nil {
			return nil, err
		}
	}
	var iter types.DocumentsIterator
	if self, ok := connCtx.Value(selfUserInfoKey{}).(*types.Document); ok {
		// Authorize every selector before consulting the catalog or applying
		// the caller's filter. A self-only request uses the authenticated record.
		username, _ := self.Get("user")
		scope, _ := self.Get("db")
		if allDBs && !common.HasClusterAction(connCtx, "viewUser") || singleDB && !common.HasCollectionAction(connCtx, dbName, "", "viewUser") {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to list users")
		}
		selfOnly := !singleDB && !allDBs
		for _, u := range users {
			if u.username == username && u.db == scope {
				continue
			}
			if !common.HasCollectionAction(connCtx, u.db, "", "viewUser") {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to inspect another user")
			}
			selfOnly = false
		}
		if selfOnly {
			iter = iterator.Values(iterator.ForSlice([]*types.Document{self.DeepCopy()}))
		}
	}
	if iter == nil {
		adminDB, err := h.b.Database("admin")
		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		usersCol, err := adminDB.Collection("system.users")
		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		// Filter isn't being passed to the query as we are filtering after retrieving all data
		// from the database due to limitations of the internal/backends filters.
		qr, err := usersCol.Query(connCtx, nil)
		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		iter = qr.Iter
	}
	defer iter.Close()

	// Match database and username independently so a dotted selector
	// cannot match an account from a different authorized namespace.
	requested := make(map[usersInfoPair]bool, len(users))
	for _, u := range users {
		requested[u] = true
	}

	var res *types.Array
	res, err = types.NewArray()
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	for {
		_, v, err := iter.Next()

		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		if !allDBs {
			db, _ := v.Get("db")
			scope, _ := db.(string)
			raw, _ := v.Get("user")
			username, _ := raw.(string)
			if singleDB && scope != dbName || !singleDB && !requested[usersInfoPair{username: username, db: scope}] {
				continue
			}
		}
		if !showCustomData {
			v.Remove("customData")
		}
		if v.Has("credentials") {
			credentials := must.NotFail(v.Get("credentials")).(*types.Document)
			if credentialsKeys := credentials.Keys(); len(credentialsKeys) > 0 {
				mechanisms := must.NotFail(types.NewArray())
				for _, k := range credentialsKeys {
					mechanisms.Append(k)
				}

				v.Set("mechanisms", mechanisms)
			}
		}

		if !showCredentials {
			v.Remove("credentials")
		}

		if !restrictions {
			v.Remove("authenticationRestrictions")
		}
		// Match only the fields visible in the reply.
		if query != nil {
			ok, err := common.FilterDocumentContext(connCtx, v, query)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		if privileges || restrictions {
			raw, _ := v.Get("roles")
			scope, err := common.GetRequiredParam[string](v, "db")
			if err != nil {
				return nil, err
			}
			roles, err := common.ParseUserRoles(connCtx, scope, raw)
			if err != nil {
				return nil, err
			}
			addInheritedDetails(connCtx, v, roles, true)
			if restrictions && !v.Has("authenticationRestrictions") {
				v.Set("authenticationRestrictions", types.MakeArray(0))
			}
		}
		res.Append(v)
	}

	return documentOpMsg(
		must.NotFail(types.NewDocument(
			"users", res,
			"ok", float64(1),
		)),
	)
}

// usersInfoPair is a pair of username and database name.
type usersInfoPair struct {
	username string
	db       string
}

// extract username and db from v.
func (p *usersInfoPair) extract(v any, dbName string) error {
	switch vt := v.(type) {
	case *types.Document:
		for _, key := range vt.Keys() {
			if key != "user" && key != "db" {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "UserName contains an unknown field named: '"+key)
			}
		}
		ui, err := vt.Get("user")
		if err != nil {
			return handlererrors.NewCommandErrorMsg(
				handlererrors.ErrBadValue,
				"UserName must contain a field named: user",
			)
		}

		var ok bool
		p.username, ok = ui.(string)

		if !ok {
			return handlererrors.NewCommandErrorMsg(
				handlererrors.ErrBadValue,
				fmt.Sprintf("UserName must contain a string field named: user. But, has type %T", ui),
			)
		}

		db, err := vt.Get("db")
		if err != nil {
			return handlererrors.NewCommandErrorMsg(
				handlererrors.ErrBadValue,
				"UserName must contain a field named: db",
			)
		}

		if db != nil {
			p.db, ok = db.(string)
			if !ok {
				return handlererrors.NewCommandErrorMsg(
					handlererrors.ErrBadValue,
					fmt.Sprintf("UserName must contain a string field named: db. But, has type %T", db),
				)
			}
		}

		return nil
	case string:
		p.username = vt
		p.db = dbName

		return nil
	default:
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "UserName must be either a string or an object")
	}
}

// usersInfoFilter returns a filter for usersInfo command.
//
// When allDBs is true, it returns a filter for all databases.
// When singleDB is true, it returns a filter for a single database (case when usersInfo: 1 is invoked).
// Otherwise, it filters by any pair of user and database.
func usersInfoFilter(allDBs, singleDB bool, dbName string, pairs []usersInfoPair) (*types.Document, error) {
	filter := must.NotFail(types.NewDocument())

	if allDBs {
		return filter, nil
	}

	if singleDB {
		filter.Set("db", must.NotFail(types.NewDocument("$eq", dbName)))
		return filter, nil
	}

	ps := []any{}
	for _, p := range pairs {
		ps = append(ps, p.db+"."+p.username)
	}

	ids, err := types.NewArray(ps...)
	if err != nil {
		return nil, lazyerrors.Error(err)
	}

	filter.Set("_id", must.NotFail(types.NewDocument("$in", ids)))

	return filter, nil
}

// MsgRolesInfo reports the local roles visible to this connection.
func (h *Handler) MsgRolesInfo(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
	doc, err := opMsgDocument(msg)
	if err != nil {
		return nil, err
	}
	db, err := common.GetRequiredParam[string](doc, "$db")
	if err != nil {
		return nil, err
	}
	show, err := common.GetOptionalParam(doc, "showBuiltinRoles", false)
	if err != nil {
		return nil, err
	}
	restrictions, err := common.GetOptionalParam(doc, "showAuthenticationRestrictions", false)
	if err != nil {
		return nil, err
	}
	var privileges, fragment bool
	if doc.Has("showPrivileges") {
		v, _ := doc.Get("showPrivileges")
		switch value := v.(type) {
		case bool:
			privileges = value
		case string:
			fragment = value == "asUserFragment"
		case int32, int64, float64:
			privileges = value != int32(0) && value != int64(0) && value != float64(0)
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Invalid showPrivileges option")
		}
		if _, ok := v.(string); ok && !fragment {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected asUserFragment")
		}
	}
	deny := func() error {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to inspect roles")
	}
	raw, _ := doc.Get("rolesInfo")
	var refs *types.Array
	switch v := raw.(type) {
	case *types.Array:
		refs = v
	case string, *types.Document:
		refs = must.NotFail(types.NewArray(v))
	default:
		if n, exact, ok := types.NumericInt64Ceiling(v); !ok || !exact || n != 1 {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Expected a role, list of roles or 1")
		}
		if !common.CanInspectRole(ctx, db, "") {
			return nil, deny()
		}
		if fragment {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation, "Cannot get user fragment for all roles in a database")
		}
		refs = types.MakeArray(2)
		var names []string
		for key := range common.CustomRoles(ctx) {
			if key.DB == db {
				names = append(names, key.Name)
			}
		}
		slices.Sort(names)
		for _, name := range names {
			refs.Append(name)
		}
		if show {
			refs.Append("read")
			refs.Append("readWrite", "dbAdmin", "userAdmin", "dbOwner")
			if db == "admin" {
				refs.Append("backup", "restore", "root", "userAdminAnyDatabase", "dbAdminAnyDatabase", "readAnyDatabase", "readWriteAnyDatabase", "clusterMonitor", "hostManager", "clusterManager", "clusterAdmin")
			}
		}
	}
	result := types.MakeArray(refs.Len())
	for i := range refs.Len() {
		name, scope, err := common.ParseRoleReference(db, must.NotFail(refs.Get(i)))
		if err != nil {
			return nil, err
		}
		if !common.CanInspectRole(ctx, scope, name) {
			return nil, deny()
		}
		if fragment {
			result.Append(must.NotFail(types.NewDocument("role", name, "db", scope)))
			continue
		}
		key := common.RoleReference{DB: scope, Name: name}
		_, builtin := common.LookupDatabaseRole(scope, name)
		grant, ok := common.ResolveRole(ctx, scope, name)
		if !ok {
			continue
		}
		role := must.NotFail(types.NewDocument("db", scope, "role", name, "roles", types.MakeArray(0), "inheritedRoles", types.MakeArray(0), "isBuiltin", builtin))
		if !builtin {
			direct := common.RoleReferences(common.CustomRoles(ctx)[key].Parents)
			role.Set("_id", scope+"."+name)
			role.Set("roles", direct)
			role.Set("inheritedRoles", common.ExpandCustomRoles(ctx, direct))
		}
		if builtin && name == "readWriteAnyDatabase" {
			parent := must.NotFail(types.NewArray(must.NotFail(types.NewDocument("role", "readAnyDatabase", "db", "admin"))))
			role.Set("roles", parent)
			role.Set("inheritedRoles", parent.DeepCopy())
		}
		if privileges {
			actions := types.MakeArray(2)
			if grant.UserAdmin || len(grant.NamespaceActions) > 0 {
				actions = databasePrivileges(ctx, common.RoleReferences([]common.RoleReference{key}))
			} else {
				if grant.Global {
					scope = ""
				}
				if !builtin || len(grant.ClusterActions) > 0 {
					if len(grant.ClusterActions) > 0 {
						appendDiagnosticPrivileges(actions, grant.ClusterActions)
					}
				} else {
					appendDatabasePrivileges(actions, scope, !grant.Admin, grant.Write, grant.Admin)
				}
				if grant.Global && !grant.Write {
					appendListDatabases(actions)
				}
				if !builtin {
					appendCollectionPrivileges(actions, common.CustomRoles(ctx)[key].Collections)
				}

			}
			role.Set("privileges", actions)
			inherited := actions.DeepCopy()
			if !builtin {
				refs := common.ExpandCustomRoles(ctx, common.RoleReferences([]common.RoleReference{key}))
				inherited = databasePrivileges(ctx, refs)
			}
			if builtin && name == "readWriteAnyDatabase" {
				appendListDatabases(inherited)
			}
			role.Set("inheritedPrivileges", inherited)
		}
		if restrictions {
			refs := types.MakeArray(0)
			if !builtin {
				refs = common.RoleReferences([]common.RoleReference{key})
			}
			role.Set("authenticationRestrictions", roleRestrictionGroups(ctx, refs, key))
			role.Set("inheritedAuthenticationRestrictions", roleRestrictionGroups(ctx, common.ExpandCustomRoles(ctx, refs), key))
		}
		result.Append(role)
	}
	if fragment {
		user := must.NotFail(types.NewDocument("roles", result))
		addInheritedDetails(ctx, user, result, restrictions)
		return documentOpMsg(must.NotFail(types.NewDocument("userFragment", user, "ok", float64(1))))
	}
	return documentOpMsg(must.NotFail(types.NewDocument("roles", result, "ok", float64(1))))
}

// addInheritedDetails preserves requested roles but combines overlapping resources.
func addInheritedDetails(ctx context.Context, user *types.Document, roles *types.Array, restrictions bool) {
	parents := types.MakeArray(1)
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		if must.NotFail(role.Get("role")) == "readWriteAnyDatabase" && must.NotFail(role.Get("db")) == "admin" {
			parents.Append(must.NotFail(types.NewDocument("role", "readAnyDatabase", "db", "admin")))
			break
		}
	}
	inherited := common.ExpandCustomRoles(ctx, common.ChangeUserRoles(parents, roles, true))
	user.Set("inheritedRoles", inherited)
	user.Set("inheritedPrivileges", databasePrivileges(ctx, inherited))
	if restrictions {
		user.Set("inheritedAuthenticationRestrictions", roleRestrictionGroups(ctx, inherited, common.RoleReference{}))
	}
}

func databasePrivileges(ctx context.Context, roles *types.Array) *types.Array {
	var databases []string
	var cluster []string
	scoped := make(map[common.CollectionResource][]string)
	grants := map[string]struct{ read, write, admin bool }{}
	for i := range roles.Len() {
		role := must.NotFail(roles.Get(i)).(*types.Document)
		db := must.NotFail(role.Get("db")).(string)
		name := must.NotFail(role.Get("role")).(string)
		grant, ok := common.ResolveRole(ctx, db, name)
		if !ok {
			continue
		}
		cluster = append(cluster, grant.ClusterActions...)
		if len(grant.NamespaceActions) > 0 {
			resource := common.CollectionResource{}
			scoped[resource] = append(scoped[resource], grant.NamespaceActions...)
		}
		if grant.UserAdmin {
			scopes := []string{db}
			if grant.Global {
				scopes = []string{"", "local", "config"}
			}
			for _, scope := range scopes {
				resource := common.CollectionResource{DB: scope}
				scoped[resource] = append(scoped[resource], common.UserAdminActions()...)
			}
			if !grant.Write {
				continue
			}
		}
		if _, builtin := common.LookupDatabaseRole(db, name); !builtin || len(grant.ClusterActions) > 0 && !grant.Write {
			for resource, actions := range common.CustomRoles(ctx)[common.RoleReference{DB: db, Name: name}].Collections {
				scoped[resource] = append(scoped[resource], actions...)
			}
			continue
		}
		if grant.Global {
			db = ""
		}
		if _, ok := grants[db]; !ok {
			databases = append(databases, db)
		}
		g := grants[db]
		g.read = g.read || !grant.Admin || grant.Write
		g.write = g.write || grant.Write
		g.admin = g.admin || grant.Admin
		grants[db] = g
	}
	result := types.MakeArray(2 * len(databases))
	if _, global := grants[""]; global {
		cluster = append(cluster, "listDatabases")
	}
	if len(cluster) > 0 {
		appendDiagnosticPrivileges(result, cluster)
	}
	for _, db := range databases {
		g := grants[db]
		appendDatabasePrivileges(result, db, g.read, g.write, g.admin)
	}
	appendCollectionPrivileges(result, scoped)
	return result
}

func appendListDatabases(result *types.Array) {
	resource := must.NotFail(types.NewDocument("cluster", true))
	result.Append(must.NotFail(types.NewDocument("resource", resource, "actions", must.NotFail(types.NewArray("listDatabases")))))
}

// MongoDB 8.0 built-in role metadata. Command authorization is handled separately.
func appendDatabasePrivileges(result *types.Array, db string, read, write, admin bool) {
	names := []string{"changeStream", "collStats", "dbHash", "dbStats", "find", "killCursors", "listCollections", "listIndexes", "listSearchIndexes", "planCacheRead"}
	if write {
		names = []string{"changeStream", "cleanupStructuredEncryptionData", "collStats", "compactStructuredEncryptionData", "convertToCapped", "createCollection", "createIndex", "createSearchIndexes", "dbHash", "dbStats", "dropCollection", "dropIndex", "dropSearchIndex", "find", "insert", "killCursors", "listCollections", "listIndexes", "listSearchIndexes", "updateSearchIndex", "planCacheRead", "remove", "renameCollectionSameDB", "update"}
	}
	dataNames := names
	if !read {
		names = nil
	}
	if admin {
		names = append(names, "bypassDocumentValidation", "collMod", "collStats", "compact", "createCollection", "createIndex", "createSearchIndexes", "dbStats", "dropCollection", "dropDatabase", "dropIndex", "dropSearchIndex", "enableProfiler", "listCollections", "listIndexes", "listSearchIndexes", "renameCollectionSameDB", "updateSearchIndex", "validate")
		slices.Sort(names)
		names = slices.Compact(names)
	}
	for _, collection := range []string{"", "system.js"} {
		if collection == "system.js" {
			if !read {
				continue
			}
			names = dataNames
		}
		resource := must.NotFail(types.NewDocument("db", db, "collection", collection))
		actions := types.MakeArray(len(names))
		for _, name := range names {
			actions.Append(name)
		}
		result.Append(must.NotFail(types.NewDocument("resource", resource, "actions", actions)))
	}
	if admin {
		resource := must.NotFail(types.NewDocument("db", db, "collection", profileCollection))
		result.Append(must.NotFail(types.NewDocument("resource", resource, "actions", must.NotFail(types.NewArray("collStats", "dropCollection", "find", "killCursors", "listIndexes")))))
	}
}

func appendDiagnosticPrivileges(result *types.Array, names []string) {
	names = slices.Clone(names)
	slices.Sort(names)
	actions := types.MakeArray(len(names))
	for _, name := range slices.Compact(names) {
		actions.Append(name)
	}
	resource := must.NotFail(types.NewDocument("cluster", true))
	result.Append(must.NotFail(types.NewDocument("resource", resource, "actions", actions)))
}

// Merge actions on the same resource, including those from built-in roles.
func appendCollectionPrivileges(result *types.Array, scoped map[common.CollectionResource][]string) {
	if len(scoped) == 0 {
		return
	}
	keys := make([]common.CollectionResource, 0, len(scoped))
	for key := range scoped {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b common.CollectionResource) int {
		if a.DB != b.DB {
			return strings.Compare(a.DB, b.DB)
		}
		return strings.Compare(a.Collection, b.Collection)
	})
	entries := make(map[common.CollectionResource]*types.Document, result.Len())
	for i := range result.Len() {
		v := must.NotFail(result.Get(i)).(*types.Document)
		resource := must.NotFail(v.Get("resource")).(*types.Document)
		if resource.Has("cluster") {
			continue
		}
		db := must.NotFail(resource.Get("db")).(string)
		coll := must.NotFail(resource.Get("collection")).(string)
		entries[common.CollectionResource{DB: db, Collection: coll}] = v
	}
	for _, key := range keys {
		actions := slices.Clone(scoped[key])
		entry := entries[key]
		if entry != nil {
			existing := must.NotFail(entry.Get("actions")).(*types.Array)
			for j := range existing.Len() {
				actions = append(actions, must.NotFail(existing.Get(j)).(string))
			}
		}
		if entry == nil {
			resource := must.NotFail(types.NewDocument("db", key.DB, "collection", key.Collection))
			entry = must.NotFail(types.NewDocument("resource", resource))
			result.Append(entry)
		}
		slices.Sort(actions)
		values := types.MakeArray(len(actions))
		for _, action := range slices.Compact(actions) {
			values.Append(action)
		}
		entry.Set("actions", values)
	}
}
