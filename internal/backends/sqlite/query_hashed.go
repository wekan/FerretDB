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

package sqlite

import (
	"math"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/bson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// hashedCandidates selects a superset for scalar equality. MongoDB equality
// is still applied by the handler because BSON hashes may collide.
func hashedCandidates(meta *metadata.Collection, filter *types.Document) (string, []any, string) {
	if filter.Len() == 0 {
		return "", nil, ""
	}
	for _, index := range meta.Settings.Indexes {
		if index.Hidden {
			continue
		}
		var field string
		var clauses []string
		var args []any
		for _, key := range index.Key {
			if key.Hashed {
				field = key.Field
				break
			}
			value, ok := hashedPrefixEquality(filter, key.Field)
			if !ok {
				break
			}
			clauses = append(clauses, jsonPathExpr(key.Field)+" = ?")
			args = append(args, value)
		}
		if field == "" {
			continue
		}
		if strings.HasPrefix(field, "$") {
			continue
		}
		value, err := filter.Get(field)
		if err != nil {
			continue
		}
		values := []any{value}
		if spec, ok := value.(*types.Document); ok {
			if spec.Len() != 1 {
				continue
			}
			switch spec.Command() {
			case "$eq":
				v, _ := spec.Get("$eq")
				values = []any{v}
			case "$in":
				v, _ := spec.Get("$in")
				arr, ok := v.(*types.Array)
				if !ok || arr.Len() > 128 {
					continue
				}
				values = make([]any, arr.Len())
				for i := range values {
					values[i] = must.NotFail(arr.Get(i))
				}
			default:
				continue
			}
		}

		hashes := make([]any, 0, len(values))
		for _, value := range values {
			hash, ok := scalarEqualityHash(value)
			if !ok {
				break
			}
			hashes = append(hashes, hash)
		}
		if len(hashes) == 0 || len(hashes) != len(values) {
			continue
		}

		expr := metadata.HashedKeyExpr(field, index.Key)
		name := meta.TableName + "_" + index.Name
		if len(hashes) == 1 {
			clauses = append(clauses, expr+" = ?")
		} else {
			clauses = append(clauses, expr+" IN ("+strings.Repeat("?, ", len(hashes)-1)+"?)")
		}
		return strings.Join(clauses, " AND "), append(args, hashes...), name
	}
	return "", nil, ""
}

// hashedPrefixEquality can use exact JSON equality because compound hashed
// indexes reject arrays along all indexed paths. Numeric equivalence and
// null/missing require other comparisons and are left to ordinary planning.
func hashedPrefixEquality(filter *types.Document, field string) (any, bool) {
	if strings.HasPrefix(field, "$") {
		return nil, false
	}
	value, err := filter.Get(field)
	if err != nil {
		return nil, false
	}
	if spec, ok := value.(*types.Document); ok {
		if spec.Len() != 1 || spec.Command() != "$eq" {
			return nil, false
		}
		value = must.NotFail(spec.Get("$eq"))
	}
	switch v := value.(type) {
	case string:
		if !pushdownSafeString(v) {
			return nil, false
		}
	case types.ObjectID, bool:
	default:
		return nil, false
	}
	return marshalPushdownValue(value), true
}

func scalarEqualityHash(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) {
			return 0, false
		}
	case int32, int64, string, bool, time.Time, types.NullType, types.ObjectID, types.Binary, types.Timestamp:
	default:
		// In particular, regex operands and composite values can compare by
		// rules other than byte equality, so their hash is unsafe for pruning.
		return 0, false
	}
	hash, err := bson.HashedIndexKey(value)
	return hash, err == nil
}
