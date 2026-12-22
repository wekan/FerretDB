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
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"

	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
	"github.com/FerretDB/FerretDB/internal/util/testutil/teststress"
)

// testCollection creates, tests, and drops a unique collection in the existing database.
func testCollection(t *testing.T, ctx context.Context, r *Registry, p *fsql.DB, dbName, collectionName string) {
	t.Helper()

	c, err := r.CollectionGet(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.Nil(t, c)

	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.True(t, created)

	created, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.False(t, created)

	c, err = r.CollectionGet(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.NotNil(t, c)
	require.Equal(t, collectionName, c.Name)

	list, err := r.CollectionList(ctx, dbName)
	require.NoError(t, err)
	require.Contains(t, list, c)

	q := fmt.Sprintf(
		`INSERT INTO %s.%s (%s) VALUES (?)`,
		dbName, c.TableName,
		DefaultColumn,
	)
	doc := `{"$s": {"p": {"_id": {"t": "int"}}, "$k": ["_id"]}, "_id": 42}`
	_, err = p.ExecContext(ctx, q, doc)
	require.NoError(t, err)

	dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.True(t, dropped)

	dropped, err = r.CollectionDrop(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.False(t, dropped)

	c, err = r.CollectionGet(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.Nil(t, c)
}

// createDatabase creates a new provider and registry required for creating a database and
// returns registry, db pool and created database name.
func createDatabase(t *testing.T, ctx context.Context) (r *Registry, db *fsql.DB, dbName string) {
	t.Helper()

	u := testutil.TestMySQLURI(t, ctx, os.Getenv("TEST_MYSQL_URL"))
	require.NotEmpty(t, u)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err = NewRegistry(u, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName = testutil.DatabaseName(t)
	db, err = r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	require.NotNil(t, db)

	t.Cleanup(func() {
		_, err = r.DatabaseDrop(ctx, dbName)
		require.NoError(t, err)
	})

	return r, db, dbName
}

func TestCheckAuth(t *testing.T) {
	// This test is flaky.
	// TODO https://github.com/FerretDB/FerretDB/issues/3413
	t.Skip("https://github.com/FerretDB/FerretDB/issues/3413")

	if testing.Short() {
		t.Skip("skipping in -short mode")
	}

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	t.Run("Auth", func(t *testing.T) {
		t.Parallel()

		var r *Registry
		r, err = NewRegistry("mysql://username:password@127.0.0.1:3306/ferretdb", testutil.Logger(t), sp)
		require.NoError(t, err)
		t.Cleanup(r.Close)

		_, err = r.getPool(ctx)
		require.NoError(t, err)
	})

	t.Run("WrongUser", func(t *testing.T) {
		t.Parallel()

		var r *Registry
		r, err = NewRegistry(
			"mysql://wrong-user:wrong-password@127.0.0.1:3306/ferretdb?allowNativePasswords=true",
			testutil.Logger(t),
			sp,
		)
		require.NoError(t, err)
		t.Cleanup(r.Close)

		_, err = r.getPool(ctx)

		expected := `Error 1045 \(28000\): Access denied for user 'wrong-user*'@'[\d\.]+' \(using password: YES\)`
		assert.Regexp(t, expected, err)
	})

	t.Run("WrongDatabase", func(t *testing.T) {
		t.Parallel()

		var r *Registry
		r, err = NewRegistry("mysql://username:password@127.0.0.1:3306/wrong-database", testutil.Logger(t), sp)
		require.NoError(t, err)
		t.Cleanup(r.Close)

		_, err = r.getPool(ctx)

		expected := `Error 1049 (42000): Unknown database 'wrong-database'`
		require.ErrorContains(t, err, expected)
	})
}

func TestDefaultEmptySchema(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, _, dbName := createDatabase(t, ctx)

	list, err := r.DatabaseList(ctx)

	require.NoError(t, err)
	assert.Equal(t, []string{dbName}, list)
}

func TestCreateDropStress(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, db, dbName := createDatabase(t, ctx)

	var i atomic.Int32

	teststress.Stress(t, func(ready chan<- struct{}, start <-chan struct{}) {
		collectionName := fmt.Sprintf("collection_%03d", i.Add(1))

		ready <- struct{}{}
		<-start

		testCollection(t, ctx, r, db, dbName, collectionName)
	})
}

func TestCreateSameStress(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, db, dbName := createDatabase(t, ctx)
	collectionName := testutil.CollectionName(t)

	var i, createdTotal atomic.Int32

	teststress.Stress(t, func(ready chan<- struct{}, start <-chan struct{}) {
		id := i.Add(1)

		ready <- struct{}{}
		<-start

		created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
		require.NoError(t, err)
		if created {
			createdTotal.Add(1)
		}

		created, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
		require.NoError(t, err)
		require.False(t, created)

		c, err := r.CollectionGet(ctx, dbName, collectionName)
		require.NoError(t, err)
		require.NotNil(t, c)
		require.Equal(t, collectionName, c.Name)

		list, err := r.CollectionList(ctx, dbName)
		require.NoError(t, err)
		require.Contains(t, list, c)

		q := fmt.Sprintf(
			`INSERT INTO %s.%s (%s) VALUES(?)`,
			dbName, c.TableName,
			DefaultColumn,
		)
		doc := fmt.Sprintf(`{"$s": {"p": {"_id": {"t": "int"}}, "$k": ["_id"]}, "_id": %d}`, id)
		_, err = db.ExecContext(ctx, q, doc)
		require.NoError(t, err)
	})

	require.Equal(t, int32(1), createdTotal.Load())
}

func TestDropSameStress(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, _, dbName := createDatabase(t, ctx)
	collectionName := testutil.CollectionName(t)

	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.True(t, created)

	var droppedTotal atomic.Int32

	teststress.Stress(t, func(ready chan<- struct{}, start <-chan struct{}) {
		ready <- struct{}{}
		<-start

		dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
		require.NoError(t, err)
		if dropped {
			droppedTotal.Add(1)
		}
	})

	require.Equal(t, int32(1), droppedTotal.Load())
}

func TestCreateDropSameStress(t *testing.T) {
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, _, dbName := createDatabase(t, ctx)
	collectionName := testutil.CollectionName(t)

	var i, createdTotal, droppedTotal atomic.Int32

	teststress.Stress(t, func(ready chan<- struct{}, start <-chan struct{}) {
		id := i.Add(1)

		ready <- struct{}{}
		<-start

		if id%2 == 0 {
			created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
			require.NoError(t, err)
			if created {
				createdTotal.Add(1)
			}
		} else {
			dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
			require.NoError(t, err)
			if dropped {
				droppedTotal.Add(1)
			}
		}
	})

	require.Less(t, int32(1), createdTotal.Load())
	require.Less(t, int32(1), droppedTotal.Load())
}

func TestCheckDatabaseUpdated(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, db, dbName := createDatabase(t, ctx)

	var err error

	t.Run("CheckDatabaseCreate", func(t *testing.T) {
		err = r.initCollections(ctx, dbName, db)
		require.NoError(t, err)

		var p *fsql.DB
		p, err = r.DatabaseGetExisting(ctx, dbName)
		require.NoError(t, err)
		require.NotNil(t, p)
	})

	collectionName := testutil.CollectionName(t)
	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.True(t, created)

	t.Run("CheckCollectionCreated", func(t *testing.T) {
		metadataCollection, err := r.CollectionGet(ctx, dbName, collectionName)
		require.NoError(t, err)
		require.NotNil(t, metadataCollection)
		require.Equal(t, collectionName, metadataCollection.Name)

		err = r.initCollections(ctx, dbName, db)
		require.NoError(t, err)

		dbCollection, err := r.CollectionGet(ctx, dbName, collectionName)
		require.NoError(t, err)
		require.Equal(t, metadataCollection, dbCollection)
	})

	t.Run("CheckCollectionDropped", func(t *testing.T) {
		dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
		require.NoError(t, err)
		require.True(t, dropped)

		err = r.initCollections(ctx, dbName, db)
		require.NoError(t, err)

		dbCollection, err := r.CollectionGet(ctx, dbName, collectionName)
		require.NoError(t, err)
		require.Nil(t, dbCollection)
	})

	t.Run("CheckDatabaseDropped", func(t *testing.T) {
		dropped, err := r.DatabaseDrop(ctx, dbName)
		require.NoError(t, err)
		require.True(t, dropped)

		err = r.initCollections(ctx, dbName, db)
		require.Error(t, err)
		require.ErrorContains(t, err, "Unknown database 'TestCheckDatabaseUpdated'")
	})
}

func TestRenameCollection(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, db, dbName := createDatabase(t, ctx)

	oldCollectionName := testutil.CollectionName(t)
	newCollectionName := "new"

	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: oldCollectionName})
	require.NoError(t, err)
	require.True(t, created)

	oldCollection, err := r.CollectionGet(ctx, dbName, oldCollectionName)
	require.NoError(t, err)

	t.Run("CollectionRename", func(t *testing.T) {
		var renamed bool
		renamed, err = r.CollectionRename(ctx, dbName, &backends.RenameCollectionParams{OldName: oldCollectionName, NewName: newCollectionName})
		require.NoError(t, err)
		require.True(t, renamed)
	})

	t.Run("CheckCollectionRenamed", func(t *testing.T) {
		err = r.initCollections(ctx, dbName, db)
		require.NoError(t, err)

		expected := oldCollection.deepCopy()
		expected.Name = newCollectionName

		actual, err := r.CollectionGet(ctx, dbName, newCollectionName)
		require.NoError(t, err)
		require.Equal(t, expected, actual)
	})
}

func TestLongIndexNames(t *testing.T) {
	t.Parallel()

	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, _, dbName := createDatabase(t, ctx)

	batch1 := []IndexInfo{{
		Name: strings.Repeat("aB", 75),
		Key: []IndexKeyPair{{
			Field:      "foo",
			Descending: false,
		}, {
			Field:      "bar",
			Descending: true,
		}},
	}, {
		Name: strings.Repeat("aB", 75) + "_unique",
		Key: []IndexKeyPair{{
			Field:      "foo",
			Descending: false,
		}},
		Unique: true,
	}}

	batch2 := []IndexInfo{{
		Name: strings.Repeat("aB", 75) + "_bar",
		Key: []IndexKeyPair{{
			Field:      "bar",
			Descending: false,
		}},
	}}

	for name, tc := range map[string]struct {
		collectionName   string
		tablePartInIndex string
	}{
		"ShortCollectionName": {
			collectionName:   testutil.CollectionName(t),
			tablePartInIndex: "testlongindexnames_47546aa3",
		},
		"LongCollectionName": {
			collectionName:   "Collections" + strings.Repeat("cD", 75),
			tablePartInIndex: "collections" + strings.Repeat("cd", 10),
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := r.IndexesCreate(ctx, dbName, tc.collectionName, batch1)
			require.NoError(t, err)

			collection, err := r.CollectionGet(ctx, dbName, tc.collectionName)
			require.NoError(t, err)
			require.Equal(t, 3, len(collection.Indexes))

			for _, index := range collection.Indexes {
				switch index.Name {
				case "_id_":
					assert.Equal(t, tc.tablePartInIndex+"__id__67399184_idx", index.Index)
				case batch1[0].Name:
					assert.Equal(t, tc.tablePartInIndex+"_abababababababababa_12fa1dfe_idx", index.Index)
				case batch1[1].Name:
					assert.Equal(t, tc.tablePartInIndex+"_abababababababababa_ca7ee610_idx", index.Index)
				default:
					t.Errorf("unexpected index: %s", index.Name)
				}
			}

			err = r.IndexesCreate(ctx, dbName, tc.collectionName, batch2)
			require.NoError(t, err)

			// Force DBs and collection initialization to check that indexes metadata is stored correctly in the database.
			_, err = r.getPool(ctx)
			require.NoError(t, err)

			collection, err = r.CollectionGet(ctx, dbName, tc.collectionName)
			require.NoError(t, err)
			require.Equal(t, 4, len(collection.Indexes))

			for _, index := range collection.Indexes {
				switch index.Name {
				case "_id_":
					assert.Equal(t, tc.tablePartInIndex+"__id__67399184_idx", index.Index)
				case batch1[0].Name:
					assert.Equal(t, tc.tablePartInIndex+"_abababababababababa_12fa1dfe_idx", index.Index)
				case batch1[1].Name:
					assert.Equal(t, tc.tablePartInIndex+"_abababababababababa_ca7ee610_idx", index.Index)
				case batch2[0].Name:
					assert.Equal(t, tc.tablePartInIndex+"_abababababababababa_aaf0d99c_idx", index.Index)
				default:
					t.Errorf("unexpected index: %s", index.Name)
				}
			}
		})
	}
}

func TestServerExplainFormat(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "row", serverExplainFormat("8.0.11-TiDB-v7.5.1", ""))
	assert.Equal(t, "TREE", serverExplainFormat("8.0.31", "Dolt"))
	assert.Equal(t, "JSON", serverExplainFormat("8.4.0", "MySQL Community Server"))
	assert.Equal(t, "JSON", serverExplainFormat("13.1.2-MariaDB", "MariaDB Server"))
}

func TestLoadDiscoveredCollectionsAfterDatabaseDrop(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_MYSQL_URL")
	if baseURI == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, baseURI)
	provider, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, testutil.Logger(t), provider)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	live := testutil.DirectoryName(t)
	dropped := live + "_dropped"
	for _, dbName := range []string{live, dropped} {
		created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: "events"})
		require.NoError(t, err)
		require.True(t, created)
	}
	p, err := r.getPool(ctx)
	require.NoError(t, err)
	databases, err := r.initDBs(ctx, p)
	require.NoError(t, err)
	require.Contains(t, databases, dropped)
	_, err = r.DatabaseDrop(ctx, dropped)
	require.NoError(t, err)

	require.NoError(t, r.initDiscoveredCollections(ctx, p, []string{dropped, live}))
	require.NotContains(t, r.colls, dropped)
	require.Contains(t, r.colls[live], "events")
}

