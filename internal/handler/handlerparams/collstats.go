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

// Package handlerparams provides functions for parsing handlers parameters.
package handlerparams

import (
	"fmt"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// GetCollectionStatsScale parses the positive int32 scale used by the
// collStats command and $collStats storageStats. It truncates fractional
// numbers toward zero and saturates values outside the int32 range.
func GetCollectionStatsScale(command string, value any) (int32, error) {
	var scale int64
	switch value := value.(type) {
	case types.NullType:
		return 1, nil
	case int32:
		scale = int64(value)
	case int64:
		scale = value
	case float64:
		switch {
		case value >= math.MaxInt32:
			scale = math.MaxInt32
		case value <= math.MinInt32:
			scale = math.MinInt32
		case !math.IsNaN(value):
			scale = int64(value)
		}
	default:
		numericTypes := "long, int, double, decimal"
		if command == "$collStats.storageStats" {
			numericTypes = "decimal, double, int, long"
		}
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrTypeMismatch,
			fmt.Sprintf("BSON field '%s.scale' is the wrong type '%s', expected types '[%s']",
				command, AliasFromType(value), numericTypes), command)
	}
	switch {
	case scale > math.MaxInt32:
		return math.MaxInt32, nil
	case scale < math.MinInt32:
		scale = math.MinInt32
	}
	if scale < 1 {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue,
			fmt.Sprintf("BSON field 'scale' value must be >= 1, actual value '%d'", scale), command)
	}
	return int32(scale), nil
}
