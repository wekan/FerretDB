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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
)

func TestSerializedStringEnvelope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		lower, upper      string
		wantLow, wantHigh string
		matches           []string
	}{
		{"tenant-", "tenant-z", "\"tenant-", "\"tenant.", []string{"tenant-", "tenant-\nvalue", "tenant-<tag>", "tenant-\\key"}},
		{"key\"a", "key\"z", "\"key", "\"kez", []string{"key\"a", "key\"b"}},
		{"a&", "a&z", "\"a", "\"b", []string{"a&", "a&b"}},
		{"alpha", "omega", "\"", "#", []string{"alpha", "beta"}},
		{"éa", "éz", "\"", "#", []string{"éa", "éb"}},
	} {
		start, end := serializedStringEnvelope(tc.lower, tc.upper)
		require.Equal(t, tc.wantLow, start)
		require.Equal(t, tc.wantHigh, end)
		for _, match := range tc.matches {
			raw, err := sjson.MarshalSingleValue(match)
			require.NoError(t, err)
			require.GreaterOrEqual(t, strings.Compare(string(raw), start), 0)
			require.Less(t, strings.Compare(string(raw), end), 0)
		}
	}
	start, end := serializedStringEnvelope(strings.Repeat("x", 300)+"a", strings.Repeat("x", 300)+"z")
	require.Len(t, start, 255)
	require.Equal(t, "\""+strings.Repeat("x", 253)+"y", end)
}

func TestHashedSeekNumericEndpoints(t *testing.T) {
	t.Parallel()
	lower, err := primitive.ParseDecimal128("9223372036854775806.25")
	require.NoError(t, err)
	upper, err := primitive.ParseDecimal128("9223372036854775808")
	require.NoError(t, err)
	bounds := Bounds{
		hashed: true,
		keys:   []backends.IndexKeyPair{{Field: "hash", Hashed: true}, {Field: "suffix"}},
		min:    []any{lower, int32(0)},
		max:    []any{upper, int32(1)},
	}
	marker := func() string { return "?" }
	where, args := bounds.HashedSeek("h", marker)
	require.Equal(t, "h >= ?", where)
	require.Equal(t, []any{int64(9223372036854775807)}, args)
	bounds.max[0] = int64(9223372036854775807)
	where, args = bounds.HashedSeek("h", marker)
	require.Equal(t, "h >= ? AND h <= ?", where)
	require.Equal(t, []any{int64(9223372036854775807), int64(9223372036854775807)}, args)
}
