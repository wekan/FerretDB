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

package aggregations

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type pipelineStageFunc func(context.Context, types.DocumentsIterator, *iterator.MultiCloser) (types.DocumentsIterator, error)

func (f pipelineStageFunc) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	return f(ctx, iter, closer)
}

func TestProcessPipelineStopsPullingAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pulls := 0
	source := iterator.ForFunc(func() (struct{}, *types.Document, error) {
		pulls++
		return struct{}{}, types.MakeDocument(0), nil
	})
	closer := iterator.NewMultiCloser(source)
	defer closer.Close()

	transform := pipelineStageFunc(func(_ context.Context, input types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
		result := iterator.ForFunc(func() (struct{}, *types.Document, error) {
			key, doc, err := input.Next()
			cancel()
			return key, doc, err
		})
		closer.Add(result)
		return result, nil
	})
	result, err := ProcessPipeline(ctx, source, closer, []Stage{transform})
	require.NoError(t, err)
	_, doc, err := result.Next()
	require.NoError(t, err)
	require.NotNil(t, doc)
	_, _, err = result.Next()
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, pulls)
}
