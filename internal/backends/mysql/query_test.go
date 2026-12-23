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
	"database/sql"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// The comment is the one piece of client text written into SQL rather than bound,
// so it is neutralised by sqlguard.SafeComment: `*/` cannot end the block early,
// `/*` cannot open a nested one, and `--` cannot start a line comment if the block
// ever does end early. That is why the expectations below carry "* /" and "- -".
func TestPrepareSelectClause(t *testing.T) {
	t.Parallel()
	schema := "schema"
	table := "table"
	comment := "*/ 1; DROP SCHEMA " + schema + " CASCADE -- "

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		capped        bool
		onlyRecordIDs bool

		expectQuery string
	}{
		"CappedRecordID": {
			capped:        true,
			onlyRecordIDs: true,
			expectQuery: fmt.Sprintf(
				"SELECT %s %s FROM `%s`.`%s`",
				"/* * / 1; DROP SCHEMA "+schema+" CASCADE - -  */",
				metadata.RecordIDColumn,
				schema,
				table,
			),
		},
		"Capped": {
			capped: true,
			expectQuery: fmt.Sprintf(
				"SELECT %s %s, %s FROM `%s`.`%s`",
				"/* * / 1; DROP SCHEMA "+schema+" CASCADE - -  */",
				metadata.RecordIDColumn,
				metadata.DefaultColumn,
				schema,
				table,
			),
		},
		"FullRecord": {
			expectQuery: fmt.Sprintf(
				"SELECT %s %s FROM `%s`.`%s`",
				"/* * / 1; DROP SCHEMA "+schema+" CASCADE - -  */",
				metadata.DefaultColumn,
				schema,
				table,
			),
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			query := prepareSelectClause(&selectParams{
				Schema:        schema,
				Table:         table,
				Comment:       comment,
				Capped:        tc.capped,
				OnlyRecordIDs: tc.onlyRecordIDs,
			})

			assert.Equal(t, tc.expectQuery, query)
		})
	}
}

