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
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/backends/indexcollation"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// The marker cannot collide with an ordinary equality index field and fits
// the SQL catalog even when the indexed BSON path is long.
func hashedFieldMarker(field string) string {
	return fmt.Sprintf("$hashed:%x", sha256.Sum256([]byte(field)))
}

// SupportsHashedIndexes reports that the SQL catalog stores hashed index keys.
func (c *collection) SupportsHashedIndexes() bool { return true }

func hashedEqualityIndex(nameKey []byte, index backends.IndexInfo) (equalityIndex, bool) {
	for _, key := range index.Key {
		if key.Hashed {
			return equalityIndex{key: nameKey, field: key.Field, hashedKeys: index.Key}, true
		}
	}
	return equalityIndex{}, false
}

func (i equalityIndex) hashedValue(doc *types.Document) (int64, error) {
	var hashed any
	for _, key := range i.hashedKeys {
		value, err := backends.HashedIndexPathValue(doc, strings.Split(key.Field, "."))
		if err != nil {
			return 0, err
		}
		if key.Hashed {
			hashed = value
		}
	}
	return bson.HashedIndexKey(hashed)
}

// Encode the BSON hash in the same fixed-width key format the equality catalog
// uses on all SQL dialects, including columns with fixed-length binary padding.
func sqlHashedValueKey(hash int64) []byte {
	var raw [8]byte
	binary.LittleEndian.PutUint64(raw[:], uint64(hash))
	key := sha256.Sum256(raw[:])
	return key[:]
}

func (c *collection) hashedFilterCandidates(query string, args []any, filter *types.Document) (string, []any) {
	var fields []string
	collectHashedFields(filter, make(map[string]bool), &fields)
	for _, field := range fields {
		if len(args) >= 32 {
			break
		}
		hashes := backends.ScalarEqualityHashes(backends.HashedEqualityValues(filter, field))
		if len(hashes) == 0 || len(args)+len(hashes)+1 > 32 {
			continue
		}
		keys := make([][]byte, 0, len(hashes))
		for _, hash := range hashes {
			keys = append(keys, sqlHashedValueKey(hash.(int64)))
		}
		query, args = c.equalityCandidateSQL(query, args, hashedFieldMarker(field), keys)
	}
	return query, args
}

// collectHashedFields visits positive query branches only. The operand
// extractor then proves that each candidate field is necessary for a match.
func collectHashedFields(filter *types.Document, seen map[string]bool, fields *[]string) {
	for _, key := range filter.Keys() {
		if !strings.HasPrefix(key, "$") {
			if !seen[key] {
				seen[key] = true
				*fields = append(*fields, key)
			}
			continue
		}
		if key != "$and" && key != "$or" {
			continue
		}
		branches, ok := must.NotFail(filter.Get(key)).(*types.Array)
		if !ok {
			continue
		}
		for i := 0; i < branches.Len(); i++ {
			if branch, ok := must.NotFail(branches.Get(i)).(*types.Document); ok {
				collectHashedFields(branch, seen, fields)
			}
		}
	}
}

// readIndex resolves explicit hints or selects a membership or hash index.
func (c *collection) readIndex(ctx context.Context, hint any, filter, sparseFilter, min, max *types.Document, ordered bool) (backends.IndexInfo, *indexbounds.Bounds, error) {
	bounded := min.Len() != 0 || max.Len() != 0
	if hint == nil {
		if bounded {
			return backends.IndexInfo{}, nil, backends.ErrIndexBoundsHintRequired
		}
		index, err := c.preferredReadIndex(ctx, cmp.Or(sparseFilter, filter), filter)
		return index, nil, err
	}
	result, err := c.ListIndexes(ctx, nil)
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) {
		return backends.IndexInfo{}, nil, nil
	}
	if err != nil {
		return backends.IndexInfo{}, nil, err
	}
	var match backends.IndexInfo
	for _, index := range result.Indexes {
		if index.Hidden || !indexHintMatches(hint, index) {
			continue
		}
		if match.Name != "" {
			return backends.IndexInfo{}, nil, backends.ErrIndexHintAmbiguous
		}
		match = index
	}
	if match.Name == "" {
		return backends.IndexInfo{}, nil, backends.ErrIndexHintNotFound
	}
	if ordinarySparse(match) {
		bounds, err := indexcollation.Bounds(match, min, max, true)
		if err != nil {
			return backends.IndexInfo{}, nil, err
		}
		bounds.SetSparse()
		return match, bounds, nil
	}
	if !slices.ContainsFunc(match.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
		if match.TextOptions != nil ||
			slices.ContainsFunc(match.Key, func(key backends.IndexKeyPair) bool { return key.Text || key.Plane2D || key.Sphere2D }) {
			return backends.IndexInfo{}, nil, backends.ErrIndexHintUnsupported
		}
	}
	bounds, err := indexcollation.Bounds(match, min, max, ordered || match.PartialFilterExpression != nil)
	return match, bounds, err
}

