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

func TestBindingCancellation(t *testing.T) {
	t.Parallel()
	object := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	sequence := func(end any) *types.Document {
		return object("$range", must.NotFail(types.NewArray(int32(0), end)))
	}
	root, current := object("limit", int32(512)), object("limit", int32(3))
	vars := object("limit", int32(512))
	nested := object("$let", object("vars", object("items", sequence("$$limit")), "in", object("$size", "$$items")))
	refs := types.MakeArray(128)
	for range 128 {
		refs.Append("$$limit")
	}
	for name, run := range map[string]func(context.Context) (any, error){
		"command": func(ctx context.Context) (any, error) {
			return ConstantBindingsContext(ctx, object("limit", int32(512), "length", nested))
		},
		"lookup": func(ctx context.Context) (any, error) {
			return LookupBindings(ctx, object("items", sequence("$limit")), nil, root)
		},
		"current": func(ctx context.Context) (any, error) {
			return EvaluateWithCurrent(ctx, sequence("$$ROOT.limit"), root, current)
		},
		"nestedLet": func(ctx context.Context) (any, error) {
			return EvaluateWithoutInputContext(ctx, nested, vars)
		},
		"substitution": func(ctx context.Context) (any, error) {
			return BindLookupExpressionContext(ctx, refs, vars)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := run(&scanCancelContext{Context: ctx, cancel: cancel, remaining: 32})
			require.ErrorIs(t, err, context.Canceled)
			value, err := run(context.Background())
			require.NoError(t, err)
			switch name {
			case "command":
				require.Equal(t, int32(512), must.NotFail(value.(*types.Document).Get("length")))
			case "lookup":
				require.Equal(t, 512, must.NotFail(value.(*types.Document).Get("items")).(*types.Array).Len())
			case "current":
				require.Equal(t, 512, value.(*types.Array).Len())
			case "nestedLet":
				require.Equal(t, int32(512), value)
			case "substitution":
				require.Equal(t, 128, value.(*types.Array).Len())
			}
		})
	}
}
