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
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPreparedAggregationLookup(t *testing.T) {
	t.Parallel()
	source, err := NewArray(int64(7), math.NaN(), "x", float64(7), Null, int32(7))
	require.NoError(t, err)
	indexed := source.PrepareAggregationLookup()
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
