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

package mysql

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/backends/testbackend"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestMySQLHashedIndexKeys(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, base)
	r, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName, name := testutil.DirectoryName(t), "hashed_items"
	c := newCollection(r, dbName, name)
	doc := func(id, key any) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "value", key))
	}
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("backfill", int32(7))}})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
		Name: "value_hash", Key: []backends.IndexKeyPair{{Field: "value", Hashed: true}},
	}}})
	require.NoError(t, err)
	meta, err := r.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	hashed := meta.HashedIndexes()
	require.Len(t, hashed, 1)
	db, err := r.DatabaseGetExisting(ctx, dbName)
	require.NoError(t, err)
	q := fmt.Sprintf("SELECT %s FROM %s.%s WHERE %s",
		metadata.QuoteIdent(hashed[0].HashedColumn()), metadata.QuoteIdent(dbName), metadata.QuoteIdent(meta.TableName), idEquals())
	verify := func(id, literal string, value any) {
		t.Helper()
		var hash int64
		require.NoError(t, db.QueryRowContext(ctx, q, literal, literal).Scan(&hash), id)
		require.Equal(t, must.NotFail(bson.HashedIndexKey(value)), hash)
	}
	t.Run("Union", func(t *testing.T) {
		_, err := c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "other_hash", Key: []backends.IndexKeyPair{{Field: "other", Hashed: true}},
		}}})
		require.NoError(t, err)
		current, err := r.CollectionGet(ctx, dbName, name)
		require.NoError(t, err)
		branches := must.NotFail(types.NewArray(must.NotFail(types.NewDocument("value", int32(7))), must.NotFail(types.NewDocument("other", "key"))))
		params := &backends.QueryParams{Filter: must.NotFail(types.NewDocument("$or", branches))}
		query, fallback, err := (&collection{r: r, dbName: dbName, name: name}).selectQuery(current, params)
		require.NoError(t, err)
		require.Len(t, query.unionIndexes, 2)
		require.Contains(t, query.sql, " OR ")
		for _, index := range current.HashedIndexes() {
			require.Contains(t, query.sql, index.HashedColumn())
			require.NotContains(t, fallback.sql, index.HashedColumn())
		}
		_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{"other_hash"}})
		require.NoError(t, err)
		// The same predicate must fall back while the ordinary index is absent.
		selectMixed := func() selectStatement {
			current, err := r.CollectionGet(ctx, dbName, name)
			require.NoError(t, err)
			q, _, err := (&collection{r: r, dbName: dbName, name: name}).selectQuery(current, params)
			require.NoError(t, err)
			return q
		}
		require.Empty(t, selectMixed().unionIndexes)
		_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "other_lookup", Key: []backends.IndexKeyPair{{Field: "other"}},
		}}})
		require.NoError(t, err)
		mixed := selectMixed()
		require.Len(t, mixed.unionIndexes, 2)
		require.Contains(t, mixed.sql, hashed[0].HashedColumn())
		require.Contains(t, mixed.sql, metadata.SafeColumnName("other"))
		params.Filter = must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(must.NotFail(types.NewDocument("value", int32(7))), must.NotFail(types.NewDocument("other", int64(42)))))))
		numeric := selectMixed()
		require.Len(t, numeric.unionIndexes, 2)
		require.Contains(t, numeric.sql, "'decimal'")
		require.Contains(t, numeric.sql, "LIKE '[%'")
		limit := must.NotFail(types.NewDocument("$gte", int32(4), "$lt", int32(6)))
		params.Filter = must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(must.NotFail(types.NewDocument("value", int32(7))), must.NotFail(types.NewDocument("other", limit))))))
		ranged := selectMixed()
		require.Len(t, ranged.unionIndexes, 2)
		require.Contains(t, ranged.sql, "+ 0e0) >= ?")
		require.Contains(t, ranged.sql, "+ 0e0) <= ?")
		require.Contains(t, ranged.sql, "LIKE '[%'")
		limit.Set("$gte", "abc")
		limit.Set("$lt", "xyz")
		textRange := selectMixed()
		require.Len(t, textRange.unionIndexes, 2)
		require.Contains(t, textRange.sql, "AS BINARY) >= ?")
		require.Contains(t, textRange.sql, "AS BINARY) <= ?")
		_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{"other_lookup"}})
		require.NoError(t, err)
		_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
			Name: "nested_lookup", Key: []backends.IndexKeyPair{{Field: "nested.key"}},
		}}})
		require.NoError(t, err)
		params.Filter = must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(must.NotFail(types.NewDocument("value", int32(7))), must.NotFail(types.NewDocument("nested.key", "abc"))))))
		dotted := selectMixed()
		require.Len(t, dotted.unionIndexes, 2)
		require.Contains(t, dotted.sql, metadata.QuoteIdent(metadata.SafeColumnName("nested.key"))+" IS NULL")
		_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{"nested_lookup"}})
		require.NoError(t, err)
	})
	verify("backfill", `"backfill"`, int32(7))
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc("new", int64(9))}})
	require.NoError(t, err)
	verify("insert", `"new"`, int64(9))
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc("new", 3.5)}})
	require.NoError(t, err)
	verify("update", `"new"`, 3.5)
	_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc("new", types.MakeArray(0))}})
	var commandErr *handlererrors.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrHashedIndexArray, commandErr.Code())
	verify("rolled-back update", `"new"`, 3.5)

	docs := make([]*types.Document, 256)
	for i := range docs {
		docs[i] = doc(fmt.Sprintf("candidate-%d", i), int32(100+i))
		docs[i].Set("tenant", fmt.Sprintf("tenant-%d", i))
	}
	numericTenant := doc("numeric-tenant", int32(777))
	const large = int64(9223372036854774784)
	numericTenant.Set("tenant", float64(large))
	decimalTenant := doc("decimal-tenant", int32(778))
	decimalTenant.Set("tenant", must.NotFail(primitive.ParseDecimal128("-42.000")))
	docs = append(docs, numericTenant, decimalTenant)
	date := time.UnixMilli(-1234).UTC()
	stamp := types.Timestamp(1<<63 + 7)
	bin := types.Binary{Subtype: 0x80, B: []byte{1, 2, 3}}
	typedTenants := []any{date, stamp, bin, types.Binary{Subtype: 0x80}}
	for i, tenant := range typedTenants {
		d := doc(fmt.Sprintf("typed-tenant-%d", i), int32(888+i))
		d.Set("tenant", tenant)
		docs = append(docs, d)
	}
	_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)
	explain := func(filter *types.Document, keys ...string) {
		t.Helper()
		meta, err := r.CollectionGet(ctx, dbName, name)
		require.NoError(t, err)
		index := meta.HashedIndexes()[0]
		query, fallback, err := (&collection{r: r, dbName: dbName, name: name}).selectQuery(meta, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)
		require.Contains(t, query.sql, metadata.QuoteIdent(index.HashedColumn()))
		require.NotContains(t, fallback.sql, metadata.QuoteIdent(index.HashedColumn()))
		var plan string
		require.NoError(t, db.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+query.sql, query.args...).Scan(&plan))
		// MySQL JSON EXPLAIN v2 renamed the selected index and its key parts.
		require.Regexp(t, `"(?:key|index_name)"\s*:\s*"`+regexp.QuoteMeta(index.Index)+`"`, plan)
		keyParts := regexp.MustCompile(`"(?:used_key_parts|key_columns)"\s*:\s*\[([^]]*)\]`).FindStringSubmatch(plan)
		require.Len(t, keyParts, 2, plan)
		require.Contains(t, keyParts[1], index.HashedColumn(), plan)
		for _, key := range keys {
			require.Contains(t, keyParts[1], key, plan)
		}
	}
	explain(must.NotFail(types.NewDocument("value", int64(200))), hashed[0].HashedColumn())

	_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{"value_hash"}})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
		Name: "tenant_hash", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "value", Hashed: true}},
	}}})
	require.NoError(t, err)
	explain(must.NotFail(types.NewDocument("tenant", "tenant-100", "value", int64(200))), metadata.SafeColumnName("tenant"))
	numericFilter := must.NotFail(types.NewDocument("tenant", large, "value", int32(777)))
	explain(numericFilter, metadata.SafeColumnName("tenant"))
	numeric, err := c.Query(ctx, &backends.QueryParams{Filter: numericFilter})
	require.NoError(t, err)
	_, numericDoc, err := numeric.Iter.Next()
	numeric.Iter.Close()
	require.NoError(t, err)
	require.Equal(t, "numeric-tenant", must.NotFail(numericDoc.Get("_id")))

	decimalFilter := must.NotFail(types.NewDocument("tenant", int32(-42), "value", int32(778)))
	decimal, err := c.Query(ctx, &backends.QueryParams{Filter: decimalFilter})
	require.NoError(t, err)
	_, decimalDoc, err := decimal.Iter.Next()
	decimal.Iter.Close()
	require.NoError(t, err)
	require.Equal(t, "decimal-tenant", must.NotFail(decimalDoc.Get("_id")))
	for i, tenant := range typedTenants {
		filter := must.NotFail(types.NewDocument("tenant", tenant, "value", int32(888+i)))
		explain(filter, metadata.SafeColumnName("tenant"))
		result, err := c.Query(ctx, &backends.QueryParams{Filter: filter})
		require.NoError(t, err)
		_, match, err := result.Iter.Next()
		result.Iter.Close()
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("typed-tenant-%d", i), must.NotFail(match.Get("_id")))
	}

	result, err := c.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("tenant", "tenant-100", "value", int64(200)))})
	require.NoError(t, err)
	defer result.Iter.Close()

	// Another registry can retain an earlier view of the collection catalog.
	stale, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
	require.NoError(t, err)
	t.Cleanup(stale.Close)
	oldMeta, err := stale.CollectionGet(ctx, dbName, name)
	require.NoError(t, err)
	require.Len(t, oldMeta.HashedIndexes(), 1)

	drop := &backends.DropIndexesParams{Indexes: []string{"tenant_hash"}}
	wait, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	_, err = c.DropIndexes(wait, drop)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	result.Iter.Close()
	_, err = c.DropIndexes(ctx, drop)
	require.NoError(t, err)

	staleCollection := newCollection(stale, dbName, name)
	result, err = staleCollection.Query(ctx, &backends.QueryParams{Filter: must.NotFail(types.NewDocument("tenant", "tenant-100", "value", int64(200)))})
	require.NoError(t, err)
	defer result.Iter.Close()
	_, candidate, err := result.Iter.Next()
	require.NoError(t, err)
	require.NotNil(t, candidate)
}

