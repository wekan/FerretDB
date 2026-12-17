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

package types

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreparedAggregationLookup(t *testing.T) {
	t.Parallel()
	source, err := NewArray(int64(7), math.NaN(), "x", float64(7), Null, int32(7))
	require.NoError(t, err)
	indexed, err := source.PrepareAggregationLookup(context.Background())
	require.NoError(t, err)
	require.NotNil(t, indexed.aggregationOrder)
	require.Len(t, indexed.aggregationOrder, source.Len())
	for start := range source.Len() + 1 {
		for end := range source.Len() + 1 {
			for _, needle := range []any{int32(7), math.NaN(), "x", Null, "absent"} {
				require.Equal(t, source.FindEqualForAggregation(needle, start, end),
					indexed.FindEqualForAggregation(needle, start, end))
			}
		}
	}
	require.NoError(t, source.Set(0, "changed"))
	require.Equal(t, 0, indexed.FindEqualForAggregation(int32(7), 0, indexed.Len()))
	require.Equal(t, 3, source.FindEqualForAggregation(int32(7), 0, source.Len()))
}

type lookupCancelContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *lookupCancelContext) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestPreparedAggregationLookupCancellation(t *testing.T) {
	t.Parallel()
	source := MakeArray(1024)
	for i := range 1024 {
		source.Append(int32(1023 - i))
	}
	// Cancel during the copy, then during the stable merge sort.
	for _, checks := range []int{32, source.Len() + 4} {
		ctx, cancel := context.WithCancel(context.Background())
		indexed, err := source.PrepareAggregationLookup(&lookupCancelContext{Context: ctx, cancel: cancel, checks: checks})
		cancel()
		require.ErrorIs(t, err, context.Canceled)
		require.Nil(t, indexed)
		require.Nil(t, source.aggregationOrder)
	}
	indexed, err := source.PrepareAggregationLookup(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1023, indexed.FindEqualForAggregation(int32(0), 0, indexed.Len()))
}
