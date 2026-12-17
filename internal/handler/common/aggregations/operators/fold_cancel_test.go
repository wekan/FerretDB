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

package operators

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestFoldCancellation(t *testing.T) {
	t.Parallel()
	obj := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	size := obj("$size", obj("$range", arr(int32(0), int32(1024))))
	values := types.MakeArray(1024)
	for i := range 1024 {
		values.Append(int32(1023 - i))
	}
	literal := obj("$literal", values)
	input := obj("items", arr(int32(3)))
	for name, tc := range map[string]struct{ expr, want any }{
		"range":       {size, int32(1024)},
		"conditional": {obj("$cond", arr(true, size, int32(1))), int32(1024)},
		"logical":     {obj("$and", arr(true, size)), true},
		"coalesce":    {obj("$ifNull", arr(types.Null, size)), int32(1024)},
		"subset":      {obj("$setIsSubset", arr("$items", literal)), true},
		"equality":    {obj("$setEquals", arr(literal, "$items")), false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scan := &scanCancelContext{Context: ctx, cancel: cancel, remaining: 64}
			_, err := FoldPipelineExpressionContext(scan, tc.expr)
			require.ErrorIs(t, err, context.Canceled)
			folded, err := FoldPipelineExpressionContext(context.Background(), tc.expr)
			require.NoError(t, err)
			result, err := EvaluateExpression(folded, input)
			require.NoError(t, err)
			require.Equal(t, tc.want, result)
		})
	}
}
