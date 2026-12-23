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

package sqlstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"slices"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common"
)

type geoHistory struct {
	index   backends.IndexInfo
	usageID string
	check   common.GeoExpressionIndex
}

func tracksGeoHistory(index backends.IndexInfo) bool {
	return len(index.Key) > 1 && !index.Key[0].Sphere2D && slices.ContainsFunc(index.Key[1:], func(k backends.IndexKeyPair) bool { return k.Sphere2D })
}

func (indexes *documentIndexes) addGeoHistory(index backends.IndexInfo, usageID string) error {
	if index.GeoPrefixMultikey || !tracksGeoHistory(index) {
		return nil
	}
	check, err := common.NewGeoExpressionIndex(index)
	if err != nil {
		return err
	}
	indexes.geo = append(indexes.geo, geoHistory{index: index, usageID: usageID, check: check})
	return nil
}

// The collection write lock protects both the definition and the document.
func (c *collection) saveGeoHistory(ctx context.Context, tx *sql.Tx, id int64, index backends.IndexInfo, usageID string) error {
	raw, err := marshalIndexVersion(index, usageID)
	if err != nil {
		return err
	}
	key := sha256.Sum256([]byte(index.Name))
	p := c.dialect.bind
	_, err = tx.ExecContext(ctx, "UPDATE ferret_indexes SET definition = "+p(1)+" WHERE collection_id = "+p(2)+" AND index_key = "+p(3), c.dialect.binaryValue(raw), id, key[:])
	return err
}

func (c *collection) backfillGeoHistory(ctx context.Context, tx *sql.Tx, id int64, index backends.IndexInfo, usageID string) error {
	var indexes documentIndexes
	if err := indexes.addGeoHistory(index, usageID); err != nil {
		return err
	}
	if err := c.backfillIndex(ctx, tx, id, indexes); err != nil {
		return err
	}
	// Mark scalar prefixes initialized too, even on an empty collection.
	if len(indexes.geo) > 0 && indexes.geo[0].index.GeoPrefixMultikey {
		return nil
	}
	return c.saveGeoHistory(ctx, tx, id, index, usageID)
}
