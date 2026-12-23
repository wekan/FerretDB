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

	"github.com/cockroachdb/apd/v3"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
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
	t.Run("$push", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, err := computeWindowValue(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 2}, "$push", "$value", docs)
		require.ErrorIs(t, err, context.Canceled)
	})

	for _, op := range []string{"$sum", "$avg", "$stdDevPop", "$stdDevSamp"} {
		t.Run(op+" reduction", func(t *testing.T) {
			for _, frame := range []*windowSpec{nil, {upper: windowBound{unbounded: true}}} {
				ctx, cancel := context.WithCancel(context.Background())
				outputs := []*types.Document{types.MakeDocument(1), types.MakeDocument(1), types.MakeDocument(1)}
				out := windowOutput{op: op, field: "result", input: "$value", window: frame}
				// Cancel during the first frame, before its result is emitted.
				err := (&setWindowFields{}).computeAccumulator(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 4}, docs, outputs, out)
				cancel()
				require.ErrorIs(t, err, context.Canceled)
				require.False(t, outputs[0].Has("result"))
			}
		})
	}

	for _, op := range []string{"$min", "$max"} {
		t.Run(op+" cancellation", func(t *testing.T) {
			for _, frame := range []*windowSpec{nil, {upper: windowBound{unbounded: true}}} {
				ctx, cancel := context.WithCancel(context.Background())
				outputs := []*types.Document{types.MakeDocument(1), types.MakeDocument(1), types.MakeDocument(1)}
				err := computeWindowExtremum(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 4}, docs, outputs, windowOutput{op: op, input: "$value", field: "v", window: frame})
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

func TestWindowCancellationNestedInput(t *testing.T) {
	t.Parallel()
	docs := []*types.Document{must.NotFail(types.NewDocument("end", int32(512)))}
	seq := must.NotFail(types.NewDocument("$range", must.NotFail(types.NewArray(int32(0), "$end"))))
	input := must.NotFail(types.NewDocument("$size", seq))
	calc := windowCalculus{input: input}
	zero, _ := newCalculusValue(int32(0))
	one, _ := newCalculusValue(int32(1))
	stage := setWindowFields{partitionBy: input}
	for _, name := range []string{"partition", "shift", "integral", "derivative", "scaler", "covariance", "movingAverage", "$first", "$last", "$push", "$sum", "$percentile"} {
		t.Run(name, func(t *testing.T) {
			run := func(ctx context.Context) error {
				outputs := []*types.Document{types.MakeDocument(1)}
				out := windowOutput{field: "result", statistics: &windowStatistics{input: input, alpha: apd.New(5, -1)}}
				switch name {
				case "partition":
					keyFor, err := windowPartitionKey(ctx, stage.partitionBy)
					if err != nil {
						return err
					}
					_, err = partitionWindowRows(ctx, docs, keyFor)
					return err
				case "shift":
					out.shift = &shiftSpec{output: input}
					return stage.computeShift(ctx, docs, outputs, out)
				case "integral":
					_, err := calc.integralPoints(ctx, docs, []calculusValue{zero})
					return err
				case "derivative":
					_, err := calc.derivative(ctx, []*types.Document{docs[0], docs[0]}, []calculusValue{zero, one}, 0, 1)
					return err
				case "scaler":
					out.scaler = &windowScaler{input: input, min: int32(0), max: int32(1)}
					return computeWindowScaler(ctx, docs, outputs, out)
				case "covariance":
					out.statistics.input = must.NotFail(types.NewArray(input, int32(1)))
					return computeCovariance(ctx, docs, outputs, out)
				case "movingAverage":
					return computeExpMovingAvg(ctx, docs, outputs, out)
				case "$percentile":
					out.percentile = &operators.PercentileSpec{Input: input}
					return computeWindowPercentile(ctx, docs, outputs, out)
				case "$sum":
					out.op, out.input = name, input
					return stage.computeAccumulator(ctx, docs, outputs, out)
				default:
					_, err := computeWindowValue(ctx, name, input, docs)
					return err
				}
			}
			require.NoError(t, run(context.Background()))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			require.ErrorIs(t, run(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 32}), context.Canceled)
		})
	}
}

func TestWindowOperandResults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	docs := []*types.Document{types.MakeDocument(0), must.NotFail(types.NewDocument("v", types.Null)), must.NotFail(types.NewDocument("v", int32(8)))}
	pushed, err := computeWindowValue(ctx, "$push", "$v", docs)
	require.NoError(t, err)
	values := pushed.(*types.Array)
	require.Equal(t, 2, values.Len())
	require.Equal(t, types.Null, must.NotFail(values.Get(0)))
	require.Equal(t, int32(8), must.NotFail(values.Get(1)))
	expr := must.NotFail(types.NewDocument("nested", "$v"))
	first, err := computeWindowValue(ctx, "$first", expr, docs[2:])
	require.NoError(t, err)
	require.Equal(t, int32(8), must.NotFail(first.(*types.Document).Get("nested")))
	invalid := must.NotFail(types.NewDocument("$size", "$v"))
	_, err = computeWindowValue(ctx, "$first", invalid, docs[2:])
	require.Error(t, err)
}
