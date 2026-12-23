// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package hana

import (
	"sync"
	"testing"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/stretchr/testify/require"
)

func TestHANAIndexUsage(t *testing.T) {
	t.Parallel()
	c := collection{name: "items", database: "store"}
	doc := func(k string, v any) *types.Document { return must.NotFail(types.NewDocument(k, v)) }
	fields := func(v any, vector bool) probeFields {
		t.Helper()
		f := make(probeFields)
		_, _, err := c.readWithProbes(&backends.QueryParams{Filter: doc("sku", v), VectorPrefilter: vector}, f)
		require.NoError(t, err)
		return f
	}
	u := newIndexUsage()
	key := usageKey{"store", "owner"}
	idx := hashIndex{info: backends.IndexInfo{Name: "sku_1", Key: []backends.IndexKeyPair{{Field: "sku"}}}, oid: 42}
	indexes := []hashIndex{idx}
	probe := func(f probeFields) *hashCounter { counter, _ := u.observe(key, indexes, f); return counter }
	check := func(want int64) {
		t.Helper()
		_, stats := u.observe(key, indexes, nil)
		require.Len(t, stats, 1)
		require.Equal(t, want, stats[0].Ops)
		require.False(t, stats[0].Since.IsZero())
	}
	for _, v := range []any{"abc", doc("$eq", "abc"), doc("$in", must.NotFail(types.NewArray("abc", "def")))} {
		counter := probe(fields(v, false))
		require.NotNil(t, counter)
		counter.ops.Add(1)
	}
	require.Nil(t, probe(fields(doc("$gt", int32(2)), false)))
	require.Nil(t, probe(fields(doc("$in", must.NotFail(types.NewArray(types.Regex{}))), false)))
	require.Nil(t, probe(fields(int32(3), true)))
	require.Nil(t, probe(probeFields{"other": true}))
	check(3)
	delayed := probe(fields("abc", true))
	require.NotNil(t, delayed)
	hidden := true
	u.reset(key.schema, key.owner, backends.IndexModification{IndexExpiration: backends.IndexExpiration{Key: idx.info.Key}, Hidden: &hidden})
	indexes[0].info.Hidden = true
	delayed.ops.Add(1)
	require.Nil(t, probe(fields("abc", false)))
	check(0)
	indexes[0].info.Hidden = false
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() { probe(probeFields{"sku": true}).ops.Add(1) })
	}
	wg.Wait()
	check(24)
	indexes[0].oid++
	check(0)
	probe(probeFields{"sku": true}).ops.Add(1)
	u.drop("store", "different")
	check(1)
	u.drop("store", key.owner)
	check(0)
	u.drop("store", "")
	require.Empty(t, u.counters)
}