func TestPrepareWhereClause(t *testing.T) {
	t.Parallel()
	objectID := types.ObjectID{0x62, 0x56, 0xc5, 0xba, 0x0b, 0xad, 0xc0, 0xff, 0xee, 0xff, 0xff, 0xff}

	// WHERE clauses occurring frequently in tests
	// The path is BOUND, through JSON_EXTRACT: `col->$.?` is a MySQL syntax error
	// (the `->` operator wants a literal path), which is what made every filtered
	// query answer "Error 1064 (42000)".
	whereContain := " WHERE JSON_CONTAINS(JSON_EXTRACT(_ferretdb_sjson, ?), JSON_EXTRACT(?, '$'), '$')"
	whereGt := " WHERE JSON_EXTRACT(_ferretdb_sjson, ?) > ?"
	whereNotEq := ` WHERE NOT COALESCE( JSON_CONTAINS(JSON_EXTRACT(_ferretdb_sjson, ?), JSON_EXTRACT(?, '$'), '$') AND ` +
		`JSON_UNQUOTE(JSON_EXTRACT(_ferretdb_sjson, ?)) = ?, FALSE )`

	for name, tc := range map[string]struct {
		filter   *types.Document
		expected string
		skip     string
		args     []any // if empty, check is disabled
	}{
		"IDObjectID": {
			filter:   must.NotFail(types.NewDocument("_id", objectID)),
			expected: whereContain,
		},
		"IDString": {
			filter:   must.NotFail(types.NewDocument("_id", "foo")),
			expected: whereContain,
		},
		"IDBool": {
			filter:   must.NotFail(types.NewDocument("_id", "foo")),
			expected: whereContain,
		},
		"IDDotNotation": {
			filter:   must.NotFail(types.NewDocument("_id.doc", "foo")),
			expected: ` WHERE ((JSON_CONTAINS(JSON_EXTRACT(_ferretdb_sjson, ?), JSON_EXTRACT(?, '$'), '$')) OR JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) = 'ARRAY')`,
			args:     []any{`$."_id"."doc"`, `"foo"`, `$."_id"`},
		},

		"DotNotation": {
			filter:   must.NotFail(types.NewDocument("v.doc", "foo")),
			expected: ` WHERE ((JSON_CONTAINS(JSON_EXTRACT(_ferretdb_sjson, ?), JSON_EXTRACT(?, '$'), '$')) OR JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) = 'ARRAY')`,
			args:     []any{`$."v"."doc"`, `"foo"`, `$."v"`},
		},
		"DotNotationArrayIndex": {
			filter: must.NotFail(types.NewDocument("v.arr.0", "foo")),
		},

		// Numeric / date / Timestamp range pushdown, guarded by JSON_TYPE so a
		// non-number value can never mis-compare.
		"RangeTimestampGt": {
			// {ts: {$gt: <Timestamp>}} - the OpLog tail shape. Compared only in
			// DECIMAL form, with the LITERAL '$.ts' path that the capped-collection
			// index is built on, and non-strictly: a superset the Go filter narrows.
			filter: must.NotFail(types.NewDocument("ts",
				must.NotFail(types.NewDocument("$gt", types.Timestamp(7300000000000000000))))),
			expected: ` WHERE JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, '$.ts')) IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') ` +
				`AND CAST(JSON_UNQUOTE(JSON_EXTRACT(_ferretdb_sjson, '$.ts')) AS DECIMAL(65,10)) >= CAST(? AS DECIMAL(65,10))`,
			args: []any{int64(7300000000000000000)},
		},
		"RangeTimestampAboveInt64NotPushed": {
			filter: must.NotFail(types.NewDocument("ts",
				must.NotFail(types.NewDocument("$gt", types.Timestamp(math.MaxUint64))))),
		},
		"RangeDateGte": {
			// Dates use the same DECIMAL form on their UnixMilli value; the path of
			// any key other than ts stays a bound parameter.
			filter: must.NotFail(types.NewDocument("when",
				must.NotFail(types.NewDocument("$gte",
					time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))))),
			expected: ` WHERE JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') ` +
				`AND CAST(JSON_UNQUOTE(JSON_EXTRACT(_ferretdb_sjson, ?)) AS DECIMAL(65,10)) >= CAST(? AS DECIMAL(65,10))`,
			args: []any{`$."when"`, `$."when"`, int64(1577836800000)},
		},
		"RangeDateLtIsNonStrict": {
			filter: must.NotFail(types.NewDocument("when",
				must.NotFail(types.NewDocument("$lt",
					time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))))),
			expected: ` WHERE JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') ` +
				`AND CAST(JSON_UNQUOTE(JSON_EXTRACT(_ferretdb_sjson, ?)) AS DECIMAL(65,10)) <= CAST(? AS DECIMAL(65,10))`,
			args: []any{`$."when"`, `$."when"`, int64(1577836800000)},
		},
		"RangeNumberOnTsAddsIndexableForm": {
			// A number bound on ts keeps the exact comparison and gains the
			// indexable DECIMAL form beside it.
			filter: must.NotFail(types.NewDocument("ts",
				must.NotFail(types.NewDocument("$lt", int64(42))))),
			expected: ` WHERE JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') ` +
				`AND JSON_EXTRACT(_ferretdb_sjson, ?) < ? AND ` +
				`JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, '$.ts')) IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') ` +
				`AND CAST(JSON_UNQUOTE(JSON_EXTRACT(_ferretdb_sjson, '$.ts')) AS DECIMAL(65,10)) <= CAST(? AS DECIMAL(65,10))`,
			args: []any{`$."ts"`, `$."ts"`, int64(42), int64(42)},
		},
		"RangeNumberLte": {
			filter: must.NotFail(types.NewDocument("count",
				must.NotFail(types.NewDocument("$lte", int64(100))))),
			expected: ` WHERE (JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) IN ('ARRAY', 'STRING') OR (JSON_TYPE(JSON_EXTRACT(_ferretdb_sjson, ?)) IN ('INTEGER', 'UNSIGNED INTEGER', 'DOUBLE', 'DECIMAL') ` +
				`AND JSON_EXTRACT(_ferretdb_sjson, ?) <= ?))`,
			args: []any{`$."count"`, `$."count"`, `$."count"`, int64(100)},
		},
		"RangeStringBoundNotPushed": {
			// a non-number bound stays in the Go filter (no WHERE).
			filter: must.NotFail(types.NewDocument("v",
				must.NotFail(types.NewDocument("$gt", "abc")))),
		},

		// $in pushdown: one JSON_OVERLAPS of the field and the list (not a
		// JSON_CONTAINS per value, which made each row evaluate every one), plus a
		// null-or-missing arm.
		"InPushed": {
			filter: must.NotFail(types.NewDocument("labelIds",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("a", "b")))))),
			expected: ` WHERE (JSON_OVERLAPS(JSON_EXTRACT(_ferretdb_sjson, ?), JSON_EXTRACT(?, '$')))`,
			args:     []any{`$."labelIds"`, `["a","b"]`},
		},
		"InWithNullPushed": {
			filter: must.NotFail(types.NewDocument("boardId",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("B", types.Null)))))),
			expected: ` WHERE (JSON_CONTAINS(JSON_EXTRACT(_ferretdb_sjson, ?), JSON_EXTRACT(?, '$'), '$') ` +
				`OR (JSON_EXTRACT(_ferretdb_sjson, ?) IS NULL ` +
				`OR JSON_CONTAINS(JSON_EXTRACT(_ferretdb_sjson, ?), 'null', '$')))`,
			args: []any{`$."boardId"`, `"B"`, `$."boardId"`, `$."boardId"`},
		},

		"ImplicitString": {
			filter:   must.NotFail(types.NewDocument("v", "foo")),
			expected: whereContain,
		},
		"ImplicitEmptyString": {
			filter:   must.NotFail(types.NewDocument("v", "")),
			expected: whereContain,
		},
		"ImplicitInt32": {
			filter:   must.NotFail(types.NewDocument("v", int32(42))),
			expected: whereContain,
		},
		"ImplicitInt64": {
			filter:   must.NotFail(types.NewDocument("v", int64(42))),
			expected: whereContain,
		},
		"ImplicitFloat64": {
			filter:   must.NotFail(types.NewDocument("v", float64(42.13))),
			expected: whereContain,
		},
		"ImplicitMaxFloat64": {
			filter:   must.NotFail(types.NewDocument("v", math.MaxFloat64)),
			expected: whereGt,
		},
		"ImplicitBool": {
			filter:   must.NotFail(types.NewDocument("v", true)),
			expected: whereContain,
		},
		"ImplicitDatetime": {
			filter: must.NotFail(types.NewDocument(
				"v", time.Date(2021, 11, 1, 10, 18, 42, 123000000, time.UTC),
			)),
			expected: whereContain,
		},
		"ImplicitObjectID": {
			filter:   must.NotFail(types.NewDocument("v", objectID)),
			expected: whereContain,
		},

		"EqString": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", "foo")),
			)),
			args:     []any{`$."v"`, `"foo"`},
			expected: whereContain,
		},
		"EqEmptyString": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", "")),
			)),
			expected: whereContain,
		},
		"EqInt32": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", int32(42))),
			)),
			expected: whereContain,
		},
		"EqInt64": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", int64(42))),
			)),
			expected: whereContain,
		},
		"EqFloat64": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", float64(42.13))),
			)),
			expected: whereContain,
		},
		"EqMaxFloat64": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", math.MaxFloat64)),
			)),
			args:     []any{`$."v"`, types.MaxSafeDouble},
			expected: whereGt,
		},
		"EqDoubleBigInt64": {
			filter: must.NotFail(types.NewDocument(
				// TODO https://github.com/FerretDB/FerretDB/issues/3626
				"v", must.NotFail(types.NewDocument("$eq", float64(2<<61))),
			)),
			args:     []any{`$."v"`, types.MaxSafeDouble},
			expected: whereGt,
		},
		"EqBool": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", true)),
			)),
			expected: whereContain,
		},
		"EqDatetime": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument(
					"$eq", time.Date(2021, 11, 1, 10, 18, 42, 123000000, time.UTC),
				)),
			)),
			expected: whereContain,
		},
		"EqObjectID": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", objectID)),
			)),
			expected: whereContain,
		},

		"NeString": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", "foo")),
			)),
			expected: whereNotEq,
		},
		"NeEmptyString": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", "")),
			)),
			expected: whereNotEq,
		},
		"NeInt32": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", int32(42))),
			)),
			expected: whereNotEq,
		},
		"NeInt64": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", int64(42))),
			)),
			expected: whereNotEq,
		},
		"NeFloat64": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", float64(42.13))),
			)),
			expected: whereNotEq,
		},
		"NeMaxFloat64": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", math.MaxFloat64)),
			)),
			// $ne binds four values: the field path, the value AS ITS sjson TEXT (the
			// candidate is JSON_EXTRACT(?, '$'), so it must be what the document holds -
			// a Go bool would otherwise be sent as 1 and never match `true`), the
			// path of the stored TYPE, and the type name.
			args:     []any{`$."v"`, "1.7976931348623157e+308", `$."$s"."p"."v"."t"`, "double"},
			expected: whereNotEq,
		},
		"NeBool": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", true)),
			)),
			expected: whereNotEq,
		},
		"NeDatetime": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument(
					"$ne", time.Date(2021, 11, 1, 10, 18, 42, 123000000, time.UTC),
				)),
			)),
			expected: whereNotEq,
		},
		"NeObjectID": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$ne", objectID)),
			)),
			expected: whereNotEq,
		},

		// MySQL has no boolean: a Go `true` bound directly is 1, and CAST(1 AS JSON)
		// does not match the stored JSON `true` - a {archived: false} query would
		// have pushed a filter that matches nothing. The candidate is the value's
		// own sjson text.
		"EqBoolIsJSONTrue": {
			filter: must.NotFail(types.NewDocument(
				"v", must.NotFail(types.NewDocument("$eq", true)),
			)),
			args:     []any{`$."v"`, "true"},
			expected: whereContain,
		},
		"ImplicitBoolFalseIsJSONFalse": {
			filter:   must.NotFail(types.NewDocument("archived", false)),
			args:     []any{`$."archived"`, "false"},
			expected: whereContain,
		},

		"Comment": {
			filter: must.NotFail(types.NewDocument("$comment", "I'm comment")),
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			actual, args, err := prepareWhereClause(tc.filter)
			require.NoError(t, err)

			assert.Equal(t, tc.expected, actual)

			if len(tc.args) == 0 {
				return
			}

			assert.Equal(t, tc.args, args)
		})
	}
}

