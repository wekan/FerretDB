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
	"fmt"
	"math"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// prepareInsertStatement returns a statement and arguments for inserting the given documents.
//
// It includes explicit record IDs when the table stores them.
func prepareInsertStatement(ctx context.Context, tableName string, hasRecordIDs, jsonb bool, docs []*types.Document) (string, []any, error) {
	var args []any
	rows := make([]string, len(docs))

	// A JSONB table is given the sjson text through jsonb(), which SQLite
	// stores in its binary form; reading it back gives the same text (jsonb.go).
	value := "?"
	if jsonb {
		value = "jsonb(?)"
	}

	for i, doc := range docs {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		b, err := sjson.Marshal(doc)
		if err != nil {
			return "", nil, lazyerrors.Error(err)
		}

		if hasRecordIDs {
			rows[i] = "(?, " + value + ")"
			args = append(args, doc.RecordID(), string(b))

			continue
		}

		rows[i] = "(" + value + ")"
		args = append(args, string(b))
	}

	columns := metadata.DefaultColumn
	if hasRecordIDs {
		columns = strings.Join([]string{metadata.RecordIDColumn, metadata.DefaultColumn}, ", ")
	}

	return fmt.Sprintf(
		`INSERT INTO %q (%s) VALUES %s`,
		tableName,
		columns,
		strings.Join(rows, ", "),
	), args, nil
}

// orderProfileRecords keeps record IDs increasing across process restarts
// and batches without changing the BSON timestamps visible to clients.
func orderProfileRecords(docs []*types.Document, tail int64) error {
	for _, doc := range docs {
		if tail == math.MaxInt64 {
			return fmt.Errorf("profile record ID exhausted")
		}
		if doc.RecordID() <= tail {
			doc.SetRecordID(tail + 1)
		}
		tail = doc.RecordID()
	}
	return nil
}
