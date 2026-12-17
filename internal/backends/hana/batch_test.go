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

package hana

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

// Exercise the transaction boundary without requiring a DocStore server.
func TestBatchRollback(t *testing.T) {
	raw, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "batch.db"))
	require.NoError(t, err)
	db := fsql.WrapDB(raw, "sqlite", testutil.Logger(t))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(t.Context(), "CREATE TABLE items (id INTEGER PRIMARY KEY)")
	require.NoError(t, err)
	checkBatch(t, &collection{hdb: db}, "INSERT INTO items VALUES (%d)", "SELECT COUNT(*) FROM items")
}

func TestHANABatchRollback(t *testing.T) {
	raw, err := sql.Open("hdb", testutil.TestHanaURI(t))
	require.NoError(t, err)
	db := fsql.WrapDB(raw, "hana", testutil.Logger(t))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	schema := "batch_" + uuid.NewString()
	require.NoError(t, createDatabase(t.Context(), db, schema))
	t.Cleanup(func() { _, err := dropDatabase(context.Background(), db, schema); require.NoError(t, err) })
	require.NoError(t, createCollection(t.Context(), db, schema, "items"))
	table := fmt.Sprintf("%q.%q", schema, "items")
	checkBatch(t, &collection{hdb: db, database: schema, name: "items"}, "INSERT INTO "+table+" VALUES ('{\"_id\":%d}')", "SELECT COUNT(*) FROM "+table)
}

func checkBatch(t *testing.T, c *collection, insert, count string) {
	t.Helper()
	failure := errors.New("stop batch")
	for _, mode := range []string{"error", "cancel", "success"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			err := c.writeBatch(ctx, 3, func(tx *fsql.Tx, i int) error {
				calls++
				_, err := tx.ExecContext(ctx, fmt.Sprintf(insert, i+1))
				if err != nil {
					return err
				}
				if i == 0 {
					switch mode {
					case "error":
						return failure
					case "cancel":
						cancel()
					}
				}
				return nil
			})
			want := 0
			switch mode {
			case "error":
				require.ErrorIs(t, err, failure)
			case "cancel":
				require.ErrorIs(t, err, context.Canceled)
			case "success":
				require.NoError(t, err)
				want = 3
			}
			require.Equal(t, max(1, want), calls)
			var got int
			require.NoError(t, c.hdb.QueryRowContext(t.Context(), count).Scan(&got))
			require.Equal(t, want, got)
		})
	}
}
