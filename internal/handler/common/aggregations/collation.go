// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package aggregations

import (
	"context"

	"github.com/FerretDB/FerretDB/internal/types"
)

type collationKey struct{}

// Collation transforms private BSON values into locale comparison keys.
type Collation func(any) any

// WithCollation binds one operation's comparison rules.
func WithCollation(ctx context.Context, transform Collation) context.Context {
	return context.WithValue(ctx, collationKey{}, transform)
}

// ReadCollation returns nil for binary comparisons.
func ReadCollation(ctx context.Context) Collation {
	c, _ := ctx.Value(collationKey{}).(Collation)
	return c
}

// Key preserves the source value for result documents and accumulators.
func (c Collation) Key(v any) any {
	if c == nil {
		return v
	}
	switch v.(type) {
	case *types.Document, *types.Array:
		v = types.CopyValue(v)
	}
	return c(v)
}
