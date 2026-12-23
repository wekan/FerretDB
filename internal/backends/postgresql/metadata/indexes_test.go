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
	"context"
	"fmt"
	"os"

	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestUniqueCollationVersion(t *testing.T) {
	spec := types.MakeDocument(1)
	spec.Set("locale", "en")
	indexes := Indexes{{Name: "alias", Key: []IndexKeyPair{{Field: "alias"}}, PrepareUnique: true, Collation: spec}}
	require.NoError(t, indexes[0].initializeCollation())
	for _, version := range []string{indexes[0].CollationKeyVersion, "obsolete", ""} {
		copy := indexes.deepCopy()
		require.Equal(t, indexes[0].CollationKeyVersion, copy[0].CollationKeyVersion)
		copy[0].CollationKeyVersion = version
		var catalog Indexes
		require.NoError(t, catalog.unmarshal(copy.marshal()))
		if version == indexes[0].CollationKeyVersion {
			require.NoError(t, catalog[0].checkCollationVersion())
		} else {
			require.ErrorContains(t, catalog[0].checkCollationVersion(), "rebuild index alias")
		}
	}
}

func TestUpgradeCollationKeys(t *testing.T) {
	ctx, open := registryFixture(t)
	r := open()
	const db = "upgrade_collation"
	const name = "accounts"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name})
	require.NoError(t, err)
	p, err := r.DatabaseGetOrCreate(ctx, db)
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, db, name)
	require.NoError(t, err)
	table := pgx.Identifier{db, c.TableName}.Sanitize()
	// Put the conflict across the 128-row cursor boundary.
	values := []string{"Sam"}
	for i := range 128 {
		values = append(values, fmt.Sprintf("account%d", i))
	}
	values = append(values, "SAM")
	for i, value := range values {
		d, err := types.NewDocument("_id", int32(i), "alias", value, "label", value)
		require.NoError(t, err)
		raw, err := sjson.Marshal(d)
		require.NoError(t, err)
		_, err = p.Exec(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES ($1)", table, DefaultColumn), raw)
		require.NoError(t, err)
	}
	spec, err := types.NewDocument("locale", "en", "strength", int32(3))
	require.NoError(t, err)
	require.NoError(t, r.IndexesCreate(ctx, db, name, Indexes{
		{Name: "alias", Key: []IndexKeyPair{{Field: "alias"}}, Collation: spec},
		{Name: "label", Key: []IndexKeyPair{{Field: "label"}}, Collation: spec, Unique: true},
	}))
	prepare := true
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "alias"}, PrepareUnique: &prepare}
	_, err = r.ModifyIndex(ctx, db, name, change)
	require.NoError(t, err)
	// Simulate a table upgrade that makes the two strings equivalent.
	require.NoError(t, readCollectionMetadata(ctx, p, db, c))
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		if idx.Collation != nil {
			idx.Collation.Set("strength", int32(2))
			idx.CollationKeyVersion = "old"
		}
	}
	require.NoError(t, writeCollectionIndexMetadata(ctx, p, db, c))
	next := open()
	_, err = next.CollectionGet(ctx, db, name)
	require.ErrorContains(t, err, "E11000")
	require.NoError(t, readCollectionMetadata(ctx, p, db, c))
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		if idx.Collation == nil {
			continue
		}
		require.Equal(t, "old", idx.CollationKeyVersion)
		var distinct int
		require.NoError(t, p.QueryRow(ctx, "SELECT COUNT(DISTINCT fingerprint) FROM "+pgx.Identifier{db, uniqueSparseName(*idx)}.Sanitize()).Scan(&distinct))
		require.Equal(t, len(values), distinct)
		// Keep the finalized index case-sensitive on retry.
		if idx.Unique {
			idx.Collation.Set("strength", int32(3))
		}
	}
	require.NoError(t, writeCollectionIndexMetadata(ctx, p, db, c))
	// Two instances can observe stale versions before either obtains the DDL lock.
	results := make(chan error, 2)
	for _, instance := range []*Registry{next, open()} {
		go func() {
			_, err := instance.CollectionGet(ctx, db, name)
			results <- err
		}()
	}
	for range 2 {
		require.NoError(t, <-results)
	}
	require.NoError(t, readCollectionMetadata(ctx, p, db, c))
	for _, idx := range c.Indexes {
		require.NoError(t, idx.checkCollationVersion())
		if idx.Collation != nil {
			var count int
			require.NoError(t, p.QueryRow(ctx, "SELECT COUNT(*) FROM "+pgx.Identifier{db, uniqueSparseName(idx)}.Sanitize()).Scan(&count))
			require.Equal(t, len(values), count)
		}
	}
	change.PrepareUnique = nil
	change.Unique = true
	change.DryRun = true
	old, err := next.ModifyIndex(ctx, db, name, change)
	require.NoError(t, err)
	require.Equal(t, 1, old.Violations.Len())
}

func registryFixture(t *testing.T) (context.Context, func() *Registry) {
	t.Helper()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, os.Getenv("TEST_POSTGRESQL_URL"))
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	open := func() *Registry {
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		t.Cleanup(r.Close)
		return r
	}
	return ctx, open
}

