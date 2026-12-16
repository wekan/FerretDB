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
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/mysql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// deleteExpiredDocuments rechecks the policy and each current document under
// locks that remain held until the deletion commits.
func deleteExpiredDocuments(
	ctx context.Context, db *fsql.DB, dbName string, coll *metadata.Collection, params *backends.DeleteAllParams,
) (*backends.DeleteAllResult, error) {
	table := metadata.QuoteIdent(dbName) + "." + metadata.QuoteIdent(coll.TableName)
	args := make([]any, len(params.IDs))
	for i, id := range params.IDs {
		args[i] = string(must.NotFail(sjson.MarshalSingleValue(id)))
	}

	result := &backends.DeleteAllResult{DeletedIDs: make([]any, 0)}
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		current, err := metadata.LockCollectionIndexes(ctx, tx, dbName, coll.TableName, false)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.UUID != coll.UUID || current.Name != coll.Name ||
			!slices.ContainsFunc(current.Indexes, func(i metadata.IndexInfo) bool {
				return sameTTLPolicy(i.BackendInfo(), params.TTLIndex)
			}) {
			return nil
		}

		where, sqlArgs := documentIDPredicate(args)
		q := fmt.Sprintf("SELECT %s FROM %s WHERE %s FOR UPDATE", metadata.DefaultColumn, table, where)
		rows, err := tx.QueryContext(ctx, q, sqlArgs...)
		legacy := unknownColumn(err)
		if legacy {
			q = fmt.Sprintf("SELECT %s FROM %s WHERE %s FOR UPDATE", metadata.DefaultColumn, table, legacyTTLIDs(len(args)))
			rows, err = tx.QueryContext(ctx, q, args...)
		}
		if err != nil {
			return err
		}
		defer rows.Close()

		var keys []any
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				return err
			}
			doc, err := sjson.Unmarshal(raw)
			if err != nil {
				return err
			}
			expired, err := params.TTLMatch(doc)
			if err != nil {
				return err
			}
			if expired {
				id := must.NotFail(doc.Get("_id"))
				keys = append(keys, string(must.NotFail(sjson.MarshalSingleValue(id))))
				result.DeletedIDs = append(result.DeletedIDs, id)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil || len(keys) == 0 {
			return err
		}

		where, sqlArgs = documentIDPredicate(keys)
		if legacy {
			where, sqlArgs = legacyTTLIDs(len(keys)), keys
		}
		deleted, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE "+where, sqlArgs...)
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

func legacyTTLIDs(n int) string {
	keys := strings.TrimSuffix(strings.Repeat("CAST(JSON_EXTRACT(?, '$') AS BINARY), ", n), ", ")
	return "CAST(" + metadata.IDColumn + " AS BINARY) IN (" + keys + ")"
}

func sameTTLPolicy(actual backends.IndexInfo, expected *backends.IndexInfo) bool {
	if actual.Name != expected.Name || actual.ExpireAfterSeconds == nil ||
		*actual.ExpireAfterSeconds != *expected.ExpireAfterSeconds || !slices.Equal(actual.Key, expected.Key) {
		return false
	}
	a, b := actual.PartialFilterExpression, expected.PartialFilterExpression
	if a == nil || b == nil {
		return a == b
	}
	return types.CompareForAggregation(a, b) == types.Equal
}