func TestDetachedCollectionCleanupAfterRestart(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_MYSQL_URL")
	if baseURI == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, baseURI)
	provider, err := state.NewProvider("")
	require.NoError(t, err)
	open := func() *Registry {
		t.Helper()
		r, err := NewRegistry(uri, testutil.Logger(t), provider)
		require.NoError(t, err)
		return r
	}
	dbName := testutil.DirectoryName(t)
	const name = "replaced"
	var detached string

	func() {
		r := open()
		defer r.Close()
		_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
		require.NoError(t, err)
		c, err := r.CollectionGet(ctx, dbName, name)
		require.NoError(t, err)
		detached = c.TableName
		p, err := r.getPool(ctx)
		require.NoError(t, err)
		require.NoError(t, ensureDetachedCollections(ctx, p, dbName))

		// Commit the logical removal and stop before the physical DDL.
		require.NoError(t, p.InTransaction(ctx, func(tx *fsql.Tx) error {
			if err := queueDetachedCollection(ctx, tx, dbName, c); err != nil {
				return err
			}
			return deleteCollectionMetadata(ctx, tx, dbName, c)
		}))
		exists, err := physicalTableExists(ctx, p, dbName, detached)
		require.NoError(t, err)
		require.True(t, exists)
	}()

	r := open()
	t.Cleanup(r.Close)
	p, err := r.getPool(ctx)
	require.NoError(t, err)
	exists, err := physicalTableExists(ctx, p, dbName, detached)
	require.NoError(t, err)
	require.False(t, exists)

	var completed bool
	q := fmt.Sprintf("SELECT metadata IS NULL FROM %s.%s WHERE table_name = ?",
		QuoteIdent(dbName), QuoteIdent(detachedCollectionsTable))
	require.NoError(t, p.QueryRowContext(ctx, q, detached).Scan(&completed))
	require.True(t, completed)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
	require.NoError(t, err)
	replacement, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	require.NotEqual(t, detached, replacement.TableName)
}

