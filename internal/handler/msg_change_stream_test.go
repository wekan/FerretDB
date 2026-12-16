// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package handler

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestChangeClusterTimeIncrementRollover(t *testing.T) {
	t.Parallel()
	wall := time.Unix(1700000000, 0)
	before := changeClusterTime(backends.ChangeRecord{WallTime: wall, Sequence: (1 << 32) - 1})
	after := changeClusterTime(backends.ChangeRecord{WallTime: wall, Sequence: 1 << 32})
	require.Equal(t, types.NewTimestamp(wall, ^uint32(0)), before)
	require.Equal(t, types.NewTimestamp(wall.Add(time.Second), 0), after)
	require.Greater(t, uint64(after), uint64(before))
}

type snapshotTestJournal struct {
	read func(int64, int) backends.ChangeBatch
}

func (snapshotTestJournal) CollectionID() string { return "test" }
func (snapshotTestJournal) Position() int64      { return 7 }
func (j snapshotTestJournal) Read(_ context.Context, after int64, limit int) (backends.ChangeBatch, error) {
	return j.read(after, limit), nil
}

func TestChangeStreamExplainJournalBoundary(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	horizon := int64(7)
	calls := 0
	journal := snapshotTestJournal{
		read: func(after int64, limit int) backends.ChangeBatch {
			calls++
			require.EqualValues(t, 6, after)
			require.Equal(t, 1, limit)
			return backends.ChangeBatch{
				Earliest: 6,
				Latest:   8,
				// A gap can make a later sequence fall inside SQL's LIMIT.
				Records: []backends.ChangeRecord{{Sequence: 8, Operation: "invalidate"}},
			}
		},
	}
	stream := changeStreamCursor{
		ctx: ctx, journal: journal, readThrough: &horizon, position: 6,
		namespace: must.NotFail(types.NewDocument("db", "test", "coll", "items")),
	}
	batch, err := stream.readBatch(ctx, 10, 0)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Zero(t, batch.documents.Len())
	require.Zero(t, batch.recordsExamined)
	require.False(t, batch.exhausted)
	require.EqualValues(t, 6, stream.position)
}
