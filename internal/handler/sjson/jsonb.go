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

package sjson

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
)

// MarshalJSONB encodes a document for PostgreSQL, where even escaped
// U+0000 is forbidden in JSONB strings.
func MarshalJSONB(d *types.Document) ([]byte, error) { return escapeJSONB(Marshal(d)) }

// MarshalJSONBValue uses the same representation for query and index keys.
func MarshalJSONBValue(v any) ([]byte, error) { return escapeJSONB(MarshalSingleValue(v)) }

// Only inspect string tokens in the uncommon case where a NUL escape
// might be present. Parsing the token distinguishes a literal backslash
// and "u0000" from a NUL. BSON keys are C strings and cannot contain NUL.
func escapeJSONB(data []byte, err error) ([]byte, error) {
	if err != nil || !bytes.Contains(data, []byte(`\u0000`)) {
		return data, err
	}
	var out bytes.Buffer
	last := 0
	for i := 0; i < len(data); {
		if data[i] != '"' {
			i++
			continue
		}
		start := i
		end, escaped, ok := scanString(data, i)
		if !ok {
			return nil, lazyerrors.New("invalid SJSON string")
		}
		i = end
		if !escaped || !bytes.Contains(data[start:end], []byte(`\u0000`)) {
			continue
		}
		var text string
		if err := json.Unmarshal(data[start:end], &text); err != nil {
			return nil, err
		}
		if !strings.ContainsRune(text, 0) {
			continue
		}
		out.Write(data[last:start])
		out.WriteString(`{"$nul":"`)
		out.WriteString(hex.EncodeToString([]byte(text)))
		out.WriteString(`"}`)
		last = end
	}
	if last == 0 {
		return data, nil
	}
	out.Write(data[last:])
	return out.Bytes(), nil
}

// Only fields whose BSON schema specifies text can contain a wrapped
// string. A BSON document with a literal $nul field remains a document.
type storedText string

func (t *storedText) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || data[0] != '{' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		*t = storedText(text)
		return nil
	}
	var fields map[string]string
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	raw, err := hex.DecodeString(fields["$nul"])
	if err != nil || len(fields) != 1 || bytes.IndexByte(raw, 0) < 0 || !utf8.Valid(raw) {
		return lazyerrors.New("invalid JSONB string encoding")
	}
	*t = storedText(raw)
	return nil
}
