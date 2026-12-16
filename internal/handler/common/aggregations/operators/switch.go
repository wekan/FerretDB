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

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// switchBranch is a single `case`/`then` pair of the `$switch` operator.
type switchBranch struct {
	caseExpr any
	thenExpr any
}

// switchOp represents `$switch` operator.
type switchOp struct {
	defaultExpr any
	branches    []switchBranch
	hasDefault  bool
}

// newSwitch returns `$switch` operator.
//
// The specification has the shape
// `{branches: [{case: <e>, then: <e>}, ...], default: <e>}`.
// The `then` of the first branch whose `case` evaluates to a truthy value is
// returned; if no branch matches, `default` is returned, or an error is raised
// when there is no `default`.
func newSwitch(args ...any) (Operator, error) {
	if len(args) != 1 {
		return nil, handlererrors.NewCommandErrorMsg(40060, "$switch requires an object as an argument")
	}
	return parseSwitch(args[0], nil)
}

func parseSwitch(expr any, validate func(any) error) (Operator, error) {
	spec, ok := expr.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(40060, "$switch requires an object as an argument")
	}
	var op switchOp
	for _, key := range spec.Keys() {
		value := must.NotFail(spec.Get(key))
		switch key {
		case "default":
			if validate != nil {
				if err := validate(value); err != nil {
					return nil, err
				}
			}
			op.defaultExpr, op.hasDefault = value, true
		case "branches":
			arr, ok := value.(*types.Array)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(40061, "$switch expected an array for 'branches'")
			}
			for i := 0; i < arr.Len(); i++ {
				branch, err := parseSwitchBranch(must.NotFail(arr.Get(i)), validate)
				if err != nil {
					return nil, err
				}
				op.branches = append(op.branches, branch)
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(40067, fmt.Sprintf("$switch found an unknown argument: %s", key))
		}
	}
	if len(op.branches) == 0 {
		return nil, handlererrors.NewCommandErrorMsg(40068, "$switch requires at least one branch.")
	}
	return &op, nil
}

// Parse every expression in BSON order, even after an unconditional match.
func parseSwitchBranch(value any, validate func(any) error) (switchBranch, error) {
	var branch switchBranch
	doc, ok := value.(*types.Document)
	if !ok {
		return branch, handlererrors.NewCommandErrorMsg(40062, "$switch expected each branch to be an object")
	}
	for _, key := range doc.Keys() {
		expr := must.NotFail(doc.Get(key))
		switch key {
		case "case":
			branch.caseExpr = expr
		case "then":
			branch.thenExpr = expr
		default:
			return branch, handlererrors.NewCommandErrorMsg(40063, fmt.Sprintf("$switch found an unknown argument to a branch: %s", key))
		}
		if validate != nil {
			if err := validate(expr); err != nil {
				return branch, err
			}
		}
	}
	if branch.caseExpr == nil {
		return branch, handlererrors.NewCommandErrorMsg(40064, "$switch requires each branch have a 'case' expression")
	}
	if branch.thenExpr == nil {
		return branch, handlererrors.NewCommandErrorMsg(40065, "$switch requires each branch have a 'then' expression.")
	}
	return branch, nil
}

// Process implements Operator interface.
func (o *switchOp) Process(doc *types.Document) (any, error) {
	return missingAsNull(o.processWithContext(context.Background(), doc))
}

func (o *switchOp) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	for _, branch := range o.branches {
		v, err := evaluateExpressionValue(ctx, branch.caseExpr, doc, false)
		if err != nil {
			return nil, err
		}

		if IsTruthy(v) {
			return EvaluateExpressionPreservingMissingContext(ctx, branch.thenExpr, doc)
		}
	}

	if o.hasDefault {
		return EvaluateExpressionPreservingMissingContext(ctx, o.defaultExpr, doc)
	}

	return nil, handlererrors.NewCommandErrorMsg(40066, "$switch could not find a matching branch for an input, and no default was specified.")
}

// check interfaces
var (
	_ Operator = (*switchOp)(nil)
)