func TestPrepareOrderByClause(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		sort *types.Document
		skip string

		orderBy string
		args    []any
	}{
		"Ascending": {
			skip:    "https://github.com/FerretDB/FerretDB/issues/3181",
			sort:    must.NotFail(types.NewDocument("field", int64(1))),
			orderBy: ` ORDER BY _jsonb->$1`,
			args:    []any{"field"},
		},
		"Descending": {
			skip:    "https://github.com/FerretDB/FerretDB/issues/3181",
			sort:    must.NotFail(types.NewDocument("field", int64(-1))),
			orderBy: ` ORDER BY _jsonb->$1 DESC`,
			args:    []any{"field"},
		},
		"SortNil": {
			orderBy: "",
			args:    nil,
		},
		"SortDotNotation": {
			skip:    "https://github.com/FerretDB/FerretDB/issues/3181",
			sort:    must.NotFail(types.NewDocument("field.embedded", int64(-1))),
			orderBy: "",
			args:    nil,
		},
		"NaturalAscending": {
			sort:    must.NotFail(types.NewDocument("$natural", int64(1))),
			orderBy: " ORDER BY `_ferretdb_record_id`",
		},
		"NaturalDescending": {
			sort:    must.NotFail(types.NewDocument("$natural", int64(-1))),
			orderBy: " ORDER BY `_ferretdb_record_id` DESC",
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			orderBy, args := prepareOrderByClause(tc.sort, metadata.RecordIDColumn)

			assert.Equal(t, tc.orderBy, orderBy)
			assert.Equal(t, tc.args, args)
		})
	}
}

