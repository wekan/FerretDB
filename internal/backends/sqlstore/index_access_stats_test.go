// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package sqlstore

import (
	"sync"
	"testing"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/stretchr/testify/require"
)

func TestSharedIndexUsage(t *testing.T) {
	t.Parallel()
	c := collection{usage: &indexUsage{}, database: "db", name: "items"}
	c.resetUsage([]string{"a", "b"}, false)
	generation := c.usageGeneration()
	plan := readPlan{candidates: []backends.IndexInfo{
		{Name: "compound", Key: []backends.IndexKeyPair{{Field: "v"}, {Field: "tag"}}},
		{Name: "b", Key: []backends.IndexKeyPair{{Field: "v", Descending: true}}},
		{Name: "a", Key: []backends.IndexKeyPair{{Field: "v"}}},
	}}
	plan.field("v")
	plan.field("v")
	plan.field("unindexed")
	require.Equal(t, map[string]bool{"a": true}, plan.used)
	c.recordUsage(generation, plan)
	c.recordUsage(generation, readPlan{used: map[string]bool{"b": true}})
	c.resetUsage([]string{"a"}, true)
	c.resetUsage([]string{"a"}, false)
	c.recordUsage(generation, plan)
	counts := c.usage.counters[namespace{"db", "items"}].counts
	require.Zero(t, counts["a"].ops)
	require.EqualValues(t, 1, counts["b"].ops)
	c.recordUsage(c.usageGeneration(), plan)
	require.EqualValues(t, 1, counts["a"].ops)

	t.Run("ConcurrentFirstProbes", func(t *testing.T) {
		c := collection{usage: &indexUsage{}, database: "db", name: "items"}
		c.resetUsage([]string{"a", "b"}, false)
		generation := c.usageGeneration()
		var wg sync.WaitGroup
		for _, name := range []string{"a", "b"} {
			var p readPlan
			p.identify(name, name+"-version")
			p.add(name)
			for range 16 {
				wg.Go(func() { c.recordUsage(generation, p) })
			}
		}
		wg.Wait()
		counts := c.usage.counters[namespace{"db", "items"}].counts
		require.EqualValues(t, 16, counts["a"].ops)
		require.EqualValues(t, 16, counts["b"].ops)
		before := c.usageGeneration()
		c.resetUsage([]string{"a"}, true)
		var delayed readPlan
		delayed.identify("a", "a-version")
		delayed.add("a")
		c.recordUsage(before, delayed)
		require.NotContains(t, counts, "a")
		// Dropping the whole collection removes its generation as well.
		delete(c.usage.counters, namespace{"db", "items"})
		c.recordUsage(before, delayed)
		require.NotContains(t, c.usage.counters, namespace{"db", "items"})
	})
}
