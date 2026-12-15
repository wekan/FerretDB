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

package operators

import (
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// setUnion represents `$setUnion` operator.
type setUnion struct {
	args []any
}

// newSetUnion returns `$setUnion` operator.
func newSetUnion(args ...any) (Operator, error) {
	return &setUnion{args: args}, nil
}

// Process implements Operator interface.
func (o *setUnion) Process(doc *types.Document) (any, error) {
	sets, isNull, err := evalSets("$setUnion", o.args, doc)
	if err != nil {
		return nil, err
	}

	if isNull {
		return types.Null, nil
	}

	res := make([]any, 0)

	for _, set := range sets {
		res = appendUnique(res, set...)
	}

	return sortedArray(res), nil
}

// setIntersection represents `$setIntersection` operator.
type setIntersection struct {
	args []any
}

// newSetIntersection returns `$setIntersection` operator.
func newSetIntersection(args ...any) (Operator, error) {
	return &setIntersection{args: args}, nil
}

// Process implements Operator interface.
func (o *setIntersection) Process(doc *types.Document) (any, error) {
	sets, isNull, err := evalSets("$setIntersection", o.args, doc)
	if err != nil {
		return nil, err
	}

	if isNull {
		return types.Null, nil
	}

	if len(sets) == 0 {
		return sortedArray(nil), nil
	}

	res := appendUnique(nil, sets[0]...)

	for _, set := range sets[1:] {
		var kept []any

		for _, v := range res {
			if containsValue(set, v) {
				kept = append(kept, v)
			}
		}

		res = kept
	}

	return sortedArray(res), nil
}

// setDifference represents `$setDifference` operator.
type setDifference struct {
	args []any
}

// newSetDifference returns `$setDifference` operator.
func newSetDifference(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$setDifference",
			fmt.Sprintf("Expression $setDifference takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	return &setDifference{args: args}, nil
}

// Process implements Operator interface.
func (o *setDifference) Process(doc *types.Document) (any, error) {
	sets, isNull, err := evalSets("$setDifference", o.args, doc)
	if err != nil {
		return nil, err
	}

	if isNull {
		return types.Null, nil
	}

	first := appendUnique(nil, sets[0]...)

	var res []any

	for _, v := range first {
		if !containsValue(sets[1], v) {
			res = append(res, v)
		}
	}

	return sortedArray(res), nil
}

// setEquals represents `$setEquals` operator.
type setEquals struct {
	args        []any
	cached      *types.Array
	cachedIndex int
}

// newSetEquals returns `$setEquals` operator.
func newSetEquals(args ...any) (Operator, error) {
	if len(args) < 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$setEquals",
			fmt.Sprintf("$setEquals needs at least two arguments had: %d", len(args)),
		)
	}

	op := &setEquals{args: args}
	for i, arg := range args {
		if literal, ok := arg.(*types.Document); ok && literal.AggregationSet() != nil {
			op.cached, op.cachedIndex = literal.AggregationSet(), i
			break
		}
	}
	return op, nil
}

// Process implements Operator interface.
func (o *setEquals) Process(doc *types.Document) (any, error) {
	first, firstIndex := o.cached, o.cachedIndex
	if first == nil {
		var err error
		first, err = evaluateSetEqualsOperand(o.args[0], doc, 0)
		if err != nil {
			return nil, err
		}
	}

	for i, arg := range o.args {
		if i == firstIndex {
			continue
		}
		other, err := evaluateSetEqualsOperand(arg, doc, i)
		if err != nil {
			return nil, err
		}
		if first.Len() != other.Len() {
			return false, nil
		}
		for j := 0; j < first.Len(); j++ {
			if types.CompareForAggregation(must.NotFail(first.Get(j)), must.NotFail(other.Get(j))) != types.Equal {
				return false, nil
			}
		}
	}
	return true, nil
}

func evaluateSetEqualsOperand(arg any, doc *types.Document, index int) (*types.Array, error) {
	value, err := EvaluateExpressionPreservingMissing(arg, doc)
	if err != nil {
		return nil, err
	}
	array, ok := value.(*types.Array)
	if !ok {
		return nil, setEqualsOperandError(17044, index, value)
	}
	return sortedSet(array), nil
}

func setEqualsOperandError(code handlererrors.ErrorCode, index int, value any) error {
	return handlererrors.NewCommandErrorMsg(code, fmt.Sprintf("All operands of $setEquals must be arrays. %d-th argument is of type: %s",
		index+1, setOperandType(value)))
}

func setOperandType(value any) string {
	if value == nil {
		return "missing"
	}
	return handlerparams.AliasFromType(value)
}

func sortedSet(array *types.Array) *types.Array {
	values := make([]any, array.Len())
	for i := range values {
		values[i] = must.NotFail(array.Get(i))
	}
	slices.SortFunc(values, func(a, b any) int {
		return int(types.CompareForAggregation(a, b))
	})
	values = slices.CompactFunc(values, func(a, b any) bool {
		return types.CompareForAggregation(a, b) == types.Equal
	})
	result := types.MakeArray(len(values))
	result.Append(values...)
	return result
}

