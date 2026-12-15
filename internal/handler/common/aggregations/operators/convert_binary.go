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
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

const conversionFailure = handlererrors.ErrorCode(241)

// convertBinary handles binary targets and conversions from binary to string.
func (o *convert) convertBinary(doc *types.Document, input any, code handlerparams.TypeCode, rawSubtype any) (any, error) {
	var subtype types.BinarySubtype
	if code == handlerparams.TypeCodeBinData && !isNullValue(rawSubtype) {
		n, err := handlerparams.GetWholeNumberParam(rawSubtype)
		if err != nil {
			return nil, handlererrors.NewCommandErrorMsg(4341108, "Binary subtype must be a whole number")
		}
		if n < 0 || (n > 9 && n < 128) || n > 255 {
			return nil, handlererrors.NewCommandErrorMsg(4341107, "Invalid binary subtype")
		}
		subtype = types.BinarySubtype(n)
	}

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
	var res any
	var err error
	if code == handlerparams.TypeCodeString {
		res, err = decodeBinary(input.(types.Binary), format)
	} else {
		res, err = encodeBinary(input, subtype, format)
	}
	if err != nil && o.onError != nil {
		return evaluateExpression(o.onError, doc)
	}
	return res, err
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
			b, err = base64.StdEncoding.Strict().DecodeString(input)
		case "base64url":
			b, err = base64.RawURLEncoding.Strict().DecodeString(input)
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
