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

const conversionFailure = handlererrors.ErrConversionFailure

// binaryNumericTarget reports which numeric types can be decoded from binary.
func binaryNumericTarget(code handlerparams.TypeCode) bool {
	switch code {
	case handlerparams.TypeCodeInt, handlerparams.TypeCodeLong, handlerparams.TypeCodeDouble:
		return true
	default:
		return false
	}
}

func parseBinaryByteOrder(v any) (binary.ByteOrder, error) {
	if v == nil || isNullValue(v) {
		return binary.LittleEndian, nil
	}
	order, ok := v.(string)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(9130001, binaryOptionTypeError("byteOrder", v))
	}
	switch order {
	case "little":
		return binary.LittleEndian, nil
	case "big":
		return binary.BigEndian, nil
	default:
		return nil, handlererrors.NewCommandErrorMsg(9130002, "Invalid 'byteOrder' argument for $convert: "+unquotedDiagnostic(order))
	}
}

func parseBinaryFormat(value any) (string, error) {
	if value == nil || isNullValue(value) {
		return "", nil
	}
	format, ok := value.(string)
	if !ok {
		return "", handlererrors.NewCommandErrorMsg(4341114, binaryOptionTypeError("format", value))
	}
	switch format {
	case "auto", "base64", "base64url", "hex", "utf8", "uuid":
		return format, nil
	default:
		return "", handlererrors.NewCommandErrorMsg(4341125, "Invalid 'format' argument for $convert: "+unquotedDiagnostic(format))
	}
}

// convertBinary handles binary targets and conversions from binary to strings or numbers.
func convertBinary(input any, code handlerparams.TypeCode, rawSubtype any, format string, order binary.ByteOrder) (any, error) {
	_, stringInput := input.(string)
	if format == "" && (code == handlerparams.TypeCodeString || stringInput) {
		return nil, handlererrors.NewCommandErrorMsg(4341115, fmt.Sprintf("Format must be speficied when converting from %s to %s", quoteDiagnostic(handlerparams.AliasFromType(input)), quoteDiagnostic(code.String())))
	}
	switch code {
	case handlerparams.TypeCodeString:
		return decodeBinary(input.(types.Binary), format)
	case handlerparams.TypeCodeArray:
		return decodeConversionVector(input.(types.Binary), order)
	case handlerparams.TypeCodeBinData:
		if arr, ok := input.(*types.Array); ok {
			return encodeConversionVector(arr, rawSubtype, order)
		}
		var subtype types.BinarySubtype
		switch input.(type) {
		case string, types.Binary, int32, int64, float64:
			var err error
			subtype, err = parseBinarySubtype(rawSubtype)
			if err != nil {
				return nil, err
			}
		}
		if b := encodeBinaryNumber(input, subtype, order); b.B != nil {
			return b, nil
		}
		return encodeBinary(input, subtype, format)
	default:
		return decodeBinaryNumber(input.(types.Binary), code, order)
	}
}

// parseBinarySubtype validates an output subtype before constructing binary data.
func parseBinarySubtype(value any) (types.BinarySubtype, error) {
	if value == nil {
		return types.BinaryGeneric, nil
	}

	switch value.(type) {
	case types.Decimal128, int32, int64, float64:
	default:
		return 0, handlererrors.NewCommandErrorMsg(4341108, fmt.Sprintf("For BinData, $convert's 'subtype' argument must be a number, but is %s", handlerparams.AliasFromType(value)))
	}
	n, ok := exactConvertInt32(value)
	if !ok {
		return 0, handlererrors.NewCommandErrorMsg(4341106, "In $convert, numeric 'subtype' argument is not an integer")
	}

	if n < 0 || (n > 9 && n < 128) || n > 255 {
		return 0, handlererrors.NewCommandErrorMsg(4341107, fmt.Sprintf("In $convert, numeric value for 'subtype' does not correspond to a BinData type: %d", n))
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

func decodeBinaryNumber(input types.Binary, code handlerparams.TypeCode, order binary.ByteOrder) (any, error) {
	data := input.B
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
				return nil, binaryNumericLengthError(input)
			}
			n = int64(order.Uint64(data))
		default:
			return nil, binaryNumericLengthError(input)
		}
		if code == handlerparams.TypeCodeInt {
			return int32(n), nil
		}
		return n, nil
	}
	return nil, binaryNumericLengthError(input)
}

