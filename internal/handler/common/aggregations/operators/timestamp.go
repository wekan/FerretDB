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
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// timestampPart extracts one unsigned component as a BSON long.
type timestampPart struct {
	name string
	arg  any
}

func newTimestampPart(name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(
				ErrArgsInvalidLen,
				name,
				fmt.Sprintf("Expression %s takes exactly 1 arguments. %d were passed in.", name, len(args)),
			)
		}

		return &timestampPart{name: name, arg: args[0]}, nil
	}
}

// Process implements Operator.
func (o *timestampPart) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *timestampPart) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	value, err := EvaluateExpressionContext(ctx, o.arg, doc)
	if err != nil {
		return nil, err
	}

	switch value := value.(type) {
	case types.NullType, types.UndefinedType:
		return types.Null, nil
	case types.Timestamp:
		if o.name == "$tsSecond" {
			return value.Time().Unix(), nil
		}
		return int64(value.Increment()), nil
	default:
		code := handlererrors.ErrorCode(5687301)
		if o.name == "$tsIncrement" {
			code = 5687302
		}
		return nil, handlererrors.NewCommandErrorMsg(code,
			fmt.Sprintf(" Argument to %s must be a timestamp, but is %s", o.name, handlerparams.AliasFromType(value)))
	}
}
