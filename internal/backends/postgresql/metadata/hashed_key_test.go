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

// Package metadata provides access to databases and collections information.
package metadata

import (
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/clientconn/conninfo"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

func TestPostgreSQLHashedKey(t *testing.T) {
	t.Parallel()
	base := os.Getenv("TEST_POSTGRESQL_URL")
	if base == "" {
		t.Skip("TEST_POSTGRESQL_URL is required")
	}
	ctx := testutil.Ctx(t)
	uri := testutil.TestPostgreSQLURI(t, ctx, base)
	conn, err := pgx.Connect(ctx, uri)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(ctx) })
	for _, statement := range hashedKeyFunctions("public") {
		_, err = conn.Exec(ctx, statement)
		require.NoError(t, err)
	}

	nested := must.NotFail(types.NewDocument("z", must.NotFail(types.NewArray(true, int32(7), types.Null)), "a", "é"))
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"Missing", nil},
		{"Null", types.Null},
		{"Int", int32(7)},
		{"Long", int64(math.MinInt64)},
		{"Fraction", 7.9},
		{"Subnormal", math.SmallestNonzeroFloat64},
		{"OverflowBoundary", float64(1 << 63)},
		{"Undefined", types.UndefinedType{}},
		{"DecimalEvenTie", must.NotFail(primitive.ParseDecimal128("8.5"))},
		{"DecimalOddTie", must.NotFail(primitive.ParseDecimal128("7.5"))},
		{"DecimalNegativeTie", must.NotFail(primitive.ParseDecimal128("-7.5"))},
		{"DecimalOverflow", must.NotFail(primitive.ParseDecimal128("1e6144"))},
		{"DecimalMinLong", must.NotFail(primitive.ParseDecimal128("-9223372036854775808"))},
		{"DecimalNaN", must.NotFail(primitive.ParseDecimal128("NaN"))},
		{"DecimalInfinity", must.NotFail(primitive.ParseDecimal128("Infinity"))},
		{"NaN", math.NaN()},
		{"Infinity", math.Inf(1)},
		{"EmptyDoc", types.MakeDocument(0)},
		{"Nested", nested},
		{"String", "é"},
		{"EmbeddedNUL", "a\x00b"},
		{"SymbolNUL", types.Symbol("a\x00b")},
		{"CodeNUL", types.JavaScript("a\x00b")},
		{"ScopeNUL", types.CodeWithScope{Code: "a\x00b", Scope: must.NotFail(types.NewDocument("v", "a\x00b"))}},
		{"NamespaceNUL", types.DBPointer{Namespace: "a\x00b"}},
		{"Symbol", types.Symbol("é")},
		{"MinKey", types.MinKeyType{}},
		{"MaxKey", types.MaxKeyType{}},
		{"JavaScript", types.JavaScript("return amount")},
		{"CodeWithScope", types.CodeWithScope{Code: "return amount", Scope: nested}},
		{"DBPointer", types.DBPointer{Namespace: "élan.items", ID: types.ObjectID{1, 2}}},
		{"Bool", true},
		{"Date", time.UnixMilli(-1).UTC()},
		{"Timestamp", types.Timestamp(math.MaxUint64)},
		{"ObjectID", types.ObjectID{1, 2}},
		{"Binary", types.Binary{Subtype: 0x80, B: []byte{1, 2, 3}}},
		{"LegacyBinary", types.Binary{Subtype: 2, B: []byte{3, 0, 0, 0, 1, 2, 3}}},
		{"Regex", types.Regex{Pattern: "a+", Options: "i"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := types.MakeDocument(1)
			if tc.value != nil {
				doc.Set("value", tc.value)
			}
			raw := must.NotFail(sjson.MarshalJSONB(doc))
			var got int64
			err := conn.QueryRow(ctx, "SELECT public._ferretdb_hashed_key($1::jsonb, ARRAY[ARRAY['value']])", raw).Scan(&got)
			require.NoError(t, err)
			require.Equal(t, must.NotFail(bson.HashedIndexKey(tc.value)), got)
		})
	}

	_, err = conn.Exec(ctx, "CREATE TABLE docs (value jsonb)")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE INDEX docs_hash ON docs (public._ferretdb_hashed_key(value, ARRAY[ARRAY['nested','value'], ARRAY['tenant',NULL]]))")
	require.NoError(t, err)
	doc := must.NotFail(types.NewDocument("nested", must.NotFail(types.NewDocument("value", int32(7))), "tenant", "org"))
	_, err = conn.Exec(ctx, "INSERT INTO docs VALUES ($1)", must.NotFail(sjson.Marshal(doc)))
	require.NoError(t, err)
	doc.Set("tenant", must.NotFail(types.NewArray("org")))
	_, err = conn.Exec(ctx, "INSERT INTO docs VALUES ($1)", must.NotFail(sjson.Marshal(doc)))
	require.ErrorContains(t, err, "hashed indexes do not currently support array values")
}

