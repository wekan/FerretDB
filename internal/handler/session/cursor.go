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

package session

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// CursorSession identifies the session generation that opened a cursor.
// Reusing the same client session ID after termination creates a new generation.
type CursorSession struct {
	user UserID
	id   uuid.UUID
	ctx  context.Context
}

// Context returns a context canceled when this session ends, is killed, or expires.
func (s *CursorSession) Context() context.Context {
	if s == nil {
		return context.Background()
	}
	return s.ctx
}

// OpenCursorSession associates a cursor-creating command with its logical session.
func (r *Registry) OpenCursorSession(ctx context.Context, request *types.Document) (*CursorSession, error) {
	id, err := getSessionUUID(request)
	if err != nil || id == uuid.Nil {
		return nil, err
	}
	user := getUserID(ctx)
	r.rw.Lock()
	defer r.rw.Unlock()
	r.createOrUpdateSessions(ctx, user, []uuid.UUID{id})
	return &CursorSession{user: user, id: id, ctx: r.sessions[user][id].ctx}, nil
}

// TouchCursorSession validates and refreshes the session of a getMore command.
func (r *Registry) TouchCursorSession(ctx context.Context, request *types.Document, s *CursorSession) error {
	id, err := getSessionUUID(request)
	if err != nil {
		return err
	}
	switch {
	case s == nil && id == uuid.Nil:
		return nil
	case s == nil:
		return handlererrors.NewCommandErrorMsg(50736, "Cannot use a session to resume a cursor opened outside a session")
	case id == uuid.Nil:
		return handlererrors.NewCommandErrorMsg(50737, "Cannot resume a session cursor without an lsid")
	case s.id != id || s.user != getUserID(ctx):
		return handlererrors.NewCommandErrorMsg(50738, "Cannot resume a cursor in a different session")
	}

	r.rw.Lock()
	defer r.rw.Unlock()
	info := r.sessions[s.user][id]
	if info == nil || info.ctx != s.ctx || info.ended {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrCursorNotFound, "Cursor session has ended")
	}
	if info.activeWrites == 0 && time.Since(info.lastUsed) > r.timeout {
		r.deleteSessions(s.user, []uuid.UUID{id}, "expired")
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrCursorNotFound, "Cursor session has expired")
	}
	info.lastUsed = time.Now()
	return nil
}

// NoteActivity refreshes an existing session for other commands that carry its ID.
func (r *Registry) NoteActivity(ctx context.Context, request *types.Document) {
	id, err := getSessionUUID(request)
	if err != nil || id == uuid.Nil {
		return
	}
	user := getUserID(ctx)
	r.rw.Lock()
	defer r.rw.Unlock()
	if info := r.sessions[user][id]; info != nil && !info.ended && time.Since(info.lastUsed) <= r.timeout {
		info.lastUsed = time.Now()
	}
}
