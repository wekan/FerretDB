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

type geoWithinRegion struct {
	test      func(x, y float64) bool
	spherical bool
}

// ValidateGeoWithin validates the supported planar regions.
func ValidateGeoWithin(value any) error {
	_, err := parseGeoWithin(value)
	return err
}

func parseGeoWithin(value any) (geoWithinRegion, error) {
	doc, ok := value.(*types.Document)
	if !ok || doc.Len() != 1 {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"$geoWithin requires a single supported geometry")
	}

	key := doc.Keys()[0]
	arg, _ := doc.Get(key)
	if key == "$polygon" {
		return parseGeoWithinPolygon(arg)
	}
	pair, ok := arg.(*types.Array)
	if !ok || pair.Len() != 2 {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"$geoWithin requires two arguments for "+key)
	}
	first, _ := pair.Get(0)
	second, _ := pair.Get(1)
	x, y, valid := geoWithinPoint(first)
	if valid {
		switch key {
		case "$box":
			x2, y2, ok := geoWithinPoint(second)
			if ok {
				return geoWithinRegion{test: func(px, py float64) bool {
					return px >= min(x, x2) && px <= max(x, x2) && py >= min(y, y2) && py <= max(y, y2)
				}}, nil
			}
		case "$center":
			radius := planarCoordinate(second)
			if radius >= 0 && !math.IsInf(radius, 0) {
				return geoWithinRegion{test: func(px, py float64) bool {
					return math.Hypot(px-x, py-y) <= radius
				}}, nil
			}
		case "$centerSphere":
			radius := planarCoordinate(second)
			if validSphericalCoordinates(x, y) && radius >= 0 && !math.IsInf(radius, 0) {
				return sphericalGeoWithinCircle(x, y, radius), nil
			}
		}
	}

	return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "invalid $geoWithin geometry "+key)
}

func validSphericalCoordinates(lon, lat float64) bool {
	return math.Abs(lon) <= 180 && math.Abs(lat) <= 90
}

func sphericalGeoWithinCircle(lon, lat, radius float64) geoWithinRegion {
	const radians = math.Pi / 180
	centerLat := lat * radians
	centerCos := math.Cos(centerLat)
	return geoWithinRegion{spherical: true, test: func(pointLon, pointLat float64) bool {
		if !validSphericalCoordinates(pointLon, pointLat) {
			return false
		}
		dLat := (pointLat - lat) * radians
		dLon := math.Remainder(pointLon-lon, 360) * radians
		sinLat, sinLon := math.Sin(dLat/2), math.Sin(dLon/2)
		h := sinLat*sinLat + centerCos*math.Cos(pointLat*radians)*sinLon*sinLon
		angle := 2 * math.Asin(math.Sqrt(min(1, max(0, h))))
		return angle <= radius
	}}
}

func parseGeoWithinPolygon(value any) (geoWithinRegion, error) {
	array, ok := value.(*types.Array)
	if !ok || array.Len() < 3 {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"$polygon requires at least three finite coordinate pairs")
	}

	type vertex struct{ x, y float64 }
	vertices := make([]vertex, array.Len())
	for i := range vertices {
		point, _ := array.Get(i)
		x, y, ok := geoWithinPoint(point)
		if !ok {
			return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
				"$polygon vertices must be finite coordinate pairs")
		}
		vertices[i] = vertex{x, y}
	}

	return geoWithinRegion{test: func(x, y float64) bool {
		inside := false
		prior := vertices[len(vertices)-1]
		for _, next := range vertices {
			// Count intersections with a horizontal ray. A half-open
			// y interval counts a shared vertex only once.
			if x >= min(prior.x, next.x) && x <= max(prior.x, next.x) &&
				y >= min(prior.y, next.y) && y <= max(prior.y, next.y) &&
				(x-prior.x)*(next.y-prior.y) == (y-prior.y)*(next.x-prior.x) {
				return true
			}
			if (prior.y > y) != (next.y > y) {
				fraction := (y - prior.y) / (next.y - prior.y)
				if x < prior.x+fraction*(next.x-prior.x) {
					inside = !inside
				}
			}
			prior = next
		}
		return inside
	}}, nil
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

func (region geoWithinRegion) point(value any) (float64, float64, bool) {
	if region.spherical {
		if doc, ok := value.(*types.Document); ok {
			kind, _ := doc.Get("type")
			if kind == "Point" {
				value, _ = doc.Get("coordinates")
			}
		}
	}
	return geoWithinPoint(value)
}

func (region geoWithinRegion) contains(value any) bool {
	if x, y, ok := region.point(value); ok {
		return region.test(x, y)
	}
	if array, ok := value.(*types.Array); ok {
		for i := 0; i < array.Len(); i++ {
			point, _ := array.Get(i)
			if x, y, ok := region.point(point); ok && region.test(x, y) {
				return true
			}
		}
	}
	return false
}