func TestHashedIndexMetadata(t *testing.T) {
	t.Parallel()
	original := Indexes{{
		Name: "tenant_hash", PgIndex: "physical_hash",
		Key: []IndexKeyPair{{Field: "tenant"}, {Field: "account.id", Hashed: true}, {Field: "rank", Descending: true}},
	}}
	var decoded Indexes
	require.NoError(t, decoded.unmarshal(original.marshal()))
	require.Equal(t, original, decoded)
}

func TestPostgreSQLHashedKeyUpgrade(t *testing.T) {
	t.Parallel()
	ctx := conninfo.Ctx(testutil.Ctx(t), conninfo.New())
	uri := testutil.TestPostgreSQLURI(t, ctx, os.Getenv("TEST_POSTGRESQL_URL"))
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	registry, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(func() {
		if registry != nil {
			registry.Close()
		}
	})

	const db, name = "hash_upgrade", "items"
	_, err = registry.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name})
	require.NoError(t, err)
	keys := []IndexKeyPair{{Field: "value", Hashed: true}}
	require.NoError(t, registry.IndexesCreate(ctx, db, name, []IndexInfo{{Name: "value_hashed", Key: keys}}))
	coll, err := registry.CollectionGet(ctx, db, name)
	require.NoError(t, err)
	pool, err := registry.getPool(ctx)
	require.NoError(t, err)
	modern := hashedKeyFunctions(db)[1]
	head, tail, found := strings.Cut(modern, "\tWHEN 'undefined' THEN")
	require.True(t, found)
	_, tail, found = strings.Cut(tail, "\tWHEN 'string', 'symbol', 'javascript' THEN")
	require.True(t, found)
	legacy := head + "\tWHEN 'string' THEN" + tail
	for _, kind := range []string{"minKey", "maxKey"} {
		before, after, found := strings.Cut(legacy, "\tWHEN '"+kind+"' THEN")
		require.True(t, found)
		_, after, found = strings.Cut(after, "\n")
		require.True(t, found)
		legacy = before + after
	}
	_, err = pool.Exec(ctx, legacy)
	require.NoError(t, err)

	table := pgx.Identifier{db, coll.TableName}.Sanitize()
	insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES ($1)", table, DefaultColumn)
	doc := func(id int32, value any) []byte {
		return must.NotFail(sjson.Marshal(must.NotFail(types.NewDocument("_id", id, "value", value))))
	}
	_, err = pool.Exec(ctx, insert, doc(1, int32(7)))
	require.NoError(t, err)
	decimal := must.NotFail(primitive.ParseDecimal128("7.5"))
	_, err = pool.Exec(ctx, insert, doc(2, decimal))
	require.ErrorContains(t, err, "Unsupported BSON index key type: decimal")
	registry.Close()
	registry = nil

	registry, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	pool, err = registry.getPool(ctx)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, insert, doc(2, decimal))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, insert, doc(3, types.UndefinedType{}))
	require.NoError(t, err)
	legacyKeys := []any{types.MinKeyType{}, types.MaxKeyType{}, types.Symbol("upgraded")}
	for i, value := range legacyKeys {
		_, err = pool.Exec(ctx, insert, doc(int32(i+4), value))
		require.NoError(t, err)
	}
	query := fmt.Sprintf("SELECT count(*) FROM %s WHERE %s = $1", table, HashedIndexExpr(db, "value", keys))
	for _, value := range append([]any{int32(7), decimal, types.UndefinedType{}}, legacyKeys...) {
		var n int
		err := pool.QueryRow(ctx, query, must.NotFail(bson.HashedIndexKey(value))).Scan(&n)
		require.NoError(t, err)
		require.Equal(t, 1, n)
	}

	// Older schemas can have a current encoder but a stale path extractor.
	oldExtractor := strings.Replace(hashedKeyFunctions(db)[2], "Found array at path:", "Legacy path:", 1)
	_, err = pool.Exec(ctx, oldExtractor)
	require.NoError(t, err)
	invalid := doc(7, must.NotFail(types.NewArray(int32(1))))
	_, err = pool.Exec(ctx, insert, invalid)
	require.ErrorContains(t, err, "Legacy path: value")
	registry.Close()
	registry = nil
	registry, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	pool, err = registry.getPool(ctx)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, insert, invalid)
	require.ErrorContains(t, err, "Found array at path: value")
}
