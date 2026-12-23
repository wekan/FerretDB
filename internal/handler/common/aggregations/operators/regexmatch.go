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
	"strings"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// regexExpression implements the aggregation regex expressions.
type regexExpression struct {
	name     string
	input    any
	regex    any
	options  any
	compiled *types.CompiledRegex
}

func newRegexExpression(name string, validate func(any) error) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		if len(args) != 1 {
			return nil, newOperatorError(ErrArgsInvalidLen, name,
				fmt.Sprintf("Expression %s takes exactly 1 argument. %d were passed in.", name, len(args)))
		}

		spec, ok := args[0].(*types.Document)
		if !ok {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(51103),
				fmt.Sprintf("%s expects an object of named arguments but found: %s", name, handlerparams.AliasFromType(args[0])))
		}

		for _, key := range spec.Keys() {
			switch key {
			case "input", "regex", "options":
				if validate != nil {
					operand, _ := spec.Get(key)
					if err := validate(operand); err != nil {
						return nil, err
					}
				}
			default:
				return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(31024), name+" found an unknown argument: "+key)
			}
		}

		input, err := spec.Get("input")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(31022), name+" requires 'input' parameter")
		}
		regex, err := spec.Get("regex")
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(31023), name+" requires 'regex' parameter")
		}
		options, _ := spec.Get("options")
		expression := &regexExpression{name: name, input: input, regex: regex, options: options}
		if literal, ok := regex.(*types.Document); ok && options == nil {
			expression.compiled = literal.CompiledRegex()
		}
		return expression, nil
	}
}

// prepareConstantRegex validates a constant pattern and stores the compiled
// program on a BSON literal so operators rebuilt during execution can reuse it.
func prepareConstantRegex(ctx context.Context, expr, spec *types.Document) error {
	op, err := newOperatorContext(ctx, expr)
	if err != nil {
		return err
	}
	re := op.(*regexExpression)
	if re.compiled != nil {
		return nil
	}

	for _, argument := range []any{re.regex, re.options} {
		_, constant, err := foldConstantValue(ctx, argument)
		if err != nil || !constant {
			return err
		}
	}
	regexVal, optionsVal, err := re.evaluatePattern(ctx, types.MakeDocument(0))
	if err != nil {
		return err
	}
	pattern, options, isNull, err := re.resolveRegex(regexVal, optionsVal)
	if err != nil || isNull {
		return err
	}
	regex := types.Regex{Pattern: pattern, Options: options}
	compiled, err := re.compilePattern(regex)
	if err != nil {
		return err
	}

	literal := constantLiteral(regex)
	literal.SetCompiledRegex(compiled)
	literal.Freeze()
	spec.Set("regex", literal)
	spec.Remove("options")
	return nil
}

// Process implements Operator interface.
func (o *regexExpression) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *regexExpression) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	inputVal, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}

	// Dynamic operands run in semantic order before type validation.
	// Constant patterns and options have already been evaluated together.
	var regexVal, optionsVal any
	if o.compiled == nil {
		regexVal, optionsVal, err = o.evaluatePattern(ctx, doc)
		if err != nil {
			return nil, err
		}
	}
	input, inputNull, inputString := stringValue(inputVal)
	if !inputNull && !inputString {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(51104),
			o.name+" needs 'input' to be of type string",
			o.name,
		)
	}

	compiled := o.compiled
	if compiled == nil {
		compiled, err = o.compileRegex(regexVal, optionsVal)
		if err != nil {
			return nil, err
		}
	}
	if inputNull || compiled == nil {
		return o.noMatch(), nil
	}

	switch o.name {
	case "$regexMatch":
		matched, err := compiled.MatchStringContext(ctx, input)
		return matched, o.matchError(err)
	case "$regexFind":
		indexes, err := compiled.FindStringSubmatchIndexContext(ctx, input)
		if err != nil {
			return nil, o.matchError(err)
		}
		if indexes == nil {
			return types.Null, nil
		}
		return regexMatchDocument(input, indexes, utf8.RuneCountInString(input[:indexes[0]])), nil
	default:
		indexes, err := compiled.FindAllStringSubmatchIndexContext(ctx, input)
		if err != nil {
			return nil, o.matchError(err)
		}
		matches := types.MakeArray(len(indexes))
		var offset, index int
		for _, match := range indexes {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			index += utf8.RuneCountInString(input[offset:match[0]])
			offset = match[0]
			matches.Append(regexMatchDocument(input, match, index))
		}
		return matches, nil
	}
}

