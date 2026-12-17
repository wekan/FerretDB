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
	"encoding/binary"
	"math"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/golang/geo/s2"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/types"
)

// planarHash interleaves the most significant bits of x and y. The
// inclusive upper endpoint belongs to the last cell, not the first.
func planarHash(x, y float64, opt backends.Plane2DOptions) uint64 {
	cell := func(v float64) uint64 {
		return uint64(min(math.MaxUint32, (v-opt.Min)*(1<<32)/(opt.Max-opt.Min)))
	}
	a, b := cell(x), cell(y)
	var hash uint64
	for i := int32(0); i < opt.Bits; i++ {
		hash |= ((a >> (31 - i)) & 1) << (63 - 2*i)
		hash |= ((b >> (31 - i)) & 1) << (62 - 2*i)
	}
	return hash
}

// spatialProjection uses the handler's point extractor and spillable index
// ordering because SQL backends do not expose a native spatial cursor.
func spatialProjection(p *FindParams, indexes []backends.IndexInfo) (*IndexProjection, error) {
	if p.Min.Len() != 0 || p.Max.Len() != 0 {
		return nil, nil
	}
	for _, idx := range indexes {
		if idx.Hidden || len(idx.Key) == 0 || idx.Collation != nil {
			continue
		}
		position := -1
		spherical := false
		eligible, leading := false, false
		regions := make([]geoWithinRegion, len(idx.Key))
		intersections := make([]s2.CellUnion, len(idx.Key))
		for i, k := range idx.Key {
			if !k.Sphere2D && !k.Plane2D {
				if i == 0 {
					leading = indexCondition(p.Filter, k.Field) != nil
				}
				continue
			}
			position = i
			spherical = k.Sphere2D
			expr, _ := indexCondition(p.Filter, k.Field).(*types.Document)
			for _, op := range []string{"$geoWithin", "$within"} {
				if arg := indexCondition(expr, op); arg != nil {
					region, err := parseGeoWithin(op, arg)
					if err != nil {
						return nil, err
					}
					regions[i] = region
				}
			}
			if arg := indexCondition(expr, "$geoIntersects"); spherical && arg != nil {
				shape, err := parseGeoIntersects(arg)
				if err != nil {
					return nil, err
				}
				// Index bounds use the query covering, which can include cells
				// outside the geometry. The document filter checks exact matches.
				intersections[i], err = coverSphereRegions(shape.indexRegions(), s2.RegionCoverer{MaxLevel: 23, MaxCells: 20})
				if err != nil {
					return nil, err
				}
			}
			if regions[i].test != nil && regions[i].spherical == spherical || len(intersections[i]) > 0 {
				eligible = true
				if i == 0 {
					leading = true
				}
			}
		}
		if position < 0 {
			continue
		}
		switch hint := p.Hint.(type) {
		case nil:
			if !eligible || !leading {
				continue
			}
			if idx.PartialFilterExpression != nil {
				eligible, err := FilterImplies(p.Filter, idx.PartialFilterExpression)
				if err != nil {
					return nil, err
				}
				if !eligible {
					continue
				}
			}
		case string:
			if hint != idx.Name {
				continue
			}
		case *types.Document:
			pattern := types.MakeDocument(len(idx.Key))
			for _, k := range idx.Key {
				if k.Sphere2D {
					pattern.Set(k.Field, "2dsphere")
					continue
				}
				if k.Plane2D {
					pattern.Set(k.Field, "2d")
					continue
				}
				dir := int32(1)
				if k.Descending {
					dir = -1
				}
				pattern.Set(k.Field, dir)
			}
			if types.CompareForAggregation(pattern, hint) != types.Equal {
				continue
			}
		default:
			continue
		}
		paths := make([]types.Path, len(idx.Key))
		for i, k := range idx.Key {
			path, err := types.NewPathFromString(k.Field)
			if err != nil {
				return nil, err
			}
			paths[i] = path
		}
		predicates := make([]func([]any) bool, len(paths))
		if spherical && eligible && leading {
			for i, k := range idx.Key {
				if !k.Sphere2D {
					predicates[i] = indexPredicate([]backends.IndexKeyPair{k}, p.Filter)
				}
			}
		}
		opt := idx.Plane2DOptions.WithDefaults()
		bounds := indexbounds.NewComputed(idx.Key, func(doc *types.Document) ([]any, error) {
			if idx.PartialFilterExpression != nil {
				matches, err := FilterDocument(doc, idx.PartialFilterExpression)
				if err != nil || !matches {
					return nil, err
				}
			}
			if spherical {
				return sphereCompoundKey(doc, idx, paths, regions, intersections, predicates)
			}
			region := regions[position]
			values, err := commonpath.FindValues(doc, paths[position], &commonpath.FindValuesOpts{FindArrayDocuments: true, FindArrayIndex: true})
			if err != nil {
				return nil, err
			}
			key := make([]any, len(paths))
			var best uint64
			found := false
			for _, value := range values {
				_, err := visitPlanarPoints(value, opt, func(x, y float64, _ any) {
					if region.test != nil && !region.test(x, y) {
						return
					}
					hash := planarHash(x, y, opt)
					if !found || hash < best {
						best, found = hash, true
					}
				}, false, true)
				if err != nil {
					return nil, err
				}
			}
			if !found {
				return nil, nil
			}
			key[position] = types.Binary{Subtype: 128, B: binary.BigEndian.AppendUint64(nil, best)}
			for i, path := range paths {
				if i == position {
					continue
				}
				v, err := doc.GetByPath(path)
				if err != nil {
					v = types.Null
				}
				key[i] = v
			}
			return key, nil
		})
		return &IndexProjection{bounds: bounds, spatial: true}, nil
	}
	return nil, nil
}

