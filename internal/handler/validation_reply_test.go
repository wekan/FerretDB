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

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestValidationReplyBudget(t *testing.T) {
	// Measure with the driver's BSON encoder independently of the server.
	size := func(doc bson.D) int64 {
		t.Helper()
		data, err := bson.Marshal(doc)
		require.NoError(t, err)
		return int64(len(data))
	}
	id := bson.D{{"failingDocumentId", "ä"}}
	full := append(id, bson.E{Key: "details", Value: bson.D{{"reason", "missing"}}})
	base := size(bson.D{{"errInfo", id}}) - size(bson.D{})
	extra := size(full) - size(id)
	info := func() *types.Document {
		return must.NotFail(types.NewDocument("failingDocumentId", "ä", "details", must.NotFail(types.NewDocument("reason", "missing"))))
	}
	b := validationReplyBudget{remaining: 2*base + extra, details: extra}
	require.True(t, b.take(info()).Has("details"))
	require.Zero(t, b.details)
	require.Equal(t, base, b.remaining)
	require.Equal(t, []string{"failingDocumentId"}, b.take(info()).Keys())
	require.Zero(t, b.remaining)
	require.Nil(t, b.take(info()))

	b = validationReplyBudget{remaining: base + extra - 1, details: extra}
	require.False(t, b.take(info()).Has("details"))
	require.Equal(t, extra, b.details)
	b = validationReplyBudget{remaining: base - 1, details: extra}
	require.Nil(t, b.take(info()))
	require.Equal(t, base-1, b.remaining)
	require.Equal(t, validationReplyBudget{remaining: 1024, details: 256}, newValidationReplyBudget(4096))
}

func TestMixedWriteReplySize(t *testing.T) {
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	request := doc("update", "c")
	const id = "upsert-ä"
	const msg = "duplicate key"
	// Compute thresholds independently with the driver's BSON encoder.
	size := func(info bson.D, message string) int {
		first := bson.D{{"index", int32(0)}, {"code", int32(121)}, {"errmsg", "invalid"}}
		if info != nil {
			first = append(first, bson.E{Key: "errInfo", Value: info})
		}
		other := bson.D{{"index", int32(2)}, {"code", int32(11000)}, {"errmsg", message}}
		data, err := bson.Marshal(bson.D{
			{"n", int32(1)}, {"upserted", bson.A{bson.D{{"index", int32(1)}, {"_id", id}}}},
			{"writeErrors", bson.A{first, other}}, {"ok", float64(1)},
		})
		require.NoError(t, err)
		return len(data)
	}
	base := bson.D{{"failingDocumentId", int32(3)}}
	full := size(append(base, bson.E{Key: "details", Value: bson.D{{"reason", "missing"}}}), msg)
	for _, tc := range []struct {
		limit                  int
		details, info, message bool
	}{
		{full, true, true, true},
		{full - 1, false, true, true},
		{size(base, msg), false, true, true},
		{size(base, msg) - 1, false, false, true},
		{size(nil, msg) - 1, false, false, false},
		{1, false, false, false},
	} {
		h := newReplSetTestHandler("")
		h.MaxBsonObjectSizeBytes = tc.limit
		info := doc("failingDocumentId", int32(3), "details", doc("reason", "missing"))
		first := doc("index", int32(0), "code", int32(121), "errmsg", "invalid", "errInfo", info)
		other := doc("index", int32(2), "code", int32(11000), "errmsg", msg)
		upsert := doc("index", int32(1), "_id", id)
		reply := doc("n", int32(1), "upserted", arr(upsert), "writeErrors", arr(first, other), "ok", float64(1))
		_, err := h.operationReply(context.Background(), request, reply)
		if tc.limit == 1 {
			var ce *handlererrors.CommandError
			require.ErrorAs(t, err, &ce)
			require.Equal(t, handlererrors.ErrBSONObjectTooLarge, ce.Code())
			continue
		}
		require.NoError(t, err)
		require.Equal(t, tc.details, info.Has("details"))
		require.Equal(t, tc.info, first.Has("errInfo"))
		require.Equal(t, tc.message, must.NotFail(other.Get("errmsg")) != "")
		require.Equal(t, id, must.NotFail(upsert.Get("_id")))
		require.Equal(t, int32(2), must.NotFail(other.Get("index")))
		require.Equal(t, int32(11000), must.NotFail(other.Get("code")))
	}
}
