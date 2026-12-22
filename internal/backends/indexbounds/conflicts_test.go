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
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestConflictSorter(t *testing.T) {
	for _, mode := range []string{"memory", "disk", "stop", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var s ConflictSorter
			defer s.Close()
			// Two groups interspersed with singletons, including numeric equivalents.
			for i, v := range []any{int32(1), int32(3), float64(1), int32(2), int32(4), float64(3), int32(1)} {
				key := must.NotFail(encodeBoundKey("-\n", []any{v}))
				id := int32(9 - i)
				if i == 2 && mode != "memory" {
					raw := must.NotFail(sjson.Marshal(must.NotFail(types.NewDocument("_id", id))))
					require.NoError(t, s.add(ctx, conflictOwner{key, raw}, 1))
				} else {
					require.NoError(t, s.Add(ctx, key, id))
				}
			}
			var dir string
			if mode == "memory" {
				require.Nil(t, s.spill)
			} else {
				require.NotNil(t, s.spill)
				require.Empty(t, s.owners)
				dir = s.spill.dir
				require.DirExists(t, dir)
			}
			if mode == "cancel" {
				cancel()
				require.ErrorIs(t, s.Add(ctx, "key", int32(1)), context.Canceled)
			} else {
				var got [][]any
				err := s.VisitDuplicates(ctx, func(first bool, doc *types.Document) bool {
					if first {
						got = append(got, nil)
					}
					i := len(got) - 1
					got[i] = append(got[i], must.NotFail(doc.Get("_id")))
					return mode != "stop"
				})
				require.NoError(t, err)
				want := [][]any{{int32(8), int32(4)}, {int32(9), int32(7), int32(3)}}
				if mode == "stop" {
					want = [][]any{{int32(8)}}
				}
				require.Equal(t, want, got)
			}
			s.Close()
			if dir != "" {
				require.NoDirExists(t, dir)
			}
		})
	}
}
