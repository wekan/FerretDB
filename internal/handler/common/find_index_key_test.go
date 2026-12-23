// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestProfileFindKeys(t *testing.T) {
	index := &backends.IndexInfo{Name: "tenant_tags", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "tags", Descending: true}}}
	p := &FindParams{Filter: must.NotFail(types.NewDocument("tenant", "west"))}
	count := FindKeyCounter(p, index, []string{"tenant", "tags"})
	require.NotNil(t, count)
	tags := types.MakeArray(3)
	tags.Append("a", "a", "b")
	for tenant, want := range map[string]int{"west": 2, "east": 0} {
		n, err := count(t.Context(), must.NotFail(types.NewDocument("tenant", tenant, "tags", tags)))
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	require.Nil(t, FindKeyCounter(p, index, []string{"tenant"}))
	require.Nil(t, FindKeyCounter(p, nil, nil))
	for _, filter := range []*types.Document{
		must.NotFail(types.NewDocument("tenant", "west", "active", true)),
		must.NotFail(types.NewDocument("tenant", tags)),
		must.NotFail(types.NewDocument("tenant", must.NotFail(types.NewDocument("$ne", "west")))),
	} {
		require.Nil(t, FindKeyCounter(&FindParams{Filter: filter}, index, nil))
	}
	suffix := FindKeyCounter(&FindParams{Filter: must.NotFail(types.NewDocument("tags", "a"))}, index, nil)
	require.NotNil(t, suffix)
	n, err := suffix(t.Context(), must.NotFail(types.NewDocument("tenant", "west", "tags", tags)))
	require.NoError(t, err)
	require.Equal(t, 1, n)
	index.Sparse = true
	count = FindKeyCounter(&FindParams{}, index, nil)
	require.NotNil(t, count)
	for _, tc := range []struct {
		doc  *types.Document
		want int
	}{
		{types.MakeDocument(0), 0},
		{must.NotFail(types.NewDocument("tags", types.Null)), 1},
		{must.NotFail(types.NewDocument("tags", tags)), 2},
	} {
		n, err := count(t.Context(), tc.doc)
		require.NoError(t, err)
		require.Equal(t, tc.want, n)
	}
	index.Sparse = false
	index.PartialFilterExpression = must.NotFail(types.NewDocument("active", true))
	require.Nil(t, FindKeyCounter(p, index, []string{"tenant", "tags"}))
	partialQuery := &FindParams{Filter: must.NotFail(types.NewDocument("tenant", "west", "active", true))}
	count = FindKeyCounter(partialQuery, index, []string{"tenant", "tags", "active"})
	require.NotNil(t, count)
	require.Equal(t, 2, partialQuery.Filter.Len())
	require.Nil(t, FindKeyCounter(&FindParams{Filter: must.NotFail(types.NewDocument("tenant", "west", "active", false))}, index, nil))
	for active, want := range map[bool]int{true: 2, false: 0} {
		n, err := count(t.Context(), must.NotFail(types.NewDocument("tenant", "west", "tags", tags, "active", active)))
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	branches := types.MakeArray(2)
	branches.Append(index.PartialFilterExpression, must.NotFail(types.NewDocument("meta.flag", true)))
	index.PartialFilterExpression = must.NotFail(types.NewDocument("$or", branches))
	require.Nil(t, FindKeyCounter(p, index, []string{"tenant", "tags", "active"}))
	require.NotNil(t, FindKeyCounter(p, index, []string{"tenant", "tags", "active", "meta"}))
	index.PartialFilterExpression = nil
	index.Key[1].Hashed = true
	require.Nil(t, FindKeyCounter(p, index, nil))
}

func TestProfileFindKeysRanges(t *testing.T) {
	index := &backends.IndexInfo{Name: "ranges", Key: []backends.IndexKeyPair{{Field: "group"}, {Field: "obj.n", Descending: true}}}
	doc := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	bounds := doc("$lt", int32(5), "$gte", int32(2))
	arr := types.MakeArray(5)
	arr.Append(int32(1), int32(2), int32(2), int32(4), int32(5))
	count := func(v any) func(context.Context, *types.Document) (int, error) {
		return FindKeyCounter(&FindParams{Filter: doc("group", doc("$gt", int32(0), "$lte", int32(3)), "obj.n", v)}, index, nil)
	}
	for _, tc := range []struct {
		group        int32
		value, query any
		want         int
	}{
		{0, int32(3), bounds, 0}, {3, int32(1), bounds, 0}, {3, int32(2), bounds, 1}, {2, int32(5), bounds, 0},
		{3, arr, bounds, 3}, {3, arr, doc("$elemMatch", bounds), 2},
	} {
		f := count(tc.query)
		require.NotNil(t, f)
		n, err := f(t.Context(), doc("group", tc.group, "obj", doc("n", tc.value)))
		require.NoError(t, err)
		require.Equal(t, tc.want, n)
	}
	shared := types.MakeArray(2)
	shared.Append(doc("obj.n", doc("$lt", int32(2))), doc("obj.n", doc("$gte", int32(4))))
	scoped := FindKeyCounter(&FindParams{Filter: doc("group", int32(1), "$or", shared)}, index, nil)
	require.NotNil(t, scoped)
	for group, want := range map[int32]int{1: 3, 2: 0} {
		n, err := scoped(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	inner := must.NotFail(types.NewArray(doc("$or", shared)))
	outer := must.NotFail(types.NewArray(doc("group", int32(1)), doc("$and", inner)))
	wrapped := doc("$and", outer)
	counter := FindKeyCounter(&FindParams{Filter: wrapped}, index, nil)
	require.NotNil(t, counter)
	for group, want := range map[int32]int{1: 3, 2: 0} {
		hits, err := counter(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, hits)
	}
	require.True(t, wrapped.Has("$and"))
	or := func(parts ...any) *types.Document { return doc("$or", must.NotFail(types.NewArray(parts...))) }
	and := func(parts ...any) *types.Document { return doc("$and", must.NotFail(types.NewArray(parts...))) }
	groups := or(doc("group", int32(1)), doc("group", int32(2)))
	independent := and(groups, doc("$or", shared))
	specific := or(doc("group", int32(1), "$or", shared), doc("group", int32(2), "obj.n", int32(2)))
	for _, tc := range []struct {
		filter *types.Document
		want   []int
	}{
		{independent, []int{3, 3, 0}},
		{specific, []int{3, 1, 0}},
	} {
		counter := FindKeyCounter(&FindParams{Filter: tc.filter}, index, nil)
		require.NotNil(t, counter)
		for i, want := range tc.want {
			hits, err := counter(t.Context(), doc("group", int32(i+1), "obj", doc("n", arr)))
			require.NoError(t, err)
			require.Equal(t, want, hits)
		}
	}
	// Compare the tree and expanded plans on the same small products.
	// Include a scalar range that can reject one branch while its sibling
	// still qualifies, and an alternative that accepts every suffix key.
	for _, filter := range []*types.Document{
		or(independent, specific),
		or(and(groups, or(doc("obj.n", bounds), doc("obj.n", int32(1)))), doc("group", int32(3))),
		and(or(groups, doc("group", int32(4))), or(doc("$or", shared), doc("obj.n", int32(2)))),
	} {
		params := &FindParams{Filter: filter}
		expanded := FindKeyCounter(params, index, nil)
		tree := factoredKeyCounter(params, index, nil)
		require.NotNil(t, expanded)
		require.NotNil(t, tree)
		for group := range int32(6) {
			for _, value := range []any{arr, int32(0), int32(1), int32(2), int32(5)} {
				row := doc("group", group, "obj", doc("n", value))
				want, err := expanded(t.Context(), row)
				require.NoError(t, err)
				got, err := tree(t.Context(), row)
				require.NoError(t, err)
				require.Equal(t, want, got, "filter %v, row %v", filter, row)
			}
		}
	}
	large := types.MakeArray(33)
	for i := range 33 {
		large.Append(doc("group", int32(i)))
	}
	values := types.MakeArray(33)
	for i := range 33 {
		values.Append(doc("obj.n", int32(i)))
	}
	large.Append(doc("group", doc("$eq", int32(1))))
	values.Append(doc("obj.n", doc("$in", must.NotFail(types.NewArray(int32(2), int32(2), int32(40))))))
	query := and(doc("$or", large), doc("$or", values))
	budget := 0
	require.Len(t, profileAlternatives(query, &budget), 1)
	points := FindKeyCounter(&FindParams{Filter: query}, index, nil)
	require.NotNil(t, points)
	for _, tc := range []struct {
		group int32
		value any
		want  int
	}{
		{1, arr, 4}, {32, int32(40), 1}, {33, arr, 0}, {0, int32(41), 0},
	} {
		hits, err := points(t.Context(), doc("group", tc.group, "obj", doc("n", tc.value)))
		require.NoError(t, err)
		require.Equal(t, tc.want, hits)
	}
	require.Equal(t, 34, values.Len())
	// Never turn correlated pairs into the cross product of their fields.
	pairs := or(doc("group", int32(1), "obj.n", int32(2)), doc("group", int32(2), "obj.n", int32(3)))
	correlated := FindKeyCounter(&FindParams{Filter: and(pairs, doc("$expr", true))}, index, nil)
	require.NotNil(t, correlated)
	miss, err := correlated(t.Context(), doc("group", int32(1), "obj", doc("n", int32(3))))
	require.NoError(t, err)
	require.Zero(t, miss)
	for _, invalid := range []any{
		types.Regex{Pattern: "x"}, arr, doc("$in", must.NotFail(types.NewArray(arr))), doc("$eq", arr),
	} {
		mixed := and(groups, or(doc("obj.n", int32(2)), doc("obj.n", invalid)))
		require.Nil(t, FindKeyCounter(&FindParams{Filter: mixed}, index, nil))
	}
	// Mixed ranges exceed the expansion budget. Test the independent
	// groups against the same key, including overlaps and misses.
	large.Append(doc("group", doc("$lt", int32(1))))
	values.Append(doc("obj.n", doc("$gt", int32(4))))
	ranges := FindKeyCounter(&FindParams{Filter: query}, index, nil)
	require.NotNil(t, ranges)
	for _, tc := range []struct {
		group int32
		value any
		want  int
	}{
		{-1, arr, 4}, {33, arr, 0}, {1, int32(100), 1}, {1, int32(-1), 0},
	} {
		hits, err := ranges(t.Context(), doc("group", tc.group, "obj", doc("n", tc.value)))
		require.NoError(t, err)
		require.Equal(t, tc.want, hits)
	}
	// The first alternative exceeds the expansion budget. A second
	// alternative can overlap it or match a key outside its intervals.
	nested := or(query, doc("group", int32(1), "obj.n", int32(2)), doc("group", int32(33), "obj.n", int32(4)))
	nestedCount := FindKeyCounter(&FindParams{Filter: nested}, index, nil)
	require.NotNil(t, nestedCount)
	for group, want := range map[int32]int{1: 4, 33: 1, 34: 0} {
		hits, err := nestedCount(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, hits)
	}
	require.Nil(t, FindKeyCounter(&FindParams{Filter: or(query, doc("$expr", true))}, index, nil))
	alternate := FindKeyCounter(&FindParams{Filter: or(query, doc("obj.n", int32(2)))}, index, nil)
	require.NotNil(t, alternate)
	for group, want := range map[int32]int{1: 4, 33: 1} {
		hits, err := alternate(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, hits)
	}
	require.Nil(t, FindKeyCounter(&FindParams{Filter: nested}, index, []string{"group"}))
	require.Nil(t, FindKeyCounter(&FindParams{Filter: query}, index, []string{"group"}))
	overlap := FindKeyCounter(&FindParams{Filter: and(query, doc("group", int32(1)))}, index, nil)
	require.NotNil(t, overlap)
	for group, want := range map[int32]int{1: 4, 2: 0} {
		got, err := overlap(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, overlapErr := overlap(t.Context(), doc("group", arr, "obj", doc("n", int32(1))))
	require.Error(t, overlapErr)
	// Two mixed unions on the same path exceed the product budget.
	other := types.MakeArray(35)
	for i := range 34 {
		other.Append(doc("group", int32(i+30)))
	}
	other.Append(doc("group", doc("$gt", int32(60))))
	mixedOverlap := FindKeyCounter(&FindParams{Filter: and(doc("$or", large), doc("$or", other))}, index, nil)
	require.NotNil(t, mixedOverlap)
	for group, want := range map[int32]int{29: 0, 30: 4, 32: 4, 33: 0, 61: 0} {
		got, err := mixedOverlap(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	pointsOverlap := FindKeyCounter(&FindParams{Filter: and(groups, or(doc("group", int32(2)), doc("group", int32(3))))}, index, nil)
	require.NotNil(t, pointsOverlap)
	for group, want := range map[int32]int{1: 0, 2: 4, 3: 0} {
		got, err := pointsOverlap(t.Context(), doc("group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	require.Nil(t, FindKeyCounter(&FindParams{Filter: and(query, doc("missing", true))}, index, nil))
	wider := &backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "group"}, {Field: "obj.n"}}}
	skipped := FindKeyCounter(&FindParams{Filter: query}, wider, nil)
	require.NotNil(t, skipped)
	hits, err := skipped(t.Context(), doc("tenant", arr, "group", int32(1), "obj", doc("n", int32(2))))
	require.NoError(t, err)
	require.Equal(t, 4, hits)
	require.Nil(t, FindKeyCounter(&FindParams{Filter: query}, wider, []string{"group", "obj"}))
	tenantCount := FindKeyCounter(&FindParams{Filter: and(doc("tenant", int32(7)), nested)}, wider, nil)
	require.NotNil(t, tenantCount)
	for tenant, want := range map[int32]int{7: 1, 8: 0} {
		hits, err := tenantCount(t.Context(), doc("tenant", tenant, "group", int32(33), "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, hits)
	}
	paired := types.MakeArray(33)
	for i := range 33 {
		paired.Append(doc("tenant", int32(i), "group", int32(i+1)))
	}
	combined := and(doc("$or", paired), doc("$or", values))
	countPairs := FindKeyCounter(&FindParams{Filter: combined}, wider, nil)
	require.NotNil(t, countPairs)
	for group, want := range map[int32]int{2: 4, 3: 0} {
		hits, err := countPairs(t.Context(), doc("tenant", int32(1), "group", group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.Equal(t, want, hits)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = countPairs(ctx, doc("tenant", int32(1), "group", int32(2), "obj", doc("n", arr)))
	require.ErrorIs(t, err, context.Canceled)
	paired.Append(doc("tenant", int32(50)))
	// Omitting the middle field still checks the trailing value.
	middle := FindKeyCounter(&FindParams{Filter: combined}, wider, nil)
	require.NotNil(t, middle)
	for _, tc := range []struct{ tenant, group, value, want int32 }{
		{50, 90, 2, 1}, {50, 90, -1, 0}, {1, 90, 2, 0}, {1, 2, 2, 1},
	} {
		got, err := middle(t.Context(), doc("tenant", tc.tenant, "group", tc.group, "obj", doc("n", tc.value)))
		require.NoError(t, err)
		require.EqualValues(t, tc.want, got)
	}
	trailing := &backends.IndexInfo{Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "obj.n"}, {Field: "group"}}}
	prefixes := FindKeyCounter(&FindParams{Filter: combined}, trailing, nil)
	require.NotNil(t, prefixes)
	for _, tc := range []struct{ tenant, group, want int32 }{
		{50, 90, 4}, {1, 2, 4}, {1, 90, 0}, {99, 2, 0},
	} {
		hits, err := prefixes(t.Context(), doc("tenant", tc.tenant, "group", tc.group, "obj", doc("n", arr)))
		require.NoError(t, err)
		require.EqualValues(t, tc.want, hits)
	}
	paired.Append(doc("group", int32(2)))
	mixedPositions := FindKeyCounter(&FindParams{Filter: combined}, trailing, nil)
	require.NotNil(t, mixedPositions)
	hits, err = mixedPositions(t.Context(), doc("tenant", int32(99), "group", int32(2), "obj", doc("n", arr)))
	require.NoError(t, err)
	require.Equal(t, 4, hits)
	require.Nil(t, FindKeyCounter(&FindParams{Filter: or(groups, doc("$expr", true))}, index, nil))
	outer.Append(doc("$or", shared))
	repeated := FindKeyCounter(&FindParams{Filter: wrapped}, index, nil)
	require.NotNil(t, repeated)
	_, err = repeated(t.Context(), doc("group", int32(1), "obj", doc("n", arr)))
	require.Error(t, err)
	_, err = repeated(t.Context(), doc("group", int32(1), "obj", must.NotFail(types.NewArray(doc("n", int32(2))))))
	require.Error(t, err)

	branches := types.MakeArray(2)
	branches.Append(doc("obj.n", doc("$gte", int32(2))), doc("obj.n", doc("$lt", int32(5))))
	conjunct := &FindParams{Filter: doc("group", int32(1), "$and", branches)}
	f := FindKeyCounter(conjunct, index, nil)
	require.NotNil(t, f)
	n, err := f(t.Context(), doc("group", int32(1), "obj", doc("n", int32(1))))
	require.NoError(t, err)
	require.Zero(t, n)
	require.True(t, conjunct.Filter.Has("$and"))
	alternatives := types.MakeArray(2)
	alternatives.Append(doc("group", int32(1), "obj.n", doc("$elemMatch", bounds)), doc("group", int32(1), "obj.n", doc("$gte", int32(4))))
	union := FindKeyCounter(&FindParams{Filter: doc("$or", alternatives)}, index, nil)
	require.NotNil(t, union)
	n, err = union(t.Context(), doc("group", int32(1), "obj", doc("n", arr)))
	require.NoError(t, err)
	require.Equal(t, 3, n)
	alternatives.Append(doc("unindexed", true))
	require.Nil(t, FindKeyCounter(&FindParams{Filter: doc("$or", alternatives)}, index, nil))
	conflicting := types.MakeArray(2)
	conflicting.Append(doc("obj.n", doc("$elemMatch", bounds)), doc("obj.n", doc("$elemMatch", bounds)))
	require.Nil(t, FindKeyCounter(&FindParams{Filter: doc("group", int32(1), "$and", conflicting)}, index, nil))
	require.Nil(t, count(doc("$lt", int32(3), "$lte", int32(4))))
	require.Nil(t, count(doc("$gt", int32(3), "$lt", arr)))
	require.Nil(t, count(doc("$elemMatch", doc("$ne", int32(3)))))
}

func TestProfileFindKeysHashBounds(t *testing.T) {
	doc := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	const bucket = int64(9174449368162552349)
	index := &backends.IndexInfo{Key: []backends.IndexKeyPair{
		{Field: "tenant"}, {Field: "value", Hashed: true}, {Field: "rank", Descending: true},
	}}
	key := func(tenant string, value any, rank int32) *types.Document {
		return doc("tenant", tenant, "value", value, "rank", rank)
	}
	params := &FindParams{Min: key("east", bucket, 2), Max: key("east", bucket, 0)}
	count := FindKeyCounter(params, index, nil)
	require.NotNil(t, count)
	for _, tc := range []struct {
		doc  *types.Document
		want int
	}{
		{key("east", 7.1, 2), 1}, {key("east", 7.9, 1), 1},
		{key("east", 7.1, 0), 0}, {key("east", 7.1, 3), 0},
		{key("west", 7.1, 1), 0}, {key("east", 8.0, 1), 0},
	} {
		hits, err := count(t.Context(), tc.doc)
		require.NoError(t, err)
		require.Equal(t, tc.want, hits)
	}
	require.Nil(t, FindKeyCounter(params, index, []string{"tenant", "value"}))
	require.Nil(t, FindKeyCounter(&FindParams{}, index, nil))
	require.Nil(t, FindKeyCounter(&FindParams{Min: params.Max, Max: params.Min}, index, nil))
	require.Nil(t, FindKeyCounter(&FindParams{Min: params.Min, Filter: doc("tenant", "east")}, index, nil))
	for _, bound := range []*FindParams{{Min: params.Min}, {Max: params.Max}} {
		counter := FindKeyCounter(bound, index, nil)
		require.NotNil(t, counter)
		hits, err := counter(t.Context(), key("east", 7.1, 1))
		require.NoError(t, err)
		require.Equal(t, 1, hits)
	}
}

func TestProfileFindKeysUnion(t *testing.T) {
	doc := func(k string, v any) *types.Document { return must.NotFail(types.NewDocument(k, v)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	indexes := []backends.IndexInfo{
		{Name: "tags", Key: []backends.IndexKeyPair{{Field: "tags"}}},
		{Name: "state", Key: []backends.IndexKeyPair{{Field: "state"}}},
	}
	filter := doc("$or", arr(doc("tags", "a"), doc("state", "open"), doc("tags", doc("$in", arr("a", "b")))))
	filters := ProfileUnionFilters(filter, indexes)
	require.Len(t, filters, 2)
	row := must.NotFail(types.NewDocument("tags", arr("a", "a", "b", "c"), "state", "open"))
	for i, want := range []int{2, 1} {
		count := FindKeyCounter(&FindParams{Filter: filters[i]}, &indexes[i], nil)
		require.NotNil(t, count)
		got, err := count(t.Context(), row)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	// Uncovered predicates, unused indexes and ambiguous prefixes must
	// leave the counter unknown.
	require.Nil(t, ProfileUnionFilters(doc("$or", arr(doc("tags", "a"), doc("other", int32(1)))), indexes))
	require.Nil(t, ProfileUnionFilters(doc("$or", arr(doc("tags", "a"), doc("tags", "b"))), indexes))
	extra := backends.IndexInfo{Name: "tags_rank", Key: []backends.IndexKeyPair{{Field: "tags"}, {Field: "rank"}}}
	require.Nil(t, ProfileUnionFilters(filter, append(indexes, extra)))
}

func TestProfileFindKeysHashUnion(t *testing.T) {
	doc := func(kv ...any) *types.Document { return must.NotFail(types.NewDocument(kv...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	idx := &backends.IndexInfo{Name: "tenant_hash", Key: []backends.IndexKeyPair{{Field: "tenant"}, {Field: "meta.v", Hashed: true}}}
	filter := doc("$or", arr(
		doc("tenant", "west", "meta.v", doc("$in", arr(7.1, 7.1, 7.9))),
		doc("tenant", "west", "meta.v", 7.2),
		doc("tenant", "east", "meta.v", 9.1),
	))
	count := HashUnionKeyCounter(filter, idx, []string{"tenant", "meta"})
	require.NotNil(t, count)
	for _, tc := range []struct {
		tenant string
		v      float64
		want   int
	}{
		{"west", 7.8, 1}, {"east", 7.8, 0}, {"east", 9.9, 1}, {"west", 9.9, 0},
	} {
		n, err := count(t.Context(), doc("tenant", tc.tenant, "meta", doc("v", tc.v)))
		require.NoError(t, err)
		require.Equal(t, tc.want, n)
	}
	// A single compound path can also answer the leading key alone.
	mixed := doc("$or", arr(doc("tenant", "west"), doc("tenant", "west", "meta.v", 7.1), doc("tenant", "east", "meta.v", 9.1)))
	single := HashUnionKeyCounter(mixed, idx, nil)
	require.NotNil(t, single)
	for _, tc := range []struct {
		tenant string
		v      float64
		want   int
	}{
		{"west", 7.8, 1}, {"west", 2.0, 1}, {"east", 7.8, 0}, {"east", 9.9, 1},
	} {
		n, err := single(t.Context(), doc("tenant", tc.tenant, "meta", doc("v", tc.v)))
		require.NoError(t, err)
		require.Equal(t, tc.want, n)
	}
	require.Nil(t, HashUnionKeyCounter(doc("tenant", doc("$eq", "west", "$ne", "east")), idx, nil))
	require.Nil(t, HashUnionKeyCounter(filter, idx, []string{"meta"}))
	require.Nil(t, HashUnionKeyCounter(doc("meta.v", 7.1), idx, nil))
	require.Nil(t, HashUnionKeyCounter(doc("tenant", "west", "meta.v", doc("$gt", 7.1)), idx, nil))
}

func TestProfileFindKeysSharedPrefixes(t *testing.T) {
	doc := func(kv ...any) *types.Document { return must.NotFail(types.NewDocument(kv...)) }
	union := func(arms ...any) *types.Document { return doc("$or", must.NotFail(types.NewArray(arms...))) }
	idx := func(fields ...string) backends.IndexInfo {
		var index backends.IndexInfo
		for _, field := range fields {
			index.Key = append(index.Key, backends.IndexKeyPair{Field: field})
		}
		return index
	}
	a, ab, abc := idx("a"), idx("a", "b"), idx("a", "b", "c")
	first := doc("a", "one")
	second := doc("b", "two", "a", "one")
	third := doc("a", "one", "c", "three", "b", "two")
	filter := union(second, third, first)
	row := doc("a", "one", "b", "two", "c", must.NotFail(types.NewArray("three", "four")))
	for _, indexes := range [][]backends.IndexInfo{{abc, ab, a}, {a, abc, ab}, {ab, a, abc}} {
		filters := ProfileUnionFilters(filter, indexes)
		require.Len(t, filters, 3)
		for i, index := range indexes {
			group := must.NotFail(filters[i].Get("$or")).(*types.Array)
			require.Equal(t, 1, group.Len())
			require.Equal(t, len(index.Key), must.NotFail(group.Get(0)).(*types.Document).Len())
			count := FindKeyCounter(&FindParams{Filter: filters[i]}, &index, nil)
			require.NotNil(t, count)
			got, err := count(t.Context(), row)
			require.NoError(t, err)
			require.Equal(t, 1, got)
		}
	}
	// Repeated fully constrained branches may share an index.
	require.Len(t, ProfileUnionFilters(union(first, second, second), []backends.IndexInfo{a, ab}), 2)
	// Two possible placements, or two indexes needing the same sole branch.
	require.Nil(t, ProfileUnionFilters(union(first, doc("a", "two"), second), []backends.IndexInfo{a, ab}))
	require.Nil(t, ProfileUnionFilters(union(first, third, third), []backends.IndexInfo{a, ab, abc}))
}

// Compare the planner with exhaustive enumeration for every eligibility
// matrix of four alternatives and three indexes, including empty rows.
func TestProfileFindKeysAssignment(t *testing.T) {
	const branches, indexes = 4, 3
	for mask := 0; mask < 1<<(branches*indexes); mask++ {
		choices := make([][]int, branches)
		for b := range branches {
			for i := range indexes {
				if mask&(1<<(b*indexes+i)) != 0 {
					choices[b] = append(choices[b], i)
				}
			}
		}
		var want []int
		var path [branches]int
		solutions := 0
		var visit func(int, int)
		visit = func(b, used int) {
			if b == branches {
				if used == (1<<indexes)-1 {
					solutions++
					want = append([]int(nil), path[:]...)
				}
				return
			}
			for _, i := range choices[b] {
				path[b] = i
				visit(b+1, used|1<<i)
			}
		}
		visit(0, 0)
		if solutions != 1 {
			want = nil
		}
		require.Equal(t, want, assignUnionBranches(choices, indexes), "choices %v", choices)
	}
}

func TestProfileFindKeysSiblingElements(t *testing.T) {
	doc := func(kv ...any) *types.Document { return must.NotFail(types.NewDocument(kv...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	idx := &backends.IndexInfo{Name: "items", Key: []backends.IndexKeyPair{{Field: "items.code"}, {Field: "items.qty"}}}
	pair := func(code string, qty any) *types.Document { return doc("code", code, "qty", qty) }
	elem := func(child *types.Document) *types.Document { return doc("items", doc("$elemMatch", child)) }
	filter := doc("$or", arr(elem(pair("a", doc("$gte", int32(2), "$lt", int32(5)))), elem(pair("b", int32(1))), elem(pair("a", int32(3)))))
	count := FindKeyCounter(&FindParams{Filter: filter}, idx, nil)
	require.NotNil(t, count)
	row := doc("items", arr(pair("a", int32(1)), pair("b", int32(3)), pair("a", int32(3)), pair("a", int32(3)), pair("b", int32(1))))
	n, err := count(t.Context(), row)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	split := doc("items", arr(pair("a", int32(1)), pair("b", int32(3))))
	n, err = count(t.Context(), split)
	require.NoError(t, err)
	require.Zero(t, n)
	// A skipped leading key requires the factored evaluator.
	wider := &backends.IndexInfo{Key: append([]backends.IndexKeyPair{{Field: "tenant"}}, idx.Key...)}
	factored := FindKeyCounter(&FindParams{Filter: filter}, wider, nil)
	require.NotNil(t, factored)
	n, err = factored(t.Context(), row)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	// A union on another index must preserve the element scope.
	grouped := ProfileUnionFilters(doc("$or", arr(filter, doc("state", "open"))), []backends.IndexInfo{*idx, {Key: []backends.IndexKeyPair{{Field: "state"}}}})
	require.Len(t, grouped, 2)
	first := FindKeyCounter(&FindParams{Filter: grouped[0]}, idx, nil)
	require.NotNil(t, first)
	n, err = first(t.Context(), split)
	require.NoError(t, err)
	require.Zero(t, n)
	for _, bad := range []*types.Document{
		doc("items.code", "a", "items.qty", int32(3)),
		elem(doc("code", "a", "other", true)),
		elem(pair("a", doc("$ne", int32(2)))),
		doc("$and", arr(elem(doc("code", "a")), elem(doc("qty", int32(3))))),
	} {
		require.Nil(t, FindKeyCounter(&FindParams{Filter: bad}, idx, nil), "%v", bad)
	}
}

func TestProfileFindKeysNestedElements(t *testing.T) {
	doc := func(kv ...any) *types.Document { return must.NotFail(types.NewDocument(kv...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	idx := &backends.IndexInfo{Name: "pairs", Key: []backends.IndexKeyPair{{Field: "orders.items.code"}, {Field: "orders.items.qty"}}}
	pair := func(code string, qty int32) *types.Document { return doc("code", code, "qty", qty) }
	elem := func(field string, child *types.Document) *types.Document { return doc(field, doc("$elemMatch", child)) }
	filter := elem("orders", elem("items", pair("a", 3)))
	pred := indexPredicate(idx.Key, filter)
	require.True(t, pred([]any{"a", int32(3)}))
	require.True(t, pred([]any{"a", int32(1)}))
	count := FindKeyCounter(&FindParams{Filter: filter}, idx, nil)
	require.NotNil(t, count)
	row := doc("orders", arr(doc("items", arr(pair("a", 1), pair("b", 3))), doc("items", arr(pair("a", 3), pair("a", 3)))))
	n, err := count(t.Context(), row)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	// A common outer element alone cannot correlate nested siblings.
	outer := elem("orders", doc("items.code", "a", "items.qty", int32(3)))
	require.True(t, indexPredicate(idx.Key, outer)([]any{"a", int32(1)}))
	require.NotNil(t, FindKeyCounter(&FindParams{Filter: outer}, idx, nil))
	direct := elem("orders.items", pair("a", 3))
	require.False(t, indexPredicate(idx.Key, direct)([]any{"a", int32(1)}))
	west := doc("orders", arr(doc("zone", "west", "items", arr(pair("a", 1), pair("b", 3), pair("b", 5)))))
	mixed := &backends.IndexInfo{Key: append([]backends.IndexKeyPair{{Field: "orders.zone"}}, idx.Key...)}
	for _, tc := range []struct {
		filter *types.Document
		want   int
	}{
		{elem("orders", doc("zone", "west", "items", doc("$elemMatch", pair("b", 5)))), 3},
		{elem("orders", doc("zone", "west", "items.code", "b", "items.qty", int32(5))), 2},
	} {
		counter := FindKeyCounter(&FindParams{Filter: tc.filter}, mixed, nil)
		require.NotNil(t, counter)
		total, err := counter(t.Context(), west)
		require.NoError(t, err)
		require.Equal(t, tc.want, total)
	}
	// A direct match on the inner array intersects both endpoints.
	r := doc("$gte", int32(3), "$lt", int32(5))
	keys := []backends.IndexKeyPair{{Field: "orders.items.qty"}, {Field: "orders.items.code"}}
	inner := doc("qty", r, "code", "b")
	nestedRange := indexPredicate(keys, elem("orders", elem("items", inner)))
	directRange := indexPredicate(keys, elem("orders.items", inner))
	require.True(t, nestedRange([]any{int32(1), "a"}))
	require.False(t, nestedRange([]any{int32(5), "b"}))
	require.False(t, directRange([]any{int32(1), "b"}))
	require.False(t, directRange([]any{int32(3), "a"}))
	require.True(t, directRange([]any{int32(3), "b"}))
	// Separate inner clauses can select different items at the same path.
	separate := doc("$and", arr(elem("orders", elem("items", doc("code", "a"))), elem("orders.items", doc("qty", int32(3)))))
	require.True(t, indexPredicate(idx.Key, separate)([]any{"a", int32(1)}))
	require.Nil(t, FindKeyCounter(&FindParams{Filter: separate}, idx, nil))
}

func TestProfileFindKeysDottedRange(t *testing.T) {
	doc := func(kv ...any) *types.Document { return must.NotFail(types.NewDocument(kv...)) }
	arr := func(v ...any) *types.Array { return must.NotFail(types.NewArray(v...)) }
	quantity := func(n int32) *types.Document { return doc("qty", n) }
	order := func(items any) *types.Document { return doc("zone", "west", "items", items) }
	r := doc("$lte", int32(4), "$gt", int32(2))
	filter := doc("orders", doc("$elemMatch", doc("zone", "west", "items.qty", r)))
	split := doc("orders", arr(order(arr(quantity(1), quantity(5)))))
	scalar := doc("orders", arr(order(quantity(1)), order(quantity(3)), order(quantity(5))))
	zone := backends.IndexKeyPair{Field: "orders.zone"}
	qty := backends.IndexKeyPair{Field: "orders.items.qty"}
	for _, keys := range [][]backends.IndexKeyPair{{zone, qty}, {qty, zone}} {
		counter := FindKeyCounter(&FindParams{Filter: filter}, &backends.IndexInfo{Key: keys}, nil)
		require.NotNil(t, counter)
		for _, row := range []*types.Document{split, scalar, split} {
			n, err := counter(t.Context(), row)
			require.NoError(t, err)
			require.Equal(t, 1, n)
		}
	}
}
