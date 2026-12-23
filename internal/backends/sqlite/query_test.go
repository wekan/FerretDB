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

package sqlite

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestPrepareSelectClause(t *testing.T) {
	t.Parallel()
	table := "table"
	comment := "*/ 1; DROP TABLE " + table + " CASCADE -- "

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		capped        bool
		onlyRecordIDs bool

		expectQuery string
	}{
		"CappedRecordID": {
			capped:        true,
			onlyRecordIDs: true,
			expectQuery: fmt.Sprintf(
				`SELECT %s %s FROM %q`,
				"/* * / 1; DROP TABLE "+table+" CASCADE --  */",
				metadata.RecordIDColumn,
				table,
			),
		},
		"Capped": {
			capped: true,
			expectQuery: fmt.Sprintf(
				`SELECT %s %s, %s FROM %q`,
				"/* * / 1; DROP TABLE "+table+" CASCADE --  */",
				metadata.RecordIDColumn,
				metadata.DefaultColumn,
				table,
			),
		},
		"FullRecord": {
			expectQuery: fmt.Sprintf(
				`SELECT %s %s FROM %q`,
				"/* * / 1; DROP TABLE "+table+" CASCADE --  */",
				metadata.DefaultColumn,
				table,
			),
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			query := prepareSelectClause(table, comment, tc.capped, tc.onlyRecordIDs)
			assert.Equal(t, tc.expectQuery, query)
		})
	}
}

func TestIDColumnMatchesIndexedExpression(t *testing.T) {
	t.Parallel()

	assert.Equal(t, jsonPathExpr("_id"), metadata.IDColumn)
	assert.NotEqual(t, metadata.DefaultColumn+"->'$._id'", metadata.IDColumn,
		"an equivalent JSON path with different syntax cannot use SQLite's expression index")
}

func TestPrepareDistinctSelectClauseDeduplicatesBeforeSJSON(t *testing.T) {
	t.Parallel()

	q := prepareDistinctSelectClause("cards", "shape", []string{"listId", "archived"},
		` INDEXED BY "cards_listId" WHERE json_type(_ferretdb_sjson->"listId") IS NOT NULL`)

	assert.Contains(t, q, `SELECT /* shape */ json_object(`)
	assert.Contains(t, q, `FROM (SELECT DISTINCT `)
	assert.Contains(t, q, `_ferretdb_sjson->'$."$s"'->'p'->'listId' AS "s0"`)
	assert.Contains(t, q, `_ferretdb_sjson->"listId" AS "v0"`)
	assert.Contains(t, q, `'listId',json("v0")`, "outer SJSON must restore SQLite's JSON subtype")
	assert.Contains(t, q, `FROM "cards" INDEXED BY "cards_listId" WHERE `,
		"index and filter belong to the raw inner scan")
	assert.NotContains(t, q, `SELECT DISTINCT /* shape */ json_object(`,
		"constructed SJSON must not be SQLite's DISTINCT sort key")
}

func TestPushdownSafeString(t *testing.T) {
	t.Parallel()

	// Safe: Go's encoding/json and SQLite's -> operator serialize these
	// byte-identically, so a parameterized equality comparison is exact.
	for _, s := range []string{
		"",
		"9dbmCNTLuSaPCJbe3", // typical application _id
		"Hello World 123",
		"unicode äöü 漢字 ✓",
		`quote " and backslash \ escape the same in both`,
	} {
		assert.True(t, pushdownSafeString(s), "%q must be pushdown-safe", s)
	}

	// Unsafe: Go escapes these as \uXXXX while SQLite renders them raw (or the
	// escapes differ), so pushdown would wrongly exclude matching documents.
	for _, s := range []string{
		"a<b",
		"a>b",
		"a&b",
		"line\nbreak",
		"tab\tseparated",
		"del\x7fchar",
		"ls\u2028sep",
		"ps\u2029sep",
	} {
		assert.False(t, pushdownSafeString(s), "%q must NOT be pushdown-safe", s)
	}
}

