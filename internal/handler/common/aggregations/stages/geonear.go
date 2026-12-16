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
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// MongoDB uses the Earth's equatorial radius for geospatial query distances.
const geoEarthRadiusMeters = 6_378_100

type geoExpressionIndex struct {
	prefix    types.Path
	partial   *types.Document
	locations []types.Path
}

type geoNear struct {
	expressionIndexes               []geoExpressionIndex
	hint                            any
	hintedScanKeys                  []types.Path
	hintedScanVersion1              bool
	fusionDistance                  bool
	key                             string
	location, distance, includeLocs types.Path
	nearValue                       any
	near                            geoPoint
	geoJSON, spherical, planar      bool
	planeOptions                    backends.Plane2DOptions
	minimum, maximum, multiplier    float64
	filter                          *types.Document
}

type geoPoint struct {
	x, y float64
}

func geoNearError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "$geoNear (stage)")
}

// ValidateGeoNearPosition checks that a $geoNear stage is first in its pipeline.
func ValidateGeoNearPosition(stage *types.Document, first bool) error {
	if !first && stage.Len() == 1 && stage.Has("$geoNear") {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(40603),
			"$geoNear must be the first stage in the pipeline", "$geoNear (stage)")
	}
	return nil
}

func geoNearSpec(stage *types.Document) (*types.Document, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$geoNear")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(10065),
			"$geoNear specification must be an object", "$geoNear (stage)")
	}
	return spec, nil
}

func newGeoNear(stage *types.Document) (aggregations.Stage, error) {
	spec, err := geoNearSpec(stage)
	if err != nil {
		return nil, err
	}
	for _, name := range spec.Keys() {
		switch name {
		case "key", "near", "distanceField", "includeLocs", "spherical", "minDistance", "maxDistance", "distanceMultiplier", "query":
		default:
			return nil, geoNearError(fmt.Sprintf("Unknown $geoNear option %q", name))
		}
	}
	g := &geoNear{maximum: math.Inf(1), multiplier: 1}
	for _, field := range []struct {
		name string
		path *types.Path
		code handlererrors.ErrorCode
	}{
		{"distanceField", &g.distance, 16606}, {"includeLocs", &g.includeLocs, 16607},
	} {
		if !spec.Has(field.name) {
			continue
		}
		name, err := common.GetRequiredParam[string](spec, field.name)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(field.code,
				"$geoNear "+field.name+" must be a string", "$geoNear (stage)")
		}
		if code, message := aggregations.FieldPathError(name); code != 0 {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(code, message, "$geoNear (stage)")
		}
		path, err := types.NewPathFromString(name)
		if err != nil {
			return nil, geoNearError(err.Error())
		}
		*field.path = path
	}
	if spec.Has("key") {
		g.key, err = common.GetRequiredParam[string](spec, "key")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				"$geoNear key must be a string", "$geoNear (stage)")
		}
		if _, err = geoNearPath(g.key); err != nil {
			return nil, err
		}
	}
	spherical, _ := spec.Get("spherical")
	g.spherical = operators.IsTruthy(spherical)
	if spec.Has("query") {
		g.filter, err = common.GetRequiredParam[*types.Document](spec, "query")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				"$geoNear query must be an object", "$geoNear (stage)")
		}
	}
	for _, option := range []struct {
		name string
		dest *float64
	}{
		{"minDistance", &g.minimum}, {"maxDistance", &g.maximum}, {"distanceMultiplier", &g.multiplier},
	} {
		if !spec.Has(option.name) {
			continue
		}
		value, _ := spec.Get(option.name)
		number, ok := common.GeoNumber(value)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
				fmt.Sprintf("$geoNear %s must be a number", option.name), "$geoNear (stage)")
		}
		if math.IsNaN(number) || number < 0 {
			return nil, geoNearError(fmt.Sprintf("%s must be a non-negative number", option.name))
		}
		*option.dest = number
	}
	value, err := spec.Get("near")
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(5860400),
			"$geoNear requires a near option", "$geoNear (stage)")
	}
	switch value.(type) {
	case *types.Array, *types.Document:
	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(5860401),
			"$geoNear near must be an array or an object", "$geoNear (stage)")
	}
	g.nearValue = value
	return g, nil
}

