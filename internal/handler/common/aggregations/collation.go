// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package aggregations

import (
	"context"

	"github.com/FerretDB/FerretDB/internal/types"
)

// Collation transforms private BSON values into locale comparison keys.
type Collation = types.AggregationCollation

// WithCollation binds one operation's comparison rules.
func WithCollation(ctx context.Context, transform Collation) context.Context {
	return types.WithAggregationCollation(ctx, transform)
}

// ReadCollation returns nil for binary comparisons.
func ReadCollation(ctx context.Context) Collation {
	return types.ReadAggregationCollation(ctx)
}
