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
	"context"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common"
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

func (h *Handler) bindSystemVariables(vars *types.Document) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	vars.Set("NOW", now)
	vars.Set("USER_ROLES", common.AuthenticatedUserRoles())
	if stamp := h.clusterTimestamp(now); stamp != 0 {
		vars.Set("CLUSTER_TIME", stamp)
	}
}

func (h *Handler) bindPipelineSystemVariables(ctx context.Context, pipeline []any) error {
	now := time.Now().UTC().Truncate(time.Millisecond)
	return stages.BindPipelineTimes(ctx, pipeline, now, h.clusterTimestamp(now))
}

// referencesSystemVariables detects command-scoped system variables so that queries
// without variables can keep using the ordinary filter and projection paths.
func referencesSystemVariables(value any) bool {
	switch value := value.(type) {
	case string:
		return value == "$$USER_ROLES" || strings.HasPrefix(value, "$$USER_ROLES.") || value == "$$NOW" || strings.HasPrefix(value, "$$NOW.") ||
			value == "$$CLUSTER_TIME" || strings.HasPrefix(value, "$$CLUSTER_TIME.")
	case *types.Document:
		iter := value.Iterator()
		defer iter.Close()
		for {
			_, operand, err := iter.Next()
			if err != nil {
				return false
			}
			if referencesSystemVariables(operand) {
				return true
			}
		}
	case *types.Array:
		for i := 0; i < value.Len(); i++ {
			if referencesSystemVariables(must.NotFail(value.Get(i))) {
				return true
			}
		}
	}
	return false
}

// Legacy count and distinct do not install these variables, even on a
// replica set. Visit only expression slots so literal filters still work.
func validateLegacySystemVariables(ctx context.Context, filter *types.Document) error {
	if !referencesSystemVariables(filter) {
		return nil
	}
	return stages.ValidateLegacyQueryTime(ctx, filter)
}
