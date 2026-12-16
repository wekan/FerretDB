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
	"slices"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// preferredSparseIndex finds the narrowest visible sparse index that covers
// every possible match. The physical partial index and candidate query must
// have the same membership predicate for SQLite to use INDEXED BY.
func preferredSparseIndex(collection *metadata.Collection, filter *types.Document) (string, string) {
	if filter.Len() == 0 {
		return "", ""
	}
	var best *metadata.IndexInfo
	for i := range collection.Settings.Indexes {
		index := &collection.Settings.Indexes[i]
		if !index.Sparse || index.Hidden || best != nil && len(index.Key) >= len(best.Key) {
			continue
		}
		if impliesSparseMembership(filter, index.Key) {
			best = index
		}
	}
	if best == nil {
		return "", ""
	}
	return collection.TableName + "_" + best.Name, metadata.SparsePredicate(*best)
}

// impliesSparseMembership proves that a filter requires at least one key.
// A dotted predicate can prove membership when query and index traversal
// interpret each path component in the same way.
func impliesSparseMembership(filter *types.Document, keys []metadata.IndexKeyPair) bool {
	for _, field := range filter.Keys() {
		value := must.NotFail(filter.Get(field))
		switch field {
		case "$and", "$or":
			clauses, ok := value.(*types.Array)
			if !ok || clauses.Len() == 0 {
				continue
			}
			all := field == "$or"
			implied := all
			for i := 0; i < clauses.Len(); i++ {
				clause, valid := must.NotFail(clauses.Get(i)).(*types.Document)
				proven := valid && impliesSparseMembership(clause, keys)
				if proven != all {
					implied = proven
					break
				}
			}
			if implied {
				return true
			}
		default:
			if strings.HasPrefix(field, "$") {
				continue
			}
			if slices.ContainsFunc(keys, func(key metadata.IndexKeyPair) bool { return key.Field == field }) &&
				requiresSparseField(value, strings.Contains(field, ".")) && sparsePathCompatible(field, value) {
				return true
			}
		}
	}
	return false
}

// sparsePathCompatible excludes aliases such as "01" for predicates that
// still use legacy array traversal. Existence, equality, and membership
// use canonical slots and interpret these components as literal field names.
func sparsePathCompatible(field string, predicate any) bool {
	expr, _ := predicate.(*types.Document)
	exists, _ := expr.Get("$exists")
	eq, _ := expr.Get("$eq")
	_, regex := predicate.(types.Regex)
	canonical := expr == nil && !regex || exists == true || sparseScalar(eq) || sparseNonNullIn(expr)
	parts := strings.Split(field, ".")
	for i, part := range parts {
		if part == "" {
			return false
		}
		if i == 0 {
			continue
		}
		if position, err := strconv.Atoi(part); !canonical && err == nil && (position < 0 || strconv.Itoa(position) != part) {
			return false
		}
	}
	return true
}

func requiresSparseField(value any, dotted bool) bool {
	predicates, ok := value.(*types.Document)
	if !ok {
		return sparseScalar(value)
	}
	for _, operator := range predicates.Keys() {
		operand := must.NotFail(predicates.Get(operator))
		switch operator {
		case "$exists":
			if operand == true {
				return true
			}
		case "$eq":
			if sparseScalar(operand) {
				return true
			}
		case "$gt", "$gte", "$lt", "$lte":
			// Non-null scalar bounds cannot match a missing field because
			// the query comparison brackets by BSON type.
			if _, regex := operand.(types.Regex); !regex && sparseScalar(operand) {
				return true
			}
		case "$ne":
			if _, null := operand.(types.NullType); null && !dotted {
				return true
			}
		}
	}
	return sparseNonNullIn(predicates)
}

func sparseNonNullIn(predicates *types.Document) bool {
	candidates, _ := predicates.Get("$in")
	values, ok := candidates.(*types.Array)
	if !ok || values.Len() == 0 {
		return false
	}
	for i := 0; i < values.Len(); i++ {
		if !sparseScalar(must.NotFail(values.Get(i))) {
			return false
		}
	}
	return true
}

func sparseScalar(value any) bool {
	switch value.(type) {
	case types.NullType, *types.Document, *types.Array, nil:
		return false
	default:
		return true
	}
}
