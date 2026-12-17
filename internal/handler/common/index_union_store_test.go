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

package common

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestIndexUnionStoreSpill(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := indexUnionStore{limit: 68}
	defer store.close()
	require.NoError(t, store.add(ctx, "a\x00b", 0))
	require.Empty(t, store.dir)
	require.NoError(t, store.add(ctx, "a\x00c", 1))
	dir := store.dir
	require.NotEmpty(t, dir)
	require.DirExists(t, dir)
	require.Nil(t, store.ids)
	require.Zero(t, store.used)
	require.NoError(t, store.add(ctx, "\xff", 2))
	for branch, id := range []string{"a\x00b", "a\x00c", "\xff"} {
		got, ok, err := store.get(ctx, id)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, branch, got)
	}
	_, ok, err := store.get(ctx, "a")
	require.NoError(t, err)
	require.False(t, ok)
	cancel()
	_, _, err = store.get(ctx, "a")
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorIs(t, store.add(ctx, "x", 3), context.Canceled)
	store.close()
	require.NoDirExists(t, dir)
}

type unionTestCollection struct {
	backends.Collection
	docs []*types.Document
}

func (c unionTestCollection) Query(context.Context, *backends.QueryParams) (*backends.QueryResult, error) {
	i := 0
	return &backends.QueryResult{Iter: iterator.ForFunc(func() (struct{}, *types.Document, error) {
		if i == len(c.docs) {
			return struct{}{}, nil, iterator.ErrIteratorDone
		}
		doc := c.docs[i]
		i++
		return struct{}{}, doc, nil
	})}, nil
}

func TestIndexUnionStoreCursor(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(map[bool]string{false: "Exhaust", true: "EarlyClose"}[early], func(t *testing.T) {
			coll := unionTestCollection{docs: []*types.Document{
				must.NotFail(types.NewDocument("_id", int32(1), "a", int32(1), "b", int32(1))),
				must.NotFail(types.NewDocument("_id", "1", "b", int32(1))),
			}}
			plan := &IndexProjection{seen: indexUnionStore{limit: 1}}
			for _, field := range []string{"a", "b"} {
				bounds, err := indexbounds.New([]backends.IndexKeyPair{{Field: field}}, nil, nil, true)
				require.NoError(t, err)
				plan.branches = append(plan.branches, projectionBranch{field: field, name: field, filter: must.NotFail(types.NewDocument(field, int32(1))), plan: &IndexProjection{bounds: bounds}})
			}
			ctx := WithIndexProjection(context.Background(), plan)
			closer := iterator.NewMultiCloser()
			defer closer.Close()
			res, err := QueryIndexProjection(ctx, coll, &backends.QueryParams{}, plan, closer)
			require.NoError(t, err)
			defer res.Iter.Close()
			for _, field := range []string{"a", "b"} {
				_, doc, err := res.Iter.Next()
				require.NoError(t, err)
				key, err := projectedIndexKey(ctx, doc)
				require.NoError(t, err)
				require.Equal(t, []string{field}, key.Keys())
				if early {
					break
				}
			}
			if !early {
				_, _, err = res.Iter.Next()
				require.ErrorIs(t, err, iterator.ErrIteratorDone)
			}
			dir := plan.seen.dir
			require.NotEmpty(t, dir)
			require.DirExists(t, dir)
			res.Iter.Close()
			if !early {
				key, err := projectedIndexKey(ctx, coll.docs[1])
				require.NoError(t, err)
				require.Equal(t, []string{"b"}, key.Keys())
			}
			closer.Close()
			require.NoDirExists(t, dir)
		})
	}
}

func TestIndexUnionStoreUnavailableDirectory(t *testing.T) {
	missing := t.TempDir() + "/missing"
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, missing)
	}
	store := indexUnionStore{limit: 1}
	defer store.close()
	require.Error(t, store.add(context.Background(), "too large", 1))
	require.Nil(t, store.db)
	require.Empty(t, store.dir)
	require.NoDirExists(t, missing)
}
