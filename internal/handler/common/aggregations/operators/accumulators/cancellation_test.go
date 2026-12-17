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

package accumulators

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Cancel during evaluation of a single document, between iterator calls.
type operandContext struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *operandContext) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestGroupOperandCancellation(t *testing.T) {
	t.Parallel()
	doc := must.NotFail(types.NewDocument("end", int32(512)))
	sequence := must.NotFail(types.NewDocument("$range", must.NotFail(types.NewArray(int32(0), "$end"))))
	size := must.NotFail(types.NewDocument("$size", sequence))
	for _, name := range []string{"$sum", "$avg", "$stdDevPop", "$stdDevSamp", "$first", "$last", "$min", "$max", "$push", "$addToSet", "$concatArrays", "$setUnion", "$median", "$mergeObjects"} {
		t.Run(name, func(t *testing.T) {
			operand := size
			switch name {
			case "$concatArrays", "$setUnion":
				operand = sequence
			case "$median":
				operand = must.NotFail(types.NewDocument("input", size, "method", "approximate"))
			case "$mergeObjects":
				operand = must.NotFail(types.NewDocument("count", size))
			}
			spec := must.NotFail(types.NewDocument(name, operand))
			acc, err := NewAccumulator("$group", "result", spec)
			require.NoError(t, err)
			run := func(ctx context.Context) error {
				it := iterator.Values(iterator.ForSlice([]*types.Document{doc}))
				_, err := AccumulateGroup(ctx, acc, it, nil)
				return err
			}
			require.NoError(t, run(context.Background()))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			require.ErrorIs(t, run(&operandContext{Context: ctx, cancel: cancel, remaining: 32}), context.Canceled)
		})
	}
}
