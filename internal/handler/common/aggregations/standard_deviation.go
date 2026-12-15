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

package aggregations

import (
	"math"

	"github.com/FerretDB/FerretDB/internal/types"
)

// StandardDeviation accumulates numeric BSON values with Welford's method.
type StandardDeviation struct {
	count            int64
	mean             float64
	squaredDeviation float64
}

// Add includes numeric values and ignores other BSON values.
func (s *StandardDeviation) Add(value any) {
	var number float64
	switch value := value.(type) {
	case int32:
		number = float64(value)
	case int64:
		number = float64(value)
	case float64:
		number = value
	default:
		return
	}

	s.count++
	delta := number - s.mean
	s.mean += delta / float64(s.count)
	s.squaredDeviation += delta * (number - s.mean)
}

// Result returns the population or sample deviation, or null if there are
// too few numeric values.
func (s *StandardDeviation) Result(sample bool) any {
	divisor := s.count
	if sample {
		divisor--
	}
	if divisor <= 0 {
		return types.Null
	}
	return math.Sqrt(s.squaredDeviation / float64(divisor))
}
