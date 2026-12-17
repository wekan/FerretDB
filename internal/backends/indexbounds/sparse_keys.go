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

package indexbounds

import (
	"crypto/sha256"
	"encoding/json"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SparseFingerprint identifies a bucket of potentially equal BSON keys.
// CompareEncodedKeys resolves collisions within a bucket.
type SparseFingerprint struct {
	Hash [32]byte
	Key  string
}

// SparseFingerprints extracts the distinct encoded keys and lookup hashes
// contributed by a document. The hash normalizes cross-type BSON numbers.
func SparseFingerprints(doc *types.Document, paths [][]string) ([]SparseFingerprint, error) {
	return UniqueFingerprints(doc, paths, true)
}

// UniqueFingerprints includes a null tuple for absent paths on ordinary indexes.
func UniqueFingerprints(doc *types.Document, paths [][]string, sparse bool) ([]SparseFingerprint, error) {
	var result []SparseFingerprint
	seen := map[[32]byte][]string{}
	directions := strings.Repeat("+", len(paths)) + "\n"
	b := Bounds{sparse: sparse}
	_, err := b.walkKeys(indexPaths(doc, paths), false, false, func(values []any) error {
		key, err := encodeBoundKey(directions, values)
		if err != nil {
			return err
		}
		canonical := make([]any, len(values))
		for i, value := range values {
			canonical[i] = equalityHashValue(value)
		}
		encoded, err := json.Marshal(canonical)
		if err != nil {
			return err
		}
		hash := sha256.Sum256(encoded)
		for _, prior := range seen[hash] {
			if CompareEncodedKeys(prior, key) == 0 {
				return nil
			}
		}
		seen[hash] = append(seen[hash], key)
		result = append(result, SparseFingerprint{Hash: hash, Key: key})
		return nil
	})
	return result, err
}

func equalityHashValue(value any) any {
	switch value := value.(type) {
	case int32, int64, float64, types.Decimal128:
		return []any{"number", types.NumericEqualityKey(value)}
	case *types.Array:
		items := make([]any, value.Len())
		for i := range items {
			items[i] = equalityHashValue(must.NotFail(value.Get(i)))
		}
		return []any{"array", items}
	case *types.Document:
		items := make([]any, value.Len())
		for i, field := range value.Keys() {
			items[i] = []any{field, equalityHashValue(must.NotFail(value.Get(field)))}
		}
		return []any{"document", items}
	case emptyArrayIndexKey, types.UndefinedType:
		return []any{"empty array key"}
	default:
		return []any{"scalar", string(must.NotFail(sjson.MarshalSingleValue(value)))}
	}
}
