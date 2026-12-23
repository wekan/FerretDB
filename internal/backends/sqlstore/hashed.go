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
func (c *collection) readIndex(ctx context.Context, plan *readPlan, hint any, filter, sparseFilter, min, max *types.Document, ordered bool) (backends.IndexInfo, *indexbounds.Bounds, error) {
	bounded := min.Len() != 0 || max.Len() != 0
	if hint == nil {
		if bounded {
			return backends.IndexInfo{}, nil, backends.ErrIndexBoundsHintRequired
		}
		index, err := c.preferredReadIndex(ctx, plan, cmp.Or(sparseFilter, filter), filter)
		return index, nil, err
	}
	result, err := c.listIndexesForPlan(ctx, nil, plan)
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
func hashCandidateFilter(index backends.IndexInfo, filter *types.Document) *types.Document {
	projected := types.MakeDocument(len(index.Key))
	for _, key := range index.Key {
		values := backends.HashedEqualityValues(filter, key.Field)
		if len(values) == 0 {
			return nil
		}
		members := must.NotFail(types.NewArray(values...))
		projected.Set(key.Field, must.NotFail(types.NewDocument("$in", members)))
		if key.Hashed {
			break
		}
	}
	return projected
}

func hashCandidatePrefix(index backends.IndexInfo, filter *types.Document) (*types.Document, bool) {
	projected := hashCandidateFilter(index, filter)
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

// A coverage marker distinguishes compound entries from legacy rows that
// only have the hash. Both keys are maintained in the document transaction.
var compoundHashCoverage = sha256.Sum256([]byte("ferretdb compound hash coverage v1"))

// Unsupported prefix types must remain eligible for hash-only lookups.
// Record that we examined them so startup can skip them until rewritten.
var compoundHashFallback = sha256.Sum256([]byte("ferretdb compound hash fallback v1"))

func (index equalityIndex) hasHashPrefix() bool {
	return len(index.hashedKeys) > 1 && !index.hashedKeys[0].Hashed
}

func extendHashTuple(prefix [32]byte, component []byte) [32]byte {
	var pair [64]byte
	copy(pair[:], prefix[:])
	copy(pair[32:], component)
	return sha256.Sum256(pair[:])
}

func hashPrefixKey(value any) ([]byte, error) {
	switch v := value.(type) {
	case nil, types.NullType:
		return documentKey(types.Null)
	case types.Symbol:
		return equalityValueKey(string(v))
	case types.Binary, types.Timestamp, types.JavaScript, types.MinKeyType, types.MaxKeyType, types.DBPointer:
		return documentKey(v)
	default:
		return equalityValueKey(value)
	}
}

func (index equalityIndex) compoundHashKey(doc *types.Document, hash int64) ([]byte, error) {
	prefix := compoundHashCoverage
	for i, key := range index.hashedKeys {
		if key.Hashed {
			if i == 0 {
				return nil, nil
			}
			tuple := extendHashTuple(prefix, sqlHashedValueKey(hash))
			return tuple[:], nil
		}
		value, err := backends.HashedIndexPathValue(doc, strings.Split(key.Field, "."))
		if err != nil {
			return nil, err
		}
		part, err := hashPrefixKey(value)
		if err != nil || part == nil {
			return nil, err
		}
		prefix = extendHashTuple(prefix, part)
	}
	return nil, nil
}

// Bound the product before allocating it. An unsupported operand or an
// oversized branch falls back to the original hash-only lookup for all rows.
func compoundHashCandidates(index backends.IndexInfo, filter *types.Document, limit int) [][]byte {
	if limit <= 0 || len(index.Key) < 2 || index.Key[0].Hashed {
		return nil
	}
	branches := backends.HashBranches(filter, limit)
	var keys [][]byte
	for _, branch := range branches {
		part := compoundHashProduct(index, branch, limit-len(keys))
		if len(part) == 0 {
			return nil
		}
		keys = append(keys, part...)
	}
	return keys
}

func compoundHashProduct(index backends.IndexInfo, filter *types.Document, limit int) [][]byte {
	prefixes := [][32]byte{compoundHashCoverage}
	for _, key := range index.Key {
		values := backends.HashedEqualityValues(filter, key.Field)
		if key.Hashed {
			values = backends.ScalarEqualityHashes(values)
		}
		if len(values) == 0 || len(values) > limit/len(prefixes) {
			return nil
		}
		next := make([][32]byte, 0, len(values)*len(prefixes))
		for _, value := range values {
			var part []byte
			if key.Hashed {
				part = sqlHashedValueKey(value.(int64))
			} else {
				var err error
				part, err = hashPrefixKey(value)
				if err != nil || part == nil {
					return nil
				}
			}
			for _, prefix := range prefixes {
				next = append(next, extendHashTuple(prefix, part))
			}
		}
		if key.Hashed {
			keys := make([][]byte, len(next))
			for i := range next {
				keys[i] = next[i][:]
			}
			return keys
		}
		prefixes = next
	}
	return nil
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
	marker := hashedFieldMarker(hashIndex.field)
	query, args = c.equalityCandidateSQLForIndex(query, args, marker, keys, hashIndex.key, nil)
	if tuples := compoundHashCandidates(index, filter, 32-len(args)-3); len(tuples) > 0 {
		return c.equalityCandidateSQLForIndex(query, args, marker, tuples, hashIndex.key, [][]byte{compoundHashCoverage[:]})
	}
	return query, args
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

// Use the same missing-key predicate for the startup probe and the
// locked page scan. A range key and a compound key can be missing independently.
func (d Dialect) missingHashKeys(args []any, key []byte, compound bool) (string, []any) {
	n := len(args)
	p := d.bind
	args = append(args, key)
	if compound {
		return " AND NOT EXISTS (SELECT 1 FROM ferret_equality_keys e WHERE e.collection_id=d.collection_id" +
				" AND e.index_key=" + p(n+1) + " AND e.document_key=d.document_key AND e.value_key IN (" + p(n+2) + "," + p(n+3) + "))",
			append(args, compoundHashCoverage[:], compoundHashFallback[:])
	}
	return " AND NOT EXISTS (SELECT 1 FROM ferret_hash_ranges h WHERE h.collection_id = d.collection_id" +
		" AND h.index_key = " + p(n+1) + " AND h.document_key = d.document_key)", args
}

func (d Dialect) missingHashRows(ctx context.Context, db *sql.DB, id int64, key []byte, compound bool) (bool, error) {
	predicate, args := d.missingHashKeys([]any{id}, key, compound)
	probe := "SELECT d.record_id FROM ferret_documents d WHERE d.collection_id = " + d.bind(1) + predicate + " ORDER BY d.record_id" + d.limitRows("1")
	var recordID int64
	err := db.QueryRowContext(ctx, probe, args...).Scan(&recordID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// backfillIndexes repairs comparison keys, planner markers, geospatial
// history and hash keys before serving requests. Each collection's write
// lock keeps the backfill atomic with concurrent updates.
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
		compound     bool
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
				id, key[:], geo, repairMarker, collation, len(index.Key) > 1 && !index.Key[0].Hashed,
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
	for _, entry := range pending {
		if !entry.geo && !entry.repairMarker && !entry.collation {
			missing, err := d.missingHashRows(ctx, db, entry.id, entry.key, false)
			if err == nil && !missing && entry.compound {
				missing, err = d.missingHashRows(ctx, db, entry.id, entry.key, true)
			}
			if err != nil {
				return err
			}
			if !missing {
				continue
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
				return c.rebuildCollation(ctx, tx, id, entry.key, index, def.UsageID)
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
				return c.backfillGeoHistory(ctx, tx, id, index, def.UsageID)
			}
			if !slices.ContainsFunc(index.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
				return nil
			}
			hashIndex, _ := hashedEqualityIndex(entry.key, index)
			if err := c.backfillHashIndex(ctx, tx, id, hashIndex, false); err != nil {
				return err
			}
			if hashIndex.hasHashPrefix() {
				return c.backfillHashIndex(ctx, tx, id, hashIndex, true)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("backfill index for %s.%s: %w", c.database, c.name, err)
		}
	}
	return nil
}

func (c *collection) backfillHashIndex(ctx context.Context, tx *sql.Tx, id int64, index equalityIndex, compound bool) error {
	var after int64
	for {
		page, err := c.indexPage(ctx, tx, id, after, index.key, compound)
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
			if compound {
				if err := c.putCompoundHash(ctx, tx, id, index, row.key, doc, hash); err != nil {
					return err
				}
			} else if err := c.putHashRange(ctx, tx, id, index.key, row.key, hash); err != nil {
				return err
			}
		}
		after = page[len(page)-1].recordID
	}
}

// Rows from older writers lack this marker and must reach the BSON matcher.
var numericIDCoverage = sha256.Sum256([]byte("ferretdb numeric id coverage v1"))

type hashBranch struct {
	rangeFilter *types.Document
	ordinary    []any
	index       backends.IndexInfo
	filter      *types.Document
}

// Keep branch expansion bounded independently of the SQL binding budget.
func planHashUnion(indexes []backends.IndexInfo, filter *types.Document) []hashBranch {
	if len(indexes) == 0 || filter.Len() == 0 || (!filter.Has("$and") && !filter.Has("$or")) {
		return nil
	}
	branches := backends.HashBranches(filter, 10)
	if len(branches) < 2 {
		return nil
	}
	var result []hashBranch
	usedHash := false
	for _, branch := range branches {
		var best backends.IndexInfo
		for _, index := range indexes {
			if (best.Name == "" || len(index.Key) < len(best.Key) || len(index.Key) == len(best.Key) && index.Name < best.Name) && automaticHashLookup(index, branch) {
				best = index
			}
		}
		if best.Name != "" {
			usedHash = true
			result = append(result, hashBranch{index: best, filter: branch})
			continue
		}
		id := backends.IndexInfo{Name: backends.DefaultIndexName, Key: []backends.IndexKeyPair{{Field: "_id"}}}
		_, values := backends.OrdinaryUnionValues(id, branch)
		if len(values) > 0 {
			best = id
		} else {
			for _, idx := range indexes {
				if _, terms := backends.OrdinaryUnionValues(idx, branch); len(terms) > 0 && (best.Name == "" || idx.Name < best.Name) {
					best, values = idx, terms
				}
			}
		}
		if best.Name == "" {
			var projected *types.Document
			for _, idx := range indexes {
				field, bounds := backends.OrdinaryUnionRange(idx, branch)
				if field == "" || (best.Name != "" && idx.Name >= best.Name) {
					continue
				}
				ops := types.MakeDocument(len(bounds))
				for _, bound := range bounds {
					ops.Set(bound.Operator, bound.Value)
				}
				best = idx
				projected = must.NotFail(types.NewDocument(field, ops))
			}
			if projected != nil {
				result = append(result, hashBranch{index: best, rangeFilter: projected})
				continue
			}
		}
		if best.Name == "" {
			return nil
		}
		result = append(result, hashBranch{index: best, ordinary: values})
	}
	if !usedHash {
		return nil
	}
	return result
}

// describeHashUnion records the actual candidate predicates, excluding
// residual conditions that only run after the union has produced rows.
func describeHashUnion(stats *backends.QueryPlanStats, union []hashBranch) {
	groups := map[string]*types.Array{}
	for _, branch := range union {
		name := branch.index.Name
		if groups[name] == nil {
			stats.IndexesUsed = append(stats.IndexesUsed, name)
			stats.AddIndex(branch.index)
			stats.UnionIndexes = append(stats.UnionIndexes, branch.index)
			groups[name] = types.MakeArray(1)
		}
		bounds := branch.rangeFilter
		switch {
		case len(branch.ordinary) > 0:
			terms := must.NotFail(types.NewArray(branch.ordinary...))
			bounds = must.NotFail(types.NewDocument(branch.index.Key[0].Field, must.NotFail(types.NewDocument("$in", terms))))
		case branch.filter != nil:
			bounds = hashCandidateFilter(branch.index, branch.filter)
		}
		groups[name].Append(bounds)
	}
	for _, idx := range stats.UnionIndexes {
		stats.UnionFilters = append(stats.UnionFilters, must.NotFail(types.NewDocument("$or", groups[idx.Name])))
	}
}

// Reuse the catalog guards for every arm so concurrent index drops
// widen the candidate set instead of losing matches.
func (c *collection) hashUnionSQL(query string, args []any, union []hashBranch) (string, []any) {
	var predicates []string
	bindings := args
	for _, branch := range union {
		if branch.rangeFilter != nil {
			cond, next := c.rangeCandidates("", bindings, branch.rangeFilter, nil)
			if cond == "" {
				return query, args
			}
			predicates = append(predicates, "("+strings.TrimPrefix(cond, " AND ")+")")
			bindings = next
			continue
		}
		if len(branch.ordinary) > 0 {
			keys := make([][]byte, len(branch.ordinary))
			for i, value := range branch.ordinary {
				key, err := equalityValueKey(value)
				if err != nil || key == nil {
					return query, args
				}
				keys[i] = key
			}
			field := branch.index.Key[0].Field
			if field == "_id" {
				var markers []string
				var numeric [][]byte
				for i, key := range keys {
					if backends.NumericUnion(branch.ordinary[i : i+1]) {
						numeric = append(numeric, key)
						continue
					}
					markers = append(markers, c.dialect.bind(len(bindings)+1))
					bindings = append(bindings, key)
				}
				if len(markers) > 0 {
					predicates = append(predicates, "d.document_key IN ("+strings.Join(markers, ",")+")")
				}
				if len(numeric) > 0 {
					// Any hashed arm provides the same canonical ID entries.
					// Its catalog and coverage guards preserve legacy rows and
					// protect a concurrent drop or replacement of that index.
					owner := slices.IndexFunc(union, func(b hashBranch) bool { return b.filter != nil })
					if owner < 0 {
						return query, args
					}
					idx := union[owner].index
					key := sha256.Sum256([]byte(idx.Name))
					hashed, _ := hashedEqualityIndex(key[:], idx)
					cond, next := c.equalityCandidateSQLForIndex("", bindings, hashedFieldMarker(hashed.field), numeric, key[:], [][]byte{numericIDCoverage[:]})
					predicates = append(predicates, strings.TrimPrefix(cond, " AND "))
					bindings = next
				}
			} else {
				indexKey := sha256.Sum256([]byte(branch.index.Name))
				coverage := [][]byte{equalityCoverageKey[:]}
				if backends.NumericUnion(branch.ordinary) {
					coverage = append(coverage, allNumericEqualityCoverageKey[:])
				}
				cond, next := c.equalityCandidateSQLForIndex("", bindings, field, keys, indexKey[:], coverage)
				predicates = append(predicates, strings.TrimPrefix(cond, " AND "))
				bindings = next
			}
			if len(bindings) > 32 {
				return query, args
			}
			continue
		}
		cond, next := c.hashLookupCandidates("", bindings, branch.index, branch.filter)
		if len(next) == len(bindings) {
			return query, args
		}
		bindings = next
		predicates = append(predicates, "("+strings.TrimPrefix(cond, " AND ")+")")
	}
	return query + " AND (" + strings.Join(predicates, " OR ") + ")", bindings
}