func indexHintMatches(hint any, index backends.IndexInfo) bool {
	switch hint := hint.(type) {
	case string:
		return hint == index.Name
	case *types.Document:
		if hint.Len() != len(index.Key) {
			return false
		}
		for i, field := range hint.Keys() {
			key := index.Key[i]
			if key.Field != field || key.Plane2D || key.Sphere2D {
				return false
			}
			var want any = int32(1)
			if key.Hashed {
				want = "hashed"
			} else if key.Descending {
				want = int32(-1)
			}
			if types.CompareForAggregation(must.NotFail(hint.Get(field)), want) != types.Equal {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// Project a necessary condition for each component independently. A
// disjunction can admit extra combinations, so retain the original BSON
// filter for branch correlation and collision checks in the handler.
func hashCandidatePrefix(index backends.IndexInfo, filter *types.Document) (*types.Document, bool) {
	projected := types.MakeDocument(len(index.Key))
	for _, key := range index.Key {
		values := backends.HashedEqualityValues(filter, key.Field)
		if len(values) == 0 {
			return nil, false
		}
		members := must.NotFail(types.NewArray(values...))
		projected.Set(key.Field, must.NotFail(types.NewDocument("$in", members)))
		if key.Hashed {
			break
		}
	}
	lookup := backends.QueryParams{Filter: projected}
	return lookup.HashedLookupPrefix(index)
}

// automaticHashLookup requires a full equality prefix and enough SQL
// bindings for the namespace, field marker, index name and all buckets.
// Use only the filter eligible for pushdown, never the wider sparse filter.
func automaticHashLookup(index backends.IndexInfo, filter *types.Document) bool {
	hash, ok := hashedEqualityIndex(nil, index)
	if !ok || filter.Len() == 0 {
		return false
	}
	if _, ok := hashCandidatePrefix(index, filter); !ok {
		return false
	}
	return len(lookupHashes(filter, hash.field, 2)) > 0
}

// Reserve two bindings for the field marker and index name after the
// existing namespace parameters. Numeric operands may need two hashes.
func lookupHashes(filter *types.Document, field string, bound int) []any {
	hashes := backends.ScalarEqualityHashes(backends.HashedEqualityValues(filter, field))
	if bound+len(hashes)+2 > 32 {
		return nil
	}
	return hashes
}

func (c *collection) hashLookupCandidates(query string, args []any, index backends.IndexInfo, filter *types.Document) (string, []any) {
	key := sha256.Sum256([]byte(index.Name))
	hashIndex, ok := hashedEqualityIndex(key[:], index)
	if !ok {
		return query, args
	}
	hashes := lookupHashes(filter, hashIndex.field, len(args))
	if len(hashes) == 0 {
		return query, args
	}
	keys := make([][]byte, len(hashes))
	for i, hash := range hashes {
		keys[i] = sqlHashedValueKey(hash.(int64))
	}
	return c.equalityCandidateSQLForIndex(query, args, hashedFieldMarker(hashIndex.field), keys, hashIndex.key, nil)
}

// hintedHashRange includes rows with no ordered key yet. Pre-upgrade rows
// remain eligible until rewritten, and the BSON iterator checks the full tuple.
func (c *collection) hintedHashRange(query string, args []any, index backends.IndexInfo, bounds *indexbounds.Bounds) (string, []any) {
	if len(index.Key) == 0 || ordinarySparse(index) {
		return query, args
	}
	p := c.dialect.bind
	var placeholders int
	condition, values := bounds.HashedSeek("h.hash_value", func() string {
		placeholders++
		return p(len(args) + 1 + placeholders)
	})
	if condition == "" {
		return query, args
	}
	key := sha256.Sum256([]byte(index.Name))
	prefix := " h.collection_id = d.collection_id AND h.index_key = "
	query += " AND (d.document_key IN (SELECT h.document_key FROM ferret_hash_ranges h WHERE" +
		prefix + p(len(args)+1) + " AND " + condition + ")" +
		" OR NOT EXISTS (SELECT 1 FROM ferret_hash_ranges h WHERE" +
		prefix + p(len(args)+len(values)+2) + " AND h.document_key = d.document_key))"
	args = append(args, key[:])
	args = append(args, values...)
	return query, append(args, key[:])
}

func (c *collection) putHashRange(ctx context.Context, tx *sql.Tx, id int64, index, document []byte, hash int64) error {
	p := c.dialect.bind
	query := "INSERT INTO ferret_hash_ranges (collection_id, index_key, document_key, hash_value) VALUES (" +
		p(1) + ", " + p(2) + ", " + p(3) + ", " + p(4) + ")"
	_, err := tx.ExecContext(ctx, query, id, index, document, hash)
	return err
}

func missingHashRangePredicate(marker string) string {
	return " AND NOT EXISTS (SELECT 1 FROM ferret_hash_ranges h WHERE h.collection_id = d.collection_id" +
		" AND h.index_key = " + marker + " AND h.document_key = d.document_key)"
}

// backfillIndexes repairs comparison keys, planner markers, geospatial history and ordered hash keys before serving requests. Each
// collection's write lock keeps the backfill atomic with concurrent updates.
func (d Dialect) backfillIndexes(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "SELECT c.database_name, c.collection_name, c.collection_id, i.definition, i.equality_field"+
		" FROM ferret_indexes i JOIN ferret_collections c ON c.collection_id = i.collection_id")
	if err != nil {
		return err
	}
	defer rows.Close()

	type pendingIndex struct {
		collection   collection
		id           int64
		key          []byte
		geo          bool
		repairMarker bool
		collation    bool
	}
	var pending []pendingIndex
	for rows.Next() {
		var database, name, raw, field []byte
		var id int64
		if err := rows.Scan(&database, &name, &id, &raw, &field); err != nil {
			return err
		}
		def, err := decodeIndex(raw)
		if err != nil {
			return err
		}
		index := def.IndexInfo
		geo := !def.GeoHistory && tracksGeoHistory(index)
		repairMarker := storedMembership(index) && index.Collation == nil && !index.Hidden && len(field) == 0 || index.Hidden && len(field) != 0
		collation := needsCollationRebuild(index)
		if geo || repairMarker || collation || slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
			key := sha256.Sum256([]byte(index.Name))
			pending = append(pending, pendingIndex{
				collection{db: db, dialect: d, database: string(database), name: string(name)},
				id, key[:], geo, repairMarker, collation,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	p := d.bind
	probe := "SELECT d.record_id FROM ferret_documents d WHERE d.collection_id = " + p(1) +
		missingHashRangePredicate(p(2)) + " ORDER BY d.record_id" + d.limitRows("1")
	for _, entry := range pending {
		if !entry.geo && !entry.repairMarker && !entry.collation {
			var recordID int64
			if err := db.QueryRowContext(ctx, probe, entry.id, entry.key).Scan(&recordID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return err
			}
		}
		c := &entry.collection
		if err := c.writeDocuments(ctx, false, func(tx *sql.Tx, id int64) error {
			var raw []byte
			q := "SELECT definition FROM ferret_indexes WHERE collection_id = " + p(1) + " AND index_key = " + p(2)
			if err := tx.QueryRowContext(ctx, q, id, entry.key).Scan(&raw); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil
				}
				return err
			}
			def, err := decodeIndex(raw)
			if err != nil {
				return err
			}
			index := def.IndexInfo
			if needsCollationRebuild(index) {
				return c.rebuildCollation(ctx, tx, id, entry.key, index)
			}
			if entry.repairMarker {
				q := "UPDATE ferret_indexes SET equality_field=" + p(1) + " WHERE collection_id=" + p(2) + " AND index_key=" + p(3)
				if _, err := tx.ExecContext(ctx, q, plannerField(index), id, entry.key); err != nil {
					return err
				}
			}
			if entry.geo {
				if def.GeoHistory || !tracksGeoHistory(index) {
					return nil
				}
				return c.backfillGeoHistory(ctx, tx, id, index)
			}
			if !slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
				return nil
			}
			hashIndex, _ := hashedEqualityIndex(entry.key, index)
			return c.backfillHashIndex(ctx, tx, id, hashIndex)
		}); err != nil {
			return fmt.Errorf("backfill index for %s.%s: %w", c.database, c.name, err)
		}
	}
	return nil
}

func (c *collection) backfillHashIndex(ctx context.Context, tx *sql.Tx, id int64, index equalityIndex) error {
	var after int64
	for {
		page, err := c.indexPage(ctx, tx, id, after, index.key)
		if err != nil || len(page) == 0 {
			return err
		}
		for _, row := range page {
			doc, err := sjson.Unmarshal(row.raw)
			if err != nil {
				return err
			}
			hash, err := index.hashedValue(doc)
			if err != nil {
				return err
			}
			if err := c.putHashRange(ctx, tx, id, index.key, row.key, hash); err != nil {
				return err
			}
		}
		after = page[len(page)-1].recordID
	}
}
