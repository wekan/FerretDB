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

package common

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMatchesModuloBounds(t *testing.T) {
	t.Parallel()
	const limit = 0x1p63
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), limit, math.Nextafter(-limit, math.Inf(-1))} {
		// Every valid integer matches this condition.
		assert.False(t, matchesModulo(v, 1, 0), "value %v", v)
	}
	assert.True(t, matchesModulo(float64(-limit), 3, -2))
	assert.True(t, matchesModulo(math.Nextafter(limit, 0), 3, 1))
	assert.True(t, matchesModulo(-5.9, 3, -2))
	assert.True(t, matchesModulo(5.9, 3, 2))
	assert.True(t, matchesModulo(int64(math.MaxInt64), 3, 1))
	assert.True(t, matchesModulo(int32(-5), 3, -2))
	assert.False(t, matchesModulo("5", 3, 2))
}
