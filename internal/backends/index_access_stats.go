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

package backends

import (
	"context"
	"errors"
	"time"
)

// ErrIndexAccessStatsUnavailable indicates that a backend cannot measure index usage.
var ErrIndexAccessStatsUnavailable = errors.New("index usage counters are unavailable")

type untrackedIndexAccessKey struct{}

// WithoutIndexAccessTracking marks internal reads that should preserve query plans
// without incrementing index access counters.
func WithoutIndexAccessTracking(ctx context.Context) context.Context {
	return context.WithValue(ctx, untrackedIndexAccessKey{}, true)
}

// IndexAccessTracking reports whether reads should increment index access counters.
func IndexAccessTracking(ctx context.Context) bool {
	return ctx.Value(untrackedIndexAccessKey{}) == nil
}

// IndexAccessStats associates an index specification with its native access count.
type IndexAccessStats struct {
	Index IndexInfo
	Ops   int64
	Since time.Time
}

// ReadIndexAccessStats retrieves native counters when the collection supports them.
func ReadIndexAccessStats(ctx context.Context, c Collection) ([]IndexAccessStats, error) {
	backend, ok := c.(interface {
		IndexAccessStats(context.Context) ([]IndexAccessStats, error)
	})
	if !ok {
		return nil, ErrIndexAccessStatsUnavailable
	}
	return backend.IndexAccessStats(ctx)
}

// IndexAccessStats delegates index statistics to the wrapped backend.
func (cc *collectionContract) IndexAccessStats(ctx context.Context) ([]IndexAccessStats, error) {
	return ReadIndexAccessStats(ctx, cc.c)
}
