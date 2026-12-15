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
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// regexExpression implements the aggregation regex expressions.
type regexExpression struct {
	name    string
	input   any
	regex   any
	options any
}

func newRegexExpression(name string) newOperatorFunc {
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
		return &regexExpression{name: name, input: input, regex: regex, options: options}, nil
	}
}

// Process implements Operator interface.
func (o *regexExpression) Process(doc *types.Document) (any, error) {
	inputVal, err := evaluateExpression(o.input, doc)
	if err != nil {
		return nil, err
	}

	input, inputNull, inputString := stringValue(inputVal)
	if inputNull {
		return o.noMatch(), nil
	}

	if !inputString {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(51104),
			o.name+" needs 'input' to be of type string",
			o.name,
		)
	}

	pattern, options, isNull, err := o.resolveRegex(doc)
	if err != nil {
		return nil, err
	}

	if isNull {
		return o.noMatch(), nil
	}

	re := types.Regex{Pattern: pattern, Options: options}

	for _, opt := range options {
		switch opt {
		case 'i', 'm', 's', 'u', 'x':
			// Supported by types.Regex.Compile.
		default:
			return nil, handlererrors.NewCommandErrorMsgWithArgument(
				handlererrors.ErrBadValue,
				fmt.Sprintf("%s invalid flag in regex options: %c", o.name, opt),
				o.name,
			)
		}
	}

	compiled, err := re.Compile()
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrBadValue,
			fmt.Sprintf("%s failed to compile regex: %s", o.name, err.Error()),
			o.name,
		)
	}

	switch o.name {
	case "$regexMatch":
		matched, err := compiled.MatchString(input)
		return matched, o.matchError(err)
	case "$regexFind":
		indexes, err := compiled.FindStringSubmatchIndex(input)
		if err != nil {
			return nil, o.matchError(err)
		}
		if indexes == nil {
			return types.Null, nil
		}
		return regexMatchDocument(input, indexes, utf8.RuneCountInString(input[:indexes[0]])), nil
	default:
		indexes, err := compiled.FindAllStringSubmatchIndex(input)
		if err != nil {
			return nil, o.matchError(err)
		}
		matches := types.MakeArray(len(indexes))
		var offset, index int
		for _, match := range indexes {
			index += utf8.RuneCountInString(input[offset:match[0]])
			offset = match[0]
			matches.Append(regexMatchDocument(input, match, index))
		}
		return matches, nil
	}
}

func (o *regexExpression) matchError(err error) error {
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

// resolveRegex evaluates the regex and options operands and returns the pattern
// and combined option letters. isNull is true when the regex resolves to null.
func (o *regexExpression) resolveRegex(doc *types.Document) (pattern, options string, isNull bool, err error) {
	regexVal, err := evaluateExpression(o.regex, doc)
	if err != nil {
		return "", "", false, err
	}

	switch r := regexVal.(type) {
	case types.Regex:
		pattern = r.Pattern
		options = r.Options
	case string:
		pattern = r
	case types.NullType:
		return "", "", true, nil
	default:
		return "", "", false, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrorCode(51105),
			o.name+" needs 'regex' to be of type string or regex",
			o.name,
		)
	}

	if o.options == nil {
		return pattern, options, false, nil
	}

	optionsVal, err := evaluateExpression(o.options, doc)
	if err != nil {
		return "", "", false, err
	}

	switch opt := optionsVal.(type) {
	case types.NullType:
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

	return pattern, options, false, nil
}

// check interfaces
var (
	_ Operator = (*regexExpression)(nil)
)
