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
	"testing/synctest"
	"time"

	"github.com/FerretDB/wire"
	"github.com/FerretDB/wire/wirebson"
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

func TestTransactionCausalWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var clock localOperationClock
		now := time.Now()
		clock.publish(now)
		stamp := clock.current()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wait := func(target types.Timestamp) <-chan error {
			done := make(chan error, 1)
			go func() { done <- clock.wait(ctx, target) }()
			synctest.Wait()
			return done
		}
		first, second := wait(stamp+1), wait(stamp+2)
		require.Empty(t, first)
		require.Empty(t, second)
		clock.publish(now.Add(-time.Hour))
		synctest.Wait()
		require.NoError(t, <-first)
		require.Empty(t, second)
		require.Equal(t, stamp+1, clock.current())
		clock.publish(now)
		require.NoError(t, <-second)
		require.Equal(t, now, time.Now())
		// An idle clock crosses increment zero exactly on the second boundary.
		next := types.NewTimestamp(now.Add(time.Second), 0)
		idle := wait(next)
		require.Empty(t, idle)
		require.NoError(t, <-idle)
		require.Equal(t, now.Add(time.Second), time.Now())
		later := wait(next + 1)
		require.Empty(t, later)
		cancel()
		require.ErrorIs(t, <-later, context.Canceled)
		require.Equal(t, stamp+2, clock.current())
	})
}

func TestSessionCausalRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &Handler{NewOpts: &NewOpts{}}
		ctx := context.Background()
		now := time.Now()
		target := types.NewTimestamp(now.Add(time.Second), 0)
		msg := wire.MustOpMsg("find", "items", "readConcern", wirebson.MustDocument("afterClusterTime", wirebson.Timestamp(target)))
		header, err := msg.Section0()
		require.NoError(t, err)
		release, err := h.lockMutation(ctx)
		require.NoError(t, err)
		ready := make(chan error, 1)
		run := func(context.Context, *wire.OpMsg) (*wire.OpMsg, error) { return msg, nil }
		go func() { _, err := h.causalRead(ctx, msg, header, "find", run); ready <- err }()
		time.Sleep(time.Second)
		synctest.Wait()
		require.Empty(t, ready)
		release()
		require.NoError(t, <-ready)
		require.GreaterOrEqual(t, h.applied.current(), target)
		// A later transaction must not block a read of an already published time.
		release, err = h.lockMutation(ctx)
		require.NoError(t, err)
		defer release()
		bounded, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err = h.causalRead(bounded, msg, header, "find", run)
		require.NoError(t, err)
	})
}
