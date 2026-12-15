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

func TestPreparedAggregationRegex(t *testing.T) {
	t.Parallel()

	constantSpec := must.NotFail(types.NewDocument("input", "$input", "regex", "(?<=a)b", "options", "i"))
	expr := must.NotFail(types.NewDocument("$regexMatch", constantSpec))
	folded, err := FoldPipelineExpression(expr)
	require.NoError(t, err)

	first, err := NewOperator(folded.(*types.Document))
	require.NoError(t, err)
	prepared := first.(*regexExpression).compiled
	require.NotNil(t, prepared)

	copy := folded.(*types.Document).DeepCopy()
	bound, err := BindLookupExpression(copy, types.MakeDocument(0))
	require.NoError(t, err)
	second, err := NewOperator(bound.(*types.Document))
	require.NoError(t, err)
	require.Same(t, prepared, second.(*regexExpression).compiled)

	for _, tc := range []struct {
		input string
		match bool
	}{{"aB", true}, {"cb", false}} {
		actual, err := second.Process(must.NotFail(types.NewDocument("input", tc.input)))
		require.NoError(t, err)
		require.Equal(t, tc.match, actual)
	}

	dynamicSpec := must.NotFail(types.NewDocument("input", "$input", "regex", "a", "options", "$flags"))
	expr = must.NotFail(types.NewDocument("$regexMatch", dynamicSpec))
	folded, err = FoldPipelineExpression(expr)
	require.NoError(t, err)
	dynamic, err := NewOperator(folded.(*types.Document))
	require.NoError(t, err)
	require.Nil(t, dynamic.(*regexExpression).compiled)
	for _, flags := range []string{"i", ""} {
		result, err := dynamic.Process(must.NotFail(types.NewDocument("input", "A", "flags", flags)))
		require.NoError(t, err)
		require.Equal(t, flags == "i", result)
	}
}
