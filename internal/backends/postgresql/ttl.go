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
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/postgresql/metadata"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// deleteExpiredDocuments locks the candidate rows and reevaluates expiration
// on their current values before issuing a delete in the same transaction.
func deleteExpiredDocuments(
	ctx context.Context, p *pgxpool.Pool, dbName string, coll *metadata.Collection, params *backends.DeleteAllParams,
) (*backends.DeleteAllResult, error) {
	table := pgx.Identifier{dbName, coll.TableName}.Sanitize()
	candidates := make([]string, len(params.IDs))
	for i, id := range params.IDs {
		candidates[i] = string(must.NotFail(sjson.MarshalSingleValue(id)))
	}
	result := &backends.DeleteAllResult{DeletedIDs: make([]any, 0)}
	err := pgx.BeginTxFunc(ctx, p, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		current, err := metadata.MatchTTLIndex(ctx, tx, dbName, coll, params.TTLIndex)
		if err != nil || !current {
			return err
		}

		q := fmt.Sprintf("SELECT %s FROM %s WHERE %[3]s = ANY($1::jsonb[]) ORDER BY %[3]s FOR UPDATE",
			metadata.DefaultColumn, table, metadata.IDColumn)
		rows, err := tx.Query(ctx, q, candidates)
		if err != nil {
			return err
		}

		var keys []string
		var raw []byte
		_, err = pgx.ForEachRow(rows, []any{&raw}, func() error {
			doc, err := sjson.Unmarshal(raw)
			if err != nil {
				return err
			}
			expired, err := params.TTLMatch(doc)
			if err != nil || !expired {
				return err
			}
			id := must.NotFail(doc.Get("_id"))
			keys = append(keys, string(must.NotFail(sjson.MarshalSingleValue(id))))
			result.DeletedIDs = append(result.DeletedIDs, id)
			return nil
		})
		if err != nil || len(keys) == 0 {
			return err
		}
		q = fmt.Sprintf("DELETE FROM %s WHERE %s = ANY($1::jsonb[])", table, metadata.IDColumn)
		deleted, err := tx.Exec(ctx, q, keys)
		if err != nil {
			return err
		}
		result.Deleted = int32(deleted.RowsAffected())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
