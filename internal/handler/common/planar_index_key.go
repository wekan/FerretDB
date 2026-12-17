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
		kind := "2d"
		for i, k := range idx.Key {
			if k.Sphere2D || k.Plane2D {
				if position >= 0 {
					position = -1
					break
				}
				position = i
				if k.Sphere2D {
					kind = "2dsphere"
				}
			}
		}
		if position < 0 {
			continue
		}
		field := idx.Key[position].Field
		expr, _ := indexCondition(p.Filter, field).(*types.Document)
		var region geoWithinRegion
		for _, op := range []string{"$geoWithin", "$within"} {
			if arg := indexCondition(expr, op); arg != nil {
				var err error
				region, err = parseGeoWithin(op, arg)
				if err != nil {
					return nil, err
				}
			}
		}
		switch hint := p.Hint.(type) {
		case nil:
			if kind == "2d" {
				if region.test == nil || region.spherical {
					continue
				}
			} else if !region.spherical && indexCondition(expr, "$geoIntersects") == nil {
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
			for i, k := range idx.Key {
				if i == position {
					pattern.Set(field, kind)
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
		opt := idx.Plane2DOptions.WithDefaults()
		bounds := indexbounds.NewComputed(idx.Key, func(doc *types.Document) ([]any, error) {
			if idx.PartialFilterExpression != nil {
				matches, err := FilterDocument(doc, idx.PartialFilterExpression)
				if err != nil || !matches {
					return nil, err
				}
			}
			values, err := commonpath.FindValues(doc, paths[position], &commonpath.FindValuesOpts{FindArrayDocuments: true, FindArrayIndex: true})
			if err != nil {
				return nil, err
			}
			key := make([]any, len(paths))
			if kind == "2dsphere" {
				key[position], err = spherePointKey(values, idx.Sphere2DIndexVersion, region)
				if err != nil || key[position] == nil {
					return nil, err
				}
			} else {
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
			}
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

// spherePointKey encodes legacy coordinate pairs and GeoJSON Points.
// Versions 1 and 2 use level-14 face paths, version 3 uses signed leaf IDs.
func spherePointKey(values []any, version int32, region geoWithinRegion) (any, error) {
	var best any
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
			}
		}
		x, y, ok := geoPosition(value, true)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrNotImplemented, "2dsphere key projection requires point geometries")
		}
		if region.test != nil && !region.test(x, y) {
			continue
		}
		cell := s2.CellIDFromLatLng(s2.LatLngFromDegrees(y, x))
		var key any = int64(cell)
		if version == 1 || version == 2 {
			key = strings.Replace(cell.Parent(14).String(), "/", "f", 1)
		}
		if best == nil || types.CompareForAggregation(key, best) < 0 {
			best = key
		}
	}
	return best, nil
}
