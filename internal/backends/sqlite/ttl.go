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
	"errors"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// deleteExpiredDocuments rechecks each candidate in the same transaction that
// removes it. No concurrent document or index change can intervene.
func deleteExpiredDocuments(
	ctx context.Context, db *fsql.DB, table, where string, args []any, match func(*types.Document) (bool, error),
) (*backends.DeleteAllResult, error) {
	result := &backends.DeleteAllResult{DeletedIDs: make([]any, 0)}
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		q := fmt.Sprintf("SELECT rowid AS %s, %s FROM %q WHERE %s", metadata.RecordIDColumn, metadata.DefaultColumn, table, where)
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		iter := newQueryIterator(ctx, rows, false)
		defer iter.Close()

		var ids []any
		var placeholders []string
		for {
			_, doc, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}
			if err != nil {
				return err
			}
			expired, err := match(doc)
			if err != nil {
				return err
			}
			if expired {
				ids = append(ids, doc.RecordID())
				placeholders = append(placeholders, "?")
				result.DeletedIDs = append(result.DeletedIDs, must.NotFail(doc.Get("_id")))
			}
		}
		if len(ids) == 0 {
			return nil
		}

		q = fmt.Sprintf("DELETE FROM %q WHERE rowid IN (%s)", table, strings.Join(placeholders, ", "))
		deleted, err := tx.ExecContext(ctx, q, ids...)
		if err != nil {
			return err
		}
		count, err := deleted.RowsAffected()
		result.Deleted = int32(count)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
