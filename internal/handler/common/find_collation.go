// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"reflect"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SetFindCollation prepares a cursor-local collator after command validation.
func (p *FindParams) SetFindCollation(spec, filter *types.Document, transform func(any) any) error {
	unsupported := handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
		"Locale collation requires supported find comparisons and projections", "collation")
	if !collatableFilter(filter) || (p.Let != nil && !CollatableOperand(p.Let)) {
		return unsupported
	}
	// A tail resumes by record ID. A field sort could move new records
	// before the checkpoint. Forward $natural has already been normalized.
	if p.Tailable && p.Sort.Len() != 0 {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "tailable cursors require forward natural order")
	}
	for _, field := range p.Sort.Keys() {
		if strings.HasSuffix(field, ".$") {
			return unsupported
		}
		switch value := must.NotFail(p.Sort.Get(field)).(type) {
		case *types.Document:
			if meta, err := parseSortMetadata(value); err != nil || meta != metaTextScore {
				return unsupported
			}
		case bool, int32, int64, float64:
		default:
			return unsupported
		}
	}
	fields, err := flattenProjection(nil, "", p.Projection)
	if err != nil {
		return err
	}
	for _, field := range fields {
		if expr, ok := field.value.(*types.Document); ok && expr.Len() == 1 {
			switch expr.Command() {
			case projectionMeta:
				switch must.NotFail(expr.Get(projectionMeta)) {
				case metaIndexKey, metaSortKey, metaRecordID:
					continue
				}
			case projectionSlice:
				continue
			case projectionElemMatch:
				if !collatableField(must.NotFail(expr.Get(projectionElemMatch))) {
					return unsupported
				}
				continue
			}
		}
		if !CollatableOperand(field.value) {
			return unsupported
		}
	}
	p.Collation = spec
	p.comparisonKey = transform
	return nil
}

// CollatableOperand reports whether expression comparisons honor the operation locale.
func CollatableOperand(value any) bool {
	switch v := value.(type) {
	case *types.Document:
		for _, k := range v.Keys() {
			if strings.HasPrefix(k, "$") {
				switch k {
				case "$literal", "$const":
					continue
				case "$meta":
					switch must.NotFail(v.Get(k)) {
					case "searchScore", "textScore", "vectorSearchScore", "score", "scoreDetails":
						continue
					default:
						return false
					}
				}
				// Built-in expressions evaluate original BSON. Operators that
				// compare values obtain comparison keys from the operation context.
				if _, ok := operators.Operators[k]; !ok {
					return false
				}
			}
			if !CollatableOperand(must.NotFail(v.Get(k))) {
				return false
			}
		}
	case *types.Array:
		for i := range v.Len() {
			if !CollatableOperand(must.NotFail(v.Get(i))) {
				return false
			}
		}
	}
	return true
}

// collatableFilter allows expressions only at query roots and in logical branches.
func collatableFilter(filter *types.Document) bool {
	if filter.Len() == 0 {
		return true
	}
	for _, k := range filter.Keys() {
		v := must.NotFail(filter.Get(k))
		switch k {
		case "$jsonSchema":
			// Schema equality is binary even when sibling predicates use a locale.
			// The schema matcher validates its own keywords and literal values.
			continue
		case "$text", "$where", "$comment", "$sampleRate":
			// These operators do not use locale comparison keys.
			continue
		case "$expr":
			if !CollatableOperand(v) {
				return false
			}
		case "$and", "$or", "$nor":
			branches, ok := v.(*types.Array)
			if !ok {
				return false
			}
			for i := range branches.Len() {
				branch, ok := must.NotFail(branches.Get(i)).(*types.Document)
				if !ok || !collatableFilter(branch) {
					return false
				}
			}
		default:
			if strings.HasPrefix(k, "$") || !collatableField(v) {
				return false
			}
		}
	}
	return true
}

func collatableField(v any) bool {
	switch value := v.(type) {
	case *types.Document:
		if value.Len() == 0 {
			return true
		}
		for _, name := range value.Keys() {
			if strings.HasPrefix(name, "$") {
				switch name {
				case "$type", "$mod", "$bitsAllClear", "$bitsAllSet", "$bitsAnyClear", "$bitsAnySet",
					"$geoWithin", "$within", "$geoIntersects":
					// Type names, masks and geometry operators are literal syntax.
					continue
				case "$and", "$or", "$nor", "$not", "$eq", "$ne", "$in", "$nin", "$gt", "$gte", "$lt", "$lte", "$exists", "$size", "$all", "$elemMatch", "$regex", "$options":
				default:
					return false
				}
			}
			if !collatableField(must.NotFail(value.Get(name))) {
				return false
			}
		}
	case *types.Array:
		for i := range value.Len() {
			if !collatableField(must.NotFail(value.Get(i))) {
				return false
			}
		}

	}
	return true
}

// WithFindCollation scopes the comparison key to filtering and sorting.
func (p *FindParams) WithFindCollation(ctx context.Context) context.Context {
	if p.comparisonKey == nil {
		return ctx
	}
	return aggregations.WithCollation(ctx, p.comparisonKey)
}

// WithReadCollation checks every filter before enabling locale comparisons.
func WithReadCollation(ctx context.Context, transform func(any) any, filters ...*types.Document) (context.Context, error) {
	for _, filter := range filters {
		if !collatableFilter(filter) {
			return ctx, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented, "Unsupported filter for locale comparison", "collation")
		}
	}
	return aggregations.WithCollation(ctx, transform), nil
}

// HasReadCollation disables binary storage shortcuts for locale comparisons.
func HasReadCollation(ctx context.Context) bool { return aggregations.ReadCollation(ctx) != nil }

