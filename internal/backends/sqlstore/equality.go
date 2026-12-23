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
	"encoding/binary"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/types"
)

// maxEqualityFieldBytes matches the equality_field column in both dialects.
const maxEqualityFieldBytes = 940

// equalityCoverageKey marks rows whose scalar keys include BSON Symbols.
// Its input is not a JSON value, so it is distinct from documentKey inputs.
var equalityCoverageKey = sha256.Sum256([]byte("ferretdb equality coverage: bson symbol"))

// numericEqualityCoverageKey marks rows whose scalar keys cover int32 comparisons.
var numericEqualityCoverageKey = sha256.Sum256([]byte("ferretdb equality coverage: int32 numeric"))

// allNumericEqualityCoverageKey marks rows with keys for every BSON number.
var allNumericEqualityCoverageKey = sha256.Sum256([]byte("ferretdb equality coverage: all numeric"))

// dateEqualityCoverageKey marks rows whose scalar keys cover BSON dates.
var dateEqualityCoverageKey = sha256.Sum256([]byte("ferretdb equality coverage: bson date"))

// dateRangeCoverageKey distinguishes rows with ordered date keys from older rows.
var dateRangeCoverageKey = sha256.Sum256([]byte("ferretdb equality coverage: bson date range"))

// dateRangePrefix reserves a band of the fixed-width binary index key space.
var dateRangePrefix = sha256.Sum256([]byte("ferretdb ordered date"))

// Expression ranges compare a whole value. An older index or an array
// expanded into element keys cannot prove that the expression is false.
var expressionRangeCoverageKey = sha256.Sum256([]byte("ferretdb range coverage: whole scalar bson v2"))

// numericRangeCoverageKey distinguishes rows with ordered numeric keys.
var numericRangeCoverageKey = sha256.Sum256([]byte("ferretdb equality coverage: bson numeric range"))

var numericRangePrefix = sha256.Sum256([]byte("ferretdb ordered numeric"))

func rangeKey(key [32]byte, ordered uint64) []byte {
	binary.BigEndian.PutUint64(key[24:], ordered)
	return key[:]
}

func dateRangeKey(ms int64) []byte {
	return rangeKey(dateRangePrefix, uint64(ms)^(uint64(1)<<63))
}

// numericRangeKey uses monotonic binary64 buckets. Conversions can map
// distinct BSON values to the same bucket, so SQL always includes the
// endpoint bucket and the BSON matcher makes the exact comparison.
func numericRangeKey(value any) []byte {
	var approx float64
	switch value := value.(type) {
	case int32:
		approx = float64(value)
	case int64:
		approx = float64(value)
	case float64:
		approx = value
	case types.Decimal128:
		// Correctly rounded, including infinities on overflow and zero on underflow.
		approx, _ = strconv.ParseFloat(value.String(), 64)
	default:
		return nil
	}
	if math.IsNaN(approx) {
		approx = math.Inf(-1)
	} else if approx == 0 {
		approx = 0 // Collapse signed zero.
	}
	bits := math.Float64bits(approx)
	if bits>>63 != 0 {
		return rangeKey(numericRangePrefix, ^bits)
	}
	return rangeKey(numericRangePrefix, bits|(uint64(1)<<63))
}

// The first 16 bytes identify the BSON comparison group. The remaining
// bytes hold a monotonic prefix. Truncation and zero padding can create
// ties, so string endpoint buckets always need the full BSON comparison.
var (
	scalarRangeCoverageKey = sha256.Sum256([]byte("ferretdb range coverage: string symbol objectid bool timestamp"))
	stringRangePrefix      = sha256.Sum256([]byte("ferretdb ordered string"))
	objectIDRangePrefix    = sha256.Sum256([]byte("ferretdb ordered objectid"))
	boolRangePrefix        = sha256.Sum256([]byte("ferretdb ordered bool"))
	timestampRangePrefix   = sha256.Sum256([]byte("ferretdb ordered timestamp"))
)

func orderedRangeKey(value any) (key, coverage []byte) {
	var raw [32]byte
	switch v := value.(type) {
	case time.Time:
		return dateRangeKey(v.UnixMilli()), dateRangeCoverageKey[:]
	case types.Symbol:
		return orderedRangeKey(string(v))
	case string:
		copy(raw[:16], stringRangePrefix[:])
		copy(raw[16:], v)
	case types.ObjectID:
		copy(raw[:16], objectIDRangePrefix[:])
		copy(raw[16:], v[:])
	case bool:
		copy(raw[:16], boolRangePrefix[:])
		if v {
			raw[16] = 1
		}
	case types.Timestamp:
		copy(raw[:16], timestampRangePrefix[:])
		binary.BigEndian.PutUint64(raw[16:], uint64(v))
	default:
		return numericRangeKey(v), numericRangeCoverageKey[:]
	}
	return raw[:], scalarRangeCoverageKey[:]
}

