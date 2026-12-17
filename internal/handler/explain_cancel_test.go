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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/stages"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type explainCancelContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *explainCancelContext) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestExplainReportCancellation(t *testing.T) {
	t.Parallel()
	obj := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	size := obj("$size", obj("$range", arr(int32(0), int32(2048))))
	source := obj("$documents", arr(obj("n", size)))
	union := obj("$unionWith", obj("pipeline", arr(source)))
	pipeline := arr(obj("$facet", obj("branch", arr(union))))
	stats := []aggregations.StageExecutionStats{{NamedBranches: map[string][]aggregations.StageExecutionStats{
		"branch": {{UnionInvocations: 1, Pipeline: []aggregations.StageExecutionStats{{Returned: 1}}}},
	}}}
	vars := types.MakeDocument(0)
	for name, run := range map[string]func(context.Context) error{
		"planner": func(ctx context.Context) error {
			report, changed, err := expandUnionPlans(ctx, pipeline, vars)
			if err == nil {
				require.True(t, changed)
				require.NotSame(t, pipeline, report)
			}
			return err
		},
		"measured": func(ctx context.Context) error {
			report, err := aggregateStageReport(ctx, pipeline, stats, vars)
			if err == nil {
				require.Equal(t, 1, report.Len())
			}
			return err
		},
		"roles": func(ctx context.Context) error {
			refs := types.MakeArray(256)
			for range 256 {
				refs.Append("$$USER_ROLES.role")
			}
			stagesList := []any{obj("$project", obj("roles", refs))}
			if err := stages.BindPipelineTimes(ctx, stagesList, time.Unix(1, 0), 0); err != nil {
				return err
			}
			fields := must.NotFail(stagesList[0].(*types.Document).Get("$project")).(*types.Document)
			bound := must.NotFail(fields.Get("roles")).(*types.Array)
			require.Equal(t, refs.Len(), bound.Len())
			for i := range bound.Len() {
				require.NotEqual(t, "$$USER_ROLES.role", must.NotFail(bound.Get(i)))
			}
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			require.ErrorIs(t, run(&explainCancelContext{Context: ctx, cancel: cancel, checks: 64}), context.Canceled)
			require.NoError(t, run(context.Background()))
		})
	}
	// A failed optimization of an unbound variable remains displayable.
	value, err := documentsExplainExpression(context.Background(), "$$unknown", vars)
	require.NoError(t, err)
	require.Equal(t, "$$unknown", value)
}
