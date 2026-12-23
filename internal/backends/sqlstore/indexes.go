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
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
)

type indexDefinition struct {
	// UsageID changes on creation and collMod. Keep it out of the public
	// specification and index option comparisons.
	UsageID    string `json:",omitempty"`
	GeoHistory bool   `json:",omitempty"`
	backends.IndexInfo
	Collation               []byte
	PartialFilterExpression []byte
}

func marshalIndex(index backends.IndexInfo) ([]byte, error) {
	return marshalIndexVersion(index, "")
}

func marshalIndexVersion(index backends.IndexInfo, version string) ([]byte, error) {
	def := indexDefinition{UsageID: version, IndexInfo: index, GeoHistory: tracksGeoHistory(index)}
	var err error
	if index.Collation != nil {
		def.Collation, err = sjson.Marshal(index.Collation)
		if err != nil {
			return nil, err
		}
	}
	if index.PartialFilterExpression != nil {
		def.PartialFilterExpression, err = sjson.Marshal(index.PartialFilterExpression)
		if err != nil {
			return nil, err
		}
	}
	def.IndexInfo.Collation = nil
	def.IndexInfo.PartialFilterExpression = nil
	return json.Marshal(def)
}

func unmarshalIndex(raw []byte) (backends.IndexInfo, error) {
	def, err := decodeIndex(raw)
	return def.IndexInfo, err
}

func decodeIndex(raw []byte) (indexDefinition, error) {
	var def indexDefinition
	if err := json.Unmarshal(raw, &def); err != nil {
		return indexDefinition{}, err
	}
	var err error
	if len(def.Collation) > 0 {
		def.IndexInfo.Collation, err = sjson.Unmarshal(def.Collation)
		if err != nil {
			return indexDefinition{}, err
		}
	}
	if len(def.PartialFilterExpression) > 0 {
		def.IndexInfo.PartialFilterExpression, err = sjson.Unmarshal(def.PartialFilterExpression)
	}
	return def, err
}

// SupportsPlanarIndexes reports that 2d index metadata is persisted.
func (c *collection) SupportsPlanarIndexes() bool { return true }

func (c *collection) ListIndexes(ctx context.Context, params *backends.ListIndexesParams) (*backends.ListIndexesResult, error) {
	return c.listIndexesForPlan(ctx, params, nil)
}

func (c *collection) listIndexesForPlan(ctx context.Context, params *backends.ListIndexesParams, plan *readPlan) (*backends.ListIndexesResult, error) {
	indexes, options, err := c.readIndexCatalog(ctx, plan, false)
	if err != nil {
		return nil, err
	}
	return &backends.ListIndexesResult{Indexes: visibleIndexInfo(indexes, params), TextIndexMetadata: true, Validation: options.Validation}, nil
}

