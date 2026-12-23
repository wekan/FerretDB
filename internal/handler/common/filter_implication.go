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
	"maps"
	"math"
	"reflect"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// FilterImplies reports whether query is known to satisfy partial on every
// matching document. Unsupported relationships are treated as unproven unless
// comparing them is a query-planning error.
func FilterImplies(query, partial *types.Document) (bool, error) {
	return FilterImpliesContext(context.Background(), query, partial)
}

// FilterImpliesContext compares string bounds in the operation locale.
func FilterImpliesContext(ctx context.Context, query, partial *types.Document) (bool, error) {
	check := filterImplication{transform: aggregations.ReadCollation(ctx)}
	implies := check.implies(query, partial)
	return implies && check.err == nil, check.err
}

type filterImplication struct {
	transform aggregations.Collation
	err       error
}

func (check *filterImplication) implies(query, partial *types.Document) bool {
	if check.err != nil {
		return false
	}
	if partial.Len() == 0 {
		return true
	}
	if query.Len() == 0 {
		return false
	}
	if sameFilterValue(query, partial) {
		return true
	}

	// A disjunction can imply another disjunction even if different query
	// branches imply different branches of the partial filter.
	if raw, err := query.Get("$or"); err == nil {
		if allFilterBranches(raw, func(branch *types.Document) bool { return check.implies(branch, partial) }) {
			return true
		}
	}
	for _, key := range partial.Keys() {
		if !check.queryImpliesClause(query, key, must.NotFail(partial.Get(key))) {
			return false
		}
	}
	return true
}

func (check *filterImplication) queryImpliesClause(query *types.Document, key string, constraint any) bool {
	if predicate, err := query.Get(key); err == nil && sameFilterValue(predicate, constraint) {
		return true
	}
	switch key {
	case "$and":
		return allFilterBranches(constraint, func(branch *types.Document) bool { return check.implies(query, branch) })
	case "$or":
		return anyFilterBranch(constraint, func(branch *types.Document) bool { return check.implies(query, branch) })
	}
	if strings.HasPrefix(key, "$") {
		return false
	}

	if predicate, err := query.Get(key); err == nil && check.fieldFilterImplies(key, predicate, constraint) {
		return true
	}
	if raw, err := query.Get("$and"); err == nil {
		if anyFilterBranch(raw, func(branch *types.Document) bool { return check.queryImpliesClause(branch, key, constraint) }) {
			return true
		}
	}
	if raw, err := query.Get("$or"); err == nil {
		return allFilterBranches(raw, func(branch *types.Document) bool { return check.queryImpliesClause(branch, key, constraint) })
	}
	return false
}

func allFilterBranches(value any, test func(*types.Document) bool) bool {
	branches, ok := value.(*types.Array)
	if !ok || branches.Len() == 0 {
		return false
	}
	for i := 0; i < branches.Len(); i++ {
		branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
		if !ok || !test(branch) {
			return false
		}
	}
	return true
}

func anyFilterBranch(value any, test func(*types.Document) bool) bool {
	branches, ok := value.(*types.Array)
	if !ok {
		return false
	}
	for i := 0; i < branches.Len(); i++ {
		if branch, ok := must.NotFail(branches.Get(i)).(*types.Document); ok && test(branch) {
			return true
		}
	}
	return false
}

// FilterSupportsGeoIndexPrefix reports whether the filter supplies an indexable
// predicate on a leading field before a non-leading geospatial key.
func FilterSupportsGeoIndexPrefix(filter *types.Document, field string, collated, spherical, multikey bool) bool {
	if filter.Len() == 0 {
		return false
	}
	nested := func(branch *types.Document) bool {
		return FilterSupportsGeoIndexPrefix(branch, field, collated, spherical, multikey)
	}
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		switch key {
		case "$and":
			if anyFilterBranch(value, nested) {
				return true
			}
		case "$or":
			if allFilterBranches(value, nested) {
				return true
			}
		case "$expr":
			if expr, ok := value.(*types.Document); !multikey && !spherical && ok && geoIndexPrefixExpression(expr, field, collated) {
				return true
			}
		case field:
			doc, ok := value.(*types.Document)
			if spherical {
				if ok && filterSupportsSphericalIndexPrefix(doc) {
					return true
				}
				continue
			}
			if !ok || !isFieldQueryExpression(doc) {
				if !collated || geoIndexPrefixCollationCompatible("$eq", value) {
					return true
				}
				continue
			}
			for _, op := range doc.Keys() {
				switch op {
				case "$eq", "$gt", "$gte", "$lt", "$lte", "$in", "$all":
					if !collated || geoIndexPrefixCollationCompatible(op, must.NotFail(doc.Get(op))) {
						return true
					}
				case "$regex", "$type", "$mod":
					return true
				case "$elemMatch":
					if operand, _ := doc.Get(op); geoIndexPrefixElemMatch(operand, collated) {
						return true
					}
				case "$exists":
					if exists, _ := doc.Get(op); types.IsTruthy(exists) {
						return true
					}
				}
			}
		default:
			child, ok := strings.CutPrefix(field, key+".")
			if !ok {
				continue
			}
			parent, ok := value.(*types.Document)
			if !ok {
				continue
			}
			operand, _ := parent.Get("$elemMatch")
			if match, ok := operand.(*types.Document); ok && FilterSupportsGeoIndexPrefix(match, child, collated, spherical, multikey) {
				return true
			}
		}
	}
	return false
}

