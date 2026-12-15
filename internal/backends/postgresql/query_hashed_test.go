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
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestPostgreSQLHashedSearchPlan(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_POSTGRESQL_URL")
	if baseURI == "" {
		t.Skip("requires a PostgreSQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, baseURI)
	sql, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer sql.Close(ctx)

	r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(r.Close)

	const schema, name = "hash_schema", "items"
	c := newCollection(r, schema, name)
	docs := []*types.Document{
		must.NotFail(types.NewDocument("_id", int32(1), "tenant", "org", "value", 7.1)),
		must.NotFail(types.NewDocument("_id", int32(2), "tenant", "org", "value", 7.9)),
	}
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
		Name: "tenant_hash", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "value", Hashed: true}},
	}}})
	require.NoError(t, err)
	meta, err := r.CollectionGet(ctx, schema, name)
	require.NoError(t, err)
	require.Len(t, meta.Indexes, 2)

	var p metadata.Placeholder
	filter := must.NotFail(types.NewDocument("tenant", "org", "value", 7.9))
	condition, args, fields := hashedWhere(&p, schema, meta.Indexes, filter)
	require.Equal(t, []string{"tenant", "value"}, fields)
	require.Equal(t, []any{`"org"`, int64(9174449368162552349)}, args)
	require.Equal(t, "$3", p.Next())

	// The sample is deliberately small. Disable sequential scans so EXPLAIN
	// proves the planner can match both parts of the stored expression index.
	_, err = sql.Exec(ctx, "SET enable_seqscan = off")
	require.NoError(t, err)
	rows, err := sql.Query(ctx, fmt.Sprintf("EXPLAIN SELECT %s FROM %s WHERE %s",
		metadata.DefaultColumn, pgx.Identifier{schema, meta.TableName}.Sanitize(), condition), args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, rows.Err())
	planText := strings.Join(plan, "\n")
	require.Contains(t, planText, meta.Indexes[1].PgIndex)
	require.Contains(t, planText, "Index Cond:")
	require.Contains(t, planText, "tenant")
	require.Contains(t, planText, "_ferretdb_hashed_key")
}