func TestUpgradeNaturalRecordOrder(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_MYSQL_URL")
	if baseURI == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, baseURI)
	provider, err := state.NewProvider("")
	require.NoError(t, err)
	open := func() *Registry {
		t.Helper()
		r, err := NewRegistry(uri, testutil.Logger(t), provider)
		require.NoError(t, err)
		return r
	}
	dbName := testutil.DirectoryName(t)
	const name = "legacy_order"
	var table string
	func() {
		r := open()
		defer r.Close()
		_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
		require.NoError(t, err)
		c, err := r.CollectionGet(ctx, dbName, name)
		require.NoError(t, err)
		require.Equal(t, RecordIDColumn, c.RecordOrderColumn)
		table = QuoteIdent(dbName) + "." + QuoteIdent(c.TableName)
		p, err := r.getPool(ctx)
		require.NoError(t, err)
		_, err = p.ExecContext(ctx, "ALTER TABLE "+table+" DROP PRIMARY KEY, DROP COLUMN "+QuoteIdent(RecordIDColumn))
		require.NoError(t, err)
		_, err = p.ExecContext(ctx, "INSERT INTO "+table+" ("+DefaultColumn+") VALUES (?), (?)", `{"_id":17}`, `{"_id":2}`)
		require.NoError(t, err)
	}()

	var firstOrder []int
	for i := range 2 {
		r := open()
		func() {
			defer r.Close()
			c, err := r.CollectionGet(ctx, dbName, name)
			require.NoError(t, err)
			require.Equal(t, RecordIDColumn, c.RecordOrderColumn)
			p, err := r.getPool(ctx)
			require.NoError(t, err)

			q := "SELECT " + QuoteIdent(c.RecordOrderColumn) + ", " + IDColumn +
				" FROM " + table + " ORDER BY " + QuoteIdent(c.RecordOrderColumn)
			rows, err := p.QueryContext(ctx, q)
			require.NoError(t, err)
			defer rows.Close()

			var order []int
			var previous int64
			for rows.Next() {
				var record int64
				var id int
				require.NoError(t, rows.Scan(&record, &id))
				require.Greater(t, record, previous)
				previous = record
				order = append(order, id)
			}
			require.NoError(t, rows.Err())
			require.ElementsMatch(t, []int{17, 2}, order)
			if i == 0 {
				firstOrder = order
			} else {
				require.Equal(t, firstOrder, order, "reopening the database must preserve record order")
			}
		}()
	}
}

