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

package operators

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Cancel during a synchronous scan without relying on wall-clock timing.
type scanCancelContext struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *scanCancelContext) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestArrayScanCancellation(t *testing.T) {
	t.Parallel()
	arr := types.MakeArray(1024)
	for i := range 1024 {
		arr.Append(int32(i))
	}
	doc := must.NotFail(types.NewDocument("values", arr, "text", strings.Repeat("ø", 1024)))
	for name, op := range map[string]Operator{
		"range":      &rangeOp{args: []any{int32(0), int32(1024)}},
		"slice":      &sliceArray{args: []any{"$values", int32(1024)}},
		"concat":     &concatArrays{args: []any{"$values", "$values"}},
		"reverse":    &reverseArray{arg: "$values"},
		"in":         &inArray{args: []any{int32(-1), "$values"}},
		"lookup":     &indexOfArray{args: []any{"$values", int32(-1)}},
		"zip":        &zip{inputs: must.NotFail(types.NewArray("$values", "$values"))},
		"firstN":     &arraySelection{name: "$firstN", n: int32(1024), input: "$values"},
		"maxN":       &arraySelection{name: "$maxN", n: int32(128), input: "$values"},
		"top":        &arrayRank{name: "$top", input: "$values", sort: must.NotFail(parseArraySortPattern(int32(1)))},
		"codePoints": &indexOf{name: "$indexOfCP", args: []any{"$text", "k"}, codePoints: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scan := &scanCancelContext{Context: ctx, cancel: cancel, remaining: 32}
			_, err := ProcessContext(scan, op, doc)
			require.ErrorIs(t, err, context.Canceled)
			_, err = ProcessContext(ctx, op, doc)
			require.ErrorIs(t, err, context.Canceled)
			_, err = op.Process(doc)
			require.NoError(t, err)
		})
	}
}

func TestArrayMissingContext(t *testing.T) {
	t.Parallel()
	doc := must.NotFail(types.NewDocument("empty", types.MakeArray(0)))
	for _, op := range []Operator{
		&arrayElemAt{args: []any{"$empty", int32(0)}},
		&arrayEndpoint{name: "$first", arg: "$empty"},
		&arrayEndpoint{name: "$last", arg: "$empty"},
	} {
		value, err := ProcessPreservingMissingContext(context.Background(), op, doc)
		require.NoError(t, err)
		require.Nil(t, value)
		value, err = ProcessContext(context.Background(), op, doc)
		require.NoError(t, err)
		require.Equal(t, types.Null, value)
	}
}

func TestRankArrayCancellation(t *testing.T) {
	t.Parallel()
	values := make([]any, 1024)
	for i := range values {
		values[i] = int32(i)
	}
	for _, checks := range []int{32, len(values) + 3} {
		ctx, cancel := context.WithCancel(context.Background())
		scan := &scanCancelContext{Context: ctx, cancel: cancel, remaining: checks}
		_, err := RankArrayValuesContext(scan, values, 512, true)
		cancel()
		require.ErrorIs(t, err, context.Canceled)
	}
}
