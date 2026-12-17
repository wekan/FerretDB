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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func parseSampleRate(value any) (float64, error) {
	var rate float64
	switch value := value.(type) {
	case int32:
		rate = float64(value)
	case int64:
		rate = float64(value)
	case float64:
		rate = value
	default:
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "argument to $sampleRate must be a numeric type")
	}
	if !(rate >= 0 && rate <= 1) {
		return 0, handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "numeric argument to $sampleRate must be in [0, 1]")
	}
	return rate, nil
}

// ValidateMatchFilter checks match operands that must be validated before
// scanning documents, including in logical branches.
func ValidateMatchFilter(filter *types.Document) error {
	return new(matchValidation).validate(filter, false, false)
}

type matchValidation struct {
	textSeen bool
}

func (v *matchValidation) validate(filter *types.Document, element, underNor bool) error {
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		switch key {
		case "$jsonSchema":
			if _, err := matchJSONSchema(context.Background(), value, nil); err != nil {
				return err
			}
		case "$sampleRate":
			if element {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$sampleRate can only be applied to the top-level document")
			}
			if _, err := parseSampleRate(value); err != nil {
				return err
			}
		case "$and", "$or", "$nor":
			if branches, ok := value.(*types.Array); ok {
				for i := range branches.Len() {
					if branch, ok := must.NotFail(branches.Get(i)).(*types.Document); ok {
						if err := v.validate(branch, element, underNor || key == "$nor"); err != nil {
							return err
						}
					}
				}
			}
		case "$text":
			switch {
			case element:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$text is not allowed in $elemMatch")
			case underNor:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$text is not allowed in $nor")
			case v.textSeen:
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "Too many text expressions")
			}
			v.textSeen = true
		default:
			if strings.HasPrefix(key, "$") {
				if element {
					if err := validateMatchPredicate(key, value); err != nil {
						return err
					}
				}
				continue
			}
			if _, undefined := value.(types.UndefinedType); undefined {
				return undefinedMatchOperand()
			}
			if predicates, ok := value.(*types.Document); ok && isFieldQueryExpression(predicates) {
				if err := validateMatchPredicates(predicates); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateMatchPredicates(predicates *types.Document) error {
	for _, name := range predicates.Keys() {
		if err := validateMatchPredicate(name, must.NotFail(predicates.Get(name))); err != nil {
			return err
		}
	}
	return nil
}

func validateMatchPredicate(name string, operand any) error {
	switch name {
	case "$type":
		_, err := parseQueryTypeCodes(operand)
		return err
	case "$geoIntersects":
		return ValidateGeoIntersects(operand)
	case "$geoWithin", "$within":
		return ValidateGeoWithin(name, operand)
	case "$eq", "$ne", "$lt", "$lte", "$gt", "$gte":
		if _, undefined := operand.(types.UndefinedType); undefined {
			return undefinedMatchOperand()
		}
	case "$in", "$nin", "$all":
		values, ok := operand.(*types.Array)
		if !ok {
			return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				name+" needs an array", name)
		}
		var elementMode bool
		if name == "$all" {
			var err error
			if elementMode, err = parseAllMode(values); err != nil {
				return err
			}
		}
		for i := range values.Len() {
			value := must.NotFail(values.Get(i))
			if _, undefined := value.(types.UndefinedType); undefined {
				return undefinedMatchOperand()
			}
			if name != "$all" {
				if err := membershipDocumentError(value, name); err != nil {
					return err
				}
			}
			if elementMode {
				doc := value.(*types.Document)
				if err := validateMatchPredicate("$elemMatch", must.NotFail(doc.Get("$elemMatch"))); err != nil {
					return err
				}
			}
			if regex, ok := value.(types.Regex); ok {
				if _, err := filterFieldRegex(context.Background(), nil, regex); err != nil {
					return err
				}
			}
		}
	case "$not":
		if doc, ok := operand.(*types.Document); ok {
			return validateMatchPredicates(doc)
		}
	case "$elemMatch":
		doc, ok := operand.(*types.Document)
		if !ok {
			return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
				"$elemMatch needs an Object", "$elemMatch")
		}
		return new(matchValidation).validate(doc, true, false)
	}
	return nil
}

func undefinedMatchOperand() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "cannot compare to undefined")
}
