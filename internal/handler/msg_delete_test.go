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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestDeleteTimeSeriesMeasurements(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	dbName := testutil.DatabaseName(t)
	const name = "measurements"
	h, c := timeSeriesCommandTestCollection(t, ctx, dbName, name, backends.TimeSeriesOptions{
		TimeField: "t", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1,
	})
	date := time.UnixMilli(0).UTC()
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(7), "t", date, "value", "keep")),
		must.NotFail(types.NewDocument("_id", int32(7), "t", date, "value", "findAndModify")),
		must.NotFail(types.NewDocument("_id", int32(7), "t", date, "value", "remove")),
		must.NotFail(types.NewDocument("_id", int32(7), "t", date, "value", "remove")),
	}})
	require.NoError(t, err)

	deleteMeasurements := func(limit int32, filter *types.Document) int32 {
		t.Helper()
		spec := must.NotFail(types.NewDocument("q", filter, "limit", limit))
		command := must.NotFail(types.NewDocument("delete", name, "deletes", must.NotFail(types.NewArray(spec)), "$db", dbName))
		response, err := h.MsgDelete(ctx, must.NotFail(documentOpMsg(command)))
		require.NoError(t, err)
		doc := must.NotFail(opMsgDocument(response))
		require.NotContains(t, doc.Keys(), "writeErrors")
		return must.NotFail(doc.Get("n")).(int32)
	}

	findFilter := must.NotFail(types.NewDocument("_id", int32(7), "value", "findAndModify"))
	findAndRemove := must.NotFail(types.NewDocument("findAndModify", name, "query", findFilter, "remove", true, "$db", dbName))
	response, err := h.MsgFindAndModify(ctx, must.NotFail(documentOpMsg(findAndRemove)))
	require.NoError(t, err)
	removed := must.NotFail(must.NotFail(opMsgDocument(response)).Get("value")).(*types.Document)
	require.Equal(t, "findAndModify", must.NotFail(removed.Get("value")))
	require.Zero(t, deleteMeasurements(0, findFilter))

	matching := must.NotFail(types.NewDocument("_id", int32(7), "value", "remove"))
	require.EqualValues(t, 1, deleteMeasurements(1, matching))
	require.EqualValues(t, 1, deleteMeasurements(0, matching))
	require.Zero(t, deleteMeasurements(0, matching))

	remaining := must.NotFail(types.NewDocument("_id", int32(7), "value", "keep"))
	require.EqualValues(t, 1, deleteMeasurements(1, remaining))
}

// timeSeriesCommandTestCollection seeds the SQLite catalog before client-facing creation is available.
func timeSeriesCommandTestCollection(
	t *testing.T, ctx context.Context, dbName, name string, opts backends.TimeSeriesOptions,
) (*Handler, backends.Collection) {
	t.Helper()
	uri := testutil.TestSQLiteURI(t, "")
	logger := testutil.Logger(t)
	provider, err := state.NewProvider("")
	require.NoError(t, err)

	func() {
		r, err := metadata.NewRegistry(uri, 10, logger, provider)
		require.NoError(t, err)
		defer r.Close()
		created, err := r.CollectionCreate(ctx, &metadata.CollectionCreateParams{
			DBName: dbName, Name: name,
			TimeSeries: opts,
		})
		require.NoError(t, err)
		require.True(t, created)
	}()

	b, err := sqlite.NewBackend(&sqlite.NewBackendParams{URI: uri, L: logger, P: provider, BatchSize: 10})
	require.NoError(t, err)
	t.Cleanup(b.Close)
	h := &Handler{NewOpts: &NewOpts{L: logger}, b: b}
	db, err := b.Database(dbName)
	require.NoError(t, err)
	c, err := db.Collection(name)
	require.NoError(t, err)
	return h, c
}