func geoNearPath(name string) (types.Path, error) {
	path, err := types.NewPathFromString(name)
	if err != nil || name == "" || strings.HasPrefix(name, "$") {
		return path, geoNearError("Invalid $geoNear field path")
	}
	return path, nil
}

func parseGeoPoint(value any, stored bool) (point geoPoint, geoJSON bool, err error) {
	coordinateValue := value
	if doc, ok := value.(*types.Document); ok {
		raw, _ := doc.Get("type")
		if kind, ok := raw.(string); ok {
			if kind != "Point" {
				return point, false, geoNearError("GeoJSON location must be a Point")
			}
			if !stored {
				strictWinding, valid := common.GeoJSONCRS(doc)
				if !valid || strictWinding {
					return point, false, geoNearError("Unsupported coordinate reference system for GeoJSON Point")
				}
			}
			coordinateValue, _ = doc.Get("coordinates")
			geoJSON = true
		}
	}
	var coordinates *types.Array
	switch value := coordinateValue.(type) {
	case *types.Array:
		coordinates = value
	case *types.Document:
		coordinates = types.MakeArray(value.Len())
		coordinates.Append(value.Values()...)
	}

	if coordinates == nil || coordinates.Len() < 2 || (!geoJSON && !stored && coordinates.Len() != 2) {
		return point, false, geoNearError("Location must contain a coordinate pair")
	}
	// Only the first two ordinates participate in distance calculations.
	for i := 0; i < 2; i++ {
		value, _ := coordinates.Get(i)
		number, ok := common.GeoNumber(value)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return point, false, geoNearError("Location coordinates must be finite numbers")
		}
		switch i {
		case 0:
			point.x = number
		case 1:
			point.y = number
		}
	}
	return point, geoJSON, nil
}

func (p geoPoint) isLongitudeLatitude() bool {
	return math.Abs(p.x) <= 180 && math.Abs(p.y) <= 90
}

// SetGeoNearHint applies an aggregate command hint to its top-level $geoNear.
func SetGeoNearHint(stage aggregations.Stage, hint any) {
	if geo, ok := stage.(*geoNear); ok {
		geo.hint = hint
	}
}

// ValidateGeoNearPlan checks options and index metadata in the main pipeline
// and collection-backed union branches without evaluating the pipeline.
// Lookup subpipelines are planned with per-document bindings when they run.
func ValidateGeoNearPlan(ctx context.Context, pipeline []any, collection string, hint any, vars *types.Document,
	list func(context.Context, string) (*backends.ListIndexesResult, error),
	open func(context.Context, string) (types.DocumentsIterator, error),
) error {
	for _, raw := range pipeline {
		stage := raw.(*types.Document)
		switch stage.Command() {
		case "$geoNear":
			parsed, err := newGeoNear(stage)
			if err != nil {
				return err
			}
			indexes, err := list(ctx, collection)
			if err != nil {
				return err
			}
			SetGeoNearHint(parsed, hint)
			near := parsed.(*geoNear)
			if err := near.selectIndex(indexes.Indexes, vars); err != nil {
				return err
			}
			if err := near.validateExpressionPlan(ctx, collection, open); err != nil {
				return err
			}
		case "$match":
			filter, _ := must.NotFail(stage.Get("$match")).(*types.Document)
			if _, err := common.LoadTextIndexWithLister(ctx, filter, func(ctx context.Context) (*backends.ListIndexesResult, error) {
				return list(ctx, collection)
			}); err != nil {
				return err
			}
		case "$unionWith":
			spec, ok := must.NotFail(stage.Get("$unionWith")).(*types.Document)
			if !ok {
				continue
			}
			value, _ := spec.Get("pipeline")
			branch, _ := value.(*types.Array)
			if branch == nil {
				continue
			}
			target, _ := spec.Get("coll")
			coll, _ := target.(string)
			children := must.NotFail(iterator.ConsumeValues(branch.Iterator()))
			if err := ValidateGeoNearPlan(ctx, children, coll, nil, vars, list, open); err != nil {
				return err
			}
		}
	}
	return nil
}

