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

package sqlite

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestResolveIndexHintConflictingAndUnsupportedIndexes(t *testing.T) {
	t.Parallel()
	collection := &metadata.Collection{TableName: "rows", Settings: metadata.Settings{
		Indexes: []metadata.IndexInfo{
			{Name: "by_a", Key: []metadata.IndexKeyPair{{Field: "a"}}},
			{Name: "unique_a", Unique: true, Key: []metadata.IndexKeyPair{{Field: "a"}}},
			{Name: "partial_b", Key: []metadata.IndexKeyPair{{Field: "b"}}, PartialFilterExpression: []byte("{}")},
			{Name: "hashed_c", Key: []metadata.IndexKeyPair{{Field: "c", Hashed: true}}},
		},
	}}
	_, _, _, err := resolveIndexHint(collection, must.NotFail(types.NewDocument("a", int64(1))), nil, nil, false)
	require.ErrorIs(t, err, backends.ErrIndexHintAmbiguous)
	name, _, _, err := resolveIndexHint(collection, "unique_a", nil, nil, false)
	require.NoError(t, err)
	require.Equal(t, "rows_unique_a", name)

	_, _, _, err = resolveIndexHint(collection, "partial_b", nil, nil, false)
	require.ErrorIs(t, err, backends.ErrIndexHintUnsupported)
	hint := must.NotFail(types.NewDocument("c", "hashed"))
	name, _, bounds, err := resolveIndexHint(collection, hint, nil, nil, true)
	require.NoError(t, err)
	require.Equal(t, "rows_hashed_c", name)
	require.Nil(t, bounds)
	_, _, _, err = resolveIndexHint(collection, hint, must.NotFail(types.NewDocument("c", int32(7))), nil, false)
	require.ErrorIs(t, err, backends.ErrIndexHintUnsupported)
}
