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
	_, _, err := resolveIndexHint(collection, must.NotFail(types.NewDocument("a", int64(1))), nil, nil)
	require.ErrorIs(t, err, backends.ErrIndexHintAmbiguous)
	name, _, err := resolveIndexHint(collection, "unique_a", nil, nil)
	require.NoError(t, err)
	require.Equal(t, "rows_unique_a", name)

	for _, hint := range []any{"partial_b", must.NotFail(types.NewDocument("c", "hashed"))} {
		_, _, err := resolveIndexHint(collection, hint, nil, nil)
		require.ErrorIs(t, err, backends.ErrIndexHintUnsupported)
	}
}

func TestBoundedIndexAmbiguousNumericField(t *testing.T) {
	t.Parallel()
	keys := []metadata.IndexKeyPair{{Field: "items.0"}}
	bounds, err := newIndexBounds(keys, nil, must.NotFail(types.NewDocument("items.0", "end")))
	require.NoError(t, err)
	existingField := must.NotFail(types.NewDocument("0", "ambiguous"))
	doc := must.NotFail(types.NewDocument("items", must.NotFail(types.NewArray(int32(3), existingField))))
	_, err = bounds.matchingKey([]indexPathValue{{value: doc, remaining: bounds.paths[0]}}, true)
	require.ErrorIs(t, err, backends.ErrIndexBoundsAmbiguousPath)
}