type equalityIndex struct {
	key        []byte
	field      string
	hashedKeys []backends.IndexKeyPair
}

// equalityField returns the leading field for which the index can supply
// candidates. Special indexes retain their usual handler fallback.
func equalityField(index backends.IndexInfo) string {
	if index.PrepareUnique || index.Sparse || len(index.Key) == 0 || index.PartialFilterExpression != nil || index.Collation != nil {
		return ""
	}
	key := index.Key[0]
	if key.Text || key.Sphere2D || key.Plane2D || !isEqualityField(key.Field) {
		return ""
	}
	return key.Field
}

func isEqualityField(field string) bool {
	if field == "" || len(field) > maxEqualityFieldBytes || field == "_id" || strings.HasPrefix(field, "$") {
		return false
	}
	_, err := types.NewPathFromString(field)
	return err == nil
}

func equalityScalar(value any) bool {
	switch value.(type) {
	case string, types.Symbol, types.ObjectID, bool, time.Time, int32, int64, float64, types.Decimal128:
		return true
	default:
		return false
	}
}

// equalityValueKey shares a key across equivalent BSON numeric values.
func equalityValueKey(value any) ([]byte, error) {
	switch value.(type) {
	case int32, int64, float64, types.Decimal128:
		key := sha256.Sum256([]byte("ferretdb numeric equality: " + types.NumericEqualityKey(value)))
		return key[:], nil
	}
	if date, ok := value.(time.Time); ok {
		key := sha256.Sum256([]byte("ferretdb date equality: " + strconv.FormatInt(date.UnixMilli(), 10)))
		return key[:], nil
	}
	if equalityScalar(value) {
		return documentKey(value)
	}
	return nil, nil
}

// equalityValues includes immediate array elements because matching a scalar
// predicate against a field also matches members of that field's array.
func equalityValues(doc *types.Document, field string) ([]any, error) {
	path, err := types.NewPathFromString(field)
	if err != nil {
		return nil, err
	}
	values, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
		FindArrayIndex: true, FindArrayDocuments: true,
	})
	if err != nil {
		return nil, err
	}
	var result []any
	for _, value := range values {
		array, ok := value.(*types.Array)
		if !ok {
			result = append(result, value)
			continue
		}
		for i := range array.Len() {
			element, err := array.Get(i)
			if err != nil {
				return nil, err
			}
			result = append(result, element)
		}
	}
	return result, nil
}

func (c *collection) putCompoundHash(ctx context.Context, tx *sql.Tx, id int64, index equalityIndex, document []byte, doc *types.Document, hash int64) error {
	tuple, err := index.compoundHashKey(doc, hash)
	if err != nil {
		return err
	}
	parts := [][]byte{compoundHashFallback[:]}
	if tuple != nil {
		parts = [][]byte{tuple, compoundHashCoverage[:]}
	}
	p := c.dialect.bind
	query := "INSERT INTO ferret_equality_keys (collection_id,index_key,value_key,document_key) VALUES (" + p(1) + "," + p(2) + "," + p(3) + "," + p(4) + ")"
	for _, part := range parts {
		if _, err := tx.ExecContext(ctx, query, id, index.key, part, document); err != nil {
			return err
		}
	}
	return nil
}

