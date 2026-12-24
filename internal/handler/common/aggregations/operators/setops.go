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
	"context"
	"fmt"
	"sort"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/sortutil"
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
	return o.processWithContext(context.Background(), doc)
}

func (o *setUnion) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	return evalSets(ctx, "$setUnion", o.args, doc)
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
	return o.processWithContext(context.Background(), doc)
}

func (o *setIntersection) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	return evalSets(ctx, "$setIntersection", o.args, doc)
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

// Bound the initial sort buffer before adding operand lengths. Larger
// differences grow through append as entries survive filtering.
const setDifferencePreallocLimit = 4096

func setDifferenceCapacity(left, right int) int {
	if left >= setDifferencePreallocLimit || right >= setDifferencePreallocLimit-left {
		return setDifferencePreallocLimit
	}
	return left + right
}

// Process implements Operator interface.
func (o *setDifference) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *setDifference) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	// Both expressions run before null propagation and type validation.
	lhs, err := EvaluateExpressionContext(ctx, o.args[0], doc)
	if err != nil {
		return nil, err
	}
	rhs, err := EvaluateExpressionContext(ctx, o.args[1], doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(lhs) || isNullValue(rhs) {
		return types.Null, nil
	}
	left, ok := lhs.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(17048, "both operands of $setDifference must be arrays. First argument is of type: "+handlerparams.AliasFromType(lhs))
	}
	right, ok := rhs.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(17049, "both operands of $setDifference must be arrays. Second argument is of type: "+handlerparams.AliasFromType(rhs))
	}
	if left.Len() == 0 {
		return types.MakeArray(0), nil
	}

	// Only dynamic exclusions need to participate in the sort. They precede
	// left-hand values on ties, so a group starting at -1 is excluded.
	var excluded *types.Array
	if literal, ok := o.args[1].(*types.Document); ok {
		excluded = literal.AggregationSet().Keys(ctx)
	}
	if excluded != nil {
		right = nil
	}
	type entry struct {
		key   any
		index int
	}
	locale := aggregations.ReadCollation(ctx)
	entries := make([]entry, 0, setDifferenceCapacity(left.Len(), right.Len()))
	for i := range right.Len() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries = append(entries, entry{locale.Key(must.NotFail(right.Get(i))), -1})
	}
	for i := range left.Len() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := locale.Key(must.NotFail(left.Get(i)))
		if excluded != nil && setContainsKey(excluded, key) {
			continue
		}
		entries = append(entries, entry{key, i})
	}
	ordered, err := sortutil.StableSortContext(ctx, entries, func(a, b entry) int { return int(types.CompareForAggregation(a.key, b.key)) })
	if err != nil {
		return nil, err
	}
	keep := make([]bool, left.Len())
	for i, e := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.index >= 0 && (i == 0 || types.CompareForAggregation(ordered[i-1].key, e.key) != types.Equal) {
			keep[e.index] = true
		}
	}
	result := types.MakeArray(0)
	for i, include := range keep {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if include {
			result.Append(must.NotFail(left.Get(i)))
		}
	}
	return result, nil
}

// setEquals represents `$setEquals` operator.
type setEquals struct {
	args        []any
	cached      *types.PreparedSet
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
	return o.processWithContext(context.Background(), doc)
}

func (o *setEquals) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	first, firstIndex := o.cached.Keys(ctx), o.cachedIndex
	if first == nil {
		var err error
		first, err = evaluateSetEqualsOperand(ctx, o.args[firstIndex], doc, firstIndex)
		if err != nil {
			return nil, err
		}
	}

	for i, arg := range o.args {
		if i == firstIndex {
			continue
		}
		other, err := evaluateSetEqualsOperand(ctx, arg, doc, i)
		if err != nil {
			return nil, err
		}
		if first.Len() != other.Len() {
			return false, nil
		}
		for j := 0; j < first.Len(); j++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if types.CompareForAggregation(must.NotFail(first.Get(j)), must.NotFail(other.Get(j))) != types.Equal {
				return false, nil
			}
		}
	}
	return true, nil
}

func evaluateSetEqualsOperand(ctx context.Context, arg any, doc *types.Document, index int) (*types.Array, error) {
	value, err := EvaluateExpressionPreservingMissingContext(ctx, arg, doc)
	if err != nil {
		return nil, err
	}
	array, ok := value.(*types.Array)
	if !ok {
		return nil, setEqualsOperandError(17044, index, value)
	}
	return sortedSetKeys(ctx, array)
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

// Boolean set operators need only the comparison keys. Transform each
// element once, including nested values, before sorting and deduplication.
func sortedSetKeys(ctx context.Context, array *types.Array) (*types.Array, error) {
	locale := aggregations.ReadCollation(ctx)
	if locale == nil {
		return sortedSetContext(ctx, array)
	}
	keys := types.MakeArray(array.Len())
	for i := range array.Len() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		keys.Append(locale.Key(must.NotFail(array.Get(i))))
	}
	return sortedSetContext(aggregations.WithCollation(ctx, nil), keys)
}

func sortedSetContext(ctx context.Context, array *types.Array) (*types.Array, error) {
	values, err := sortedValues(ctx, array, types.CompareForAggregation)
	if err != nil {
		return nil, err
	}
	result := types.MakeArray(len(values))
	for i, value := range values {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i == 0 || compareOperands(ctx, values[i-1], value) != types.Equal {
			result.Append(value)
		}
	}
	return result, nil
}

// setIsSubset represents `$setIsSubset` operator.
type setIsSubset struct {
	left, right any
	cachedRight *types.PreparedSet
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
	return o.processWithContext(context.Background(), doc)
}