func TestPreferredCompoundIndex(t *testing.T) {
	t.Parallel()

	indexes := []metadata.IndexInfo{
		{Name: "boardId_1_archived_1", Key: []metadata.IndexKeyPair{
			{Field: "boardId"}, {Field: "archived"},
		}},
		{Name: "boardId_1_archived_1_type_1", Key: []metadata.IndexKeyPair{
			{Field: "boardId"}, {Field: "archived"}, {Field: "type"},
		}},
		{Name: "type_1", Key: []metadata.IndexKeyPair{{Field: "type"}}},
	}

	t.Run("ExactCompound", func(t *testing.T) {
		filter := must.NotFail(types.NewDocument(
			"boardId", "b1", "archived", false, "type", "cardType-linkedCard",
		))
		assert.Equal(t, "cards_boardId_1_archived_1_type_1", preferredCompoundIndex("cards", indexes, filter))
	})

	t.Run("ShortestMatchingPrefix", func(t *testing.T) {
		filter := must.NotFail(types.NewDocument("boardId", "b1", "archived", false))
		assert.Equal(t, "cards_boardId_1_archived_1", preferredCompoundIndex("cards", indexes, filter))
	})

	t.Run("SingleFieldForced", func(t *testing.T) {
		filter := must.NotFail(types.NewDocument("type", "cardType-linkedCard"))
		assert.Equal(t, "cards_type_1", preferredCompoundIndex("cards", indexes, filter))
	})

	t.Run("FieldsInsideAnd", func(t *testing.T) {
		filter := must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(
			must.NotFail(types.NewDocument("boardId", "b1")),
			must.NotFail(types.NewDocument("archived", false)),
		))))
		assert.Equal(t, "cards_boardId_1_archived_1", preferredCompoundIndex("cards", indexes, filter))
	})
}

func TestPreferredNumericRangeIndex(t *testing.T) {
	t.Parallel()
	filter := must.NotFail(types.NewDocument(
		"sort", must.NotFail(types.NewDocument("$type", "number")),
		"$nor", must.NotFail(types.NewArray(must.NotFail(types.NewDocument(
			"sort", must.NotFail(types.NewDocument("$gte", int64(-10), "$lte", int64(10))),
		)))),
	))
	indexes := []metadata.IndexInfo{{
		Name: "boardId_1_sort_1",
		Key:  []metadata.IndexKeyPair{{Field: "boardId"}, {Field: "sort"}},
	}}

	name, field := preferredNumericRangeIndex("cards", indexes, filter)
	assert.Equal(t, "sort", field)
	assert.Contains(t, name, "cards__ferretdb_numeric_")

	name, field = preferredNumericRangeIndex("cards", nil, filter)
	assert.Empty(t, name, "undeclared fields must not create private indexes")
	assert.Empty(t, field)
	indexes[0].Hidden = true
	name, field = preferredNumericRangeIndex("cards", indexes, filter)
	assert.Empty(t, name, "hidden indexes must not authorize a private access path")
	assert.Empty(t, field)
}

func TestPreferredDistinctIndex(t *testing.T) {
	t.Parallel()

	indexes := []metadata.IndexInfo{
		{Name: "boardId_1", Key: []metadata.IndexKeyPair{{Field: "boardId"}}},
		{Name: "swimlaneId_1_sort_1", Key: []metadata.IndexKeyPair{{Field: "swimlaneId"}, {Field: "sort"}}},
		{Name: "boardId_1_archived_1_swimlaneId_1", Key: []metadata.IndexKeyPair{
			{Field: "boardId"}, {Field: "archived"}, {Field: "swimlaneId"},
		}},
		{Name: "hidden_1", Key: []metadata.IndexKeyPair{{Field: "hidden"}}, Hidden: true},
	}
	assert.Equal(t, "cards_swimlaneId_1_sort_1",
		preferredDistinctIndex("cards", indexes, "swimlaneId", []string{"swimlaneId"}))
	assert.Equal(t, "cards_boardId_1_archived_1_swimlaneId_1",
		preferredDistinctIndex("cards", indexes, "swimlaneId", []string{"archived", "swimlaneId"}))
	assert.Empty(t, preferredDistinctIndex("cards", indexes, "missing", []string{"missing"}))
	assert.Empty(t, preferredDistinctIndex("cards", indexes, "hidden", []string{"hidden"}))
}

