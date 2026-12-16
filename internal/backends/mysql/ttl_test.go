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

package mysql

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestMySQLRechecksTTLDocuments(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("TEST_MYSQL_URL is required")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, base)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := metadata.NewRegistry(uri, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DirectoryName(t)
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

	reader, err := metadata.NewRegistry(uri, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(reader.Close)
	remote := newCollection(reader, dbName, "events")
	readExpiration := func() int32 {
		t.Helper()
		indexes, err := remote.ListIndexes(ctx, &backends.ListIndexesParams{})
		require.NoError(t, err)
		require.Len(t, indexes.Indexes, 2)
		require.NotNil(t, indexes.Indexes[1].ExpireAfterSeconds)
		return *indexes.Indexes[1].ExpireAfterSeconds
	}
	require.EqualValues(t, 0, readExpiration())
	old, err := backends.SetIndexExpiration(ctx, c, backends.IndexExpiration{Name: index.Name, Seconds: 3600})
	require.NoError(t, err)
	require.NotNil(t, old)
	require.EqualValues(t, 0, *old)
	require.EqualValues(t, 3600, readExpiration())
	old, err = backends.SetIndexExpiration(ctx, c, backends.IndexExpiration{Key: index.Key, Seconds: 0})
	require.NoError(t, err)
	require.NotNil(t, old)
	require.EqualValues(t, 3600, *old)

	// Older tables use the JSON expression instead of the current generated column name.
	catalog, err := r.CollectionGet(ctx, dbName, "events")
	require.NoError(t, err)
	pool, err := r.DatabaseGetExisting(ctx, dbName)
	require.NoError(t, err)
	q := fmt.Sprintf("ALTER TABLE %s.%s RENAME COLUMN %s TO %s", metadata.QuoteIdent(dbName),
		metadata.QuoteIdent(catalog.TableName), metadata.QuoteIdent(metadata.SafeColumnName("_id")),
		metadata.QuoteIdent(metadata.IDIndexColumn))
	_, err = pool.ExecContext(ctx, q)
	require.NoError(t, err)
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", "legacy", "expires", past, "policy", "short")),
	}})
	require.NoError(t, err)
	params.IDs = []any{"LEGACY", "future"}
	res, err = c.DeleteAll(ctx, params)
	require.NoError(t, err)
	require.Zero(t, res.Deleted)

	params.IDs = []any{"legacy", "future"}
	res, err = c.DeleteAll(ctx, params)
	require.NoError(t, err)
	require.EqualValues(t, 1, res.Deleted)
	require.Equal(t, []any{"legacy"}, res.DeletedIDs)

}
