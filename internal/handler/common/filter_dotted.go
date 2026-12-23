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
		branches = must.NotFail(types.NewDocument("$regex", value))
	case *types.Document:
		if !isFieldQueryExpression(value) {
			branches = must.NotFail(types.NewDocument("$eq", value))
			break
		}
		if operand, _ := value.Get("$all"); operand != nil {
			if query, ok := operand.(*types.Array); ok {
				elementMode, err := parseAllMode(query)
				if err != nil {
					return false, true, err
				}
				if !elementMode {
					matched, err := filterDottedAll(ctx, doc, path.String(), value, query)
					return matched, true, err
				}
			}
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
		if branches.Has("$regex") && value.Has("$options") {
			branches.Set("$options", must.NotFail(value.Get("$options")))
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
		matched, err := filterDottedBranches(ctx, doc, path, branches)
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

// filterDottedAll evaluates each literal or regex on the original path so it
// sees missing branches and treats terminal array positions as whole values.
func filterDottedAll(ctx context.Context, doc *types.Document, path string, predicates *types.Document, query *types.Array) (bool, error) {
	if query.Len() == 0 {
		return false, nil
	}
	for i := range query.Len() {
		operand := must.NotFail(query.Get(i))
		operator := "$eq"
		if _, ok := operand.(types.Regex); ok {
			operator = "$regex"
		}
		predicate := must.NotFail(types.NewDocument(operator, operand))
		matched, err := filterDocumentPair(ctx, doc, path, predicate)
		if !matched || err != nil {
			return false, err
		}
	}
	if predicates.Len() == 1 {
		return true, nil
	}
	rest := predicates.DeepCopy()
	rest.Remove("$all")
	return filterDocumentPair(ctx, doc, path, rest)
}

func filterDottedBranches(ctx context.Context, doc *types.Document, path types.Path, branches *types.Document) (bool, error) {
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

	if operand, _ := branches.Get("$type"); operand != nil {
		matched, err := filterDottedType(doc, path, operand)
		if !matched || err != nil {
			return false, err
		}
		branches.Remove("$type")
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
	if len(values) == 0 && branches.Has("$regex") {
		// Validate the regex even when the path provides no string values.
		operand := must.NotFail(branches.Get("$regex"))
		options, _ := branches.Get("$options")
		if _, err := filterFieldExprRegex(ctx, types.Null, operand, options); err != nil {
			return false, err
		}
	}
	docs := make([]*types.Document, len(values))
	for i, value := range values {
		docs[i] = must.NotFail(types.NewDocument(path.Suffix(), value))
	}
	if len(positional) != 0 {
		// Element and size predicates can inspect terminal positional arrays.
		// Other predicates compare those arrays as whole BSON values.
		arrayPredicates := types.MakeDocument(3)
		for _, operator := range branches.Keys() {
			operand := must.NotFail(branches.Get(operator))
			if operator == "$elemMatch" || operator == "$all" || operator == "$size" {
				arrayPredicates.Set(operator, operand)
				branches.Remove(operator)
				continue
			}
			if !matchesPositionalPredicate(ctx, operator, operand, positional) {
				continue
			}
			if operator == "$ne" || operator == "$nin" {
				return false, nil
			}
			branches.Remove(operator)
		}
		if arrayPredicates.Len() > 0 {
			allDocs := docs
			for _, value := range positional {
				allDocs = append(allDocs, must.NotFail(types.NewDocument(path.Suffix(), value)))
			}
			matched, err := filterQuantified(ctx, allDocs, path.String(), path.Suffix(), arrayPredicates)
			if !matched || err != nil {
				return false, err
			}
		}
	}

	return filterQuantified(ctx, docs, path.String(), path.Suffix(), branches)
}

// filterDottedType keeps missing paths separate from BSON null and checks
// terminal positional arrays without also checking their elements.
func filterDottedType(doc *types.Document, path types.Path, operand any) (bool, error) {
	codes, err := parseQueryTypeCodes(operand)
	if err != nil {
		return false, err
	}
	values, positional, err := commonpath.FindValuesWithPositionalArrays(doc, path, &commonpath.FindValuesOpts{
		FindArrayIndex:     true,
		ArrayIndexMode:     commonpath.ArrayIndexAndDocuments,
		FindArrayDocuments: true,
	})
	if err != nil {
		return false, err
	}
	for _, value := range values {
		if matched, err := matchesQueryTypes(value, codes, true); matched || err != nil {
			return matched, err
		}
	}
	for _, value := range positional {
		if matched, err := matchesQueryTypes(value, codes, false); matched || err != nil {
			return matched, err
		}
	}
	return false, nil
}

func matchesPositionalPredicate(ctx context.Context, operator string, operand any, positional []any) bool {
	if operator == "$in" || operator == "$nin" {
		candidates := operand.(*types.Array)
		for i := 0; i < candidates.Len(); i++ {
			if matchesPositionalPredicate(ctx, "$eq", must.NotFail(candidates.Get(i)), positional) {
				return true
			}
		}
		return false
	}

	switch operand.(type) {
	case *types.Array, types.MinKeyType, types.MaxKeyType:
	default:
		return false
	}
	for _, array := range positional {
		result := types.CompareForAggregation(comparisonOperands(ctx, array, operand))
		switch operator {
		case "$eq", "$ne":
			if result == types.Equal {
				return true
			}
		case "$gt":
			if result == types.Greater {
				return true
			}
		case "$gte":
			if result >= types.Equal {
				return true
			}
		case "$lt":
			if result == types.Less {
				return true
			}
		case "$lte":
			if result <= types.Equal {
				return true
			}
		}
	}
	return false
}

func usesDottedTraversal(operator string, operand any) bool {
	switch operator {
	case "$exists":
		_, ok := operand.(bool)
		return ok
	case "$regex", "$elemMatch", "$all", "$size", "$type", "$mod", "$bitsAllClear", "$bitsAllSet", "$bitsAnyClear", "$bitsAnySet":
		return true
	case "$not":
		if _, regex := operand.(types.Regex); regex {
			return true
		}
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
		case types.Regex:
			return operator == "$eq"
		default:
			return true
		}
	case "$gt", "$gte", "$lt", "$lte":
		_, regex := operand.(types.Regex)
		return !regex
	case "$in", "$nin":
		_, ok := operand.(*types.Array)
		return ok
	}
	return false
}