func (o *setIsSubset) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	left, err := EvaluateExpressionPreservingMissingContext(ctx, o.left, doc)
	if err != nil {
		return nil, err
	}

	rightSet := o.cachedRight.Keys(ctx)
	var right any
	leftError := handlererrors.ErrorCode(17310)
	if rightSet == nil {
		// Both operands are evaluated before type validation.
		right, err = EvaluateExpressionPreservingMissingContext(ctx, o.right, doc)
		if err != nil {
			return nil, err
		}
		if o.cachedRight == nil {
			leftError = 17046
		}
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
		rightSet, err = sortedSetKeys(ctx, rightArray)
		if err != nil {
			return nil, err
		}
	}

	locale := aggregations.ReadCollation(ctx)
	for i := 0; i < leftArray.Len(); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value := locale.Key(must.NotFail(leftArray.Get(i)))
		if !setContainsKey(rightSet, value) {
			return false, nil
		}
	}
	return true, nil
}

// setContainsKey searches sorted keys already transformed by the caller.
func setContainsKey(set *types.Array, key any) bool {
	pos := sort.Search(set.Len(), func(i int) bool {
		return types.CompareForAggregation(must.NotFail(set.Get(i)), key) != types.Less
	})
	return pos < set.Len() && types.CompareForAggregation(must.NotFail(set.Get(pos)), key) == types.Equal
}

func setIsSubsetOperandError(code handlererrors.ErrorCode, position string, value any) error {
	return handlererrors.NewCommandErrorMsg(code, fmt.Sprintf("both operands of $setIsSubset must be arrays. %s argument is of type: %s",
		position, setOperandType(value)))
}

// mergeSet keeps the BSON representative beside its comparison key.
// Binary comparisons can share the same array for both.
type mergeSet struct{ keys, values *types.Array }

func newMergeSet(n int, collated bool) mergeSet {
	values := types.MakeArray(n)
	keys := values
	if collated {
		keys = types.MakeArray(n)
	}
	return mergeSet{keys, values}
}

func (s mergeSet) append(key, value any) {
	if s.keys != s.values {
		s.keys.Append(key)
	}
	s.values.Append(value)
}

func sortedMergeSet(ctx context.Context, array *types.Array) (mergeSet, error) {
	locale := aggregations.ReadCollation(ctx)
	if locale == nil {
		values, err := sortedSetContext(ctx, array)
		return mergeSet{values, values}, err
	}
	ordered, err := sortedCollationEntries(ctx, array, locale, types.CompareForAggregation)
	if err != nil {
		return mergeSet{}, err
	}
	result := newMergeSet(len(ordered), true)
	for i, row := range ordered {
		if err := ctx.Err(); err != nil {
			return mergeSet{}, err
		}
		if i == 0 || types.CompareForAggregation(ordered[i-1].key, row.key) != types.Equal {
			result.append(row.key, row.value)
		}
	}
	return result, nil
}

// evalSets combines sorted, distinct operands in argument order.
func evalSets(ctx context.Context, op string, args []any, doc *types.Document) (any, error) {
	var result mergeSet
	for _, arg := range args {
		v, err := EvaluateExpressionContext(ctx, arg, doc)
		if err != nil {
			return nil, err
		}
		if isNullValue(v) {
			return types.Null, nil
		}
		arr, ok := v.(*types.Array)
		if !ok {
			code := handlererrors.ErrorCode(17043)
			if op == "$setIntersection" {
				code = 17047
			}
			return nil, handlererrors.NewCommandErrorMsg(code,
				fmt.Sprintf("All operands of %s must be arrays. One argument is of type: %s", op, handlerparams.AliasFromType(v)))
		}
		var set mergeSet
		if literal, ok := arg.(*types.Document); ok {
			cached := literal.AggregationSet()
			set = mergeSet{cached.Keys(ctx), cached.Values(ctx)}
		}
		if set.values == nil {
			set, err = sortedMergeSet(ctx, arr)
			if err != nil {
				return nil, err
			}
		}
		if result.values == nil {
			result = set
			continue
		}
		result, err = mergeSets(ctx, op, result, set)
		if err != nil {
			return nil, err
		}
	}
	if result.values == nil {
		return types.MakeArray(0), nil
	}
	return result.values, nil
}

// mergeSets retains the first operand's BSON representation for equal values.
func mergeSets(ctx context.Context, op string, left, right mergeSet) (mergeSet, error) {
	result := newMergeSet(left.keys.Len(), aggregations.ReadCollation(ctx) != nil)
	i, j := 0, 0
	for i < left.keys.Len() || j < right.keys.Len() {
		if err := ctx.Err(); err != nil {
			return mergeSet{}, err
		}
		var order types.CompareResult
		switch {
		case i == left.keys.Len():
			order = types.Greater
		case j == right.keys.Len():
			order = types.Less
		default:
			order = types.CompareForAggregation(must.NotFail(left.keys.Get(i)), must.NotFail(right.keys.Get(j)))
		}
		switch order {
		case types.Less:
			if op != "$setIntersection" {
				result.append(must.NotFail(left.keys.Get(i)), must.NotFail(left.values.Get(i)))
			}
			i++
		case types.Greater:
			if op == "$setUnion" {
				result.append(must.NotFail(right.keys.Get(j)), must.NotFail(right.values.Get(j)))
			}
			j++
		case types.Equal:
			result.append(must.NotFail(left.keys.Get(i)), must.NotFail(left.values.Get(i)))
			i++
			j++
		}
	}
	return result, nil
}

// check interfaces
var (
	_ Operator = (*setUnion)(nil)
	_ Operator = (*setIntersection)(nil)
	_ Operator = (*setDifference)(nil)
	_ Operator = (*setEquals)(nil)
	_ Operator = (*setIsSubset)(nil)
)
