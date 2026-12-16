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

// Package aggregations provides aggregation pipelines.
package aggregations

import (
	"context"
	"time"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// Stage is a common interface for all aggregation stages.
type Stage interface {
	// Process applies an aggregate stage on documents from iterator.
	Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error)
}

// ProcessPipeline runs the stages with cancellation checks at every iterator boundary.
func ProcessPipeline(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stages []Stage) (types.DocumentsIterator, error) {
	return ProcessPipelineWithStats(ctx, iter, closer, stages, nil)
}

// LookupSourceStats describes the reads that load foreign lookup candidates.
type LookupSourceStats struct {
	DocsExamined    int64
	CollectionScans int64
	Filtered        bool
	IndexesUsed     []string
}

// StageExecutionStats measures consumed output and elapsed time for one stage.
type StageExecutionStats struct {
	UnionInvocations     int64
	VectorCandidatesRead int64
	Spills               int64
	LookupSource         *LookupSourceStats
	Returned             int64
	Elapsed              time.Duration
	Pipeline             []StageExecutionStats
	NamedBranches        map[string][]StageExecutionStats
}

// NamedBranch returns the counters for one submitted branch, shared between
// source binding and all executions of that branch.
func (s *StageExecutionStats) NamedBranch(name string, stageCount int) []StageExecutionStats {
	if s == nil {
		return nil
	}
	if s.NamedBranches == nil {
		s.NamedBranches = make(map[string][]StageExecutionStats)
	}
	branch, ok := s.NamedBranches[name]
	if !ok {
		branch = make([]StageExecutionStats, stageCount)
		s.NamedBranches[name] = branch
	}
	return branch
}

// ProcessPipelineWithStats executes the pipeline and optionally measures each stage.
func ProcessPipelineWithStats(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, stages []Stage, stats []StageExecutionStats) (types.DocumentsIterator, error) {
	must.BeTrue(stats == nil || len(stats) == len(stages))
	iter = iterator.WithContext(ctx, iter)
	for i, stage := range stages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var next types.DocumentsIterator
		var err error
		if stats == nil {
			next, err = stage.Process(ctx, iter, closer)
		} else {
			start := time.Now()
			if nested, ok := stage.(interface {
				ProcessWithStats(context.Context, types.DocumentsIterator, *iterator.MultiCloser, *StageExecutionStats) (types.DocumentsIterator, error)
			}); ok {
				next, err = nested.ProcessWithStats(ctx, iter, closer, &stats[i])
			} else {
				next, err = stage.Process(ctx, iter, closer)
			}
			stats[i].Elapsed += time.Since(start)
			if err == nil {
				next = stats[i].MeasureOutput(next)
			}
		}
		if err != nil {
			return nil, err
		}
		iter = iterator.WithContext(ctx, next)
	}
	return iter, nil
}

// MeasureOutput observes the documents consumed from a stage or source.
func (s *StageExecutionStats) MeasureOutput(iter types.DocumentsIterator) types.DocumentsIterator {
	return &measuredStageOutput{DocumentsIterator: iter, stats: s}
}

type measuredStageOutput struct {
	types.DocumentsIterator
	stats *StageExecutionStats
}

func (i *measuredStageOutput) Next() (struct{}, *types.Document, error) {
	start := time.Now()
	key, doc, err := i.DocumentsIterator.Next()
	i.stats.Elapsed += time.Since(start)
	if err == nil {
		i.stats.Returned++
	}
	return key, doc, err
}
