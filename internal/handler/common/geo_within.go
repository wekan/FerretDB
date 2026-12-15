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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

type planarBox struct{ minX, minY, maxX, maxY float64 }

// ValidateGeoWithin validates the supported planar $box expression.
func ValidateGeoWithin(value any) error {
	_, err := parseGeoWithinBox(value)
	return err
}

func parseGeoWithinBox(value any) (planarBox, error) {
	doc, ok := value.(*types.Document)
	if ok && doc.Len() == 1 {
		arg, _ := doc.Get("$box")
		if corners, ok := arg.(*types.Array); ok && corners.Len() == 2 {
			first, _ := corners.Get(0)
			second, _ := corners.Get(1)
			x1, y1, firstOK := geoWithinPoint(first)
			x2, y2, secondOK := geoWithinPoint(second)
			if firstOK && secondOK {
				return planarBox{min(x1, x2), min(y1, y2), max(x1, x2), max(y1, y2)}, nil
			}
		}
	}
	return planarBox{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
		"$geoWithin requires a $box containing two finite coordinate pairs")
}

func geoWithinPoint(value any) (float64, float64, bool) {
	var a, b any
	switch v := value.(type) {
	case *types.Array:
		if v.Len() != 2 {
			return 0, 0, false
		}
		a, _ = v.Get(0)
		b, _ = v.Get(1)
	case *types.Document:
		if v.Len() != 2 {
			return 0, 0, false
		}
		values := v.Values()
		a, b = values[0], values[1]
	default:
		return 0, 0, false
	}

	x, y := planarCoordinate(a), planarCoordinate(b)
	return x, y, !math.IsNaN(x) && !math.IsNaN(y) && !math.IsInf(x, 0) && !math.IsInf(y, 0)
}

func (box planarBox) contains(value any) bool {
	if x, y, ok := geoWithinPoint(value); ok {
		return x >= box.minX && x <= box.maxX && y >= box.minY && y <= box.maxY
	}
	if array, ok := value.(*types.Array); ok {
		for i := 0; i < array.Len(); i++ {
			point, _ := array.Get(i)
			if x, y, ok := geoWithinPoint(point); ok && x >= box.minX && x <= box.maxX && y >= box.minY && y <= box.maxY {
				return true
			}
		}
	}
	return false
}
