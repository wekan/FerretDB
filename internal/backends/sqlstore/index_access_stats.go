// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package sqlstore

import (
	"context"
	"sync"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type namespace struct{ database, name string }
type accessCounter struct {
	ops   int64
	since time.Time
}
type collectionUsage struct {
	generation uint64
	counts     map[string]accessCounter
}

type indexUsage struct {
	sequence uint64
	sync.Mutex
	started  time.Time
	counters map[namespace]*collectionUsage
}

// readPlan collects the user-visible indexes behind shared candidate tables.
type readPlan struct {
	union      []hashBranch
	candidates []backends.IndexInfo
	used       map[string]bool
}

func (p *readPlan) add(name string) {
	if p == nil || name == "" {
		return
	}
	if p.used == nil {
		p.used = make(map[string]bool)
	}
	p.used[name] = true
}

// Shared equality keys can cover several indexes with the same leading
// field. Attribute a probe once to the shortest visible matching index.
func (p *readPlan) field(field string) {
	if p == nil {
		return
	}
	var best backends.IndexInfo
	for _, idx := range p.candidates {
		if _, hashed := hashedEqualityIndex(nil, idx); hashed || equalityField(idx) != field {
			continue
		}
		if best.Name == "" || len(idx.Key) < len(best.Key) || len(idx.Key) == len(best.Key) && idx.Name < best.Name {
			best = idx
		}
	}
	p.add(best.Name)
}

// usageGeneration snapshots the catalog before planning. A query that
// races with DDL must not increment a replacement index's counter.
func (c *collection) usageGeneration() uint64 {
	if c.usage == nil {
		return 0
	}
	c.usage.Lock()
	defer c.usage.Unlock()
	if current := c.usage.counters[namespace{c.database, c.name}]; current != nil {
		return current.generation
	}
	return 0
}

// usageLocked requires the backend usage lock.
func (c *collection) usageLocked() *collectionUsage {
	key := namespace{c.database, c.name}
	if c.usage.counters == nil {
		c.usage.counters = make(map[namespace]*collectionUsage)
	}
	if c.usage.counters[key] == nil {
		c.usage.counters[key] = &collectionUsage{counts: make(map[string]accessCounter)}
	}
	return c.usage.counters[key]
}

func (c *collection) resetUsage(names []string, drop bool) {
	if c.usage == nil || len(names) == 0 {
		return
	}
	c.usage.Lock()
	defer c.usage.Unlock()
	current := c.usageLocked()
	c.usage.sequence++
	current.generation = c.usage.sequence
	counts := current.counts
	for _, name := range names {
		if drop {
			delete(counts, name)
		} else {
			counts[name] = accessCounter{since: time.Now().UTC()}
		}
	}
}

func (c *collection) recordUsage(generation uint64, names map[string]bool) {
	if c.usage == nil || len(names) == 0 {
		return
	}
	c.usage.Lock()
	defer c.usage.Unlock()
	current := c.usageLocked()
	if generation != current.generation {
		return
	}
	counts := current.counts
	for name := range names {
		counter := counts[name]
		counter.ops++
		counts[name] = counter
	}
}

// IndexAccessStats reports process-local logical probes, including those
// made before the first request for statistics.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	list, err := c.ListIndexes(ctx, nil)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if c.usage == nil {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}
	c.usage.Lock()
	defer c.usage.Unlock()
	counts := c.usageLocked().counts
	result := make([]backends.IndexAccessStats, 0, len(list.Indexes))
	for _, idx := range list.Indexes {
		counter := counts[idx.Name]
		if counter.since.IsZero() {
			counter.since = c.usage.started
		}
		result = append(result, backends.IndexAccessStats{Index: idx, Ops: counter.ops, Since: counter.since})
	}
	return result, nil
}
