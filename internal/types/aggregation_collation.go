// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package types

import "context"

type collationKey struct{}

// AggregationCollation transforms private BSON values into locale comparison keys.
type AggregationCollation func(any) any

// WithAggregationCollation binds one operation's comparison rules.
func WithAggregationCollation(ctx context.Context, transform AggregationCollation) context.Context {
	var scope *AggregationCollation
	if transform != nil {
		scope = &transform
	}
	return context.WithValue(ctx, collationKey{}, scope)
}

// ReadAggregationCollation returns nil for binary comparisons.
func ReadAggregationCollation(ctx context.Context) AggregationCollation {
	if c := aggregationScope(ctx); c != nil {
		return *c
	}
	return nil
}

// Operation identity prevents reuse across distinct closures with the same code.
func aggregationScope(ctx context.Context) *AggregationCollation {
	c, _ := ctx.Value(collationKey{}).(*AggregationCollation)
	return c
}

// Key preserves the source value for result documents and accumulators.
func (c AggregationCollation) Key(v any) any {
	if c == nil {
		return v
	}
	switch v.(type) {
	case *Document, *Array:
		v = CopyValue(v)
	}
	return c(v)
}
