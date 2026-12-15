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
	"fmt"
	"maps"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ConstantBindings evaluates command variables once, without an input document.
func ConstantBindings(bindings *types.Document) (*types.Document, error) {
	vars := types.MakeDocument(bindings.Len())
	for _, name := range bindings.Keys() {
		if !validConstantName(name) {
			return nil, constantError(fmt.Sprintf("Invalid let variable name %q", name))
		}
		expr := must.NotFail(bindings.Get(name))
		value, err := EvaluateConstant(expr, vars)
		if err != nil {
			return nil, err
		}
		vars.Set(name, value)
	}
	return vars, nil
}

// UpdateConstants extends the command variables with the BSON constants of an
// individual update statement.
func UpdateConstants(constants, inherited *types.Document) (*types.Document, error) {
	vars := inherited.DeepCopy()
	for _, name := range constants.Keys() {
		if !validConstantName(name) {
			return nil, constantError(fmt.Sprintf("Invalid constant name %q", name))
		}
		vars.Set(name, must.NotFail(constants.Get(name)))
	}
	return vars, nil
}

func validConstantName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if r >= 'a' && r <= 'z' || r >= 128 {
			continue
		}
		if i == 0 || !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

func constantError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "let")
}

// EvaluateConstant evaluates an expression that may refer to already bound
// variables. A document field reference is invalid in this context.
func EvaluateConstant(expr any, variables *types.Document) (any, error) {
	return evaluateBound(expr, variables, nil)
}

// LookupBindings evaluates every declaration against the outer document and
// the enclosing variables. Sibling declarations do not see one another.
func LookupBindings(bindings, inherited, input *types.Document) (*types.Document, error) {
	if inherited == nil {
		inherited = types.MakeDocument(0)
	}
	vars := inherited.DeepCopy()
	for _, name := range bindings.Keys() {
		if !validConstantName(name) {
			return nil, constantError(fmt.Sprintf("Invalid let variable name %q", name))
		}
		value, err := evaluateBound(must.NotFail(bindings.Get(name)), inherited, input)
		if err != nil {
			return nil, err
		}
		vars.Set(name, value)
	}
	return vars, nil
}

func evaluateBound(expr any, variables, input *types.Document) (any, error) {
	bound, err := replaceConstantReferences(expr, variables, input, nil)
	if err != nil {
		return nil, err
	}
	if input == nil {
		input = types.MakeDocument(0)
	}
	return evaluateExpression(bound, input)
}

// BindLookupExpression resolves outer variables while preserving foreign field references.
func BindLookupExpression(expr any, variables *types.Document) (any, error) {
	return replaceConstantReferences(expr, variables, nil, map[string]bool{"ROOT": true, "CURRENT": true, "REMOVE": true})
}