func TestMySQLSearchIndexCatalogDrop(t *testing.T) {
	t.Parallel()
	baseURI := os.Getenv("TEST_MYSQL_URL")
	if baseURI == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, baseURI)
	b := must.NotFail(NewBackend(&NewBackendParams{
		URI: uri, L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")),
	}))
	t.Cleanup(b.Close)
	db := must.NotFail(b.Database("vector_catalog"))
	catalog := must.NotFail(backends.SearchIndexCatalog(db))
	create := func(name string) string {
		t.Helper()
		require.NoError(t, db.CreateCollection(ctx, &backends.CreateCollectionParams{Name: name}))
		result := must.NotFail(db.ListCollections(ctx, &backends.ListCollectionsParams{Name: name}))
		require.Len(t, result.Collections, 1)
		return result.Collections[0].UUID
	}
	record := func(owner string) *types.Document {
		return must.NotFail(types.NewDocument("_id", owner+"/index", "owner", owner))
	}
	first, retained := create("first"), create("retained")
	_, err := catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first), record(retained)}})
	require.NoError(t, err)
	peer := must.NotFail(NewBackend(&NewBackendParams{
		URI: uri, L: testutil.Logger(t), P: must.NotFail(state.NewProvider("")),
	}))
	t.Cleanup(peer.Close)
	peerDB := must.NotFail(peer.Database("vector_catalog"))
	peerCatalog := must.NotFail(backends.SearchIndexCatalog(peerDB))
	testbackend.SearchIndexPublication(t, ctx, retained, catalog, peerCatalog)
	require.NoError(t, db.DropCollection(ctx, &backends.DropCollectionParams{Name: "first"}))
	require.NotEqual(t, first, create("first"))

	_, err = catalog.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{record(first)}})
	require.ErrorContains(t, err, "Search index collection no longer exists")

	query := must.NotFail(catalog.Query(ctx, &backends.QueryParams{}))
	defer query.Iter.Close()
	_, remaining, err := query.Iter.Next()
	require.NoError(t, err)
	require.Equal(t, retained, must.NotFail(remaining.Get("owner")))
	_, _, err = query.Iter.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
}

