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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestStringScanCancellation(t *testing.T) {
	t.Parallel()
	obj := func(args ...any) *types.Document { return must.NotFail(types.NewDocument(args...)) }
	arr := func(args ...any) *types.Array { return must.NotFail(types.NewArray(args...)) }
	doc := obj("s", strings.Repeat(" ", 1<<20))
	for name, arg := range map[string]any{
		"$toLower": "$s", "$toUpper": "$s", "$strLenCP": "$s", "$strcasecmp": arr("$s", "$s"),
		"$substrCP": arr("$s", int32(500000), int32(1)),
		"$trim":     obj("input", "$s"), "$rtrim": obj("input", "$s", "chars", " "),
		"$indexOfBytes": arr("$s", "absent"), "$split": arr("$s", "absent"),
		"$replaceOne": obj("input", "$s", "find", "absent", "replacement", "x"),
		"$replaceAll": obj("input", "$s", "find", "", "replacement", "x"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scan := &scanCancelContext{Context: ctx, cancel: cancel, remaining: 16}
			_, err := EvaluateExpressionContext(scan, obj(name, arg), doc)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestStringIndexBoundaries(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"", "x", "øx", strings.Repeat("b", 40000)} {
		for _, offset := range []int{0, 32766, 32767, 32768, 32769, 65535, 79999} {
			input := strings.Repeat("a", offset) + token + "tail"
			got, err := stringIndex(context.Background(), input, token)
			require.NoError(t, err)
			require.Equal(t, strings.Index(input, token), got)
		}
	}
}
