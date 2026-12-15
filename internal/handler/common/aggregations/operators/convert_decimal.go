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
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

var decimalNumberLiteral = regexp.MustCompile(`^([+-]?)([0-9]*)(?:\.([0-9]*))?(?:[eE]([+-]?[0-9]+))?$`)

// parseDecimalConversion truncates extra significant digits towards zero, as
// MongoDB's NumberParser does. Precision loss in the subnormal range is an error.
func parseDecimalConversion(text string) (types.Decimal128, error) {
	m := decimalNumberLiteral.FindStringSubmatch(text)
	if m == nil {
		return primitive.ParseDecimal128(text)
	}

	var exponent int
	if m[4] != "" {
		e, err := strconv.ParseInt(m[4], 10, 32)
		if err != nil {
			return types.Decimal128{}, err
		}
		exponent = int(e)
	}
	exponent -= len(m[3])
	if m[2] == "" && m[3] == "" {
		return types.Decimal128{}, fmt.Errorf("missing decimal digits")
	}
	digits := strings.TrimLeft(m[2]+m[3], "0")
	if digits == "" {
		exponent = max(primitive.MinDecimal128Exp, min(primitive.MaxDecimal128Exp, exponent))
		return primitive.ParseDecimal128(m[1] + "0E" + strconv.Itoa(exponent))
	}

	drop := max(0, len(digits)-34, primitive.MinDecimal128Exp-exponent)
	if drop >= len(digits) {
		return types.Decimal128{}, fmt.Errorf("decimal underflow")
	}
	keep := len(digits) - drop
	if exponent < primitive.MinDecimal128Exp && strings.Trim(digits[keep:], "0") != "" {
		return types.Decimal128{}, fmt.Errorf("decimal underflow")
	}
	coefficient, _ := new(big.Int).SetString(m[1]+digits[:keep], 10)
	result, ok := primitive.ParseDecimal128FromBigInt(coefficient, exponent+drop)
	if !ok {
		return types.Decimal128{}, fmt.Errorf("decimal overflow")
	}
	return result, nil
}

func toDecimalValueConv(value any) (any, error) {
	var text string
	switch value := value.(type) {
	case types.Decimal128:
		return value, nil
	case string:
		text = value
	case int32:
		text = strconv.FormatInt(int64(value), 10)
	case int64:
		text = strconv.FormatInt(value, 10)
	case time.Time:
		text = strconv.FormatInt(value.UnixMilli(), 10)
	case bool:
		text = "0"
		if value {
			text = "1"
		}
	case float64:
		if value == 0 || math.IsInf(value, 0) || math.IsNaN(value) {
			text = strconv.FormatFloat(value, 'g', -1, 64)
		} else {
			// MongoDB retains 15 significant decimal digits for a double.
			text = strconv.FormatFloat(value, 'e', 14, 64)
		}
	default:
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure,
			fmt.Sprintf("Unsupported conversion from %s to decimal", handlerparams.AliasFromType(value)))
	}
	result, err := parseDecimalConversion(text)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure, "Failed to parse value as Decimal128")
	}
	return result, nil
}

func decimalToInt64(value types.Decimal128) (int64, error) {
	coefficient, exponent, err := value.BigInt()
	if err != nil {
		return 0, handlererrors.NewCommandErrorMsg(conversionFailure, "Cannot convert a non-finite decimal to an integer")
	}
	if exponent > 0 {
		coefficient.Mul(coefficient, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exponent)), nil))
	} else if exponent < 0 {
		coefficient.Quo(coefficient, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-exponent)), nil))
	}
	if !coefficient.IsInt64() {
		return 0, handlererrors.NewCommandErrorMsg(conversionFailure, "Decimal conversion would overflow target type")
	}
	return coefficient.Int64(), nil
}

func decimalToDouble(value types.Decimal128) (float64, error) {
	result, err := strconv.ParseFloat(value.String(), 64)
	const minNormal = 0x1p-1022
	if err != nil || math.Abs(result) < minNormal && !decimalZero(value) {
		return 0, handlererrors.NewCommandErrorMsg(conversionFailure, "Decimal conversion is out of double range")
	}
	return result, nil
}

func decimalZero(value types.Decimal128) bool {
	coefficient, _, err := value.BigInt()
	return err == nil && coefficient.Sign() == 0
}