func TestMySQLSparseMembership(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("requires a MySQL test server")
	}
	for i, field := range []string{"key", "ää漢🚀", "a'b", "a\"b", "a\\b", "a\nb"} {
		t.Run(fmt.Sprintf("field%d", i), func(t *testing.T) {
			ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
			uri := testutil.TestMySQLURI(t, ctx, base)
			r, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
			require.NoError(t, err)
			t.Cleanup(r.Close)
			dbName, name := testutil.DirectoryName(t), "sparse_items"
			c := newCollection(r, dbName, name)
			missing := must.NotFail(types.NewDocument("_id", "absent"))
			present := must.NotFail(types.NewDocument("_id", "present", field, types.Null))
			_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{missing, present}})
			require.NoError(t, err)
			_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{
				Name: "key_sparse", Sparse: true, Unique: true, Key: []backends.IndexKeyPair{{Field: field}},
			}}})
			require.NoError(t, err)
			meta, err := r.ReadIndexCatalog(ctx, dbName, name)
			require.NoError(t, err)
			var sparse metadata.IndexInfo
			for _, index := range meta.Indexes {
				if index.Name == "key_sparse" {
					sparse = index
				}
			}
			require.NotEmpty(t, sparse.SparseColumn)
			db, err := r.DatabaseGetExisting(ctx, dbName)
			require.NoError(t, err)
			q := fmt.Sprintf("SELECT COUNT(*) FROM %s.%s FORCE INDEX (%s) WHERE %s = 1", metadata.QuoteIdent(dbName), metadata.QuoteIdent(meta.TableName), metadata.QuoteIdent(sparse.Index), metadata.QuoteIdent(sparse.SparseColumn))
			digest := metadata.QuoteIdent(sparse.HashedColumn())
			check := func(want int) {
				t.Helper()
				var n int
				require.NoError(t, db.QueryRowContext(ctx, q).Scan(&n))
				require.Equal(t, want, n)
				require.NoError(t, db.QueryRowContext(ctx, q+" AND "+digest+" IS NOT NULL").Scan(&n))
				require.Equal(t, want, n)
			}
			check(1)
			missing = missing.DeepCopy()
			missing.Set(field, int32(42))
			_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{missing}})
			require.NoError(t, err)
			check(2)
			present = present.DeepCopy()
			present.Remove(field)
			_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{present}})
			require.NoError(t, err)
			check(1)
			array := must.NotFail(types.NewDocument("_id", "array", field, must.NotFail(types.NewArray(int32(6), int32(7)))))
			_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{array}})
			require.NoError(t, err)
			var multi int
			require.NoError(t, db.QueryRowContext(ctx, q+" AND OCTET_LENGTH("+digest+") = 64").Scan(&multi))
			require.Equal(t, 1, multi)
			for _, value := range []int64{42, 7} {
				duplicate := must.NotFail(types.NewDocument("_id", "duplicate", field, value))
				_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{duplicate}})
				require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)
			}
			// Replacing the array releases its old keys and claims all new ones.
			changed := array.DeepCopy()
			changed.Set(field, must.NotFail(types.NewArray(int32(8), int32(9))))
			_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{changed}})
			require.NoError(t, err)
			_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{must.NotFail(types.NewDocument("_id", "collision", field, int64(9)))}})
			require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)
			_, err = c.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{array}})
			require.NoError(t, err)
			if field == "key" {
				makeBatch := func(last int64) []*types.Document {
					batch := make([]*types.Document, 2049)
					for j := range batch {
						batch[j] = must.NotFail(types.NewDocument("_id", fmt.Sprintf("batch-%d", j), field, int32(100+j)))
					}
					batch[len(batch)-1].Set(field, last)
					return batch
				}
				for _, conflict := range []int64{7, 42, 100} {
					batch := makeBatch(conflict)
					_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: batch})
					require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)
				}
				batch := makeBatch(2148)
				_, err = c.InsertAll(ctx, &backends.InsertAllParams{Docs: batch})
				require.NoError(t, err)
				var total int
				require.NoError(t, db.QueryRowContext(ctx, q).Scan(&total))
				require.Equal(t, len(batch)+2, total)
			}
			_, err = c.DropIndexes(ctx, &backends.DropIndexesParams{Indexes: []string{sparse.Name}})
			require.NoError(t, err)
			var count int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=? AND table_name=? AND column_name IN (?,?,?)", dbName, meta.TableName, sparse.SparseColumn, sparse.HashedColumn(), sparse.HashedColumn()+"_one").Scan(&count))
			require.Zero(t, count)
		})
	}
}

