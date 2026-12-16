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

package handler

import (
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// clusterTimestamp shares the single-member replica set's clock across
// connections. Keep it monotonic through wall clock adjustments and counter
// rollover. It is not a storage snapshot or a change stream resume position.
func (h *Handler) clusterTimestamp(now time.Time) types.Timestamp {
	if h.ReplSetName == "" {
		return 0
	}
	base := uint64(types.NewTimestamp(now, 1))
	for {
		prev := h.clusterClock.Load()
		next := max(base, prev+1)
		if h.clusterClock.CompareAndSwap(prev, next) {
			return types.Timestamp(next)
		}
	}
}

func (h *Handler) bindCommandTime(vars *types.Document) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	vars.Set("NOW", now)
	if stamp := h.clusterTimestamp(now); stamp != 0 {
		vars.Set("CLUSTER_TIME", stamp)
	}
}

func (h *Handler) bindPipelineTime(pipeline []any) error {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return stages.BindPipelineTimes(pipeline, now, h.clusterTimestamp(now))
}

// referencesCommandTime detects potential $$NOW and $$CLUSTER_TIME references so that queries
// without variables can keep using the ordinary filter and projection paths.
func referencesCommandTime(value any) bool {
	switch value := value.(type) {
	case string:
		return value == "$$NOW" || strings.HasPrefix(value, "$$NOW.") ||
			value == "$$CLUSTER_TIME" || strings.HasPrefix(value, "$$CLUSTER_TIME.")
	case *types.Document:
		iter := value.Iterator()
		defer iter.Close()
		for {
			_, operand, err := iter.Next()
			if err != nil {
				return false
			}
			if referencesCommandTime(operand) {
				return true
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if referencesCommandTime(must.NotFail(value.Get(i))) {
				return true
			}
		}
	}
	return false
}

// Legacy count and distinct do not install command times, even on a
// replica set. Visit only expression slots so literal filters still work.
func validateLegacyQueryTime(filter *types.Document) error {
	if !referencesCommandTime(filter) {
		return nil
	}
	return stages.ValidateLegacyQueryTime(filter)
}
