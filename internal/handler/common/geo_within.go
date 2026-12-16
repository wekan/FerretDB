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
	"cmp"
	"math"

	"github.com/golang/geo/s1"
	"github.com/golang/geo/s2"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

type geoWithinRegion struct {
	test               func(x, y float64) bool
	line               func(*types.Array) bool
	area               func(*types.Array) bool
	spherical          bool
	implicationPolygon *s2.Polygon
}

// ValidateGeoWithin validates the supported planar and spherical regions.
func ValidateGeoWithin(operator string, value any) error {
	_, err := parseGeoWithin(operator, value)
	return err
}

func parseGeoWithin(operator string, value any) (geoWithinRegion, error) {
	doc, ok := value.(*types.Document)
	if !ok {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			operator+" requires a geometry object")
	}
	var region geoWithinRegion
	for _, key := range doc.Keys() {
		if operator == "$geoWithin" && region.test != nil {
			return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
				"$geoWithin does not accept multiple shapes")
		}
		if key == "$uniqueDocs" {
			continue
		}
		arg, _ := doc.Get(key)
		var err error
		region, err = parseGeoWithinShape(key, arg)
		if err != nil {
			return geoWithinRegion{}, err
		}
	}
	if region.test == nil {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			operator+" requires a geometry")
	}
	return region, nil
}

func parseGeoWithinShape(key string, arg any) (geoWithinRegion, error) {
	switch key {
	case "$polygon":
		return parseGeoWithinPolygon(arg)
	case "$geometry":
		return parseGeoWithinGeometry(arg)
	}
	length, field := geoContainerFields(arg)
	if length < 2 || (key != "$box" && length != 2) {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"$geoWithin requires two arguments for "+key)
	}
	first, second := field(0), field(1)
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
			if radius >= 0 {
				return geoWithinRegion{test: func(px, py float64) bool {
					switch {
					case px == x:
						return CompareAxisAlignedDistance(y, py, radius) <= 0
					case py == y:
						return CompareAxisAlignedDistance(x, px, radius) <= 0
					default:
						return math.Hypot(px-x, py-y) <= radius
					}
				}}, nil
			}
		case "$centerSphere":
			radius := planarCoordinate(second)
			if validSphericalCoordinates(x, y) && radius >= 0 {
				return sphericalGeoWithinCircle(x, y, radius), nil
			}
		}
	}

	return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "invalid $geoWithin geometry "+key)
}

// CompareAxisAlignedDistance compares a coordinate's distance from the origin
// with radius without rounding a subtraction of the two coordinates.
func CompareAxisAlignedDistance(origin, coordinate, radius float64) int {
	if coordinate < origin {
		return cmp.Compare(origin-radius, coordinate)
	}
	return cmp.Compare(coordinate, origin+radius)
}

func validSphericalCoordinates(lon, lat float64) bool {
	return math.Abs(lon) <= 180 && math.Abs(lat) <= 90
}

func sphericalGeoWithinCircle(lon, lat, radius float64) geoWithinRegion {
	const radians = math.Pi / 180
	centerLat := lat * radians
	centerCos := math.Cos(centerLat)
	center := s2.PointFromLatLng(s2.LatLngFromDegrees(lat, lon))
	antipode := s2.Point{Vector: center.Mul(-1)}
	limit := s1.ChordAngleFromAngle(s1.Angle(min(radius, math.Pi)))
	containsEdge := func(a, b s2.Point) bool {
		_, outside := s2.UpdateMaxDistance(center, a, b, limit)
		return !outside
	}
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
	}, line: func(coordinates *types.Array) bool {
		points := geoWithinPolyline(coordinates)
		if points == nil {
			return false
		}
		for i := 1; i < len(points); i++ {
			if !containsEdge(points[i-1], points[i]) {
				return false
			}
		}
		return true
	}, area: func(coordinates *types.Array) bool {
		polygon, err := geoWithinSphericalPolygon(coordinates, false)
		if err != nil || (radius < math.Pi && polygon.ContainsPoint(antipode)) {
			return false
		}
		for i := range polygon.NumEdges() {
			edge := polygon.Edge(i)
			if !containsEdge(edge.V0, edge.V1) {
				return false
			}
		}
		return true
	}}
}

