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
	"strconv"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// filterDottedNullComparison retains missing document branches for null
// comparisons. An exhausted intermediate array contributes no branch.
func filterDottedNullComparison(ctx context.Context, doc *types.Document, path types.Path, value any) (bool, bool, error) {
	var nulls, residual *types.Document

	switch value := value.(type) {
	case types.NullType:
		nulls = must.NotFail(types.NewDocument("$eq", value))
	case *types.Document:
		if !operators.IsOperator(value) {
			return false, false, nil
		}
		for _, operator := range value.Keys() {
			operand := must.NotFail(value.Get(operator))
			if comparesDottedNull(operator, operand) {
				if nulls == nil {
					nulls = types.MakeDocument(1)
				}
				nulls.Set(operator, operand)
			}
		}
		if nulls == nil {
			return false, false, nil
		}
		if nulls.Len() != value.Len() {
			residual = value.DeepCopy()
			for _, operator := range nulls.Keys() {
				residual.Remove(operator)
			}
		}
	default:
		return false, false, nil
	}

	// Positional paths can take both an array slot and a document branch
	// at the same component. Keep their existing query behavior here.
	for _, component := range path.Slice()[1:] {
		if _, err := strconv.Atoi(component); err == nil {
			return false, false, nil
		}
	}

	// A negated expression applies to the whole path. For example, two
	// operators in $not can be satisfied by two different array branches.
	if negated, err := nulls.Get("$not"); err == nil {
		matched, err := filterDocumentPair(ctx, doc, path.String(), negated)
		if matched || err != nil {
			return false, true, err
		}
		nulls.Remove("$not")
	}

	if nulls.Len() != 0 {
		matched, err := filterDottedNullBranches(doc, path, nulls)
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

func filterDottedNullBranches(doc *types.Document, path types.Path, nulls *types.Document) (bool, error) {
	values, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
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
	return filterQuantified(docs, path.String(), path.Suffix(), nulls)
}

func comparesDottedNull(operator string, operand any) bool {
	switch operator {
	case "$not":
		expr, ok := operand.(*types.Document)
		if !ok || !operators.IsOperator(expr) {
			return false
		}
		for _, nested := range expr.Keys() {
			if comparesDottedNull(nested, must.NotFail(expr.Get(nested))) {
				return true
			}
		}
	case "$eq", "$ne", "$gte", "$lte":
		_, null := operand.(types.NullType)
		return null
	case "$in", "$nin":
		array, ok := operand.(*types.Array)
		if !ok {
			return false
		}
		for i := 0; i < array.Len(); i++ {
			if _, null := must.NotFail(array.Get(i)).(types.NullType); null {
				return true
			}
		}
	}
	return false
}
