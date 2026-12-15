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

package stages

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestUnionForeignReadsOnDemand(t *testing.T) {
	t.Parallel()
	doc := func(fields ...any) *types.Document { return must.NotFail(types.NewDocument(fields...)) }
	array := func(elements ...any) *types.Array { return must.NotFail(types.NewArray(elements...)) }
	nestedLookup := doc("$lookup", doc("from", "nested", "as", "matches", "localField", "n", "foreignField", "n"))
	union := doc("$unionWith", doc("coll", "union", "pipeline", array(nestedLookup)))

	for _, scope := range []string{"Collection", "Inline", "Scoped"} {
		t.Run(scope, func(t *testing.T) {
			for _, limit := range []int64{1, 2} {
				stages := []*types.Document{union, doc("$limit", limit)}
				if scope == "Inline" {
					source := doc("$documents", array(doc("n", int32(1))))
					stages[0] = doc("$unionWith", doc("pipeline", array(source, nestedLookup)))
				}
				if scope == "Scoped" {
					stages = []*types.Document{doc("$lookup", doc("from", "lookup", "as", "branch", "pipeline", array(union, stages[1])))}
				}

				var compiled []aggregations.Stage
				for _, spec := range stages {
					stage, err := NewStage(spec)
					require.NoError(t, err)
					compiled = append(compiled, stage)
				}
				var reads []string
				open := func(_ context.Context, name string, _ *VectorSearch, _ *backends.QueryParams) (*backends.QueryResult, error) {
					reads = append(reads, name)
					return &backends.QueryResult{Iter: iterator.Values(iterator.ForSlice([]*types.Document{doc("n", int32(1))}))}, nil
				}
				ctx := t.Context()
				require.NoError(t, BindForeignDocuments(ctx, compiled, nil, func(string) bool { return true }, open))

				var want []string
				if scope == "Scoped" {
					want = []string{"lookup"}
				}
				require.Equal(t, want, reads, "binding must leave union sources unopened")

				docs := []*types.Document{doc("n", int32(1))}
				if scope == "Scoped" {
					docs = append(docs, doc("n", int32(1)))
				}
				input := iterator.Values(iterator.ForSlice(docs))
				closer := iterator.NewMultiCloser(input)
				out, err := aggregations.ProcessPipelineWithStats(ctx, input, closer, compiled, nil)
				require.NoError(t, err)
				_, err = iterator.ConsumeValues(out)
				closer.Close()
				require.NoError(t, err)
				if limit == 2 {
					if scope != "Inline" {
						want = append(want, "union")
					}
					want = append(want, "nested")
					if scope == "Scoped" {
						want = append(want, "union")
					}
				}
				require.Equal(t, want, reads)
			}
		})
	}
}
