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
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestTimeSeriesUpdateCommand(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	dbName := testutil.DatabaseName(t)
	const name = "measurements"
	h, c := timeSeriesCommandTestCollection(t, ctx, dbName, name, backends.TimeSeriesOptions{
		TimeField: "t", MetaField: "sensor", HasMetaField: true, Granularity: "seconds",
		BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1,
	})

	doc := func(args ...any) *types.Document {
		t.Helper()
		return must.NotFail(types.NewDocument(args...))
	}
	array := func(args ...any) *types.Array {
		t.Helper()
		return must.NotFail(types.NewArray(args...))
	}
	date := time.UnixMilli(0).UTC()
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{
		doc("_id", int32(7), "t", date, "sensor", doc("site", "a"), "value", int32(1)),
		doc("_id", int32(7), "t", date, "sensor", doc("site", "a"), "value", int32(2)),
	}})
	require.NoError(t, err)

	update := func(ordered bool, ops ...any) *types.Document {
		t.Helper()
		command := doc("update", name, "updates", array(ops...), "ordered", ordered, "$db", dbName)
		response, err := h.MsgUpdate(ctx, must.NotFail(documentOpMsg(command)))
		require.NoError(t, err)
		return must.NotFail(opMsgDocument(response))
	}

	filter := doc("$and", array(doc("sensor.site", "a")))
	changeMeta := doc("$set", doc("sensor.site", "b"))
	ops := []any{
		doc("q", filter, "u", changeMeta, "multi", false),
		doc("q", doc("value", int32(1)), "u", changeMeta, "multi", true),
		doc("q", filter, "u", doc("$rename", doc("sensor.site", "value")), "multi", true),
		doc("q", doc("$expr", true), "u", changeMeta, "multi", true),
		doc("q", filter, "u", changeMeta, "multi", true, "upsert", true),
		doc("q", filter, "u", array(changeMeta), "multi", true),
		doc("q", filter, "u", doc("sensor", "b"), "multi", true),
		doc("q", filter, "u", changeMeta, "multi", true),
	}

	ordered := update(true, ops...)
	require.EqualValues(t, 0, must.NotFail(ordered.Get("n")))
	require.Equal(t, 1, must.NotFail(ordered.Get("writeErrors")).(*types.Array).Len())

	unordered := update(false, ops...)
	require.EqualValues(t, 2, must.NotFail(unordered.Get("n")))
	require.EqualValues(t, 2, must.NotFail(unordered.Get("nModified")))
	failures := must.NotFail(unordered.Get("writeErrors")).(*types.Array)
	require.Equal(t, len(ops)-1, failures.Len())
	for i := 0; i < failures.Len(); i++ {
		failure := must.NotFail(failures.Get(i)).(*types.Document)
		require.EqualValues(t, i, must.NotFail(failure.Get("index")))
		require.EqualValues(t, handlererrors.ErrInvalidOptions, must.NotFail(failure.Get("code")))
	}

	confirm := update(true, doc("q", doc("sensor.site", "b"), "u", changeMeta, "multi", true))
	require.EqualValues(t, 2, must.NotFail(confirm.Get("n")))
	require.EqualValues(t, 0, must.NotFail(confirm.Get("nModified")))

	findAndModify := doc("findAndModify", name, "query", doc(), "update", changeMeta, "$db", dbName)
	_, err = h.MsgFindAndModify(ctx, must.NotFail(documentOpMsg(findAndModify)))
	var commandError *handlererrors.CommandError
	require.ErrorAs(t, err, &commandError)
	require.Equal(t, handlererrors.ErrInvalidOptions, commandError.Code())
}
