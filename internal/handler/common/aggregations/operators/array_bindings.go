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
	"slices"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

type arrayBindings struct {
	element, accumulator, index string
}

func isArrayBindingOption(key string) bool {
	return key == "as" || key == "arrayIndexAs" || key == "valueAs"
}

// arrayOperatorOperands lists expression options in MongoDB's optimization order.
func arrayOperatorOperands(operator string) []string {
	switch operator {
	case "$map":
		return []string{"input", "in"}
	case "$filter":
		return []string{"input", "cond", "limit"}
	case "$reduce":
		return []string{"input", "initialValue", "in"}
	case "$zip":
		return []string{"inputs", "defaults"}
	default:
		return nil
	}
}

// MongoDB reports unknown options before missing operands and validates
// variable names only after all required operands are present.
func validateArrayOptions(operator string, spec *types.Document) error {
	return validateArrayOperands(operator, spec, nil)
}

func validateArrayOperands(operator string, spec *types.Document, validate func(any) error) error {
	operands := arrayOperatorOperands(operator)
	for _, key := range spec.Keys() {
		if slices.Contains(operands, key) {
			// $reduce parses expressions in BSON order before checking for
			// missing options. $map and $filter collect their options first.
			if validate != nil {
				operand, _ := spec.Get(key)
				if err := validate(operand); err != nil {
					return err
				}
			}
			continue
		}
		if key == "as" || key == "arrayIndexAs" || (key == "valueAs" && operator == "$reduce") {
			continue
		}
		switch operator {
		case "$reduce":
			return handlererrors.NewCommandErrorMsg(40076, "$reduce found an unknown argument: "+key)
		case "$filter":
			return handlererrors.NewCommandErrorMsg(28647, "Unrecognized parameter to $filter: "+key)
		default:
			return handlererrors.NewCommandErrorMsg(16879, "Unrecognized parameter to $map: "+key)
		}
	}

	return nil
}

func parseArrayBindings(operator string, spec *types.Document) (arrayBindings, error) {
	element, err := arrayBindingName(spec, "as", "this")
	if err != nil {
		return arrayBindings{}, err
	}
	index, err := arrayBindingName(spec, "arrayIndexAs", "IDX")
	if err != nil {
		return arrayBindings{}, err
	}
	bindings := arrayBindings{element: element, index: index}
	switch operator {
	case "$reduce":
		bindings.accumulator, err = arrayBindingName(spec, "valueAs", "value")
		if err != nil {
			return arrayBindings{}, err
		}
		var names []string
		for _, option := range []string{"as", "valueAs", "arrayIndexAs"} {
			if name, ok := readArrayBindingName(spec, option); ok {
				for _, previous := range names {
					if previous == name {
						return arrayBindings{}, handlererrors.NewCommandErrorMsg(9298401, "Cannot define variables with the same name "+name)
					}
				}
				names = append(names, name)
			}
		}
	case "$map", "$filter":
		if element == index {
			code := handlererrors.ErrorCode(9375801)
			if operator == "$filter" {
				code = 9375802
			}
			return arrayBindings{}, handlererrors.NewCommandErrorMsg(code, "'as' and 'arrayIndexAs' cannot have the same name")
		}
	}
	return bindings, nil
}

func readArrayBindingName(spec *types.Document, option string) (string, bool) {
	value, _ := spec.Get(option)
	name, ok := value.(string)
	return name, ok
}

func arrayBindingName(spec *types.Document, option, defaultName string) (string, error) {
	if !spec.Has(option) {
		return defaultName, nil
	}
	// A present non-string option is parsed as an empty variable name.
	name, _ := readArrayBindingName(spec, option)
	if message := VariableNameErrorMessage(name, true); message != "" {
		return "", handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, message)
	}
	return name, nil
}

func (b arrayBindings) bind(expr any, index int, element, accumulator any) (any, error) {
	bound, err := bindVars(expr, b.index, int32(index))
	if err != nil {
		return nil, err
	}
	if b.accumulator != "" {
		bound, err = bindVars(bound, b.accumulator, accumulator)
		if err != nil {
			return nil, err
		}
	}
	return bindVars(bound, b.element, element)
}
