// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package metadata

import (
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
