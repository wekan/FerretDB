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

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestCurrentOperationsIsolation(t *testing.T) {
	ctx := conninfo.Ctx(context.Background(), conninfo.New())
	conninfo.Get(ctx).SetAuth("reader", "password", nil, "one")
	h := &Handler{commands: map[string]*command{"find": {}}}
	finish := h.BeginOperation(ctx, must.NotFail(types.NewDocument(
		"find", "items", "$db", "one", "filter", must.NotFail(types.NewDocument("secret", "value")),
	)))

	require.Empty(t, h.currentOperations("reader", "two"))
	require.Empty(t, h.currentOperations("someoneElse", "one"))
	own := h.currentOperations("reader", "one")
	require.Len(t, own, 1)
	require.Equal(t, "one.items", must.NotFail(own[0].Get("ns")))
	command := must.NotFail(own[0].Get("command")).(*types.Document)
	require.Equal(t, []string{"find", "$db"}, command.Keys())

	finish()
	require.Empty(t, h.currentOperations("reader", "one"))
}
