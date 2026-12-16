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

package fsql

import (
	"database/sql"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestBoundTransactionIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	raw, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "transaction.db"))
	require.NoError(t, err)
	db := WrapDB(raw, "sqlite", slog.Default())
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.ExecContext(ctx, "PRAGMA journal_mode = WAL")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY)")
	require.NoError(t, err)
	count := func(scope *Tx) int {
		t.Helper()
		readCtx := ctx
		if scope != nil {
			readCtx = scope.Context(ctx)
		}
		var n int
		require.NoError(t, db.QueryRowContext(readCtx, "SELECT count(*) FROM items").Scan(&n))
		return n
	}
	for _, commit := range []bool{false, true} {
		transaction, err := db.BeginTransaction(ctx)
		require.NoError(t, err)
		defer transaction.Rollback()
		bound := transaction.Context(ctx)
		require.NoError(t, db.InTransaction(bound, func(tx *Tx) error {
			require.Same(t, transaction, tx)
			_, err := tx.ExecContext(bound, "INSERT INTO items VALUES (1)")
			return err
		}))
		_, err = db.ExecContext(bound, "INSERT INTO items VALUES (2)")
		require.NoError(t, err)
		require.Equal(t, 2, count(transaction))
		require.Zero(t, count(nil))
		if commit {
			require.NoError(t, transaction.Commit())
			require.Equal(t, 2, count(nil))
		} else {
			require.NoError(t, transaction.Rollback())
			require.Zero(t, count(nil))
		}
	}
}