func (c *collection) putEqualityKeys(ctx context.Context, tx *sql.Tx, id int64, document []byte, doc *types.Document, indexes []equalityIndex) error {
	p := c.dialect.bind
	query := "INSERT INTO ferret_equality_keys (collection_id, index_key, value_key, document_key) VALUES (" +
		p(1) + ", " + p(2) + ", " + p(3) + ", " + p(4) + ")"
	for _, index := range indexes {
		if len(index.hashedKeys) != 0 {
			hash, err := index.hashedValue(doc)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, query, id, index.key, sqlHashedValueKey(hash), document); err != nil {
				return err
			}
			// The primary document key preserves SJSON spelling. Record
			// numeric equivalence separately for a mixed _id/hash lookup.
			if _, err := tx.ExecContext(ctx, query, id, index.key, numericIDCoverage[:], document); err != nil {
				return err
			}
			if value, err := doc.Get("_id"); err == nil && backends.NumericUnion([]any{value}) {
				key, err := equalityValueKey(value)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, query, id, index.key, key, document); err != nil {
					return err
				}
			}
			if index.hasHashPrefix() {
				if err := c.putCompoundHash(ctx, tx, id, index, document, doc, hash); err != nil {
					return err
				}
			}
			if err := c.putHashRange(ctx, tx, id, index.key, document, hash); err != nil {
				return err
			}
			continue
		}
		for _, coverage := range [][]byte{equalityCoverageKey[:], allNumericEqualityCoverageKey[:], numericEqualityCoverageKey[:], dateEqualityCoverageKey[:], dateRangeCoverageKey[:], numericRangeCoverageKey[:], scalarRangeCoverageKey[:], bsonRangeCoverageKey[:]} {
			if _, err := tx.ExecContext(ctx, query, id, index.key, coverage, document); err != nil {
				return err
			}
		}
		values, err := equalityValues(doc, index.field)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		put := func(candidate []byte) error {
			if candidate == nil || seen[string(candidate)] {
				return nil
			}
			seen[string(candidate)] = true
			_, err := tx.ExecContext(ctx, query, id, index.key, candidate, document)
			return err
		}
		for _, value := range values {
			key, err := equalityValueKey(value)
			if err != nil {
				return err
			}
			if err := put(key); err != nil {
				return err
			}
			ordered, _ := orderedRangeKey(value)
			if err := put(ordered); err != nil {
				return err
			}
		}
		if !strings.Contains(index.field, ".") {
			if v, err := doc.Get(index.field); err == nil {
				if _, array := v.(*types.Array); !array {
					if err := put(expressionRangeCoverageKey[:]); err != nil {
						return err
					}
				}
			}
		}
		if err := indexbounds.VisitFieldKeys(doc, index.field, func(value any) error {
			return put(bsonRangeKey(value, 0))
		}); err != nil {
			return err
		}
	}
	return nil
}

func (c *collection) removeEqualityKeys(ctx context.Context, tx *sql.Tx, id int64, document []byte) error {
	p := c.dialect.bind
	if _, err := tx.ExecContext(ctx, "DELETE FROM ferret_hash_ranges WHERE collection_id = "+p(1)+" AND document_key = "+p(2), id, document); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM ferret_equality_keys WHERE collection_id = "+p(1)+" AND document_key = "+p(2), id, document)
	return err
}

type documentIndexes struct {
	sparse     []sparseIndex
	geo        []geoHistory
	unique     []uniqueIndex
	equality   []equalityIndex
	validation [][][]string
}

func (i documentIndexes) hasKeys() bool {
	return len(i.sparse) != 0 || len(i.unique) != 0 || len(i.equality) != 0
}

func (i documentIndexes) empty() bool {
	return !i.hasKeys() && len(i.validation) == 0 && len(i.geo) == 0
}

func (c *collection) loadDocumentIndexes(ctx context.Context, tx *sql.Tx, id int64) (documentIndexes, error) {
	var result documentIndexes
	query := "SELECT index_key, definition FROM ferret_indexes WHERE collection_id = " + c.dialect.bind(1)
	rows, err := tx.QueryContext(ctx, query, id)
	if err != nil {
		return result, err
	}
	defer rows.Close()

	for rows.Next() {
		var key, raw []byte
		if err := rows.Scan(&key, &raw); err != nil {
			return result, err
		}
		def, err := decodeIndex(raw)
		if err != nil {
			return result, err
		}
		index := def.IndexInfo
		if err := result.addGeoHistory(index, def.UsageID); err != nil {
			return result, err
		}
		if paths := indexbounds.ValidationPaths(index); len(paths) != 0 {
			result.validation = append(result.validation, paths)
		}

		if err := result.addIndexKeys(key, index); err != nil {
			return result, err
		}
	}
	return result, rows.Err()
}

