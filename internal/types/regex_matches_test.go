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

package types_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestRegexBacktrackingMatchLimit(t *testing.T) {
	t.Parallel()
	compiled, err := (types.Regex{Pattern: `(*LIMIT_MATCH=1)^(a+)+b$`}).Compile()
	require.NoError(t, err)
	_, err = compiled.MatchString("aaaaab")
	require.ErrorContains(t, err, "match limit")
	_, err = compiled.FindStringSubmatchIndex("aaaaab")
	require.ErrorContains(t, err, "match limit")
}

type cancelRegexContext struct {
	context.Context
	cancel context.CancelFunc
	checks int
}

func (c *cancelRegexContext) Err() error {
	c.checks--
	if c.checks == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRegexEngineCancellation(t *testing.T) {
	t.Parallel()
	for _, pattern := range []string{"a+b", "(?=a)a+b"} {
		re, err := (types.Regex{Pattern: pattern}).Compile()
		require.NoError(t, err)
		input := strings.Repeat("a", 2048) + "cb"
		for _, mode := range []string{"match", "find", "all"} {
			t.Run(pattern+mode, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				scan := &cancelRegexContext{Context: ctx, cancel: cancel, checks: 32}
				var err error
				switch mode {
				case "match":
					_, err = re.MatchStringContext(scan, input)
				case "find":
					_, err = re.FindStringSubmatchIndexContext(scan, input)
				case "all":
					_, err = re.FindAllStringSubmatchIndexContext(scan, input)
				}
				require.ErrorIs(t, err, context.Canceled)
				matched, err := re.MatchString("ab")
				require.NoError(t, err)
				require.True(t, matched)
			})
		}
	}
}

func TestRegexContinuation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		pattern, input string
		want           [][]int
	}{
		{"(a*)", "abx", [][]int{{0, 1, 0, 1}, {1, 1, 1, 1}, {2, 2, 2, 2}}},
		{"(ø)|(x)", "ø\nxø", [][]int{{0, 2, 0, 2, -1, -1}, {3, 4, -1, -1, 3, 4}, {4, 6, 4, 6, -1, -1}}},
		{"^a|b", "aab", [][]int{{0, 1}, {2, 3}}},
		{"\\ba", "aab a", [][]int{{0, 1}, {4, 5}}},
		{"", "øx", [][]int{{0, 0}, {2, 2}}},
	} {
		re, err := (types.Regex{Pattern: tc.pattern}).Compile()
		require.NoError(t, err)
		got, err := re.FindAllStringSubmatchIndex(tc.input)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, tc.pattern)
	}
}