// Read the collection UUID and index versions together. A separate name lookup
// can resolve to a different collection after a concurrent rename or drop.
// Keep a row for collections with only the implicit document key.
func (c *collection) readIndexCatalog(ctx context.Context, plan *readPlan, equalityOnly bool) ([]backends.IndexInfo, collectionOptions, error) {
	var options collectionOptions
	p := c.dialect.bind
	q := "SELECT c.options, i.definition FROM ferret_collections c LEFT JOIN ferret_indexes i ON i.collection_id=c.collection_id"
	if equalityOnly {
		q += " AND i.equality_field IS NOT NULL"
	}
	q += " WHERE c.database_name=" + p(1) + " AND c.collection_name=" + p(2)
	rows, err := c.db.QueryContext(ctx, q, []byte(c.database), []byte(c.name))
	if err != nil {
		return nil, options, err
	}
	defer rows.Close()
	var indexes []backends.IndexInfo
	found := false
	for rows.Next() {
		var raw, definition []byte
		if err := rows.Scan(&raw, &definition); err != nil {
			return nil, options, err
		}
		if !found {
			if err := json.Unmarshal(raw, &options); err != nil {
				return nil, options, err
			}
			plan.identify(backends.DefaultIndexName, options.UUID)
			found = true
		}
		if definition == nil {
			continue
		}
		def, err := decodeIndex(definition)
		if err != nil {
			return nil, options, err
		}
		plan.identify(def.Name, def.UsageID)
		indexes = append(indexes, def.IndexInfo)
	}
	if err := rows.Err(); err != nil {
		return nil, options, err
	}
	if !found && !equalityOnly {
		return nil, options, backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	return indexes, options, nil
}

func visibleIndexInfo(indexes []backends.IndexInfo, params *backends.ListIndexesParams) []backends.IndexInfo {
	if params == nil || !params.CatalogOrder {
		for i := range indexes {
			indexes[i].CatalogOrder = 0
		}
	}
	if params == nil || !params.GeoHistory {
		for i := range indexes {
			indexes[i].GeoPrefixMultikey = false
		}
	}
	indexes = append(indexes, backends.IndexInfo{
		Name: backends.DefaultIndexName, Key: []backends.IndexKeyPair{{Field: "_id"}}, Unique: true,
	})
	slices.SortFunc(indexes, func(a, b backends.IndexInfo) int { return strings.Compare(a.Name, b.Name) })
	return indexes
}

func (c catalog) indexDefinitions(ctx context.Context, id int64) ([]backends.IndexInfo, error) {
	rows, err := c.db.QueryContext(ctx,
		"SELECT definition FROM ferret_indexes WHERE collection_id = "+c.dialect.bind(1), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var indexes []backends.IndexInfo
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		def, err := decodeIndex(raw)
		if err != nil {
			return nil, err
		}
		indexes = append(indexes, def.IndexInfo)
	}
	return indexes, rows.Err()
}

func (c *collection) CreateIndexes(ctx context.Context, params *backends.CreateIndexesParams) (*backends.CreateIndexesResult, error) {
	var created []string
	create := func(tx *sql.Tx, id int64) error {
		created = nil
		p := c.dialect.bind
		query := "INSERT INTO ferret_indexes (collection_id, index_key, equality_field, definition) VALUES (" +
			p(1) + ", " + p(2) + ", " + p(3) + ", " + p(4) + ")"
		definitions, err := (catalog{db: tx, dialect: c.dialect}).indexDefinitions(ctx, id)
		if err != nil {
			return err
		}
		var last int64
		for _, def := range definitions {
			last = max(last, def.CatalogOrder)
		}
		for _, index := range params.Indexes {
			if index.Name == backends.DefaultIndexName {
				continue
			}
			index.GeoPrefixMultikey = false
			index.CatalogOrder = 0
			raw, err := marshalIndex(index)
			if err != nil {
				return err
			}
			key := sha256.Sum256([]byte(index.Name))
			var existing []byte
			err = tx.QueryRowContext(ctx,
				"SELECT definition FROM ferret_indexes WHERE collection_id = "+p(1)+" AND index_key = "+p(2),
				id, key[:],
			).Scan(&existing)
			// Compare definitions independently of history and older catalog encodings.
			if err == nil && !bytes.Equal(existing, raw) {
				stored, decodeErr := unmarshalIndex(existing)
				if decodeErr != nil {
					return decodeErr
				}
				stored.GeoPrefixMultikey = false
				stored.ConvertedUnique = false
				stored.PartialKeys = false
				stored.CollationKeyVersion = ""
				stored.CatalogOrder = 0
				existing, decodeErr = marshalIndex(stored)
				if decodeErr != nil {
					return decodeErr
				}
			}
			switch {
			case err == nil && bytes.Equal(existing, raw):
				continue
			case err == nil:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrIndexOptionsConflict,
					fmt.Sprintf("index %q already exists with different options", index.Name))
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
			ordinary := !slices.ContainsFunc(index.Key, func(k backends.IndexKeyPair) bool { return k.Text || k.Plane2D || k.Sphere2D || k.Hashed })
			if ordinary && index.PartialFilterExpression != nil {
				if err := common.ValidatePartialFilter(nil, index.PartialFilterExpression); err != nil {
					return err
				}
				index.PartialKeys = index.Collation == nil
			}
			// ConvertedUnique marks complete BSON tuple storage. Older definitions
			// without this flag retain their original scalar constraints until rebuilt.
			index.ConvertedUnique = ordinary && index.Unique && !index.Sparse
			if index.Collation != nil && (index.Unique || ordinarySparse(index)) {
				if !ordinary {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "collated uniqueness requires a B-tree index")
				}
				index.CollationKeyVersion = indexcollation.CollationKeyVersion
				index.ConvertedUnique = index.Unique
			}
			last++
			index.CatalogOrder = last
			created = append(created, index.Name)
			usageID := uuid.NewString()
			raw, err = marshalIndexVersion(index, usageID)
			if err != nil {
				return err
			}
			var indexes documentIndexes
			if err := indexes.addGeoHistory(index, usageID); err != nil {
				return err
			}
			if err := indexes.addIndexKeys(key[:], index); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, query, id, key[:], plannerField(index), c.dialect.binaryValue(raw)); err != nil {
				return err
			}
			if paths := indexbounds.ValidationPaths(index); len(paths) != 0 {
				indexes.validation = [][][]string{paths}
			}
			if indexes.empty() {
				continue
			}
			if err := c.backfillIndex(ctx, tx, id, indexes); err != nil {
				if isUniqueViolation(err) {
					return handlererrors.NewCommandErrorMsg(handlererrors.ErrDuplicateKeyInsert,
						fmt.Sprintf("E11000 duplicate key error collection: %s.%s index: %s", c.database, c.name, index.Name))
				}
				return err
			}
		}
		return nil
	}
	err := c.writeDocuments(ctx, true, create)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionAlreadyExists) {
		err = c.writeDocuments(ctx, true, create)
	}
	if err != nil {
		return nil, err
	}
	c.resetUsage(created, false)
	return new(backends.CreateIndexesResult), nil
}