// BindGeoNearIndexes resolves the indexed field in the current collection, including facet and union sub-pipelines.
func BindGeoNearIndexes(ctx context.Context, pipeline []aggregations.Stage, collection string, vars *types.Document,
	list func(context.Context, string) (*backends.ListIndexesResult, error),
) error {
	for _, stage := range pipeline {
		switch s := stage.(type) {
		case *geoNear:
			indexes, err := list(ctx, collection)
			if err != nil {
				return err
			}
			if err = s.selectIndex(indexes.Indexes, vars); err != nil {
				return err
			}
		case *scoreFusion:
			for _, branch := range s.branches {
				if err := BindGeoNearIndexes(ctx, branch.pipeline, collection, vars, list); err != nil {
					return err
				}
			}
		case *rankFusion:
			for _, branch := range s.branches {
				if err := BindGeoNearIndexes(ctx, branch.pipeline, collection, vars, list); err != nil {
					return err
				}
			}
		case *Lookup:
			s.inherited = vars
			s.setIndexReader(list)
		case *facet:
			for _, field := range s.fields {
				if err := BindGeoNearIndexes(ctx, field.stages, collection, vars, list); err != nil {
					return err
				}
			}
		case *UnionWith:
			s.vars = vars
			if s.inline != nil {
				s.inline.setIndexReader(list)
				continue
			}
			s.bindIndexes = func(ctx context.Context) error {
				if len(s.pipeline) != 0 {
					if first, ok := s.pipeline[0].(*match); ok {
						if err := first.bindIndex(ctx, s.Coll(), list); err != nil {
							return err
						}
					}
				}
				return BindGeoNearIndexes(ctx, s.pipeline, s.Coll(), vars, list)
			}
		}
	}
	return nil
}

// setIndexReader leaves metadata reads to the executing foreign branch.
func (p *foreignPipeline) setIndexReader(list func(context.Context, string) (*backends.ListIndexesResult, error)) {
	p.listIndexes = list
	for _, child := range p.nested {
		if source := child.source(); source != nil {
			source.setIndexReader(list)
		}
		if child.facet != nil {
			for _, field := range child.facet.fields {
				field.scoped.setIndexReader(list)
			}
		}
	}
}

func (g *geoNear) parseOrigin() error {
	var err error
	g.near, g.geoJSON, err = parseGeoPoint(g.nearValue, false)
	if err != nil {
		return err
	}
	if (g.geoJSON || g.spherical) && !g.near.isLongitudeLatitude() {
		return geoNearError("Longitude and latitude must be within [-180, 180] and [-90, 90]")
	}
	return nil
}

func (g *geoNear) selectIndex(indexes []backends.IndexInfo, vars *types.Document) error {
	if g.key == "" {
		// MongoDB resolves the geospatial field before considering the query
		// filter or applying the hint.
		if err := g.selectGeoIndex(indexes); err != nil {
			return err
		}
		g.key = g.location.String()
	}
	if err := g.parseOrigin(); err != nil {
		return err
	}
	if g.filter.Len() != 0 {
		filter, err := BindQueryExpressions(g.filter, vars)
		if err != nil {
			return err
		}
		g.filter, err = bindQueryExpressions(filter, operators.FoldPipelineExpression)
		if err != nil {
			return pipelineOptimizationError(err)
		}
	}
	hasTextIndex := slices.ContainsFunc(indexes, func(index backends.IndexInfo) bool {
		return slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Text })
	})
	if err := common.ValidateGeoNearFilter(g.filter, hasTextIndex); err != nil {
		return err
	}
	if g.hint == nil {
		if err := g.selectGeoIndex(indexes); err != nil {
			return err
		}
		return g.validateGeoIndex()
	}
	var hinted []backends.IndexInfo
	for _, index := range indexes {
		if index.Hidden {
			continue
		}
		switch hint := g.hint.(type) {
		case string:
			if index.Name == hint {
				hinted = append(hinted, index)
			}
		case *types.Document:
			key := must.NotFail(index.Document().Get("key"))
			if types.CompareForAggregation(key, hint) == types.Equal {
				hinted = append(hinted, index)
			}
		}
	}
	if len(hinted) == 0 {
		return geoNearError("hint provided does not correspond to an existing index")
	}
	if err := g.selectGeoIndex(hinted); err != nil {
		return err
	}
	return g.validateGeoIndex()
}

