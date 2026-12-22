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
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestSQLiteProfileAppendOrder(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := "file:" + t.TempDir() + "/"
	r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), must.NotFail(state.NewProvider("")))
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
		return m.Settings.UUID
	}, func() {
		ok, err := r.CollectionDrop(ctx, db, name)
		require.NoError(t, err)
		require.True(t, ok)
	}, func() {
		ok, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: db, Name: name, CappedSize: 1 << 20})
		require.NoError(t, err)
		require.True(t, ok)
	})

	other, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(other.Close)
	testbackend.ProfileRefresh(t, ctx, newDatabase(r, db), newDatabase(other, db))
}

func TestSQLiteProfileDecodeFields(t *testing.T) {
	fields := []string{"_id", "tenant"}
	params := &backends.QueryParams{DecodeFields: fields}
	require.Equal(t, fields, planDecodeFields(params))
	stats := &backends.QueryPlanStats{}
	params.PlanStats = stats
	require.Equal(t, fields, planDecodeFields(params))
	stats.SingleIndex = &backends.IndexInfo{Key: []backends.IndexKeyPair{
		{Field: "tenant"}, {Field: "items.name"}, {Field: "items.rank"}, {Field: "tags"},
	}}
	want := []string{"_id", "items", "tags", "tenant"}
	require.Equal(t, want, planDecodeFields(params))
	require.Equal(t, want, stats.DecodedFields)
	require.Equal(t, []string{"_id", "tenant"}, params.DecodeFields)
	params.DistinctField = "tenant"
	require.Equal(t, fields, planDecodeFields(params))
	require.Equal(t, fields, stats.DecodedFields)
	params.DistinctField = ""
	params.OnlyRecordIDs = true
	require.Equal(t, fields, planDecodeFields(params))
	params.OnlyRecordIDs = false
	stats.SingleIndex.PartialFilterExpression = must.NotFail(types.NewDocument("active", true))
	require.Nil(t, planDecodeFields(params))
	require.Nil(t, stats.DecodedFields)
	stats.SingleIndex.PartialFilterExpression = nil
	params.DecodeFields = nil
	require.Nil(t, planDecodeFields(params))
}
