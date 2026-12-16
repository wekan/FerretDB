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
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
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
	return validateMatchFilter(filter, false)
}

func validateMatchFilter(filter *types.Document, element bool) error {
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		switch key {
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
						if err := validateMatchFilter(branch, element); err != nil {
							return err
						}
					}
				}
			}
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
			if predicates, ok := value.(*types.Document); ok && operators.IsOperator(predicates) {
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
	case "$geoIntersects":
		return ValidateGeoIntersects(operand)
	case "$geoWithin", "$within":
		return ValidateGeoWithin(name, operand)
	case "$eq", "$ne", "$lt", "$lte", "$gt", "$gte":
		if _, undefined := operand.(types.UndefinedType); undefined {
			return undefinedMatchOperand()
		}
	case "$in", "$nin", "$all":
		if values, ok := operand.(*types.Array); ok {
			for i := range values.Len() {
				value := must.NotFail(values.Get(i))
				if _, undefined := value.(types.UndefinedType); undefined {
					return undefinedMatchOperand()
				}
				if name == "$all" {
					if doc, ok := value.(*types.Document); ok && doc.Command() == "$elemMatch" {
						if err := validateMatchPredicate("$elemMatch", must.NotFail(doc.Get("$elemMatch"))); err != nil {
							return err
						}
					}
				}
			}
		}
	case "$not":
		if doc, ok := operand.(*types.Document); ok {
			return validateMatchPredicates(doc)
		}
	case "$elemMatch":
		if doc, ok := operand.(*types.Document); ok {
			return validateMatchFilter(doc, true)
		}
	}
	return nil
}

func undefinedMatchOperand() error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "cannot compare to undefined")
}
