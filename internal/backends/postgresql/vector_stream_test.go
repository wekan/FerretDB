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

package postgresql

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

type vectorStreamRows struct {
	pgx.Rows
	data   [][]byte
	read   int
	closed bool
}

func (r *vectorStreamRows) Next() bool {
	if r.read == len(r.data) {
		return false
	}
	r.read++
	return true
}
func (r *vectorStreamRows) Scan(dest ...any) error {
	*dest[0].(*[]byte) = r.data[r.read-1]
	return nil
}
func (r *vectorStreamRows) Close()     { r.closed = true }
func (r *vectorStreamRows) Err() error { return nil }

func TestVectorCandidateStream(t *testing.T) {
	raw := func(id int32) []byte { return must.NotFail(sjson.Marshal(must.NotFail(types.NewDocument("_id", id)))) }
	rows := &vectorStreamRows{data: [][]byte{raw(1), raw(2), raw(3)}}
	remaining := 2
	var ids []int32
	filter := func(d *types.Document) (bool, error) { return must.NotFail(d.Get("_id")) != int32(2), nil }
	visit := func(d *types.Document) error {
		id := must.NotFail(d.Get("_id")).(int32)
		require.EqualValues(t, id, rows.read, "read ahead before ranking")
		ids = append(ids, id)
		return nil
	}
	ctx := context.Background()
	n, err := visitVectorRows(ctx, rows, &remaining, filter, visit)
	require.NoError(t, err)
	require.True(t, rows.closed)
	require.Equal(t, 3, n)
	require.Zero(t, remaining)
	require.Equal(t, []int32{1, 3}, ids)
	for _, mode := range []string{"error", "cancel", "limit"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			rows := &vectorStreamRows{data: [][]byte{raw(1), raw(2)}}
			remaining := 2
			if mode == "limit" {
				remaining = 1
			}
			stop := errors.New("rank failed")
			n, err := visitVectorRows(ctx, rows, &remaining, nil, func(*types.Document) error {
				if mode == "error" {
					return stop
				}
				if mode == "cancel" {
					cancel()
				}
				return nil
			})
			switch mode {
			case "error":
				require.ErrorIs(t, err, stop)
			case "cancel":
				require.ErrorIs(t, err, context.Canceled)
			default:
				require.NoError(t, err)
			}
			require.Equal(t, 1, n)
			require.Equal(t, 1, rows.read)
			require.True(t, rows.closed)
		})
	}
}
