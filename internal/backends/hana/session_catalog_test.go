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

package hana

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestSessionCatalogPersistence(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := testutil.TestHanaURI(t)
	logger := testutil.Logger(t)
	open := func() backends.Backend {
		b, err := NewBackend(&NewBackendParams{URI: uri, L: logger})
		require.NoError(t, err)
		return b
	}

	now := time.Now().UTC()
	cutoff := now.Add(-30 * time.Minute)
	identity := uuid.New()
	user := sha256.Sum256(identity[:])
	otherIdentity := uuid.New()
	otherUser := sha256.Sum256(otherIdentity[:])
	live := backends.SessionRecord{ID: uuid.New(), User: user, LastUse: now}
	other := backends.SessionRecord{ID: uuid.New(), User: otherUser, LastUse: now}
	expired := backends.SessionRecord{ID: uuid.New(), User: user, LastUse: cutoff.Add(-time.Second)}
	func() {
		b := open()
		defer b.Close()
		catalog := b.(backends.SessionCatalogBackend).SessionCatalog()
		require.NoError(t, catalog.RefreshSessions(ctx, []backends.SessionRecord{live, other, expired}, cutoff))
	}()

	b := open()
	t.Cleanup(b.Close)
	catalog := b.(backends.SessionCatalogBackend).SessionCatalog()
	t.Cleanup(func() {
		other.Ended = true
		other.LastUse = time.Now().UTC()
		live.Ended = true
		live.LastUse = other.LastUse
		require.NoError(t, catalog.RefreshSessions(ctx, []backends.SessionRecord{live, other}, cutoff))
	})
	records, err := catalog.ListSessions(ctx, [][32]byte{user}, cutoff)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, live.ID, records[0].ID)
	require.True(t, live.LastUse.Equal(records[0].LastUse))

	ended := live
	ended.Ended = true
	ended.LastUse = now.Add(time.Second)
	require.NoError(t, catalog.RefreshSessions(ctx, []backends.SessionRecord{ended, live}, cutoff))
	records, err = catalog.ListSessions(ctx, [][32]byte{user, otherUser}, cutoff)
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, other.ID, records[0].ID)
}
