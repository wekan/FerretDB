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
	"math/rand"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"

	"github.com/FerretDB/FerretDB/internal/types"
)

// literal represents `$literal` operator.
type literal struct {
	value any
}

// newLiteral returns `$literal` operator.
//
// It returns its argument verbatim, without evaluating it as an expression, so
// `{$literal: "$x"}` yields the string "$x" rather than the value of field `x`.
func newLiteral(args ...any) (Operator, error) {
	return &literal{value: args[0]}, nil
}

// Process implements Operator interface.
func (o *literal) Process(doc *types.Document) (any, error) {
	return o.value, nil
}

// randOp represents `$rand` operator.
type randOp struct{}

// newRand returns `$rand` operator that returns a random double in [0, 1).
//
// It accepts an empty object or BSON array as its argument.
func newRand(args ...any) (Operator, error) {
	switch arg := args[0].(type) {
	case *types.Document:
		if arg.Len() == 0 {
			return &randOp{}, nil
		}
	case *types.Array:
		if arg.Len() == 0 {
			return &randOp{}, nil
		}
	default:
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(10065), "invalid parameter: expected an object ($rand)")
	}
	return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(3040501), "$rand does not currently accept arguments")
}

// Process implements Operator interface.
func (o *randOp) Process(doc *types.Document) (any, error) {
	return rand.Float64(), nil
}

// createObjectID generates a new identifier each time the expression runs.
type createObjectID struct{}

func newCreateObjectID(args ...any) (Operator, error) {
	if spec, ok := args[0].(*types.Document); ok && spec.Len() == 0 {
		return createObjectID{}, nil
	}
	return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse,
		"$createObjectId only accepts the empty object as argument. To convert a value to an ObjectId, use $toObjectId.")
}

func (createObjectID) Process(*types.Document) (any, error) {
	return types.NewObjectID(), nil
}

// check interfaces
var (
	_ Operator = (*literal)(nil)
	_ Operator = (*randOp)(nil)
)
