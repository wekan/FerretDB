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

package postgresql

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestPostgreSQLIndexRangeSeek(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_POSTGRESQL_URL")
	if base == "" {
		t.Skip("TEST_POSTGRESQL_URL is required")
	}
	ctx := testutil.Ctx(t)
	uri := testutil.TestPostgreSQLURI(t, ctx, base)
	conn, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })

	_, err = conn.Exec(ctx, "CREATE TEMP TABLE documents (_jsonb jsonb NOT NULL)")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE INDEX range_value_idx ON documents ((_jsonb->'value'))")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "INSERT INTO documents SELECT jsonb_build_object('value', n) FROM generate_series(1, 2000) n")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "INSERT INTO documents VALUES ($1), ($2), ($3)",
		`{"value":[1,500,700]}`, `{"value":"decimal"}`, `{"value":[]}`)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "ANALYZE documents")
	require.NoError(t, err)

	bounds := must.NotFail(indexbounds.New([]backends.IndexKeyPair{{Field: "value"}},
		must.NotFail(types.NewDocument("value", int64(500))), must.NotFail(types.NewDocument("value", int64(501))), false))
	var p metadata.Placeholder
	condition, args := indexRangePredicate(&p, bounds)
	query := fmt.Sprintf("SELECT count(*) FROM documents WHERE %s", condition)
	rows, err := conn.Query(ctx, "EXPLAIN (COSTS OFF) "+query, args...)
	require.NoError(t, err)
	lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	plan := strings.Join(lines, "\n")
	require.Contains(t, plan, "range_value_idx")
	require.Contains(t, plan, "Index Cond")

	var count int64
	require.NoError(t, conn.QueryRow(ctx, query, args...).Scan(&count))
	require.EqualValues(t, 4, count) // two numeric endpoints, one array, one text encoding
}
