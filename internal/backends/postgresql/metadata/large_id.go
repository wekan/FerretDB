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

package metadata

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
)

// Keep the ordered _id index on collections with small IDs. Leave headroom
// for JSONB headers, especially for compound IDs with many small fields.
func checkLargeIDs(ctx context.Context, tx pgx.Tx, schema string, c *Collection, docs []*types.Document) error {
	for _, doc := range docs {
		id, err := doc.Get("_id")
		if err != nil {
			return err
		}
		switch v := id.(type) {
		case types.ObjectID, int32, int64, float64:
			continue
		case string:
			if len(v) <= 2048 {
				continue
			}
		default:
			raw, err := sjson.MarshalSingleValue(id)
			if err != nil {
				return err
			}
			if len(raw) <= 256 {
				continue
			}
		}
		for _, idx := range c.Indexes {
			if idx.Name == backends.DefaultIndexName {
				return ensureLargeIDIndex(ctx, tx, schema, c, idx.PgIndex)
			}
		}
		return fmt.Errorf("missing _id index on %s.%s", schema, c.Name)
	}
	return nil
}

// An exclusion constraint stores fixed-size hash entries and rechecks the
// actual JSONB values on collisions. Replace the physical index under its
// original name, without changing the public index or emitting DDL events.
func ensureLargeIDIndex(ctx context.Context, tx pgx.Tx, schema string, c *Collection, name string) error {
	table := pgx.Identifier{schema, c.TableName}.Sanitize()
	idx := pgx.Identifier{schema, name}.Sanitize()
	upgraded := func() (bool, error) {
		var ready bool
		// Resolve the index by name in the same snapshot as pg_index. A
		// concurrent conversion replaces its OID while keeping the name.
		const q = `SELECT i.indisexclusion FROM pg_catalog.pg_index i
            JOIN pg_catalog.pg_class c ON c.oid=i.indexrelid
            WHERE i.indrelid=$1::regclass AND c.relname=$2`
		err := tx.QueryRow(ctx, q, table, name).Scan(&ready)
		return ready, err
	}
	if ready, err := upgraded(); err != nil || ready {
		return err
	}
	if err := lockDatabaseJournalDDL(ctx, tx, schema); err != nil {
		return err
	}
	if ready, err := upgraded(); err != nil || ready {
		return err
	}
	current := *c
	if err := readCollectionMetadata(ctx, tx, schema, &current); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DROP INDEX "+idx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "ALTER TABLE "+table+" ADD CONSTRAINT "+pgx.Identifier{name}.Sanitize()+" EXCLUDE USING hash (("+IDColumn+") WITH =)"); err != nil {
		return err
	}
	// Existing side tables may still have B-tree indexes on the full owner.
	for _, index := range current.Indexes {
		if !index.hasUniqueKeys() {
			continue
		}
		side := uniqueSparseName(index)
		if _, err := tx.Exec(ctx, "DROP INDEX "+pgx.Identifier{schema, side + "_owner"}.Sanitize()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, ownerIndexSQL(schema, side)); err != nil {
			return err
		}
	}
	return nil
}

func ownerIndexSQL(schema, side string) string {
	return "CREATE INDEX " + pgx.Identifier{side + "_owner"}.Sanitize() + " ON " + pgx.Identifier{schema, side}.Sanitize() + " USING hash (owner)"
}
