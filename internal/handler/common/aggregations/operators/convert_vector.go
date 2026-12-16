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

func encodeConversionVector(input *types.Array, rawSubtype any, order binary.ByteOrder) (types.Binary, error) {
	kind := vector.PackedBits
	for i := range input.Len() {
		switch n := must.NotFail(input.Get(i)).(type) {
		case bool:
		case int32:
			switch {
			case n < -128 || n > 127:
				return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to a BSON vector supports only INT8 integers")
			case n != 0 && n != 1 && kind == vector.PackedBits:
				kind = vector.Int8
			}
		case float64:
			switch {
			case n >= -128 && n <= 127 && n == math.Trunc(n):
				if kind == vector.PackedBits {
					kind = vector.Int8
				}
			default:
				kind = vector.Float32
			}
		default:
			return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to a BSON vector requires booleans, int32, or doubles")
		}
	}

	size, padding := input.Len(), 0
	switch kind {
	case vector.PackedBits:
		size = (input.Len() + 7) / 8
		padding = size*8 - input.Len()
	case vector.Float32:
		// MongoDB validates the target subtype while encoding float components.
		subtype, err := parseBinarySubtype(rawSubtype)
		if err != nil {
			return types.Binary{}, err
		}
		if subtype == types.BinaryUUID || subtype == types.BinaryMD5 {
			return types.Binary{}, handlererrors.NewCommandErrorMsg(13016802,
				fmt.Sprintf("$convert to BinData subtype %d requires exactly 16 bytes", subtype))
		}
		size *= 4
	}
	if size > types.MaxDocumentLen-2 {
		return types.Binary{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrExceededMemoryLimit, "BSON vector conversion exceeds the binary size limit")
	}

	data := make([]byte, size+2)
	data[0], data[1] = kind, byte(padding)
	payload := data[2:]
	for i := range input.Len() {
		var n float64
		switch value := must.NotFail(input.Get(i)).(type) {
		case bool:
			switch kind {
			case vector.Int8:
				return types.Binary{}, handlererrors.NewCommandErrorMsg(16003, "Cannot convert BSON boolean to an INT8 vector element")
			case vector.Float32:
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
		case vector.Int8:
			if n < math.MinInt8 || n > math.MaxInt8 || n != math.Trunc(n) {
				return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Conversion to a BSON vector supports only INT8 integers")
			}
			payload[i] = byte(int8(n))
		case vector.Float32:
			order.PutUint32(payload[i*4:], math.Float32bits(float32(n)))
		}
	}
	return types.Binary{Subtype: types.BinaryVector, B: data}, nil
}
