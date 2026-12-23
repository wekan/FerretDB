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
	"crypto/sha256"
	"fmt"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
)

func vectorPrefix(owner string) string {
	digest := sha256.Sum256([]byte(owner))
	return fmt.Sprintf("%sv_%x_", backends.ReservedPrefix, digest[:12])
}

// VectorTableName binds a physical index to its collection incarnation.
func VectorTableName(owner, id string) string {
	digest := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%s%x", vectorPrefix(owner), digest[:12])
}

// Dropping the source removes its triggers. Remove both side tables for
// every generation, including detached collections and interrupted builds.
func dropVectorTables(ctx context.Context, p *fsql.DB, dbName, owner string) error {
	rows, err := p.QueryContext(ctx, "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_COMMENT='FerretDB vector' AND TABLE_NAME REGEXP ?", dbName, "^"+vectorPrefix(owner)+"[0-9a-f]{24}(_q)?$")
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := p.ExecContext(ctx, "DROP TABLE IF EXISTS "+QuoteIdent(dbName)+"."+QuoteIdent(name)); err != nil {
			return err
		}
	}
	return nil
}