func TestMySQLUniqueRestart(t *testing.T) {
	base := os.Getenv("TEST_MYSQL_URL")
	if base == "" {
		t.Skip("requires a MySQL test server")
	}
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestMySQLURI(t, ctx, base)
	open := func() backends.Collection {
		r, err := metadata.NewRegistry(uri, testutil.Logger(t), must.NotFail(state.NewProvider("")))
		require.NoError(t, err)
		t.Cleanup(r.Close)
		return newCollection(r, testutil.DirectoryName(t), "accounts")
	}
	doc := func(id int32, active bool) *types.Document {
		return must.NotFail(types.NewDocument("_id", id, "active", active, "alias", "shared"))
	}
	c := open()
	_, err := c.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc(1, true), doc(2, true), doc(3, false)}})
	require.NoError(t, err)
	_, err = c.CreateIndexes(ctx, &backends.CreateIndexesParams{Indexes: []backends.IndexInfo{{Name: "alias", Key: []backends.IndexKeyPair{{Field: "alias"}}, PartialFilterExpression: must.NotFail(types.NewDocument("active", true))}}})
	require.NoError(t, err)
	prepare := true
	edit := backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "alias"}, PrepareUnique: &prepare}
	_, err = backends.ModifyIndex(ctx, c, edit)
	require.NoError(t, err)
	second := open()
	_, err = second.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc(1, true), doc(2, true)}})
	require.NoError(t, err)
	_, err = second.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc(1, true), doc(3, true)}})
	require.Error(t, err)
	_, err = second.UpdateAll(ctx, &backends.UpdateAllParams{Docs: []*types.Document{doc(2, false)}})
	require.NoError(t, err)
	edit.PrepareUnique = nil
	edit.Unique = true
	result, err := backends.ModifyIndex(ctx, second, edit)
	require.NoError(t, err)
	require.True(t, result.Unique)
	for _, client := range []backends.Collection{c, open()} {
		_, err = client.InsertAll(ctx, &backends.InsertAllParams{Docs: []*types.Document{doc(4, true)}})
		require.True(t, backends.ErrorCodeIs(err, backends.ErrorCodeInsertDuplicateID), "%v", err)
	}
}
