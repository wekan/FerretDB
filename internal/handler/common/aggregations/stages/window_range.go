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
	stdsort "sort"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type windowRangeSpec struct {
	lower, upper any // nil represents an unbounded edge.
	unit         string
	path         types.Path
}

func windowRangeError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "$setWindowFields (stage)")
}

func rangeParseError(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, message)
}

func parseRangeWindow(ctx context.Context, doc *types.Document) (*windowRangeSpec, error) {
	if doc.Has("documents") || doc.Len() > 1 && (!doc.Has("unit") || doc.Len() != 2) {
		return nil, rangeParseError("a range window accepts only 'range' and optional 'unit'")
	}
	frame := new(windowRangeSpec)
	if value, err := doc.Get("unit"); err == nil {
		unit, ok := value.(string)
		if !ok || utcDateUnitMillis[unit] == 0 && utcDateUnitMonths[unit] == 0 {
			return nil, rangeParseError("invalid unit for a time range window")
		}
		frame.unit = unit
	}
	values, _ := doc.Get("range")
	arr, ok := values.(*types.Array)
	if !ok || arr.Len() != 2 {
		return nil, rangeParseError("'range' must be an array of two bounds")
	}
	var err error
	frame.lower, err = frame.parseBound(ctx, must.NotFail(arr.Get(0)))
	if err != nil {
		return nil, err
	}
	frame.upper, err = frame.parseBound(ctx, must.NotFail(arr.Get(1)))
	if err != nil {
		return nil, err
	}
	if frame.lower != nil && frame.upper != nil && types.CompareForAggregation(rangeBoundOffset(frame.lower), rangeBoundOffset(frame.upper)) == types.Greater {
		return nil, handlererrors.NewCommandErrorMsg(5339900, fmt.Sprintf("Lower bound must not exceed upper bound: [%v, %v]", rangeBoundOffset(frame.lower), rangeBoundOffset(frame.upper)))
	}
	return frame, nil
}

func (f *windowRangeSpec) parseBound(ctx context.Context, value any) (any, error) {
	if word, ok := value.(string); ok {
		switch word {
		case "unbounded":
			return nil, nil
		case "current":
			return word, nil
		}
	}
	value, err := windowBoundValue(ctx, value)
	if err != nil {
		return nil, err
	}
	if f.unit != "" {
		n, ok := windowOffset(value)
		if !ok {
			return nil, rangeParseError("With 'unit', range-based bounds must be an integer")
		}
		return n, nil
	}
	if !rangeNumber(value) {
		return nil, rangeParseError("Range-based bounds expression must be a number")
	}
	return value, nil
}

func rangeNumber(value any) bool {
	switch value.(type) {
	case int32, int64, float64, types.Decimal128:
		return true
	default:
		return false
	}
}

func rangeBoundOffset(bound any) any {
	if bound == "current" {
		return int64(0)
	}
	return bound
}

func (f *windowRangeSpec) setSort(sortBy *types.Document) error {
	if sortBy.Len() != 1 {
		return handlererrors.NewCommandErrorMsg(5339902, "Range-based bounds require sortBy a single field")
	}
	key := sortBy.Command()
	dir, err := common.GetSortType(key, must.NotFail(sortBy.Get(key)))
	if err != nil {
		return err
	}
	if dir != types.Ascending {
		return handlererrors.NewCommandErrorMsg(8947401, "Range-based bounds require an ascending sortBy")
	}
	f.path, err = types.NewPathFromString(key)
	return err
}

func (f *windowRangeSpec) sortValues(ctx context.Context, part []*types.Document) ([]any, error) {
	values := make([]any, len(part))
	for i, doc := range part {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value, _ := doc.GetByPath(f.path)
		if f.unit != "" {
			if _, ok := value.(time.Time); !ok {
				return nil, handlererrors.NewCommandErrorMsg(5429513, "Invalid range: Expected the sortBy field to be a Date")
			}
		} else if !rangeNumber(value) {
			return nil, handlererrors.NewCommandErrorMsg(5429414, "Invalid range: Expected the sortBy field to be a number")
		}
		values[i] = value
	}
	return values, nil
}

func (f *windowRangeSpec) offset(value, offset any) (any, error) {
	if f.unit == "" {
		return aggregations.SumNumbers(value, offset), nil
	}
	target := addUTCDateUnits(value.(time.Time), offset.(int64), f.unit)
	if target == nil {
		if f.unit == "millisecond" {
			return nil, handlererrors.NewCommandErrorMsg(159, fmt.Sprintf("Overflow while adding %dms to %dms", offset, value.(time.Time).UnixMilli()))
		}
		return nil, handlererrors.NewCommandErrorMsg(5166406, "dateAdd overflowed")
	}
	return target, nil
}

func (f *windowRangeSpec) bounds(values []any, i int) (lo, hi int, err error) {
	hi = len(values) - 1
	if f.lower == "current" {
		lo = i
	} else if f.lower != nil {
		lower, err := f.offset(values[i], f.lower)
		if err != nil {
			return 0, 0, err
		}
		lo = stdsort.Search(len(values), func(j int) bool {
			return types.CompareOrder(values[j], lower, types.Ascending) != types.Less
		})
	}
	if f.upper == "current" {
		hi = i
	} else if f.upper != nil {
		upper, err := f.offset(values[i], f.upper)
		if err != nil {
			return 0, 0, err
		}
		hi = stdsort.Search(len(values), func(j int) bool {
			return types.CompareOrder(values[j], upper, types.Ascending) == types.Greater
		}) - 1
	}
	return lo, hi, nil
}
