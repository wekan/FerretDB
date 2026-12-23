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
	"log/slog"
	"strings"

	"github.com/FerretDB/wire"

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

// command represents a handler for single command.
type command struct {
	// anonymous indicates that the command does not require authentication.
	anonymous bool

	// Handler processes this command.
	//
	// The passed context is canceled when the client disconnects.
	Handler func(context.Context, *wire.OpMsg) (*wire.OpMsg, error)

	// Help is shown in the `listCommands` command output.
	// If empty, that command is hidden, but still can be used.
	Help string
}

// initCommands initializes the commands map for that handler instance.
func (h *Handler) initCommands() {
	h.commands = map[string]*command{
		// sorted alphabetically
		"abortTransaction": {
			Handler: h.MsgAbortTransaction,
			Help:    "Aborts a transaction (compatibility no-op; writes already auto-committed are not rolled back).",
		},
		"aggregate": {
			Handler: h.MsgAggregate,
			Help:    "Returns aggregated data.",
		},
		"buildInfo": {
			Handler:   h.MsgBuildInfo,
			anonymous: true,
			Help:      "Returns a summary of the build information.",
		},
		"buildinfo": { // old lowercase variant
			Handler:   h.MsgBuildInfo,
			anonymous: true,
			Help:      "", // hidden
		},
		"collMod": {
			Handler: h.MsgCollMod,
			Help:    "Adds options to a collection or modify view definitions.",
		},
		"collStats": {
			Handler: h.MsgCollStats,
			Help:    "Returns storage data for a collection.",
		},
		"commitTransaction": {
			Handler: h.MsgCommitTransaction,
			Help:    "Commits a transaction (compatibility no-op; each write already auto-commits).",
		},
		"compact": {
			Handler: h.MsgCompact,
			Help:    "Reduces the disk space collection takes and refreshes its statistics.",
		},
		"connectionStatus": {
			Handler:   h.MsgConnectionStatus,
			anonymous: true,
			Help: "Returns information about the current connection, " +
				"specifically the state of authenticated users and their available permissions.",
		},
		"count": {
			Handler: h.MsgCount,
			Help:    "Returns the count of documents that's matched by the query.",
		},
		"create": {
			Handler: h.MsgCreate,
			Help:    "Creates the collection.",
		},
		"createIndexes": {
			Handler: h.MsgCreateIndexes,
			Help:    "Creates indexes on a collection.",
		},
		"createSearchIndexes": {
			Handler: h.MsgCreateSearchIndexes,
			Help:    "Creates local vector search indexes.",
		},
		"currentOp": {
			Handler: h.MsgCurrentOp,
			Help:    "Returns information about operations currently in progress.",
		},
		"dataSize": {
			Handler: h.MsgDataSize,
			Help:    "Returns the size of the collection in bytes.",
		},
		"dbStats": {
			Handler: h.MsgDBStats,
			Help:    "Returns the statistics of the database.",
		},
		"dbstats": { // old lowercase variant
			Handler: h.MsgDBStats,
			Help:    "", // hidden
		},
		"debugError": {
			Handler: h.MsgDebugError,
			Help:    "Returns error for debugging.",
		},
		"delete": {
			Handler: h.MsgDelete,
			Help:    "Deletes documents matched by the query.",
		},
		"distinct": {
			Handler: h.MsgDistinct,
			Help:    "Returns an array of distinct values for the given field.",
		},
		"drop": {
			Handler: h.MsgDrop,
			Help:    "Drops the collection.",
		},
		"dropDatabase": {
			Handler: h.MsgDropDatabase,
			Help:    "Drops production database.",
		},
		"dropIndexes": {
			Handler: h.MsgDropIndexes,
			Help:    "Drops indexes on a collection.",
		},
		"dropSearchIndex": {
			Handler: h.MsgDropSearchIndex,
			Help:    "Drops a local vector search index.",
		},
		"endSessions": {
			Handler: h.MsgEndSessions,
			Help:    "Ends logical sessions (compatibility no-op; sessions carry no server-side state).",
		},
		"explain": {
			Handler: h.MsgExplain,
			Help:    "Returns the execution plan.",
		},
		"find": {
			Handler: h.MsgFind,
			Help:    "Returns documents matched by the query.",
		},
		"findAndModify": {
			Handler: h.MsgFindAndModify,
			Help:    "Updates or deletes, and returns a document matched by the query.",
		},
		"findandmodify": { // old lowercase variant
			Handler: h.MsgFindAndModify,
			Help:    "", // hidden
		},
		"getCmdLineOpts": {
			Handler: h.MsgGetCmdLineOpts,
			Help:    "Returns a summary of all runtime and configuration options.",
		},
		"getDefaultRWConcern": {
			Handler: h.MsgGetDefaultRWConcern,
			Help:    "Returns the implicit default read and write concerns.",
		},
		"getFreeMonitoringStatus": {
			Handler: h.MsgGetFreeMonitoringStatus,
			Help:    "Returns a status of the free monitoring.",
		},
		"getLog": {
			Handler: h.MsgGetLog,
			Help:    "Returns the most recent logged events from memory.",
		},
		"getMore": {
			Handler: h.MsgGetMore,
			Help:    "Returns the next batch of documents from a cursor.",
		},
		"getParameter": {
			Handler: h.MsgGetParameter,
			Help:    "Returns the value of the parameter.",
		},
		"hello": {
			Handler:   h.MsgHello,
			anonymous: true,
			Help:      "Returns the role of the FerretDB instance.",
		},
		"hostInfo": {
			Handler: h.MsgHostInfo,
			Help:    "Returns a summary of the system information.",
		},
		"insert": {
			Handler: h.MsgInsert,
			Help:    "Inserts documents into the database.",
		},
		"isMaster": {
			Handler:   h.MsgIsMaster,
			anonymous: true,
			Help:      "Returns the role of the FerretDB instance.",
		},
		"ismaster": { // old lowercase variant
			Handler:   h.MsgIsMaster,
			anonymous: true,
			Help:      "", // hidden
		},
		"killAllSessions": {
			Handler: h.MsgKillAllSessions,
			Help:    "Ends sessions for the specified users, or all sessions for an empty list.",
		},
		"killAllSessionsByPattern": {
			Handler: h.MsgKillAllSessionsByPattern,
			Help:    "Ends logical sessions matching the supplied patterns.",
		},
		"killCursors": {
			Handler: h.MsgKillCursors,
			Help:    "Closes server cursors.",
		},
		"killOp": {
			Handler: h.MsgKillOp,
			Help:    "Interrupts an authorized active operation.",
		},
		"killSessions": {
			Handler: h.MsgKillSessions,
			Help:    "Ends selected sessions of the current user.",
		},
		"listCollections": {
			Handler: h.MsgListCollections,
			Help:    "Returns the information of the collections and views in the database.",
		},
		"listCommands": {
			Handler: h.MsgListCommands,
			Help:    "Returns a list of currently supported commands.",
		},
		"listDatabases": {
			Handler: h.MsgListDatabases,
			Help:    "Returns a summary of all the databases.",
		},
		"listIndexes": {
			Handler: h.MsgListIndexes,
			Help:    "Returns a summary of indexes of the specified collection.",
		},
		"logout": {
			Handler:   h.MsgLogout,
			anonymous: true,
			Help:      "Logs out from the current session.",
		},
		"ping": {
			Handler:   h.MsgPing,
			anonymous: true,
			Help:      "Returns a pong response.",
		},
		"profile": {Handler: h.MsgProfile, Help: "Configure database profiling or inspect profiling settings."},
		"refreshSessions": {
			Handler: h.MsgRefreshSessions,
			Help:    "Refreshes logical sessions (compatibility no-op; sessions carry no server-side state).",
		},
		"renameCollection": {
			Handler: h.MsgRenameCollection,
			Help:    "Changes the name of an existing collection.",
		},
		"replSetGetConfig": {
			Handler: h.MsgReplSetGetConfig,
			Help:    "Returns the replica set configuration (single-node set of one, for OpLog tailing).",
		},
		"replSetGetStatus": {
			Handler: h.MsgReplSetGetStatus,
			Help:    "Returns the replica set status (single-node set of one, for OpLog tailing).",
		},
		"replSetInitiate": {
			Handler: h.MsgReplSetInitiate,
			Help:    "Ensures the OpLog exists (single-node replica set of one; no real multi-node replication).",
		},
		"saslStart": {
			Handler:   h.MsgSASLStart,
			anonymous: true,
			Help:      "", // hidden
		},
		"saslContinue": {
			Handler:   h.MsgSASLContinue,
			anonymous: true,
			Help:      "", // hidden
		},
		"serverStatus": {
			Handler: h.MsgServerStatus,
			Help:    "Returns an overview of the databases state.",
		},
		"setFreeMonitoring": {
			Handler: h.MsgSetFreeMonitoring,
			Help:    "Toggles free monitoring.",
		},
		"startSession": {
			Handler: h.MsgStartSession,
			Help:    "Starts a logical session (compatibility; sessions are accepted but carry no server-side state).",
		},
		"update": {
			Handler: h.MsgUpdate,
			Help:    "Updates documents that are matched by the query.",
		},
		"updateSearchIndex": {
			Handler: h.MsgUpdateSearchIndex,
			Help:    "Updates a local vector search index.",
		},
		"validate": {
			Handler: h.MsgValidate,
			Help:    "Validates collection.",
		},
		"whatsmyuri": {
			Handler:   h.MsgWhatsMyURI,
			anonymous: true,
			Help:      "Returns peer information.",
		},
		// please keep sorted alphabetically
	}

	if h.EnableNewAuth {
		// sorted alphabetically
		for _, cmd := range []string{"createRole", "updateRole", "dropRole", "grantPrivilegesToRole", "revokePrivilegesFromRole", "grantRolesToRole", "revokeRolesFromRole"} {
			h.commands[cmd] = &command{Handler: h.MsgRole, Help: "Manage local SCRAM roles."}
		}
		h.commands["createUser"] = &command{
			Handler: h.MsgCreateUser,
			Help:    "Creates a new user.",
		}
		h.commands["dropAllRolesFromDatabase"] = &command{Handler: h.MsgDropAllRolesFromDatabase, Help: "Remove custom roles and all grants defined on this database."}
		h.commands["dropAllUsersFromDatabase"] = &command{
			Handler: h.MsgDropAllUsersFromDatabase,
			Help:    "Drops all user from database.",
		}
		h.commands["dropUser"] = &command{
			Handler: h.MsgDropUser,
			Help:    "Drops user.",
		}
		h.commands["grantRolesToUser"] = &command{Handler: h.MsgUpdateUser, Help: "Grant local database roles to a user."}
		h.commands["revokeRolesFromUser"] = &command{Handler: h.MsgUpdateUser, Help: "Revoke local database roles from a user."}
		h.commands["updateUser"] = &command{
			Handler: h.MsgUpdateUser,
			Help:    "Updates user.",
		}
		h.commands["rolesInfo"] = &command{Handler: h.MsgRolesInfo, Help: "Returns information about local database roles."}
		h.commands["usersInfo"] = &command{
			Handler: h.MsgUsersInfo,
			Help:    "Returns information about users.",
		}
		// please keep sorted alphabetically
	}

	// Self-throttle command (custom): lets a client that shares the host learn how
	// busy FerretDB is and ask it to slow down when the host CPU is high. anonymous
	// so a client's monitor can always reach it, even under load. See
	// internal/handler/throttle.go.
	h.commands["throttle"] = &command{
		Handler:   h.MsgThrottle,
		anonymous: true,
		Help:      "Report activity and slow FerretDB down when the host CPU is high.",
	}

	h.serializeMutationCommands()

	for name, cmd := range h.commands {
		switch name {
		case "find", "getMore", "aggregate", "count", "distinct", "insert", "update", "delete", "findAndModify", "findandmodify":
			cmd.Handler = h.profileCommand(name, cmd.Handler)
		}
		if name != "commitTransaction" && name != "abortTransaction" {
			inner := cmd.Handler
			cmd.Handler = func(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
				return h.dispatchTransaction(ctx, msg, name, inner)
			}
		}
		if h.EnableNewAuth && !cmd.anonymous {
			cmdHandler := h.commands[name].Handler

			h.commands[name].Handler = func(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
				if err := checkSCRAMConversation(ctx, name, h.L); err != nil {
					return nil, err
				}

				ctx, err := h.localRoleContext(ctx, name, msg)
				if err != nil {
					return nil, err
				}
				return cmdHandler(ctx, msg)
			}
		}
	}

	// Self-throttle: wrap every command so that, while a client has asked FerretDB to
	// slow down (via the throttle command), each command pauses briefly — lowering
	// FerretDB CPU use and yielding time to other software on the host. The throttle
	// command itself and cheap health/handshake commands are excluded so a client's
	// monitoring and control are never delayed.
	for name := range h.commands {
		switch name {
		case "throttle", "hello", "ismaster", "isMaster", "ping":
			continue
		}

		cmdName := name
		inner := h.commands[name].Handler
		h.commands[name].Handler = func(ctx context.Context, msg *wire.OpMsg) (*wire.OpMsg, error) {
			throttleCount(cmdName)
			throttleApply(ctx)
			return inner(ctx, msg)
		}
	}
}