// Use the same key layout for the initial build and subsequent writes.
// A finalized ordinary unique index stores both complete tuple fingerprints
// and leading-field lookup keys. Rows from older conversions without lookup
// coverage continue through the handler for exact filtering.
func (indexes *documentIndexes) addIndexKeys(key []byte, index backends.IndexInfo) error {
	tuples := ordinarySparse(index) || index.PartialKeys || index.PrepareUnique || index.ConvertedUnique
	if tuples {
		idx, err := makeSparseIndex(key, index)
		if err != nil {
			return err
		}
		indexes.sparse = append(indexes.sparse, idx)
	}
	if hashed, ok := hashedEqualityIndex(key, index); ok {
		indexes.equality = append(indexes.equality, hashed)
	} else if field := equalityField(index); field != "" {
		indexes.equality = append(indexes.equality, equalityIndex{key: key, field: field})
	}
	if index.Unique && !tuples {
		unique, err := makeUniqueIndex(index)
		if err != nil {
			return err
		}
		indexes.unique = append(indexes.unique, unique)
	}
	return nil
}

func (c *collection) putDocumentIndexKeys(ctx context.Context, tx *sql.Tx, id int64, document []byte, doc *types.Document, indexes documentIndexes) error {
	for _, paths := range indexes.validation {
		if err := indexbounds.ValidateDocument(doc, paths); err != nil {
			return err
		}
	}
	for _, index := range indexes.sparse {
		if err := c.putSparseKeys(ctx, tx, id, document, doc, index); err != nil {
			return err
		}
	}
	if err := c.putUniqueKeys(ctx, tx, id, document, doc, indexes.unique); err != nil {
		return err
	}
	for i := range indexes.geo {
		entry := &indexes.geo[i]
		if entry.index.GeoPrefixMultikey {
			continue
		}
		found, err := entry.check.Multikey(doc)
		if err != nil {
			return err
		}
		if found {
			entry.index.GeoPrefixMultikey = true
			if err := c.saveGeoHistory(ctx, tx, id, entry.index, entry.usageID); err != nil {
				return err
			}
		}
	}
	return c.putEqualityKeys(ctx, tx, id, document, doc, indexes.equality)
}

func (c *collection) removeDocumentIndexKeys(ctx context.Context, tx *sql.Tx, id int64, document []byte) error {
	if err := c.removeUniqueKeys(ctx, tx, id, document); err != nil {
		return err
	}
	return c.removeEqualityKeys(ctx, tx, id, document)
}

// equalityTerms returns the scalar values for an exact match or a bounded
// membership test. Null and regex comparisons use the handler.
func equalityTerms(value any) []any {
	if ops, ok := value.(*types.Document); ok && ops.Len() == 1 {
		if eq, err := ops.Get("$eq"); err == nil && equalityScalar(eq) {
			return []any{eq}
		}
		raw, _ := ops.Get("$in")
		array, ok := raw.(*types.Array)
		if !ok || array.Len() == 0 || array.Len() > 16 {
			return nil
		}
		terms := make([]any, 0, array.Len())
		for i := range array.Len() {
			element, err := array.Get(i)
			if err != nil || !equalityScalar(element) {
				return nil
			}
			terms = append(terms, element)
		}
		return terms
	}
	if equalityScalar(value) {
		return []any{value}
	}
	return nil
}

type equalityPredicate struct {
	field string
	terms []any
}

// positivePredicates only extracts necessary conditions. In particular,
// individual index matches from an elemMatch need not come from the same
// element; the handler must still evaluate the original elemMatch.
func positivePredicates(filter *types.Document) []equalityPredicate {
	var predicates []equalityPredicate
	for _, field := range filter.Keys() {
		if !isEqualityField(field) {
			continue
		}
		value, _ := filter.Get(field)
		if terms := equalityTerms(value); len(terms) != 0 {
			predicates = append(predicates, equalityPredicate{field: field, terms: terms})
			continue
		}
		operators, ok := value.(*types.Document)
		if !ok || operators.Len() != 1 || strings.Contains(field, ".") {
			continue
		}
		raw, _ := operators.Get("$elemMatch")
		match, ok := raw.(*types.Document)
		if !ok {
			continue
		}
		for _, child := range match.Keys() {
			probe := field + "." + child
			// A numeric dotted component can select an array position,
			// whereas elemMatch tests that key on each embedded document.
			_, indexErr := strconv.Atoi(child)
			if indexErr == nil || strings.HasPrefix(child, "$") || strings.Contains(child, ".") || !isEqualityField(probe) {
				continue
			}
			value, _ := match.Get(child)
			if terms := equalityTerms(value); len(terms) != 0 {
				predicates = append(predicates, equalityPredicate{field: probe, terms: terms})
			}
		}
	}
	return predicates
}

