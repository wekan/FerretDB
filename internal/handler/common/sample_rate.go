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

// ValidateSampleRate checks sampling predicates before execution, including
// predicates in logical branches that may never visit a document.
func ValidateSampleRate(filter *types.Document) error {
	return validateSampleRate(filter, false)
}

func validateSampleRate(filter *types.Document, element bool) error {
	for _, key := range filter.Keys() {
		switch key {
		case "$sampleRate":
			if element {
				return handlererrors.NewCommandErrorMsg(handlererrors.ErrBadValue, "$sampleRate can only be applied to the top-level document")
			}
			if _, err := parseSampleRate(must.NotFail(filter.Get(key))); err != nil {
				return err
			}
		case "$and", "$or", "$nor":
			if branches, ok := must.NotFail(filter.Get(key)).(*types.Array); ok {
				for i := range branches.Len() {
					if branch, ok := must.NotFail(branches.Get(i)).(*types.Document); ok {
						if err := validateSampleRate(branch, element); err != nil {
							return err
						}
					}
				}
			}
		default:
			if field, ok := must.NotFail(filter.Get(key)).(*types.Document); ok {
				if elem, _ := field.Get("$elemMatch"); elem != nil {
					if selector, ok := elem.(*types.Document); ok {
						if err := validateSampleRate(selector, true); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	return nil
}