func TestSelectQueryIndexedAndLegacy(t *testing.T) {
	t.Parallel()
	c := collection{r: new(metadata.Registry), dbName: "db"}
	meta := &metadata.Collection{TableName: "cards", Indexes: []metadata.IndexInfo{
		{Name: "_id_", Key: []metadata.IndexKeyPair{{Field: "_id"}}},
		{Name: "secret", Index: "hidden_one", Hidden: true, Key: []metadata.IndexKeyPair{{Field: "secret"}}},
		{Name: "other", Index: "hidden_two", Hidden: true, Key: []metadata.IndexKeyPair{{Field: "other"}}},
	}}
	require.NotContains(t, indexedFields(meta.Indexes), "secret")
	query, fallback, err := c.selectQuery(meta, &backends.QueryParams{
		Filter: must.NotFail(types.NewDocument("_id", "first")),
		Limit:  2,
	})
	require.NoError(t, err)
	id := metadata.QuoteIdent(metadata.SafeColumnName("_id"))
	exclude := "IGNORE INDEX (" + metadata.QuoteIdent("hidden_one") + ", " + metadata.QuoteIdent("hidden_two") + ")"
	require.Contains(t, query.sql, exclude)
	require.Contains(t, fallback.sql, exclude)
	assert.Contains(t, query.sql, id+" = ?")
	assert.NotContains(t, fallback.sql, id)
	assert.Contains(t, fallback.sql, "JSON_CONTAINS")
	assert.True(t, query.filterPushdown)
	assert.True(t, fallback.filterPushdown)
	assert.EqualValues(t, 2, query.args[len(query.args)-1])
	assert.EqualValues(t, 2, fallback.args[len(fallback.args)-1])
}

