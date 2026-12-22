// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestProfileFilter(t *testing.T) {
	t.Parallel()
	doc := func(fields ...any) *types.Document { return must.NotFail(types.NewDocument(fields...)) }
	array := func(items ...any) *types.Array { return must.NotFail(types.NewArray(items...)) }
	filter := doc("op", "query", "errCode", doc("$exists", false), "nreturned", doc("$gt", int32(0)),
		"$expr", doc("$gt", array("$docsExamined", doc("$multiply", array(int32(10), "$nreturned")))))
	compiled, err := CompileProfileFilter(filter)
	require.NoError(t, err)
	for _, tc := range []struct {
		examined, returned int64
		want               bool
	}{
		{20, 2, false}, {21, 2, true}, {21, 0, false}, {21, 3, false},
	} {
		record := doc("op", "query", "docsExamined", tc.examined, "nreturned", tc.returned)
		matched, err := compiled.Match(t.Context(), record)
		require.NoError(t, err)
		require.Equal(t, tc.want, matched, "%v", tc)
		record.Set("errCode", int32(2))
		matched, err = compiled.Match(t.Context(), record)
		require.NoError(t, err)
		require.False(t, matched)
	}
	// Profiling predicates must not broaden partial index eligibility.
	for _, predicate := range []*types.Document{
		doc("op", doc("$nin", array("insert"))), doc("errCode", doc("$exists", false)),
		doc("$nor", array(doc("op", "remove"))), doc("$expr", doc("$gt", array("$millis", int32(5)))),
	} {
		_, err := CompileProfileFilter(predicate)
		require.NoError(t, err)
		require.Error(t, ValidatePartialFilter(nil, predicate))
	}
}

func TestProfileRegex(t *testing.T) {
	t.Parallel()
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	query := types.Regex{Pattern: "^QUERY$", Options: "i"}
	prefix := types.Regex{Pattern: "^read"}
	filter := doc("op", doc("$in", arr(query, query)), "indexesUsed", doc("$all", arr(prefix)), "ns", doc("$not", types.Regex{Pattern: "^admin"}))
	p, err := CompileProfileFilter(filter)
	require.NoError(t, err)
	require.Len(t, p.patterns, 3)
	require.Error(t, ValidatePartialFilter(nil, filter))
	original := p.Document()
	original.Set("op", "insert")
	require.IsType(t, new(types.Document), must.NotFail(p.Document().Get("op")))
	record := doc("op", "query", "indexesUsed", arr("read_1"), "ns", "reports.items")
	matched, err := p.Match(t.Context(), record)
	require.NoError(t, err)
	require.True(t, matched)
	record.Set("ns", "admin.items")
	matched, err = p.Match(t.Context(), record)
	require.NoError(t, err)
	require.False(t, matched)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = p.Match(ctx, record)
	require.ErrorIs(t, err, context.Canceled)
	for _, n := range []int{32, 33} {
		patterns := types.MakeArray(n)
		for range n {
			patterns.Append(query)
		}
		_, err := CompileProfileFilter(doc("op", doc("$nin", patterns)))
		require.Equal(t, n == 33, err != nil)
	}
	for _, n := range []int{4095, 4096} {
		_, err := CompileProfileFilter(doc("op", doc("$regex", strings.Repeat("x", n), "$options", "i")))
		require.Equal(t, n == 4096, err != nil)
	}
	// A failed match must not turn a negated predicate into a positive match.
	limited, err := CompileProfileFilter(doc("op", doc("$not", types.Regex{Pattern: "(*LIMIT_MATCH=1)^(a+)+b$"})))
	require.NoError(t, err)
	matched, err = limited.Match(t.Context(), doc("op", "aaaaab"))
	require.Error(t, err)
	require.False(t, matched)

	for range 8 {
		t.Run("shared", func(t *testing.T) {
			t.Parallel()
			record := doc("op", "query", "indexesUsed", arr("read_2"), "ns", "reports.items")
			matched, err := p.Match(t.Context(), record)
			require.NoError(t, err)
			require.True(t, matched)
		})
	}
}

