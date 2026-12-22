// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package common

import (
	"context"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SetFindCollation prepares a cursor-local collator after command validation.
func (p *FindParams) SetFindCollation(spec *types.Document, transform func(any) any) error {
	unsupported := handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
		"Locale collation requires supported find comparisons and projections and an unhinted scan", "collation")
	if p.Hint != nil || p.Min.Len() != 0 || p.Max.Len() != 0 || p.ReturnKey || !collatableFilter(p.Filter) || (p.Let != nil && !CollatableOperand(p.Let)) {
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
		switch must.NotFail(p.Sort.Get(field)).(type) {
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
				case "$regexMatch", "$regexFind", "$regexFindAll",
					"$map", "$filter", "$reduce", "$let",
					"$setUnion", "$setIntersection", "$setDifference", "$setEquals", "$setIsSubset",
					"$cond", "$ifNull", "$switch", "$and", "$or", "$not", "$allElementsTrue", "$anyElementTrue",
					"$cmp", "$eq", "$ne", "$gt", "$gte", "$lt", "$lte", "$in", "$indexOfArray", "$min", "$max",
					"$sortArray", "$minN", "$maxN", "$firstN", "$lastN", "$top", "$bottom", "$topN", "$bottomN":
				default:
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
	return types.CompareOrderForOperator(left, right, order)
}
