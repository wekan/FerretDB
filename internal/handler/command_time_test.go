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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestCommandClusterTime(t *testing.T) {
	t.Parallel()
	wall := time.Unix(1700000000, 0)
	h := &Handler{NewOpts: &NewOpts{}}
	require.Zero(t, h.clusterTimestamp(wall))
	h.ReplSetName = "single"
	require.Equal(t, types.NewTimestamp(wall, 1), h.clusterTimestamp(wall))
	require.Equal(t, types.NewTimestamp(wall, 2), h.clusterTimestamp(wall.Add(-time.Hour)))
	h.clusterClock.Store(uint64(types.NewTimestamp(wall, ^uint32(0))))
	require.Equal(t, types.NewTimestamp(wall.Add(time.Second), 0), h.clusterTimestamp(wall))
	stamps := make(chan types.Timestamp, 64)
	for range cap(stamps) {
		go func() { stamps <- h.clusterTimestamp(wall) }()
	}
	seen := map[types.Timestamp]bool{}
	for range cap(stamps) {
		stamp := <-stamps
		require.False(t, seen[stamp])
		seen[stamp] = true
	}
}
