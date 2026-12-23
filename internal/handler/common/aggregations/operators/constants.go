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
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// ConstantBindings evaluates command variables once, without an input document.
func ConstantBindings(bindings *types.Document) (*types.Document, error) {
	return ConstantBindingsContext(context.Background(), bindings)
}

// ConstantBindingsContext propagates operation cancellation during variable substitution.
func ConstantBindingsContext(ctx context.Context, bindings *types.Document) (*types.Document, error) {
	vars := types.MakeDocument(bindings.Len())
	iter := bindings.Iterator()
	defer iter.Close()
	for {
		name, expr, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			return vars, nil
		}
		if err != nil {
			return nil, err
		}
		if message := VariableNameErrorMessage(name, true); message != "" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Invalid 'let' parameter :: caused by :: "+message)
		}
		value, err := evaluateBound(ctx, expr, vars, nil)
		if err != nil {
			return nil, err
		}
		vars.Set(name, value)
	}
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
	return VariableNameErrorMessage(name, true) == ""
}

// VariableNameErrorMessage returns the syntax error for a variable name, if any.
// References may start with an uppercase letter to support system variables.
func VariableNameErrorMessage(name string, declaration bool) string {
	// CURRENT is a system variable that can be rebound in a local scope.
	if name == "CURRENT" {
		return ""
	}
	if name == "" {
		return "empty variable names are not allowed"
	}
	for i, r := range name {
		if r >= 128 || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' && (!declaration || i != 0) {
			continue
		}
		if i != 0 && (r >= '0' && r <= '9' || r == '_') {
			continue
		}
		if i == 0 {
			return fmt.Sprintf("%s starts with an invalid character for a user variable name", quoteDiagnostic(name))
		}
		return fmt.Sprintf("%s contains an invalid character for a variable name: %q", quoteDiagnostic(name), r)
	}
	return ""
}

func constantFieldReferenceError() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(4890500),
		"Command let Expression tried to access a field, but this is not allowed because"+
			"Command let Expressions run before the query examines any documents.")
}

func constantError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "let")
}

// EvaluateConstant evaluates an expression that may refer to already bound
// variables. A document field reference is invalid in this context.
func EvaluateConstant(expr any, variables *types.Document) (any, error) {
	return EvaluateConstantContext(context.Background(), expr, variables)
}

// EvaluateConstantContext evaluates a constant with operation cancellation.
func EvaluateConstantContext(ctx context.Context, expr any, variables *types.Document) (any, error) {
	return evaluateBound(ctx, expr, variables, nil)
}

// EvaluateWithoutInput evaluates an expression against an empty document with
// the supplied lexical bindings, as used by the $documents source.
func EvaluateWithoutInput(expr any, variables *types.Document) (any, error) {
	return EvaluateWithoutInputContext(context.Background(), expr, variables)
}

// EvaluateWithoutInputContext propagates operation cancellation during variable substitution.
func EvaluateWithoutInputContext(ctx context.Context, expr any, variables *types.Document) (any, error) {
	return evaluateBound(ctx, expr, variables, types.MakeDocument(0))
}

// LookupBindings evaluates every declaration against the outer document and
// the enclosing variables. Sibling declarations do not see one another.
func LookupBindings(ctx context.Context, bindings, inherited, input *types.Document) (*types.Document, error) {
	if inherited == nil {
		inherited = types.MakeDocument(0)
	}
	vars := inherited.DeepCopy()
	for _, name := range bindings.Keys() {
		if !validConstantName(name) {
			return nil, constantError(fmt.Sprintf("Invalid let variable name %q", name))
		}
		value, err := evaluateBound(ctx, must.NotFail(bindings.Get(name)), inherited, input)
		if err != nil {
			return nil, err
		}
		vars.Set(name, value)
	}
	return vars, nil
}

// EvaluateWithCurrent evaluates an expression with separate ROOT and CURRENT documents.
func EvaluateWithCurrent(ctx context.Context, expr any, root, current *types.Document) (any, error) {
	variables := must.NotFail(types.NewDocument("ROOT", root, "CURRENT", current))
	bound, err := replaceConstantReferences(ctx, expr, variables, root, nil, false)
	if err != nil {
		return nil, err
	}
	return EvaluateExpressionPreservingMissingContext(ctx, bound, current)
}

func evaluateBound(ctx context.Context, expr any, variables, input *types.Document) (any, error) {
	bound, err := replaceConstantReferences(ctx, expr, variables, input, nil, input == nil)
	if err != nil {
		return nil, err
	}
	if input == nil {
		input = types.MakeDocument(0)
	}
	return EvaluateExpressionContext(ctx, bound, input)
}

// BindLookupExpression resolves outer variables while preserving foreign field references.
func BindLookupExpression(expr any, variables *types.Document) (any, error) {
	return BindLookupExpressionContext(context.Background(), expr, variables)
}

