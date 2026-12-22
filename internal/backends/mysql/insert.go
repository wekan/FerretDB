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

package mysql

import (
	"context"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// prepareInsertStatement returns a statement and arguments for inserting the given documents.
//
// If capped is true, it returns a statement and arguments for inserting record IDs and documents.
func prepareInsertStatement(ctx context.Context, schema, tableName string, capped bool, docs []*types.Document, hashed ...metadata.IndexInfo) (string, []any, error) {
	var args []any
	columns := []string{metadata.DefaultColumn}
	if capped {
		columns = []string{metadata.RecordIDColumn, metadata.DefaultColumn}
	}
	for _, index := range hashed {
		columns = append(columns, metadata.QuoteIdent(index.HashedColumn()))
	}

	rows := make([]string, len(docs))
	placeholders := "(" + strings.Repeat("?, ", len(columns)-1) + "?)"
	for i, doc := range docs {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		b, err := sjson.Marshal(doc)
		if err != nil {
			return "", nil, lazyerrors.Error(err)
		}
		if capped {
			args = append(args, doc.RecordID())
		}
		args = append(args, string(b))
		keys, err := metadata.HashIndexKeys(ctx, doc, hashed)
		if err != nil {
			return "", nil, err
		}
		args = append(args, keys...)
		rows[i] = placeholders
	}

	return fmt.Sprintf(
		`INSERT INTO %s.%s (%s) VALUES %s`,
		metadata.QuoteIdent(schema), metadata.QuoteIdent(tableName),
		strings.Join(columns, ", "),
		strings.Join(rows, ", "),
	), args, nil
}