func TestPrepareWhereClause(t *testing.T) {
	t.Parallel()

	expr := func(field string) string {
		return fmt.Sprintf(`%s->%q`, metadata.DefaultColumn, field)
	}
	arrayArm := func(field string) string {
		return fmt.Sprintf(`(%[1]s = ? OR (%[1]s >= '[' AND %[1]s < '\'))`, expr(field))
	}
	// The array is read from the column by path, not as the text of ->, which would
	// render the whole array as JSON text for json_each to parse again.
	elemMatch := func(conditions ...string) string {
		arrayArgs := metadata.DefaultColumn + ", ?"
		return fmt.Sprintf(
			`(json_type(%[1]s) = 'array' AND EXISTS (`+
				`SELECT 1 FROM json_each(%[1]s) AS element `+
				`WHERE element.type = 'object' AND %s))`,
			arrayArgs,
			strings.Join(conditions, " AND "),
		)
	}
	scalarExpr := func(field string) string {
		return fmt.Sprintf(`%s->>%q`, metadata.DefaultColumn, field)
	}

	objectID := types.ObjectID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c}

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		filter      *types.Document
		expectWhere string
		expectArgs  []any
	}{
		"NilFilter": {
			filter: nil,
		},
		"EmptyFilter": {
			filter: must.NotFail(types.NewDocument()),
		},
		"AndPushesBranches": {
			filter: must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("boardId", "b1")),
				must.NotFail(types.NewDocument("archived", false)),
				must.NotFail(types.NewDocument("sort", must.NotFail(types.NewDocument("$gt", int64(0))))),
			)))),
			expectWhere: ` WHERE ((` + arrayArm("boardId") + `) AND (` + arrayArm("archived") +
				`) AND (` + scalarExpr("sort") + ` > ?))`,
			expectArgs: []any{`"b1"`, `false`, int64(0)},
		},
		"AndWithNoPushdownStaysInGo": {
			filter: must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("sort", must.NotFail(types.NewDocument("$ne", int64(0))))),
			)))),
		},
		// ── $or ─────────────────────────────────────────────────────────────
		//
		// A selector whose only SELECTIVE terms sit inside an $or - membership
		// ORed over several ways of belonging, beside a non-selective
		// `archived = false` - used to produce a WHERE that narrowed nothing,
		// so every row was decoded and filtered in Go to return a handful.
		"OrPushedDownWhenEveryBranchCan": {
			filter: must.NotFail(types.NewDocument(
				"archived", false,
				"$or", must.NotFail(types.NewArray(
					must.NotFail(types.NewDocument("permission", "public")),
					must.NotFail(types.NewDocument("owner", "u1")),
				)),
			)),
			expectWhere: ` WHERE ` + arrayArm("archived") + ` AND (` +
				`(` + arrayArm("permission") + `)` +
				` OR ` +
				`(` + arrayArm("owner") + `)` +
				`)`,
			expectArgs: []any{`false`, `"public"`, `"u1"`},
		},

		// ALL OR NOTHING. Every other pushdown narrows: a condition that cannot
		// be expressed is dropped and the Go filter removes the extra rows. An
		// OR is the opposite - dropping a branch REMOVES rows that match it, and
		// the Go filter never sees them. So one unpushable branch means the whole
		// $or stays in Go.
		"OrNotPushedDownWhenOneBranchCannotBe": {
			filter: must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("permission", "public")),
				// $ne has no pushdown: "not this value" over a JSON column is not
				// a condition this builder can express as a superset.
				must.NotFail(types.NewDocument("title", must.NotFail(types.NewDocument("$ne", "x")))),
			)))),
		},
		"OrNotPushedDownWithNestedOperatorBranch": {
			filter: must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("permission", "public")),
				must.NotFail(types.NewDocument("$and", must.NotFail(types.NewArray()))),
			)))),
		},
		"OrNotPushedDownWithDottedArrayPaths": {
			filter: must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("services.resume.loginTokens.hashedToken", "wanted")),
				must.NotFail(types.NewDocument("services.resume.loginTokens.token", "legacy")),
			)))),
		},
		"OrNotPushedDownWhenABranchIsEmpty": {
			// An empty branch matches everything, so the $or matches everything:
			// there is nothing to gain and a WHERE would be wrong to narrow.
			filter: must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("permission", "public")),
				must.NotFail(types.NewDocument()),
			)))),
		},
		"EmptyOrIsNotPushedDown": {
			filter: must.NotFail(types.NewDocument("$or", must.NotFail(types.NewArray()))),
		},
		"OtherTopLevelOperatorsStillStayInGo": {
			// $nor and the remaining logical operators stay in Go.
			filter: must.NotFail(types.NewDocument("$nor", must.NotFail(types.NewArray(
				must.NotFail(types.NewDocument("permission", "public")),
			)))),
		},
		"NumericTypeNorRangePushed": {
			filter: must.NotFail(types.NewDocument(
				"sort", must.NotFail(types.NewDocument("$type", "number")),
				"$nor", must.NotFail(types.NewArray(must.NotFail(types.NewDocument(
					"sort", must.NotFail(types.NewDocument(
						"$gte", -1.7976931348623157e308,
						"$lte", 1.7976931348623157e308,
					)),
				)))),
			)),
			expectWhere: ` WHERE (_ferretdb_sjson->>"sort" IS NOT NULL AND NOT (` +
				`(_ferretdb_sjson->>"sort" >= ? AND _ferretdb_sjson->>"sort" <= ?)))`,
			expectArgs: []any{-1.7976931348623157e308, 1.7976931348623157e308},
		},
		"ExistsFalsePushed": {
			filter: must.NotFail(types.NewDocument(
				"archived", must.NotFail(types.NewDocument("$exists", false)),
			)),
			expectWhere: ` WHERE _ferretdb_sjson->"archived" IS NULL`,
		},
		"ExistsTruePushed": {
			filter: must.NotFail(types.NewDocument(
				"archived", must.NotFail(types.NewDocument("$exists", true)),
			)),
			expectWhere: ` WHERE _ferretdb_sjson->"archived" IS NOT NULL`,
		},
		"ExistsNonemptyStringIsTruthy": {
			expectWhere: " WHERE " + expr("archived") + " IS NOT NULL",
			filter: must.NotFail(types.NewDocument(
				"archived", must.NotFail(types.NewDocument("$exists", "false")),
			)),
		},
		"NumericNorWithoutTypeStaysInGo": {
			filter: must.NotFail(types.NewDocument(
				"sort", must.NotFail(types.NewDocument("$type", "double")),
				"$nor", must.NotFail(types.NewArray(must.NotFail(types.NewDocument(
					"sort", must.NotFail(types.NewDocument("$gte", int64(0))),
				)))),
			)),
		},
		"NumericNorWithMultipleBranchesStaysInGo": {
			filter: must.NotFail(types.NewDocument(
				"sort", must.NotFail(types.NewDocument("$type", "number")),
				"$nor", must.NotFail(types.NewArray(
					must.NotFail(types.NewDocument("sort", must.NotFail(types.NewDocument("$gte", int64(0))))),
					must.NotFail(types.NewDocument("other", true)),
				)),
			)),
		},
		"NumericNorWithPartiallyPushableBranchStaysInGo": {
			filter: must.NotFail(types.NewDocument(
				"sort", must.NotFail(types.NewDocument("$type", "number")),
				"$nor", must.NotFail(types.NewArray(must.NotFail(types.NewDocument(
					"sort", must.NotFail(types.NewDocument("$gte", int64(0), "$ne", int64(1))),
				)))),
			)),
		},

		"IDString": {
			// _id can never be an array, so plain equality — matching the
			// unique _id expression index.
			filter:      must.NotFail(types.NewDocument("_id", "abc")),
			expectWhere: ` WHERE ` + expr("_id") + ` = ?`,
			expectArgs:  []any{`"abc"`},
		},
		"IDObjectID": {
			filter:      must.NotFail(types.NewDocument("_id", objectID)),
			expectWhere: ` WHERE ` + expr("_id") + ` = ?`,
			expectArgs:  []any{`"0102030405060708090a0b0c"`},
		},
		"TopLevelString": {
			// A common hottest query shape: {field: X} equality. The
			// array arm keeps Mongo's array-containment equality candidates.
			filter:      must.NotFail(types.NewDocument("boardId", "b1")),
			expectWhere: ` WHERE ` + arrayArm("boardId"),
			expectArgs:  []any{`"b1"`},
		},
		"TopLevelBool": {
			filter:      must.NotFail(types.NewDocument("archived", false)),
			expectWhere: ` WHERE ` + arrayArm("archived"),
			expectArgs:  []any{`false`},
		},
		"MultipleFields": {
			filter:      must.NotFail(types.NewDocument("boardId", "b1", "listId", "l1")),
			expectWhere: ` WHERE ` + arrayArm("boardId") + ` AND ` + arrayArm("listId"),
			expectArgs:  []any{`"b1"`, `"l1"`},
		},
		"IDPlusField": {
			// The old code only pushed down a BARE {_id: X}; a compound filter
			// got no pushdown at all.
			filter:      must.NotFail(types.NewDocument("_id", "abc", "boardId", "b1")),
			expectWhere: ` WHERE ` + expr("_id") + ` = ?` + ` AND ` + arrayArm("boardId"),
			expectArgs:  []any{`"abc"`, `"b1"`},
		},
		"MixedPushableAndNot": {
			// non-string values stay in the Go filter; the string still narrows
			filter:      must.NotFail(types.NewDocument("count", int64(5), "boardId", "b1")),
			expectWhere: ` WHERE ` + arrayArm("boardId"),
			expectArgs:  []any{`"b1"`},
		},
		"OperatorNotPushed": {
			filter: must.NotFail(types.NewDocument("$comment", "x")),
		},
		"NonStringNotPushed": {
			filter: must.NotFail(types.NewDocument("count", int64(5))),
		},
		"UnsafeStringNotPushed": {
			// Go-JSON escapes '<' as \u003c; SQLite's -> renders it raw — a
			// pushed comparison would wrongly exclude the matching document.
			filter: must.NotFail(types.NewDocument("title", "a<b")),
		},

		// --- document-form $elemMatch ---
		"ElemMatchEqualityPushed": {
			filter: must.NotFail(types.NewDocument("members", must.NotFail(types.NewDocument(
				"$elemMatch", must.NotFail(types.NewDocument("userId", "u1", "isActive", true)),
			)))),
			expectWhere: ` WHERE ` + elemMatch(
				`((CASE WHEN element.type = 'object' THEN element.value->'userId' END) = ? OR ((CASE WHEN element.type = 'object' THEN element.value->'userId' END) >= '[' AND (CASE WHEN element.type = 'object' THEN element.value->'userId' END) < '\'))`,
				`((CASE WHEN element.type = 'object' THEN element.value->'isActive' END) = ? OR ((CASE WHEN element.type = 'object' THEN element.value->'isActive' END) >= '[' AND (CASE WHEN element.type = 'object' THEN element.value->'isActive' END) < '\'))`,
			),
			expectArgs: []any{`$."members"`, `$."members"`, `"u1"`, `true`},
		},
		"ElemMatchInPushed": {
			filter: must.NotFail(types.NewDocument("teams", must.NotFail(types.NewDocument(
				"$elemMatch", must.NotFail(types.NewDocument(
					"teamId", must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("t1", "t2")))),
					"isActive", true,
				)),
			)))),
			expectWhere: ` WHERE ` + elemMatch(
				`((CASE WHEN element.type = 'object' THEN element.value->'teamId' END) IN (?, ?) OR ((CASE WHEN element.type = 'object' THEN element.value->'teamId' END) >= '[' AND (CASE WHEN element.type = 'object' THEN element.value->'teamId' END) < '\'))`,
				`((CASE WHEN element.type = 'object' THEN element.value->'isActive' END) = ? OR ((CASE WHEN element.type = 'object' THEN element.value->'isActive' END) >= '[' AND (CASE WHEN element.type = 'object' THEN element.value->'isActive' END) < '\'))`,
			),
			expectArgs: []any{`$."teams"`, `$."teams"`, `"t1"`, `"t2"`, `true`},
		},
		"ElemMatchUnsupportedInnerConditionStaysInGo": {
			filter: must.NotFail(types.NewDocument("members", must.NotFail(types.NewDocument(
				"$elemMatch", must.NotFail(types.NewDocument("score", must.NotFail(types.NewDocument("$gt", int32(2))))),
			)))),
		},

		// --- $in (a list filter {field: {$in: [...]}}) ---
		"InPushedNonID": {
			filter: must.NotFail(types.NewDocument("labelIds",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("l1", "l2")))))),
			expectWhere: ` WHERE ` + fmt.Sprintf(
				`(%[1]s IN (?, ?) OR (%[1]s >= '[' AND %[1]s < '\'))`, expr("labelIds")),
			expectArgs: []any{`"l1"`, `"l2"`},
		},
		"InPushedID": {
			filter: must.NotFail(types.NewDocument("_id",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("a", "b")))))),
			expectWhere: ` WHERE ` + expr("_id") + ` IN (?, ?)`,
			expectArgs:  []any{`"a"`, `"b"`},
		},
		"EmptyInMatchesNothing": {
			filter: must.NotFail(types.NewDocument("_id",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray()))))),
			expectWhere: ` WHERE 0`,
		},
		"InWithNullPushed": {
			// {boardId: {$in: [id, null]}} — a board's card-scope shape when no
			// subtasks-default board is set. The id pushes as an IN, the null as an
			// IS NULL arm (a null $in element also matches a missing field), plus the
			// array arm — all index-usable, so it no longer full-scans on FerretDB.
			filter: must.NotFail(types.NewDocument("boardId",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("B", types.Null)))))),
			expectWhere: ` WHERE ` + fmt.Sprintf(
				`(%[1]s IN (?) OR %[1]s = 'null' OR %[1]s IS NULL OR (%[1]s >= '[' AND %[1]s < '\'))`, expr("boardId")),
			expectArgs: []any{`"B"`},
		},
		"InOnlyNullPushed": {
			// {field: {$in: [null]}} pushes just the IS NULL + array arm (no args).
			filter: must.NotFail(types.NewDocument("boardId",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray(types.Null)))))),
			expectWhere: ` WHERE ` + fmt.Sprintf(
				`(%[1]s = 'null' OR %[1]s IS NULL OR (%[1]s >= '[' AND %[1]s < '\'))`, expr("boardId")),
		},
		"InIdWithNullPushed": {
			// _id needs no array arm, but the null still gets an IS NULL arm.
			filter: must.NotFail(types.NewDocument("_id",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("a", types.Null)))))),
			expectWhere: ` WHERE ` + fmt.Sprintf(`(%[1]s IN (?) OR %[1]s = 'null' OR %[1]s IS NULL)`, expr("_id")),
			expectArgs:  []any{`"a"`},
		},
		"InNumberElementKeepsDecimals": {
			// Keep Decimal128 and arrays for exact BSON matching.
			filter: must.NotFail(types.NewDocument("x",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("a", int32(5))))))),
			expectWhere: ` WHERE ` + fmt.Sprintf(`(%[1]s IN (?, ?) OR (%[1]s >= '"0' AND %[1]s < '"g' AND length(%[1]s) = 34) OR (%[1]s >= '[' AND %[1]s < '\'))`, expr("x")),
			expectArgs:  []any{`"a"`, "5"},
		},
		"DottedPathEqualityPushed": {
			// {'meta.cardId': 'C'} — a Meteor-Files attachment lookup. Pushes down as
			// the NESTED expression that matches the meta.cardId expression index, so
			// the attachments collection is no longer full-scanned on every poll.
			// The IS NULL arm keeps a row whose path runs through an array
			// ({meta: [{cardId: 'C'}]}), where the -> chain yields NULL but
			// MongoDB still matches.
			filter: must.NotFail(types.NewDocument("meta.cardId", "C")),
			expectWhere: ` WHERE ` + fmt.Sprintf(
				`((%[1]s = ? OR (%[1]s >= '[' AND %[1]s < '\')) OR %[1]s IS NULL)`,
				metadata.DefaultColumn+`->"meta"->"cardId"`),
			expectArgs: []any{`"C"`},
		},
		"DottedPathInPushed": {
			filter: must.NotFail(types.NewDocument("meta.cardId",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("a", "b")))))),
			expectWhere: ` WHERE ` + fmt.Sprintf(
				`((%[1]s IN (?, ?) OR (%[1]s >= '[' AND %[1]s < '\')) OR %[1]s IS NULL)`,
				metadata.DefaultColumn+`->"meta"->"cardId"`),
			expectArgs: []any{`"a"`, `"b"`},
		},
		"DottedPathEmptyInMatchesNothing": {
			// An empty $in matches nothing, through an array or not: no IS NULL arm.
			filter: must.NotFail(types.NewDocument("meta.cardId",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray()))))),
			expectWhere: ` WHERE 0`,
		},
		"DottedPathRangeNotPushed": {
			// a range on a dotted path would need a scalar ->> on the raw key, which
			// is not a valid nested path, so it stays in the Go filter (no WHERE).
			filter: must.NotFail(types.NewDocument("meta.n",
				must.NotFail(types.NewDocument("$gt", int64(5))))),
		},
		"InEmptyMatchesNothing": {
			filter: must.NotFail(types.NewDocument("labelIds",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray()))))),
			expectWhere: ` WHERE 0`,
		},
		"InUnsafeElementNotPushed": {
			// a nested array: dropping it would make IN a SUBSET, so nothing
			// is pushed and the Go filter stays authoritative.
			filter: must.NotFail(types.NewDocument("labelIds",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("l1", must.NotFail(types.NewArray(int32(5))))))))),
		},
		"InUnsafeStringNotPushed": {
			filter: must.NotFail(types.NewDocument("labelIds",
				must.NotFail(types.NewDocument("$in", must.NotFail(types.NewArray("a<b")))))),
		},

		// --- $regex (a substring filter {field: {$regex: text, $options: 'i'}}) ---
		"RegexLiteralPushed": {
			filter: must.NotFail(types.NewDocument("title",
				must.NotFail(types.NewDocument("$regex", "foo", "$options", "i")))),
			expectWhere: ` WHERE ` + expr("title") + ` LIKE ?`,
			expectArgs:  []any{`%foo%`},
		},
		"RegexLiteralWithSpacePushed": {
			filter: must.NotFail(types.NewDocument("title",
				must.NotFail(types.NewDocument("$regex", "foo bar")))),
			expectWhere: ` WHERE ` + expr("title") + ` LIKE ?`,
			expectArgs:  []any{`%foo bar%`},
		},
		"RegexMetacharNotPushed": {
			filter: must.NotFail(types.NewDocument("title",
				must.NotFail(types.NewDocument("$regex", "foo.*bar")))),
		},
		"RegexNonASCIINotPushed": {
			filter: must.NotFail(types.NewDocument("title",
				must.NotFail(types.NewDocument("$regex", "café", "$options", "i")))),
		},
		"RegexExtendedOptionNotPushed": {
			filter: must.NotFail(types.NewDocument("title",
				must.NotFail(types.NewDocument("$regex", "foo bar", "$options", "x")))),
		},
		// --- numeric/date range filters, pushed via ->> ---
		"RangeLtePushed": {
			filter: must.NotFail(types.NewDocument("count",
				must.NotFail(types.NewDocument("$lte", int64(100))))),
			expectWhere: ` WHERE (` + scalarExpr("count") + ` <= ? OR typeof(` + scalarExpr("count") + `) = 'text')`,
			expectArgs:  []any{int64(100)},
		},
		"RangeDatePushed": {
			// a date bound is compared as its Unix-millis (how sjson stores dates).
			filter: must.NotFail(types.NewDocument("dueAt",
				must.NotFail(types.NewDocument("$lte", time.UnixMilli(1700))))),
			expectWhere: ` WHERE (` + scalarExpr("dueAt") + ` <= ? OR typeof(` + scalarExpr("dueAt") + `) = 'text')`,
			expectArgs:  []any{int64(1700)},
		},
		"RangeBetweenPushed": {
			// week filter shape {$gte: A, $lte: B}: both arms ANDed.
			filter: must.NotFail(types.NewDocument("dueAt",
				must.NotFail(types.NewDocument("$gte", int64(10), "$lte", int64(20))))),
			expectWhere: ` WHERE ((` + scalarExpr("dueAt") + ` >= ? AND ` + scalarExpr("dueAt") + ` <= ?) OR typeof(` + scalarExpr("dueAt") + `) = 'text')`,
			expectArgs:  []any{int64(10), int64(20)},
		},
		"RangeStringBoundNotPushed": {
			// string ranges have collation/serialization subtleties; stay in Go.
			filter: must.NotFail(types.NewDocument("title",
				must.NotFail(types.NewDocument("$gt", "abc")))),
		},
		"RangeTimestampPushed": {
			// the capped-collection tail shape {ts: {$gt: <Timestamp>}}: a BSON
			// Timestamp is stored as its uint64 (a JSON number), so it pushes down
			// as a numeric ->> comparison — so an idle tail no longer decodes the
			// whole collection in Go on every awaitData poll.
			filter: must.NotFail(types.NewDocument("ts",
				must.NotFail(types.NewDocument("$gt", types.Timestamp(7300000000000000000))))),
			expectWhere: ` WHERE ` + scalarExpr("ts") + ` > ?`,
			expectArgs:  []any{int64(7300000000000000000)},
		},
		"RangeTimestampOverflowNotPushed": {
			// a Timestamp that would not fit a signed 64-bit int is left to Go, so
			// the SQL arg stays an exact integer (never a wrong/subset comparison).
			filter: must.NotFail(types.NewDocument("ts",
				must.NotFail(types.NewDocument("$gt", types.Timestamp(1<<63))))),
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			where, args := prepareWhereClause(tc.filter)

			assert.Equal(t, tc.expectWhere, where)
			assert.Equal(t, tc.expectArgs, args)
		})
	}
}

