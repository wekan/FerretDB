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

package common

import (
	"context"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// filterDottedPredicates evaluates predicates that distinguish missing branches
// from explicit null or require BSON array-position traversal.
func filterDottedPredicates(ctx context.Context, doc *types.Document, path types.Path, value any) (bool, bool, error) {
	var branches, residual *types.Document

	switch value := value.(type) {
	case types.Regex:
		return false, false, nil
	case *types.Document:
		if !operators.IsOperator(value) {
			return false, false, nil
		}
		for _, operator := range value.Keys() {
			operand := must.NotFail(value.Get(operator))
			if usesDottedTraversal(operator, operand) {
				if branches == nil {
					branches = types.MakeDocument(1)
				}
				branches.Set(operator, operand)
			}
		}
		if branches == nil {
			return false, false, nil
		}
		if branches.Len() != value.Len() {
			residual = value.DeepCopy()
			for _, operator := range branches.Keys() {
				residual.Remove(operator)
			}
		}
	default:
		branches = must.NotFail(types.NewDocument("$eq", value))
	}

	// A negated expression applies to the whole path. For example, two
	// operators in $not can be satisfied by two different array branches.
	if negated, err := branches.Get("$not"); err == nil {
		matched, err := filterDocumentPair(ctx, doc, path.String(), negated)
		if matched || err != nil {
			return false, true, err
		}
		branches.Remove("$not")
	}

	if branches.Len() != 0 {
		matched, err := filterDottedBranches(doc, path, branches)
		if err != nil || !matched {
			return matched, true, err
		}
	}
	if residual == nil {
		return true, true, nil
	}
	matched, err := filterDocumentPair(ctx, doc, path.String(), residual)
	return matched, true, err
}

func filterDottedBranches(doc *types.Document, path types.Path, branches *types.Document) (bool, error) {
	if operand, _ := branches.Get("$exists"); operand != nil {
		values, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
			FindArrayIndex:     true,
			ArrayIndexMode:     commonpath.ArrayIndexAndDocuments,
			FindArrayDocuments: true,
		})
		if err != nil || (len(values) != 0) != operand.(bool) {
			return false, err
		}
		branches.Remove("$exists")
		if branches.Len() == 0 {
			return true, nil
		}
	}

	values, positional, err := commonpath.FindValuesWithPositionalArrays(doc, path, &commonpath.FindValuesOpts{
		FindArrayIndex:       true,
		ArrayIndexMode:       commonpath.ArrayIndexAndDocuments,
		FindArrayDocuments:   true,
		IncludeMissingAsNull: true,
	})
	if err != nil {
		return false, err
	}
	docs := make([]*types.Document, len(values))
	for i, value := range values {
		docs[i] = must.NotFail(types.NewDocument(path.Suffix(), value))
	}
	if len(positional) != 0 {
		// A terminal positional array is one value, with no traversal
		// of its elements. Compare candidate arrays as whole BSON values.
		for _, operator := range []string{"$eq", "$ne", "$in", "$nin"} {
			operand, err := branches.Get(operator)
			if err != nil {
				continue
			}
			var matched bool
			if operator == "$in" || operator == "$nin" {
				matched = containsPositionalArray(operand.(*types.Array), positional)
			} else {
				matched = matchesPositionalArray(operand, positional)
			}
			if !matched {
				continue
			}
			if operator == "$ne" || operator == "$nin" {
				return false, nil
			}
			branches.Remove(operator)
		}
	}

	return filterQuantified(docs, path.String(), path.Suffix(), branches)
}

func containsPositionalArray(candidates *types.Array, positional []any) bool {
	for i := 0; i < candidates.Len(); i++ {
		value := must.NotFail(candidates.Get(i))
		if matchesPositionalArray(value, positional) {
			return true
		}
	}
	return false
}

func matchesPositionalArray(value any, positional []any) bool {
	if _, ok := value.(*types.Array); !ok {
		return false
	}
	for _, array := range positional {
		if types.CompareForAggregation(array, value) == types.Equal {
			return true
		}
	}
	return false
}

func usesDottedTraversal(operator string, operand any) bool {
	switch operator {
	case "$exists":
		_, ok := operand.(bool)
		return ok
	case "$not":
		expr, ok := operand.(*types.Document)
		if !ok || !operators.IsOperator(expr) {
			return false
		}
		for _, nested := range expr.Keys() {
			if usesDottedTraversal(nested, must.NotFail(expr.Get(nested))) {
				return true
			}
		}
	case "$eq", "$ne":
		switch operand.(type) {
		case *types.Document:
			return false
		case types.Regex:
			return operator == "$eq"
		default:
			return true
		}
	case "$gte", "$lte":
		_, null := operand.(types.NullType)
		return null
	case "$in", "$nin":
		_, ok := operand.(*types.Array)
		return ok
	}
	return false
}
