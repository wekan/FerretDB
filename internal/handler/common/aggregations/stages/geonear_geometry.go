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
	"fmt"
	"math"

	"github.com/golang/geo/s2"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// geoGeometryDistance finds the shortest angular distance to a GeoJSON geometry.
func geoGeometryDistance(origin geoPoint, geometry *types.Document) (float64, error) {
	kind, err := common.GetRequiredParam[string](geometry, "type")
	if err != nil {
		return 0, err
	}
	if kind == "GeometryCollection" {
		members, err := common.GetRequiredParam[*types.Array](geometry, "geometries")
		if err != nil {
			return 0, err
		}
		shortest := math.Inf(1)
		for i := 0; i < members.Len(); i++ {
			member, ok := must.NotFail(members.Get(i)).(*types.Document)
			if !ok {
				return 0, geoNearError("GeometryCollection members must be GeoJSON objects")
			}
			distance, err := geoGeometryDistance(origin, member)
			if err != nil {
				return 0, err
			}
			shortest = min(shortest, distance)
		}
		return shortest, nil
	}
	positions, err := common.GetRequiredParam[*types.Array](geometry, "coordinates")
	if err != nil {
		return 0, err
	}
	switch kind {
	case "Point":
		point, err := geoGeometryPosition(positions)
		if err != nil {
			return 0, err
		}
		return sphereAngle(origin, point), nil
	case "MultiPoint":
		shortest := math.Inf(1)
		for i := 0; i < positions.Len(); i++ {
			point, err := geoGeometryPosition(must.NotFail(positions.Get(i)))
			if err != nil {
				return 0, err
			}
			shortest = min(shortest, sphereAngle(origin, point))
		}
		return shortest, nil
	case "LineString":
		return geoLineDistance(origin, positions)
	case "Polygon":
		return geoPolygonDistance(origin, positions)
	case "MultiLineString", "MultiPolygon":
		if positions.Len() == 0 {
			return 0, geoNearError(kind + " must contain at least one member")
		}
		shortest := math.Inf(1)
		for i := 0; i < positions.Len(); i++ {
			member, ok := must.NotFail(positions.Get(i)).(*types.Array)
			if !ok {
				return 0, geoNearError(kind + " coordinates must contain arrays")
			}
			var distance float64
			var err error
			if kind == "MultiPolygon" {
				polygon := must.NotFail(types.NewDocument("type", "Polygon", "coordinates", member))
				distance, err = geoGeometryDistance(origin, polygon)
			} else {
				distance, err = geoLineDistance(origin, member)
			}
			if err != nil {
				return 0, err
			}
			shortest = min(shortest, distance)
		}
		return shortest, nil
	default:
		return 0, geoNearError(fmt.Sprintf("Unsupported GeoJSON geometry type %q", kind))
	}
}

func geoGeometryPosition(value any) (geoPoint, error) {
	if _, ok := value.(*types.Array); !ok {
		return geoPoint{}, geoNearError("GeoJSON positions must be coordinate arrays")
	}
	point, _, err := parseGeoPoint(must.NotFail(types.NewDocument("type", "Point", "coordinates", value)), true)
	if err != nil {
		return geoPoint{}, err
	}
	if !point.isLongitudeLatitude() {
		return geoPoint{}, geoNearError("Longitude and latitude must be within [-180, 180] and [-90, 90]")
	}
	return point, nil
}

func geoS2Positions(positions *types.Array) ([]s2.Point, error) {
	points := make([]s2.Point, 0, positions.Len())
	for i := 0; i < positions.Len(); i++ {
		point, err := geoGeometryPosition(must.NotFail(positions.Get(i)))
		if err != nil {
			return nil, err
		}
		vertex := point.s2Point()
		if len(points) == 0 || vertex != points[len(points)-1] {
			points = append(points, vertex)
		}
	}
	return points, nil
}

func (p geoPoint) s2Point() s2.Point {
	return s2.PointFromLatLng(s2.LatLngFromDegrees(p.y, p.x))
}

func geoLineDistance(origin geoPoint, positions *types.Array) (float64, error) {
	points, err := geoS2Positions(positions)
	if err != nil {
		return 0, err
	}
	if len(points) < 2 {
		return 0, geoNearError("A LineString must have at least two distinct positions")
	}
	line := s2.Polyline(points)
	if err := line.Validate(); err != nil {
		return 0, geoNearError(err.Error())
	}
	query := origin.s2Point()
	shortest := math.Inf(1)
	for i := 1; i < len(points); i++ {
		shortest = min(shortest, s2.DistanceFromSegment(query, points[i-1], points[i]).Radians())
	}
	return shortest, nil
}

func geoPolygonDistance(origin geoPoint, rings *types.Array) (float64, error) {
	if rings.Len() == 0 {
		return 0, geoNearError("A Polygon must contain at least one ring")
	}
	loops := make([]*s2.Loop, 0, rings.Len())
	query := origin.s2Point()
	shortest := math.Inf(1)
	for i := 0; i < rings.Len(); i++ {
		ring, ok := must.NotFail(rings.Get(i)).(*types.Array)
		if !ok {
			return 0, geoNearError("Polygon rings must be coordinate arrays")
		}
		points, err := geoS2Positions(ring)
		if err != nil {
			return 0, err
		}
		if len(points) < 4 || points[0] != points[len(points)-1] {
			return 0, geoNearError("A polygon ring must have at least four positions and end at its first position")
		}
		loop := s2.LoopFromPoints(points[:len(points)-1])
		if err := loop.Validate(); err != nil {
			return 0, geoNearError(err.Error())
		}
		loop.Normalize()
		loops = append(loops, loop)

		for j := 1; j < len(points); j++ {
			shortest = min(shortest, s2.DistanceFromSegment(query, points[j-1], points[j]).Radians())
		}
	}
	polygon := s2.PolygonFromLoops(loops)
	if err := polygon.Validate(); err != nil {
		return 0, geoNearError(err.Error())
	}
	if polygon.ContainsPoint(query) {
		return 0, nil
	}
	return shortest, nil
}