func TestConflictRecordOrder(t *testing.T) {
	ctx, open := registryFixture(t)
	r := open()
	const db = "record_order"
	const name = "legacy"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name})
	require.NoError(t, err)
	p, err := r.DatabaseGetOrCreate(ctx, db)
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, db, name)
	require.NoError(t, err)
	table := pgx.Identifier{db, c.TableName}.Sanitize()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := p.Exec(ctx, q, args...)
		require.NoError(t, err)
	}
	// Simulate an older collection without a record identity.
	exec("ALTER TABLE " + table + " DROP COLUMN " + RecordIDColumn)
	for _, id := range []int32{7, 2, 9} {
		doc, err := types.NewDocument("_id", id, "alias", "sam")
		require.NoError(t, err)
		data, err := sjson.Marshal(doc)
		require.NoError(t, err)
		exec("INSERT INTO "+table+" ("+DefaultColumn+") VALUES ($1)", data)
	}
	require.NoError(t, r.IndexesCreate(ctx, db, name, Indexes{{Name: "alias", Key: []IndexKeyPair{{Field: "alias"}}}}))
	prepare := true
	change := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "alias"}, PrepareUnique: &prepare}
	_, err = r.ModifyIndex(ctx, db, name, change)
	require.NoError(t, err)
	// A collection already prepared by an older release upgrades on reopen.
	exec("ALTER TABLE " + table + " DROP COLUMN " + RecordIDColumn)
	next := open()
	_, err = next.CollectionGet(ctx, db, name)
	require.NoError(t, err)
	exec("CREATE INDEX reverse_order ON " + table + " (" + RecordIDColumn + " DESC)")
	exec("CLUSTER " + table + " USING reverse_order")
	var first int64
	require.NoError(t, p.QueryRow(ctx, "SELECT "+RecordIDColumn+" FROM "+table+" ORDER BY ctid LIMIT 1").Scan(&first))
	require.EqualValues(t, 3, first)
	change.PrepareUnique = nil
	change.Unique = true
	change.DryRun = true
	old, err := next.ModifyIndex(ctx, db, name, change)
	require.NoError(t, err)
	require.Equal(t, 1, old.Violations.Len())
	group, err := old.Violations.Get(0)
	require.NoError(t, err)
	ids, err := group.(*types.Document).Get("ids")
	require.NoError(t, err)
	for i, want := range []int32{7, 2, 9} {
		got, err := ids.(*types.Array).Get(i)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func TestLargeIDRollback(t *testing.T) {
	ctx, open := registryFixture(t)
	r := open()
	const db = "large_id"
	const name = "accounts"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name})
	require.NoError(t, err)
	p, err := r.DatabaseGetOrCreate(ctx, db)
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, db, name)
	require.NoError(t, err)
	doc, err := types.NewDocument("_id", strings.Repeat("x", 8192))
	require.NoError(t, err)
	idx := pgx.Identifier{db, c.Indexes[0].PgIndex}.Sanitize()
	tx, err := p.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	require.NoError(t, checkLargeIDs(ctx, tx, db, c, []*types.Document{doc}))
	const q = "SELECT indisexclusion FROM pg_catalog.pg_index WHERE indexrelid=$1::regclass"
	var exclusion bool
	require.NoError(t, tx.QueryRow(ctx, q, idx).Scan(&exclusion))
	require.True(t, exclusion)
	require.NoError(t, tx.Rollback(ctx))
	require.NoError(t, p.QueryRow(ctx, q, idx).Scan(&exclusion))
	require.False(t, exclusion)
}

func TestLegacySecondaryUniqueUpgrade(t *testing.T) {
	ctx, open := registryFixture(t)
	r := open()
	const db, name = "legacy_secondary", "items"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name})
	require.NoError(t, err)
	p, err := r.DatabaseGetOrCreate(ctx, db)
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, db, name)
	require.NoError(t, err)
	table := pgx.Identifier{db, c.TableName}.Sanitize()
	idx := IndexInfo{Name: "alias", PgIndex: "legacy_alias", Key: []IndexKeyPair{{Field: "alias"}}, Unique: true}
	_, err = p.Exec(ctx, r.indexCreateSQL(db, c.TableName, idx))
	require.NoError(t, err)
	c.Indexes = append(c.Indexes, idx)
	require.NoError(t, writeCollectionIndexMetadata(ctx, p, db, c))
	for _, id := range []string{"1", "2"} {
		doc, err := types.NewDocument("_id", id)
		require.NoError(t, err)
		raw, err := sjson.Marshal(doc)
		require.NoError(t, err)
		_, err = p.Exec(ctx, "INSERT INTO "+table+" ("+DefaultColumn+") VALUES ($1)", raw)
		require.NoError(t, err)
	}
	next := open()
	_, err = next.CollectionGet(ctx, db, name)
	require.ErrorContains(t, err, "E11000")
	require.NoError(t, readCollectionMetadata(ctx, p, db, c))
	require.False(t, c.Indexes[len(c.Indexes)-1].ConvertedUnique)
	checkIndex := func(unique bool) {
		var sql string
		require.NoError(t, p.QueryRow(ctx, "SELECT indexdef FROM pg_indexes WHERE schemaname=$1 AND indexname=$2", db, idx.PgIndex).Scan(&sql))
		require.Equal(t, unique, strings.Contains(sql, "CREATE UNIQUE INDEX"))
	}
	checkIndex(true)
	_, err = p.Exec(ctx, "DELETE FROM "+table+" WHERE "+DefaultColumn+"->>'_id'='2'")
	require.NoError(t, err)
	for _, instance := range []*Registry{next, open()} {
		c, err = instance.CollectionGet(ctx, db, name)
		require.NoError(t, err)
		require.True(t, c.Indexes[len(c.Indexes)-1].ConvertedUnique)
		checkIndex(false)
		var count int
		require.NoError(t, p.QueryRow(ctx, "SELECT COUNT(*) FROM "+pgx.Identifier{db, uniqueSparseName(idx)}.Sanitize()).Scan(&count))
		require.Equal(t, 1, count)
	}
}
