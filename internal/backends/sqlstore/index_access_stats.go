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

// Direct document-key lookups bypass the secondary index catalog.
// An unavailable identity should never prevent an otherwise valid read.
func (c *collection) identifyDocumentIndex(ctx context.Context, plan *readPlan) {
	if c.usage == nil || !plan.used[backends.DefaultIndexName] || plan.identities[backends.DefaultIndexName] != "" {
		return
	}
	p := c.dialect.bind
	var raw []byte
	var opts struct{ UUID string }
	query := "SELECT options FROM ferret_collections WHERE database_name = " + p(1) + " AND collection_name = " + p(2)
	err := c.db.QueryRowContext(ctx, query, []byte(c.database), []byte(c.name)).Scan(&raw)
	if err != nil || json.Unmarshal(raw, &opts) != nil {
		delete(plan.used, backends.DefaultIndexName)
		return
	}
	plan.identify(backends.DefaultIndexName, opts.UUID)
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

func (c *collection) recordUsage(generation uint64, plan readPlan) {
	names := plan.used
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
		counter := counts[name].reconcile(plan.identities[name])
		counter.ops++
		counts[name] = counter
	}
}

// IndexAccessStats reports process-local logical probes, including those
// made before the first request for statistics.
func (c *collection) IndexAccessStats(ctx context.Context) ([]backends.IndexAccessStats, error) {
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
	c.usage.Lock()
	defer c.usage.Unlock()
	counts := c.usageLocked().counts
	for name := range counts {
		if _, ok := plan.identities[name]; !ok {
			delete(counts, name)
		}
	}
	result := make([]backends.IndexAccessStats, 0, len(list.Indexes))
	for _, idx := range list.Indexes {
		counter := counts[idx.Name].reconcile(plan.identities[idx.Name])
		counts[idx.Name] = counter
		if counter.since.IsZero() {
			counter.since = c.usage.started
		}
		result = append(result, backends.IndexAccessStats{Index: idx, Ops: counter.ops, Since: counter.since})
	}
	return result, nil
}
