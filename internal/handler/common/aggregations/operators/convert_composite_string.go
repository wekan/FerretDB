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
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func convertCompositeString(value any) (string, error) {
	var out strings.Builder
	if err := writeCompositeString(&out, value, 0); err != nil {
		return "", err
	}
	return out.String(), nil
}

// writeCompositeString emits compact JSON, using scalar BSON conversions for leaves.
func writeCompositeString(out *strings.Builder, value any, depth int) error {
	switch value := value.(type) {
	case *types.Document:
		if depth >= 2*mongoDefaultBSONDepth {
			return handlererrors.NewCommandErrorMsg(conversionFailure, "Result exceeds maximum BSON depth")
		}
		out.WriteByte('{')
		iter := value.Iterator()
		defer iter.Close()
		for i := range value.Len() {
			key, field, err := iter.Next()
			must.NoError(err)
			if i != 0 {
				out.WriteByte(',')
			}
			// MongoDB writes document keys verbatim between quotes.
			out.WriteByte('"')
			out.WriteString(key)
			out.WriteString("\":")
			if err := writeCompositeString(out, field, depth+1); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case *types.Array:
		if depth >= 2*mongoDefaultBSONDepth {
			return handlererrors.NewCommandErrorMsg(conversionFailure, "Result exceeds maximum BSON depth")
		}
		out.WriteByte('[')
		for i := range value.Len() {
			if i != 0 {
				out.WriteByte(',')
			}
			if err := writeCompositeString(out, must.NotFail(value.Get(i)), depth+1); err != nil {
				return err
			}
		}
		out.WriteByte(']')
		// Container conversions use the newer BSON rendering rules even
	// where direct scalar conversion retains the older error behavior.
	case types.Symbol:
		writeCompositeQuoted(out, string(value))
	case types.JavaScript:
		writeCompositeQuoted(out, string(value))
	case types.DBPointer:
		writeCompositeQuoted(out, fmt.Sprintf(`DBRef(%q, %x)`, value.Namespace, value.ID[:]))
	case types.CodeWithScope:
		var text strings.Builder
		fmt.Fprintf(&text, `CodeWScope(%q, `, value.Code)
		writeScopeValue(&text, value.Scope, false)
		text.WriteByte(')')
		writeCompositeQuoted(out, text.String())
	case types.MinKeyType:
		writeCompositeQuoted(out, "MinKey")
	case types.MaxKeyType:
		writeCompositeQuoted(out, "MaxKey")
	case types.NullType, types.UndefinedType:
		out.WriteString("null")
	case float64:
		switch {
		case math.IsNaN(value):
			out.WriteString(`"NaN"`)
		case math.IsInf(value, 1):
			out.WriteString(`"Infinity"`)
		case math.IsInf(value, -1):
			out.WriteString(`"-Infinity"`)
		default:
			format := byte('f')
			if abs := math.Abs(value); abs != 0 && (abs < 1e-4 || abs >= 1e16) {
				format = 'e'
			}
			out.WriteString(strconv.FormatFloat(value, format, -1, 64))
		}
	case types.Decimal128:
		if value.IsNaN() || value.IsInf() != 0 {
			writeCompositeQuoted(out, value.String())
		} else {
			out.WriteString(value.String())
		}
	default:
		res, err := toStringValueConv(value)
		if err != nil {
			return err
		}
		text := res.(string)
		switch value.(type) {
		case int32, int64, bool:
			out.WriteString(text)
		default:
			writeCompositeQuoted(out, text)
		}
	}
	if out.Len() > types.MaxDocumentLen {
		return handlererrors.NewCommandErrorMsg(conversionFailure, "Resulting string exceeds maximum BSON size")
	}
	return nil
}

// CodeWScope embeds BSON display text. Quote the complete result only
// once, after rendering the scope with its original field order.
func writeScopeValue(out *strings.Builder, value any, diagnostic bool) {
	switch v := value.(type) {
	case *types.Document:
		out.WriteByte('{')
		for i, k := range v.Keys() {
			if i > 0 {
				out.WriteByte(',')
			}
			out.WriteByte(' ')
			out.WriteString(k)
			out.WriteString(": ")
			writeScopeValue(out, must.NotFail(v.Get(k)), diagnostic)
		}
		if v.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteByte('}')
	case *types.Array:
		out.WriteByte('[')
		for i := range v.Len() {
			if i > 0 {
				out.WriteByte(',')
			}
			out.WriteByte(' ')
			writeScopeValue(out, must.NotFail(v.Get(i)), diagnostic)
		}
		if v.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteByte(']')
	case types.CodeWithScope:
		fmt.Fprintf(out, "CodeWScope( %s, ", v.Code)
		writeScopeValue(out, v.Scope, diagnostic)
		out.WriteByte(')')
	case types.DBPointer:
		fmt.Fprintf(out, "DBRef('%s',%x)", v.Namespace, v.ID[:])
	case string:
		writeScopeText(out, v)
	case types.Symbol:
		writeScopeText(out, string(v))
	case types.JavaScript:
		if len(v) >= 80 {
			out.WriteString(string(v[:70]))
			out.WriteString("...")
		} else {
			out.WriteString(string(v))
		}
	case types.Binary:
		if diagnostic && redactBinaryDiagnostic(v) {
			out.WriteString(binaryDiagnostic(v))
			return
		}
		b := v.B
		if v.Subtype == types.BinaryUUID && len(b) == 16 {
			fmt.Fprintf(out, `UUID("%x-%x-%x-%x-%x")`, b[:4], b[4:6], b[6:8], b[8:10], b[10:])
		} else if len(b) > 80 {
			fmt.Fprintf(out, "BinData(%d, %X...)", v.Subtype, b[:70])
		} else {
			fmt.Fprintf(out, "BinData(%d, %X)", v.Subtype, b)
		}
	case types.Decimal128:
		out.WriteString(v.String())
	case types.MinKeyType:
		out.WriteString("MinKey")
	case types.MaxKeyType:
		out.WriteString("MaxKey")
	case float64:
		switch {
		case math.IsNaN(v):
			out.WriteString("nan")
			return
		case math.IsInf(v, 1):
			out.WriteString("inf")
			return
		case math.IsInf(v, -1):
			out.WriteString("-inf")
			return
		}
		text := strconv.FormatFloat(v, 'g', 16, 64)
		out.WriteString(text)
		if !strings.ContainsAny(text, ".e") {
			out.WriteString(".0")
		}
	default:
		out.WriteString(types.FormatAnyValue(v))
	}
}

// Scope display limits count bytes. The outer JSON writer escapes
// incomplete UTF-8 sequences left by the cut.
func writeScopeText(out *strings.Builder, text string) {
	out.WriteByte('"')
	if len(text) >= 160 {
		out.WriteString(text[:150])
		out.WriteString("...")
	} else {
		out.WriteString(text)
	}
	out.WriteByte('"')
}

func writeCompositeQuoted(out *strings.Builder, value string) {
	out.WriteByte('"')
	for len(value) != 0 {
		r, n := utf8.DecodeRuneInString(value)
		value = value[n:]
		switch r {
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			switch {
			case r == utf8.RuneError && n == 1:
				out.WriteString(`\ufffd`)
			case r < 0x20 || r >= 0x7f && r <= 0x9f:
				fmt.Fprintf(out, `\u%04x`, r)
			default:
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
}