// comparisonOperands leaves source strings intact for regex matching and
// expression evaluation. Only BSON comparisons need locale keys.
func comparisonOperands(ctx context.Context, left, right any) (any, any) {
	locale := aggregations.ReadCollation(ctx)
	return locale.Key(left), locale.Key(right)
}

func compareFilterOrder(ctx context.Context, left, right any, order types.SortType) types.CompareResult {
	left, right = comparisonOperands(ctx, left, right)
	// For a composite bound compare complete values in the same BSON
	// bracket. Both the array itself and its direct children can match.
	switch right.(type) {
	case *types.Array, *types.Document:
		best := types.Less
		if order == types.Ascending {
			best = types.Greater
		}
		consider := func(candidate any) {
			if reflect.TypeOf(candidate) != reflect.TypeOf(right) {
				return
			}
			cmp := types.CompareForAggregation(candidate, right)
			if order == types.Ascending {
				best = min(best, cmp)
			} else {
				best = max(best, cmp)
			}
		}
		consider(left)
		if array, ok := left.(*types.Array); ok {
			for i := range array.Len() {
				consider(must.NotFail(array.Get(i)))
			}
		}
		return best
	}
	return types.CompareOrderForOperator(left, right, order)
}

// SelectCollatedIndex ranks eligible B-tree indexes by the usable equality
// prefix, sort coverage, range and width. Incomplete indexes need a proof
// of membership before they can safely replace a collection scan.
func (p *FindParams) SelectCollatedIndex(qp *backends.QueryParams, indexes []backends.IndexInfo, compatible func(*types.Document) bool) {
	var best *backends.IndexInfo
	var bestRank projectionRank
	for i := range indexes {
		idx := &indexes[i]
		if idx.Hidden || idx.Collation == nil || len(idx.Key) == 0 || !compatible(idx.Collation) {
			continue
		}
		if idx.Sparse {
			fields := make([]string, len(idx.Key))
			for j, k := range idx.Key {
				fields[j] = k.Field
			}
			if !backends.SparseFilterImpliesMembership(p.Filter, fields) {
				continue
			}
		}
		if idx.PartialFilterExpression != nil {
			proof := filterImplication{transform: p.comparisonKey}
			if !proof.implies(p.Filter, idx.PartialFilterExpression) || proof.err != nil {
				continue
			}
		}
		var rank projectionRank
		eligible := true
		var predicates []func(string) bool
		type pathScope struct {
			field string
			scope elementScope
		}
		roots := map[string]pathScope{}
		for j, key := range idx.Key {
			if key.Hashed || key.Text || key.Sphere2D || key.Plane2D {
				eligible = false
				break
			}
			if j != rank.equal {
				continue
			}
			// Sibling paths may match different array elements. A common
			// $elemMatch at their immediate parent guarantees correlation.
			root, _, _ := strings.Cut(key.Field, ".")
			value, scope := keyCondition(p.Filter, key.Field)
			if prior, ok := roots[root]; ok && (scope.clause == nil || prior.scope != scope || !sharesBoundPath(key.Field, prior.field, scope.path)) {
				continue
			}
			roots[root] = pathScope{key.Field, scope}
			check, equal := p.localeIndexCondition(value)
			if check == nil {
				continue
			}
			predicates = append(predicates, check)
			rank.bound++
			if equal {
				rank.equal++
			}
		}
		if !eligible {
			continue
		}
		for n := 0; n <= rank.equal; n++ {
			if _, ok := indexSortDirection(idx.Key[n:], p.Sort); ok {
				rank.ordered = true
				break
			}
		}
		if rank.bound == 0 && !rank.ordered {
			continue
		}
		if best != nil && !rank.betterPrefix(bestRank, idx, best) {
			continue
		}
		best, bestRank = idx, rank
		qp.IndexHint = idx.Name
		qp.DecodeFields = nil
		qp.OrderByIndex = p.Sort.Len() == 0
		qp.IndexKeyFilter = nil
		if len(predicates) != 0 {
			qp.IndexKeyFilter = func(values []any) bool {
				for j, test := range predicates {
					if j >= len(values) {
						return true
					}
					// Leave other BSON types, including nested arrays, for the matcher.
					if key, ok := values[j].(string); ok && !test(key) {
						return false
					}
				}
				return true
			}
		}
	}
}

// A multikey range may match its lower and upper conditions on separate
// elements. Use just one necessary comparison and recheck the full filter.
func (p *FindParams) localeIndexCondition(v any) (func(string) bool, bool) {
	if text, ok := v.(string); ok {
		key := p.comparisonKey(text).(string)
		return func(actual string) bool { return actual == key }, true
	}
	expr, ok := v.(*types.Document)
	if !ok || expr.Len() == 0 || !strings.HasPrefix(expr.Command(), "$") {
		return nil, false
	}
	for _, op := range []string{"$eq", "$in", "$lt", "$lte", "$gt", "$gte"} {
		operand := indexCondition(expr, op)
		if op == "$in" {
			list, ok := operand.(*types.Array)
			if !ok || list.Len() == 0 {
				continue
			}
			keys := map[string]bool{}
			for i := range list.Len() {
				text, ok := must.NotFail(list.Get(i)).(string)
				if !ok {
					return nil, false
				}
				keys[p.comparisonKey(text).(string)] = true
			}
			return func(actual string) bool { return keys[actual] }, len(keys) == 1
		}
		text, ok := operand.(string)
		if !ok {
			continue
		}
		key := p.comparisonKey(text).(string)
		return func(actual string) bool {
			switch op {
			case "$eq":
				return actual == key
			case "$lt":
				return actual < key
			case "$lte":
				return actual <= key
			case "$gt":
				return actual > key
			default:
				return actual >= key
			}
		}, op == "$eq"
	}
	return nil, false
}
