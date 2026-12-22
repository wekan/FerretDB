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
// Only transform queries where every string value is a comparison operand.
// Regex patterns, expressions and metadata must retain their original bytes.
func (p *FindParams) SetFindCollation(spec *types.Document, transform func(any) any) error {
	unsupported := handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrNotImplemented,
		"Locale collation requires ordinary find comparisons, field projections and an unhinted scan", "collation")
	if p.Hint != nil || p.Min.Len() != 0 || p.Max.Len() != 0 || p.ReturnKey || p.Tailable || !collatableFilter(p.Filter) {
		return unsupported
	}
	for _, opts := range []*types.Document{p.Sort, p.Projection} {
		if opts.Len() == 0 {
			continue
		}
		for _, field := range opts.Keys() {
			if strings.HasSuffix(field, ".$") {
				return unsupported
			}
			switch must.NotFail(opts.Get(field)).(type) {
			case bool, int32, int64, float64:
			default:
				return unsupported
			}
		}
	}
	p.Collation = spec
	p.comparisonKey = transform
	return nil
}

func collatableFilter(v any) bool {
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
			if !collatableFilter(must.NotFail(value.Get(name))) {
				return false
			}
		}
	case *types.Array:
		for i := range value.Len() {
			if !collatableFilter(must.NotFail(value.Get(i))) {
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
