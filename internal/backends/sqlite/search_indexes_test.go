// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/testbackend"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestSQLiteSearchIndexPublication(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := "file:" + t.TempDir() + "/"
	open := func() *metadata.Registry {
		r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), must.NotFail(state.NewProvider("")))
		require.NoError(t, err)
		t.Cleanup(r.Close)
		return r
	}
	r := open()
	db := testutil.DirectoryName(t)
	for _, name := range []string{"items", backends.SearchIndexCatalogName} {
		_, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: db, Name: name})
		require.NoError(t, err)
	}
	owner := must.NotFail(r.CollectionGet(ctx, db, "items")).Settings.UUID
	catalog := func(r *metadata.Registry) backends.Collection {
		return must.NotFail(backends.SearchIndexCatalog(newDatabase(r, db)))
	}
	testbackend.SearchIndexPublication(t, ctx, owner, catalog(r), catalog(open()))
}
