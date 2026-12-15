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
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

func parseConversionBase(value any) (int, error) {
	if value == nil || isNullValue(value) {
		return 0, nil
	}
	base, ok := exactConvertInt32(value)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsg(3501300, "In $convert, 'base' argument is not an integer")
	}
	switch base {
	case 2, 8, 10, 16:
		return int(base), nil
	default:
		return 0, handlererrors.NewCommandErrorMsg(3501301, "In $convert, 'base' argument is not a valid base")
	}
}

func convertWithBase(input any, target handlerparams.TypeCode, base int) (any, error) {
	if base == 0 {
		return convertValue(input, target)
	}
	switch input := input.(type) {
	case string:
		switch target {
		case handlerparams.TypeCodeInt, handlerparams.TypeCodeLong, handlerparams.TypeCodeDouble, handlerparams.TypeCodeDecimal:
			// MongoDB rejects an unsigned hexadecimal prefix before parsing.
			// Its signed hexadecimal parser consumes the prefix after the sign.
			digits := input
			if base == 16 && len(digits) >= 3 && (digits[0] == '+' || digits[0] == '-') &&
				(digits[1:3] == "0x" || digits[1:3] == "0X") {
				digits = digits[:1] + digits[3:]
			}
			bits := 64
			if target == handlerparams.TypeCodeInt {
				bits = 32
			}
			n, err := strconv.ParseInt(digits, base, bits)
			if err != nil {
				return nil, handlererrors.NewCommandErrorMsg(conversionFailure, fmt.Sprintf("Cannot parse %q in base %d", input, base))
			}
			return convertValue(n, target)
		}
	case int32, int64, float64, types.Decimal128:
		if target == handlerparams.TypeCodeString {
			var n int64
			switch input := input.(type) {
			case int32:
				n = int64(input)
			case int64:
				n = input
			default:
				value, ok := exactConvertInt32(input)
				if !ok {
					return nil, handlererrors.NewCommandErrorMsg(conversionFailure, "Base conversion requires an integer in range")
				}
				n = int64(value)
			}
			return strings.ToUpper(strconv.FormatInt(n, base)), nil
		}
	}
	return convertValue(input, target)
}
