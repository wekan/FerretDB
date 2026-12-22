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
	"math"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

// PlanFindGeoNear resolves a find proximity predicate using collection indexes.
// A nil stage means the filter contains no proximity predicate.
func PlanFindGeoNear(ctx context.Context, coll backends.Collection, params *common.FindParams) (aggregations.Stage, *types.Document, error) {
	near, err := extractFindGeoNear(params.Filter)
	if err != nil || near == nil {
		return nil, params.Filter, err
	}
	if params.NaturalDirection != 0 {
		return nil, nil, geoNearError("geoNear expression not allowed with $natural hint")
	}
	if params.Tailable || params.Min.Len() != 0 || params.Max.Len() != 0 {
		return nil, nil, geoNearError("geo $near cannot be combined with tailable or index bounds")
	}
	indexes, err := coll.ListIndexes(ctx, new(backends.ListIndexesParams))
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		if err := near.parseOrigin(); err != nil {
			return nil, nil, err
		}
		return emptyFindGeoNear{}, near.filter, nil
	}
	if err != nil {
		return nil, nil, err
	}
	near.hint = params.Hint
	if err := near.selectIndex(ctx, indexes.Indexes, nil); err != nil {
		return nil, nil, err
	}
	return near, near.filter, nil
}

// emptyFindGeoNear keeps the empty plan even if the collection is created
// between planning and opening the backend cursor.
type emptyFindGeoNear struct{}

func (emptyFindGeoNear) Process(_ context.Context, _ types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	result := iterator.Values(iterator.ForSlice([]*types.Document(nil)))
	closer.Add(result)
	return result, nil
}

// extractFindGeoNear locates a proximity predicate and removes it from a copy
// of the filter. The remaining predicates can be used during distance execution.
func extractFindGeoNear(filter *types.Document) (*geoNear, error) {
	var near *geoNear
	locate := func(_ *types.Document, field, op string, spec *types.Document) error {
		if near != nil {
			return geoNearError("Too many geoNear expressions")
		}
		var err error
		near, err = parseFindGeoNear(field, op, spec)
		return err
	}
	if err := visitGeoNearPredicates(filter, true, locate); err != nil || near == nil {
		return nil, err
	}

	residual := filter.DeepCopy()
	err := visitGeoNearPredicates(residual, true, func(parent *types.Document, field, op string, spec *types.Document) error {
		spec.Remove(op)
		spec.Remove("$minDistance")
		spec.Remove("$maxDistance")
		if spec.Len() == 0 {
			parent.Remove(field)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	near.filter = residual
	return near, nil
}

func visitGeoNearPredicates(filter *types.Document, topLevel bool, visit func(*types.Document, string, string, *types.Document) error) error {
	for _, field := range filter.Keys() {
		value, _ := filter.Get(field)
		switch field {
		case "$and", "$or", "$nor":
			if clauses, ok := value.(*types.Array); ok {
				// A singleton OR is equivalent to its only clause.
				allowNear := topLevel && (field == "$and" || field == "$or" && clauses.Len() == 1)
				for i := 0; i < clauses.Len(); i++ {
					clause, _ := clauses.Get(i)
					if doc, ok := clause.(*types.Document); ok {
						if err := visitGeoNearPredicates(doc, allowNear, visit); err != nil {
							return err
						}
					}
				}
			}
			continue
		}
		spec, ok := value.(*types.Document)
		if !ok {
			continue
		}
		for _, op := range spec.Keys() {
			switch op {
			case "$near", "$nearSphere", "$geoNear":
				if !topLevel {
					return geoNearError("geo $near must be top-level expr")
				}
				if err := visit(filter, field, op, spec); err != nil {
					return err
				}
			case "$not", "$elemMatch":
				if nested, _ := spec.Get(op); nested != nil {
					if doc, ok := nested.(*types.Document); ok {
						if doc.Has("$near") || doc.Has("$nearSphere") || doc.Has("$geoNear") {
							return geoNearError("geo $near must be top-level expr")
						}
						if err := visitGeoNearPredicates(doc, false, visit); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}

func parseFindGeoNear(field, op string, spec *types.Document) (*geoNear, error) {
	for _, key := range spec.Keys() {
		if key == op {
			break
		}
		if key == "$minDistance" || key == "$maxDistance" {
			return nil, geoNearError("unknown operator: " + key)
		}
	}
	origin, _ := spec.Get(op)
	bounds := spec
	if geometry, ok := origin.(*types.Document); ok && geometry.Has("$geometry") {
		bounds = geometry
		origin, _ = geometry.Get("$geometry")
		point, ok := origin.(*types.Document)
		if !ok {
			return nil, geoNearError("$geometry must be a GeoJSON Point")
		}
		if kind, _ := point.Get("type"); kind != "Point" {
			return nil, geoNearError("$geometry must be a GeoJSON Point")
		}
		for _, option := range geometry.Keys() {
			switch option {
			case "$geometry", "$minDistance", "$maxDistance":
			default:
				return nil, geoNearError("invalid geo $near option: " + option)
			}
		}
	}
	g := &geoNear{disk: defaultFusionDiskPolicy(), key: field, nearValue: origin, spherical: op == "$nearSphere", maximum: math.Inf(1), multiplier: 1}
	if point, ok := origin.(*types.Array); ok && point.Len() == 3 {
		value, _ := point.Get(2)
		maximum, ok := common.GeoNumber(value)
		if !ok || math.IsNaN(maximum) || maximum < 0 {
			return nil, geoNearError("$maxDistance must be a non-negative number")
		}
		g.maximum = maximum
		point = point.DeepCopy()
		point.Remove(2)
		g.nearValue = point
	}
	for _, bound := range []struct {
		key  string
		dest *float64
	}{
		{"$minDistance", &g.minimum},
		{"$maxDistance", &g.maximum},
	} {
		if !bounds.Has(bound.key) {
			continue
		}
		value, _ := bounds.Get(bound.key)
		number, ok := common.GeoNumber(value)
		if !ok || math.IsNaN(number) || number < 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				bound.key+" must be a non-negative number", op)
		}
		*bound.dest = number
	}
	return g, nil
}

// FindComparisonFilter separates geometry syntax from locale-aware field predicates.
func FindComparisonFilter(filter *types.Document) (*types.Document, error) {
	near, err := extractFindGeoNear(filter)
	if err != nil || near == nil {
		return filter, err
	}
	return near.filter, nil
}
