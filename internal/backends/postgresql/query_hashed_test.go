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

	// The sample is deliberately small. Disable sequential scans so EXPLAIN
	// proves the planner can match both parts of the stored expression index.
	_, err = sql.Exec(ctx, "SET enable_seqscan = off")
	require.NoError(t, err)

	for _, tc := range []struct {
		name   string
		prefix any
		args   []any
	}{
		{"String", "org", []any{`"org"`, int64(9174449368162552349)}},
		{"Numeric", int64(9223372036854774784), []any{"9223372036854774784", "9223372036854775000", int64(9174449368162552349)}},
		{"Binary", types.Binary{Subtype: 0x80, B: []byte{1, 2, 3}}, []any{`"AQID"`, int64(9174449368162552349)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p metadata.Placeholder
			filter := must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("tenant", tc.prefix)), must.NotFail(types.NewDocument("value", 7.9)),
			))))
			condition, args, fields := hashedWhere(&p, schema, meta.Indexes, filter, false)
			require.Equal(t, []string{"tenant", "value"}, fields)
			require.Equal(t, tc.args, args)
			require.Equal(t, fmt.Sprintf("$%d", len(args)+1), p.Next())

			rows, err := sql.Query(ctx, fmt.Sprintf("EXPLAIN SELECT %s FROM %s WHERE %s",
				metadata.DefaultColumn, pgx.Identifier{schema, meta.TableName}.Sanitize(), condition), args...)
			require.NoError(t, err)
			defer rows.Close()
			var plan []string
			var indexCondition string
			for rows.Next() {
				var line string
				require.NoError(t, rows.Scan(&line))
				plan = append(plan, line)
				if _, condition, ok := strings.Cut(line, "Index Cond:"); ok {
					indexCondition = condition
				}
			}
			require.NoError(t, rows.Err())
			require.Contains(t, strings.Join(plan, "\n"), meta.Indexes[1].PgIndex)
			require.Contains(t, indexCondition, "tenant")
			require.Contains(t, indexCondition, "_ferretdb_hashed_key")
		})
	}
	t.Run("OmittedPrefix", func(t *testing.T) {
		var p metadata.Placeholder
		filter := must.NotFail(types.NewDocument("value", 7.1))
		where, _, _ := hashedWhere(&p, schema, meta.Indexes, filter, false)
		require.Empty(t, where)
		where, args, fields := hashedWhere(&p, schema, meta.Indexes, filter, true)
		require.Contains(t, where, "_ferretdb_hashed_key")
		require.Equal(t, []string{"value"}, fields)
		require.Equal(t, []any{int64(9174449368162552349)}, args)
	})
	t.Run("Disjunction", func(t *testing.T) {
		filter := must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
			must.NotFail(types.NewDocument("tenant", "org", "value", 7.1)),
			must.NotFail(types.NewDocument("tenant", "other", "value", 8.9)),
		))))
		var p metadata.Placeholder
		where, args, fields := hashedWhere(&p, schema, meta.Indexes, filter, false)
		require.Equal(t, []string{"tenant", "value"}, fields)
		require.Len(t, args, 4)
		require.Contains(t, where, "IN ($1, $2)")
		require.Contains(t, where, "IN ($3, $4)")
		require.Zero(t, backends.WithoutHashedIndexFields(filter, fields).Len())

		// If a branch omits the hashed field, the hash is unsafe for pruning.
		unsafe := must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
			must.NotFail(types.NewDocument("tenant", "org", "value", 7.1)),
			must.NotFail(types.NewDocument("tenant", "other")),
		))))
		where, _, _ = hashedWhere(&p, schema, meta.Indexes, unsafe, false)
		require.Empty(t, where)
	})

}
