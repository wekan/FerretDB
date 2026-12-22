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
				case "$map", "$filter", "$reduce", "$let",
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
				case "$and", "$or", "$nor", "$not", "$eq", "$ne", "$in", "$nin", "$gt", "$gte", "$lt", "$lte", "$exists", "$size", "$all", "$elemMatch":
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
	case types.Regex:
		return false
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

// ReadFilter keeps field comparison keys separate from expression operands.
type ReadFilter struct {
	filter  *types.Document
	locale  aggregations.Collation
	hasExpr bool
}

type expressionSourceKey struct{}

// NewReadFilter prepares a validated filter once for a scan.
func NewReadFilter(ctx context.Context, filter *types.Document) ReadFilter {
	f := ReadFilter{filter: filter}
	if filter.Len() == 0 || (filter.Len() == 1 && filter.Has("$expr")) {
		return f
	}
	if f.locale = aggregations.ReadCollation(ctx); f.locale != nil {
		f.filter = filter.DeepCopy()
		f.prepare(f.filter)
	}
	return f
}

func (f *ReadFilter) prepare(filter *types.Document) {
	for _, k := range filter.Keys() {
		v := must.NotFail(filter.Get(k))
		switch k {
		case "$expr":
			f.hasExpr = true
		case "$and", "$or", "$nor":
			if branches, ok := v.(*types.Array); ok {
				for i := range branches.Len() {
					if branch, ok := must.NotFail(branches.Get(i)).(*types.Document); ok {
						f.prepare(branch)
					}
				}
			}
		default:
			filter.Set(k, f.locale(v))
		}
	}
}

// Matches evaluates ordinary fields on comparison keys and expressions on original BSON.
func (f ReadFilter) Matches(ctx context.Context, doc *types.Document) (bool, error) {
	if f.hasExpr {
		ctx = context.WithValue(ctx, expressionSourceKey{}, doc)
	}
	return FilterDocumentContext(ctx, f.locale.Key(doc).(*types.Document), f.filter)
}
