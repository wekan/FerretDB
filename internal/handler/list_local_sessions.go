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
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/handler/session"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/logging"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func (h *Handler) sessionListUsers(ctx context.Context, stage string, value any) ([][32]byte, error) {
	spec, ok := value.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, fmt.Sprintf(
			"%s options must be specified in an object, but found: %s", stage, handlerparams.AliasFromType(value)))
	}
	for _, key := range spec.Keys() {
		if key != "allUsers" && key != "users" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(40415),
				fmt.Sprintf("BSON field '%s.%s' is an unknown field.", stage, key))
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
			stage+" may not specify {allUsers:true} and {users:[...]} at the same time")
	}

	owner, err := h.diagnosticIdentity(ctx)
	username, authDB := owner.Username, owner.AuthDB
	if err != nil {
		return nil, err
	}
	if username != "" && authDB == "" {
		authDB = "admin"
	}
	monitor := common.HasClusterAction(ctx, "listSessions")
	if allUsers && !monitor && (username != "" || stage == "$listLocalSessions") {
		return nil, sessionListUnauthorized(stage)
	}
	selected := make([][32]byte, 0, users.Len())
	for i := range users.Len() {
		user, ok := must.NotFail(users.Get(i)).(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, stage+" users must be objects")
		}
		name, err := common.GetRequiredParam[string](user, "user")
		if err != nil {
			return nil, err
		}
		db, err := common.GetRequiredParam[string](user, "db")
		if err != nil {
			return nil, err
		}
		if !monitor && (username != "" || stage == "$listLocalSessions") && (name != username || db != authDB) {
			return nil, sessionListUnauthorized(stage)
		}
		selected = append(selected, session.GetUIDFromUsername(db, name))
	}
	if len(selected) == 0 && !allUsers && (username != "" || stage == "$listLocalSessions") {
		selected = append(selected, session.GetUIDFromUsername(authDB, username))
	}
	return selected, nil
}

func (h *Handler) listLocalSessionDocuments(ctx context.Context, value any) ([]*types.Document, error) {
	users, err := h.sessionListUsers(ctx, "$listLocalSessions", value)
	if err != nil {
		return nil, err
	}

	sessions := h.sessions.SelectedSessions(users)
	documents := make([]*types.Document, 0, len(sessions))
	for _, session := range sessions {
		documents = append(documents, sessionDocument(session.ID, session.User, session.LastUse))
	}
	return documents, nil
}

func sessionListUnauthorized(stage string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized,
		stage+" can only list sessions belonging to the current user")
}

func (h *Handler) listSessionDocuments(ctx context.Context, value any) ([]*types.Document, error) {
	users, err := h.sessionListUsers(ctx, "$listSessions", value)
	if err != nil {
		return nil, err
	}
	catalog := h.sessionCatalog()
	if catalog == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "Persistent session storage is unavailable on this backend")
	}
	cutoff := time.Now().Add(-time.Duration(logicalSessionTimeoutMinutes) * time.Minute)
	records, err := catalog.ListSessions(ctx, users, cutoff)
	if err != nil {
		return nil, err
	}
	documents := make([]*types.Document, 0, len(records))
	for _, record := range records {
		documents = append(documents, sessionDocument(record.ID, record.User, record.LastUse))
	}
	return documents, nil
}

func sessionDocument(id [16]byte, user [32]byte, lastUse time.Time) *types.Document {
	return must.NotFail(types.NewDocument("_id", sessionKeyDocument(id, user), "lastUse", lastUse.UTC()))
}

func sessionKeyDocument(id [16]byte, user [32]byte) *types.Document {
	return must.NotFail(types.NewDocument(
		"id", types.Binary{Subtype: types.BinaryUUID, B: id[:]},
		"uid", types.Binary{Subtype: types.BinaryGeneric, B: user[:]},
	))
}

func (h *Handler) sessionCatalog() backends.SessionCatalog {
	if b, ok := h.NewOpts.Backend.(backends.SessionCatalogBackend); ok {
		return b.SessionCatalog()
	}
	return nil
}

func (h *Handler) runSessionCatalogRefresh(catalog backends.SessionCatalog) {
	interval := h.SessionRefreshInterval
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-h.sessionRefreshStop:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			cutoff := time.Now().Add(-time.Duration(logicalSessionTimeoutMinutes) * time.Minute)
			err := catalog.RefreshSessions(ctx, h.sessions.CatalogSnapshot(), cutoff)
			cancel()
			if err != nil {
				h.L.Warn("Failed to refresh the session catalog", logging.Error(err))
			}
		}
	}
}

// diagnosticCursor retains the selection for authorization on every batch.
type diagnosticCursor struct {
	allUsers bool
	stage    string
	spec     any
}

// checkDiagnosticCursor verifies the original selection against the
// current grants. Ordinary namespaces still require a database read grant.
func (h *Handler) checkDiagnosticCursor(ctx context.Context, id int64, db, collection string) (bool, error) {
	c := h.cursors.Get(id)
	if c == nil || c.Owner != cursorOwner(ctx) || c.DB != db || c.Collection != collection {
		return false, nil
	}
	listing, ok := c.Data.(*diagnosticCursor)
	if !ok || listing == nil {
		return false, nil
	}
	if listing.stage == "$currentOp" {
		if listing.allUsers && !common.HasClusterAction(ctx, "inprog") {
			return false, handlererrors.NewCommandErrorMsg(handlererrors.ErrUnauthorized, "Reading this cursor requires inprog")
		}
		return true, nil
	}
	_, err := h.sessionListUsers(ctx, listing.stage, listing.spec)
	return true, err
}

// diagnosticPipeline permits a synthetic diagnostic source without granting
// reads of config.system.sessions or other collections through subpipelines.
func diagnosticPipeline(doc *types.Document) bool {
	if doc.Command() != "aggregate" {
		return false
	}
	db, _ := doc.Get("$db")
	collection, collectionless, err := common.AggregateCollection(doc)
	if err != nil {
		return false
	}
	raw, _ := doc.Get("pipeline")
	pipeline, _ := raw.(*types.Array)
	if pipeline.Len() == 0 {
		return false
	}
	first, _ := pipeline.Get(0)
	source, ok := first.(*types.Document)
	if !ok || source.Len() != 1 {
		return false
	}
	switch source.Command() {
	case "$listLocalSessions", "$currentOp":
		if !collectionless || db != "admin" {
			return false
		}
	case "$listSessions":
		if db != "config" || collection != "system.sessions" {
			return false
		}
	default:
		return false
	}
	return diagnosticTransforms(pipeline, 1, true)
}

// Each facet branch inherits only the already authorized input documents.
// Reject nested facets and require an explicit allowlist at every stage.
func diagnosticTransforms(pipeline *types.Array, start int, allowFacet bool) bool {
	for i := start; i < pipeline.Len(); i++ {
		item, _ := pipeline.Get(i)
		stage, ok := item.(*types.Document)
		if !ok || stage.Len() != 1 {
			return false
		}
		switch stage.Command() {
		case "$match", "$project", "$sort", "$skip", "$limit", "$group", "$count",
			"$unset", "$set", "$addFields", "$unwind", "$sortByCount", "$replaceWith",
			"$replaceRoot", "$sample", "$redact", "$setWindowFields":
		case "$facet":
			raw, _ := stage.Get("$facet")
			branches, ok := raw.(*types.Document)
			if !allowFacet || !ok {
				return false
			}
			for _, key := range branches.Keys() {
				value, _ := branches.Get(key)
				branch, ok := value.(*types.Array)
				if !ok || !diagnosticTransforms(branch, 0, false) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