// compileRegex validates and compiles an evaluated pattern.
func (o *regexExpression) compileRegex(regexVal, optionsVal any) (*types.CompiledRegex, error) {
	pattern, options, isNull, err := o.resolveRegex(regexVal, optionsVal)
	if err != nil {
		return nil, err
	}

	if isNull {
		return nil, nil
	}

	return o.compilePattern(types.Regex{Pattern: pattern, Options: options})
}

func (o *regexExpression) compilePattern(re types.Regex) (*types.CompiledRegex, error) {
	for _, opt := range re.Options {
		switch opt {
		case 'i', 'm', 's', 'u', 'x':
			// Supported by types.Regex.Compile.
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				51108,
				fmt.Sprintf("%s invalid flag in regex options: %c", o.name, opt),
				o.name,
			)
		}
	}

	compiled, err := re.Compile()
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			51111,
			fmt.Sprintf("Invalid Regex in %s: %s", o.name, err),
			o.name,
		)
	}

	return compiled, nil
}

func (o *regexExpression) matchError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if err == nil {
		return nil
	}
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, err.Error(), o.name)
}

func (o *regexExpression) noMatch() any {
	switch o.name {
	case "$regexFind":
		return types.Null
	case "$regexFindAll":
		return types.MakeArray(0)
	default:
		return false
	}
}

func regexMatchDocument(input string, indexes []int, index int) *types.Document {
	captures := types.MakeArray(len(indexes)/2 - 1)
	for i := 2; i < len(indexes); i += 2 {
		if indexes[i] < 0 {
			captures.Append(types.Null)
		} else {
			captures.Append(input[indexes[i]:indexes[i+1]])
		}
	}
	return must.NotFail(types.NewDocument("match", input[indexes[0]:indexes[1]], "idx", int32(index), "captures", captures))
}

func (o *regexExpression) evaluatePattern(ctx context.Context, doc *types.Document) (any, any, error) {
	regexVal, err := EvaluateExpressionContext(ctx, o.regex, doc)
	if err != nil {
		return nil, nil, err
	}
	if o.options == nil {
		return regexVal, types.Null, nil
	}
	optionsVal, err := EvaluateExpressionContext(ctx, o.options, doc)
	return regexVal, optionsVal, err
}

// resolveRegex checks the pattern type before checking the options.
func (o *regexExpression) resolveRegex(regexVal, optionsVal any) (pattern, options string, isNull bool, err error) {
	switch r := regexVal.(type) {
	case types.Regex:
		pattern = r.Pattern
		options = r.Options
	case string:
		pattern = r
	case types.NullType, types.UndefinedType:
		isNull = true
	default:
		return "", "", false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(51105),
			o.name+" needs 'regex' to be of type string or regex",
			o.name,
		)
	}

	switch opt := optionsVal.(type) {
	case types.NullType, types.UndefinedType:
		// no additional options
	case string:
		if options != "" {
			return "", "", false, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrorCode(51107),
				o.name+" found regex option(s) specified in both 'regex' and 'options' fields",
				o.name,
			)
		}

		options += opt
	default:
		return "", "", false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(51106),
			o.name+" needs 'options' to be of type string",
			o.name,
		)
	}

	if strings.ContainsRune(pattern, 0) {
		return "", "", false, handlererrors.NewCommandErrorMsg(51109, o.name+": regular expression cannot contain an embedded null byte")
	}
	if strings.ContainsRune(options, 0) {
		return "", "", false, handlererrors.NewCommandErrorMsg(51110, o.name+": regular expression options cannot contain an embedded null byte")
	}
	return pattern, options, isNull, nil
}

// check interfaces
var (
	_ Operator = (*regexExpression)(nil)
)
