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
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/types"
)

func TestCanceledInsertEncoding(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	query, args, err := prepareInsertStatement(ctx, "items", false, false, []*types.Document{types.MakeDocument(0)})
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, query)
	require.Empty(t, args)
}

func TestProfileRecordOrder(t *testing.T) {
	t.Parallel()
	docs := make([]*types.Document, 4)
	for i, id := range []int64{5, 12, 30, 30} {
		docs[i] = types.MakeDocument(0)
		docs[i].SetRecordID(id)
		docs[i].Freeze()
	}
	require.NoError(t, orderProfileRecords(docs, 11))
	for i, want := range []int64{12, 13, 30, 31} {
		require.Equal(t, want, docs[i].RecordID())
	}
	require.Error(t, orderProfileRecords(docs, math.MaxInt64))
}
