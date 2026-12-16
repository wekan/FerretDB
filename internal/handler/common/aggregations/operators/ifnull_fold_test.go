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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestFoldIfNull(t *testing.T) {
	expr := func(args ...any) *types.Document {
		return must.NotFail(types.NewDocument("$ifNull", must.NotFail(types.NewArray(args...))))
	}
	for _, tc := range []struct {
		name        string
		input, want any
		constant    bool
	}{
		{"DynamicPrefix", expr("$x", types.Null, types.UndefinedType{}, "$y", false, "$z"), expr("$x", "$y", constantReference(false)), false},
		{"DynamicFallback", expr(types.Null, "$missing"), "$missing", false},
		{"NullFallback", expr("$x", types.Null), expr("$x", constantReference(types.Null)), false},
		{"UndefinedFallback", expr(types.Null, types.UndefinedType{}), constantReference(types.UndefinedType{}), true},
		{"Resolved", expr(types.Null, int32(0), "$y"), constantReference(int32(0)), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, constant, err := FoldConstantExpression(tc.input)
			require.NoError(t, err)
			require.Equal(t, tc.constant, constant)
			require.Equal(t, tc.want, got)
		})
	}
}
