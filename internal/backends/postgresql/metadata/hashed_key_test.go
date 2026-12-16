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
	"math"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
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
			raw := must.NotFail(sjson.Marshal(doc))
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
