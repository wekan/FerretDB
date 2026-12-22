// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package mysql

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/testbackend"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestMySQLProfileAppendOrder(t *testing.T) {
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("requires a live MySQL server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, base)
	r, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(r.Close)
	db := testutil.DirectoryName(t)
	_, err = r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: db, Name: backends.ProfileCollectionName, CappedSize: 1 << 20})
	require.NoError(t, err)
	testbackend.ProfileAppendOrder(t, ctx, &collection{r: r, dbName: db, name: backends.ProfileCollectionName})
	name := backends.ProfileCollectionName
	testbackend.ProfileRecreation(t, ctx, &collection{r: r, dbName: db, name: name}, func() string {
		m, err := r.CollectionGet(ctx, db, name)
		require.NoError(t, err)
		return m.UUID
	}, func() {
		ok, err := r.CollectionDrop(ctx, db, name)
		require.NoError(t, err)
		require.True(t, ok)
	}, func() {
		ok, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: db, Name: name, CappedSize: 1 << 20})
		require.NoError(t, err)
		require.True(t, ok)
	})

	other, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(other.Close)
	testbackend.ProfileRefresh(t, ctx, newDatabase(r, db), newDatabase(other, db))
}
