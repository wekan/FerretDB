// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package hana

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type probeFields map[string]bool

func (f probeFields) add(field string) {
	if f != nil {
		f[field] = true
	}
}

type usageKey struct{ schema, owner string }
type hashCounter struct {
	ops   atomic.Int64
	since time.Time
	index hashIndex
}

type indexUsage struct {
	sync.Mutex
	started  time.Time
	counters map[usageKey]map[string]*hashCounter
}

func newIndexUsage() *indexUsage {
	return &indexUsage{started: time.Now().UTC(), counters: make(map[usageKey]map[string]*hashCounter)}
}

func (u *indexUsage) drop(schema, owner string) {
	if u == nil {
		return
	}
	u.Lock()
	defer u.Unlock()
	for key := range u.counters {
		if key.schema == schema && (owner == "" || key.owner == owner) {
			delete(u.counters, key)
		}
	}
}

func (u *indexUsage) reset(schema, owner string, change backends.IndexModification) {
	if u == nil {
		return
	}
	u.Lock()
	defer u.Unlock()
	counts := u.counters[usageKey{schema, owner}]
	for name, c := range counts {
		if change.Name == name || change.Name == "" && slices.Equal(change.Key, c.index.info.Key) {
			idx := c.index
			idx.info.Hidden = *change.Hidden
			counts[name] = &hashCounter{index: idx, since: time.Now().UTC()}
		}
	}
}

// Capture the counter before opening rows. Replacing the pointer on a
// catalog change isolates probes that finish after a reset.
func (u *indexUsage) observe(key usageKey, indexes []hashIndex, fields probeFields) (*hashCounter, []backends.IndexAccessStats) {
	u.Lock()
	defer u.Unlock()
	counts := u.counters[key]
	if counts == nil {
		counts = make(map[string]*hashCounter)
		u.counters[key] = counts
	}
	var chosen *hashCounter
	var stats []backends.IndexAccessStats
	for _, idx := range indexes {
		info := idx.info
		counter := counts[info.Name]
		if counter == nil || counter.index.oid != idx.oid || counter.index.info.Hidden != info.Hidden {
			since := u.started
			if counter != nil {
				since = time.Now().UTC()
			}
			counter = &hashCounter{index: idx, since: since}
			counts[info.Name] = counter
		}
		if fields == nil {
			stats = append(stats, backends.IndexAccessStats{Index: info, Ops: counter.ops.Load(), Since: counter.since})
		} else if !info.Hidden && len(info.Key) == 1 && fields[info.Key[0].Field] && (chosen == nil || info.Name < chosen.index.info.Name) {
			chosen = counter
		}
	}
	if len(counts) > len(indexes) {
		for name := range counts {
			if !slices.ContainsFunc(indexes, func(i hashIndex) bool { return i.info.Name == name }) {
				delete(counts, name)
			}
		}
	}
	return chosen, stats
}

// A failed metadata lookup must not prevent a document read.
func (c *collection) planUsage(ctx context.Context, fields probeFields) *hashCounter {
	if len(fields) == 0 || c.usage == nil {
		return nil
	}
	owner, err := textIndexOwner(ctx, c.hdb, c.database, c.name)
	if err != nil || owner == "" {
		return nil
	}
	indexes, err := hashIndexes(ctx, c.hdb, c.database, c.name, owner)
	if err != nil {
		return nil
	}
	counter, _ := c.usage.observe(usageKey{c.database, owner}, indexes, fields)
	return counter
}

// IndexAccessStats reports logical equality probes, not optimizer scan counts.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	if c.usage == nil {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}
	owner, err := textIndexOwner(ctx, c.hdb, c.database, c.name)
	if err != nil || owner == "" {
		return nil, err
	}
	indexes, err := hashIndexes(ctx, c.hdb, c.database, c.name, owner)
	if err != nil {
		return nil, err
	}
	text, err := readTextIndex(ctx, c.hdb, c.database, owner)
	if err != nil {
		return nil, err
	}
	_, stats := c.usage.observe(usageKey{c.database, owner}, indexes, nil)
	if text != nil {
		stats = append(stats, backends.IndexAccessStats{Index: *text, Since: c.usage.started})
	}
	slices.SortFunc(stats, func(a, b backends.IndexAccessStats) int { return strings.Compare(a.Index.Name, b.Index.Name) })
	return stats, nil
}
