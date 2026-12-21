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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// getField resolves a field name and reads the corresponding exact key.
type getField struct {
	field any
	input any
}

// newGetField accepts a shorthand expression or a document with field and input options.
func newGetField(args ...any) (Operator, error) {
	return parseGetField(args[0], nil)
}

func parseGetField(arg any, validate func(any) error) (Operator, error) {
	spec, ok := arg.(*types.Document)
	if !ok || (spec.Len() > 0 && strings.HasPrefix(spec.Command(), "$")) {
		if validate != nil {
			if err := validate(arg); err != nil {
				return nil, err
			}
		}
		return &getField{field: arg, input: "$$CURRENT"}, nil
	}

	op := new(getField)
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		switch key {
		case "field":
			op.field = value
		case "input":
			op.input = value
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGetFieldUnknownOption,
				fmt.Sprintf("$getField found an unknown argument: %s", key))
		}
		if validate != nil {
			if err := validate(value); err != nil {
				return nil, err
			}
		}
	}
	if op.field == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGetFieldMissingField, "$getField requires 'field' to be specified")
	}
	if op.input == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGetFieldMissingInput, "$getField requires 'input' to be specified")
	}

	return op, nil
}

// Process implements Operator interface.
func (o *getField) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *getField) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	field, err := EvaluateExpressionPreservingMissingContext(ctx, o.field, doc)
	if err != nil {
		return nil, err
	}
	name, ok := field.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGetFieldNameType,
			"$getField requires 'field' to evaluate to type String")
	}

	value, err := EvaluateExpressionPreservingMissingContext(ctx, o.input, doc)
	if err != nil || value == nil {
		return nil, err
	}
	if isNullValue(value) {
		return types.Null, nil
	}
	input, ok := value.(*types.Document)
	if !ok {
		return nil, nil
	}

	res, _ := input.Get(name)
	return res, nil
}

// setField implements both $setField and $unsetField.
type setField struct {
	field string
	input any
	value any
}

// newSetField returns the $setField operator.
func newSetField(args ...any) (Operator, error) {
	return parseSetField("$setField", args[0], nil)
}

// newUnsetField returns the $unsetField operator.
func newUnsetField(args ...any) (Operator, error) {
	return parseSetField("$unsetField", args[0], nil)
}

// parseSetField validates the options and extracts the constant key.
func parseSetField(name string, arg any, validate func(any) error) (Operator, error) {
	spec, ok := arg.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldSpecType,
			fmt.Sprintf("%s only supports an object as its argument", name))
	}

	var field, input, value any
	unset := name == "$unsetField"
	for _, key := range spec.Keys() {
		operand := must.NotFail(spec.Get(key))
		switch {
		case key == "field":
			field = operand
		case key == "input":
			input = operand
		case key == "value" && !unset:
			value = operand
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldUnknownOption,
				fmt.Sprintf("%s found an unknown argument: %s", name, key))
		}
		if validate != nil {
			if err := validate(operand); err != nil {
				return nil, err
			}
		}
	}
	if field == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldMissingField,
			fmt.Sprintf("%s requires 'field' to be specified", name))
	}
	if unset {
		value = "$$REMOVE"
	}
	if value == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldMissingValue, "$setField requires 'value' to be specified")
	}
	if input == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldMissingInput,
			fmt.Sprintf("%s requires 'input' to be specified", name))
	}

	if literal, ok := field.(*types.Document); ok && literal.Len() == 1 && (literal.Has("$literal") || literal.Has("$const")) {
		field = must.NotFail(literal.Get(literal.Command()))
	} else {
		switch v := field.(type) {
		case string:
			if strings.HasPrefix(v, "$") {
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldFieldPath,
					fmt.Sprintf("%s is a field path reference which is not allowed in this context. Did you mean {$literal: %s}?", quoteDiagnostic(v), quoteDiagnostic(v)))
			}
		case *types.Document, *types.Array:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldNonConstant,
				fmt.Sprintf("%s requires 'field' to evaluate to a constant, but got a non-constant argument", name))
		}
	}

	key, ok := field.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldNameType,
			fmt.Sprintf("%s requires 'field' to evaluate to type String", name))
	}
	if strings.IndexByte(key, 0) >= 0 {
		return nil, handlererrors.NewCommandErrorMsg(9534700, name+" field name cannot contain an embedded null byte")
	}
	return &setField{field: key, input: input, value: value}, nil
}

// Process implements Operator interface.
func (o *setField) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *setField) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	inputVal, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(inputVal) {
		return types.Null, nil
	}
	input, ok := inputVal.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSetFieldInputType,
			"$setField requires 'input' to evaluate to type Object")
	}

	value, err := EvaluateExpressionPreservingMissingContext(ctx, o.value, doc)
	if err != nil {
		return nil, err
	}
	res := input.DeepCopy()
	if value == nil {
		res.Remove(o.field)
	} else {
		res.Set(o.field, value)
	}
	return res, nil
}

// check interfaces
var (
	_ Operator = (*getField)(nil)
	_ Operator = (*setField)(nil)
)
