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
	"encoding/binary"
	"fmt"
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/indexbounds"
	"github.com/FerretDB/FerretDB/internal/bson"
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

// readHashHint resolves explicit names and key patterns against the SQL catalog.
func (c *collection) readHashHint(ctx context.Context, hint any, min, max *types.Document, ordered bool) (backends.IndexInfo, *indexbounds.Bounds, error) {
	bounded := min.Len() != 0 || max.Len() != 0
	if hint == nil {
		if bounded {
			return backends.IndexInfo{}, nil, backends.ErrIndexBoundsHintRequired
		}
		return backends.IndexInfo{}, nil, nil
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
		if index.Hidden || !hashedHintMatches(hint, index) {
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
	if !slices.ContainsFunc(match.Key, func(key backends.IndexKeyPair) bool { return key.Hashed }) {
		if bounded {
			return backends.IndexInfo{}, nil, backends.ErrIndexHintUnsupported
		}
		return backends.IndexInfo{}, nil, nil
	}
	bounds, err := indexbounds.New(match.Key, min, max, ordered)
	return match, bounds, err
}

func hashedHintMatches(hint any, index backends.IndexInfo) bool {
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

func (c *collection) hintedHashCandidates(query string, args []any, index backends.IndexInfo, filter *types.Document) (string, []any) {
	key := sha256.Sum256([]byte(index.Name))
	hashIndex, _ := hashedEqualityIndex(key[:], index)
	hashes := backends.ScalarEqualityHashes(backends.HashedEqualityValues(filter, hashIndex.field))
	if len(hashes) == 0 || len(args)+len(hashes)+2 > 32 {
		return query, args
	}
	keys := make([][]byte, len(hashes))
	for i, hash := range hashes {
		keys[i] = sqlHashedValueKey(hash.(int64))
	}
	return c.equalityCandidateSQLForIndex(query, args, hashedFieldMarker(hashIndex.field), keys, hashIndex.key)
}

// hintedHashRange includes rows with no ordered key yet. Pre-upgrade rows
// remain eligible until rewritten, and the BSON iterator checks the full tuple.
func (c *collection) hintedHashRange(query string, args []any, index backends.IndexInfo, bounds *indexbounds.Bounds) (string, []any) {
	if len(index.Key) == 0 || !index.Key[0].Hashed {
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