func TestCompoundIndexPublicationWaitsForWrite(t *testing.T) {
	// Registry startup enumerates all databases on the test server.
	baseURI := os.Getenv("TEST_MYSQL_URL")
	if baseURI == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, baseURI)
	provider, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, testutil.Logger(t), provider)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DirectoryName(t)
	const name = "compound"
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	p, err := r.getPool(ctx)
	require.NoError(t, err)
	tx, err := p.BeginTransaction(ctx)
	require.NoError(t, err)
	defer tx.Rollback()
	locked, err := LockCollectionIndexes(ctx, tx, dbName, c.TableName, false)
	require.NoError(t, err)
	require.Len(t, locked.Indexes, 1)

	result := make(chan error, 1)
	go func() {
		result <- r.IndexesCreate(ctx, dbName, name, []IndexInfo{{Name: "parallel", Key: []IndexKeyPair{{Field: "a"}, {Field: "b"}}}})
	}()
	physicalIndexExists := func() bool {
		const q = "SELECT EXISTS(SELECT 1 FROM information_schema.statistics WHERE table_schema = ? AND table_name = ? AND column_name = ?)"
		var exists bool
		err := p.QueryRowContext(ctx, q, dbName, c.TableName, SafeColumnName("a")).Scan(&exists)
		return err == nil && exists
	}
	require.Eventually(t, physicalIndexExists, 5*time.Second, 10*time.Millisecond, "physical DDL should finish while publication waits")
	doc := must.NotFail(types.NewDocument("_id", int32(1), "a", must.NotFail(types.NewArray(int32(1))), "b", must.NotFail(types.NewArray(int32(2)))))
	raw, err := sjson.Marshal(doc)
	require.NoError(t, err)
	q := fmt.Sprintf("INSERT INTO %s.%s (%s) VALUES (?)", QuoteIdent(dbName), QuoteIdent(c.TableName), DefaultColumn)
	_, err = tx.ExecContext(ctx, q, string(raw))
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	select {
	case err = <-result:
		var commandErr *handlererrors.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, handlererrors.ErrCannotIndexParallelArrays, commandErr.Code())
	case <-ctx.Done():
		t.Fatal(context.Cause(ctx))
	}
	require.False(t, physicalIndexExists(), "failed publication must drop the physical index")
	c, err = r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	require.Len(t, c.Indexes, 1)
	require.Equal(t, RecordIDColumn, c.RecordOrderColumn)
}

