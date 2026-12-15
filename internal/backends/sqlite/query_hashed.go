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
			values := hashedPrefixValues(filter, key.Field)
			if len(values) == 0 || len(args)+len(values) > 512 {
				break
			}
			clauses = append(clauses, hashedLookupCondition(jsonPathExpr(key.Field), len(values)))
			args = append(args, values...)
		}
		if field == "" {
			continue
		}
		values := hashedEqualityValues(filter, field)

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
		clauses = append(clauses, hashedLookupCondition(expr, len(hashes)))
		return strings.Join(clauses, " AND "), append(args, hashes...), name
	}
	return "", nil, ""
}

func hashedLookupCondition(expr string, count int) string {
	if count == 1 {
		return expr + " = ?"
	}
	return expr + " IN (" + strings.Repeat("?, ", count-1) + "?)"
}

func hashedEqualityValues(filter *types.Document, field string) []any {
	if strings.HasPrefix(field, "$") {
		return nil
	}
	value, err := filter.Get(field)
	if err != nil {
		return nil
	}
	spec, ok := value.(*types.Document)
	if !ok {
		return []any{value}
	}
	if spec.Len() != 1 {
		return nil
	}
	switch spec.Command() {
	case "$eq":
		return []any{must.NotFail(spec.Get("$eq"))}
	case "$in":
		arr, ok := must.NotFail(spec.Get("$in")).(*types.Array)
		if !ok || arr.Len() > 128 {
			return nil
		}
		values := make([]any, arr.Len())
		for i := range values {
			values[i] = must.NotFail(arr.Get(i))
		}
		return values
	default:
		return nil
	}
}

// Compound hashed indexes reject arrays along every indexed path, so eligible
// prefix operands can use exact JSON equality. Numeric equivalence and
// null/missing require other comparisons and stay in ordinary planning.
func hashedPrefixValues(filter *types.Document, field string) []any {
	values := hashedEqualityValues(filter, field)
	for i, value := range values {
		switch v := value.(type) {
		case string:
			if !pushdownSafeString(v) {
				return nil
			}
		case types.ObjectID, bool:
		default:
			return nil
		}
		values[i] = marshalPushdownValue(value)
	}
	return values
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
