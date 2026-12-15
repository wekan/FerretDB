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
	"log/slog"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

const detachedCollectionsTable = backends.ReservedPrefix + "detached_collections"

func physicalTableExists(ctx context.Context, p *fsql.DB, dbName, table string) (bool, error) {
	var exists bool
	err := p.QueryRowContext(ctx,
		"SELECT EXISTS(SELECT 1 FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?)",
		dbName, table,
	).Scan(&exists)
	return exists, err
}

func ensureDetachedCollections(ctx context.Context, p *fsql.DB, dbName string) error {
	q := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s.%s (table_name VARCHAR(64) CHARACTER SET ascii PRIMARY KEY, metadata JSON)",
		QuoteIdent(dbName), QuoteIdent(detachedCollectionsTable))
	_, err := p.ExecContext(ctx, q)
	return err
}

func queueDetachedCollection(ctx context.Context, tx *fsql.Tx, dbName string, target *Collection) error {
	q := fmt.Sprintf("INSERT INTO %s.%s (table_name, metadata) VALUES (?, ?)",
		QuoteIdent(dbName), QuoteIdent(detachedCollectionsTable))
	_, err := tx.ExecContext(ctx, q, target.TableName, target)
	return err
}

// retryDetachedCollections runs after commit and on registry initialization.
// A completed queue row reserves its physical name, so delayed cleanup cannot
// drop a different collection that reuses the name.
func (r *Registry) retryDetachedCollections(ctx context.Context, p *fsql.DB, dbName string) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := r.cleanDetachedCollections(cleanup, p, dbName); err != nil {
		r.l.WarnContext(cleanup, "Failed to clean up replaced collection tables", slog.Any("error", err))
	}
}

func (r *Registry) cleanDetachedCollections(ctx context.Context, p *fsql.DB, dbName string) error {
	exists, err := physicalTableExists(ctx, p, dbName, detachedCollectionsTable)
	if err != nil || !exists {
		return err
	}
	table := QuoteIdent(dbName) + "." + QuoteIdent(detachedCollectionsTable)
	rows, err := p.QueryContext(ctx, "SELECT table_name, metadata FROM "+table+" WHERE metadata IS NOT NULL")
	if err != nil {
		return err
	}
	defer rows.Close()

	var detached []Collection
	for rows.Next() {
		var name string
		var collection Collection
		if err := rows.Scan(&name, &collection); err != nil {
			return err
		}
		if collection.TableName != name {
			return fmt.Errorf("detached table %q does not match its queued metadata", name)
		}
		detached = append(detached, collection)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range detached {
		collection := &detached[i]
		for _, live := range r.colls[dbName] {
			if live.TableName == collection.TableName {
				return fmt.Errorf("detached table %q is still registered", collection.TableName)
			}
		}
		if err := r.dropCollectionTables(ctx, p, dbName, collection); err != nil {
			return err
		}
		if _, err := p.ExecContext(ctx, "UPDATE "+table+" SET metadata = NULL WHERE table_name = ?", collection.TableName); err != nil {
			return err
		}
	}
	return nil
}