func parseGeoWithinPolygon(value any) (geoWithinRegion, error) {
	length, field := geoContainerFields(value)
	if length < 3 {
		return geoWithinRegion{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue,
			"$polygon requires at least three finite coordinate pairs")
	}

	type vertex struct{ x, y float64 }
	vertices := make([]vertex, length)
	for i := range vertices {
		point := field(i)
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

func parseGeoWithinGeometry(value any) (geoWithinRegion, error) {
	doc, ok := value.(*types.Document)
	if !ok {
		return geoWithinRegion{}, geoWithinGeometryError("expected a GeoJSON Polygon or MultiPolygon")
	}
	kindValue, _ := doc.Get("type")
	kind, _ := kindValue.(string)
	value, _ = doc.Get("coordinates")
	coordinates, ok := value.(*types.Array)
	if !ok || coordinates.Len() == 0 {
		return geoWithinRegion{}, geoWithinGeometryError("coordinates must be a nonempty array")
	}

	strictWinding, validCRS := GeoJSONCRS(doc)
	if !validCRS {
		return geoWithinRegion{}, geoWithinGeometryError("invalid or unsupported GeoJSON coordinate reference system")
	}
	if strictWinding && (kind != "Polygon" || coordinates.Len() != 1) {
		return geoWithinRegion{}, geoWithinGeometryError("strict winding requires a Polygon with one ring")
	}

	var polygons []*s2.Polygon
	switch kind {
	case "Polygon":
		polygon, err := geoWithinSphericalPolygon(coordinates, strictWinding)
		if err != nil {
			return geoWithinRegion{}, err
		}
		polygons = append(polygons, polygon)
	case "MultiPolygon":
		for i := 0; i < coordinates.Len(); i++ {
			value, _ := coordinates.Get(i)
			rings, ok := value.(*types.Array)
			if !ok {
				return geoWithinRegion{}, geoWithinGeometryError("MultiPolygon members must be arrays of rings")
			}
			polygon, err := geoWithinSphericalPolygon(rings, false)
			if err != nil {
				return geoWithinRegion{}, err
			}
			polygons = append(polygons, polygon)
		}
	default:
		return geoWithinRegion{}, geoWithinGeometryError("expected a GeoJSON Polygon or MultiPolygon")
	}

	var implicationPolygon *s2.Polygon
	if kind == "Polygon" && !strictWinding {
		implicationPolygon = polygons[0]
	}
	return geoWithinRegion{spherical: true, implicationPolygon: implicationPolygon, test: func(x, y float64) bool {
		if !validSphericalCoordinates(x, y) {
			return false
		}
		point := s2.PointFromLatLng(s2.LatLngFromDegrees(y, x))
		for _, polygon := range polygons {
			if polygon.ContainsPoint(point) {
				return true
			}
		}
		return false
	}, line: func(coordinates *types.Array) bool {
		return geoWithinLine(polygons, coordinates)
	}, area: func(coordinates *types.Array) bool {
		inner, err := geoWithinSphericalPolygon(coordinates, false)
		if err != nil {
			return false
		}
		for _, outer := range polygons {
			if outer.Contains(inner) {
				return true
			}
		}
		return false
	}}, nil
}

func geoWithinLine(polygons []*s2.Polygon, coordinates *types.Array) bool {
	points := geoWithinPolyline(coordinates)
	if points == nil {
		return false
	}

	for _, polygon := range polygons {
		if geoWithinPolygonContainsLine(polygon, points) {
			return true
		}
	}
	return false
}

func geoWithinPolyline(coordinates *types.Array) s2.Polyline {
	if coordinates.Len() < 2 {
		return nil
	}
	points := make(s2.Polyline, 0, coordinates.Len())
	for i := range coordinates.Len() {
		value, _ := coordinates.Get(i)
		x, y, ok := geoArrayPosition(value)
		if !ok || !validSphericalCoordinates(x, y) {
			return nil
		}
		point := s2.PointFromLatLng(s2.LatLngFromDegrees(y, x))
		if len(points) == 0 || point != points[len(points)-1] {
			points = append(points, point)
		}
	}
	if len(points) < 2 {
		return nil
	}
	if err := points.Validate(); err != nil {
		return nil
	}

	return points
}

func geoWithinPolygonContainsLine(polygon *s2.Polygon, points s2.Polyline) bool {
	for _, point := range points {
		if !polygon.ContainsPoint(point) {
			return false
		}
	}
	for i := 1; i < len(points); i++ {
		a, b := points[i-1], points[i]
		for _, loop := range polygon.Loops() {
			for j := 0; j < loop.NumVertices(); j++ {
				if s2.CrossingSign(a, b, loop.Vertex(j), loop.Vertex(j+1)) == s2.Cross {
					return false
				}
			}
		}
		if !polygon.ContainsPoint(s2.Interpolate(0.5, a, b)) {
			return false
		}
	}
	return true
}

// GeoJSONCRS reports whether winding determines the polygon interior and
// whether the geometry declares a supported coordinate reference system.
func GeoJSONCRS(doc *types.Document) (strictWinding, valid bool) {
	value, err := doc.Get("crs")
	if err != nil {
		return false, true
	}
	crs, ok := value.(*types.Document)
	if !ok {
		return false, false
	}
	kind, _ := crs.Get("type")
	propertiesValue, _ := crs.Get("properties")
	properties, ok := propertiesValue.(*types.Document)
	if kind != "name" || !ok {
		return false, false
	}
	nameValue, _ := properties.Get("name")
	name, _ := nameValue.(string)
	switch name {
	case "EPSG:4326", "urn:ogc:def:crs:OGC:1.3:CRS84":
		return false, true
	case "urn:x-mongodb:crs:strictwinding:EPSG:4326":
		return true, true
	default:
		return false, false
	}
}

func geoWithinSphericalPolygon(rings *types.Array, strictWinding bool) (*s2.Polygon, error) {
	if rings.Len() == 0 {
		return nil, geoWithinGeometryError("Polygon needs an exterior ring")
	}
	loops := make([]*s2.Loop, 0, rings.Len())
	for i := 0; i < rings.Len(); i++ {
		value, _ := rings.Get(i)
		ring, ok := value.(*types.Array)
		if !ok || ring.Len() < 4 {
			return nil, geoWithinGeometryError("each Polygon ring needs at least four positions")
		}

		points := make([]s2.Point, 0, ring.Len())
		for j := 0; j < ring.Len(); j++ {
			value, _ := ring.Get(j)
			x, y, ok := geoArrayPosition(value)
			if !ok || !validSphericalCoordinates(x, y) {
				return nil, geoWithinGeometryError("Polygon positions require valid longitude and latitude")
			}
			point := s2.PointFromLatLng(s2.LatLngFromDegrees(y, x))
			if len(points) == 0 || point != points[len(points)-1] {
				points = append(points, point)
			}
		}
		if len(points) < 4 || points[0] != points[len(points)-1] {
			return nil, geoWithinGeometryError("each Polygon ring must close at its first position")
		}
		loop := s2.LoopFromPoints(points[:len(points)-1])
		if err := loop.Validate(); err != nil {
			return nil, geoWithinGeometryError(err.Error())
		}
		if !strictWinding {
			loop.Normalize()
		}
		if i != 0 && !loops[0].ContainsNested(loop) {
			return nil, geoWithinGeometryError("a Polygon hole must be inside its exterior ring")
		}
		loops = append(loops, loop)
	}

	if !geoWithinValidRingEdges(loops) {
		return nil, geoWithinGeometryError("Polygon rings cannot cross, repeat vertices, or share edges")
	}
	polygon := s2.PolygonFromLoops(loops)
	if err := polygon.Validate(); err != nil {
		return nil, geoWithinGeometryError(err.Error())
	}
	for _, hole := range polygon.Loops()[1:] {
		if !hole.IsHole() {
			return nil, geoWithinGeometryError("Polygon interior rings cannot be nested")
		}
	}
	return polygon, nil
}

// geoWithinValidRingEdges checks intersections that S2's Validate methods
// leave unchecked. Rings may meet at vertices without sharing an edge.
func geoWithinValidRingEdges(loops []*s2.Loop) bool {
	index := s2.NewShapeIndex()
	for _, loop := range loops {
		index.Add(loop)
	}
	query := s2.NewCrossingEdgeQuery(index)
	for _, loop := range loops {
		n := loop.NumEdges()
		for i := 0; i < n; i++ {
			edge := loop.Edge(i)
			for shape, crossings := range query.CrossingsEdgeMap(edge.V0, edge.V1, s2.CrossingTypeAll) {
				for _, j := range crossings {
					if shape == loop {
						if j != i && j != (i+1)%n && j != (i+n-1)%n {
							return false
						}
						continue
					}
					other := shape.Edge(j)
					if edge == other || (edge.V0 == other.V1 && edge.V1 == other.V0) ||
						s2.CrossingSign(edge.V0, edge.V1, other.V0, other.V1) == s2.Cross {
						return false
					}
				}
			}
		}
	}
	return true
}

func geoWithinGeometryError(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$geoWithin: "+message)
}

func geoWithinPoint(value any) (float64, float64, bool) {
	return geoPosition(value, false)
}

func geoArrayPosition(value any) (float64, float64, bool) {
	array, ok := value.(*types.Array)
	if !ok {
		return 0, 0, false
	}
	return geoPosition(array, true)
}

// GeoJSON positions and stored legacy points can include extra ordinates,
// which do not affect longitude-latitude matching. Legacy query origins
// must have two values.
func geoPosition(value any, allowExtra bool) (float64, float64, bool) {
	var a, b any
	switch v := value.(type) {
	case *types.Array:
		if v.Len() < 2 || (!allowExtra && v.Len() != 2) {
			return 0, 0, false
		}
		a, _ = v.Get(0)
		b, _ = v.Get(1)
	case *types.Document:
		if v.Len() < 2 || (!allowExtra && v.Len() != 2) {
			return 0, 0, false
		}
		keys := v.Keys()
		a, _ = v.Get(keys[0])
		b, _ = v.Get(keys[1])
	default:
		return 0, 0, false
	}

	x, y := planarCoordinate(a), planarCoordinate(b)
	return x, y, !math.IsNaN(x) && !math.IsNaN(y) && !math.IsInf(x, 0) && !math.IsInf(y, 0)
}

// containsGeometry matches a single stored geometry. Ordinary BSON arrays
// of geometries use any-element matching in contains.
func (region geoWithinRegion) containsGeometry(value any) bool {
	if doc, ok := value.(*types.Document); ok && region.spherical {
		kindValue, _ := doc.Get("type")
		kind, ok := kindValue.(string)
		if kind == "GeometryCollection" {
			geometries, _ := doc.Get("geometries")
			return region.containsGeometryCollection(geometries)
		}
		if ok {
			return region.containsGeoJSON(doc, kind)
		}
	}
	x, y, ok := geoPosition(value, true)
	return ok && region.test(x, y)
}

func (region geoWithinRegion) containsGeoJSON(doc *types.Document, kind string) bool {
	strictWinding, validCRS := GeoJSONCRS(doc)
	if !validCRS || strictWinding {
		return false
	}
	coordinates, _ := doc.Get("coordinates")
	switch kind {
	case "Point":
		x, y, ok := geoPosition(coordinates, true)
		return ok && region.test(x, y)
	case "Polygon":
		rings, ok := coordinates.(*types.Array)
		return ok && region.area != nil && region.area(rings)
	case "MultiPolygon":
		return allGeoWithinComponents(coordinates, region.area)
	case "LineString":
		line, ok := coordinates.(*types.Array)
		return ok && region.line != nil && region.line(line)
	case "MultiLineString":
		return allGeoWithinComponents(coordinates, region.line)
	case "MultiPoint":
		points, ok := coordinates.(*types.Array)
		if !ok || points.Len() == 0 {
			return false
		}
		for i := 0; i < points.Len(); i++ {
			value, _ := points.Get(i)
			x, y, ok := geoArrayPosition(value)
			if !ok || !region.test(x, y) {
				return false
			}
		}
		return true
	}
	return false
}

func (region geoWithinRegion) containsGeometryCollection(value any) bool {
	geometries, ok := value.(*types.Array)
	if !ok || geometries.Len() == 0 {
		return false
	}
	for i := 0; i < geometries.Len(); i++ {
		value, _ := geometries.Get(i)
		doc, ok := value.(*types.Document)
		if !ok {
			return false
		}
		kindValue, _ := doc.Get("type")
		kind, _ := kindValue.(string)
		if !region.containsGeoJSON(doc, kind) {
			return false
		}
	}
	return true
}

func allGeoWithinComponents(coordinates any, match func(*types.Array) bool) bool {
	components, ok := coordinates.(*types.Array)
	if !ok || components.Len() == 0 || match == nil {
		return false
	}
	for i := 0; i < components.Len(); i++ {
		value, _ := components.Get(i)
		component, ok := value.(*types.Array)
		if !ok || !match(component) {
			return false
		}
	}
	return true
}

func (region geoWithinRegion) contains(value any) bool {
	if region.containsGeometry(value) {
		return true
	}
	if array, ok := value.(*types.Array); ok {
		for i := 0; i < array.Len(); i++ {
			geometry, _ := array.Get(i)
			if region.containsGeometry(geometry) {
				return true
			}
		}
	}
	return false
}