func (c *collection) DropIndexes(ctx context.Context, params *backends.DropIndexesParams) (*backends.DropIndexesResult, error) {
	err := c.writeDocuments(ctx, false, func(tx *sql.Tx, id int64) error {
		p := c.dialect.bind
		query := "DELETE FROM ferret_indexes WHERE collection_id = " + p(1) + " AND index_key = " + p(2)
		for _, name := range params.Indexes {
			key := sha256.Sum256([]byte(name))
			if c.dialect.explicitCascades() {
				for _, table := range []string{"ferret_hash_ranges", "ferret_unique_keys", "ferret_equality_keys"} {
					if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE collection_id = "+p(1)+" AND index_key = "+p(2), id, key[:]); err != nil {
						return err
					}
				}
			}
			if _, err := tx.ExecContext(ctx, query, id, key[:]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.resetUsage(params.Indexes, true)
	return new(backends.DropIndexesResult), nil
}

// indexSizes estimates bytes attributable to each logical index. The SQL
// engines share physical tables across collections, so per-index page
// allocation cannot be attributed directly to a logical collection.
func (c *collection) indexSizes(ctx context.Context, id, documents int64) ([]backends.IndexSize, error) {
	p := c.dialect.bind
	keyCounts := func(table string, bind int) string {
		return "SELECT collection_id, index_key, " + c.dialect.countRows() + " AS key_count FROM " + table +
			" WHERE collection_id = " + p(bind) + " GROUP BY collection_id, index_key"
	}
	query := "SELECT i.definition, COALESCE(u.key_count, 0) + COALESCE(e.key_count, 0) FROM ferret_indexes i" +
		" LEFT JOIN (" + keyCounts("ferret_unique_keys", 1) + ") u ON i.collection_id = u.collection_id AND i.index_key = u.index_key" +
		" LEFT JOIN (" + keyCounts("ferret_equality_keys", 2) + ") e ON i.collection_id = e.collection_id AND i.index_key = e.index_key" +
		" WHERE i.collection_id = " + p(3)
	rows, err := c.db.QueryContext(ctx, query, id, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Each stored primary key contains the collection ID, the SHA-256 key
	// and the row identifier.
	result := []backends.IndexSize{{Name: backends.DefaultIndexName, Size: estimatedIndexPages(documents * (8 + 32 + 8))}}
	for rows.Next() {
		var raw []byte
		var keys int64
		if err := rows.Scan(&raw, &keys); err != nil {
			return nil, err
		}
		index, err := unmarshalIndex(raw)
		if err != nil {
			return nil, err
		}
		// Each secondary key stores the collection ID and three hashes.
		size := int64(len(raw)) + keys*(8+3*32)
		result = append(result, backends.IndexSize{Name: index.Name, Size: estimatedIndexPages(size)})
	}
	slices.SortFunc(result, func(a, b backends.IndexSize) int { return strings.Compare(a.Name, b.Name) })
	return result, rows.Err()
}

// estimatedIndexPages expresses each logical index's footprint in 8 KiB page
// equivalents. The underlying SQL indexes share pages across collections.
func estimatedIndexPages(bytes int64) int64 {
	const page = 8 * 1024
	return (bytes + page - 1) / page * page
}

// plannerField is used only for candidate selection. Hidden indexes still receive keys.
func plannerField(index backends.IndexInfo) []byte {
	if index.Hidden || index.Collation != nil {
		return nil
	}
	if storedMembership(index) {
		return membershipMarker(index)
	}
	if hashed, ok := hashedEqualityIndex(nil, index); ok {
		return []byte(hashedFieldMarker(hashed.field))
	}
	if field := equalityField(index); field != "" {
		return []byte(field)
	}
	return nil
}
