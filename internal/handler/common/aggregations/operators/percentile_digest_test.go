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
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPercentileDigestCompactsAndRetainsTails(t *testing.T) {
	t.Parallel()
	var digest PercentileDigest
	digest.Add(math.Inf(-1))
	digest.Add(math.Inf(-1))
	for i := 99_999; i >= 0; i-- {
		digest.Add(float64(i))
		require.Less(t, len(digest.centroids), percentileBufferSize)
	}
	digest.Add(math.Inf(1))
	digest.Add(math.Inf(1))
	digest.compress()
	require.Less(t, len(digest.centroids), 2*percentileCompression)
	require.Equal(t, math.Inf(-1), digest.at(1))
	require.Equal(t, math.Inf(1), digest.at(digest.count-2))
	require.InDelta(t, 49_999, digest.at(digest.count/2), 1_000)
	require.InDelta(t, 999, digest.at(digest.count/100), 200)
	require.InDelta(t, 98_999, digest.at(digest.count*99/100), 200)
}
