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
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type geoIndexCheck struct {
	path           types.Path
	filter         *types.Document
	bounds         backends.Plane2DOptions
	sphere         bool
	sphereVersion1 bool
}

// GeoIndexChecks validates the indexed locations in a document.
type GeoIndexChecks []geoIndexCheck

func newGeoIndexChecks(indexes []backends.IndexInfo) (GeoIndexChecks, error) {
	var checks GeoIndexChecks
	for _, index := range indexes {
		for _, key := range index.Key {
			if !key.Plane2D && !key.Sphere2D {
				continue
			}
			path, err := types.NewPathFromString(key.Field)
			if err != nil {
				return nil, err
			}
			checks = append(checks, geoIndexCheck{path, index.PartialFilterExpression, index.Plane2DOptions.WithDefaults(), key.Sphere2D, index.Sphere2DIndexVersion == 1})
		}
	}
	return checks, nil
}

// Validate examines every indexed point in doc, including points reached
// through multikey paths. Partial indexes only check their matching documents.
func (checks GeoIndexChecks) Validate(doc *types.Document) (handlererrors.ErrorCode, error) {
	for _, check := range checks {
		if check.filter != nil {
			matches, err := FilterDocument(doc, check.filter)
			if err != nil {
				return handlererrors.ErrBadValue, err
			}
			if !matches {
				continue
			}
		}
		values, err := commonpath.FindValues(doc, check.path, &commonpath.FindValuesOpts{
			FindArrayDocuments: true, FindArrayIndex: true,
		})
		if err != nil {
			return handlererrors.ErrBadValue, err
		}
		for _, value := range values {
			if check.sphere {
				if !validSphereIndexGeometry(value, check.sphereVersion1) {
					return handlererrors.ErrCannotExtractGeoKeys, fmt.Errorf("Can't extract geo keys: invalid 2dsphere geometry at %s", check.path)
				}
				continue
			}
			if code, err := visitPlanarPoints(value, check.bounds, nil, false, true); err != nil {
				return code, err
			}
		}
	}
	return 0, nil
}

// A region with no geographic restriction reuses the geometry parsers and
// validates every component of a stored GeoJSON value.
var sphereIndexRegion = geoWithinRegion{
	spherical: true,
	test:      validSphericalCoordinates,
	line: func(coordinates *types.Array) bool {
		return geoWithinPolyline(coordinates) != nil
	},
	area: func(coordinates *types.Array) bool {
		_, err := geoWithinSphericalPolygon(coordinates, false)
		return err == nil
	},
}

func validSphereIndexGeometry(value any, version1 bool) bool {
	switch value := value.(type) {
	case types.NullType:
		return !version1
	case *types.Array:
		if value.Len() == 0 {
			return !version1
		}
	case *types.Document:
		if version1 {
			raw, _ := value.Get("type")
			if kind, ok := raw.(string); ok {
				switch kind {
				case "Point", "LineString", "Polygon":
				default:
					return false
				}
			}
		}
	}
	return sphereIndexRegion.containsGeometry(value)
}

// VisitPlanarPoints visits the legacy points that can supply a distance.
func VisitPlanarPoints(value any, bounds backends.Plane2DOptions, visit func(float64, float64, any), spherical bool) (handlererrors.ErrorCode, error) {
	return visitPlanarPoints(value, bounds, visit, spherical, false)
}

// Index extraction also accepts objects whose named values are points.
func visitPlanarPoints(value any, bounds backends.Plane2DOptions, visit func(float64, float64, any), spherical, allowNamed bool) (handlererrors.ErrorCode, error) {
	length, field := geoContainerFields(value)
	if length == 0 {
		return 0, nil
	}
	if _, numeric := GeoNumber(field(0)); numeric {
		return visitPlanarPair(value, bounds, visit, spherical)
	}
	if _, named := value.(*types.Document); named && !allowNamed {
		return 0, nil
	}
	for i := 0; i < length; i++ {
		point := field(i)
		switch point.(type) {
		case *types.Array, *types.Document:
			if code, err := visitPlanarPair(point, bounds, visit, spherical); err != nil {
				return code, err
			}
		default:
			return 16804, errors.New("location object expected, location array not in correct format")
		}
	}
	return 0, nil
}

