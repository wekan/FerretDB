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
	"github.com/golang/geo/s2"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

type geoIntersectionShape struct {
	points   []s2.Point
	lines    []*s2.Polyline
	polygons []*s2.Polygon
}

// ValidateGeoIntersects validates the spherical query geometry.
func ValidateGeoIntersects(value any) error {
	_, err := parseGeoIntersects(value)
	return err
}

func parseGeoIntersects(value any) (*geoIntersectionShape, error) {
	var query *geoIntersectionShape
	if expr, ok := value.(*types.Document); ok {
		for _, key := range expr.Keys() {
			switch key {
			case "$uniqueDocs":
				continue
			case "$geometry":
				geometry, _ := expr.Get(key)
				query = new(geoIntersectionShape)
				if query.addPoint(geometry, false) {
					continue
				}
				if doc, ok := geometry.(*types.Document); ok && query.addGeoJSON(doc, true) {
					continue
				}
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
					"$geoIntersects requires a valid $geometry")
			case "$centerSphere":
				circle, _ := expr.Get(key)
				if _, err := parseGeoWithinShape(key, circle); err != nil {
					return nil, err
				}
				// The legacy circle parses successfully but supplies no
				// geometry that can participate in an intersection.
				query = new(geoIntersectionShape)
			default:
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
					"unknown geo specifier: "+key)
			}
		}
	}
	if query == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"$geoIntersects requires a geometry")
	}
	return query, nil
}

// addGeoJSON flattens multipart geometries. Callers discard the shape when
// any component is invalid.
func (shape *geoIntersectionShape) addGeoJSON(doc *types.Document, query bool) bool {
	kind, _ := doc.Get("type")
	// GeometryCollection parses each member with its own CRS. The wrapper has none.
	if kind == "GeometryCollection" {
		members, _ := doc.Get("geometries")
		return allGeoIntersectionMembers(members, func(value any) bool {
			member, ok := value.(*types.Document)
			if !ok {
				return false
			}
			kind, _ := member.Get("type")
			return kind != "GeometryCollection" && shape.addGeoJSON(member, false)
		})
	}
	strict, valid := GeoJSONCRS(doc)
	if !valid || (strict && (!query || kind != "Polygon")) {
		return false
	}
	coords, _ := doc.Get("coordinates")
	switch kind {
	case "Point":
		return shape.addPoint(coords, true)
	case "MultiPoint":
		return allGeoIntersectionMembers(coords, func(value any) bool {
			array, ok := value.(*types.Array)
			return ok && shape.addPoint(array, true)
		})
	case "LineString":
		return shape.addLine(coords)
	case "MultiLineString":
		return allGeoIntersectionMembers(coords, shape.addLine)
	case "Polygon":
		return shape.addPolygon(coords, strict)
	case "MultiPolygon":
		return allGeoIntersectionMembers(coords, func(value any) bool { return shape.addPolygon(value, false) })
	default:
		return false
	}
}

func allGeoIntersectionMembers(value any, add func(any) bool) bool {
	members, ok := value.(*types.Array)
	if !ok || members.Len() == 0 {
		return false
	}
	for i := range members.Len() {
		member, _ := members.Get(i)
		if !add(member) {
			return false
		}
	}
	return true
}

func (shape *geoIntersectionShape) addPoint(value any, allowExtra bool) bool {
	lon, lat, ok := geoPosition(value, allowExtra)
	if !ok || !validSphericalCoordinates(lon, lat) {
		return false
	}
	shape.points = append(shape.points, s2.PointFromLatLng(s2.LatLngFromDegrees(lat, lon).Normalized()))
	return true
}

func (shape *geoIntersectionShape) addLine(value any) bool {
	coords, ok := value.(*types.Array)
	if !ok {
		return false
	}
	line := geoWithinPolyline(coords)
	if line == nil {
		return false
	}
	shape.lines = append(shape.lines, &line)
	return true
}

func (shape *geoIntersectionShape) addPolygon(value any, strict bool) bool {
	rings, ok := value.(*types.Array)
	if !ok || (strict && rings.Len() != 1) {
		return false
	}
	polygon, err := geoWithinSphericalPolygon(rings, strict)
	if err != nil {
		return false
	}
	shape.polygons = append(shape.polygons, polygon)
	return true
}

func (query *geoIntersectionShape) matches(value any) bool {
	if query.matchesGeometry(value) {
		return true
	}
	if array, ok := value.(*types.Array); ok {
		for i := range array.Len() {
			member, _ := array.Get(i)
			if query.matchesGeometry(member) {
				return true
			}
		}
	}
	return false
}

func (query *geoIntersectionShape) matchesGeometry(value any) bool {
	var stored geoIntersectionShape
	if doc, ok := value.(*types.Document); ok && doc.Has("type") {
		return stored.addGeoJSON(doc, false) && query.intersects(&stored)
	}
	return stored.addPoint(value, true) && query.intersects(&stored)
}

func (shape *geoIntersectionShape) intersects(other *geoIntersectionShape) bool {
	for _, point := range shape.points {
		if other.intersectsPoint(point) {
			return true
		}
	}
	for _, point := range other.points {
		if shape.intersectsPoint(point) {
			return true
		}
	}
	for _, line := range shape.lines {
		for _, otherLine := range other.lines {
			if line.Intersects(otherLine) {
				return true
			}
		}
		for _, polygon := range other.polygons {
			if geoPolygonIntersectsLine(polygon, line) {
				return true
			}
		}
	}
	for _, polygon := range shape.polygons {
		for _, line := range other.lines {
			if geoPolygonIntersectsLine(polygon, line) {
				return true
			}
		}
		for _, otherPolygon := range other.polygons {
			if polygon.Intersects(otherPolygon) {
				return true
			}
		}
	}
	return false
}

func (shape *geoIntersectionShape) intersectsPoint(point s2.Point) bool {
	for _, other := range shape.points {
		if point.Distance(other).Radians() <= geoIntersectionRoundingRadians {
			return true
		}
	}
	for _, line := range shape.lines {
		for i := range line.NumEdges() {
			edge := line.Edge(i)
			if geoPointOnEdge(point, edge) {
				return true
			}
		}
	}
	for _, polygon := range shape.polygons {
		if polygon.ContainsPoint(point) {
			return true
		}
		for i := range polygon.NumEdges() {
			if geoPointOnEdge(point, polygon.Edge(i)) {
				return true
			}
		}
	}
	return false
}

// Allow for rounding when converting coordinates to unit vectors.
const geoIntersectionRoundingRadians = 1e-15

func geoPointOnEdge(point s2.Point, edge s2.Edge) bool {
	return s2.DistanceFromSegment(point, edge.V0, edge.V1).Radians() <= geoIntersectionRoundingRadians
}

func geoPolygonIntersectsLine(polygon *s2.Polygon, line *s2.Polyline) bool {
	for _, point := range *line {
		if polygon.ContainsPoint(point) {
			return true
		}
	}
	for i := range line.NumEdges() {
		edge := line.Edge(i)
		for j := range polygon.NumEdges() {
			boundary := polygon.Edge(j)
			if s2.CrossingSign(edge.V0, edge.V1, boundary.V0, boundary.V1) == s2.Cross {
				return true
			}
		}
	}
	return false
}