// setIsSubset represents `$setIsSubset` operator.
type setIsSubset struct {
	left, right any
	cachedRight *types.Array
}

// newSetIsSubset returns `$setIsSubset` operator.
func newSetIsSubset(args ...any) (Operator, error) {
	if len(args) != 2 {
		return nil, newOperatorError(
			ErrArgsInvalidLen,
			"$setIsSubset",
			fmt.Sprintf("Expression $setIsSubset takes exactly 2 arguments. %d were passed in.", len(args)),
		)
	}

	op := &setIsSubset{left: args[0], right: args[1]}
	if literal, ok := op.right.(*types.Document); ok {
		op.cachedRight = literal.AggregationSet()
	}
	return op, nil
}

// Process implements Operator interface.
func (o *setIsSubset) Process(doc *types.Document) (any, error) {
	left, err := EvaluateExpressionPreservingMissing(o.left, doc)
	if err != nil {
		return nil, err
	}

	rightSet := o.cachedRight
	var right any
	leftError := handlererrors.ErrorCode(17310)
	if rightSet == nil {
		// Both operands are evaluated before type validation.
		right, err = EvaluateExpressionPreservingMissing(o.right, doc)
		if err != nil {
			return nil, err
		}
		leftError = 17046
	}

	leftArray, ok := left.(*types.Array)
	if !ok {
		return nil, setIsSubsetOperandError(leftError, "First", left)
	}
	if rightSet == nil {
		rightArray, ok := right.(*types.Array)
		if !ok {
			return nil, setIsSubsetOperandError(17042, "Second", right)
		}
		rightSet = sortedSet(rightArray)
	}

	for i := 0; i < leftArray.Len(); i++ {
		value := must.NotFail(leftArray.Get(i))
		pos := sort.Search(rightSet.Len(), func(j int) bool {
			return types.CompareForAggregation(must.NotFail(rightSet.Get(j)), value) != types.Less
		})
		if pos == rightSet.Len() || types.CompareForAggregation(must.NotFail(rightSet.Get(pos)), value) != types.Equal {
			return false, nil
		}
	}
	return true, nil
}

func setIsSubsetOperandError(code handlererrors.ErrorCode, position string, value any) error {
	return handlererrors.NewCommandErrorMsg(code, fmt.Sprintf("both operands of $setIsSubset must be arrays. %s argument is of type: %s",
		position, setOperandType(value)))
}

// evalSets evaluates each argument to an array and returns their elements.
//
// The second return value reports whether any argument resolved to Null, which
// callers translate into the operator-specific null/error behaviour.
func evalSets(op string, args []any, doc *types.Document) ([][]any, bool, error) {
	sets := make([][]any, 0, len(args))

	for _, arg := range args {
		v, err := evaluateExpression(arg, doc)
		if err != nil {
			return nil, false, err
		}

		if isNullValue(v) {
			return nil, true, nil
		}

		arr, ok := v.(*types.Array)
		if !ok {
			return nil, false, newOperatorError(
				ErrArgsInvalidLen,
				op,
				fmt.Sprintf("All operands of %s must be arrays. One argument is of type: %s", op, handlerparams.AliasFromType(v)),
			)
		}

		elems := make([]any, 0, arr.Len())

		iter := arr.Iterator()

		for {
			_, elem, err := iter.Next()
			if errors.Is(err, iterator.ErrIteratorDone) {
				break
			}

			if err != nil {
				iter.Close()
				return nil, false, lazyerrors.Error(err)
			}

			elems = append(elems, elem)
		}

		iter.Close()

		sets = append(sets, elems)
	}

	return sets, false, nil
}

// containsValue reports whether set contains a value equal to v (by value equality).
func containsValue(set []any, v any) bool {
	for _, e := range set {
		if types.CompareForAggregation(e, v) == types.Equal {
			return true
		}
	}

	return false
}

// appendUnique appends every value that is not already present (by value
// equality) to dst and returns the result.
func appendUnique(dst []any, values ...any) []any {
	for _, v := range values {
		if !containsValue(dst, v) {
			dst = append(dst, v)
		}
	}

	return dst
}

// sortedArray gives set results a deterministic BSON value order.
func sortedArray(values []any) *types.Array {
	sort.SliceStable(values, func(i, j int) bool {
		return types.CompareForAggregation(values[i], values[j]) == types.Less
	})

	res := types.MakeArray(len(values))
	res.Append(values...)

	return res
}

// check interfaces
var (
	_ Operator = (*setUnion)(nil)
	_ Operator = (*setIntersection)(nil)
	_ Operator = (*setDifference)(nil)
	_ Operator = (*setEquals)(nil)
	_ Operator = (*setIsSubset)(nil)
)
