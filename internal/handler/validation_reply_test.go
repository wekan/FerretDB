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
	"go.mongodb.org/mongo-driver/bson"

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