// filterCandidates keeps any document if there is no suitable index for a
// predicate. Looking up index metadata and entries in the same statement also
// keeps the fallback valid if an index is concurrently dropped and recreated.
func (c *collection) filterCandidates(query string, args []any, filter *types.Document, plan *readPlan) (string, []any, error) {
	for _, predicate := range positivePredicates(filter) {
		keys := make([][]byte, len(predicate.terms))
		var needsSymbols, needsNumeric, needsAllNumeric, needsDates bool
		for i, term := range predicate.terms {
			key, err := equalityValueKey(term)
			if err != nil {
				return "", nil, err
			}
			keys[i] = key
			switch term.(type) {
			case string, types.Symbol:
				needsSymbols = true
			case int32:
				needsNumeric = true
			case int64, float64, types.Decimal128:
				needsAllNumeric = true
			case time.Time:
				needsDates = true
			}
		}
		// Older rows stay eligible until their keys cover all query terms.
		var coverageKeys [][]byte
		if needsSymbols {
			coverageKeys = append(coverageKeys, equalityCoverageKey[:])
		}
		if needsAllNumeric {
			coverageKeys = append(coverageKeys, allNumericEqualityCoverageKey[:])
		} else if needsNumeric {
			coverageKeys = append(coverageKeys, numericEqualityCoverageKey[:])
		}
		if needsDates {
			coverageKeys = append(coverageKeys, dateEqualityCoverageKey[:])
		}
		plan.field(predicate.field)
		query, args = c.equalityCandidateSQLForIndex(query, args, predicate.field, keys, nil, coverageKeys)
		if len(args) >= 32 {
			break // Leave large conjunctions to the residual matcher.
		}
	}
	query, args = c.rangeCandidates(query, args, filter, plan)
	query, args = c.hashedFilterCandidates(query, args, filter)
	return query, args, nil
}

// rangeCandidates treats each comparison as a separate necessary
// condition because different array elements can satisfy the two endpoints.
func (c *collection) rangeCandidates(query string, args []any, filter *types.Document, plan *readPlan) (string, []any) {
	if r, ok := backends.IntegerExpressionRange(filter); ok && isEqualityField(r.Field) && len(args)+4 <= 32 {
		plan.field(r.Field)
		low, high := expressionRangeBounds(r)
		return c.indexRangeCandidates(query, args, r.Field, expressionRangeCoverageKey[:], low, high, ">=", "<=")
	}
	for _, field := range filter.Keys() {
		if !isEqualityField(field) {
			continue
		}
		value, _ := filter.Get(field)
		operators, ok := value.(*types.Document)
		if !ok {
			continue
		}
		for _, name := range operators.Keys() {
			if len(args)+4 > 32 {
				return query, args
			}
			value, _ := operators.Get(name)
			key, coverage := orderedRangeKey(value)
			if key == nil {
				continue
			}
			lower, upper := make([]byte, 32), bytes.Repeat([]byte{0xff}, 32)
			copy(lower[:16], key)
			copy(upper[:16], key)
			lowOp, highOp := ">=", "<="
			_, date := value.(time.Time)
			switch name {
			case "$gt", "$gte":
				lower = key
				if date && name == "$gt" {
					lowOp = ">"
				}
			case "$lt", "$lte":
				upper = key
				if date && name == "$lt" {
					highOp = "<"
				}
			default:
				continue
			}
			plan.field(field)
			query, args = c.indexRangeCandidates(query, args, field, coverage, lower, upper, lowOp, highOp)
		}
	}
	return query, args
}

// Bounds must cover every original predicate sharing the integer cache
// key. For example >= 3 may represent > 2.25 or >= 2.75. Keep the entire
// interval from 2 through 3, including rounded endpoint buckets.
func expressionRangeBounds(r backends.ExpressionRange) ([]byte, []byte) {
	lower, upper := bsonRangeKey(nil, 0), bsonRangeKey(nil, 255)
	switch r.Operator {
	case ">=", ">":
		if r.Operator == ">=" {
			if r.Bound == math.MinInt64 {
				return lower, upper
			}
			r.Bound--
		}
		lower = bsonRangeKey(r.Bound, 0)
	case "<", "<=":
		upper = bsonRangeKey(r.Bound, 0)
	}
	return lower, upper
}

