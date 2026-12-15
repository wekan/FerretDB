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

type linearFillPosition struct {
	exact    *big.Rat
	original any
}

// linearFillPositions reads an ordered numeric or date axis without losing
// precision in large BSON integers or Decimal128 sort keys.
func linearFillPositions(ctx context.Context, partition []*types.Document, key string) ([]linearFillPosition, error) {
	path, err := types.NewPathFromString(key)
	if err != nil {
		return nil, err
	}
	positions := make([]linearFillPosition, len(partition))
	var dates bool
	for i, doc := range partition {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value := fillField(doc, path)
		_, date := value.(time.Time)
		if i == 0 {
			dates = date
		} else if dates != date {
			return nil, fmt.Errorf("linear fill requires consistently numeric or date sort values")
		}

		if !date && !windowStatisticsNumeric(value) {
			return nil, fmt.Errorf("linear fill requires numeric or date sort values")
		}
		position := seriesCoordinate(value)
		if i != 0 && types.CompareForAggregation(value, positions[i-1].original) == types.Equal {
			return nil, fmt.Errorf("linear fill requires unique sort values within each partition")
		}
		positions[i] = linearFillPosition{exact: position, original: value}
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
	case types.Decimal128:
		coordinate, _ := position.SetString(value.String())
		return coordinate
	default:
		return nil
	}
}

// fillSeries fills a caller-owned slice in sorted order. A nil positions slice
// selects last-observation-carried-forward instead of linear interpolation.
func fillSeries(ctx context.Context, values []any, positions []linearFillPosition) error {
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

		if !windowStatisticsNumeric(value) {
			return fmt.Errorf("linear fill requires numeric values")
		}
		rightValue, _ := toFloat64(value)
		if leftIndex != -1 && leftIndex+1 < i {
			left, right := positions[leftIndex], positions[i]
			arithmeticEndpoints := left.needsArithmetic() || right.needsArithmetic() ||
				needsFillArithmetic(values[leftIndex]) || needsFillArithmetic(value)
			var span, fraction big.Rat
			if !arithmeticEndpoints {
				span.Sub(right.exact, left.exact)
			}
			var slope any
			for j := leftIndex + 1; j < i; j++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				if arithmeticEndpoints || positions[j].needsArithmetic() {
					if slope == nil {
						var err error
						slope, err = fillSlope(left.original, right.original, values[leftIndex], value)
						if err != nil {
							return err
						}
					}
					var err error
					values[j], err = fillAt(left.original, positions[j].original, values[leftIndex], slope)
					if err != nil {
						return err
					}
					continue
				}
				fraction.Sub(positions[j].exact, left.exact)
				fraction.Quo(&fraction, &span)
				ratio, _ := fraction.Float64()
				values[j] = (1-ratio)*leftValue + ratio*rightValue
			}
		}
		leftIndex, leftValue = i, rightValue
	}
	return nil
}

func (p linearFillPosition) needsArithmetic() bool {
	return p.exact == nil || needsFillArithmetic(p.original)
}

func needsFillArithmetic(value any) bool {
	switch value := value.(type) {
	case types.Decimal128:
		return true
	case float64:
		return math.IsNaN(value) || math.IsInf(value, 0)
	default:
		return false
	}
}

func fillSlope(left, right, leftValue, rightValue any) (any, error) {
	width, err := windowArithmetic("$subtract", right, left)
	if err != nil {
		return nil, err
	}
	delta, err := windowArithmetic("$subtract", rightValue, leftValue)
	if err != nil {
		return nil, err
	}
	return windowArithmetic("$divide", delta, width)
}

func fillAt(left, position, leftValue, slope any) (any, error) {
	distance, err := windowArithmetic("$subtract", position, left)
	if err != nil {
		return nil, err
	}
	delta, err := windowArithmetic("$multiply", distance, slope)
	if err != nil {
		return nil, err
	}
	return windowArithmetic("$add", leftValue, delta)
}
