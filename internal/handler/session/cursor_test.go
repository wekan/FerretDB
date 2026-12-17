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
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestCursorSessionExpiresAndCannotBeRevived(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(context.Background(), conninfo.New())
	registry := NewRegistry(30*time.Millisecond, testutil.Logger(t))
	t.Cleanup(registry.Stop)
	id := uuid.New()
	request := must.NotFail(types.NewDocument("lsid",
		must.NotFail(types.NewDocument("id", types.Binary{Subtype: types.BinaryUUID, B: id[:]}))))
	old, err := registry.OpenCursorSession(ctx, request)
	require.NoError(t, err)
	select {
	case <-old.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("session expiration did not release its cursor context")
	}
	replacement, err := registry.OpenCursorSession(ctx, request)
	require.NoError(t, err)
	require.NotEqual(t, old.Context(), replacement.Context())
	require.Error(t, registry.TouchCursorSession(ctx, request, old))
	require.NoError(t, registry.TouchCursorSession(ctx, request, replacement))
}

func TestWriteSessionLifetime(t *testing.T) {
	ctx := conninfo.Ctx(context.Background(), conninfo.New())
	r := NewRegistry(time.Hour, testutil.Logger(t))
	t.Cleanup(r.Stop)
	id := uuid.New()
	lsid := must.NotFail(types.NewDocument("id", types.Binary{Subtype: types.BinaryUUID, B: id[:]}))
	age := func() {
		r.rw.Lock()
		r.sessions[getUserID(ctx)][id].lastUsed = time.Now().Add(-2 * time.Hour)
		r.rw.Unlock()
		r.DeleteExpired()
	}
	first, releaseFirst, err := r.BeginWrite(ctx, lsid)
	require.NoError(t, err)
	age()
	require.NoError(t, first.Err())
	require.Len(t, r.LocalSessions(ctx), 1)
	second, releaseSecond, err := r.BeginWrite(ctx, lsid)
	require.NoError(t, err)
	require.Same(t, first, second)
	releaseFirst()
	age()
	require.NoError(t, second.Err())
	r.EndSessions(ctx, []uuid.UUID{id})
	require.ErrorIs(t, second.Err(), context.Canceled)
	replacement, done, err := r.BeginWrite(ctx, lsid)
	require.NoError(t, err)
	releaseSecond()
	age()
	require.NoError(t, replacement.Err())
	done()
	age()
	require.ErrorIs(t, replacement.Err(), context.Canceled)
}