func TestPrepareOrderByClause(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct { //nolint:vet // used for test only
		sort    *types.Document
		skip    string
		orderBy string
	}{
		"Ascending": {
			sort:    must.NotFail(types.NewDocument("field", int64(1))),
			skip:    "https://github.com/FerretDB/FerretDB/issues/3181",
			orderBy: "",
		},
		"Descending": {
			sort:    must.NotFail(types.NewDocument("field", int64(-1))),
			skip:    "https://github.com/FerretDB/FerretDB/issues/3181",
			orderBy: "",
		},
		"SortNil": {
			orderBy: "",
		},
		"NaturalAscending": {
			sort:    must.NotFail(types.NewDocument("$natural", int64(1))),
			orderBy: ` ORDER BY _ferretdb_record_id`,
		},
		"NaturalDescending": {
			sort:    must.NotFail(types.NewDocument("$natural", int64(-1))),
			orderBy: ` ORDER BY _ferretdb_record_id DESC`,
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if tc.skip != "" {
				t.Skip(tc.skip)
			}

			orderBy := prepareOrderByClause(tc.sort, true)

			assert.Equal(t, tc.orderBy, orderBy)
		})
	}
}

// A field every branch of an $or constrains narrows every match, so it picks the
// index too: {$and: [{$or: [{boardId: {$in: A}}, {boardId: {$in: B}, assignees:
// u}]}], type: ...} is a boardId lookup, and was answered from the far less
// selective {type: 1} index - every row of that type read.
func TestPreferredCompoundIndexOr(t *testing.T) {
	t.Parallel()

	indexes := []metadata.IndexInfo{
		{Name: "boardId_1_archived_1_type_1_dueAt_1", Key: []metadata.IndexKeyPair{
			{Field: "boardId"}, {Field: "archived"}, {Field: "type"}, {Field: "dueAt"},
		}},
		{Name: "type_1", Key: []metadata.IndexKeyPair{{Field: "type"}}},
	}
	doc := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	arr := func(values ...any) *types.Array { return must.NotFail(types.NewArray(values...)) }

	common := doc(
		"type", "cardType-card", "archived", false,
		"$and", arr(doc("$or", arr(
			doc("boardId", doc("$in", arr("b1", "b2"))),
			doc("boardId", doc("$in", arr()), "assignees", "u1"),
		))),
	)
	assert.Equal(t, "cards_boardId_1_archived_1_type_1_dueAt_1", preferredCompoundIndex("cards", indexes, common))

	// Negative: a field only SOME branches constrain does not narrow the others'
	// matches, and is not counted.
	partial := doc(
		"type", "cardType-card", "archived", false,
		"$or", arr(doc("boardId", "b1"), doc("assignees", "u1")),
	)
	assert.Equal(t, "cards_type_1", preferredCompoundIndex("cards", indexes, partial))
}