func geoContainerFields(value any) (int, func(int) any) {
	switch value := value.(type) {
	case *types.Array:
		return value.Len(), func(i int) any { return must.NotFail(value.Get(i)) }
	case *types.Document:
		fields := value.Values()
		return len(fields), func(i int) any { return fields[i] }
	default:
		return 0, nil
	}
}

func visitPlanarPair(value any, bounds backends.Plane2DOptions, visit func(float64, float64, any), spherical bool) (handlererrors.ErrorCode, error) {
	length, field := geoContainerFields(value)
	switch length {
	case 0:
		return 0, nil
	case 1:
		return 13068, errors.New("geo field only has 1 element")
	}
	x, xOK := GeoNumber(field(0))
	y, yOK := GeoNumber(field(1))
	if !xOK || !yOK {
		return 13026, errors.New("geo values must be legacy coordinate pairs for 2d indexes")
	}
	if !bounds.Contains(x, y) {
		return 13027, fmt.Errorf("point not in interval of [%g, %g]", bounds.Min, bounds.Max)
	}
	if spherical && (math.Abs(x) > 180 || math.Abs(y) > 90) {
		return 0, nil
	}
	if visit != nil {
		visit(x, y, value)
	}
	return 0, nil
}

func planarCoordinate(value any) float64 {
	number, ok := GeoNumber(value)
	if !ok {
		return math.NaN()
	}
	return number
}

// GeoNumber converts a BSON number to the precision used by geometry
// calculations. Callers decide whether infinity is valid for their input.
func GeoNumber(value any) (float64, bool) {
	switch value := value.(type) {
	case float64:
		return value, true
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	case types.Decimal128:
		number, _ := strconv.ParseFloat(value.String(), 64)
		return number, true
	default:
		return 0, false
	}
}

// GeoExpressionIndex checks whether an indexed array prevents expression bounds.
type GeoExpressionIndex struct {
	prefix    types.Path
	partial   *types.Document
	locations []types.Path
}

// NewGeoExpressionIndex prepares checks for a compound 2dsphere index with a leading ordinary key.
func NewGeoExpressionIndex(index backends.IndexInfo) (GeoExpressionIndex, error) {
	prefix, err := types.NewPathFromString(index.Key[0].Field)
	if err != nil {
		return GeoExpressionIndex{}, err
	}
	res := GeoExpressionIndex{prefix: prefix, partial: index.PartialFilterExpression}
	if index.Sphere2DIndexVersion != 1 {
		res.locations, err = GeoIndexLocations(index)
	}
	return res, err
}

// GeoIndexLocations returns the spherical fields that determine sparse membership.
func GeoIndexLocations(index backends.IndexInfo) ([]types.Path, error) {
	var locations []types.Path
	for _, component := range index.Key {
		if !component.Sphere2D {
			continue
		}
		path, err := types.NewPathFromString(component.Field)
		if err != nil {
			return nil, err
		}
		locations = append(locations, path)
	}
	return locations, nil
}

// Multikey checks for an indexed array on the leading path.
func (index GeoExpressionIndex) Multikey(doc *types.Document) (bool, error) {
	return index.MultikeyContext(context.Background(), doc)
}

// MultikeyContext checks array membership using the operation's comparison rules.
func (index GeoExpressionIndex) MultikeyContext(ctx context.Context, doc *types.Document) (bool, error) {
	if !commonpath.TraversesArray(doc, index.prefix.Slice()) {
		return false, nil
	}
	return index.Contains(ctx, doc)
}

// Contains checks partial and sparse index membership.
func (index GeoExpressionIndex) Contains(ctx context.Context, doc *types.Document) (bool, error) {
	if index.partial != nil {
		if matches, err := FilterDocumentContext(ctx, doc, index.partial); err != nil || !matches {
			return false, err
		}
	}
	if len(index.locations) == 0 {
		return true, nil
	}
	return commonpath.GeoIndexContainsDocument(doc, index.locations)
}
