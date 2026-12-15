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
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

const conversionFailure = handlererrors.ErrorCode(241)

// binaryNumericTarget reports which numeric types can be decoded from binary.
func binaryNumericTarget(code handlerparams.TypeCode) bool {
	switch code {
	case handlerparams.TypeCodeInt, handlerparams.TypeCodeLong, handlerparams.TypeCodeDouble:
		return true
	default:
		return false
	}
}

func (o *convert) binaryByteOrder(doc *types.Document) (binary.ByteOrder, error) {
	if o.byteOrder == nil {
		return binary.LittleEndian, nil
	}
	v, err := evaluateExpression(o.byteOrder, doc)
	if err != nil {
		return nil, err
	}
	if isNullValue(v) {
		return binary.LittleEndian, nil
	}
	order, ok := v.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(9130001, "$convert requires that 'byteOrder' be a string")
	}
	switch order {
	case "little":
		return binary.LittleEndian, nil
	case "big":
		return binary.BigEndian, nil
	default:
		return nil, handlererrors.NewCommandErrorMsg(9130002, "Invalid 'byteOrder' argument for $convert")
	}
}

// convertBinary handles binary targets and conversions from binary to strings or numbers.
func (o *convert) convertBinary(doc *types.Document, input any, code handlerparams.TypeCode, rawSubtype any) (any, error) {
	var format string
	if o.format != nil {
		v, err := evaluateExpression(o.format, doc)
		if err != nil {
			return nil, err
		}
		if !isNullValue(v) {
			var ok bool
			format, ok = v.(string)
			if !ok {
				return nil, handlererrors.NewCommandErrorMsg(4341114, "Binary conversion format must be a string")
			}
			switch format {
			case "auto", "base64", "base64url", "hex", "utf8", "uuid":
			default:
				return nil, handlererrors.NewCommandErrorMsg(4341125, "Invalid binary conversion format")
			}
		}
	}
	_, stringInput := input.(string)
	if format == "" && (code == handlerparams.TypeCodeString || stringInput) {
		return nil, handlererrors.NewCommandErrorMsg(4341115, "Format must be specified for string and binary conversion")
	}
	order, err := o.binaryByteOrder(doc)
	if err != nil {
		return nil, err
	}
	var res any
	switch code {
	case handlerparams.TypeCodeString:
		res, err = decodeBinary(input.(types.Binary), format)
	case handlerparams.TypeCodeBinData:
		var subtype types.BinarySubtype
		switch input.(type) {
		case string, types.Binary, int32, int64, float64:
			subtype, err = parseBinarySubtype(rawSubtype)
			if err != nil {
				return nil, err
			}
		}
		if b := encodeBinaryNumber(input, subtype, order); b.B != nil {
			return b, nil
		}
		res, err = encodeBinary(input, subtype, format)
	default:
		res, err = decodeBinaryNumber(input.(types.Binary).B, code, order)
	}
	if err != nil && o.onError != nil {
		return evaluateExpression(o.onError, doc)
	}
	return res, err
}

// parseBinarySubtype validates an output subtype before constructing binary data.
func parseBinarySubtype(value any) (types.BinarySubtype, error) {
	if value == nil {
		return types.BinaryGeneric, nil
	}

	var n int64
	var err error
	switch value := value.(type) {
	case types.Decimal128:
		n, err = decimalToInt64(value)
		if err == nil && types.CompareForAggregation(value, n) != types.Equal {
			err = handlerparams.ErrNotWholeNumber
		}
	case int32, int64, float64:
		n, err = handlerparams.GetWholeNumberParam(value)
	default:
		return 0, handlererrors.NewCommandErrorMsg(4341108, "Binary subtype must be a number")
	}
	if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
		return 0, handlererrors.NewCommandErrorMsg(4341106, "Binary subtype must be a 32-bit integer")
	}
	if n < 0 || (n > 9 && n < 128) || n > 255 {
		return 0, handlererrors.NewCommandErrorMsg(4341107, "Invalid binary subtype")
	}

	subtype := types.BinarySubtype(n)
	switch subtype {
	case types.BinaryGenericOld:
		return 0, handlererrors.NewCommandErrorMsg(13016800, "Conversion to deprecated binary subtype 2 is not allowed")
	case types.BinaryEncrypted:
		return 0, handlererrors.NewCommandErrorMsg(13016801, "Conversion to encrypted binary subtype 6 is not allowed")
	case 7:
		return 0, handlererrors.NewCommandErrorMsg(12910300, "Conversion to BSON column subtype 7 is not allowed")
	default:
		return subtype, nil
	}
}