// BindLookupExpressionContext propagates operation cancellation during variable substitution.
func BindLookupExpressionContext(ctx context.Context, expr any, variables *types.Document) (any, error) {
	return replaceConstantReferences(ctx, expr, variables, nil, map[string]bool{"ROOT": true, "CURRENT": true, "REMOVE": true}, false)
}

// BindWindowBound substitutes command constants without treating runtime
// system variables as constants during window parsing.
func BindWindowBound(ctx context.Context, expr any, variables *types.Document, locals map[string]bool) (any, error) {
	deferred := map[string]bool{
		"ROOT": true, "CURRENT": true, "REMOVE": true, "NOW": true, "CLUSTER_TIME": true, "USER_ROLES": true,
	}
	maps.Copy(deferred, locals)
	return replaceConstantReferences(ctx, expr, variables, nil, deferred, false)
}

// ValidateExpressionVariables checks variable references without substituting values.
func ValidateExpressionVariables(expr any, scope map[string]bool) error {
	_, err := replaceConstantReferences(context.Background(), expr, nil, nil, scope, false)
	return err
}

// ValidateVariableBindings checks declarations in the parent scope and returns
// a child scope. Bindings declared together cannot see one another.
func ValidateVariableBindings(bindings *types.Document, parent map[string]bool) (map[string]bool, error) {
	if bindings.Len() == 0 {
		return parent, nil
	}

	child := make(map[string]bool, len(parent)+bindings.Len())
	maps.Copy(child, parent)
	for _, name := range bindings.Keys() {
		if message := VariableNameErrorMessage(name, true); message != "" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, message)
		}
		if err := ValidateExpressionVariables(must.NotFail(bindings.Get(name)), parent); err != nil {
			return nil, err
		}
		child[name] = true
	}
	return child, nil
}

func replaceConstantReferences(ctx context.Context, expr any, variables, input *types.Document, deferred map[string]bool, constant bool) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch value := expr.(type) {
	case string:
		if value == "$" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGroupInvalidFieldPath, "'$' by itself is not a valid FieldPath")
		}
		reference, variable := strings.CutPrefix(value, "$$")
		if !variable {
			if path, field := strings.CutPrefix(value, "$"); field {
				if err := aggregations.ValidateReferencePath(path); err != nil {
					return nil, err
				}
				if deferred["CURRENT"] {
					return expr, nil
				}
				if current, err := variables.Get("CURRENT"); err == nil {
					return constantReference(resolveBoundPath(current, path)), nil
				}
				if constant {
					return nil, constantFieldReferenceError()
				}
			}
			return expr, nil
		}

		name, path, nested := strings.Cut(reference, ".")
		if message := VariableNameErrorMessage(name, false); message != "" {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, message)
		}
		// Keep explicit ROOT and CURRENT references distinct: a local
		// CURRENT binding must not redirect a ROOT path to another document.
		if available, tracked := deferred["SEARCH_META"]; name == "SEARCH_META" && tracked && !available {
			return nil, handlererrors.NewCommandErrorMsg(6347902, "Can't access $$SEARCH_META without a preceding $search in scope")
		}
		if name == "REMOVE" || deferred[name] || name == "SEARCH_META" && !constant {
			if nested {
				if err := aggregations.ValidateReferencePath(path); err != nil {
					return nil, err
				}
			}
			return expr, nil
		}
		resolved, err := variables.Get(name)
		if err != nil {
			switch {
			case name == "ROOT" || name == "CURRENT":
				if constant {
					return nil, constantFieldReferenceError()
				}
				resolved = input
			case name == "CLUSTER_TIME" || constant && (name == "NOW" || name == "USER_ROLES"):
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(51144), "Builtin variable '$$"+name+"' is not available")
			default:
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrGroupUndefinedVariable, "Use of undefined variable: "+name)
			}
		}
		if nested {
			if err := aggregations.ValidateReferencePath(path); err != nil {
				return nil, err
			}
			resolved = resolveBoundPath(resolved, path)
		}
		return constantReference(resolved), nil

	case *types.Document:
		if value.Len() == 1 && (value.Has("$setField") || value.Has("$unsetField")) {
			// Check the original field expression before substituting variables.
			if _, err := NewOperator(value); err != nil {
				return nil, err
			}
		}
		if value.Len() == 1 && value.Has("$sortArray") {
			op, err := NewOperator(value)
			if err != nil {
				return nil, err
			}
			spec := op.(*sortArray)
			bound, err := replaceConstantReferences(ctx, spec.input, variables, input, deferred, constant)
			if err != nil {
				return nil, err
			}
			return sortArrayExpression(bound, spec.pattern), nil
		}
		if value.Len() == 1 {
			switch value.Command() {
			case "$top", "$bottom", "$topN", "$bottomN":
				op, err := NewOperator(value)
				if err != nil {
					return nil, err
				}
				return op.(*arrayRank).bindExpressions(func(operand any) (any, error) {
					return replaceConstantReferences(ctx, operand, variables, input, deferred, constant)
				})
			}
		}
		if value.Len() == 1 && value.Has("$rand") {
			_, err := NewOperator(value)
			return value, err
		}

		if value.Len() == 1 && (value.Has("$literal") || value.Has("$const")) {
			if deferred != nil || value.CompiledRegex() != nil || value.AggregationSet() != nil {
				return value, nil
			}
			return constantLiteral(must.NotFail(value.Get(value.Command()))), nil
		}
		if value.Len() == 1 && value.Has("$let") {
			expr := must.NotFail(value.Get("$let"))
			// $let evaluates all declarations in the outer scope before binding them.
			op, err := parseLet(expr, func(expr any) error { return validateUnfoldedExpression(ctx, expr) })
			if err != nil {
				return nil, err
			}
			if deferred != nil {
				declaration := op.(*letOp)
				scoped := maps.Clone(deferred)
				local := types.MakeDocument(declaration.vars.Len())
				for _, name := range declaration.vars.Keys() {
					bound, err := replaceConstantReferences(ctx, must.NotFail(declaration.vars.Get(name)), variables, input, deferred, constant)
					if err != nil {
						return nil, err
					}
					local.Set(name, bound)
					scoped[name] = true
				}
				body, err := replaceConstantReferences(ctx, declaration.in, variables, input, scoped, constant)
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
				bound, err := evaluateBound(ctx, must.NotFail(declaration.vars.Get(name)), variables, input)
				if err != nil {
					return nil, err
				}
				local.Set(name, bound)
			}
			result, err := evaluateBound(ctx, declaration.in, local, input)
			if err != nil {
				return nil, err
			}
			return constantLiteral(result), nil
		}

		if value.Len() == 1 {
			switch name := value.Command(); name {
			case "$map", "$filter", "$reduce":
				return bindScopedArrayOperator(ctx, value, variables, input, deferred, constant)
			}
		}

		pairs := make([]any, 0, 2*value.Len())
		iter := value.Iterator()
		defer iter.Close()
		for range value.Len() {
			key, inner, err := iter.Next()
			if err != nil {
				return nil, err
			}
			bound, err := replaceConstantReferences(ctx, inner, variables, input, deferred, constant)
			if err != nil {
				return nil, err
			}
			pairs = append(pairs, key, bound)
		}
		return types.NewDocument(pairs...)

	case *types.Array:
		replacement := types.MakeArray(value.Len())
		for i := 0; i < value.Len(); i++ {
			bound, err := replaceConstantReferences(ctx, must.NotFail(value.Get(i)), variables, input, deferred, constant)
			if err != nil {
				return nil, err
			}
			replacement.Append(bound)
		}
		return replacement, nil
	}
	return expr, nil
}

