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

package stages

import (
	"math"
	"math/bits"
	gosort "sort"
	"strconv"

	"github.com/cockroachdb/apd/v3"
	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
)

// Use the same unscaled series as MongoDB because moving the decimal point
// changes the rounding of scaled binary64 boundaries.
var bucketGranularitySeries = map[string][]int64{
	"R5": {
		10, 16, 25, 40, 63,
	},
	"R10": {
		100, 125, 160, 200, 250, 315, 400, 500, 630, 800,
	},
	"R20": {
		100, 112, 125, 140, 160, 180, 200, 224, 250, 280, 315, 355, 400, 450, 500, 560, 630, 710,
		800, 900,
	},
	"R40": {
		100, 106, 112, 118, 125, 132, 140, 150, 160, 170, 180, 190, 200, 212, 224, 236, 250, 265,
		280, 300, 315, 355, 375, 400, 425, 450, 475, 500, 530, 560, 600, 630, 670, 710, 750, 800,
		850, 900, 950,
	},
	"R80": {
		103, 109, 115, 122, 128, 136, 145, 155, 165, 175, 185, 195, 206, 218, 230, 243, 258, 272,
		290, 307, 325, 345, 365, 387, 412, 437, 462, 487, 515, 545, 575, 615, 650, 690, 730, 775,
		825, 875, 925, 975,
	},
	"1-2-5": {
		10, 20, 50,
	},
	"E6": {
		10, 15, 22, 33, 47, 68,
	},
	"E12": {
		10, 12, 15, 18, 22, 27, 33, 39, 47, 56, 68, 82,
	},
	"E24": {
		10, 11, 12, 13, 15, 16, 18, 20, 22, 24, 27, 30, 33, 36, 39, 43, 47, 51,
		56, 62, 68, 75, 82, 91,
	},
	"E48": {
		100, 105, 110, 115, 121, 127, 133, 140, 147, 154, 162, 169, 178, 187, 196, 205, 215, 226,
		237, 249, 261, 274, 287, 301, 316, 332, 348, 365, 383, 402, 422, 442, 464, 487, 511, 536,
		562, 590, 619, 649, 681, 715, 750, 787, 825, 866, 909, 953,
	},
	"E96": {
		100, 102, 105, 107, 110, 113, 115, 118, 121, 124, 127, 130, 133, 137, 140, 143, 147, 150,
		154, 158, 162, 165, 169, 174, 178, 182, 187, 191, 196, 200, 205, 210, 215, 221, 226, 232,
		237, 243, 249, 255, 261, 267, 274, 280, 287, 294, 301, 309, 316, 324, 332, 340, 348, 357,
		365, 374, 383, 392, 402, 412, 422, 432, 442, 453, 464, 475, 487, 499, 511, 523, 536, 549,
		562, 576, 590, 604, 619, 634, 649, 665, 681, 698, 715, 732, 750, 768, 787, 806, 825, 845,
		866, 887, 909, 931, 953, 976,
	},
	"E192": {
		100, 101, 102, 104, 105, 106, 107, 109, 110, 111, 113, 114, 115, 117, 118, 120, 121, 123,
		124, 126, 127, 129, 130, 132, 133, 135, 137, 138, 140, 142, 143, 145, 147, 149, 150, 152,
		154, 156, 158, 160, 162, 164, 165, 167, 169, 172, 174, 176, 178, 180, 182, 184, 187, 189,
		191, 193, 196, 198, 200, 203, 205, 208, 210, 213, 215, 218, 221, 223, 226, 229, 232, 234,
		237, 240, 243, 246, 249, 252, 255, 258, 261, 264, 267, 271, 274, 277, 280, 284, 287, 291,
		294, 298, 301, 305, 309, 312, 316, 320, 324, 328, 332, 336, 340, 344, 348, 352, 357, 361,
		365, 370, 374, 379, 383, 388, 392, 397, 402, 407, 412, 417, 422, 427, 432, 437, 442, 448,
		453, 459, 464, 470, 475, 481, 487, 493, 499, 505, 511, 517, 523, 530, 536, 542, 549, 556,
		562, 569, 576, 583, 590, 597, 604, 612, 619, 626, 634, 642, 649, 657, 665, 673, 681, 690,
		698, 706, 715, 723, 732, 741, 750, 759, 768, 777, 787, 796, 806, 816, 825, 835, 845, 856,
		866, 876, 887, 898, 909, 920, 931, 942, 953, 965, 976, 988,
	},
}

func validateBucketGranularityValue(value any) error {
	if !windowStatisticsNumeric(value) {
		return handlererrors.NewCommandErrorMsg(40258, "$bucketAuto granularity requires numeric boundaries")
	}
	switch n := value.(type) {
	case types.Decimal128:
		if n.IsNaN() {
			return handlererrors.NewCommandErrorMsg(40259, "$bucketAuto granularity cannot round NaN")
		}
	case float64:
		if math.IsNaN(n) {
			return handlererrors.NewCommandErrorMsg(40259, "$bucketAuto granularity cannot round NaN")
		}
	}
	if types.CompareForAggregation(value, int32(0)) == types.Less {
		return handlererrors.NewCommandErrorMsg(40260, "$bucketAuto granularity requires non-negative numbers")
	}
	return nil
}