// Avoid exposing encrypted and sensitive payloads or expanding large
// binary values into unbounded diagnostic strings.
func redactBinaryDiagnostic(input types.Binary) bool {
	return input.Subtype == types.BinaryEncrypted || input.Subtype == 8 || len(input.B) > 1024
}

func binaryDiagnostic(input types.Binary) string {
	if redactBinaryDiagnostic(input) {
		return fmt.Sprintf("BinData(%d, <redacted>)", input.Subtype)
	}
	return fmt.Sprintf(`BinData(%d, "%X")`, input.Subtype, input.B)
}

func binaryOptionTypeError(name string, value any) string {
	var formatted string
	if b, ok := value.(types.Binary); ok {
		formatted = binaryDiagnostic(b)
	} else {
		formatted = types.FormatAnyValue(value)
	}
	return fmt.Sprintf("$convert requires that %s be a string, found: %s with value %s", quoteDiagnostic(name), handlerparams.AliasFromType(value), formatted)
}

// Only decimal subtype digits, hex bytes and fixed punctuation occur in
// binaryDiagnostic. Preserve the literal double quotes around the bytes.
func quotedBinaryDiagnostic(input types.Binary) string {
	return "'" + binaryDiagnostic(input) + "'"
}

func binaryNumericLengthError(input types.Binary) error {
	return convertError(fmt.Sprintf("Failed to convert %s to number in $convert because of invalid length: %d", quotedBinaryDiagnostic(input), len(input.B)))
}

func binaryStringError(input types.Binary, expected string) error {
	return convertError(fmt.Sprintf("Failed to convert %s to string in $convert with no onError value: BinData does not represent a valid %s", quotedBinaryDiagnostic(input), expected))
}

func binaryParseError(input, reason string) error {
	return convertError(fmt.Sprintf("Failed to parse BinData %s in $convert with no onError value: %s", quoteDiagnostic(input), reason))
}

func encodeBinary(input any, subtype types.BinarySubtype, format string) (types.Binary, error) {
	switch input := input.(type) {
	case types.Binary:
		return types.Binary{B: input.B, Subtype: subtype}, nil
	case string:
		if (subtype == types.BinaryUUID) != (format == "uuid") {
			return types.Binary{}, binaryParseError(input, "Only the 'uuid' format is allowed with the UUID subtype")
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
			return types.Binary{}, binaryParseError(input, "Invalid UUID string: "+unquotedDiagnostic(input))
		case "base64":
			b, err = decodeBase64(input, false)
		case "base64url":
			b, err = decodeBase64(input, true)
		case "hex":
			if len(input)%2 != 0 {
				return types.Binary{}, binaryParseError(input, "Hex blob with odd digit count")
			}
			b, err = hex.DecodeString(input)
			if invalid, ok := err.(hex.InvalidByteError); ok {
				return types.Binary{}, binaryParseError(input, fmt.Sprintf(`The character \x%02x failed to parse from hex.`, byte(invalid)))
			}
		case "utf8":
			b = []byte(input)
		default:
			return types.Binary{}, binaryParseError(input, "Invalid format 'auto'")
		}
		if err != nil {
			reason := "Invalid base64 character"
			if len(input)%4 == 1 || format == "base64" && len(input)%4 != 0 {
				reason = "invalid base64"
			}
			return types.Binary{}, binaryParseError(input, reason)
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
		return "", binaryStringError(input, "UTF-8 string")
	case "uuid":
		if input.Subtype == types.BinaryUUID {
			if id, err := uuid.FromBytes(input.B); err == nil {
				return id.String(), nil
			}
		}
		return "", binaryStringError(input, "UUID")
	default:
		panic("unvalidated binary format")
	}
}
