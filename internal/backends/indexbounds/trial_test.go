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

package indexbounds

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"

	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestTrialKeyCount(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
	b, err := New([]backends.IndexKeyPair{{Field: "t"}, {Field: "x", Descending: true}}, nil, nil, true)
	require.NoError(t, err)
	values := types.MakeArray(4100)
	for i := 0; i < 4100; i++ {
		values.Append(int32(i))
	}
	doc := must.NotFail(types.NewDocument("t", int32(1), "x", values))
	n, err := b.DistinctKeyCount(t.Context(), doc, func([]any) bool { return false })
	require.NoError(t, err)
	require.Zero(t, n)
	interval, err := New(b.keys, must.NotFail(types.NewDocument("t", int32(1), "x", int32(4098))), must.NotFail(types.NewDocument("t", int32(1), "x", int32(1))), true)
	require.NoError(t, err)
	n, err = interval.DistinctKeyCount(t.Context(), doc, nil)
	require.NoError(t, err)
	require.Equal(t, 4097, n)
	n, err = b.TrialKeyCount(t.Context(), doc, nil)
	require.NoError(t, err)
	require.Equal(t, 4100, n)
	n, err = b.TrialKeyCount(t.Context(), doc, func(k []any) bool { return k[1].(int32) < 3 })
	require.NoError(t, err)
	require.Equal(t, 3, n)
	key, err := b.ProjectionKey(doc, false, nil)
	require.NoError(t, err)
	require.Equal(t, int32(4099), must.NotFail(key.Get("x")))
	// Equivalent numeric values in different batches count only once.
	values.Append(float64(1))
	values.Append(int64(4096))
	n, err = b.TrialKeyCount(t.Context(), doc, nil)
	require.NoError(t, err)
	require.Equal(t, 4100, n)
	n, err = b.TrialKeyCount(t.Context(), doc, func(k []any) bool { return types.CompareForAggregation(k[1], int32(4096)) >= 0 })
	require.NoError(t, err)
	require.Equal(t, 4, n)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for i := 0; i < 150; i++ {
		values.Append(int32(5000 + i))
	}
	_, err = b.TrialKeyCount(ctx, doc, func(k []any) bool {
		if k[1] == int32(4098) {
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			require.Len(t, entries, 1)
			cancel()
		}
		return true
	})
	require.ErrorIs(t, err, context.Canceled)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries)
}