func roundBucketBoundary(name string, value any, up bool) (any, error) {
	if name == "POWERSOF2" {
		return bucketPowerOfTwo(value, up)
	}
	switch n := value.(type) {
	case float64:
		return roundPreferredDouble(bucketGranularitySeries[name], n, up), nil
	case int32:
		if n == 0 {
			return n, nil
		}
		return roundPreferredDouble(bucketGranularitySeries[name], float64(n), up), nil
	case int64:
		if n == 0 {
			return n, nil
		}
		return roundPreferredDouble(bucketGranularitySeries[name], float64(n), up), nil
	}
	number, err := operators.DecimalOperand(value)
	if err != nil {
		return nil, err
	}
	rounded, _ := number.Float64()
	if rounded == 0 || math.IsInf(rounded, 1) {
		return value, nil
	}
	series := bucketGranularitySeries[name]
	power := number.Exponent + int32(number.NumDigits()-apd.New(series[0], 0).NumDigits())
	index := gosort.Search(len(series), func(i int) bool {
		cmp := apd.New(series[i], power).Cmp(number)
		if up {
			return cmp > 0
		}
		return cmp >= 0
	})
	if !up {
		index--
	}
	if index < 0 {
		index = len(series) - 1
		power--
	} else if index == len(series) {
		index = 0
		power++
	}
	return primitive.ParseDecimal128(apd.New(series[index], power).String())
}

// roundPreferredDouble uses binary64 arithmetic for both the decade multiplier
// and the preferred values, as MongoDB does for doubles and integers.
func roundPreferredDouble(series []int64, number float64, up bool) float64 {
	if number == 0 || math.IsInf(number, 1) {
		return number
	}
	first, last := float64(series[0]), float64(series[len(series)-1])
	scale := 1.0
	if up {
		for number >= last*scale {
			scale *= 10
		}
		for number < first*scale {
			previous := first * scale
			scale /= 10
			if number >= last*scale {
				return previous
			}
		}
		index := gosort.Search(len(series), func(i int) bool {
			return float64(series[i])*scale > number
		})
		return float64(series[index]) * scale
	}
	for number <= first*scale {
		scale /= 10
	}
	if scale == 0 {
		return 0
	}
	for number > last*scale {
		previous := last * scale
		scale *= 10
		if number <= first*scale {
			return previous
		}
	}
	index := gosort.Search(len(series), func(i int) bool {
		return float64(series[i])*scale >= number
	})
	return float64(series[index-1]) * scale
}

func bucketPowerOfTwo(value any, up bool) (any, error) {
	switch n := value.(type) {
	case int32:
		return bucketIntegerPowerOfTwo(n, uint64(n), up)
	case int64:
		return bucketIntegerPowerOfTwo(n, uint64(n), up)
	case float64:
		if n == 0 {
			return n, nil
		}
		if math.IsInf(n, 1) {
			return nil, handlererrors.NewCommandErrorMsg(11785400, "A granularity rounder can only round finite numbers")
		}
		return windowArithmetic("$pow", int32(2), bucketLogPower(math.Log2(n), up))
	default:
		decimal, err := operators.DecimalOperand(value)
		if err != nil {
			return nil, err
		}
		double, _ := decimal.Float64()
		if double == 0 {
			return value, nil
		}
		if math.IsInf(double, 1) {
			return nil, handlererrors.NewCommandErrorMsg(11785400, "A granularity rounder can only round finite numbers")
		}

		// Compute the logarithm in decimal before rounding it to binary64.
		ctx := apd.BaseContext.WithPrecision(50)
		var logarithm, logTwo apd.Decimal
		ops := apd.MakeErrDecimal(ctx)
		ops.Ln(&logarithm, decimal)
		ops.Ln(&logTwo, apd.New(2, 0))
		ops.Quo(&logarithm, &logarithm, &logTwo)
		if err := ops.Err(); err != nil {
			return nil, err
		}
		log, err := logarithm.Float64()
		if err != nil {
			return nil, err
		}
		exponent, err := primitive.ParseDecimal128(strconv.FormatInt(int64(bucketLogPower(log, up)), 10))
		if err != nil {
			return nil, err
		}
		return windowArithmetic("$pow", int32(2), exponent)
	}
}

func bucketLogPower(log float64, up bool) int32 {
	if up {
		return int32(math.Floor(log)) + 1
	}
	return int32(math.Ceil(log)) - 1
}

func bucketIntegerPowerOfTwo(value any, n uint64, up bool) (any, error) {
	if n == 0 {
		return value, nil
	}
	power := bits.Len64(n) - 1
	if up {
		power++
	} else if n&(n-1) == 0 {
		power--
	}
	return windowArithmetic("$pow", int32(2), int32(power))
}
