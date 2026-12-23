// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package metadata

import "time"

// IndexScans is one row of PostgreSQL's native index statistics.
type IndexScans struct {
	OID   uint32
	Count int64
	Last  *time.Time
}

type scanSnapshot struct {
	reset   time.Time
	indexes map[uint32]scanBaseline
}

type scanBaseline struct {
	edit, since time.Time
	offset      int64
}

// ApplyIndexReset adjusts a private catalog copy. PostgreSQL advances the
// database reset time even for a single relation. A surviving earlier scan
// distinguishes an unrelated reset until the next scan replaces its timestamp.
// Remember that evidence for the lifetime of the physical index and edit.
func (r *Registry) ApplyIndexReset(db string, c *Collection, reset time.Time, scans map[string]IndexScans) {
	r.rw.Lock()
	defer r.rw.Unlock()
	previous := r.scanHistory[db][c.Name]
	next := scanSnapshot{reset: reset, indexes: make(map[uint32]scanBaseline, len(scans))}
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		scan, ok := scans[idx.PgIndex]
		if !ok || !reset.After(idx.StatsSince) {
			continue
		}
		base := scanBaseline{edit: idx.StatsSince, since: idx.StatsSince, offset: idx.StatsOffset}
		old, known := previous.indexes[scan.OID]
		known = known && old.edit.Equal(base.edit) && !previous.reset.After(reset)
		if known {
			base = old
		}
		survived := scan.Last != nil && scan.Last.Before(reset) && scan.Count >= base.offset
		sameReset := known && previous.reset.Equal(reset)
		if !survived && !sameReset {
			base.since = reset.UTC()
			base.offset = 0
		}
		next.indexes[scan.OID] = base
		idx.StatsSince, idx.StatsOffset = base.since, base.offset
	}
	current := r.colls[db][c.Name]
	if current == nil || current.UUID != c.UUID || previous.reset.After(reset) {
		return
	}
	if r.scanHistory == nil {
		r.scanHistory = make(map[string]map[string]scanSnapshot)
	}
	if r.scanHistory[db] == nil {
		r.scanHistory[db] = make(map[string]scanSnapshot)
	}
	r.scanHistory[db][c.Name] = next
}