func filterSupportsSphericalIndexPrefix(predicate *types.Document) bool {
	for _, op := range predicate.Keys() {
		value := must.NotFail(predicate.Get(op))
		switch op {
		case "$geoWithin", "$within":
			region, err := parseGeoWithin(op, value)
			if err == nil && region.spherical {
				return true
			}
		case "$geoIntersects":
			if _, err := parseGeoIntersects(value); err == nil {
				return true
			}
		}
	}
	return false
}

// geoIndexPrefixElemMatch distinguishes value predicates on the indexed field
// from object predicates on paths below that field.
func geoIndexPrefixElemMatch(operand any, collated bool) bool {
	doc, ok := operand.(*types.Document)
	if !ok || doc.Len() == 0 {
		return false
	}
	for _, op := range doc.Keys() {
		switch op {
		case "$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$in":
			if collated && !geoIndexPrefixCollationCompatible(op, must.NotFail(doc.Get(op))) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// geoIndexPrefixCollationCompatible checks the BSON values compared by the
// predicate when the index and query collations differ.
func geoIndexPrefixCollationCompatible(op string, value any) bool {
	switch op {
	case "$in", "$all":
		values, ok := value.(*types.Array)
		if !ok {
			return false
		}
		for i := 0; i < values.Len(); i++ {
			compatible := geoIndexPrefixCollationCompatible("$eq", must.NotFail(values.Get(i)))
			if op == "$all" && compatible {
				return true
			}
			if op == "$in" && !compatible {
				return false
			}
		}
		return op == "$in"
	default:
		switch value.(type) {
		case string, *types.Document, *types.Array:
			return false
		default:
			return true
		}
	}
}

func geoIndexPrefixExpression(expr *types.Document, field string, collated bool) bool {
	if expr.Len() != 1 {
		return false
	}
	op := expr.Keys()[0]
	switch op {
	case "$eq", "$gt", "$gte", "$lt", "$lte":
	default:
		return false
	}
	value := must.NotFail(expr.Get(op))
	args, ok := value.(*types.Array)
	if !ok || args.Len() != 2 {
		return false
	}
	left := must.NotFail(args.Get(0))
	right := must.NotFail(args.Get(1))
	if right == "$"+field {
		left, right = right, left
	}
	if left != "$"+field {
		return false
	}
	switch right := right.(type) {
	case *types.Array, *types.Document:
		return false
	case string:
		return !collated && !strings.HasPrefix(right, "$")
	default:
		return true
	}
}

// FilterUsesStringComparison conservatively reports whether a match filter's
// operands may depend on collation. Type aliases and geometry syntax do not
// compare strings. Literal embedded documents remain string-sensitive.
func FilterUsesStringComparison(filter *types.Document) bool {
	for _, field := range filter.Keys() {
		value := must.NotFail(filter.Get(field))
		switch field {
		case "$and", "$or", "$nor":
			if anyFilterBranch(value, FilterUsesStringComparison) {
				return true
			}
		default:
			if strings.HasPrefix(field, "$") {
				if containsFilterString(value) {
					return true
				}
				continue
			}
			if !eachFieldTerm(value, func(op string, operand any) bool {
				switch op {
				case "$type", "$geoWithin", "$within", "$geoIntersects":
					return true
				default:
					return !containsFilterString(operand)
				}
			}) {
				return true
			}
		}
	}
	return false
}

func containsFilterString(value any) bool {
	switch value := value.(type) {
	case string:
		return true
	case *types.Document:
		for _, field := range value.Values() {
			if containsFilterString(field) {
				return true
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if containsFilterString(must.NotFail(value.Get(i))) {
				return true
			}
		}
	}
	return false
}

// fieldFilterImplies requires one query term to prove each index term.
// Independently satisfied array predicates cannot be combined into an interval.
func (check *filterImplication) fieldFilterImplies(key string, query, partial any) bool {
	return eachFieldTerm(partial, func(op string, value any) bool {
		return !eachFieldTerm(query, func(queryOp string, queryValue any) bool {
			if check.err != nil {
				return false
			}
			if op == "$exists" && types.IsTruthy(value) {
				return !requiresPresentField(key, queryOp, queryValue)
			}
			if queryOp == "$geoWithin" && op == "$geoWithin" && !sameFilterValue(queryValue, value) {
				var implies bool
				implies, check.err = geoWithinFilterImplies(queryValue, value)
				return !implies
			}
			return !check.fieldTermImplies(queryOp, queryValue, op, value)
		})
	})
}

func eachFieldTerm(value any, test func(string, any) bool) bool {
	if doc, ok := value.(*types.Document); ok && isFieldQueryExpression(doc) {
		for _, key := range doc.Keys() {
			if !test(key, must.NotFail(doc.Get(key))) {
				return false
			}
		}
		return true
	}
	if _, regex := value.(types.Regex); regex {
		return test("$regex", value)
	}
	return test("$eq", value)
}

func geoWithinFilterImplies(query, partial any) (bool, error) {
	inner, err := parseGeoWithin("$geoWithin", query)
	if err != nil || len(inner.implicationPolygons) == 0 {
		return false, nil
	}
	outer, err := parseGeoWithin("$geoWithin", partial)
	if err != nil || len(outer.implicationPolygons) == 0 {
		return false, nil
	}
	if inner.strictWinding || outer.strictWinding {
		return false, handlererrors.NewCommandErrorMsg(7323500, "Checking if geometry contains big polygon is not supported")
	}
	for _, component := range inner.implicationPolygons {
		contained := false
		for _, region := range outer.implicationPolygons {
			if region.Contains(component) {
				contained = true
				break
			}
		}
		if !contained {
			return false, nil
		}
	}
	return true, nil
}

// requiresPresentField proves membership in a positive $exists index.
// Negating null is only sufficient on a direct path. An empty intermediate
// array can match a dotted $ne without providing an index member.
func requiresPresentField(key, op string, value any) bool {
	_, null := value.(types.NullType)
	switch op {
	case "$exists":
		return types.IsTruthy(value)
	case "$eq", "$gt", "$gte", "$lt", "$lte":
		return !null
	case "$type", "$regex", "$size", "$mod", "$elemMatch", "$geoWithin", "$within", "$geoIntersects":
		return true
	case "$ne":
		return null && !strings.Contains(key, ".")
	case "$in", "$nin":
		items, ok := value.(*types.Array)
		if !ok {
			return false
		}
		for i := range items.Len() {
			if _, isNull := must.NotFail(items.Get(i)).(types.NullType); isNull {
				return op == "$nin" && !strings.Contains(key, ".")
			}
		}
		return op == "$in"
	case "$not":
		inner, ok := value.(*types.Document)
		if !ok || inner.Len() != 1 {
			return false
		}
		switch inner.Command() {
		case "$eq":
			return requiresPresentField(key, "$ne", must.NotFail(inner.Get("$eq")))
		case "$in":
			return requiresPresentField(key, "$nin", must.NotFail(inner.Get("$in")))
		}
	}
	return false
}

func (check *filterImplication) fieldTermImplies(queryOp string, query any, op string, value any) bool {
	if queryOp == op && op != "$regex" && sameFilterValue(query, value) {
		return true
	}
	if queryOp == "$type" && op == "$type" {
		queryTypes, partialTypes := filterTypeSet(query), filterTypeSet(value)
		return len(queryTypes) != 0 && maps.Equal(queryTypes, partialTypes)
	}
	if queryOp == "$in" {
		items, ok := query.(*types.Array)
		if !ok || items.Len() == 0 {
			return false
		}
		for i := 0; i < items.Len(); i++ {
			item := must.NotFail(items.Get(i))
			if _, regex := item.(types.Regex); regex || !check.fieldTermImplies("$eq", item, op, value) {
				return false
			}
		}
		return true
	}
	if op == "$in" && queryOp == "$eq" {
		items, ok := value.(*types.Array)
		if !ok {
			return false
		}
		for i := 0; i < items.Len(); i++ {
			item := must.NotFail(items.Get(i))
			if _, regex := item.(types.Regex); !regex && check.fieldTermImplies("$eq", query, "$eq", item) {
				return true
			}
		}
		return false
	}
	if isFilterNaN(query) && isFilterNaN(value) {
		// Inclusive comparisons to NaN match the same values as equality.
		return isInclusiveNaNComparison(queryOp) && isInclusiveNaNComparison(op)
	}

	switch queryOp {
	case "$eq", "$gt", "$gte", "$lt", "$lte":
	default:
		return false
	}
	switch op {
	case "$eq", "$gt", "$gte", "$lt", "$lte":
	default:
		return false
	}
	// Key copies composite literals before transforming nested strings.
	// Field names and operator syntax must keep their original bytes.
	if check.transform != nil && reflect.TypeOf(query) == reflect.TypeOf(value) {
		switch value.(type) {
		case string, *types.Document, *types.Array:
			query, value = check.transform.Key(query), check.transform.Key(value)
		}
	}
	comparison, ok := compareFilterBounds(query, value)
	if !ok {
		return false
	}
	switch op {
	case "$eq":
		return queryOp == "$eq" && comparison == types.Equal
	case "$gt", "$gte":
		if queryOp != "$eq" && queryOp != "$gt" && queryOp != "$gte" {
			return false
		}
		return comparison == types.Greater || comparison == types.Equal && (op == "$gte" || queryOp == "$gt")
	case "$lt", "$lte":
		if queryOp != "$eq" && queryOp != "$lt" && queryOp != "$lte" {
			return false
		}
		return comparison == types.Less || comparison == types.Equal && (op == "$lte" || queryOp == "$lt")
	}
	return false
}

// filterTypeSet normalizes equivalent $type syntax for partial index matching.
// Unrecognized operands cannot prove equivalence.
func filterTypeSet(value any) map[handlerparams.TypeCode]struct{} {
	codes, err := parseQueryTypeCodes(value)
	if err != nil {
		return nil
	}
	result := make(map[handlerparams.TypeCode]struct{}, len(codes))
	for _, code := range codes {
		result[code] = struct{}{}
	}
	return result
}

func isFilterNaN(value any) bool {
	switch value := value.(type) {
	case float64:
		return math.IsNaN(value)
	case types.Decimal128:
		return value.IsNaN()
	default:
		return false
	}
}

func isInclusiveNaNComparison(op string) bool {
	return op == "$eq" || op == "$gte" || op == "$lte"
}

func compareFilterBounds(a, b any) (types.CompareResult, bool) {
	orderedNumber := func(value any) bool {
		switch number := value.(type) {
		case int32, int64:
			return true
		case float64:
			return !math.IsNaN(number)
		case types.Decimal128:
			return !number.IsNaN()
		}
		return false
	}
	if orderedNumber(a) && orderedNumber(b) {
		return types.CompareForAggregation(a, b), true
	}
	if reflect.TypeOf(a) == reflect.TypeOf(b) {
		switch a.(type) {
		case bool, string, time.Time, types.Timestamp, types.ObjectID, types.Binary, types.JavaScript, *types.Document, *types.Array:
			return types.CompareForAggregation(a, b), true
		}
	}
	return 0, false
}

// sameFilterValue compares the operator and field names at every depth.
func sameFilterValue(a, b any) bool {
	switch a := a.(type) {
	case *types.Document:
		doc, ok := b.(*types.Document)
		if !ok || a.Len() != doc.Len() {
			return false
		}
		keys := doc.Keys()
		for i, key := range a.Keys() {
			if keys[i] != key || !sameFilterValue(must.NotFail(a.Get(key)), must.NotFail(doc.Get(key))) {
				return false
			}
		}
		return true
	case *types.Array:
		array, ok := b.(*types.Array)
		if !ok || a.Len() != array.Len() {
			return false
		}
		for i := 0; i < a.Len(); i++ {
			if !sameFilterValue(must.NotFail(a.Get(i)), must.NotFail(array.Get(i))) {
				return false
			}
		}
		return true
	default:
		return types.Identical(a, b)
	}
}