func TestProfileExpressions(t *testing.T) {
	t.Parallel()
	doc := func(a ...any) *types.Document { return must.NotFail(types.NewDocument(a...)) }
	arr := func(a ...any) *types.Array { return must.NotFail(types.NewArray(a...)) }
	eq := func(a, b any) *types.Document { return doc("$eq", arr(a, b)) }
	record := doc("op", "query", "ns", "db.cards", "indexesUsed", arr("_id_", "tenant"), "millis", 2.5)
	invalid := doc("$divide", arr(int32(1), int32(0)))
	for _, expr := range []*types.Document{
		doc("$cond", arr(true, true, invalid)),
		doc("$cond", doc("if", doc("$isArray", "$indexesUsed"), "then", eq(doc("$size", "$indexesUsed"), int32(2)), "else", false)),
		doc("$switch", doc("branches", arr(doc("case", doc("$in", arr("$op", arr("query", "getmore"))), "then", true)), "default", invalid)),
		eq(doc("$first", "$indexesUsed"), "_id_"), eq(doc("$last", "$indexesUsed"), "tenant"),
		eq(doc("$arrayElemAt", arr("$indexesUsed", int32(-1))), "tenant"),
		eq(doc("$indexOfArray", arr("$indexesUsed", "tenant")), int32(1)),
		eq(doc("$toUpper", "$op"), "QUERY"), eq(doc("$toLower", "$op"), "query"),
		eq(doc("$strcasecmp", arr("$op", "QUERY")), int32(0)),
		eq(doc("$concat", arr("$ns", ".", "$op")), "db.cards.query"),
		eq(doc("$strLenCP", "$ns"), int32(8)), eq(doc("$strLenBytes", "$ns"), int32(8)),
		eq(doc("$substrCP", arr("$ns", int32(3), int32(5))), "cards"),
		eq(doc("$substrBytes", arr("$ns", int32(3), int32(5))), "cards"),
		eq(doc("$indexOfCP", arr("$ns", ".")), int32(2)), eq(doc("$indexOfBytes", arr("$ns", ".")), int32(2)),
		eq(doc("$round", "$millis"), 2.0), eq(doc("$trunc", "$millis"), 2.0),
		eq(doc("$floor", "$millis"), 2.0), eq(doc("$ceil", "$millis"), 3.0),
	} {
		f, err := CompileProfileFilter(doc("$expr", expr))
		require.NoError(t, err, "%v", expr)
		matched, err := f.Match(t.Context(), record)
		require.NoError(t, err, "%v", expr)
		require.True(t, matched, "%v", expr)
	}
	// A known field can be absent on an individual record. Guarding
	// $size must avoid evaluating it when no index list is available.
	guard := doc("$cond", arr(doc("$isArray", "$indexesUsed"), doc("$gte", arr(doc("$size", "$indexesUsed"), int32(2))), false))
	f, err := CompileProfileFilter(doc("$expr", doc("$switch", doc("branches", arr(
		doc("case", doc("$in", arr("$op", arr("query", "getmore"))), "then", guard),
		doc("case", eq("$op", "insert"), "then", doc("$gte", arr("$ninserted", int32(100)))),
	), "default", false))))
	require.NoError(t, err)
	for _, tc := range []struct {
		row  *types.Document
		want bool
	}{
		{record, true}, {doc("op", "getmore"), false}, {doc("op", "insert", "ninserted", int32(100)), true},
		{doc("op", "insert", "ninserted", int32(99)), false}, {doc("op", "update"), false},
	} {
		matched, err := f.Match(t.Context(), tc.row)
		require.NoError(t, err)
		require.Equal(t, tc.want, matched)
	}
	for _, expr := range []*types.Document{
		doc("$cond", arr(true, true, "$missingMetric")),
		doc("$cond", doc("if", true, "then", true, "else", doc("$function", doc()))),
		doc("$switch", doc("branches", arr(doc("case", true, "then", true), doc("case", false, "then", "$unknown")))),
		doc("$switch", doc("branches", arr(doc("case", true)))),
		doc("$cond", arr(true, false)), doc("$in", arr("$op")),
		doc("$cond", doc("if", true, "then", true, "else", doc("field", true, "$function", doc()))),
	} {
		_, err := CompileProfileFilter(doc("$expr", expr))
		require.Error(t, err, "%v", expr)
	}
}

