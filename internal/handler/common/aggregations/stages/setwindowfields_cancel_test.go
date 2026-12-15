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

package stages

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// cancelAfterChecks interrupts deterministic execution points without relying on a timeout.
type cancelAfterChecks struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelAfterChecks) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestWindowCancellationWithinFrame(t *testing.T) {
	t.Parallel()
	docs := []*types.Document{
		must.NotFail(types.NewDocument("value", int32(1))),
		must.NotFail(types.NewDocument("value", int32(2))),
		must.NotFail(types.NewDocument("value", int32(3))),
	}
	for _, op := range []string{"$sum", "$push"} {
		t.Run(op, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := computeWindowValue(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 2}, op, "$value", docs, nil)
			require.ErrorIs(t, err, context.Canceled)
		})
	}

	for _, op := range []string{"$sum", "$avg", "$min", "$max", "$stdDevPop", "$stdDevSamp"} {
		t.Run(op+" reduction", func(t *testing.T) {
			for _, frame := range []*windowSpec{nil, {}} {
				ctx, cancel := context.WithCancel(context.Background())
				// Let operand collection and the first reduction step complete.
				checkCtx := &cancelAfterChecks{Context: ctx, cancel: cancel, checks: len(docs) + 2}
				_, err := computeWindowValue(checkCtx, op, "$value", docs, frame)
				cancel()
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}

	t.Run("covariance", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		pair := must.NotFail(types.NewArray(int32(1), int32(2)))
		rolling := covarianceWindow{hi: -1}
		_, err := rolling.result(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 2},
			[]*types.Array{pair, pair}, 0, 1, false)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("integral", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		total := integralTotal{hi: -1}
		_, err := total.result(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 2},
			[]integralPoint{{}, {segment: float64(1)}, {segment: float64(2)}}, 0, 2, 0)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("mergeObjects", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		outputs := []*types.Document{types.MakeDocument(1), types.MakeDocument(1), types.MakeDocument(1)}
		out := windowOutput{field: "merged", input: must.NotFail(types.NewDocument("key", "$value"))}
		err := computeWindowMergeObjects(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 3}, docs, outputs, out)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, outputs[0].Has("merged"))
	})
}