func (g *geoNear) selectGeoIndex(indexes []backends.IndexInfo) error {
	g.expressionIndexes = nil
	g.planar = false
	g.hintedScanKeys = nil
	g.hintedScanVersion1 = false
	var planar, sphere []string
	for _, index := range indexes {
		var collated bool
		if index.Collation != nil {
			locale, _ := index.Collation.Get("locale")
			collated = locale != "simple"
		}
		if g.key != "" && index.Hidden {
			continue
		}
		if g.key != "" && index.PartialFilterExpression != nil {
			implies, err := common.FilterImplies(g.filter, index.PartialFilterExpression)
			if err != nil {
				return err
			}
			if !implies {
				continue
			}
			if collated && common.FilterUsesStringComparison(index.PartialFilterExpression) {
				continue
			}
		}
		for position, key := range index.Key {
			if g.key != "" && key.Field != g.key {
				continue
			}
			if key.Plane2D && (g.key == "" || !g.geoJSON) && (g.key == "" || len(planar) == 0) {
				planar = append(planar, key.Field)
				g.planeOptions = index.Plane2DOptions.WithDefaults()
			}
			if key.Sphere2D && (g.key == "" || len(sphere) == 0 || (g.hint == nil && len(g.expressionIndexes) != 0)) {
				if position > 0 && g.key != "" && !common.FilterSupportsGeoIndexPrefix(g.filter, index.Key[0].Field, collated, index.Key[0].Sphere2D, false) {
					if g.hint == nil {
						continue
					}
					g.hintedScanVersion1 = index.Sphere2DIndexVersion == 1
					locations, err := geoIndexLocations(index)
					if err != nil {
						return err
					}
					g.hintedScanKeys = locations
				}
				// Keep every alternative until at least one plan works without
				// expression bounds. The catalog lacks per-path multikey flags.
				if g.key != "" && len(g.hintedScanKeys) == 0 && position > 0 && !common.FilterSupportsGeoIndexPrefix(g.filter, index.Key[0].Field, collated, index.Key[0].Sphere2D, true) {
					prefix, err := types.NewPathFromString(index.Key[0].Field)
					if err != nil {
						return err
					}
					candidate := geoExpressionIndex{prefix: prefix, partial: index.PartialFilterExpression}
					if index.Sphere2DIndexVersion != 1 {
						locations, err := geoIndexLocations(index)
						if err != nil {
							return err
						}
						candidate.locations = locations
					}
					g.expressionIndexes = append(g.expressionIndexes, candidate)
				} else {
					g.expressionIndexes = nil
				}
				if g.key != "" && len(sphere) != 0 {
					break
				}
				sphere = append(sphere, key.Field)
				if g.key == "" {
					break
				}
			}
		}
	}
	keys := sphere
	if len(planar) != 0 {
		keys = planar
		g.planar = true
	}
	switch len(keys) {
	case 0:
		code := handlererrors.ErrIndexNotFound
		if g.key != "" {
			code = handlererrors.ErrNoQueryExecutionPlans
		}
		return handlererrors.NewCommandErrorMsgWithArgument(
			code, "$geoNear requires an eligible geospatial index", "$geoNear (stage)",
		)
	case 1:
		path, err := geoNearPath(keys[0])
		if err != nil {
			return err
		}
		g.location = path
	default:
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrIndexNotFound,
			"More than one geospatial index matches $geoNear; specify its field using key", "$geoNear (stage)")
	}
	return nil
}

