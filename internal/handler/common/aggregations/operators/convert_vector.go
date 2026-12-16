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
	"encoding/binary"
	"fmt"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/vector"
)

func decodeConversionVector(input types.Binary, order binary.ByteOrder) (*types.Array, error) {
	if input.Subtype != types.BinaryVector {
		return nil, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to an array requires binary vector subtype 9")
	}
	view, err := vector.ParseBinary(input.B)
	if err != nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrorCode(err.Code), err.Error())
	}

	// MongoDB 8.3 defaults internalQueryMaxExpressionOutputBytes to MaxInt32.
	const memoryLimit = math.MaxInt32
	if view.Len() > memoryLimit/16 {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrExceededMemoryLimit, "BSON vector conversion exceeds the array memory limit")
	}
	result := types.MakeArray(view.Len())
	for i := range view.Len() {
		result.Append(view.At(i, order))
	}
	return result, nil
}

// Check each BSON number in its original type before narrowing it.
func vectorInt8(value any) (int8, bool) {
	switch n := value.(type) {
	case int32:
		if n >= math.MinInt8 && n <= math.MaxInt8 {
			return int8(n), true
		}
	case float64:
		if n != math.Trunc(n) {
			return 0, false
		}
		if n < math.MinInt8 || n > math.MaxInt8 {
			return 0, false
		}
		return int8(n), true
	}
	return 0, false
}

// vectorLayout checks element counts before computing the byte length including the header.
func vectorLayout(kind byte, count int) (size int, padding byte, ok bool) {
	const limit = types.MaxDocumentLen - 2
	if count < 0 {
		return 0, 0, false
	}
	switch kind {
	case vector.PackedBits:
		if count > limit*8 {
			return 0, 0, false
		}
		return 2 + (count+7)/8, byte((8 - count%8) % 8), true
	case vector.Float32:
		if count > limit/4 {
			return 0, 0, false
		}
		return 2 + count*4, 0, true
	case vector.Int8:
		if count > limit {
			return 0, 0, false
		}
		return 2 + count, 0, true
	}
	return 0, 0, false
}

func encodeConversionVector(input *types.Array, rawSubtype any, order binary.ByteOrder) (types.Binary, error) {
	kind := vector.PackedBits
	for i := range input.Len() {
		switch n := must.NotFail(input.Get(i)).(type) {
		case bool:
		case int32:
			if _, ok := vectorInt8(n); !ok {
				return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to a BSON vector supports only INT8 integers")
			}
			if n != 0 && n != 1 && kind == vector.PackedBits {
				kind = vector.Int8
			}
		case float64:
			if _, ok := vectorInt8(n); !ok {
				kind = vector.Float32
			} else if kind == vector.PackedBits {
				kind = vector.Int8
			}
		default:
			return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to a BSON vector requires booleans, int32, or doubles")
		}
	}

	if kind == vector.Float32 {
		// MongoDB validates the target subtype while encoding float components.
		subtype, err := parseBinarySubtype(rawSubtype)
		if err != nil {
			return types.Binary{}, err
		}
		if subtype == types.BinaryUUID || subtype == types.BinaryMD5 {
			return types.Binary{}, handlererrors.NewCommandErrorMsg(13016802,
				fmt.Sprintf("$convert to BinData subtype %d requires exactly 16 bytes", subtype))
		}
	}
	size, padding, ok := vectorLayout(kind, input.Len())
	if !ok {
		return types.Binary{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrExceededMemoryLimit, "BSON vector conversion exceeds the binary size limit")
	}

	data := make([]byte, size)
	data[0], data[1] = kind, padding
	payload := data[2:]
	for i := range input.Len() {
		element := must.NotFail(input.Get(i))
		if kind == vector.Int8 {
			if _, ok := element.(bool); ok {
				return types.Binary{}, handlererrors.NewCommandErrorMsg(16003, "Cannot convert BSON boolean to an INT8 vector element")
			}
			n, ok := vectorInt8(element)
			if !ok {
				return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to a BSON vector supports only INT8 integers")
			}
			payload[i] = byte(n)
			continue
		}

		var n float64
		switch value := element.(type) {
		case bool:
			if kind == vector.Float32 {
				return types.Binary{}, handlererrors.NewCommandErrorMsg(16005, "Cannot convert BSON boolean to a FLOAT32 vector element")
			}
			if value {
				n = 1
			}
		case int32:
			n = float64(value)
		case float64:
			n = value
		}
		switch kind {
		case vector.PackedBits:
			if n == 1 {
				payload[i/8] |= 1 << uint(7-i%8)
			}
		case vector.Float32:
			order.PutUint32(payload[i*4:], math.Float32bits(float32(n)))
		}
	}
	return types.Binary{Subtype: types.BinaryVector, B: data}, nil
}
