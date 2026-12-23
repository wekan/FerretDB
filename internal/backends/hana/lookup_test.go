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
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
)

const lookupKey = "a'$b"

func lookupData() ([]*types.Document, *backends.QueryParams) {
	doc := func(k string, v any) *types.Document { return must.NotFail(types.NewDocument(k, v)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	var docs []*types.Document
	for i, v := range []any{doc("code", lookupKey), doc("code", arr(lookupKey)), arr(doc("code", lookupKey)), doc("code", int64(1)), doc("code", "miss")} {
		docs = append(docs, must.NotFail(types.NewDocument("_id", int32(i), "meta", v)))
	}
	return docs, &backends.QueryParams{Lookup: true, Filter: doc("meta.code", doc("$in", arr(lookupKey, int32(1))))}
}

func TestHANADottedLookup(t *testing.T) {
	docs, p := lookupData()
	c := collection{database: "db", name: "items"}
	q, args, err := c.readQuery(p)
	require.NoError(t, err)
	require.Equal(t, []any{"a'_$b"}, args)
	require.NotContains(t, q, lookupKey)
	require.Contains(t, q, " = 'decimal'")
	matches := candidateMatcher(t, q, args)
	for i, doc := range docs {
		require.Equal(t, i != 4, matches(doc))
	}
	where, args := candidateCondition("items", "meta.parts.id", types.ObjectID{1})
	require.Contains(t, where, `"meta"."parts"."id" = ?`)
	require.Equal(t, []any{"010000000000000000000000"}, args)
	where, args = candidateCondition("items", "meta.active", false)
	require.Contains(t, where, `"t" = 'bool'`)
	require.Empty(t, args)
	for _, field := range []string{"a.0.b", "a..b", `a."b`, "items.code", "a.$b"} {
		where, args := candidateCondition("items", field, "key")
		require.Empty(t, where)
		require.Empty(t, args)
	}
	mixed := must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("ok", types.Null))))
	where, args = candidateCondition("items", "a.b", mixed)
	require.Empty(t, where)
	require.Empty(t, args)
}

func TestHANADottedLookupLive(t *testing.T) {
	raw, err := sql.Open("hdb", testutil.TestHanaURI(t))
	require.NoError(t, err)
	db := fsql.WrapDB(raw, "hana", testutil.Logger(t))
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	schema := "lookup_" + uuid.NewString()
	require.NoError(t, createDatabase(t.Context(), db, schema))
	t.Cleanup(func() { _, err := dropDatabase(context.Background(), db, schema); require.NoError(t, err) })
	require.NoError(t, createCollection(t.Context(), db, schema, "items"))
	c := collection{hdb: db, database: schema, name: "items"}
	docs, p := lookupData()
	for i, doc := range docs {
		tenant := "west"
		if i == 0 {
			tenant = "east"
		}
		doc.Set("tenant", tenant)
	}
	_, err = c.InsertAll(t.Context(), &backends.InsertAllParams{Docs: docs})
	require.NoError(t, err)
	readIDs := func() []any {
		t.Helper()
		result, err := c.Query(t.Context(), p)
		require.NoError(t, err)
		got, err := iterator.ConsumeValues(result.Iter)
		require.NoError(t, err)
		var ids []any
		for _, doc := range got {
			ids = append(ids, must.NotFail(doc.Get("_id")))
		}
		return ids
	}
	require.ElementsMatch(t, []any{int32(0), int32(1), int32(2), int32(3)}, readIDs())
	p.Lookup = false
	p.VectorPrefilter = true
	p.Filter.Set("tenant", "west")
	require.ElementsMatch(t, []any{int32(1), int32(2), int32(3)}, readIDs())
}

func TestHANAVectorPrefilter(t *testing.T) {
	docs, p := lookupData()
	p.Lookup = false
	p.VectorPrefilter = true
	p.Filter.Set("tenant", "west")
	p.Filter.Set("unhandled", must.NotFail(types.NewDocument("$gt", int32(2))))
	c := collection{database: "db", name: "items"}
	q, args, err := c.readQuery(p)
	require.NoError(t, err)
	require.Equal(t, []any{"a'_$b", "west"}, args)
	require.NotContains(t, q, "unhandled")
	matches := candidateMatcher(t, q, args)
	for i, doc := range docs {
		for _, tenant := range []any{"west", "east", must.NotFail(types.NewArray("west"))} {
			doc.Set("tenant", tenant)
			require.Equal(t, i != 4 && tenant != "east", matches(doc))
		}
	}
	p.Filter = must.NotFail(types.NewDocument("meta.0.code", "x"))
	q, args, err = c.readQuery(p)
	require.NoError(t, err)
	require.Equal(t, prepareSelectClause("db", "items"), q)
	require.Empty(t, args)
}

// Exercise the generated predicate on stored documents using SQLite JSON accessors.
func candidateMatcher(t *testing.T, q string, args []any) func(*types.Document) bool {
	t.Helper()
	_, where, found := strings.Cut(q, " WHERE ")
	require.True(t, found)
	where = strings.NewReplacer(
		`"_$s"."p"."meta"."_$s"."p"."code"."t"`, `json_extract(doc,'$."_$s".p.meta."_$s".p.code.t')`,
		`"meta"."code"`, `json_extract(doc,'$.meta.code')`,
		`"_$s"."p"."tenant"."t"`, `json_extract(doc,'$."_$s".p.tenant.t')`,
		`"tenant"`, `json_extract(doc,'$.tenant')`,
		"IS UNSET", "IS NULL").Replace(where)
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return func(doc *types.Document) bool {
		t.Helper()
		data, err := marshalHana(doc)
		require.NoError(t, err)
		var count int
		require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM (SELECT ? AS doc) WHERE "+where, append([]any{string(data)}, args...)...).Scan(&count))
		return count == 1
	}
}
