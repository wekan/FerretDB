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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestListTimeSeriesCollections(t *testing.T) {
	t.Parallel()
	d := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }

	for _, tc := range []struct {
		name string
		opts backends.TimeSeriesOptions
		want *types.Document
	}{
		{
			name: "Default",
			opts: backends.TimeSeriesOptions{
				TimeField: "t", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1,
			},
			want: d("timeseries", d("timeField", "t", "granularity", "seconds", "bucketMaxSpanSeconds", int32(3600))),
		},
		{
			name: "CustomWithRetention",
			opts: backends.TimeSeriesOptions{
				TimeField: "t", HasMetaField: true, BucketMaxSpanSeconds: 300, BucketRoundingSeconds: 300,
				ExpireAfterSeconds: 0,
			},
			want: d("expireAfterSeconds", int64(0), "timeseries",
				d("timeField", "t", "metaField", "", "bucketRoundingSeconds", int32(300), "bucketMaxSpanSeconds", int32(300))),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Ctx(t)
			dbName := testutil.DatabaseName(t)
			const target = "measurements"
			h, _ := timeSeriesCommandTestCollection(t, ctx, dbName, target, tc.opts)

			db, err := h.b.Database(dbName)
			require.NoError(t, err)
			require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: "ordinary"}))

			list := func(nameOnly bool, filter *types.Document) *types.Array {
				t.Helper()
				command := d("listCollections", int32(1), "nameOnly", nameOnly, "filter", filter, "$db", dbName)
				response, err := h.MsgListCollections(ctx, must.NotFail(documentOpMsg(command)))
				require.NoError(t, err)
				doc := must.NotFail(opMsgDocument(response))
				cursor := must.NotFail(doc.Get("cursor")).(*types.Document)
				return must.NotFail(cursor.Get("firstBatch")).(*types.Array)
			}

			full := list(false, d("type", "timeseries", "name", target))
			require.Equal(t, 1, full.Len())
			want := d("name", target, "type", "timeseries", "options", tc.want, "info", d("readOnly", false))
			require.True(t, types.Identical(want, must.NotFail(full.Get(0))))

			names := list(true, d("type", "timeseries"))
			require.Equal(t, 1, names.Len())
			require.True(t, types.Identical(d("name", target, "type", "timeseries"), must.NotFail(names.Get(0))))
			require.Zero(t, list(true, d("options.timeseries.timeField", "t")).Len())
			require.Equal(t, 2, list(false, d("options.timeseries.timeField", "t")).Len())

			ordinary := list(false, d("name", "ordinary"))
			require.Equal(t, 1, ordinary.Len())
			entry := must.NotFail(ordinary.Get(0)).(*types.Document)
			require.True(t, entry.Has("idIndex"))
			require.True(t, must.NotFail(entry.Get("info")).(*types.Document).Has("uuid"))
		})
	}
}
