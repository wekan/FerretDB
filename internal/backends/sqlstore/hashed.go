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
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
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
		var value any = doc
		path := strings.Split(key.Field, ".")
		for pos, part := range path {
			parent, ok := value.(*types.Document)
			if !ok {
				value = nil
				break
			}
			value, _ = parent.Get(part)
			if _, array := value.(*types.Array); array {
				return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrHashedIndexArray,
					fmt.Sprintf("hashed indexes do not currently support array values. Found array at path: %s", strings.Join(path[:pos+1], ".")))
			}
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
		terms := backends.HashedEqualityValues(filter, field)
		if len(args)+len(terms)+1 > 32 {
			continue
		}
		keys := make([][]byte, 0, len(terms))
		for _, term := range terms {
			hash, ok := backends.ScalarEqualityHash(term)
			if !ok {
				break
			}
			keys = append(keys, sqlHashedValueKey(hash))
		}
		if len(keys) != 0 && len(keys) == len(terms) {
			query, args = c.equalityCandidateSQL(query, args, hashedFieldMarker(field), keys)
		}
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