// validateGeoIndex checks the origin against the index chosen after hinting.
func (g *geoNear) validateGeoIndex() error {
	if !g.planar && !g.geoJSON && !g.spherical {
		return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNoQueryExecutionPlans,
			"$geoNear requires spherical: true to use a 2dsphere index with legacy coordinates", "$geoNear (stage)")
	}
	return nil
}

type geoNearResult struct {
	doc                *types.Document
	location           any
	distance           float64
	withinPlanarBounds bool
}

// A hint permits a regular scan. Only unhinted plans relying exclusively
// on expression bounds need current index membership to establish eligibility.
func (g *geoNear) validateExpressionPlan(ctx context.Context, collection string,
	open func(context.Context, string) (types.DocumentsIterator, error),
) error {
	if g.planar || g.hint != nil || len(g.expressionIndexes) == 0 {
		return nil
	}
	iter, err := open(ctx, collection)
	if err != nil {
		return err
	}
	defer iter.Close()
	candidates := slices.Clone(g.expressionIndexes)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return nil
		}
		if err != nil {
			return err
		}
		candidates, err = checkGeoExpressionIndexes(candidates, doc, false)
		if err != nil {
			return err
		}
	}
}

func checkGeoExpressionIndexes(candidates []geoExpressionIndex, doc *types.Document, hinted bool) ([]geoExpressionIndex, error) {
	for i := len(candidates) - 1; i >= 0; i-- {
		multikey, err := candidates[i].multikey(doc)
		if err != nil {
			return nil, err
		}
		if multikey {
			candidates = slices.Delete(candidates, i, i+1)
		}
	}
	if len(candidates) == 0 && !hinted {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNoQueryExecutionPlans,
			"$geoNear cannot use $expr bounds on a multikey prefix", "$geoNear (stage)")
	}
	return candidates, nil
}

func (g *geoNear) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	if g.location.Len() == 0 {
		return nil, geoNearError("$geoNear index metadata is unavailable")
	}
	if g.planar && !g.planeOptions.Contains(g.near.x, g.near.y) {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(16433),
			"The query point is outside the 2d index bounds", "$geoNear (stage)")
	}
	candidates := slices.Clone(g.expressionIndexes)
	// A hint can fall back to an ordinary scan without distance metadata.
	// A matching member may precede the row that makes the prefix multikey.
	hintedExpression := !g.planar && g.hint != nil && len(candidates) != 0
	var matchedMember bool
	var results []geoNearResult
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return nil, err
		}
		// Check membership before applying the query. A nonmatching row can
		// still make the leading index path multikey.
		if !g.planar && len(candidates) != 0 {
			candidates, err = checkGeoExpressionIndexes(candidates, doc, hintedExpression)
			if err != nil {
				return nil, err
			}
		}
		if g.filter != nil {
			matches, err := common.FilterDocument(doc, g.filter)
			if err != nil {
				return nil, err
			}
			if !matches {
				continue
			}
		}
		if hintedExpression && !matchedMember {
			matchedMember, err = g.expressionIndexes[0].contains(doc)
			if err != nil {
				return nil, err
			}
			if !matchedMember {
				continue
			}
		}
		if len(g.hintedScanKeys) != 0 {
			if g.hintedScanVersion1 {
				return nil, geoNearMissingDistanceError()
			}
			if err := g.checkHintedScanDocument(doc); err != nil {
				return nil, err
			}
			continue
		}
		values, err := commonpath.FindValues(doc, g.location, &commonpath.FindValuesOpts{
			FindArrayDocuments: true, FindArrayIndex: true,
		})
		if err != nil {
			return nil, err
		}
		best := geoNearResult{doc: doc, distance: math.Inf(1)}
		for _, value := range values {
			if err := g.nearest(value, &best); err != nil {
				return nil, err
			}
		}
		withinBounds := best.distance >= g.minimum && best.distance <= g.maximum
		if g.planar && !g.spherical {
			withinBounds = best.withinPlanarBounds
		}
		if best.location != nil && withinBounds {
			results = append(results, best)
		}
	}
	if hintedExpression && len(candidates) == 0 && matchedMember {
		return nil, geoNearMissingDistanceError()
	}
	slices.SortStableFunc(results, func(a, b geoNearResult) int {
		if a.distance < b.distance {
			return -1
		}
		if a.distance > b.distance {
			return 1
		}
		return 0
	})
	out := make([]*types.Document, 0, len(results))
	for _, result := range results {
		doc := result.doc.DeepCopy()
		if g.fusionDistance {
			doc.SetScore(-result.distance, nil)
		}
		if g.distance.Len() != 0 {
			setDocumentPathReplacingParents(doc, g.distance, result.distance*g.multiplier)
		}
		if g.includeLocs.Len() != 0 {
			setDocumentPathReplacingParents(doc, g.includeLocs, result.location)
		}
		out = append(out, doc)
	}
	res := iterator.Values(iterator.ForSlice(out))
	closer.Add(res)
	return res, nil
}