func TestCollectionRenameRejectsChangedTargetIndexes(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, _, dbName := createDatabase(t, ctx)

	const source, target = "source", "target"
	for _, name := range []string{source, target} {
		_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
		require.NoError(t, err)
	}
	before, err := r.CollectionGet(ctx, dbName, target)
	require.NoError(t, err)
	expected := &backends.RenameTargetSnapshot{
		Collection: backends.CollectionInfo{UUID: before.UUID},
		Indexes:    before.Indexes.BackendIndexes(),
	}
	require.NoError(t, r.IndexesCreate(ctx, dbName, target, []IndexInfo{{
		Name: "value_1", Key: []IndexKeyPair{{Field: "value"}},
	}}))

	renamed, err := r.CollectionRename(ctx, dbName, &backends.RenameCollectionParams{
		OldName: source, NewName: target, DropTarget: true, ExpectedTarget: expected,
	})
	require.ErrorIs(t, err, backends.ErrRenameTargetChanged)
	require.False(t, renamed)
	staged, err := r.CollectionGet(ctx, dbName, source)
	require.NoError(t, err)
	require.NotNil(t, staged)
	current, err := r.CollectionGet(ctx, dbName, target)
	require.NoError(t, err)
	require.Equal(t, expected.Collection.UUID, current.UUID)
	require.Len(t, current.Indexes, len(expected.Indexes)+1)
}

func TestGeoHistoryUpgrade(t *testing.T) {
	if os.Getenv("TEST_MYSQL_URL") == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, p, schema := createDatabase(t, ctx)
	const name = "places"
	index := IndexInfo{Name: "geo_tag", Key: []IndexKeyPair{{Field: "tag.child"}, {Field: "point", Sphere2D: true}}, PartialFilterExpression: must.NotFail(types.NewDocument("active", true))}
	require.NoError(t, r.IndexesCreate(ctx, schema, name, []IndexInfo{index}))
	c, err := r.CollectionGet(ctx, schema, name)
	require.NoError(t, err)
	source := QuoteIdent(schema) + "." + QuoteIdent(c.TableName)
	doc := must.NotFail(types.NewDocument("_id", "a", "active", true, "tag", must.NotFail(types.NewArray("x")), "point", must.NotFail(types.NewArray(int32(1), int32(2)))))
	raw := must.NotFail(sjson.Marshal(doc))
	insert := "INSERT INTO " + source + " (" + DefaultColumn + ") VALUES (?)"
	check := func(want bool) {
		t.Helper()
		current, err := r.ReadIndexCatalog(ctx, schema, name)
		require.NoError(t, err)
		for _, idx := range current.Indexes.GeoPlannerIndexes() {
			if idx.Name == index.Name {
				require.Equal(t, want, idx.GeoPrefixMultikey)
				return
			}
		}
		t.Fatal("missing geospatial index")
	}
	docs := []*types.Document{doc}
	rollback := fmt.Errorf("rollback test")
	err = InIndexWriteTransaction(ctx, p, schema, c.TableName, docs, false, func(tx *fsql.Tx, current *Collection) error {
		if _, err := tx.ExecContext(ctx, insert, raw); err != nil {
			return err
		}
		if err := current.RecordGeoHistory(ctx, tx, schema, docs); err != nil {
			return err
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	check(false)
	// Emulate an older server that stored the index without history.
	require.NoError(t, p.InTransaction(ctx, func(tx *fsql.Tx) error {
		current, err := LockCollectionIndexes(ctx, tx, schema, c.TableName, true)
		if err != nil {
			return err
		}
		for i := range current.Indexes {
			current.Indexes[i].geoPrefixMultikey = nil
		}
		if _, err := tx.ExecContext(ctx, insert, raw); err != nil {
			return err
		}
		return storeCollectionIndexes(ctx, tx, schema, current)
	}))
	require.NoError(t, r.initCollections(ctx, schema, p))
	check(true)
	_, err = p.ExecContext(ctx, "DELETE FROM "+source)
	require.NoError(t, err)
	require.NoError(t, r.initCollections(ctx, schema, p))
	check(true)
}

func TestSparseIndexUpgrade(t *testing.T) {
	if os.Getenv("TEST_MYSQL_URL") == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, p, schema := createDatabase(t, ctx)
	const name = "legacy"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: schema, Name: name})
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, schema, name)
	require.NoError(t, err)
	old := IndexInfo{Name: "old_sparse", Index: "old_physical_name", Key: []IndexKeyPair{{Field: "a.b"}, {Field: "tag"}}, Sparse: true, Unique: true, Hidden: true}
	require.NoError(t, p.InTransaction(ctx, func(tx *fsql.Tx) error {
		current, err := LockCollectionIndexes(ctx, tx, schema, c.TableName, true)
		if err != nil {
			return err
		}
		current.Indexes = append(current.Indexes, old)
		return storeCollectionIndexes(ctx, tx, schema, current)
	}))
	source := QuoteIdent(schema) + "." + QuoteIdent(c.TableName)
	multi := func(id string, first int32) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "tag", must.NotFail(types.NewArray(first, first+1))))
	}
	for _, doc := range []*types.Document{
		must.NotFail(types.NewDocument("_id", "absent")),
		must.NotFail(types.NewDocument("_id", "present", "tag", types.Null)),
		multi("match", 10), multi("unrelated", 20),
	} {
		_, err = p.ExecContext(ctx, "INSERT INTO "+source+" ("+DefaultColumn+") VALUES (?)", must.NotFail(sjson.Marshal(doc)))
		require.NoError(t, err)
	}
	stale, err := r.ReadIndexCatalog(ctx, schema, name)
	require.NoError(t, err)
	var first IndexInfo
	for attempt := 0; attempt < 2; attempt++ {
		require.NoError(t, r.initCollections(ctx, schema, p))
		current, err := r.ReadIndexCatalog(ctx, schema, name)
		require.NoError(t, err)
		require.Len(t, current.Indexes, 2)
		idx := current.Indexes[1]
		require.Equal(t, old.BackendInfo(), idx.BackendInfo())
		require.NotEmpty(t, idx.SparseColumn)
		if attempt == 0 {
			first = idx
		} else {
			require.Equal(t, first.Index, idx.Index)
		}
		var n int
		require.NoError(t, p.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+source+" FORCE INDEX ("+QuoteIdent(idx.Index)+") WHERE "+QuoteIdent(idx.SparseColumn)+"=1").Scan(&n))
		require.Equal(t, 3, n)
		// Check candidate selection itself. A BSON recheck alone would hide a
		// regression that fetched every multikey document from the server.
		probe := must.NotFail(types.NewDocument("tag", int64(11)))
		digest := must.NotFail(HashIndexKeys(ctx, probe, Indexes{idx}))[0].([]byte)
		known := map[[32]byte][]string{[32]byte(digest): nil}
		require.NoError(t, scanMultiDigests(QuoteIdent(idx.HashedColumn()+"_one"), QuoteIdent(idx.HashedColumn()), known, func(predicate string, args []any) error {
			var raw []byte
			rows, err := p.QueryContext(ctx, "SELECT "+DefaultColumn+" FROM "+source+" WHERE "+QuoteIdent(idx.SparseColumn)+"=1"+predicate, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			require.True(t, rows.Next())
			require.NoError(t, rows.Scan(&raw))
			doc := must.NotFail(sjson.Unmarshal(raw))
			require.Equal(t, "match", must.NotFail(doc.Get("_id")))
			require.False(t, rows.Next())
			return rows.Err()
		}))
	}
	// A second initializer read the old catalog before publication.
	r.ensureSparseIndexes(ctx, p, schema, stale)
	require.Equal(t, first.Index, stale.Indexes[1].Index)
	var count int
	require.NoError(t, p.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=? AND table_name=? AND column_name LIKE '_ferretdb_sparse_%'", schema, c.TableName).Scan(&count))
	require.Equal(t, 1, count)
	require.NoError(t, r.IndexesDrop(ctx, schema, name, []string{old.Name}))
}