func (shape *geoIntersectionShape) indexRegions() s2.RegionUnion {
	var regions s2.RegionUnion
	for _, point := range shape.points {
		regions = append(regions, point)
	}
	for _, line := range shape.lines {
		regions = append(regions, line)
	}
	for _, polygon := range shape.polygons {
		regions = append(regions, polygon)
	}
	return regions
}

// sphereCovering uses configured S2 index levels and cell budgets.
// A multipart geometry shares a single budget across all of its members.
func sphereCovering(doc *types.Document, version int32, levels backends.SphereLevels) (s2.CellUnion, error) {
	var shape geoIntersectionShape
	if !shape.addGeoJSON(doc, false) {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotExtractGeoKeys, "invalid spherical geometry")
	}
	regions := shape.indexRegions()
	coverer := s2.RegionCoverer{MaxCells: 20}
	coverer.MinLevel, coverer.MaxLevel = levels.Resolve(version)
	if version == 1 || version == 2 {
		coverer.MaxCells = 50
	}
	return coverSphereRegions(regions, coverer)
}

func coverSphereRegions(regions s2.RegionUnion, coverer s2.RegionCoverer) (s2.CellUnion, error) {
	if len(regions) == 1 {
		return indexCovering(regions[0], coverer)
	}
	return indexCovering(regions, coverer)
}

// sphereGeometryKey selects the first key in BSON order. Version 3 uses
// signed cell IDs, whose order differs from S2's unsigned cell order.
func sphereGeometryKey(values []any, idx backends.IndexInfo, region geoWithinRegion, intersection s2.CellUnion) (any, error) {
	version := idx.Sphere2DIndexVersion
	var best any
	preferred := false
	visit := func(cell s2.CellID) {
		match := len(intersection) > 0 && intersection.IntersectsCellID(cell)
		if preferred && !match {
			return
		}
		var key any = int64(cell)
		if version == 1 || version == 2 {
			key = strings.Replace(cell.String(), "/", "f", 1)
		}
		if best == nil || match && !preferred || types.CompareForAggregation(key, best) < 0 {
			best, preferred = key, match
		}
	}
	for _, value := range values {
		switch v := value.(type) {
		case types.NullType:
			continue
		case *types.Array:
			if v.Len() == 0 {
				continue
			}
		case *types.Document:
			if kind, _ := v.Get("type"); kind == "Point" {
				value, _ = v.Get("coordinates")
			} else if _, ok := kind.(string); ok {
				cells, err := sphereCovering(v, version, idx.SphereLevels)
				if err != nil {
					return nil, err
				}
				for _, cell := range cells {
					visit(cell)
				}
				continue
			}
		}
		x, y, ok := geoPosition(value, true)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotExtractGeoKeys, "invalid spherical point")
		}
		if region.test != nil && !region.test(x, y) {
			continue
		}
		cell := s2.CellIDFromLatLng(s2.LatLngFromDegrees(y, x))
		if version == 1 || version == 2 {
			_, hi := idx.SphereLevels.Resolve(version)
			cell = cell.Parent(hi)
		}
		visit(cell)
	}
	return best, nil
}

// Versions 2 and 3 are sparse across the set of locations. Version 1
// indexes missing locations as null even with an explicit sparse option.
// Each absent location contributes null if another location supplies a cell.
func sphereCompoundKey(doc *types.Document, idx backends.IndexInfo, paths []types.Path, regions []geoWithinRegion, intersections []s2.CellUnion, predicates []func([]any) bool) ([]any, error) {
	key := make([]any, len(paths))
	present := false
	for i, path := range paths {
		values, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{FindArrayDocuments: true, FindArrayIndex: true})
		if err != nil {
			return nil, err
		}
		k := idx.Key[i]
		if k.Sphere2D {
			cell, err := sphereGeometryKey(values, idx, regions[i], intersections[i])
			if err != nil {
				return nil, err
			}
			if cell == nil {
				if regions[i].test != nil {
					return nil, nil
				}
				key[i] = types.Null
			} else {
				present = true
				key[i] = cell
			}
			continue
		}
		key[i] = sphereCompanionKey(values, k.Descending, predicates[i])
	}
	if !present && idx.Sphere2DIndexVersion != 1 {
		return nil, nil
	}
	return key, nil
}

// Select a scalar component independently of the spherical cell. A full
// hinted scan visits the first element in index order before filtering.
func sphereCompanionKey(values []any, descending bool, predicate func([]any) bool) any {
	var best any
	preferred := false
	visit := func(v any) {
		match := predicate != nil && predicate([]any{v})
		if best != nil {
			if preferred && !match {
				return
			}
			if preferred == match {
				cmp := types.CompareForAggregation(v, best)
				if descending && cmp <= 0 || !descending && cmp >= 0 {
					return
				}
			}
		}
		best, preferred = v, match
	}
	for _, v := range values {
		arr, ok := v.(*types.Array)
		if !ok {
			visit(v)
			continue
		}
		if arr.Len() == 0 {
			visit(types.UndefinedType{})
		}
		for i := 0; i < arr.Len(); i++ {
			element, _ := arr.Get(i)
			visit(element)
		}
	}
	if best == nil {
		return types.Null
	}
	return best
}
