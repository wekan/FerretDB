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

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestCancelArrayExpressionsInPipeline(t *testing.T) {
	t.Parallel()
	doc := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	values := types.MakeArray(64)
	for i := range 64 {
		values.Append(int32(i))
	}
	source := doc("values", values)
	expressions := map[string]*types.Document{
		"$map":    doc("input", "$values", "in", "$$this"),
		"$filter": doc("input", "$values", "cond", true),
		"$reduce": doc("input", "$values", "initialValue", int32(-1), "in", "$$this"),
	}
	for name, spec := range expressions {
		for _, stageName := range []string{"$project", "$set", "$addFields"} {
			t.Run(stageName+"/"+name, func(t *testing.T) {
				// The chosen branch contains an array expression. Exercise context
				// propagation through both the stage and a nested operator.
				branches := must.NotFail(types.NewArray(true, doc(name, spec), "$$REMOVE"))
				stage, err := NewStage(doc(stageName, doc("result", doc("$cond", branches))))
				require.NoError(t, err)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				checkCtx := &cancelAfterChecks{Context: ctx, cancel: cancel, checks: 20}
				input := iterator.Values(iterator.ForSlice([]*types.Document{source}))
				closer := iterator.NewMultiCloser(input)
				defer closer.Close()
				output, err := stage.Process(checkCtx, input, closer)
				require.NoError(t, err)
				_, result, err := output.Next()
				require.ErrorIs(t, err, context.Canceled)
				require.Nil(t, result)
			})
		}
	}
}

func TestCancelMatchExpression(t *testing.T) {
	t.Parallel()
	doc := func(pairs ...any) *types.Document { return must.NotFail(types.NewDocument(pairs...)) }
	arr := func(values ...any) *types.Array { return must.NotFail(types.NewArray(values...)) }
	values := types.MakeArray(64)
	for i := range 64 {
		values.Append(int32(i))
	}
	// $cond skips the array branch during the expression validation dry run.
	mapped := doc("$map", doc("input", "$values", "in", "$$this"))
	size := doc("$size", mapped)
	condition := doc("$cond", arr(doc("$isArray", "$values"), doc("$eq", arr(size, int32(64))), false))
	filter := doc("$and", arr(doc("$expr", condition)))
	stage, err := NewStage(doc("$match", filter))
	require.NoError(t, err)
	source := doc("values", values)
	run := func(ctx context.Context) (*types.Document, error) {
		input := iterator.Values(iterator.ForSlice([]*types.Document{source}))
		closer := iterator.NewMultiCloser(input)
		defer closer.Close()
		output, err := stage.Process(ctx, input, closer)
		require.NoError(t, err)
		_, result, err := output.Next()
		return result, err
	}
	result, err := run(context.Background())
	require.NoError(t, err)
	require.Same(t, source, result)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result, err = run(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 30})
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, result)
}

func TestStagePreparationCancellation(t *testing.T) {
	t.Parallel()
	obj := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	size := obj("$size", obj("$range", arr(int32(0), int32(1024))))
	js := func(init, initArgs any) *types.Document {
		return obj("$accumulator", obj("init", init, "initArgs", initArgs,
			"accumulate", "function(s){return s}", "accumulateArgs", arr(), "merge", "function(a,b){return a+b}"))
	}
	source := obj("$concat", arr("function(){return ", obj("$toString", size), "}"))
	group := obj("$group", obj("_id", "$key", "value", js(source, arr())))
	boundary := obj("$bucket", obj("groupBy", "$key", "boundaries", arr(int32(0), size)))
	for name, spec := range map[string]*types.Document{
		"boundary": boundary,
		"default":  obj("$bucket", obj("groupBy", "$key", "boundaries", arr(int32(0), int32(1)), "default", size)),
		"group":    group,
		"auto":     obj("$bucketAuto", obj("groupBy", "$key", "buckets", int32(2), "output", obj("value", js("function(x){return x}", arr(size))))),
		"facet":    obj("$facet", obj("result", arr(boundary))),
		"union":    obj("$unionWith", obj("coll", "other", "pipeline", arr(group))),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := NewStageContext(&cancelAfterChecks{Context: ctx, cancel: cancel, checks: 64}, spec)
			require.ErrorIs(t, err, context.Canceled)
			_, err = NewStageContext(context.Background(), spec)
			require.NoError(t, err)
		})
	}
}
