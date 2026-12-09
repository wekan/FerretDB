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

package ibmdriverprobe

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"testing"
	"time"

	_ "github.com/go-db2/go-db2"
	"github.com/stretchr/testify/require"
	_ "gitlab.com/dalibo/go-drda"
)

func TestDB2GoDriver(t *testing.T) {
	probeStorage(t, "db2", "FERRETDB_DB2_PROBE_URL", "SELECT CURRENT SERVER FROM SYSIBM.SYSDUMMY1")
}

func TestDB2DaliboDriver(t *testing.T) {
	probeStorage(t, "ibmdb", "FERRETDB_DB2_DALIBO_PROBE_URL", "SELECT CURRENT SERVER FROM SYSIBM.SYSDUMMY1")
}

func TestInformixGoDriver(t *testing.T) {
	probeStorage(t, "db2", "FERRETDB_INFORMIX_PROBE_URL", "SELECT FIRST 1 tabname FROM systables")
}

func TestInformixDaliboDriver(t *testing.T) {
	probeStorage(t, "ibmdb", "FERRETDB_INFORMIX_DALIBO_PROBE_URL", "SELECT FIRST 1 tabname FROM systables")
}

// probeStorage requires a dedicated, logged database. It creates a private
// table and checks that successful writes really commit and read back.
func probeStorage(t *testing.T, driver, environment, ping string) {
	t.Helper()
	dsn := os.Getenv(environment)
	if dsn == "" {
		t.Skipf("set %s to a dedicated IBM database", environment)
	}

	db, err := sql.Open(driver, dsn)
	require.NoError(t, err)
	defer db.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	var product string
	require.NoError(t, db.QueryRowContext(ctx, ping).Scan(&product), "connect and run a read-only query")

	// Generate only ASCII hex so the table identifier is safe in static SQL.
	var suffix [6]byte
	_, err = rand.Read(suffix[:])
	require.NoError(t, err)
	table := "FERRET_PROBE_" + hex.EncodeToString(suffix[:])
	_, err = db.ExecContext(ctx, "CREATE TABLE "+table+" (id BIGINT NOT NULL PRIMARY KEY, label VARCHAR(80), payload BLOB)")
	require.NoError(t, err, "create a table")
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		_, err := db.ExecContext(cleanup, "DROP TABLE "+table)
		if err != nil {
			t.Logf("drop probe table %s: %v", table, err)
		}
	}()

	for _, size := range []int{32, 8192, 16384, 65536} {
		payload := bytes.Repeat([]byte{0, 0xff, 1, 0x80}, size/4)
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		_, err = tx.ExecContext(ctx, "INSERT INTO "+table+" (id, label, payload) VALUES (?, ?, ?)", size, "bound value", payload)
		if err != nil {
			_ = tx.Rollback()
			require.NoError(t, err, "bind a %d-byte payload", size)
		}
		require.NoError(t, tx.Commit(), "commit the %d-byte payload", size)
		var label string
		var stored []byte
		err = db.QueryRowContext(ctx, "SELECT label, payload FROM "+table+" WHERE id = ?", size).Scan(&label, &stored)
		require.NoError(t, err, "read the committed %d-byte payload", size)
		require.Equal(t, "bound value", label)
		require.True(t, bytes.Equal(payload, stored), "altered %d-byte payload, read %d bytes", size, len(stored))
	}
}