func TestProfileExpressionScopes(t *testing.T) {
	// Run serially so other parallel tests do not consume the 10 ms
	// Match deadline while the first expression loads timezone data.
	doc := func(a ...any) *types.Document { return must.NotFail(types.NewDocument(a...)) }
	arr := func(a ...any) *types.Array { return must.NotFail(types.NewArray(a...)) }
	eq := func(a, b any) *types.Document { return doc("$eq", arr(a, b)) }
	ts := time.Date(2024, 2, 29, 23, 15, 12, 345000000, time.UTC)
	record := doc("ts", ts, "op", "query", "millis", int32(12), "indexesUsed", arr("tenant", "rank"))
	floor := doc("$dateTrunc", doc("date", "$ts", "unit", "hour"))
	dateText := doc("$dateToString", doc("date", "$ts", "format", "%Y-%m-%d"))
	scoped, err := CompileProfileFilter(doc("$expr", doc("$map", doc("input", "$indexesUsed", "in", "$$this"))))
	require.NoError(t, err)
	require.True(t, scoped.scoped)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	match, err := scoped.Match(ctx, record)
	require.ErrorIs(t, err, context.Canceled)
	require.False(t, match)
	// Helsinki is two hours ahead of UTC on this date.
	vars := doc("hour", doc("$hour", doc("date", "$$ROOT.ts", "timezone", "Europe/Helsinki")),
		"count", doc("$convert", doc("input", "$$CURRENT.ninserted", "to", "long", "onNull", int32(0))))
	outside := doc("$or", arr(doc("$lt", arr("$$hour", int32(8))), doc("$gte", arr("$$hour", int32(18)))))
	body := doc("$and", arr(doc("$gte", arr("$$count", int32(100))), outside))
	afterHours, err := CompileProfileFilter(doc("$expr", doc("$let", doc("vars", vars, "in", body))))
	require.NoError(t, err)
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{ts, true}, {ts.Add(7 * time.Hour), false}, {ts.Add(17 * time.Hour), true},
	} {
		matched, err := afterHours.Match(t.Context(), doc("ts", tc.at, "ninserted", int32(100)))
		require.NoError(t, err)
		require.Equal(t, tc.want, matched)
	}
	for _, expr := range []*types.Document{
		eq("$$ROOT.op", "$$CURRENT.op"),
		eq(doc("$year", "$ts"), int32(2024)),
		eq(doc("$dayOfMonth", doc("date", "$ts", "timezone", "+02:00")), int32(1)),
		eq(doc("$dateDiff", doc("startDate", floor, "endDate", "$ts", "unit", "minute")), int32(15)),
		eq(doc("$dateAdd", doc("startDate", doc("$dateSubtract", doc("startDate", "$ts", "unit", "day", "amount", int32(1))), "unit", "day", "amount", int32(1))), "$ts"),
		eq(dateText, "2024-02-29"),
		eq(doc("$dateFromString", doc("dateString", dateText)), doc("$dateFromParts", doc("year", int32(2024), "month", int32(2), "day", int32(29)))),
		eq(doc("$let", doc("vars", doc("parts", doc("$dateToParts", doc("date", "$ts"))), "in", "$$parts.millisecond")), int32(345)),
		eq(doc("$convert", doc("input", "$op", "to", "int", "onError", int32(-1))), int32(-1)),
		eq(doc("$convert", doc("input", "$errCode", "to", "int", "onNull", int32(0))), int32(0)),
		eq(doc("$toDate", doc("$toLong", "$ts")), "$ts"),
		eq(doc("$toInt", doc("$toString", "$millis")), "$millis"),
		eq(doc("$toDouble", doc("$toDecimal", "$millis")), 12.0),
		eq(doc("$toBool", "$millis"), true),
		eq(doc("$map", doc("input", "$indexesUsed", "as", "idx", "in", doc("$toUpper", "$$idx"))), arr("TENANT", "RANK")),
		eq(doc("$filter", doc("input", "$indexesUsed", "cond", eq("$$this", "rank"))), arr("rank")),
		eq(doc("$reduce", doc("input", "$indexesUsed", "initialValue", int32(0), "in", doc("$add", arr("$$value", doc("$strLenCP", "$$this"))))), int32(10)),
	} {
		f, err := CompileProfileFilter(doc("$expr", expr))
		require.NoError(t, err, "%v", expr)
		matched, err := f.Match(t.Context(), record)
		require.NoError(t, err, "%v", expr)
		require.True(t, matched, "%v", expr)
	}
	for _, expr := range []*types.Document{
		eq("$$ROOT.missingMetric", true), eq("$$CURRENT.missingMetric", true),
		doc("$let", doc("vars", doc("a", true, "b", "$$a"), "in", "$$b")),
		doc("$let", doc("vars", doc("x", "$op"), "in", "$$y")),
		doc("$filter", doc("input", "$$this", "cond", true)),
		doc("$map", doc("input", "$indexesUsed", "as", "idx", "in", "$$this")),
		doc("$reduce", doc("input", "$indexesUsed", "initialValue", "$$value", "in", "$$this")),
		doc("$convert", doc("input", int32(1), "to", "int", "onError", doc("$function", doc()))),
		doc("$dateAdd", doc("startDate", "$ts", "amount", int32(1))),
	} {
		_, err := CompileProfileFilter(doc("$expr", expr))
		require.Error(t, err, "%v", expr)
	}
}

func TestProfileSystemVariables(t *testing.T) {
	t.Parallel()
	doc := func(a ...any) *types.Document { return must.NotFail(types.NewDocument(a...)) }
	arr := func(a ...any) *types.Array { return must.NotFail(types.NewArray(a...)) }
	record := doc("op", "query")
	for _, name := range []string{"$$NOW", "$$USER_ROLES", "$$CLUSTER_TIME", "$$JS_SCOPE"} {
		expr := doc("$cond", arr(doc("$eq", arr("$op", "query")), true, doc("$ifNull", arr(name, true))))
		filter, err := CompileProfileFilter(doc("$expr", expr))
		require.NoError(t, err, name)
		matched, err := filter.Match(t.Context(), record)
		require.NoError(t, err, name)
		require.True(t, matched, name)
		matched, err = filter.Match(t.Context(), doc("op", "insert"))
		require.Error(t, err, name)
		require.False(t, matched, name)
	}
	for _, name := range []string{"$$REMOVE", "$$SEARCH_META", "$$SEARCH_META.count", "$$REMOVE.x"} {
		filter, err := CompileProfileFilter(doc("$expr", doc("$eq", arr(doc("$type", name), "missing"))))
		require.NoError(t, err, name)
		matched, err := filter.Match(t.Context(), record)
		require.NoError(t, err, name)
		require.True(t, matched, name)
	}
	for _, name := range []string{"$$NOWx", "$$KEEP", "$$PRUNE", "$$DESCEND"} {
		_, err := CompileProfileFilter(doc("$expr", doc("$cond", arr(true, true, name))))
		require.Error(t, err, name)
	}
}
