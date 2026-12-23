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

package backends

import (
	"slices"
	"strings"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SparseFilterImpliesMembership proves that a filter requires at least one key.
// A dotted predicate can prove membership when query and index traversal
// interpret each path component in the same way.
func SparseFilterImpliesMembership(filter *types.Document, fields []string) bool {
	return sparseFilterAt(filter, fields, "", false)
}

// Inside an object $elemMatch the field names are relative to its array.
// Logical operators keep that scope, including each alternative of an $or.
func sparseFilterAt(filter *types.Document, fields []string, prefix string, objectOnly bool) bool {
	if prefix != "" && !objectOnly {
		// A nested array presents only canonical position names to $elemMatch.
		// A required literal sibling therefore proves this element is a document.
		for _, name := range filter.Keys() {
			if strings.HasPrefix(name, "$") || strings.Contains(name, ".") || name == "" {
				continue
			}
			if _, numeric := NumericIndexPosition(name); !numeric && requiresSparseField(must.NotFail(filter.Get(name)), false) {
				objectOnly = true
				break
			}
		}
	}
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
				proven := valid && sparseFilterAt(clause, fields, prefix, objectOnly)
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
			// A matched inner array may have slot N even when the
			// outer array does not. Slot zero itself is always present
			// on a nonempty outer array, but its descendants need not be.
			if prefix != "" && !objectOnly {
				first, _, _ := strings.Cut(field, ".")
				if _, numeric := NumericIndexPosition(first); numeric {
					if field == "0" && slices.Contains(fields, prefix+"0") && sparsePathCompatible(prefix+"0") {
						return true
					}
					continue
				}
			}
			field = prefix + field
			if slices.Contains(fields, field) &&
				requiresSparseField(value, strings.Contains(field, ".")) && sparsePathCompatible(field) {
				return true
			}
			expr, ok := value.(*types.Document)
			if !ok || !strings.HasPrefix(expr.Command(), "$") || expr.Has("$ref") {
				continue
			}
			arg, _ := expr.Get("$elemMatch")
			child, ok := arg.(*types.Document)
			if !ok {
				continue
			}
			childPrefix := field + "."
			if slices.ContainsFunc(fields, func(key string) bool { return strings.HasPrefix(key, childPrefix) }) && sparseFilterAt(child, fields, childPrefix, false) {
				return true
			}
		}
	}
	return false
}

// sparsePathCompatible excludes invalid empty path components.
func sparsePathCompatible(field string) bool {
	return !slices.Contains(strings.Split(field, "."), "")
}

func requiresSparseField(value any, dotted bool) bool {
	predicates, ok := value.(*types.Document)
	if !ok {
		return sparseEqualityValue(value)
	}
	if !slices.ContainsFunc(predicates.Keys(), func(key string) bool { return strings.HasPrefix(key, "$") }) {
		return true
	}
	for _, operator := range predicates.Keys() {
		operand := must.NotFail(predicates.Get(operator))
		switch operator {
		case "$type", "$mod", "$size", "$elemMatch":
			return true
		case "$not":
			if inner, ok := operand.(*types.Document); ok && !dotted && inner.Len() == 1 && inner.Has("$eq") {
				if _, null := must.NotFail(inner.Get("$eq")).(types.NullType); null {
					return true
				}
			}
		case "$regex":
			switch operand.(type) {
			case string, types.Regex:
				return true
			}
		case "$exists":
			if types.IsTruthy(operand) {
				return true
			}
		case "$eq":
			if sparseEqualityValue(operand) {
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
	candidates, _ := predicates.Get("$in")
	values, ok := candidates.(*types.Array)
	if !ok || values.Len() == 0 {
		return false
	}
	for i := 0; i < values.Len(); i++ {
		if !sparseEqualityValue(must.NotFail(values.Get(i))) {
			return false
		}
	}
	return true
}

func sparseEqualityValue(value any) bool {
	_, null := value.(types.NullType)
	return value != nil && !null
}

func sparseScalar(value any) bool {
	switch value.(type) {
	case types.NullType, *types.Document, *types.Array, nil:
		return false
	default:
		return true
	}
}