func geoIndexLocations(index backends.IndexInfo) ([]types.Path, error) {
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

func (index geoExpressionIndex) multikey(doc *types.Document) (bool, error) {
	parent := doc
	for _, field := range index.prefix.Slice() {
		value, _ := parent.Get(field)
		switch v := value.(type) {
		case *types.Document:
			parent = v
			continue
		case *types.Array:
			// This path expands into index keys if the document is indexed.
		default:
			return false, nil
		}
		return index.contains(doc)
	}
	return false, nil
}

func (index geoExpressionIndex) contains(doc *types.Document) (bool, error) {
	if index.partial != nil {
		if matches, err := common.FilterDocument(doc, index.partial); err != nil || !matches {
			return false, err
		}
	}
	if len(index.locations) == 0 {
		return true, nil
	}
	return geoIndexContainsDocument(doc, index.locations)
}

// checkHintedScanDocument checks whether a sparse compound 2dsphere index
// would return the filtered document from a scan without distance metadata.
func (g *geoNear) checkHintedScanDocument(doc *types.Document) error {
	member, err := geoIndexContainsDocument(doc, g.hintedScanKeys)
	if err != nil {
		return err
	}
	if member {
		return geoNearMissingDistanceError()
	}
	return nil
}

func geoIndexContainsDocument(doc *types.Document, paths []types.Path) (bool, error) {
	for _, path := range paths {
		values, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
			FindArrayDocuments: true, FindArrayIndex: true,
		})
		if err != nil {
			return false, err
		}
		for _, value := range values {
			switch value := value.(type) {
			case types.NullType:
				continue
			case *types.Array:
				if value.Len() == 0 {
					continue
				}
			}
			return true, nil
		}
	}
	return false, nil
}

func geoNearMissingDistanceError() error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrorCode(9911902),
		"Query returned a document that is unexpectedly missing the geoNear distance", "$geoNear (stage)")
}

// Compare axis-aligned coordinates against the translated radius. Subtracting
// a distant origin can round the distance past a boundary that includes the point.
func (g *geoNear) planarDistanceWithinBounds(x, y, distance float64) bool {
	if g.minimum > g.maximum {
		return false
	}
	var coordinate, origin float64
	switch {
	case x == g.near.x:
		coordinate, origin = y, g.near.y
	case y == g.near.y:
		coordinate, origin = x, g.near.x
	default:
		return distance >= g.minimum && distance <= g.maximum
	}
	return common.CompareAxisAlignedDistance(origin, coordinate, g.maximum) <= 0 &&
		common.CompareAxisAlignedDistance(origin, coordinate, g.minimum) >= 0
}

