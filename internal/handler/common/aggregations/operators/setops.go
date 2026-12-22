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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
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

// Process implements Operator interface.
func (o *setDifference) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *setDifference) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	return evalSets(ctx, "$setDifference", o.args, doc)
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
	return o.processWithContext(context.Background(), doc)
}

func (o *setEquals) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	first, firstIndex := o.cached, o.cachedIndex
	if first == nil {
		var err error
		first, err = evaluateSetEqualsOperand(ctx, o.args[0], doc, 0)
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
	return sortedSetContext(ctx, array)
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
		if i == 0 || types.CompareForAggregation(values[i-1], value) != types.Equal {
			result.Append(value)
		}
	}
	return result, nil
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
	return o.processWithContext(context.Background(), doc)
}

func (o *setIsSubset) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	left, err := EvaluateExpressionPreservingMissingContext(ctx, o.left, doc)
	if err != nil {
		return nil, err
	}

	rightSet := o.cachedRight
	var right any
	leftError := handlererrors.ErrorCode(17310)
	if rightSet == nil {
		// Both operands are evaluated before type validation.
		right, err = EvaluateExpressionPreservingMissingContext(ctx, o.right, doc)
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
		rightSet, err = sortedSetContext(ctx, rightArray)
		if err != nil {
			return nil, err
		}
	}

	for i := 0; i < leftArray.Len(); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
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

// evalSets combines sorted, distinct operands in argument order.
func evalSets(ctx context.Context, op string, args []any, doc *types.Document) (any, error) {
	var result *types.Array
	for i, arg := range args {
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
			switch op {
			case "$setIntersection":
				code = 17047
			case "$setDifference":
				position := "First"
				code = 17048
				if i == 1 {
					position = "Second"
					code = 17049
				}
				return nil, handlererrors.NewCommandErrorMsg(code, fmt.Sprintf("both operands of $setDifference must be arrays. %s argument is of type: %s", position, handlerparams.AliasFromType(v)))
			}
			return nil, handlererrors.NewCommandErrorMsg(code,
				fmt.Sprintf("All operands of %s must be arrays. One argument is of type: %s", op, handlerparams.AliasFromType(v)))
		}
		set, err := sortedSetContext(ctx, arr)
		if err != nil {
			return nil, err
		}
		if result == nil {
			result = set
			continue
		}
		result, err = mergeSets(ctx, op, result, set)
		if err != nil {
			return nil, err
		}
	}
	if result == nil {
		return types.MakeArray(0), nil
	}
	return result, nil
}

// mergeSets retains the first operand's BSON representation for equal values.
func mergeSets(ctx context.Context, op string, left, right *types.Array) (*types.Array, error) {
	result := types.MakeArray(left.Len())
	i, j := 0, 0
	for i < left.Len() || j < right.Len() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var order types.CompareResult
		switch {
		case i == left.Len():
			order = types.Greater
		case j == right.Len():
			order = types.Less
		default:
			order = types.CompareForAggregation(must.NotFail(left.Get(i)), must.NotFail(right.Get(j)))
		}
		switch order {
		case types.Less:
			if op != "$setIntersection" {
				result.Append(must.NotFail(left.Get(i)))
			}
			i++
		case types.Greater:
			if op == "$setUnion" {
				result.Append(must.NotFail(right.Get(j)))
			}
			j++
		case types.Equal:
			if op != "$setDifference" {
				result.Append(must.NotFail(left.Get(i)))
			}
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
