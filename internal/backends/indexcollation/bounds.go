// Copyright 2026 FerretDB contributors.
// SPDX-License-Identifier: Apache-2.0

package indexcollation

import (
	"fmt"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/types"
)

// Bounds prepares an independent collator for each hinted index scan.
func Bounds(index backends.IndexInfo, min, max *types.Document, ordered bool) (*indexbounds.Bounds, error) {
	if index.Collation.Len() == 0 {
		return indexbounds.New(index.Key, min, max, ordered)
	}
	c, err := New(index.Collation)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", backends.ErrIndexHintUnsupported, index.Name, err)
	}
	return indexbounds.NewWithTransform(index.Key, min, max, ordered, c.Transform())
}
