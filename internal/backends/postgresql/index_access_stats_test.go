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
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestPostgreSQLIndexStatsReset(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_POSTGRESQL_URL")
	if base == "" {
		t.Skip("TEST_POSTGRESQL_URL is required")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, base)
	file := filepath.Join(t.TempDir(), "state.json")
	sp, err := state.NewProvider(file)
	require.NoError(t, err)
	r, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(func() { r.Close() })
	dbName := testutil.DatabaseName(t)
	_, err = r.CollectionCreate(ctx, &metadata.CollectionCreateParams{DBName: dbName, Name: "events"})
	require.NoError(t, err)
	c := newCollection(r, dbName, "events")

	seconds := int32(0)
	index := backends.IndexInfo{Name: "expires", Key: []backends.IndexKeyPair{{Field: "expires"}}, ExpireAfterSeconds: &seconds}
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{index}})
	require.NoError(t, err)

	// Reset only the disposable database created by TestPostgreSQLURI.
	conn, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	defer conn.Close(ctx)
	var supported bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT has_function_privilege('pg_catalog.pg_stat_reset()', 'EXECUTE')
 AND current_setting('track_counts')::boolean AND current_setting('server_version_num')::int >= 150000`).Scan(&supported))
	if !supported {
		t.Skip("requires PostgreSQL 15+, track_counts and permission to reset statistics")
	}
	meta, err := r.ReadIndexCatalog(ctx, dbName, "events", nil)
	require.NoError(t, err)
	require.Len(t, meta.Indexes, 2)
	table := pgx.Identifier{dbName, meta.TableName}.Sanitize()
	var expr string
	require.NoError(t, conn.QueryRow(ctx, `SELECT pg_get_indexdef(indexrelid, 1, true)
 FROM pg_stat_all_indexes WHERE schemaname = $1 AND indexrelname = $2`, dbName, meta.Indexes[1].PgIndex).Scan(&expr))
	exec := func(sql string) {
		t.Helper()
		_, err := conn.Exec(ctx, sql)
		require.NoError(t, err)
	}
	exec("SET enable_seqscan=off")
	scan := func() {
		exec("SELECT * FROM " + table + " ORDER BY " + expr + " LIMIT 1")
		exec("SELECT pg_stat_force_next_flush()")
	}
	stats := func() backends.IndexAccessStats {
		t.Helper()
		rows, err := backends.ReadIndexAccessStats(ctx, c)
		require.NoError(t, err)
		for _, row := range rows {
			if row.Index.Name == index.Name {
				return row
			}
		}
		t.Fatal("missing index")
		return backends.IndexAccessStats{}
	}
	scan()
	scan()
	require.EqualValues(t, 2, stats().Ops)
	edit := func(seconds int32) {
		_, err := backends.SetIndexExpiration(ctx, c, backends.IndexExpiration{Name: index.Name, Seconds: seconds})
		require.NoError(t, err)
		require.Zero(t, stats().Ops)
	}
	edit(3600)
	before := stats().Since
	require.False(t, before.IsZero())
	scan()
	require.EqualValues(t, 1, stats().Ops)
	exec("SELECT pg_stat_reset()")
	require.Zero(t, stats().Ops)
	scan()
	after := stats()
	require.EqualValues(t, 1, after.Ops)
	require.True(t, after.Since.After(before))
	scan()
	scan()
	require.EqualValues(t, 3, stats().Ops)
	edit(7200)
	scan()
	require.EqualValues(t, 1, stats().Ops)

	var selective bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int >= 160000
 AND has_function_privilege('pg_catalog.pg_stat_reset_single_table_counters(oid)', 'EXECUTE')`).Scan(&selective))
	if !selective {
		return
	}
	resetOne := func(name string) {
		t.Helper()
		_, err := conn.Exec(ctx, "SELECT pg_stat_reset_single_table_counters($1::regclass)", pgx.Identifier{dbName, name}.Sanitize())
		require.NoError(t, err)
	}
	restart := func() {
		t.Helper()
		r.Close()
		nextState, err := state.NewProvider(file)
		require.NoError(t, err)
		next, err := metadata.NewRegistry(uri, 100, testutil.Logger(t), nextState)
		require.NoError(t, err)
		r = next
		c = newCollection(next, dbName, "events")
	}
	// Resetting the table advances stats_reset but leaves the index intact.
	original := stats()
	resetOne(meta.TableName)
	require.Equal(t, original, stats())
	scan()
	restart()
	require.EqualValues(t, 2, stats().Ops)
	require.Equal(t, original.Since, stats().Since)
	resetOne(meta.Indexes[1].PgIndex)
	cleared := stats()
	require.Zero(t, cleared.Ops)
	require.True(t, cleared.Since.After(original.Since))
	scan()
	resetOne(meta.TableName)
	require.EqualValues(t, 1, stats().Ops)
	require.Equal(t, cleared.Since, stats().Since)
	scan()
	restart()
	require.Equal(t, cleared.Since, stats().Since)
	require.EqualValues(t, 2, stats().Ops)
	exec("SELECT pg_stat_reset()")
	require.Zero(t, stats().Ops)
	require.True(t, stats().Since.After(cleared.Since))

	history := filepath.Join(file+".pg-scans", meta.UUID+".json")
	require.FileExists(t, history)
	dropped, err := r.CollectionDrop(ctx, dbName, "events")
	require.NoError(t, err)
	require.True(t, dropped)
	_, err = os.Stat(history)
	require.ErrorIs(t, err, os.ErrNotExist)
}