func TestSparseDigestBatches(t *testing.T) {
	for _, size := range []int{1, 1024, 1025, 2048, 2049} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			known := make(map[[32]byte][]string, size)
			for i := range size {
				known[[32]byte{byte(i), byte(i >> 8)}] = nil
			}
			seen := make(map[[32]byte]bool)
			calls := 0
			err := scanSparseDigests("digest", known, func(predicate string, args []any) error {
				require.Equal(t, min(1024, size-len(seen)), len(args))
				require.Equal(t, len(args), strings.Count(predicate, "?"))
				require.Equal(t, calls == 0, strings.Contains(predicate, "digest IS NULL"))
				for _, arg := range args {
					key := [32]byte(arg.([]byte))
					require.Contains(t, known, key)
					require.False(t, seen[key])
					seen[key] = true
				}
				calls++
				return nil
			})
			require.NoError(t, err)
			require.Len(t, seen, size)
			require.Equal(t, (size+1023)/1024, calls)
			if size > 2048 {
				calls = 0
				err = scanSparseDigests("digest", known, func(string, []any) error {
					calls++
					if calls == 2 {
						return context.Canceled
					}
					return nil
				})
				require.ErrorIs(t, err, context.Canceled)
				require.Equal(t, 2, calls)
			}
		})
	}
}

func TestSparseMultiDigests(t *testing.T) {
	idx := IndexInfo{Unique: true, Sparse: true, SparseColumn: sparseMultiPrefix + "test", Key: []IndexKeyPair{{Field: "values"}}}
	legacy := idx
	legacy.SparseColumn = sparseDigestPrefix + "test"
	keys := func(v any) []any {
		doc := must.NotFail(types.NewDocument("values", v))
		return must.NotFail(HashIndexKeys(t.Context(), doc, Indexes{idx, legacy}))
	}
	first := keys(int32(3))
	second := keys(int64(7))
	require.Equal(t, first[0], first[1])
	multi := keys(must.NotFail(types.NewArray(int32(3), float64(3), int32(7))))
	require.Nil(t, multi[1])
	packed := multi[0].([]byte)
	require.Len(t, packed, 64)
	require.ElementsMatch(t, []any{first[0], second[0]}, []any{packed[:32], packed[32:]})
	known := map[[32]byte][]string{}
	for i := range 2049 {
		known[[32]byte{byte(i), byte(i >> 8)}] = nil
	}
	seen := 0
	require.NoError(t, scanMultiDigests("scalar", "packed", known, func(predicate string, args []any) error {
		n := min(1024, len(known)-seen)
		require.Len(t, args, 2*n)
		require.Equal(t, args[:n], args[n:])
		require.Equal(t, n, strings.Count(predicate, "LOCATE("))
		require.Equal(t, len(args), strings.Count(predicate, "?"))
		seen += n
		return nil
	}))
	require.Equal(t, len(known), seen)
}

