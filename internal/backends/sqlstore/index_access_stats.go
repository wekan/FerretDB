// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package sqlstore

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
)

type namespace struct{ database, name string }
type accessCounter struct {
	identity string
	ops      int64
	since    time.Time
}
type collectionUsage struct {
	uuid        string
	generation  uint64
	lastRemoval uint64
	counts      map[string]accessCounter
}

type indexUsage struct {
	sequence uint64
	sync.Mutex
	started  time.Time
	counters map[namespace]*collectionUsage
}

// readPlan collects the user-visible indexes behind shared candidate tables.
type readPlan struct {
	identities map[string]string
	union      []hashBranch
	candidates []backends.IndexInfo
	used       map[string]bool
}

func (p *readPlan) identify(name, id string) {
	if p == nil {
		return
	}
	if p.identities == nil {
		p.identities = make(map[string]string)
	}
	if id == "" {
		id = "legacy"
	}
	p.identities[name] = id
}

// A known secondary index identity also identifies its collection. Avoid
// another catalog query on repeated probes of that index.
func (c *collection) knownCollection(plan *readPlan) bool {
	c.usage.Lock()
	defer c.usage.Unlock()
	current := c.usage.counters[namespace{c.database, c.name}]
	if current == nil || current.uuid == "" {
		return false
	}
	for name := range plan.used {
		id := plan.identities[name]
		if id == "" || id == "legacy" || current.counts[name].identity != id {
			return false
		}
	}
	return true
}

func (c *collection) prepareUsage(ctx context.Context, plan *readPlan, generation uint64) uint64 {
	if c.usage == nil || len(plan.used) == 0 {
		return generation
	}
	if id := plan.identities[backends.DefaultIndexName]; id != "" {
		return c.followRename(ctx, id, generation)
	}
	if !plan.used[backends.DefaultIndexName] && c.knownCollection(plan) {
		return generation
	}
	p := c.dialect.bind
	var raw []byte
	var opts struct{ UUID string }
	query := "SELECT options FROM ferret_collections WHERE database_name = " + p(1) + " AND collection_name = " + p(2)
	err := c.db.QueryRowContext(ctx, query, []byte(c.database), []byte(c.name)).Scan(&raw)
	if err != nil || json.Unmarshal(raw, &opts) != nil {
		plan.used = nil
		return generation
	}
	plan.identify(backends.DefaultIndexName, opts.UUID)
	return c.followRename(ctx, opts.UUID, generation)
}

// followRename runs before opening query rows. When a peer reused a name,
// resolve the displaced collection too, even if its new name has never
// been queried. Rebuild in two passes so swaps cannot overwrite counters.
func (c *collection) followRename(ctx context.Context, id string, generation uint64) uint64 {
	if id == "" || id == "legacy" {
		return generation
	}
	u := c.usage
	key := namespace{c.database, c.name}
	u.Lock()
	defer u.Unlock()
	current := c.usageLocked()
	if current.generation != generation || current.uuid == id {
		return generation
	}
	if current.uuid == "" {
		for old, other := range u.counters {
			if old.database == c.database && other.uuid == id {
				delete(u.counters, old)
				u.advanceLocked(other, true)
				u.counters[key] = other
				return other.generation
			}
		}
		current.uuid = id
		return generation
	}

	sequence := u.sequence
	u.Unlock()
	list, err := (catalog{db: c.db, dialect: c.dialect}).collections(ctx, c.database, "")
	u.Lock()
	if err != nil || sequence != u.sequence {
		return generation
	}
	names := make(map[string]string, len(list))
	for _, info := range list {
		names[info.UUID] = info.Name
	}
	if names[id] != c.name {
		return generation
	}
	moved := make(map[namespace]*collectionUsage)
	for old, other := range u.counters {
		if old.database != c.database || other.uuid == "" {
			continue
		}
		name := names[other.uuid]
		if name == old.name {
			continue
		}
		delete(u.counters, old)
		u.sequence++
		if name != "" {
			other.generation = u.sequence
			other.lastRemoval = u.sequence
			moved[namespace{c.database, name}] = other
		}
	}
	for next, other := range moved {
		u.counters[next] = other
	}
	current = c.usageLocked()
	if current.uuid == "" {
		current.uuid = id
		u.advanceLocked(current, true)
	}
	return current.generation
}

