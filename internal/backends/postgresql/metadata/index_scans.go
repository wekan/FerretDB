// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package metadata

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// IndexScans is one row of PostgreSQL's native index statistics.
type IndexScans struct {
	OID   uint32
	Count int64
	Last  *time.Time
}

// Snapshots are local hints. Only collection UUIDs and physical index
// identifiers are needed, so renames do not require file moves.
type scanHistory struct {
	sync.Mutex
	dir       string
	snapshots map[string]scanSnapshot
}

type scanSnapshot struct {
	Reset   time.Time
	Indexes map[uint32]scanBaseline
}

type scanBaseline struct {
	Edit, Since time.Time
	Offset      int64
}

// ApplyIndexReset adjusts a private catalog copy. PostgreSQL advances the
// database reset time even for a single relation. A surviving earlier scan
// distinguishes an unrelated reset until the next scan replaces its timestamp.
// Remember that evidence for the lifetime of the physical index and edit.
func (r *Registry) ApplyIndexReset(db string, c *Collection, reset time.Time, scans map[string]IndexScans) {
	if len(scans) == 0 {
		return
	}
	// Take locks in the same order as collection drops. Release the catalog
	// lock before reading or writing local state.
	r.rw.RLock()
	current := r.colls[db][c.Name]
	live := current != nil && current.UUID == c.UUID && c.UUID != ""
	h := &r.scanHistory
	h.Lock()
	r.rw.RUnlock()
	defer h.Unlock()
	previous, loaded := h.snapshots[c.UUID]
	file := h.path(c.UUID)
	if live && !loaded && file != "" {
		data, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(data, &previous)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			r.l.Warn("Ignoring unreadable PostgreSQL scan history", "error", err)
			previous = scanSnapshot{}
		}
	}
	next := scanSnapshot{Reset: reset, Indexes: make(map[uint32]scanBaseline, len(scans))}
	for i := range c.Indexes {
		idx := &c.Indexes[i]
		scan, ok := scans[idx.PgIndex]
		if !ok || !reset.After(idx.StatsSince) {
			continue
		}
		base := scanBaseline{Edit: idx.StatsSince, Since: idx.StatsSince, Offset: idx.StatsOffset}
		old, known := previous.Indexes[scan.OID]
		known = known && old.Edit.Equal(base.Edit) && !previous.Reset.After(reset) &&
			!old.Since.Before(old.Edit) && !old.Since.After(previous.Reset) &&
			(old.Offset == 0 || old.Offset == base.Offset)
		if known {
			base = old
		}
		survived := scan.Last != nil && scan.Last.Before(reset) && scan.Count >= base.Offset
		sameReset := known && previous.Reset.Equal(reset)
		if !survived && !sameReset {
			base.Since = reset.UTC()
			base.Offset = 0
		}
		next.Indexes[scan.OID] = base
		idx.StatsSince, idx.StatsOffset = base.Since, base.Offset
	}
	if !live || previous.Reset.After(reset) {
		return
	}
	if h.snapshots == nil {
		h.snapshots = make(map[string]scanSnapshot)
	}
	h.snapshots[c.UUID] = next
	if file == "" || (previous.Reset.Equal(next.Reset) && maps.Equal(previous.Indexes, next.Indexes)) {
		return
	}
	if err := saveScans(file, next); err != nil {
		r.l.Warn("Could not save PostgreSQL scan history", "error", err)
	}
}

func (h *scanHistory) path(id string) string {
	if h.dir == "" {
		return ""
	}
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.String() != id {
		return ""
	}
	return filepath.Join(h.dir, id+".json")
}

// A truncated write must not replace the previous snapshot.
func saveScans(file string, snapshot scanSnapshot) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".scans-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(snapshot)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), file)
}

func (r *Registry) forgetScans(id string) {
	h := &r.scanHistory
	h.Lock()
	defer h.Unlock()
	delete(h.snapshots, id)
	if file := h.path(id); file != "" {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			r.l.Warn("Could not remove PostgreSQL scan history", "error", err)
		}
	}
}
