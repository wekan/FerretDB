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
	"fmt"
	"math"
	"math/big"
	"time"

	"github.com/FerretDB/FerretDB/internal/types"
)

// linearFillPositions reads an ordered numeric or date axis without losing
// precision in large BSON int64 sort keys.
func linearFillPositions(partition []*types.Document, key string) ([]*big.Rat, error) {
	path, err := types.NewPathFromString(key)
	if err != nil {
		return nil, err
	}
	positions := make([]*big.Rat, len(partition))
	var dates bool
	for i, doc := range partition {
		value := fillField(doc, path)
		_, date := value.(time.Time)
		if i == 0 {
			dates = date
		} else if dates != date {
			return nil, fmt.Errorf("linear fill requires consistently numeric or date sort values")
		}

		position := seriesCoordinate(value)
		if position == nil {
			return nil, fmt.Errorf("linear fill requires finite numeric or date sort values")
		}
		if i != 0 && position.Cmp(positions[i-1]) == 0 {
			return nil, fmt.Errorf("linear fill requires unique sort values within each partition")
		}
		positions[i] = position
	}
	return positions, nil
}

// seriesCoordinate keeps integer and BSON date coordinates exact until the
// caller has taken their difference.
func seriesCoordinate(value any) *big.Rat {
	position := new(big.Rat)
	switch value := value.(type) {
	case int32:
		return position.SetInt64(int64(value))
	case int64:
		return position.SetInt64(value)
	case float64:
		return position.SetFloat64(value)
	case time.Time:
		return position.SetInt64(value.UnixMilli())
	default:
		return nil
	}
}

// fillSeries fills a caller-owned slice in sorted order. A nil positions slice
// selects last-observation-carried-forward instead of linear interpolation.
func fillSeries(ctx context.Context, values []any, positions []*big.Rat) error {
	var previous any = types.Null
	var leftValue float64
	leftIndex := -1
	for i, value := range values {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, null := value.(types.NullType); null || value == nil {
			values[i] = types.Null
			if positions == nil {
				values[i] = previous
			}
			continue
		}
		if positions == nil {
			previous = value
			continue
		}

		rightValue, ok := toFloat64(value)
		if !ok || math.IsNaN(rightValue) || math.IsInf(rightValue, 0) {
			return fmt.Errorf("linear fill requires finite numeric values")
		}
		if leftIndex != -1 && leftIndex+1 < i {
			var span, fraction big.Rat
			span.Sub(positions[i], positions[leftIndex])
			for j := leftIndex + 1; j < i; j++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				fraction.Sub(positions[j], positions[leftIndex])
				fraction.Quo(&fraction, &span)
				ratio, _ := fraction.Float64()
				values[j] = (1-ratio)*leftValue + ratio*rightValue
			}
		}
		leftIndex, leftValue = i, rightValue
	}
	return nil
}