// Reconcile each counter before both increments and snapshots. A peer can
// rebuild an identically named index between successive statistics reads.
func (a accessCounter) reconcile(id string) accessCounter {
	if a.identity != "" && a.identity != id {
		return accessCounter{identity: id, since: time.Now().UTC()}
	}
	a.identity = id
	return a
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

// advanceLocked invalidates older catalog snapshots. New identities alone
// need not invalidate a concurrent first probe of a different index.
func (u *indexUsage) advanceLocked(current *collectionUsage, removed bool) {
	u.sequence++
	current.generation = u.sequence
	if removed {
		current.lastRemoval = u.sequence
	}
}

func (c *collection) resetUsage(names []string, drop bool) {
	if c.usage == nil || len(names) == 0 {
		return
	}
	c.usage.Lock()
	defer c.usage.Unlock()
	current := c.usageLocked()
	c.usage.advanceLocked(current, true)
	counts := current.counts
	for _, name := range names {
		if drop {
			delete(counts, name)
		} else {
			counts[name] = accessCounter{since: time.Now().UTC()}
		}
	}
}

func (c *collection) recordUsage(generation uint64, plan readPlan) {
	names := plan.used
	if c.usage == nil || len(names) == 0 {
		return
	}
	c.usage.Lock()
	defer c.usage.Unlock()
	if generation != 0 && c.usage.counters[namespace{c.database, c.name}] == nil {
		return
	}
	current := c.usageLocked()
	if id := plan.identities[backends.DefaultIndexName]; id != "" && current.uuid != "" && current.uuid != id {
		return
	}
	changed := false
	for name := range names {
		id := plan.identities[name]
		counter := current.counts[name]
		if generation != current.generation {
			// A delayed plan may still use an unchanged index. Never let it
			// replace a newer identity or resurrect a removed index.
			if counter.identity != "" {
				if id == "" || id == "legacy" || counter.identity != id {
					continue
				}
			} else if generation < current.lastRemoval {
				continue
			}
		}
		changed = changed || counter.identity != id
		counter = counter.reconcile(id)
		counter.ops++
		current.counts[name] = counter
	}
	if changed {
		c.usage.advanceLocked(current, false)
	}
}

// IndexAccessStats reports process-local logical probes, including those
// made before the first request for statistics.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
	// A probe can discover a replacement while the catalog is being read.
	// Refresh the snapshot instead of reconciling against stale definitions.
	for range 3 {
		stats, err := c.indexAccessSnapshot(ctx)
		if err != backends.ErrIndexAccessStatsUnavailable || c.usage == nil {
			return stats, err
		}
	}
	return nil, backends.ErrIndexAccessStatsUnavailable
}

func (c *collection) indexAccessSnapshot(ctx context.Context) ([]backends.IndexAccessStats, error) {
	generation := c.usageGeneration()
	var plan readPlan
	list, err := c.listIndexesForPlan(ctx, nil, &plan)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if c.usage == nil {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}
	id := plan.identities[backends.DefaultIndexName]
	generation = c.followRename(ctx, id, generation)
	c.usage.Lock()
	defer c.usage.Unlock()
	current := c.usageLocked()
	if generation != current.generation || (current.uuid != "" && current.uuid != id) {
		return nil, backends.ErrIndexAccessStatsUnavailable
	}
	counts := current.counts
	removed, changed := false, false
	for name := range counts {
		if _, ok := plan.identities[name]; !ok {
			delete(counts, name)
			removed = true
		}
	}
	result := make([]backends.IndexAccessStats, 0, len(list.Indexes))
	for _, idx := range list.Indexes {
		changed = changed || counts[idx.Name].identity != plan.identities[idx.Name]
		counter := counts[idx.Name].reconcile(plan.identities[idx.Name])
		counts[idx.Name] = counter
		if counter.since.IsZero() {
			counter.since = c.usage.started
		}
		result = append(result, backends.IndexAccessStats{Index: idx, Ops: counter.ops, Since: counter.since})
	}
	if removed || changed {
		c.usage.advanceLocked(current, removed)
	}
	return result, nil
}
