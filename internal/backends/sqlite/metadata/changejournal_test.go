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

package metadata

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestChangeJournalRetention(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	provider, err := state.NewProvider("")
	require.NoError(t, err)
	registry, err := NewRegistry("file:"+t.TempDir()+"/", 100, testutil.Logger(t), provider)
	require.NoError(t, err)
	t.Cleanup(registry.Close)
	db, err := registry.DatabaseGetOrCreate(ctx, "journal")
	require.NoError(t, err)

	for _, tc := range []struct {
		name                string
		maxEvents, maxBytes int
		earliest            int64
	}{
		{"events", 2, 1_000_000, 4},
		{"bytes", 100, 100, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "source_" + tc.name
			_, err := db.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %s (%s TEXT NOT NULL)", source, DefaultColumn))
			require.NoError(t, err)
			require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
				return installChangeJournal(ctx, tx, source, tc.name, tc.maxEvents, tc.maxBytes)
			}))
			for i := 0; i < 5; i++ {
				q := fmt.Sprintf("INSERT INTO %s VALUES (?)", source)
				_, err := db.ExecContext(ctx, q, fmt.Sprintf(`{"value":"%s%d"}`, strings.Repeat("x", 100), i))
				require.NoError(t, err)
			}

			journal := &ChangeJournal{db: db, CollectionID: tc.name}
			batch, err := journal.Read(ctx, 0, 1)
			require.NoError(t, err)
			require.Equal(t, tc.earliest, batch.Earliest)
			require.Equal(t, int64(5), batch.Latest)
			require.Len(t, batch.Records, 1)
			require.Equal(t, tc.earliest, batch.Records[0].Sequence)

			empty, err := journal.Read(ctx, batch.Latest, 1)
			require.NoError(t, err)
			require.Empty(t, empty.Records)
			require.Equal(t, batch.Earliest, empty.Earliest)
			require.Equal(t, batch.Latest, empty.Latest)
		})
	}
}
