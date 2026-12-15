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

package common

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestExplainQueryOption(t *testing.T) {
	t.Parallel()
	query := must.NotFail(types.NewDocument("_id", "matching"))
	for _, name := range []string{"count", "distinct"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := must.NotFail(types.NewDocument(name, "docs", "query", query))
			if name == "distinct" {
				cmd.Set("key", "_id")
			}
			request := must.NotFail(types.NewDocument("explain", cmd, "$db", "test"))
			params, err := GetExplainParams(request, slog.Default())
			require.NoError(t, err)
			require.Equal(t, "docs", params.Collection)
			require.Equal(t, query, params.Filter)
			require.False(t, cmd.Has("$db"))
			require.Equal(t, "test", must.NotFail(params.Command.Get("$db")))

			cmd.Set("query", "invalid")
			_, err = GetExplainParams(request, slog.Default())
			require.ErrorContains(t, err, "expected type 'object'")
		})
	}
}
