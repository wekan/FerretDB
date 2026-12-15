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

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestMySQLHashedIndexKeys(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, base)
	r, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName, name := testutil.DirectoryName(t), "hashed_items"
	c := newCollection(r, dbName, name)
	doc := func(id, key any) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "value", key))
	}
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("backfill", int32(7))}})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
		Name: "value_hash", Key: []backends.IndexKeyPair{{Field: "value", Hashed: true}},
	}}})
	require.NoError(t, err)
	meta, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	hashed := meta.HashedIndexes()
	require.Len(t, hashed, 1)
	db, err := r.DatabaseGetExisting(ctx, dbName)
	require.NoError(t, err)
	q := fmt.Sprintf("SELECT %s FROM %s.%s WHERE %s",
		metadata.QuoteIdent(hashed[0].HashedColumn()), metadata.QuoteIdent(dbName), metadata.QuoteIdent(meta.TableName), idEquals())
	verify := func(id, literal string, value any) {
		t.Helper()
		var hash int64
		require.NoError(t, db.QueryRowContext(ctx, q, literal, literal).Scan(&hash), id)
		require.Equal(t, must.NotFail(bson.HashedIndexKey(value)), hash)
	}
	verify("backfill", `"backfill"`, int32(7))
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("new", int64(9))}})
	require.NoError(t, err)
	verify("insert", `"new"`, int64(9))
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc("new", 3.5)}})
	require.NoError(t, err)
	verify("update", `"new"`, 3.5)
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc("new", types.MakeArray(0))}})
	var commandErr *handlererrors.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrHashedIndexArray, commandErr.Code())
	verify("rolled-back update", `"new"`, 3.5)
}