func constantReference(value any) any {
	if value == nil {
		return "$$REMOVE"
	}
	return constantLiteral(value)
}

func constantLiteral(value any) *types.Document {
	return must.NotFail(types.NewDocument("$literal", value))
}

// bindScopedArrayOperator preserves variables introduced by the array operator
// while resolving inherited references in both the input and the body.
func bindScopedArrayOperator(ctx context.Context, expression, vars, input *types.Document, deferred map[string]bool, constant bool) (*types.Document, error) {
	scoped, err := ArrayExpressionScope(expression, deferred)
	if err != nil {
		return nil, err
	}
	operator := expression.Command()
	spec := must.NotFail(expression.Get(operator)).(*types.Document)
	result := types.MakeDocument(spec.Len())
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		if !isArrayBindingOption(key) {
			scope := deferred
			if key == "in" || key == "cond" {
				scope = scoped
			}
			var err error
			value, err = replaceConstantReferences(ctx, value, vars, input, scope, constant)
			if err != nil {
				return nil, err
			}
		}
		result.Set(key, value)
	}
	return types.NewDocument(operator, result)
}

// ArrayExpressionScope returns the variables visible in the body of
// a $map, $filter or $reduce expression. Input operands use the outer scope.
func ArrayExpressionScope(expression *types.Document, deferred map[string]bool) (map[string]bool, error) {
	op, err := NewOperator(expression)
	if err != nil {
		return nil, err
	}
	var bindings arrayBindings
	switch op := op.(type) {
	case *mapOp:
		bindings = op.bindings
	case *filter:
		bindings = op.bindings
	case *reduce:
		bindings = op.bindings
	}

	scoped := make(map[string]bool, len(deferred)+3)
	maps.Copy(scoped, deferred)
	scoped[bindings.element] = true
	scoped[bindings.index] = true
	if bindings.accumulator != "" {
		scoped[bindings.accumulator] = true
	}

	return scoped, nil
}