func (g *geoNear) nearest(value any, best *geoNearResult) error {
	if g.planar {
		_, err := common.VisitPlanarPoints(value, g.planeOptions, func(x, y float64, location any) {
			var distance float64
			if g.spherical {
				distance = sphereAngle(g.near, geoPoint{x, y})
			} else {
				distance = math.Hypot(x-g.near.x, y-g.near.y)
			}
			if distance < best.distance {
				best.distance, best.location = distance, location
				if !g.spherical {
					best.withinPlanarBounds = g.planarDistanceWithinBounds(x, y, distance)
				}
			}
		}, g.spherical)
		if err != nil {
			return geoNearError(err.Error())
		}
		return nil
	}

	if _, null := value.(types.NullType); null {
		return nil
	}
	if array, ok := value.(*types.Array); ok {
		first, err := array.Get(0)
		if err != nil {
			return nil
		}
		switch first.(type) {
		case *types.Document, *types.Array:
			for i := 0; i < array.Len(); i++ {
				item, _ := array.Get(i)
				if err := g.nearest(item, best); err != nil {
					return err
				}
			}
			return nil
		}
	}

	if doc, ok := value.(*types.Document); ok {
		kind, _ := doc.Get("type")
		if _, isGeoJSON := kind.(string); isGeoJSON && kind != "Point" {
			angle, err := geoGeometryDistance(g.near, doc)
			if err != nil {
				return err
			}
			if g.geoJSON {
				angle *= geoEarthRadiusMeters
			}
			if angle < best.distance {
				best.distance, best.location = angle, value
			}
			return nil
		}
	}

	point, _, err := parseGeoPoint(value, true)
	if err != nil {
		return err
	}
	if !point.isLongitudeLatitude() {
		return geoNearError("Longitude and latitude must be within [-180, 180] and [-90, 90]")
	}
	distance := sphereAngle(g.near, point)
	if g.geoJSON {
		distance *= geoEarthRadiusMeters
	}
	if distance < best.distance {
		best.distance, best.location = distance, value
	}
	return nil
}

func sphereAngle(a, b geoPoint) float64 {
	const radians = math.Pi / 180
	latA, latB := a.y*radians, b.y*radians
	dLat := (b.y - a.y) * radians / 2
	dLon := math.Remainder(b.x-a.x, 360) * radians / 2
	sinLat, sinLon := math.Sin(dLat), math.Sin(dLon)
	h := sinLat*sinLat + math.Cos(latA)*math.Cos(latB)*sinLon*sinLon
	h = max(0, min(1, h))
	return 2 * math.Atan2(math.Sqrt(h), math.Sqrt(1-h))
}

var _ aggregations.Stage = (*geoNear)(nil)

type foreignCollectionReader func(context.Context, string, *VectorSearch, *backends.QueryParams) (*backends.QueryResult, error)

// BindForeignDocuments prefetches lookup sources and binds readers for unions.
func BindForeignDocuments(ctx context.Context, pipeline []aggregations.Stage, stats []aggregations.StageExecutionStats, canPushdown func(string) bool, open foreignCollectionReader) error {
	for i, stage := range pipeline {
		var stat *aggregations.StageExecutionStats
		if stats != nil {
			stat = &stats[i]
		}
		switch s := stage.(type) {
		case *Lookup:
			if err := s.bindLookupDocuments(ctx, open, canPushdown, stat); err != nil {
				return err
			}
		case *facet:
			for _, field := range s.fields {
				if err := BindForeignDocuments(ctx, field.stages, field.executionStats(stat), canPushdown, open); err != nil {
					return err
				}
			}
		case *UnionWith:
			if s.inline != nil {
				s.inline.bindUnionReader(open, canPushdown)
				continue
			}
			search := FirstVectorSearch(s.pipeline)
			s.openSource = func(ctx context.Context) (types.DocumentsIterator, error) {
				result, err := open(ctx, s.Coll(), search, nil)
				if err != nil {
					return nil, err
				}
				return result.Iter, nil
			}
			s.bindBranch = func(ctx context.Context, branchStats []aggregations.StageExecutionStats) error {
				return BindForeignDocuments(ctx, s.pipeline, branchStats, canPushdown, open)
			}
		}
	}
	return nil
}