// Only exclude covered documents without a key in the candidate interval.
func (c *collection) indexRangeCandidates(query string, args []any, field string, coverage, lower, upper []byte, lowOp, highOp string) (string, []any) {
	p := c.dialect.bind
	n := len(args)
	query += " AND NOT EXISTS (SELECT 1 FROM ferret_indexes i WHERE i.collection_id = d.collection_id" +
		" AND i.equality_field = " + p(n+1) +
		" AND EXISTS (SELECT 1 FROM ferret_equality_keys m WHERE m.collection_id = i.collection_id" +
		" AND m.index_key = i.index_key AND m.value_key = " + p(n+2) + " AND m.document_key = d.document_key)" +
		" AND NOT EXISTS (SELECT 1 FROM ferret_equality_keys k WHERE k.collection_id = i.collection_id" +
		" AND k.index_key = i.index_key AND k.value_key " + lowOp + " " + p(n+3) +
		" AND k.value_key " + highOp + " " + p(n+4) + " AND k.document_key = d.document_key))"
	return query, append(args, []byte(field), coverage, lower, upper)
}

// hasNumericPathComponent excludes paths where the matcher can traverse
// both an array position and a document field with the same name.
func hasNumericPathComponent(field string) bool {
	for _, component := range strings.Split(field, ".")[1:] {
		if _, err := strconv.Atoi(component); err == nil {
			return true
		}
	}
	return false
}

func (c *collection) equalityCandidateSQL(query string, args []any, field string, keys [][]byte) (string, []any) {
	return c.equalityCandidateSQLForIndex(query, args, field, keys, nil, nil)
}

func (c *collection) equalityCandidateSQLForIndex(query string, args []any, field string, keys [][]byte, indexKey []byte, coverageKeys [][]byte) (string, []any) {
	p := c.dialect.bind
	fieldMarker := p(len(args) + 1)
	args = append(args, []byte(field))
	var indexPredicate string
	if indexKey != nil {
		indexPredicate = " AND i.index_key = " + p(len(args)+1)
		args = append(args, indexKey)
	}
	var coverage string
	for _, key := range coverageKeys {
		marker := p(len(args) + 1)
		args = append(args, key)
		coverage += " AND EXISTS (SELECT 1 FROM ferret_equality_keys m WHERE m.collection_id = i.collection_id" +
			" AND m.index_key = i.index_key AND m.value_key = " + marker + " AND m.document_key = d.document_key)"
	}
	markers := make([]string, len(keys))
	for i, key := range keys {
		markers[i] = p(len(args) + 1)
		args = append(args, key)
	}
	query += " AND NOT EXISTS (SELECT 1 FROM ferret_indexes i WHERE i.collection_id = d.collection_id" +
		" AND i.equality_field = " + fieldMarker + indexPredicate + coverage + " AND NOT EXISTS (" +
		"SELECT 1 FROM ferret_equality_keys k WHERE k.collection_id = i.collection_id AND k.index_key = i.index_key" +
		" AND k.value_key IN (" + strings.Join(markers, ", ") + ") AND k.document_key = d.document_key))"
	return query, args
}

// hintedOrdinaryRange narrows both bounds against the same indexed value.
// Include both endpoint buckets for compound suffixes and rounded numbers.
// Rows without coverage from an older writer still need the BSON check.
func (c *collection) hintedOrdinaryRange(query string, args []any, index backends.IndexInfo, bounds *indexbounds.Bounds) (string, []any, bool) {
	field, low, high, ok := bounds.LeadingInterval()
	if !ok || index.Sparse || field != equalityField(index) {
		return query, args, false
	}
	if _, hashed := hashedEqualityIndex(nil, index); hashed {
		return query, args, false
	}
	lower, coverage := orderedRangeKey(low)
	upper, _ := orderedRangeKey(high)
	if lower == nil || upper == nil || !bytes.Equal(lower[:16], upper[:16]) || hasNumericPathComponent(field) {
		lower, upper = bsonRangeKey(low, 0), bsonRangeKey(high, 255)
		coverage = bsonRangeCoverageKey[:]
	}
	key := sha256.Sum256([]byte(index.Name))
	p, n := c.dialect.bind, len(args)
	prefix := " FROM ferret_equality_keys k WHERE k.collection_id = d.collection_id AND k.index_key = "
	query += " AND (d.document_key IN (SELECT k.document_key" + prefix + p(n+1) +
		" AND k.value_key BETWEEN " + p(n+2) + " AND " + p(n+3) + ")" +
		" OR NOT EXISTS (SELECT 1" + prefix + p(n+4) + " AND k.value_key = " + p(n+5) + " AND k.document_key = d.document_key))"
	return query, append(args, key[:], lower, upper, key[:], coverage), true
}