func TestLargeIDUpgrade(t *testing.T) {
	if os.Getenv("TEST_MYSQL_URL") == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	_, p, schema := createDatabase(t, ctx)
	c := &Collection{TableName: "legacy", Indexes: Indexes{{Name: backends.DefaultIndexName, Index: "legacy_id", Unique: true}}}
	table := QuoteIdent(schema) + "." + QuoteIdent(c.TableName)
	col := QuoteIdent(SafeColumnName("_id"))
	_, err := p.ExecContext(ctx, "CREATE TABLE "+table+" ("+DefaultColumn+" JSON, "+col+" VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin AS ("+IDColumn+") VIRTUAL, UNIQUE INDEX legacy_id ("+col+"), tenant VARCHAR(12) DEFAULT 'a', INDEX legacy_pair (tenant(5), "+col+" DESC), UNIQUE INDEX legacy_unique ("+col+", tenant))")
	require.NoError(t, err)
	add := func(id string) error {
		doc := must.NotFail(types.NewDocument("_id", id))
		_, err := p.ExecContext(ctx, "INSERT INTO "+table+" ("+DefaultColumn+") VALUES (?)", must.NotFail(sjson.Marshal(doc)))
		return err
	}
	require.NoError(t, add("short"))
	require.NoError(t, p.InTransaction(ctx, func(tx *fsql.Tx) error {
		require.ErrorContains(t, EnsureLargeIDs(tx.Context(ctx), p, schema, c), "outside a transaction")
		return nil
	}))
	require.ErrorContains(t, EnsureLargeIDs(ctx, p, schema, c), "unmanaged index")
	c.Indexes = append(c.Indexes, Indexes{{Name: "pair", Index: "legacy_pair"}, {Name: "unique", Index: "legacy_unique", Unique: true}}...)
	require.NoError(t, EnsureLargeIDs(ctx, p, schema, c))
	require.NoError(t, EnsureLargeIDs(ctx, p, schema, c))
	require.Error(t, add("short"))
	prefix := strings.Repeat("x", 1024)
	require.NoError(t, add(prefix+"a"))
	require.NoError(t, add(prefix+"z"))
	var layout string
	require.NoError(t, p.QueryRowContext(ctx, `SELECT GROUP_CONCAT(CONCAT(sub_part,collation) ORDER BY seq_in_index)
		FROM information_schema.statistics WHERE table_schema=? AND table_name=? AND index_name='legacy_pair'`, schema, c.TableName).Scan(&layout))
	require.Equal(t, "5A,255D", layout)
	var count int
	for _, name := range []string{"legacy_pair", "legacy_unique"} {
		require.NoError(t, p.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" FORCE INDEX ("+name+") WHERE tenant='a' AND "+col+" IS NOT NULL").Scan(&count))
		require.Equal(t, 3, count)
	}
	check := func(values ...string) error {
		docs := make([]*types.Document, len(values))
		for i, v := range values {
			docs[i] = must.NotFail(types.NewDocument("_id", v))
		}
		ids := must.NotFail(LargeIDs(docs))
		require.Len(t, ids, len(values))
		return p.InTransaction(ctx, func(tx *fsql.Tx) error { return CheckLargeIDs(ctx, tx, schema, c.TableName, ids) })
	}
	require.NoError(t, check(prefix+"A", prefix+"b"))
	require.True(t, backends.ErrorCodeIs(check(prefix+"a"), backends.ErrorCodeInsertDuplicateID))
	require.True(t, backends.ErrorCodeIs(check(prefix+"b", prefix+"b"), backends.ErrorCodeInsertDuplicateID))
}

func TestLargeSecondaryUpgrade(t *testing.T) {
	if os.Getenv("TEST_MYSQL_URL") == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, p, schema := createDatabase(t, ctx)
	const name = "legacy"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: schema, Name: name})
	require.NoError(t, err)
	c, err := r.CollectionGet(ctx, schema, name)
	require.NoError(t, err)
	table := QuoteIdent(schema) + "." + QuoteIdent(c.TableName)
	col := QuoteIdent(SafeColumnName("value"))
	// A dropped index from an older release leaves a short generated column.
	_, err = p.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+col+" VARCHAR(255) AS (JSON_EXTRACT("+DefaultColumn+", '$.value')) VIRTUAL")
	require.NoError(t, err)
	require.NoError(t, r.IndexesCreate(ctx, schema, name, []IndexInfo{{Name: "value_1", Key: []IndexKeyPair{{Field: "value"}}}}))
	value := strings.Repeat("x", 8192)
	raw := must.NotFail(sjson.Marshal(must.NotFail(types.NewDocument("_id", "long", "value", value))))
	_, err = p.ExecContext(ctx, "INSERT INTO "+table+" ("+DefaultColumn+") VALUES (?)", raw)
	require.NoError(t, err)
	var got string
	require.NoError(t, p.QueryRowContext(ctx, "SELECT "+col+" FROM "+table).Scan(&got))
	require.Equal(t, string(must.NotFail(sjson.MarshalSingleValue(value))), got)
}