func replaceConstantReferences(expr any, variables, input *types.Document, deferred map[string]bool) (any, error) {
	switch value := expr.(type) {
	case string:
		reference, variable := strings.CutPrefix(value, "$$")
		if !variable {
			if input == nil && deferred == nil && strings.HasPrefix(value, "$") {
				return nil, constantError("A constant expression cannot reference an input document field: " + value)
			}
			return expr, nil
		}

		name, path, nested := strings.Cut(reference, ".")
		if deferred[name] {
			if nested && (name == "ROOT" || name == "CURRENT") {
				return "$" + path, nil
			}
			return expr, nil
		}
		var resolved any
		var err error
		if input != nil && (name == "ROOT" || name == "CURRENT") {
			resolved = input
		} else {
			resolved, err = variables.Get(name)
			if err != nil {
				return nil, constantError("Use of undefined variable: " + name)
			}
		}
		if nested {
			if doc, ok := resolved.(*types.Document); ok {
				resolved, err = evaluateExpression("$"+path, doc)
				if err != nil {
					return nil, err
				}
			} else {
				resolved = types.Null
			}
		}
		// Wrap values in $literal so a bound string is never parsed as a field path.
		return constantLiteral(resolved), nil

	case *types.Document:
		if value.Len() == 1 && (value.Has("$literal") || value.Has("$const")) {
			if deferred != nil {
				return value, nil
			}
			return constantLiteral(must.NotFail(value.Get(value.Command()))), nil
		}
		if value.Len() == 1 && value.Has("$let") {
			expr := must.NotFail(value.Get("$let"))
			// $let evaluates all declarations in the outer scope before binding them.
			op, err := newLet(expr)
			if err != nil {
				return nil, err
			}
			if deferred != nil {
				declaration := op.(*letOp)
				scoped := maps.Clone(deferred)
				local := types.MakeDocument(declaration.vars.Len())
				for _, name := range declaration.vars.Keys() {
					bound, err := replaceConstantReferences(must.NotFail(declaration.vars.Get(name)), variables, input, deferred)
					if err != nil {
						return nil, err
					}
					local.Set(name, bound)
					scoped[name] = true
				}
				body, err := replaceConstantReferences(declaration.in, variables, input, scoped)
				if err != nil {
					return nil, err
				}
				return types.NewDocument("$let", must.NotFail(types.NewDocument("vars", local, "in", body)))
			}
			local := variables.DeepCopy()
			declaration := op.(*letOp)
			for _, name := range declaration.vars.Keys() {
				if !validConstantName(name) {
					return nil, constantError(fmt.Sprintf("Invalid let variable name %q", name))
				}
				bound, err := evaluateBound(must.NotFail(declaration.vars.Get(name)), variables, input)
				if err != nil {
					return nil, err
				}
				local.Set(name, bound)
			}
			result, err := evaluateBound(declaration.in, local, input)
			if err != nil {
				return nil, err
			}
			return constantLiteral(result), nil
		}

		if deferred != nil && value.Len() == 1 {
			switch name := value.Command(); name {
			case "$map", "$filter", "$reduce":
				if spec, ok := must.NotFail(value.Get(name)).(*types.Document); ok {
					return bindLookupArrayOperator(name, spec, variables, deferred)
				}
			}
		}

		replacement := types.MakeDocument(value.Len())
		for _, key := range value.Keys() {
			inner := must.NotFail(value.Get(key))
			bound, err := replaceConstantReferences(inner, variables, input, deferred)
			if err != nil {
				return nil, err
			}
			replacement.Set(key, bound)
		}
		return replacement, nil

	case *types.Array:
		replacement := types.MakeArray(value.Len())
		for i := 0; i < value.Len(); i++ {
			bound, err := replaceConstantReferences(must.NotFail(value.Get(i)), variables, input, deferred)
			if err != nil {
				return nil, err
			}
			replacement.Append(bound)
		}
		return replacement, nil
	}
	return expr, nil
}

func constantLiteral(value any) *types.Document {
	// NewOperator unwraps a positional argument array. Wrap the literal in
	// a singleton argument array to preserve an array value as one argument.
	return must.NotFail(types.NewDocument("$literal", must.NotFail(types.NewArray(value))))
}

// bindLookupArrayOperator preserves variables introduced by the array operator
// while resolving inherited references in both the input and the body.
func bindLookupArrayOperator(operator string, spec, vars *types.Document, deferred map[string]bool) (*types.Document, error) {
	scoped := maps.Clone(deferred)
	name := "this"
	if alias, err := spec.Get("as"); err == nil {
		if alias, ok := alias.(string); ok {
			name = alias
		}
	}
	scoped[name] = true
	if operator == "$reduce" {
		scoped["value"] = true
	}

	result := types.MakeDocument(spec.Len())
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		if key != "as" {
			scope := deferred
			if key == "in" || key == "cond" {
				scope = scoped
			}
			var err error
			value, err = replaceConstantReferences(value, vars, nil, scope)
			if err != nil {
				return nil, err
			}
		}
		result.Set(key, value)
	}
	return types.NewDocument(operator, result)
}
