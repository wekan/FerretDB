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
	"errors"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// AddFieldsIterator returns an iterator that adds a new field to the underlying iterator.
// It will be added to the given closer.
//
// Next method returns the next document after adding the new field to the document.
//
// Close method closes the underlying iterator.
func AddFieldsIterator(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser, newField *types.Document) types.DocumentsIterator { //nolint:lll // for readability
	res := &addFieldsIterator{
		ctx:      ctx,
		iter:     iter,
		newField: newField,
	}
	closer.Add(res)

	return res
}

// addFieldsIterator is returned by AddFieldsIterator.
type addFieldsIterator struct {
	ctx      context.Context
	iter     types.DocumentsIterator
	newField *types.Document
}

// Next implements iterator.Interface. See addFieldsIterator for details.
func (iter *addFieldsIterator) Next() (struct{}, *types.Document, error) {
	var unused struct{}

	_, doc, err := iter.iter.Next()
	if err != nil {
		return unused, nil, lazyerrors.Error(err)
	}

	source := doc
	doc = source.DeepCopy()
	for _, key := range iter.newField.Keys() {
		expr := must.NotFail(iter.newField.Get(key))
		value, err := evaluateAddedFieldContext(iter.ctx, expr, source)
		if err = processAddFieldsError(err); err != nil {
			return unused, nil, err
		}
		path := strings.Split(key, ".")
		// A dotted missing assignment still constructs its parents. Treat
		// "a.b": "$$REMOVE" like "a": {"b": "$$REMOVE"} so only the leaf
		// is removed, including when traversing arrays of scalars.
		if last := len(path) - 1; last > 0 && value == nil {
			value = addedObject{{name: path[last]}}
			path = path[:last]
		}
		setAddedField(doc, path, value)
	}

	return unused, doc, nil
}

type addedField struct {
	name  string
	value any
}

// addedObject represents nested assignments in the stage specification.
// Objects returned by expressions such as $literal remain ordinary values.
type addedObject []addedField

// evaluateAddedFieldContext preserves missing values for standalone field references.
func evaluateAddedFieldContext(ctx context.Context, expr any, source *types.Document) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if doc, ok := expr.(*types.Document); ok && doc.Len() != 0 && !operators.IsOperator(doc) {
		fields := make(addedObject, 0, doc.Len())
		for _, name := range doc.Keys() {
			value, err := evaluateAddedFieldContext(ctx, must.NotFail(doc.Get(name)), source)
			if err != nil {
				return nil, err
			}
			fields = append(fields, addedField{name: name, value: value})
		}
		return fields, nil
	}
	if name, ok := expr.(string); ok && strings.HasPrefix(name, "$") {
		if name == "$$REMOVE" {
			return nil, nil
		}
		expression, err := aggregations.NewExpression(name, nil)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, err.Error())
		}
		value, _ := expression.Evaluate(source)
		return value, nil
	}
	return operators.EvaluateExpressionPreservingMissingContext(ctx, expr, source)
}

// SetAggregationField writes an evaluated value through an aggregation
// output path. Array elements receive independent copies of composite values.
func SetAggregationField(doc *types.Document, path []string, value any) {
	setAddedField(doc, path, value)
}

func setAddedField(doc *types.Document, path []string, value any) {
	field := path[0]
	object, isObject := value.(addedObject)
	if len(path) == 1 && !isObject {
		switch v := value.(type) {
		case nil:
			doc.Remove(field)
		case *types.Array:
			doc.Set(field, v.DeepCopy())
		case *types.Document:
			doc.Set(field, v.DeepCopy())
		default:
			doc.Set(field, v)
		}
		return
	}
	apply := func(child *types.Document) {
		if len(path) == 1 {
			for _, member := range object {
				setAddedField(child, []string{member.name}, member.value)
			}
		} else {
			setAddedField(child, path[1:], value)
		}
	}
	child, _ := doc.Get(field)
	switch v := child.(type) {
	case *types.Document:
		apply(v)
	case *types.Array:
		applyAddedArray(v, apply, value == nil)
	default:
		if value != nil {
			nested := types.MakeDocument(1)
			apply(nested)
			doc.Set(field, nested)
		}
	}
}

func applyAddedArray(a *types.Array, apply func(*types.Document), remove bool) {
	for i := range a.Len() {
		switch child := must.NotFail(a.Get(i)).(type) {
		case *types.Array:
			applyAddedArray(child, apply, remove)
		case *types.Document:
			apply(child)
		default:
			if !remove {
				nested := types.MakeDocument(1)
				must.NoError(a.Set(i, nested))
				apply(nested)
			}
		}
	}
}

// Close implements iterator.Interface. See AddFieldsIterator for details.
func (iter *addFieldsIterator) Close() {
	iter.iter.Close()
}

// processAddFieldsError takes internal error related to operator evaluation and
// returns proper CommandError that can be returned by $addFields aggregation stage.
func processAddFieldsError(err error) error {
	if err == nil {
		return nil
	}

	var opErr operators.OperatorError

	if !errors.As(err, &opErr) {
		return err
	}

	switch opErr.Code() {
	case operators.ErrTooManyFields:
		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrAddFieldsExpressionWrongAmountOfArgs,
			"Invalid $addFields :: caused by :: FieldPath field names may not start with '$'."+
				" Consider using $getField or $setField.",
			"$addFields (stage)",
		)
	case operators.ErrNotImplemented:
		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrNotImplemented,
			"Invalid $addFields :: caused by :: "+opErr.Error(),
			"$addFields (stage)",
		)
	case operators.ErrArgsInvalidLen:
		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrOperatorWrongLenOfArgs,
			"Invalid $addFields :: caused by :: "+opErr.Error(),
			"$addFields (stage)",
		)
	case operators.ErrInvalidExpression:
		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrInvalidPipelineOperator,
			"Invalid $addFields :: caused by :: "+opErr.Error(),
			"$addFields (stage)",
		)
	case operators.ErrInvalidNestedExpression:
		return handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrInvalidPipelineOperator,
			"Invalid $addFields :: caused by :: "+opErr.Error(),
			"$addFields (stage)",
		)
	default:
		return lazyerrors.Error(err)
	}
}

// check interfaces
var (
	_ types.DocumentsIterator = (*addFieldsIterator)(nil)
)
