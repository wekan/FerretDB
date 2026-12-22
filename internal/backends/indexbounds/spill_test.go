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

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestBoundedIndexOrderSpill(t *testing.T) {
	t.Parallel()
	docs := []*types.Document{
		must.NotFail(types.NewDocument("a", int32(2), "b", "second")),
		must.NotFail(types.NewDocument("a", int32(10), "b", types.MakeArray(0))),
		must.NotFail(types.NewDocument("a", int32(10), "b", "first")),
		must.NotFail(types.NewDocument("a", int32(2), "b", "second")),
		must.NotFail(types.NewDocument("a", int32(0), "b", "outside")),
	}
	for i, doc := range docs {
		doc.SetRecordID(int64(i + 1))
	}
	bounds, err := New([]backends.IndexKeyPair{{Field: "a", Descending: true}, {Field: "b"}},
		nil, must.NotFail(types.NewDocument("a", int32(1), "b", types.Null)), true)
	require.NoError(t, err)
	makeIterator := func(t *testing.T) *orderedBoundsIterator {
		t.Helper()
		pending := docs
		source := iterator.ForFunc(func() (struct{}, *types.Document, error) {
			if len(pending) == 0 {
				return struct{}{}, nil, iterator.ErrIteratorDone
			}
			doc := pending[0]
			pending = pending[1:]
			return struct{}{}, doc, nil
		})
		ordered := &orderedBoundsIterator{
			source: &boundedIndexIterator{DocumentsIterator: source, bounds: bounds},
			ctx:    t.Context(), memoryLimit: 200,
		}
		t.Cleanup(ordered.Close)
		return ordered
	}
	t.Run("close before exhaustion", func(t *testing.T) {
		ordered := makeIterator(t)
		_, _, err := ordered.Next()
		require.NoError(t, err)
		require.NotNil(t, ordered.spill)
		dir := ordered.spill.dir
		ordered.Close()
		require.NoDirExists(t, dir)
	})
	ordered := makeIterator(t)
	var dir string
	for i, want := range []int64{2, 3, 1, 4} {
		_, doc, err := ordered.Next()
		require.NoError(t, err)
		require.Equal(t, want, doc.RecordID())
		if i == 0 {
			require.NotNil(t, ordered.spill)
			dir = ordered.spill.dir
			require.DirExists(t, dir)
		}
	}
	_, _, err = ordered.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
	require.NoDirExists(t, dir)
}

func TestBoundedIndexAmbiguousNumericField(t *testing.T) {
	t.Parallel()
	keys := []backends.IndexKeyPair{{Field: "items.0"}}
	bounds, err := New(keys, nil, must.NotFail(types.NewDocument("items.0", "end")), true)
	require.NoError(t, err)
	existingField := must.NotFail(types.NewDocument("0", "ambiguous"))
	doc := must.NotFail(types.NewDocument("items", must.NotFail(types.NewArray(int32(3), existingField))))
	_, err = bounds.matchingKey([]indexPathValue{{value: doc, remaining: bounds.paths[0]}}, true, false)
	require.ErrorIs(t, err, backends.ErrIndexBoundsAmbiguousPath)
}

func TestTransformedBoundsSpill(t *testing.T) {
	t.Parallel()
	nested := func(name string) *types.Document { return must.NotFail(types.NewDocument("v", name)) }
	doc := func(name string) *types.Document { return must.NotFail(types.NewDocument("key", nested(name))) }
	transform := func(v any) any {
		d := v.(*types.Document)
		d.Set("v", strings.ToLower(must.NotFail(d.Get("v")).(string)))
		return d
	}
	min, max := doc("A"), doc("C")
	bounds, err := NewWithTransform([]backends.IndexKeyPair{{Field: "key"}}, min, max, true, transform)
	require.NoError(t, err)
	_, _, _, ok := bounds.LeadingInterval()
	require.False(t, ok)
	docs := []*types.Document{doc("B"), doc("c"), doc("a")}
	source := iterator.Values(iterator.ForSlice(docs))
	ordered := bounds.Wrap(t.Context(), source, true).(*orderedBoundsIterator)
	ordered.memoryLimit = 1
	defer ordered.Close()
	for _, want := range []string{"a", "B"} {
		_, got, err := ordered.Next()
		require.NoError(t, err)
		require.NotNil(t, ordered.spill)
		require.True(t, types.Identical(doc(want), got))
	}
	_, _, err = ordered.Next()
	require.ErrorIs(t, err, iterator.ErrIteratorDone)
	require.True(t, types.Identical(min, doc("A")))
	require.True(t, types.Identical(max, doc("C")))
	require.True(t, types.Identical(docs[0], doc("B")))
}