// encodeBinaryNumber preserves the width and representation of a BSON number.
// A nil byte slice indicates that the input was not a supported numeric type.
func encodeBinaryNumber(input any, subtype types.BinarySubtype, order binary.ByteOrder) types.Binary {
	var data []byte
	switch input := input.(type) {
	case int32:
		data = make([]byte, 4)
		order.PutUint32(data, uint32(input))
	case int64:
		data = make([]byte, 8)
		order.PutUint64(data, uint64(input))
	case float64:
		data = make([]byte, 8)
		order.PutUint64(data, math.Float64bits(input))
	}
	return types.Binary{B: data, Subtype: subtype}
}

func decodeBinaryNumber(data []byte, code handlerparams.TypeCode, order binary.ByteOrder) (any, error) {
	if code == handlerparams.TypeCodeDouble {
		switch len(data) {
		case 4:
			return float64(math.Float32frombits(order.Uint32(data))), nil
		case 8:
			return math.Float64frombits(order.Uint64(data)), nil
		}
	} else {
		var n int64
		switch len(data) {
		case 1:
			n = int64(int8(data[0]))
		case 2:
			n = int64(int16(order.Uint16(data)))
		case 4:
			n = int64(int32(order.Uint32(data)))
		case 8:
			if code == handlerparams.TypeCodeInt {
				return nil, binaryNumericLengthError(len(data))
			}
			n = int64(order.Uint64(data))
		default:
			return nil, binaryNumericLengthError(len(data))
		}
		if code == handlerparams.TypeCodeInt {
			return int32(n), nil
		}
		return n, nil
	}
	return nil, binaryNumericLengthError(len(data))
}

func binaryNumericLengthError(length int) error {
	return handlererrors.NewCommandErrorMsg(conversionFailure,
		fmt.Sprintf("Failed to convert BinData because of invalid length: %d", length))
}

func encodeBinary(input any, subtype types.BinarySubtype, format string) (types.Binary, error) {
	switch input := input.(type) {
	case types.Binary:
		return types.Binary{B: input.B, Subtype: subtype}, nil
	case string:
		if (subtype == types.BinaryUUID) != (format == "uuid") {
			return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "The uuid format requires subtype 4, and subtype 4 requires the uuid format")
		}
		var b []byte
		var err error
		switch format {
		case "uuid":
			if len(input) == 36 {
				var id uuid.UUID
				id, err = uuid.Parse(input)
				if err == nil {
					return types.Binary{B: id[:], Subtype: subtype}, nil
				}
			}
			return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Invalid UUID string")
		case "base64":
			b, err = decodeBase64(input, false)
		case "base64url":
			b, err = decodeBase64(input, true)
		case "hex":
			b, err = hex.DecodeString(input)
		case "utf8":
			b = []byte(input)
		default:
			return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, "Unsupported format for converting a string to binary")
		}
		if err != nil {
			return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure, fmt.Sprintf("Invalid %s string", format))
		}
		return types.Binary{B: b, Subtype: subtype}, nil
	default:
		return types.Binary{}, handlererrors.NewCommandErrorMsg(conversionFailure,
			fmt.Sprintf("Unsupported conversion from %s to binData", handlerparams.AliasFromType(input)))
	}
}

// decodeBase64 matches the BSON conversion formats: line breaks are invalid,
// unused bits are ignored, and the URL alphabet accepts optional padding.
func decodeBase64(input string, url bool) ([]byte, error) {
	if i := strings.IndexAny(input, "\r\n"); i >= 0 {
		return nil, base64.CorruptInputError(i)
	}
	if !url {
		return base64.StdEncoding.DecodeString(input)
	}

	unpadded := strings.TrimRight(input, "=")
	if padding := len(input) - len(unpadded); padding != 0 {
		tail := len(unpadded) % 4
		if tail < 2 || padding > 4-tail {
			return nil, base64.CorruptInputError(len(unpadded))
		}
	}
	return base64.RawURLEncoding.DecodeString(unpadded)
}

func decodeBinary(input types.Binary, format string) (string, error) {
	if format == "auto" {
		format = "base64"
		if input.Subtype == types.BinaryUUID && len(input.B) == len(uuid.UUID{}) {
			format = "uuid"
		}
	}
	switch format {
	case "base64":
		return base64.StdEncoding.EncodeToString(input.B), nil
	case "base64url":
		return base64.RawURLEncoding.EncodeToString(input.B), nil
	case "hex":
		return strings.ToUpper(hex.EncodeToString(input.B)), nil
	case "utf8":
		if utf8.Valid(input.B) {
			return string(input.B), nil
		}
		return "", handlererrors.NewCommandErrorMsg(conversionFailure, "Invalid UTF-8 binary input")
	case "uuid":
		if input.Subtype == types.BinaryUUID {
			if id, err := uuid.FromBytes(input.B); err == nil {
				return id.String(), nil
			}
		}
		return "", handlererrors.NewCommandErrorMsg(conversionFailure, "UUID format requires 16 bytes of subtype 4")
	default:
		panic("unvalidated binary format")
	}
}
