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
	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"slices"
	"strings"
)

func needsGeoHistory(index IndexInfo) bool {
	return index.geoPrefixMultikey == nil && len(index.Key) > 1 && !index.Key[0].Sphere2D && slices.ContainsFunc(index.Key[1:], func(k IndexKeyPair) bool { return k.Sphere2D })
}

// GeoPlannerIndexes includes internal multikey state only for planning.
func (indexes Indexes) GeoPlannerIndexes() []backends.IndexInfo {
	public := indexes.BackendIndexes()
	for _, index := range indexes {
		if index.geoPrefixMultikey == nil || !*index.geoPrefixMultikey {
			continue
		}
		for i := range public {
			if public[i].Name == index.Name {
				public[i].GeoPrefixMultikey = true
				break
			}
		}
	}
	return public
}

func maySetGeoHistory(indexes Indexes, docs []*types.Document) bool {
	for _, index := range indexes {
		if index.geoPrefixMultikey == nil || *index.geoPrefixMultikey {
			continue
		}
		path := strings.Split(index.Key[0].Field, ".")
		for _, doc := range docs {
			if commonpath.TraversesArray(doc, path) {
				return true
			}
		}
	}
	return false
}

// RecordGeoHistory runs after a successful write under the exclusive catalog lock
// when a leading path can expand. Scalar writes leave the catalog unchanged.
func (c *Collection) RecordGeoHistory(ctx context.Context, tx *fsql.Tx, schema string, docs []*types.Document) error {
	changed := false
	for i, index := range c.Indexes {
		if index.geoPrefixMultikey == nil || *index.geoPrefixMultikey {
			continue
		}
		check, err := common.NewGeoExpressionIndex(index.BackendInfo())
		if err != nil {
			return err
		}
		for _, doc := range docs {
			found, err := check.Multikey(doc)
			if err != nil {
				return err
			}
			if found {
				c.Indexes[i].geoPrefixMultikey = &found
				changed = true
				break
			}
		}
	}
	if !changed {
		return nil
	}
	return storeCollectionIndexes(ctx, tx, schema, c)
}

// initializeGeoHistory scans under the same catalog lock as index publication.
// A stored false flag distinguishes a scalar prefix from a legacy index.
func initializeGeoHistory(ctx context.Context, tx *fsql.Tx, schema, table string, indexes Indexes) error {
	for i, index := range indexes {
		if !needsGeoHistory(index) {
			continue
		}
		check, err := common.NewGeoExpressionIndex(index.BackendInfo())
		if err != nil {
			return err
		}
		found, err := scanGeoHistory(ctx, tx, schema, table, check)
		if err != nil {
			return err
		}
		indexes[i].geoPrefixMultikey = &found
	}
	return nil
}

func scanGeoHistory(ctx context.Context, tx *fsql.Tx, schema, table string, check common.GeoExpressionIndex) (bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+DefaultColumn+" FROM "+QuoteIdent(schema)+"."+QuoteIdent(table)+" LOCK IN SHARE MODE")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		doc, err := sjson.Unmarshal(raw)
		if err != nil {
			return false, err
		}
		if found, err := check.Multikey(doc); err != nil || found {
			return found, err
		}
	}
	return false, rows.Err()
}

func upgradeGeoHistory(ctx context.Context, p *fsql.DB, schema string, c *Collection) error {
	if !slices.ContainsFunc(c.Indexes, needsGeoHistory) {
		return nil
	}
	return p.InTransaction(ctx, func(tx *fsql.Tx) error {
		current, err := LockCollectionIndexes(ctx, tx, schema, c.TableName, true)
		if err != nil {
			return err
		}
		if err := initializeGeoHistory(ctx, tx, schema, c.TableName, current.Indexes); err != nil {
			return err
		}
		if err := storeCollectionIndexes(ctx, tx, schema, current); err != nil {
			return err
		}
		c.Indexes = current.Indexes
		return nil
	})
}
