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

	"math/big"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// linearFillPositions reads an ordered numeric or date axis without losing
// precision in large BSON integers or Decimal128 sort keys.
func linearFillPositions(ctx context.Context, partition []*types.Document, key string) ([]any, error) {
	path, err := types.NewPathFromString(key)
	if err != nil {
		return nil, err
	}
	positions := make([]any, len(partition))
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
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "linear fill requires consistently numeric or date sort values")
		}

		if !date && !windowStatisticsNumeric(value) {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "linear fill requires numeric or date sort values")
		}

		if i != 0 && types.CompareForAggregation(value, positions[i-1]) == types.Equal {
			return nil, handlererrors.NewCommandErrorMsg(6050106, "linear fill requires unique sort values within each partition")
		}
		positions[i] = value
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
func fillSeries(ctx context.Context, values []any, positions []any) error {
	var previous any = types.Null

	leftIndex := -1
	for i, value := range values {
		if err := ctx.Err(); err != nil {
			return err
		}
		if operators.IsNullish(value) {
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
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "linear fill requires numeric values")
		}
		// Keep the BSON operation order even for ordinary doubles. A
		// weighted average rounds differently and can hide slope overflow.
		if leftIndex >= 0 && leftIndex+1 < i {
			slope, err := fillSlope(positions[leftIndex], positions[i], values[leftIndex], value)
			if err != nil {
				return err
			}
			for j := leftIndex + 1; j < i; j++ {
				if err := ctx.Err(); err != nil {
					return err
				}
				values[j], err = fillAt(positions[leftIndex], positions[j], values[leftIndex], slope)
				if err != nil {
					return err
				}
			}
		}
		leftIndex = i
	}
	return nil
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