func TestManagedUniqueDigests(t *testing.T) {
	if os.Getenv("TEST_MYSQL_URL") == "" {
		t.Skip("requires MySQL")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	r, p, schema := createDatabase(t, ctx)
	const name = "digests"
	_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: schema, Name: name})
	require.NoError(t, err)
	c := must.NotFail(r.CollectionGet(ctx, schema, name))
	table := QuoteIdent(schema) + "." + QuoteIdent(c.TableName)
	doc := func(id string, value any) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "k", value))
	}
	for _, d := range []*types.Document{doc("a", "first"), doc("b", must.NotFail(types.NewArray("second", "third")))} {
		_, err = p.ExecContext(ctx, "INSERT INTO "+table+" ("+DefaultColumn+") VALUES (?)", must.NotFail(sjson.Marshal(d)))
		require.NoError(t, err)
	}
	spec := IndexInfo{Name: "candidate", Key: []IndexKeyPair{{Field: "k"}}}
	catalog := func() IndexInfo { return must.NotFail(r.ReadIndexCatalog(ctx, schema, name)).Indexes[1] }
	checkRemoved := func(col string) {
		var n int
		require.NoError(t, p.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=? AND table_name=? AND column_name IN (?,?)", schema, c.TableName, col, col+"_one").Scan(&n))
		require.Zero(t, n)
	}
	for _, direct := range []bool{false, true} {
		spec.Unique = direct
		require.NoError(t, r.IndexesCreate(ctx, schema, name, Indexes{spec}))
		if !direct {
			for _, on := range []bool{true, false, true} {
				before := catalog()
				_, err = r.ModifyIndex(ctx, schema, name, backends.IndexModification{Name: spec.Name, PrepareUnique: &on})
				require.NoError(t, err)
				if on {
					require.NotEmpty(t, catalog().UniqueDigest)
				} else {
					require.Empty(t, catalog().UniqueDigest)
					checkRemoved(before.UniqueDigest)
				}
			}
			_, err = r.ModifyIndex(ctx, schema, name, backends.IndexModification{Name: spec.Name, Unique: true})
			require.NoError(t, err)
		}
		require.NoError(t, r.initCollections(ctx, schema, p))
		idx := catalog()
		col := idx.UniqueDigest
		require.NotEmpty(t, col)
		var lengths string
		require.NoError(t, p.QueryRowContext(ctx, "SELECT GROUP_CONCAT(OCTET_LENGTH("+QuoteIdent(col)+") ORDER BY OCTET_LENGTH("+QuoteIdent(col)+")) FROM "+table).Scan(&lengths))
		require.Equal(t, "32,64", lengths)
		// Verify actual SQL filtering independently of the final BSON comparison.
		for value, want := range map[string]int{"first": 1, "third": 1, "other": 0} {
			probe := must.NotFail(HashIndexKeys(ctx, doc("new", value), Indexes{idx}))[0].([]byte)
			known := map[[32]byte]bool{[32]byte(probe): true}
			require.NoError(t, scanMultiDigests(QuoteIdent(col+"_one"), QuoteIdent(col), known, func(predicate string, args []any) error {
				var n int
				err := p.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE TRUE"+predicate, args...).Scan(&n)
				require.Equal(t, want, n)
				return err
			}))
		}
		check := func(value string) error {
			return p.InTransaction(ctx, func(tx *fsql.Tx) error {
				return ValidateManagedUniqueKeys(ctx, tx, schema, c.TableName, Indexes{idx}, []*types.Document{doc("new", value)}, nil)
			})
		}
		require.True(t, backends.ErrorCodeIs(check("third"), backends.ErrorCodeInsertDuplicateID))
		require.True(t, backends.ErrorCodeIs(check("first"), backends.ErrorCodeInsertDuplicateID))
		require.NoError(t, check("other"))
		// A matching fingerprint alone must never reject a different BSON key.
		digest := must.NotFail(HashIndexKeys(ctx, doc("new", "other"), Indexes{idx}))[0]
		_, err = p.ExecContext(ctx, "UPDATE "+table+" SET "+QuoteIdent(col)+"=? WHERE "+QuoteIdent(col+"_one")+" IS NOT NULL", digest)
		require.NoError(t, err)
		require.NoError(t, check("other"))
		_, err = p.ExecContext(ctx, "UPDATE "+table+" SET "+QuoteIdent(col)+"=NULL")
		require.NoError(t, err)
		require.True(t, backends.ErrorCodeIs(check("first"), backends.ErrorCodeInsertDuplicateID))
		require.NoError(t, r.IndexesDrop(ctx, schema, name, []string{spec.Name}))
		checkRemoved(col)
	}
}

func TestCollectionValidationMetadata(t *testing.T) {
	var decoded Collection
	for _, settings := range []backends.ValidationOptions{{Validator: `{"qty":{"$gt":0}}`, Level: "strict", Action: "warn"}, {}} {
		source := Collection{Name: "orders", TableName: "orders_1", CappedSize: 4096, CappedDocuments: 12, Validation: settings}
		encoded, err := source.Value()
		require.NoError(t, err)
		require.NoError(t, decoded.Scan(encoded))
		require.Equal(t, settings, decoded.Validation)
		require.Equal(t, source.CappedSize, decoded.CappedSize)
		require.Equal(t, source.CappedDocuments, decoded.CappedDocuments)
	}
	invalid := decoded.marshal()
	invalid.Set("validator", false)
	require.Error(t, decoded.unmarshal(invalid))
}