func (l *Lookup) bindLookupDocuments(ctx context.Context, open foreignCollectionReader, canPushdown func(string) bool, stat *aggregations.StageExecutionStats) error {
	if stat != nil {
		stat.LookupSource = new(aggregations.LookupSourceStats)
	}
	l.canPushdown = func(field string) bool {
		return lookupFieldCanPushDown(field) && canPushdown(field)
	}
	if l.documents == nil && (l.canPushdown(l.foreignField) || l.matchValue != nil && l.canPushdown(l.matchField)) {
		var all []*types.Document
		loaded := false
		type candidateKey struct {
			field string
			value any
		}
		cached := make(map[candidateKey][]*types.Document)
		l.readCandidates = func(ctx context.Context, filter *types.Document, stats *aggregations.LookupSourceStats) ([]*types.Document, error) {
			if loaded {
				return all, nil
			}
			var key candidateKey
			cacheable := false
			if l.pipeline != nil && filter.Len() == 1 {
				key.field = filter.Command()
				key.value, _ = filter.Get(key.field)
				cacheable = isLookupScalarKey(key.value)
			}
			if cacheable {
				if docs, found := cached[key]; found {
					return docs, nil
				}
			}
			docs, err := readLookupDocuments(ctx, open, l.from, filter, stats)
			if err != nil {
				return nil, err
			}
			if filter == nil {
				all, loaded = docs, true
				clear(cached)
			} else if cacheable && len(cached) < maxLookupKeys {
				cached[key] = docs
			}
			return docs, nil
		}
	} else if l.documents == nil {
		var sourceStats *aggregations.LookupSourceStats
		if stat != nil {
			sourceStats = stat.LookupSource
		}
		docs, err := readLookupDocuments(ctx, open, l.from, nil, sourceStats)
		if err != nil {
			return err
		}
		l.fromDocs = docs
	}
	nested, _ := l.executionStats(stat)
	return l.bindForeignChildren(ctx, open, canPushdown, nested)
}

func readLookupDocuments(ctx context.Context, open foreignCollectionReader, name string, filter *types.Document, stats *aggregations.LookupSourceStats) ([]*types.Document, error) {
	params := &backends.QueryParams{Filter: filter}
	if stats != nil {
		params.MeasureCollectionScan = filter == nil
		if filter != nil {
			params.PlanStats = new(backends.QueryPlanStats)
		}
	}
	result, err := open(ctx, name, nil, params)
	if err != nil {
		return nil, err
	}
	docs, err := iterator.ConsumeValues(result.Iter)
	if err != nil {
		return nil, err
	}
	if stats != nil {
		stats.DocsExamined += int64(len(docs))
		if result.CollectionScanned {
			stats.CollectionScans++
		}
		if params.PlanStats != nil {
			stats.Filtered = true
			if params.PlanStats.IndexesUsed != nil && stats.IndexesUsed == nil {
				stats.IndexesUsed = make([]string, 0)
			}
			for _, name := range params.PlanStats.IndexesUsed {
				if !slices.Contains(stats.IndexesUsed, name) {
					stats.IndexesUsed = append(stats.IndexesUsed, name)
				}
			}
		}
	}
	return docs, nil
}

func (p *foreignPipeline) bindUnionReader(open foreignCollectionReader, canPushdown func(string) bool) {
	if p.documents == nil {
		p.unionReader = open
	}
	// Repeated correlated invocations share the prefetched nested lookups.
	bound := false
	p.bindUnionChildren = func(ctx context.Context, stats []aggregations.StageExecutionStats) error {
		if bound {
			return nil
		}
		if err := p.bindForeignChildren(ctx, open, canPushdown, stats); err != nil {
			return err
		}
		bound = true
		return nil
	}
}

func (p *foreignPipeline) bindForeignChildren(ctx context.Context, open foreignCollectionReader, canPushdown func(string) bool, stats []aggregations.StageExecutionStats) error {
	for i, child := range p.nested {
		var childStat *aggregations.StageExecutionStats
		if stats != nil {
			childStat = &stats[i]
		}
		switch {
		case child.lookup != nil:
			if err := child.lookup.bindLookupDocuments(ctx, open, canPushdown, childStat); err != nil {
				return err
			}
		case child.union != nil:
			child.union.bindUnionReader(open, canPushdown)
		case child.facet != nil:
			for _, field := range child.facet.fields {
				branch := field.executionStats(childStat)
				if err := field.scoped.bindForeignChildren(ctx, open, canPushdown, branch); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
