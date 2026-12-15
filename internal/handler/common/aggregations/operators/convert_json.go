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
	"encoding/json/jsontext"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

const mongoDefaultBSONDepth = 200

// MongoDB measures the result after wrapping it in a one-element BSON array.
const maxConvertedJSONSize = types.MaxDocumentLen - 8

type convertedJSONValue struct {
	value any
	size  int
}

func convertJSONContainer(input string, target handlerparams.TypeCode) (any, error) {
	input = strings.TrimPrefix(input, "\uFEFF")
	dec := jsontext.NewDecoder(strings.NewReader(input), jsontext.AllowDuplicateNames(true))
	want := jsontext.Kind('{')
	if target == handlerparams.TypeCodeArray {
		want = '['
	}
	if dec.PeekKind() != want {
		return nil, jsonConversionError("Input doesn't match expected type " + target.String())
	}
	value, err := readJSONValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, jsonConversionError("Unexpected content after JSON value")
	}
	return value.value, nil
}

func jsonConversionError(message string) error {
	return handlererrors.NewCommandErrorMsg(conversionFailure, message)
}

func readJSONValue(dec *jsontext.Decoder, depth int) (convertedJSONValue, error) {
	token, err := dec.ReadToken()
	if err != nil {
		return convertedJSONValue{}, jsonConversionError("Input doesn't represent valid JSON")
	}
	switch token.Kind() {
	case '{', '[':
		if depth >= mongoDefaultBSONDepth {
			return convertedJSONValue{}, jsonConversionError("JSON exceeds the maximum BSON nesting depth")
		}
		if token.Kind() == '{' {
			return readJSONObject(dec, depth+1)
		}
		return readJSONArray(dec, depth+1)
	case '"':
		value := token.String()
		return convertedJSONValue{value, len(value) + 5}, nil
	case '0':
		text := token.String()
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			if n >= math.MinInt32 && n <= math.MaxInt32 {
				return convertedJSONValue{int32(n), 4}, nil
			}
			return convertedJSONValue{n, 8}, nil
		}
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return convertedJSONValue{}, jsonConversionError("JSON number is outside the BSON double range")
		}
		return convertedJSONValue{n, 8}, nil
	case 't', 'f':
		return convertedJSONValue{token.Bool(), 1}, nil
	case 'n':
		return convertedJSONValue{types.Null, 0}, nil
	default:
		return convertedJSONValue{}, jsonConversionError("Input doesn't represent valid JSON")
	}
}

func readJSONObject(dec *jsontext.Decoder, depth int) (convertedJSONValue, error) {
	type field struct {
		index int
		size  int
	}
	var fields []any
	positions := make(map[string]field)
	size := 5
	for dec.PeekKind() != '}' {
		keyToken, err := dec.ReadToken()
		if err != nil || keyToken.Kind() != '"' {
			return convertedJSONValue{}, jsonConversionError("Input doesn't represent a valid JSON object")
		}
		key := keyToken.String()
		if strings.IndexByte(key, 0) >= 0 {
			return convertedJSONValue{}, jsonConversionError("JSON object key contains a null byte")
		}
		value, err := readJSONValue(dec, depth)
		if err != nil {
			return convertedJSONValue{}, err
		}
		if previous, ok := positions[key]; ok {
			fields[previous.index] = value.value
			positions[key] = field{previous.index, value.size}
			size += value.size - previous.size
		} else {
			positions[key] = field{len(fields) + 1, value.size}
			fields = append(fields, key, value.value)
			size += value.size + len(key) + 2
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return convertedJSONValue{}, jsonConversionError("Input doesn't represent valid JSON")
	}
	if size > maxConvertedJSONSize {
		return convertedJSONValue{}, jsonConversionError("JSON result exceeds the maximum BSON size")
	}
	return convertedJSONValue{must.NotFail(types.NewDocument(fields...)), size}, nil
}

func readJSONArray(dec *jsontext.Decoder, depth int) (convertedJSONValue, error) {
	values := types.MakeArray(0)
	size := 5
	for dec.PeekKind() != ']' {
		value, err := readJSONValue(dec, depth)
		if err != nil {
			return convertedJSONValue{}, err
		}
		size += value.size + len(strconv.Itoa(values.Len())) + 2
		if size > maxConvertedJSONSize {
			return convertedJSONValue{}, jsonConversionError("JSON result exceeds the maximum BSON size")
		}
		values.Append(value.value)
	}
	if _, err := dec.ReadToken(); err != nil {
		return convertedJSONValue{}, jsonConversionError("Input doesn't represent valid JSON")
	}
	return convertedJSONValue{values, size}, nil
}
