// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package metadata

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIndexScanBaselines(t *testing.T) {
	t.Parallel()
	edit := time.Unix(1, 0).UTC()
	first := edit.Add(time.Second)
	second := first.Add(time.Second)
	third := second.Add(time.Second)
	catalog := &Collection{Name: "c", UUID: "one", Indexes: Indexes{{PgIndex: "idx", StatsSince: edit, StatsOffset: 3}}}
	r := &Registry{colls: map[string]map[string]*Collection{"db": {"c": catalog}}}
	check := func(reset time.Time, oid uint32, count int64, last *time.Time, offset int64, since time.Time) {
		t.Helper()
		snapshot := catalog.deepCopy()
		r.ApplyIndexReset("db", snapshot, reset, map[string]IndexScans{"idx": {OID: oid, Count: count, Last: last}})
		require.Equal(t, offset, snapshot.Indexes[0].StatsOffset)
		require.Equal(t, since, snapshot.Indexes[0].StatsSince)
	}
	// The surviving scan proves the reset did not touch this index.
	check(first, 1, 4, &edit, 3, edit)
	check(first, 1, 5, &second, 3, edit)
	// A targeted reset invalidates that evidence. An out-of-order read
	// cannot restore it, even after the counter passes its old baseline.
	check(second, 1, 0, nil, 0, second)
	check(first, 1, 4, &edit, 3, edit)
	check(second, 1, 6, &third, 0, second)
	// Another selective reset preserves the most recent actual reset.
	check(third, 1, 7, &second, 0, second)
	// Reusing the name for a new physical index must discard old evidence.
	check(third, 2, 4, &edit, 3, edit)
	check(third, 2, 6, &third, 3, edit)
	// A fresh collMod supersedes any reset observed for this OID.
	catalog.Indexes[0].StatsSince = third.Add(time.Microsecond)
	check(third, 2, 7, &third, 3, catalog.Indexes[0].StatsSince)
}

func TestIndexScanPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	edit := time.UnixMicro(1234567).UTC()
	reset := edit.Add(time.Second)
	later := reset.Add(time.Second)
	catalog := &Collection{Name: "private", UUID: "16779435-6f7a-40c1-bc18-981af1cc2179", Indexes: Indexes{{PgIndex: "secret", StatsSince: edit, StatsOffset: 3}}}
	registry := func(path string) *Registry {
		r := &Registry{l: slog.Default(), colls: map[string]map[string]*Collection{"db": {catalog.Name: catalog}}}
		r.scanHistory.dir = path
		return r
	}
	check := func(r *Registry, last time.Time, offset int64) {
		t.Helper()
		snapshot := catalog.deepCopy()
		r.ApplyIndexReset("db", snapshot, reset, map[string]IndexScans{"secret": {OID: 1, Count: 5, Last: &last}})
		require.Equal(t, offset, snapshot.Indexes[0].StatsOffset)
	}
	r := registry(dir)
	require.Empty(t, r.scanHistory.path("../bad"))
	check(r, edit, 3)
	file := r.scanHistory.path(catalog.UUID)
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NotContains(t, string(data), "private")
	require.NotContains(t, string(data), "secret")
	check(registry(dir), later, 3)
	// A different collection must not inherit evidence for a reused OID.
	other := catalog.deepCopy()
	other.UUID = "ad17458f-8646-41f2-866a-89ba97d63a6b"
	r.colls["db"][catalog.Name] = other
	r.ApplyIndexReset("db", other, reset, map[string]IndexScans{"secret": {OID: 1, Count: 5, Last: &later}})
	require.Zero(t, other.Indexes[0].StatsOffset)
	// A partial JSON document must not supply a partially decoded baseline.
	require.NoError(t, os.WriteFile(file, []byte("{"), 0600))
	check(registry(dir), later, 0)
	r.forgetScans(catalog.UUID)
	_, err = os.Stat(file)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.Empty(t, r.scanHistory.snapshots[catalog.UUID].Indexes)
	// A non-directory works even on systems running tests as root.
	blocked := filepath.Join(dir, "blocked")
	require.NoError(t, os.WriteFile(blocked, nil, 0600))
	for _, path := range []string{"", blocked} {
		memory := registry(path)
		check(memory, edit, 3)
		check(memory, later, 3)
		check(registry(path), later, 0)
	}
}
