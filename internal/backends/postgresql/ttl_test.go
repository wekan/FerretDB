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

package postgresql

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestPostgreSQLRechecksTTLDocuments(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_POSTGRESQL_URL")
	if base == "" {
		t.Skip("TEST_POSTGRESQL_URL is required")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, base)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DatabaseName(t)
	_, err = r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: dbName, Name: "events"})
	require.NoError(t, err)
	c := newCollection(r, dbName, "events")

	seconds := int32(0)
	index := backends.IndexInfo{Name: "expires", Key: []backends.IndexKeyPair{{Field: "expires"}}, ExpireAfterSeconds: &seconds}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)
	past := time.Now().Add(-time.Hour)
	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", "future", "expires", past, "policy", "short")),
		must.NotFail(types.NewDocument("_id", "long", "expires", past, "policy", "short")),
		must.NotFail(types.NewDocument("_id", "expired", "expires", past, "policy", "short")),
	}
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "future", "expires", time.Now().Add(time.Hour), "policy", "short")),
		must.NotFail(types.NewDocument("_id", "long", "expires", past, "policy", "long")),
	}})
	require.NoError(t, err)

	cutoff := time.Now()
	params := &backends.DeleteAllParams{
		IDs: []any{"long", "expired", "future"}, TTLIndex: &index,
		TTLMatch: func(doc *types.Document) (bool, error) {
			return must.NotFail(doc.Get("policy")) == "short" &&
				!must.NotFail(doc.Get("expires")).(time.Time).After(cutoff), nil
		},
	}
	stale := index
	differentSeconds := int32(60)
	stale.ExpireAfterSeconds = &differentSeconds
	params.TTLIndex = &stale
	res, err := c.DeleteAll(ctx, params)
	require.NoError(t, err)
	require.Zero(t, res.Deleted)
	require.Empty(t, res.DeletedIDs)

	params.TTLIndex = &index
	res, err = c.DeleteAll(ctx, params)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.Deleted)
	require.Equal(t, []any{"expired"}, res.DeletedIDs)

	reader, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(reader.Close)
	remote := newCollection(reader, dbName, "events")
	indexes, err := remote.ListIndexes(ctx, &backends.ListIndexesParams{})
	require.NoError(t, err)
	require.Len(t, indexes.Indexes, 2)
	require.NotNil(t, indexes.Indexes[1].ExpireAfterSeconds)
	require.EqualValues(t, 0, *indexes.Indexes[1].ExpireAfterSeconds)

	old, err := backends.SetIndexExpiration(ctx, c, backends.IndexExpiration{Name: index.Name, Seconds: 3600})
	require.NoError(t, err)
	require.EqualValues(t, 0, *old)
	indexes, err = remote.ListIndexes(ctx, &backends.ListIndexesParams{})
	require.NoError(t, err)
	require.Len(t, indexes.Indexes, 2)
	require.NotNil(t, indexes.Indexes[1].ExpireAfterSeconds)
	require.EqualValues(t, 3600, *indexes.Indexes[1].ExpireAfterSeconds)

}
