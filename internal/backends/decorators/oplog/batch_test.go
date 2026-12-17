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

package oplog

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestOplogBatchSize(t *testing.T) {
	t.Parallel()
	ui := types.Binary{Subtype: types.BinaryUUID, B: make([]byte, 16)}
	large := strings.Repeat("x", types.MaxDocumentLen/2)
	ids := []any{large, large + "y", int32(1)}
	for _, kind := range []string{"d", "i"} {
		entries := batchEntries("db.items", ui, kind, len(ids), func(i int) *types.Document { return must.NotFail(types.NewDocument("_id", ids[i])) })
		if kind == "d" {
			require.Len(t, entries, 2)
			require.Equal(t, "d", entries[0].op)
			require.Equal(t, "c", entries[1].op)
		} else {
			// o2 repeats the identifier and must count against the size limit.
			require.Len(t, entries, 3)
			for _, entry := range entries {
				require.Equal(t, "i", entry.op)
			}
		}
		for _, entry := range entries {
			doc, err := entry.marshal(time.Now())
			require.NoError(t, err)
			require.LessOrEqual(t, bson.DocumentSize(doc), int64(types.MaxDocumentLen))
		}
	}
}
