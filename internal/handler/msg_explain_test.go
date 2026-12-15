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

	"github.com/FerretDB/wire"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
)

func TestExplainDeadline(t *testing.T) {
	t.Parallel()

	t.Run("Expired", func(t *testing.T) {
		t.Parallel()
		_, err := runExplainWithTimeout(t.Context(), 5, func(ctx context.Context) (*wire.OpMsg, error) {
			<-ctx.Done()
			require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
			// A backend can finish successfully after the deadline has elapsed.
			return new(wire.OpMsg), nil
		})
		var commandErr *handlererrors.CommandError
		require.ErrorAs(t, err, &commandErr)
		require.Equal(t, handlererrors.ErrMaxTimeMSExpired, commandErr.Code())
	})

	t.Run("Canceled", func(t *testing.T) {
		t.Parallel()
		parent, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := runExplainWithTimeout(parent, 1000, func(ctx context.Context) (*wire.OpMsg, error) {
			return nil, ctx.Err()
		})
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("Zero", func(t *testing.T) {
		t.Parallel()
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		reply := new(wire.OpMsg)
		result, err := runExplainWithTimeout(parent, 0, func(ctx context.Context) (*wire.OpMsg, error) {
			require.Equal(t, parent, ctx)
			return reply, nil
		})
		require.NoError(t, err)
		require.Same(t, reply, result)
	})
}