func TestExplainRowUsesIndex(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		columns []string
		values  []string
		indexed bool
	}{
		{[]string{"id"}, []string{"  └─Point_Get_5"}, true},
		{[]string{"id"}, []string{"  └─TableFullScan_5"}, false},
		{[]string{"plan"}, []string{"Filter\n └─ IndexedTableAccess(tab)"}, true},
		{[]string{"plan"}, []string{"Filter\n └─ Table(tab)"}, false},
		{[]string{"type", "key"}, []string{"const", "cards_id"}, true},
		{[]string{"type", "possible_keys"}, []string{"ALL", "cards_id"}, false},
		{[]string{"type", "key"}, []string{"const", ""}, false},
	} {
		values := make([]sql.NullString, len(tc.values))
		for i, value := range tc.values {
			values[i] = sql.NullString{String: value, Valid: value != ""}
		}
		assert.Equal(t, tc.indexed, explainRowUsesIndex(tc.columns, values), "%v", tc.values)
	}
}

func TestMySQLVectorPrefilter(t *testing.T) {
	t.Parallel()
	doc := func(field string, v any) *types.Document { return must.NotFail(types.NewDocument(field, v)) }
	for _, tc := range []struct {
		field     string
		condition any
	}{
		{"priority", doc("$gt", math.Inf(1))},
		{"priority", doc("$gte", math.NaN())},
		{"priority", doc("$lt", math.MaxFloat64)},
		{"access.1.priority", doc("$gte", int32(1))},
		{"access.0.priority", int32(1)},
		{"access.0.date", doc("$lte", time.UnixMilli(-1))},
	} {
		filter := doc(tc.field, tc.condition)
		q, args, err := prepareWhereClauseWith(filter, whereOptions{vector: true})
		require.NoError(t, err)
		require.Empty(t, q)
		require.Empty(t, args)
		// An unsupported clause should not disable an independent tenant check.
		filter.Set("tenant", "west")
		q, args, err = prepareWhereClauseWith(filter, whereOptions{vector: true})
		require.NoError(t, err)
		require.Contains(t, q, "JSON_CONTAINS")
		require.Equal(t, []any{jsonPath("tenant"), jsonValue("west")}, args)
	}
	for _, bound := range []any{int64(2), time.UnixMilli(-1)} {
		q, args, err := prepareWhereClauseWith(doc("limits.history.value", doc("$gte", bound)), whereOptions{vector: true})
		require.NoError(t, err)
		require.Contains(t, q, " OR JSON_TYPE")
		require.Contains(t, args, `$."limits"."history"."value"`)
		require.Contains(t, args, `$."$s"."p"."limits"."$s"."p"."history"."$s"."p"."value"."t"`)
		require.Equal(t, []any{`$."limits"`, `$."limits"."history"`}, args[len(args)-2:])
	}
	for _, tc := range []struct {
		op, cmp string
		bound   float64
		want    int64
	}{
		{"$lt", "<", 1.25, 2}, {"$lte", "<", -1.25, -1}, {"$gt", ">=", -1.25, -1}, {"$gte", ">=", 1.25, 2},
	} {
		q, args, err := prepareWhereClauseWith(doc("priority", doc(tc.op, tc.bound)), whereOptions{vector: true})
		require.NoError(t, err)
		require.Contains(t, q, "AS DECIMAL(20,0)) "+tc.cmp+" CAST(?")
		require.Equal(t, tc.want, args[2])
		require.Contains(t, q, "'array'")
	}
}