// checkSCRAMConversation returns error if SCRAM conversation is not valid.
func checkSCRAMConversation(ctx context.Context, command string, l *slog.Logger) error {
	_, _, conv, _ := conninfo.Get(ctx).Auth()

	switch {
	case conv == nil:
		l.WarnContext(ctx, "checkSCRAMConversation: no conversation")

	case !conv.Valid():
		l.WarnContext(
			ctx,
			"checkSCRAMConversation: invalid conversation",
			slog.String("username", conv.Username()), slog.Bool("valid", conv.Valid()), slog.Bool("done", conv.Done()),
		)

	default:
		l.DebugContext(
			ctx,
			"checkSCRAMConversation: passed",
			slog.String("username", conv.Username()), slog.Bool("valid", conv.Valid()), slog.Bool("done", conv.Done()),
		)

		return nil
	}

	return handlererrors.NewCommandErrorMsgWithArgument(
		handlererrors.ErrUnauthorized,
		fmt.Sprintf("Command %s requires authentication", command),
		"checkSCRAMConversation",
	)
}

// Commands returns a map of enabled commands.
func (h *Handler) Commands() map[string]*command {
	return h.commands
}

// localRoleContext reads grants for each authenticated command so revoking
// a role affects existing connections. Only the configured setup identity
// administers local users. SQL credentials never become MongoDB grants.
func (h *Handler) localRoleContext(ctx context.Context, name string, msg *wire.OpMsg) (context.Context, error) {
	info := conninfo.Get(ctx)
	username, _, _, db := info.Auth()
	setup := username != "" && username == h.SetupUsername && db == h.SetupDatabase
	switch name {
	case "rolesInfo", "usersInfo":
		var err error
		ctx, err = h.roleCatalog(ctx)
		if err != nil {
			return nil, err
		}
	}
	if setup && !strings.HasSuffix(name, "User") && name != "dropAllUsersFromDatabase" && name != "dropAllRolesFromDatabase" && name != "usersInfo" && !strings.HasSuffix(name, "Role") {
		return ctx, nil
	}
	deny := func() (context.Context, error) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Not authorized to execute "+name)
	}
	switch name {
	case "replSetInitiate",
		"getFreeMonitoringStatus", "setFreeMonitoring":
		if !setup {
			return deny()
		}
	}
	user, err := h.localUser(ctx, db, username)
	if err != nil || info.UserID() == "" || localUserID(user) != info.UserID() {
		return deny()
	}
	if setup {
		return ctx, nil
	}
	raw, _ := user.Get("roles")
	ctx, roles, err := h.resolveUserRoles(ctx, db, raw)
	if err != nil {
		return deny()
	}
	ctx = common.WithUserRoles(ctx, roles)
	if name == "usersInfo" {
		return context.WithValue(ctx, selfUserInfoKey{}, user), nil
	}
	switch name {
	case "createRole", "updateRole", "dropRole", "grantPrivilegesToRole", "revokePrivilegesFromRole", "grantRolesToRole", "revokeRolesFromRole", "dropAllRolesFromDatabase":
		doc, err := opMsgDocument(msg)
		if err != nil {
			return nil, err
		}
		if !canManageRole(ctx, doc) {
			return deny()
		}
		return ctx, nil
	case "createUser", "updateUser", "dropUser", "dropAllUsersFromDatabase", "grantRolesToUser", "revokeRolesFromUser":
		doc, err := opMsgDocument(msg)
		if err != nil {
			return nil, err
		}
		if !h.canManageAccount(ctx, doc, db, username) {
			return deny()
		}
		return ctx, nil
	case "getCmdLineOpts", "getDefaultRWConcern", "getLog", "getParameter", "hostInfo", "serverStatus", "replSetGetConfig", "replSetGetStatus",
		"killAllSessions", "killAllSessionsByPattern":
		action := name
		if name == "killAllSessions" || name == "killAllSessionsByPattern" {
			action = "killAnySession"
		}
		if !common.HasClusterAction(ctx, action) {
			return deny()
		}
		header, err := msg.Section0()
		if err != nil {
			return nil, err
		}
		if header.Get("$db") != "admin" {
			return deny()
		}
		return ctx, nil
	}
	// Catalog writes can require a write grant even when they do not
	// advance the applied timestamp through operationReply.
	var write, maintenance, adminOnly bool
	switch name {
	case "profile", "dropDatabase", "collMod", "compact", "validate":
		adminOnly = true
	case "listCollections", "listIndexes", "collStats", "dbStats", "dbstats":
		maintenance = true
	case "create", "drop", "createIndexes", "dropIndexes", "createSearchIndexes", "updateSearchIndex", "dropSearchIndex":
		write, maintenance = true, true
	case "getMore", "explain", "find", "aggregate", "count", "distinct":
	case "insert", "update", "delete", "findAndModify", "findandmodify":
		write = true
	default:
		return ctx, nil
	}
	header, err := msg.Section0()
	if err != nil {
		return nil, err
	}
	target, _ := header.Get("$db").(string)
	collection, _ := header.Get(name).(string)
	if name == "getMore" {
		collection, _ = header.Get("collection").(string)
		if id, ok := header.Get("getMore").(int64); ok {
			if c := h.cursors.Get(id); c != nil && c.DB == target && c.Collection == collection {
				if stream, ok := c.Data.(*changeStreamCursor); ok {
					if !canWatch(ctx, target, collection, stream.collection == nil, stream.options.allChangesForCluster) {
						return deny()
					}
					return ctx, nil
				}
			}
			diagnostic, err := h.checkDiagnosticCursor(ctx, id, target, collection)
			if err != nil {
				return nil, err
			}
			if diagnostic && (target == "admin" || target == "config") {
				return ctx, nil
			}
		}
	}
	if (name == "aggregate" || name == "explain") && (target == "admin" || target == "config") {
		doc, err := opMsgDocument(msg)
		if err != nil {
			return nil, err
		}
		if diagnosticPipeline(doc) || target == "admin" && canOpenWatch(ctx, target, doc) {
			return ctx, nil
		}
	}
	if collection == profileCollection && common.HasDatabaseAdmin(ctx, target) {
		switch name {
		case "find", "getMore", "aggregate", "count", "distinct", "listIndexes", "collStats", "drop":
			return ctx, nil
		}
	}
	if strings.HasPrefix(collection, "system.") || target == "admin" && name != "find" || target == "config" || target == "local" {
		return deny()
	}
	if (maintenance || adminOnly) && common.HasDatabaseAdmin(ctx, target) {
		return ctx, nil
	}
	if !adminOnly && common.HasDatabaseRole(ctx, target, write) {
		return ctx, nil
	}
	switch name {
	case "listCollections":
		// The handler checks nameOnly and authorizedCollections before
		// fetching any metadata and filters each namespace.
		if common.HasCatalogAccess(ctx, target, "") {
			return ctx, nil
		}
	case "dbStats", "dbstats", "profile", "dropDatabase":
		action := name
		switch name {
		case "dbstats":
			action = "dbStats"
		case "profile":
			action = "enableProfiler"
		}
		if common.HasCollectionAction(ctx, target, "", action) {
			return ctx, nil
		}
	case "collMod", "compact", "validate",
		"listIndexes", "collStats", "createIndexes", "dropIndexes", "create", "drop", "createSearchIndexes", "updateSearchIndex", "dropSearchIndex":
		action := name
		switch name {
		case "createIndexes":
			action = "createIndex"
		case "dropIndexes":
			action = "dropIndex"
		case "create":
			action = "createCollection"
		case "drop":
			action = "dropCollection"
		}
		if collection != "" && common.HasCollectionAction(ctx, target, collection, action) {
			return ctx, nil
		}
	}
	if !maintenance && !adminOnly {
		doc, err := opMsgDocument(msg)
		if err != nil {
			return nil, err
		}
		if hasScopedWrite(ctx, target, doc) || h.hasScopedRead(ctx, target, doc) {
			return ctx, nil
		}
	}
	return deny()
}
